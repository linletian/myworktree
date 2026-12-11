package dsh_web

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"myworktree/internal/authq"
)

// The per-instance reverse proxy (PLAN.md §嵌入形态). Each dsh-web
// instance gets its OWN listener — a dedicated origin — because the
// dsh SPA hardcodes its API base to location.origin + '/api' with no
// override (packages/client/connection/src/api-path.ts), so a
// same-origin subpath mount would collide with myworktree's own /api.
//
//   - Local mode (default): binds 127.0.0.1:<free> and requires no
//     token — the same loopback trust model as the main UI.
//   - Remote mode (main listener non-loopback, or TLS): binds the main
//     listener's host and REQUIRES the myworktree token from every
//     non-loopback client (?token= or the mw_token cookie, WebSocket
//     upgrades included). That token is the shared auth centre's CURRENT
//     in-memory snapshot, resolved per request through cfg.ClientToken —
//     never this process's startup token or an explicit -auth override, so
//     a token rotated by `mw config` in another process takes effect within
//     one poll of the centre's single poller (T40,
//     PLAN §5.C.3 第 1 条). Loopback clients bypass the gate — a local
//     browser must keep working even when the proxy binds 0.0.0.0
//     (the default main listener), exactly like the main UI's loopback
//     auth bypass. The proxy is also the credential holder for the
//     upstream's own browser auth: dsh >=0.1.2 gates its SPA/API behind
//     a launch-token exchange (auth.go), and the proxy performs that
//     exchange itself — injecting the minted dsh-auth-* cookie into
//     every forwarded request, stripping any browser-sent dsh-auth-*,
//     and never letting an upstream dsh-auth-* Set-Cookie reach the
//     browser. The gate is hardcoded and cannot
//     be disabled.
//   - Token hygiene (remote mode): the FIRST navigation carries
//     ?token= — the main-origin mw_token cookie cannot travel to the
//     proxy origin. On a valid query token the proxy sets the
//     HttpOnly mw_token cookie on ITS origin and 302-redirects to the
//     token-free URL, so the embedded document never retains the
//     myworktree token in its own location.search (ARCHITECTURE §9
//     checklist). The Director additionally strips ?token= before
//     forwarding upstream.
//
// The /api trust fence (upstream api-request-trust.ts) requires the
// request Host to be loopback/trusted and any browser markers to be
// same-origin; the Director therefore rewrites Host to the upstream
// loopback authority and deletes the browser Origin (absent Origin is
// fine; sec-fetch-site passes through — the SPA's own requests are
// same-origin with the proxy, so it never carries "cross-site").
//
// Scope monitoring (PLAN.md §工作区限制): POST /api RPC bodies are
// parsed for workspace/create / session/create and recorded in the
// ScopeTracker — record-only, never blocking or rewriting.

// ProxyConfig is the myworktree-side configuration for the per-instance
// listener. Built by app.New from the main listener settings.
type ProxyConfig struct {
	// BindHost: "127.0.0.1" locally; the main listener's host when
	// non-loopback (remote mode).
	BindHost string
	// RequireToken: mandatory token gate (remote mode / TLS).
	RequireToken bool
	// AuthToken: the myworktree token captured at startup.
	//
	// T40 REMOVED the token gate's dependency on this value: checkToken no
	// longer reads it, so neither the startup snapshot nor an explicit -auth
	// can mask the shared auth.json state (PLAN §5.C.3 第 1 条, §2.2 第 1 条,
	// §2.1 显式 -auth 新语义). It survives for its one remaining consumer —
	// the remote iframe_src generation in internal/app — which T41 migrates
	// to the same dynamic source; until then that line is the only reader.
	AuthToken string
	// ClientToken is the gate's ONLY client-token source (T40, PLAN §5.C.3
	// 第 1 条, §2.2 第 1/2/4 条): the narrow bridge to the daemon-wide authn
	// centre installed by internal/app at the dsh injection point. It reports
	// the centre's CURRENT in-memory snapshot, so the hot request path performs
	// no file I/O at all — the single 1-second poller behind the centre is
	// what makes a rotation by another process visible, and the detection
	// ceiling is that polling interval plus scheduling slack (§2.2 第 2/4 条).
	//
	// The two answers map onto the same error classification as the main site
	// (§2.1 状态矩阵), with exactly one deliberate divergence:
	//   - loadOK=false — the centre last saw a read/parse failure, so the
	//     current token is UNKNOWN: a new non-loopback session answers 503 and
	//     the last successfully loaded token is deliberately NOT reused to let
	//     it through; connections already established are untouched, because
	//     the gate runs at session entry only;
	//   - loadOK=true + empty token — the remote gate stays CLOSED: 401 for a
	//     non-loopback client, where the main site passes an empty token
	//     through. This is the intentional asymmetry of T40 (an embedded
	//     cross-origin surface must never go unauthenticated just because the
	//     master file happens to be empty), pinned on its own by
	//     TestProxyTokenGateEmptyTokenKeepsRemoteClosed;
	//   - loadOK=true + non-empty token — exact raw comparison against the
	//     presented ?token= / mw_token cookie, so a rotation makes the new
	//     token work and the old one 401 without any restart.
	//
	// nil means "no authority wired" — a hand-assembled fixture, never
	// production, where app.New always installs the bridge. Unknown is then
	// reported as unknown (503) instead of silently falling back to the
	// AuthToken snapshot this task removes. loopbackClient bypasses the gate
	// in every one of these states.
	ClientToken func() (token string, loadOK bool)
	// TLSCert / TLSKey: mirror the main listener's TLS (avoids mixed
	// content for https pages). Empty = plain HTTP.
	TLSCert string
	TLSKey  string
	// DaemonInstanceID is the opaque instance_id of the myworktree process
	// that owns this proxy (T28, PLAN §2.5 第 1/3 条, §4.3.1 第 1/6 条): the
	// lease audience every dsh-purpose cookie minted for this proxy belongs
	// to, i.e. the `<audience>` of `mw_dsh_<audience>_lease`. It comes from
	// app.New's single per-process mint — never from the upstream dsh
	// process, never from the persistent server.json ID, and never from
	// proxyHandler.instanceID, which names the dsh-web *instance* (a
	// framework instance inside this daemon), not the daemon.
	//
	// This task only carries the value to the handler (`ph.cfg`), where the
	// dsh lease path (T27) reads it; nothing here validates it, so the
	// existing fixture-driven proxies keep working, and authn rejects an
	// empty audience long before a lease could be signed with it.
	DaemonInstanceID string
}

// maxScopeBodyBytes caps the RPC body read for scope observation. dsh
// RPC payloads are tiny (paths, ids); anything larger is not a
// workspace/session call worth observing and is forwarded untouched.
const maxScopeBodyBytes = 16 << 20 // 16 MiB

// upstreamRelayCookieTimeout caps the relay mint on the proxied-request
// hot path (Director). The exchange has its own client timeout
// (auth.go); this tighter cap keeps a wedged upstream from stalling a
// browser request — on timeout the request proceeds WITHOUT the relay
// cookie and the upstream 401 + SPA retry recovers.
const upstreamRelayCookieTimeout = 3 * time.Second

// ProxyStarterFn returns the ProxyStarter implementation for this
// driver: it starts the per-instance listener (bound per Driver.Proxy)
// once the upstream listening address is known (called by
// pumpAndWatch). app.New assigns it to Driver.ProxyStarter.
func (d *Driver) ProxyStarterFn() func(h *Handle, upstreamHost, upstreamPort string) (string, string, func(), error) {
	cfg := d.Proxy
	logger := d.Logger
	return func(h *Handle, upstreamHost, upstreamPort string) (string, string, func(), error) {
		return startProxyListener(h, cfg, upstreamHost, upstreamPort, d.Tracker, logger)
	}
}

// observeProxyHandler is the narrow, nil-by-default observation seam of T28
// F3: startProxyListener hands the handler it has just built to the observer
// before binding it, so a test can assert that the REAL startup path copied
// ProxyConfig — DaemonInstanceID included — into the handler instead of
// trusting a fixture that assembles one by hand. Production never assigns it,
// so the only cost on the startup path is one nil check; no config value is
// read, logged or judged. This is NOT an identity gate: an empty or unset
// audience still starts (the authority on the audience is the minting daemon
// plus authn's own validation when a lease is signed).
var observeProxyHandler func(*proxyHandler)

func startProxyListener(h *Handle, cfg ProxyConfig, upstreamHost, upstreamPort string, tracker *ScopeTracker, logger *log.Logger) (string, string, func(), error) {
	ln, err := net.Listen("tcp", net.JoinHostPort(cfg.BindHost, "0"))
	if err != nil {
		return "", "", nil, fmt.Errorf("dsh: proxy listen on %s: %w", cfg.BindHost, err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())

	ph := &proxyHandler{
		upstreamHost: upstreamHost,
		upstreamPort: upstreamPort,
		worktree:     h.cwd,
		instanceID:   h.instanceID,
		cfg:          cfg,
		tracker:      tracker,
		h:            h,
		// The SINGLE shared relay, built by pumpAndWatch from the
		// ready-line token (driver.go) — never construct a second one
		// here, or the 12 h mint cache would split and the exchange
		// would hit the per-request hot path twice.
		auth:   h.upstreamAuthRelay(),
		logger: logger,
	}
	// Narrow observation seam (T28 F3) — see observeProxyHandler above.
	if observeProxyHandler != nil {
		observeProxyHandler(ph)
	}
	h.mu.Lock()
	remoteCapable := h.blob.RemoteCapable
	h.mu.Unlock()
	if cfg.RequireToken && remoteCapable {
		ph.bridge = newMuxBridge(net.JoinHostPort(upstreamHost, upstreamPort), ph.auth, logger)
	}
	// Best-effort pre-mint so the first proxied request does not pay
	// the token-exchange latency. Warn-only: a failed Prime leaves the
	// cache empty and the Director retries per request.
	if ph.auth != nil && ph.auth.Enabled() {
		go func() {
			if err := ph.auth.Prime(context.Background()); err != nil && logger != nil {
				logger.Printf("dsh-web instance %s: upstream auth prime: %v (proxied requests will retry the exchange)", h.instanceID, err)
			}
		}()
	}
	srv := &http.Server{
		Handler:           ph,
		ReadHeaderTimeout: 10 * time.Second, // slowloris guard (REVIEW-2026-08-16 MED-8)
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		var serveErr error
		if cfg.TLSCert != "" && cfg.TLSKey != "" {
			serveErr = srv.ServeTLS(ln, cfg.TLSCert, cfg.TLSKey)
		} else {
			serveErr = srv.Serve(ln)
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			// The listener died on its own (e.g. a TLS certificate
			// that fails to load after a reload). The health loop
			// probes only the UPSTREAM, so a dead proxy would stay
			// invisible — fail loud instead: log, mark the instance
			// failed, and drop the dead iframe URL.
			if logger != nil {
				logger.Printf("dsh-web instance %s: reverse proxy listener died: %v", h.instanceID, serveErr)
			}
			h.markProxyDead("dsh reverse proxy listener died: " + serveErr.Error())
		}
	}()
	closeFn := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		_ = ln.Close()
	}
	return host, port, closeFn, nil
}

type proxyHandler struct {
	upstreamHost string
	upstreamPort string
	worktree     string
	// instanceID is the dsh-web FRAMEWORK instance this proxy fronts (the
	// per-worktree instance of the framework registry). It is NOT the daemon
	// lease audience — that is cfg.DaemonInstanceID (T28): one daemon fronts
	// many dsh instances, and a lease audience must identify the process, not
	// the instance.
	instanceID string
	cfg        ProxyConfig
	tracker    *ScopeTracker
	h          *Handle
	// auth is the shared upstream auth relay owned by the Handle
	// (driver.go). nil on legacy upstreams built outside Spawn (tests);
	// every use is nil-guarded and Enabled()-gated.
	auth   *upstreamAuth
	logger *log.Logger // nil-safe via logf (tests pass none)
	bridge *muxBridge
}

// logf is the nil-safe proxy logger (tests construct proxyHandler
// without one).
func (p *proxyHandler) logf(format string, args ...any) {
	if p.logger != nil {
		p.logger.Printf(format, args...)
	}
}

func (p *proxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Token gate (remote mode): validate before any byte is forwarded.
	// Loopback clients skip the gate — the same trust model as the main
	// UI's loopback bypass (a local browser must reach the embed even
	// when the proxy binds the main listener's non-loopback host).
	// checkToken decides against the shared dynamic token source, never
	// against the startup snapshot (T40), and answers 503 when that source
	// last failed to load — a transient config error is not a bad credential.
	if p.cfg.RequireToken && !loopbackClient(r) {
		switch status := p.checkToken(w, r); status {
		case http.StatusOK:
			// Authenticated: fall through to the token-free redirect below.
		case http.StatusServiceUnavailable:
			writeJSON(w, status, map[string]string{"error": "auth config unavailable"})
			return
		default: // 401 — mismatch, empty presented token, or empty dynamic token
			writeJSON(w, status, map[string]string{"error": "unauthorized"})
			return
		}
	}
	// A query token is only ever valid for the FIRST navigation (the
	// frontend appends it to the iframe src); checkToken synced the
	// proxy-origin HttpOnly cookie. Redirect to the token-free URL so
	// the embedded document never retains the token in its own
	// location.search. Non-GET requests never carry the token (the SPA
	// does not know it), so the redirect is limited to navigations.
	if p.cfg.RequireToken && r.URL.Query().Get("token") != "" &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		q := r.URL.Query()
		q.Del("token")
		u := *r.URL
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.RequestURI(), http.StatusFound)
		return
	}
	if p.bridge != nil && r.Method == http.MethodGet && r.URL.Path == "/__mw/dsh-bridge.js" {
		body, err := bridgeAssets.ReadFile("static/dsh-bridge.js")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "bridge shim unavailable"})
			return
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(body)
		return
	}
	if p.bridge != nil && r.URL.Path == "/api/remote.mux" && r.URL.Query().Get("mwbridge") == "1" {
		p.bridge.ServeHTTP(w, r)
		return
	}

	// Scope observation (record-only): the SPA's RPC calls are
	// application/json POSTs under /api; anything else (assets, WS
	// upgrades) is forwarded untouched.
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api") &&
		strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		p.observeBody(r)
	}

	target := &url.URL{Scheme: "http", Host: net.JoinHostPort(p.upstreamHost, p.upstreamPort)}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1 // stream SSE / WS frames as they arrive

	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Scheme = target.Scheme
		req.URL.Host = target.Host
		// The /api trust fence keys on Host: it must name the upstream
		// loopback authority, or the fence 403s.
		req.Host = target.Host
		if p.bridge != nil && req.Method == http.MethodGet && (req.URL.Path == "/" || req.URL.Path == "/index.html") {
			req.Header.Set("Accept-Encoding", "identity")
		}
		// Never forward myworktree's auth query (?token=...) upstream:
		// it is a credential leak to the dsh subprocess. authq is the
		// single shared stripping path for every proxy.
		req.URL.RawQuery = authq.StripToken(req.URL.RawQuery)
		// Same for cookies: mw_token is synced onto the PROXY origin by
		// checkToken so same-origin SPA requests authenticate, but the
		// dsh subprocess must never see it — strip it, keep any others
		// the SPA itself set (other cookies ride the same header and
		// must survive). Additionally strip any browser-sent dsh-auth-*:
		// upstream credentials come ONLY from the relay below — a
		// browser-carried one is stale at best, forged at worst.
		filtered := ""
		if cookieHdrs := req.Header.Values("Cookie"); len(cookieHdrs) > 0 {
			kept := make([]string, 0, len(cookieHdrs))
			for _, hdr := range cookieHdrs {
				parts := make([]string, 0, 4)
				for _, part := range strings.Split(hdr, ";") {
					name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
					if strings.EqualFold(name, "mw_token") || strings.HasPrefix(name, "dsh-auth-") {
						continue
					}
					parts = append(parts, part)
				}
				if len(parts) > 0 {
					kept = append(kept, strings.Join(parts, "; "))
				}
			}
			filtered = strings.Join(kept, "; ")
		}
		// Upstream browser-auth relay (auth.go): the proxy is the
		// credential holder — mint/cache the dsh-auth-* pair and append
		// it after whatever browser cookies survived the filter. A mint
		// failure is NOT fatal: forward without the cookie and let the
		// upstream 401 + SPA retry recover (the 12 h cache keeps the
		// exchange off the hot path).
		if p.auth != nil && p.auth.Enabled() {
			mintCtx, cancel := context.WithTimeout(r.Context(), upstreamRelayCookieTimeout)
			pair, terr := p.auth.Cookie(mintCtx)
			cancel()
			if terr != nil {
				p.logf("dsh-web instance %s: upstream auth relay: %v (forwarding without cookie; upstream 401 + SPA retry recovers)", p.instanceID, terr)
			} else if pair != "" {
				if filtered == "" {
					filtered = pair
				} else {
					filtered += "; " + pair
				}
			}
		}
		if filtered == "" {
			req.Header.Del("Cookie")
		} else {
			req.Header.Set("Cookie", filtered)
		}
		// The fence rejects an Origin that differs from the (rewritten)
		// Host; the browser's Origin names the PROXY origin, so it must
		// go. Absent Origin is fine.
		req.Header.Del("Origin")
		// Referer likewise: after the token-strip 302 the browser's
		// same-origin follow-ups carry
		// `Referer: http://<proxy>/?token=<mw_token>` — the full URL of
		// the first navigation, credential included. The dsh subprocess
		// must never see it (same leak class as ?token= and mw_token).
		req.Header.Del("Referer")
	}

	// THE response chain — always installed, steps run in order and
	// each no-ops when its precondition does not hold (modifyResponse):
	// 401 invalidation, upstream Set-Cookie stripping, session/create
	// tee, and HTML shim injection. New response-side behavior composes
	// by appending a guarded step there.
	proxy.ModifyResponse = p.modifyResponse

	proxy.ErrorHandler = func(w http.ResponseWriter, req *http.Request, err error) {
		// httputil.ReverseProxy only calls ErrorHandler before headers
		// were written for non-streaming copies; for streaming copies
		// (SSE / event-stream Accept) the stdlib already aborts the
		// connection (shouldPanicOnCopyError → http.ErrAbortHandler).
		// The remaining trap: a non-streaming copy that dies mid-body —
		// headers are on the wire, so a 502 is impossible. Abort the
		// connection instead so the browser fails loud rather than
		// hanging on a truncated response.
		if tr, ok := w.(*headerTrackRW); ok && tr.wroteHeader {
			panic(http.ErrAbortHandler)
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "dsh server unreachable",
		})
	}

	proxy.ServeHTTP(&headerTrackRW{ResponseWriter: w}, r)
}

// modifyResponse is the reverse proxy's single ordered response chain.
// Every step is guarded and no-ops when its precondition does not hold,
// so new steps compose by appending here.
func (p *proxyHandler) modifyResponse(resp *http.Response) error {
	// (1) The upstream rejected the relayed cookie (secret rotation,
	// restart, expiry): drop the cached dsh-auth-* so the NEXT request
	// re-mints. Nil-safe; Invalidate no-ops on a disabled (legacy)
	// relay.
	if resp.StatusCode == http.StatusUnauthorized && p.auth != nil {
		p.auth.Invalidate()
	}
	// (2) The browser must never carry upstream credentials: strip any
	// upstream-planted dsh-auth-* Set-Cookie (defense in depth — the
	// token exchange answer itself is never proxied).
	stripUpstreamAuthSetCookies(resp.Header)
	// (3) session/create carries the new session id in its response
	// VALUE ({sessionId, agentPreset?} — upstream
	// sessionCreateValueSchema), not the request body. Tee the (tiny)
	// response so the id lands in the session watch's own-attribution
	// (sessionwatch.go). The path is the 0.2.x slash-style endpoint
	// `/api/session/create` (verified against 0.2.0-rc.2; the dotted
	// `/api/session.create` of 0.1.x 404s there).
	if req := resp.Request; req != nil && req.Method == http.MethodPost && req.URL.Path == "/api/session/create" {
		resp.Body = &sessionCreateBody{
			ReadCloser: resp.Body,
			mark:       p.h.markOwnSession,
		}
	}
	if p.bridge == nil || resp.StatusCode != http.StatusOK || resp.Request == nil ||
		resp.Request.Method != http.MethodGet ||
		(resp.Request.URL.Path != "/" && resp.Request.URL.Path != "/index.html") ||
		!strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		return nil
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		p.logf("dsh-web instance %s: refusing bridge shim injection into encoded HTML response (%s)", p.instanceID, encoding)
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil {
		return fmt.Errorf("read HTML for bridge injection: %w", err)
	}
	_ = resp.Body.Close()
	if len(body) > 2<<20 {
		return fmt.Errorf("HTML for bridge injection exceeds 2 MiB")
	}
	const script = `<script src="/__mw/dsh-bridge.js"></script>`
	lower := strings.ToLower(string(body))
	if index := strings.Index(lower, "</head>"); index >= 0 {
		body = append(append(append([]byte{}, body[:index]...), script...), body[index:]...)
	} else {
		body = append([]byte(script), body...)
	}
	resp.Header.Del("Content-Length")
	resp.ContentLength = -1
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return nil
}

// stripUpstreamAuthSetCookies drops Set-Cookie headers whose cookie
// name carries the upstream browser-auth prefix (auth.go); other
// Set-Cookie headers pass through untouched.
func stripUpstreamAuthSetCookies(hdr http.Header) {
	vals := hdr.Values("Set-Cookie")
	if len(vals) == 0 {
		return
	}
	kept := make([]string, 0, len(vals))
	for _, v := range vals {
		pair, _, _ := strings.Cut(v, ";")
		name, _, _ := strings.Cut(strings.TrimSpace(pair), "=")
		if strings.HasPrefix(name, "dsh-auth-") {
			continue
		}
		kept = append(kept, v)
	}
	if len(kept) == 0 {
		hdr.Del("Set-Cookie")
		return
	}
	hdr["Set-Cookie"] = kept
}

// headerTrackRW records whether the response headers have been written
// (WriteHeader, or an implicit 200 from the first Write). Used by the
// ErrorHandler above to distinguish "upstream unreachable" (502 is
// possible) from "upstream died mid-body" (abort the connection).
// Unwrap keeps http.ResponseController's Hijack / Flush paths working
// (the WebSocket upgrade needs the raw conn).
type headerTrackRW struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *headerTrackRW) WriteHeader(code int) {
	if !w.wroteHeader {
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *headerTrackRW) Write(b []byte) (int, error) {
	w.wroteHeader = true // implicit 200
	return w.ResponseWriter.Write(b)
}

func (w *headerTrackRW) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// sessionCreateBody tees the session/create response stream and parses
// the RPC envelope once the stream ends, marking the created session id
// as owned by this instance (sessionwatch.go). The body is tiny (an
// envelope carrying a session id), so buffering is harmless and the
// tee is transparent to the client.
type sessionCreateBody struct {
	io.ReadCloser
	buf  bytes.Buffer
	once sync.Once
	mark func(sessionID string)
}

func (b *sessionCreateBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.buf.Write(p[:n])
	}
	if err != nil {
		b.finish()
	}
	return n, err
}

func (b *sessionCreateBody) finish() {
	b.once.Do(func() {
		var env struct {
			Result struct {
				Value struct {
					SessionID string `json:"sessionId"`
				} `json:"value"`
			} `json:"result"`
		}
		if json.Unmarshal(b.buf.Bytes(), &env) == nil && env.Result.Value.SessionID != "" {
			b.mark(env.Result.Value.SessionID)
		}
	})
}

// checkToken validates the myworktree token: ?token= query or the
// mw_token cookie. On a query-token success it syncs the cookie so
// subsequent same-origin requests (and WebSocket upgrades, which carry
// cookies) authenticate without the token in the URL — ServeHTTP then
// redirects the first navigation to a token-free URL. The query token
// itself is stripped by the Director before forwarding.
//
// The value it compares against is the shared authn centre's CURRENT
// snapshot through cfg.ClientToken (T40, PLAN §5.C.3 第 1 条) — never
// cfg.AuthToken, the startup snapshot / explicit -auth value the gate used
// to hold. The bridge answers from memory, so this hot path adds no file
// I/O (§2.2 第 4 条); it also publishes nothing and registers nothing, the
// authority's own refresh loop and generation bump stay in internal/app.
//
// Return value is the HTTP status the caller must answer with;
// http.StatusOK means "passed". The classification matches the main site
// (§2.1 状态矩阵) except for the empty-token row, which is a deliberate
// divergence (see ProxyConfig.ClientToken):
//
//   - no bridge, or loadOK=false → 503: the current token is UNKNOWN, and
//     "unknown" is never answered as "invalid" (401) nor bypassed with the
//     last successfully loaded token;
//   - dynamic token empty while RequireToken=true → 401, even for an empty
//     presented token: the remote embed never runs unauthenticated;
//   - anything else → exact raw constant-time comparison, so a rotated
//     token authenticates and the superseded one 401s.
func (p *proxyHandler) checkToken(w http.ResponseWriter, r *http.Request) int {
	token := r.URL.Query().Get("token")
	if token == "" {
		if c, err := r.Cookie("mw_token"); err == nil {
			token = c.Value
		}
	}
	if p.cfg.ClientToken == nil {
		return http.StatusServiceUnavailable // no authority: unknown, not unauthorized
	}
	current, loadOK := p.cfg.ClientToken()
	if !loadOK {
		return http.StatusServiceUnavailable
	}
	// Emptiness is judged like the main site's (authn.IsTokenEmpty's
	// TrimSpace rule), the comparison below is raw and exact.
	if strings.TrimSpace(current) == "" {
		return http.StatusUnauthorized
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(current)) != 1 {
		return http.StatusUnauthorized
	}
	if r.URL.Query().Get("token") != "" {
		http.SetCookie(w, &http.Cookie{
			Name:     "mw_token",
			Value:    token,
			Path:     "/",
			MaxAge:   86400,
			SameSite: http.SameSiteLaxMode,
			HttpOnly: true,
			Secure:   p.cfg.TLSCert != "",
		})
	}
	return http.StatusOK
}

// CheckTokenGate is the narrow test seam of T41-B1 (arbitration R2-F5): it
// delegates VERBATIM to checkToken — the REAL gate — so the internal/app
// iframe_src seam test drives the actual gate code path (classification,
// cookie sync, constant-time compare) instead of replicating its logic.
// Production never calls this; the only production entry to checkToken stays
// ServeHTTP. It follows the same pattern as the T28 F3 observation seam:
// a named seam beats a fixture that re-implements the thing it tests.
func (cfg ProxyConfig) CheckTokenGate(w http.ResponseWriter, r *http.Request) int {
	return (&proxyHandler{cfg: cfg}).checkToken(w, r)
}

// loopbackClient reports whether the request's remote address is a
// loopback address (the client is on the same machine and therefore
// inside the main UI's loopback trust zone).
func loopbackClient(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// observeBody reads the RPC body, classifies it against the worktree,
// records the scope state, and marks write-driving session ids as
// "ours" in the shared session watch (they are excluded from the
// foreign-active advisory). The body is always restored for forwarding
// (the stream was consumed). A body that cannot be read or exceeds the
// cap is NOT observed and the request is passed through unchanged as
// far as possible (a read failure means the request stream is broken;
// the upstream will see a short body and error).
func (p *proxyHandler) observeBody(r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxScopeBodyBytes+1))
	if err != nil {
		return
	}
	if len(body) > maxScopeBodyBytes {
		// Oversized: not a plausible RPC envelope. Stitch the buffered
		// prefix back onto the untouched tail so the upstream receives
		// the request exactly as sent (no truncation).
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	// Foreign-activity attribution (sessionwatch.go): only methods
	// that DRIVE the session (mutate its log) count as our own writes.
	// Read-only methods (session/list, session/search, session/page,
	// session/projections, session/modelCatalog — session/follow and
	// session/control are streams, not writes) are deliberately
	// excluded — opening a session does not write, and marking it
	// would wrongly suppress the warning for a session a terminal dsh
	// is actively writing.
	for _, id := range ownSessionIDsInBody(body) {
		p.h.markOwnSession(id)
	}

	st, ok := classifyRPCBody(body, p.worktree, p.worktreeWorkspaceID())
	if !ok {
		return
	}
	if p.tracker != nil {
		p.tracker.Record(p.instanceID, st)
	}
}

// ownSessionWriteMethods are the session/* RPCs that mutate the
// session log (dsh single-writer model): traffic on these means THIS
// instance is the writer. session/create is handled via its response
// (sessionCreateBody above) because the id lives in the value.
//
// NAMES + SHAPES are the dsh 0.2.x wire (verified against 0.2.0-rc.2):
// endpoint segments are `<namespace>/<method>` — the subagent namespace
// is PLURAL (`subagents/prompt`) — and the ids live under
// payload.args.request, not directly in payload.
var ownSessionWriteMethods = map[string]bool{
	"session/prompt":      true,
	"session/cancel":      true,
	"session/fork":        true,
	"session/rename":      true,
	"session/selectModel": true,
	"session/attachment":  true,
	"session/updateQueue": true,
	"subagents/prompt":    true, // args.request carries parentSessionId + childSessionId
}

// ownSessionIDsInBody extracts the session ids of a write-driving RPC
// envelope (dsh 0.2.x): payload.args.request.sessionId for session.*
// methods, and both parentSessionId / childSessionId for
// subagents/prompt.
func ownSessionIDsInBody(body []byte) []string {
	var env rpcEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil
	}
	if env.Type != "client-request" || !ownSessionWriteMethods[env.Method] {
		return nil
	}
	if env.Method == "subagents/prompt" {
		var req struct {
			ParentSessionID string `json:"parentSessionId"`
			ChildSessionID  string `json:"childSessionId"`
		}
		if !decodeArgsRequest(env.Payload, &req) {
			return nil
		}
		return []string{req.ParentSessionID, req.ChildSessionID}
	}
	var req struct {
		SessionID string `json:"sessionId"`
	}
	if !decodeArgsRequest(env.Payload, &req) {
		return nil
	}
	return []string{req.SessionID}
}

// decodeArgsRequest unwraps the dsh 0.2.x payload envelope
// {"args":{"request":{…}}} into dst. Every 0.2 verb that takes one
// object argument nests it there — upstream rejects anything else
// ("Remote payload must contain exactly one plain-object args field",
// observed live on 0.2.0-rc.2), so there is no legacy shape to fall
// back to. A `null` request is treated as ABSENT: `"null"` is 4 bytes,
// so the emptiness check alone would wave it through, and unmarshalling
// "null" into a struct is a documented silent no-op returning nil —
// without this guard a `request:null` envelope would decode "successfully"
// into an all-zero dst and be classified/marked on nothing.
func decodeArgsRequest(payload json.RawMessage, dst any) bool {
	var wrap struct {
		Args struct {
			Request json.RawMessage `json:"request"`
		} `json:"args"`
	}
	if json.Unmarshal(payload, &wrap) != nil {
		return false
	}
	req := bytes.TrimSpace(wrap.Args.Request)
	if len(req) == 0 || bytes.Equal(req, []byte("null")) {
		return false
	}
	return json.Unmarshal(req, dst) == nil
}

// worktreeWorkspaceID reads the worktree's own workspace id learned by
// the bootstrap (may still be empty while bootstrap is in flight).
func (p *proxyHandler) worktreeWorkspaceID() string {
	p.h.mu.Lock()
	defer p.h.mu.Unlock()
	return p.h.blob.WorkspaceID
}

// rpcEnvelope is the wire form of a client request (upstream
// rpc.schema.ts): {type:'client-request', rpcId, method, payload}. On
// dsh 0.2.x `method` is a `<namespace>/<method>` endpoint segment and
// `payload` nests the verb's argument(s) under args.request.
type rpcEnvelope struct {
	Type    string          `json:"type"`
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload"`
}

// classifyRPCBody parses a client-request envelope and classifies the
// workspace/session targets against the instance worktree. Non-RPC
// bodies and irrelevant methods are ignored (ok=false).
//
// dsh 0.2.x wire (verified live on 0.2.0-rc.2): the methods are
// `workspace/create` / `session/create`, and the directory / workspace
// target rides at payload.args.request.{path,cwd,workspaceId} — the
// 0.1.x dotted names with a flat payload carry nothing here and fall
// through unrecorded.
func classifyRPCBody(body []byte, worktree, worktreeWorkspaceID string) (ScopeState, bool) {
	var env rpcEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return ScopeState{}, false
	}
	if env.Type != "client-request" {
		return ScopeState{}, false
	}
	switch env.Method {
	case "workspace/create":
		var req struct {
			Path string `json:"path"`
		}
		if !decodeArgsRequest(env.Payload, &req) || req.Path == "" {
			return ScopeState{}, false
		}
		return classifyRPC(worktree, worktreeWorkspaceID, req.Path, "")
	case "session/create":
		var req struct {
			Cwd         string `json:"cwd"`
			WorkspaceID string `json:"workspaceId"`
		}
		if !decodeArgsRequest(env.Payload, &req) {
			return ScopeState{}, false
		}
		return classifyRPC(worktree, worktreeWorkspaceID, req.Cwd, req.WorkspaceID)
	default:
		return ScopeState{}, false
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
