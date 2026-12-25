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

	"myworktree/internal/authn"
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
	// T12a (§6.B 第 3 条): the former AuthToken startup-snapshot field is
	// REMOVED. Its last reader disappeared with T41, and under the
	// per-process token store a startup snapshot would be a stale second
	// truth — the gate and iframe_src read the ClientToken bridge below.
	// ClientToken is the gate's ONLY client-token source (T40, PLAN §5.C.3
	// 第 1 条, §2.2 第 1/2/4 条): the narrow bridge to the daemon-wide authn
	// centre installed by internal/app at the dsh injection point. It reports
	// the centre's CURRENT in-memory snapshot, so the hot request path performs
	// no file I/O at all — the single 1-second poller behind the centre is
	// what makes a rotation by another process visible, and the detection
	// ceiling is that polling interval plus scheduling slack (§2.2 第 2/4 条).
	//
	// The two answers map onto the same error classification as the main site
	// (§2.1 状态矩阵; the empty-token row was the T40 divergence and stopped
	// being one when T13 retired the main site's pass-through):
	//   - loadOK=false — the centre last saw a read/parse failure, so the
	//     current token is UNKNOWN: a new non-loopback session answers 503 and
	//     the last successfully loaded token is deliberately NOT reused to let
	//     it through; connections already established are untouched, because
	//     the gate runs at session entry only;
	//   - loadOK=true + empty token — the remote gate stays CLOSED: 401 for a
	//     non-loopback client, whatever is presented; since T13 (#139 §2.2)
	//     the main site rejects the empty-token state too, so an embedded
	//     cross-origin surface never runs unauthenticated just because the
	//     process token state happens to be empty. Pinned on its own by
	//     TestProxyTokenGateEmptyTokenKeepsRemoteClosed;
	//   - loadOK=true + non-empty token — exact raw comparison against the
	//     presented ?token= / mw_token cookie, so a rotation makes the new
	//     token work and the old one 401 without any restart.
	//
	// R2-F1 adds the GENERATION to that one answer: the bridge is a single
	// Snapshot read, so the token the gate compares and the authGen the
	// connection must bind to come from the SAME read of the centre — the
	// generation is then handed to RemoteBind verbatim. That closes the window
	// the pre-R2 seam left open: reading the token here and the generation
	// again inside the bind was two reads, and a rotation landing between them
	// bound a superseded credential at the NEW generation, which the next bump
	// alone would then end. One read, one generation, one bind: no window.
	//
	// nil means "no authority wired" — a hand-assembled fixture, never
	// production, where app.New always installs the bridge. Unknown is then
	// reported as unknown (503); there is no startup-snapshot fallback any
	// more (the AuthToken field was removed with T12a). loopbackClient
	// bypasses the gate in every one of these states.
	ClientToken func() (token string, gen uint64, loadOK bool)
	// RemoteBind is the T42 bridge into the daemon-wide auth centre's
	// connection ledger (PLAN §5.C.3 第 1/3 条, §2.2 第 7 条; VALIDATION.md
	// T31/T32 承接): installed by internal/app at the SAME dsh injection point
	// as ClientToken. It registers AT THE GENERATION IT IS GIVEN — the one the
	// gate just compared against (R2-F1) — and hands back the revocation
	// channel plus the symmetric unregister. The proxy CONSUMES the channel: it
	// owns no authority, publishes nothing and polls nothing (§2.2 第 4 条).
	//
	// Contract on the implementation (all three clauses are load-bearing):
	//   - Register(gen, …) verbatim: no second Snapshot, no clamp of gen up or
	//     down, no retry on refusal. Re-reading the centre here would put the
	//     two reads back and reopen the R2-F1 window; clamping would silently
	//     turn a refusal into an acceptance; retrying would fight §2.2 第 7 条,
	//     which is authn's decision to make inside its own critical section.
	//   - refusal (ErrStaleGeneration / ErrRegistryStopped) MUST answer with an
	//     ALREADY CLOSED channel, never a live one and never nil: the proxy
	//     below checks that channel non-blockingly before it arms anything and
	//     answers 401 (R2-F2), so a closed channel IS the fail-closed signal.
	//   - the channel is closed at most once, by the revocation or by that
	//     refusal, and never by unregister.
	//
	// Why a bind here at all, when T32/opencode only READS a channel: the
	// opencode proxy lives behind the main mux, so withAuth has already bound
	// its request and app.AuthRevokeNotify(r)/AuthRequestContext(r) answer on
	// the spot. This proxy owns its OWN per-instance listener and its own token
	// gate (checkToken below), and its requests never traverse that middleware —
	// there is NO binding on the request to read, and the generation a remote
	// request authenticated at would never enter the ledger at all: a token
	// rotation could revoke nothing, because nothing knows the connection exists.
	// So the bind happens where the gate happens, with the gate's generation.
	//
	// The install seam is this ProxyConfig field, NOT opencode's package-level
	// SetAuthBridge: same reason as T40 chose the ClientToken field — the bridge
	// rides ProxyConfig → ProxyStarterFn snapshot → handler.cfg, so there is no
	// package global, no install-order constraint between two Servers'
	// construction, and no last-installer-wins ambiguity when a process hosts
	// more than one Server.
	//
	// nil means "no authority wired" (a hand-assembled fixture; production
	// app.New always installs): every request then takes the untouched pre-T42
	// path — no ledger entry, no forwarder goroutine, no wrapper.
	// Loopback clients NEVER call this (loopback 不登记, T42 卡): they bypass
	// the gate above, so the bridge is only consulted inside that gate.
	//
	// revoke == nil ⇒ unbound/transparent. unregister is nil-safe and MUST run
	// when the request returns — otherwise every authenticated remote request
	// leaks one live ledger entry (and, once T45 gives it an expiry, a timer).
	//
	// T45 adds the SECOND parameter, the session's absolute expiry, and keeps
	// the T19 shape of the main site's authBindRemoteRequestContext verbatim:
	//   - zero expiry — a master-token query request: plain Register, retired
	//     by authGen alone, no timer (§2.5 第 4 条);
	//   - non-zero expiry — a dsh lease session (query bootstrap or cookie):
	//     RegisterExpiring, so the registry arms ONE server-side timer at the
	//     lease's absolute deadline and the connection ends there even with no
	//     traffic and an unchanged master token (§5.F 第 4/5 条). The expiry is
	//     the verified lease's own, copied from the claims that authenticated —
	//     never recomputed, never extended: the dsh session inherits the MAIN
	//     lease's deadline and cannot renew it (禁止项 "不把主站固定会话续成
	//     新 24h"). The closed channel this produces is the same datum a
	//     revocation closes, so expiry and revoke share the single idempotent
	//     both-ends teardown of T42/T43 (proxy WS/SSE cancel, bridge close).
	RemoteBind func(gen uint64, expiry time.Time) (revoke <-chan struct{}, unregister func())
	// LeaseClock is the injected clock of the gate's lease verification
	// (authn.Clock, T15 seam): nil means the real clock, which is what
	// app.New installs by leaving it zero. Tests inject a fake to pin the
	// remaining MaxAge of the minted cookie and the exact expiry boundary
	// (§5.F 第 1/5 条). It is consulted ONLY inside the lease verification
	// below, never for anything else.
	LeaseClock authn.Clock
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

// legacyTokenCookie is the pre-T45 browser cookie that used to carry the raw
// master token on this origin (§5.F 第 2/5 条). The gate never authenticates
// on it any more; every verified dsh lease navigation clears it on the
// matching Path as a best-effort cleanup, exactly as the main site's T16 mint
// does, and a cleanup failure can never block the new session.
const legacyTokenCookie = "mw_token"

// ProxyStarterFn returns the ProxyStarter implementation for this
// driver: it starts the per-instance listener (bound per Driver.Proxy)
// once the upstream listening address is known (called by
// pumpAndWatch). app.New assigns it to Driver.ProxyStarter.
func (d *Driver) ProxyStarterFn() func(h *Handle, upstreamHost, upstreamPort string) (string, string, func(), error) {
	cfg := d.Proxy
	logger := d.Logger
	return func(h *Handle, upstreamHost, upstreamPort string) (string, string, func(), error) {
		host, port, closeFn, err := startProxyListener(h, cfg, upstreamHost, upstreamPort, d.Tracker, logger)
		if err != nil || closeFn == nil {
			return host, port, nil, err
		}
		// Keep the external func() contract; record the real close
		// error on the handle so Stop/wait can surface it (F05).
		return host, port, h.wrapProxyClose(closeFn), nil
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

func startProxyListener(h *Handle, cfg ProxyConfig, upstreamHost, upstreamPort string, tracker *ScopeTracker, logger *log.Logger) (string, string, func() error, error) {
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
	closeFn := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		// Shutdown closes the listener itself; a follow-up ln.Close
		// only reports "use of closed network connection".
		err := srv.Shutdown(ctx)
		_ = ln.Close()
		return err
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
	// revoked/unregister carry the T42 generation registration of THIS request
	// (see ProxyConfig.RemoteBind). Both stay nil on every unbound path —
	// loopback (the gate below is skipped), RequireToken=false and an unwired
	// bridge — and nil is inert everywhere downstream.
	var revoked <-chan struct{}
	var unregister func()
	// expiry is the T45 absolute deadline of the session the gate just
	// authenticated: the verified dsh lease's own expiry, or the zero time for a
	// master-token query request. It is only ever forwarded verbatim to
	// RemoteBind below (T19 shape) — never recomputed, never extended.
	var expiry time.Time
	// Token gate (remote mode): validate before any byte is forwarded.
	// Loopback clients skip the gate — the same trust model as the main
	// UI's loopback bypass (a local browser must reach the embed even
	// when the proxy binds the main listener's non-loopback host).
	// checkToken decides against the shared dynamic token source, never
	// against the startup snapshot (T40), and answers 503 when that source
	// last failed to load — a transient config error is not a bad credential.
	if p.cfg.RequireToken && !loopbackClient(r) {
		status, gen, exp := p.checkToken(w, r)
		expiry = exp
		switch status {
		case http.StatusOK:
			// Authenticated: fall through to the token-free redirect below.
		case http.StatusServiceUnavailable:
			writeJSON(w, status, map[string]string{"error": "auth config unavailable"})
			return
		default: // 401 — mismatch, empty presented token, or empty dynamic token
			writeJSON(w, status, map[string]string{"error": "unauthorized"})
			return
		}
		// The gate passed at the centre's CURRENT generation — that is exactly
		// the moment the connection must enter the ledger (T42 卡 "登记远程请求
		// 代际"; §2.2 第 7 条): before this line nothing knew the connection
		// existed, so a rotation could not end it; after it, revoke reaches both
		// ends through the channel below. Loopback never reaches here, so
		// loopback is never registered (T42 卡). unregister runs when THIS
		// request returns — a plain detach, never a listener close, never a
		// Shutdown, never markProxyDead (T42/PLAN §5.C.3 第 5 条禁止项): the
		// instance and its per-instance listener outlive every revoked
		// connection (D2/§2.3 实例存活 DoD).
		if p.cfg.RemoteBind != nil {
			// THE gate's generation goes in verbatim (R2-F1): same read that
			// authenticated, same ledger entry. Nothing on this line re-reads,
			// clamps or retries — see the ProxyConfig.RemoteBind contract.
			// `expiry` rides along as the T19 second argument: zero for a
			// master-token query request, the verified lease's absolute deadline
			// for a lease session (§5.F 第 3/4/5 条).
			revoked, unregister = p.cfg.RemoteBind(gen, expiry)
			defer func() {
				if unregister != nil {
					unregister()
				}
			}()
			// R2-F2 fail-closed: a bind that was REFUSED comes back on an
			// already-closed channel. The check happens here, BEFORE anything is
			// armed — no forwarder, no revocable wrapper, and above all no
			// upstream request — so a refused generation never forwards a single
			// byte. The answer is the gate's own 401 shape, because a generation
			// revoked between the snapshot and this bind is exactly "旧代际不得
			// 继续访问" (§2.2 第 7 条), and the deferred unregister above still
			// runs (it is a nil-handle no-op on a refused bind).
			select {
			case <-revoked:
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
				return
			default:
			}
		}
	}

	// A query credential is only ever valid for the FIRST navigation.
	// T45 (PLAN §5.F 第 5 条): the first navigation's credential is now the
	// one-shot dsh lease `?mw_lease=` the main site mints from its own main
	// lease; the legacy `?token=` stays a direct-API credential that never
	// mints a cookie. On a verified query lease checkToken has already planted
	// the proxy-origin HttpOnly mw_dsh_<audience>_lease cookie, so the proxy
	// redirects to the credential-free URL: the embedded document never retains
	// a lease or the master token in its own location.search, and the follow-up
	// navigation rides the cookie (ARCHITECTURE §9 checklist). A token-bearing
	// GET/HEAD MUST still 302 to the token-free address — that Location carries
	// neither token nor lease and sets no cookie, and the redirected request may
	// then 401 for want of a lease, which is the documented outcome. Non-GET
	// requests never carry the credential (the SPA does not know it).
	if p.cfg.RequireToken && (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		(r.URL.Query().Has("token") || r.URL.Query().Has(authq.LeaseQueryParam)) {
		u := *r.URL
		u.RawQuery = authq.StripToken(r.URL.RawQuery)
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
		// T43: the bridge rides THIS request's registration. The dispatch sits
		// inside the gate above, so the generation a `mwbridge=1` connection
		// authenticated at is already in the ledger and the channel it came back
		// on is handed over verbatim — no second bind, no second read, and the
		// deferred unregister above still runs when the hijacked downlink ends
		// (serveDownlink blocks in pump for the life of the conn, which is what
		// makes register/unregister symmetric here). nil on every unbound path
		// (loopback, RequireToken=false, unwired bridge) keeps today's exact lifetime.
		p.bridge.serveHTTP(w, r, revoked)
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
		// Never forward myworktree's auth query (?token= / ?mw_lease=)
		// upstream: it is a credential leak to the dsh subprocess. authq is
		// the single shared stripping path for every proxy and covers the
		// lease parameter alongside the master token (§5.F 第 9 条).
		req.URL.RawQuery = authq.StripToken(req.URL.RawQuery)
		// Same for cookies, now through the SAME shared filter (§5.F 第 9 条,
		// T18 authq.StripMyworktreeCookies): every myworktree cookie — the
		// legacy mw_token and every mw_<purpose>_<audience>_lease including this
		// proxy's own mw_dsh_<audience>_lease — is removed, every other cookie
		// survives in its original order, and an emptied header is deleted as a
		// whole header. The dsh subprocess therefore never sees a myworktree
		// credential of any kind. Additionally strip any browser-sent dsh-auth-*:
		// upstream credentials come ONLY from the relay below — a
		// browser-carried one is stale at best, forged at worst.
		authq.StripMyworktreeCookies(req.Header)
		filtered := ""
		if cookieHdrs := req.Header.Values("Cookie"); len(cookieHdrs) > 0 {
			kept := make([]string, 0, len(cookieHdrs))
			for _, hdr := range cookieHdrs {
				parts := make([]string, 0, 4)
				for _, part := range strings.Split(hdr, ";") {
					name, _, _ := strings.Cut(strings.TrimSpace(part), "=")
					if strings.HasPrefix(name, "dsh-auth-") {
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
		//
		// T42: the writer handed back here is the writer ServeHTTP passed in,
		// which on a bound REMOTE request is the T31 revocable wrapper with the
		// tracker inside it — so the tracker is found through the Unwrap chain
		// instead of by a bare type assertion, and the mid-body abort keeps
		// working on both the wrapped and the untouched path.
		if tr := findHeaderTracker(w); tr != nil && tr.wroteHeader {
			panic(http.ErrAbortHandler)
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"error": "dsh server unreachable",
		})
	}

	// T42 (T30 承接清单, PLAN §5.C.3 第 1/3 条): both ends of every proxied
	// connection of a REMOTE authenticated request. The shape is T32's verbatim
	// (opencode_web/proxy.go): an unbound request (revoked == nil — loopback,
	// RequireToken=false, unwired bridge) takes the untouched pre-T42 path with
	// no wrapper and no goroutine.
	//
	// Plain SSE / streaming: revoke → cancel → the ReverseProxy stops copying and
	// the stdlib closes BOTH ends (T30 q1: same millisecond; q3/q8: upstream
	// side ends through the transport close). The forwarder waits on two
	// channels with no ticker, and the deferred cancel below is its stop signal,
	// so it cannot outlive the request it was armed for.
	//
	// Upgrade: the 101 path is the half the stdlib cannot cover — after the
	// hijack the pumps write on the raw conn, and a downstream that stopped
	// reading parks the handler in a Write no cancel can interrupt (T30 q4, the
	// recorded gap ⑤). The T31 helper captures the conn Hijack actually handed
	// out through this writer's Unwrap chain and Closes it idempotently once on
	// revocation (T30 q4b), while Flush/Hijack/ReadFrom/Unwrap stay intact.
	//
	// ⑦ (plain SSE stalled under SetWriteDeadline) stays deliberately unrung
	// here: dsh's proxy sets no write deadline and must not acquire the main
	// site's 15s SSE semantics (T26). A stalled PLAIN stream therefore ends on
	// cancel as long as the copy loop is still running; if the copy itself is
	// parked on a full socket toward a downstream that never reads, that is the
	// T30 Q4 gap, which the capture above only closes for HIJACKED conns —
	// registered as a gap, not as coverage.
	// The tracker is built ONCE and is the inner writer on BOTH paths, so the
	// chain is Revocable → headerTrackRW → w when bound and headerTrackRW → w
	// when unbound. The order is a decision, not an accident:
	//   - the tracker must stay INSIDE whatever the ReverseProxy is handed, or
	//     ErrorHandler's findHeaderTracker cannot reach it and the mid-body
	//     abort silently degrades into a 502 written after headers are already
	//     on the wire (the regression this shape had: wrapping the raw w
	//     dropped the tracker out of the chain entirely);
	//   - the T31 wrapper stays OUTERMOST so every capability the ReverseProxy
	//     asks of its writer — Flush, Hijack, ReadFrom — passes through the one
	//     object that captures the hijacked conn, which is exactly the audited
	//     T32 shape where RevocableResponseWriter is what proxy.ServeHTTP gets.
	track := &headerTrackRW{ResponseWriter: w}
	rw, serveReq := http.ResponseWriter(track), r
	if revoked != nil {
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			select {
			case <-revoked:
				cancel()
			case <-ctx.Done():
			}
		}()
		rw = authn.NewRevocableResponseWriter(track, ctx, revoked)
		serveReq = r.WithContext(ctx)
	}

	proxy.ServeHTTP(rw, serveReq)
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

// findHeaderTracker walks the Unwrap chain for the headerTrackRW of this
// response (T42). It exists because ServeHTTP passes the tracker INSIDE the T31
// revocable wrapper on a bound remote request, while an unbound request still
// hands the tracker over directly: a bare type assertion would silently lose the
// mid-body abort decision on exactly the wrapped path, and a revoked stream that
// died after its headers were on the wire would hang the browser on a truncated
// body instead of failing loud. The walk is the same chain http.ResponseController
// walks; it is the only way to reach a field of a wrapper the stdlib itself only
// reaches by unwrapping.
func findHeaderTracker(w http.ResponseWriter) *headerTrackRW {
	// R1-F2: a writer whose Unwrap returns itself (or a two-node cycle) would
	// spin here forever inside an error path, so the walk is bounded by the
	// writers it has already seen. A chain this long is a caller bug, and
	// giving up on it means the tracker was not installed — the honest answer
	// is then "no tracker", the same as a chain that simply never had one.
	seen := make(map[http.ResponseWriter]bool, 4)
	for w != nil && !seen[w] {
		seen[w] = true
		if tr, ok := w.(*headerTrackRW); ok {
			return tr
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = u.Unwrap()
	}
	return nil
}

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

// checkToken is the proxy's own credential gate (T45 rewrite, PLAN §5.F 第 5
// 条). It accepts, in order:
//
//	(1) a dsh lease — the one-shot ?mw_lease= of the first navigation, or the
//	    mw_dsh_<audience>_lease cookie it planted; both must verify under the
//	    CURRENT master token, for THIS process's audience and the dsh purpose, on
//	    the injected lease clock. A verified query lease on a GET/HEAD plants the
//	    cookie (and ServeHTTP immediately 302s to the credential-free URL); a
//	    verified cookie lease answers without any Set-Cookie, so the session can
//	    never renew its own deadline;
//	(2) the legacy query master token, for direct API clients: it authenticates
//	    the request constant-time until revoked, and plants nothing at all.
//
// Anything else — no credential, the legacy mw_token COOKIE, a main/portal lease,
// another daemon's lease, a forged, tampered or expired lease, a wrong purpose or
// audience — is 401. No Bearer header is consulted anywhere.
//
// The master token it verifies against is the shared authn centre's CURRENT
// snapshot through cfg.ClientToken (T40, PLAN §5.C.3 第 1 条) — never a
// startup snapshot / explicit -auth copy, a field the T12a per-process token
// store removed outright. The bridge answers from memory, so this hot path
// adds no file I/O
// (§2.2 第 4 条); it also publishes nothing and registers nothing, the
// authority's own refresh loop and generation bump stay in internal/app. The
// token and the lease never leave this function: they are not logged, not put
// in an error, not forwarded (§2.2 第 8 条).
//
// Return values are the HTTP status the caller must answer with (http.StatusOK
// means "passed"), the centre generation to bind at, and the session's absolute
// expiry — the verified lease's own, or the zero time for a master-token request,
// which is exactly what selects Register versus RegisterExpiring at RemoteBind
// (T19 shape, §5.F 第 3/4 条). The classification otherwise matches the main
// site, including the empty-token row, where both gates now fail closed (see
// ProxyConfig.ClientToken):
//
//   - no bridge, or loadOK=false → 503: the current token is UNKNOWN, and
//     "unknown" is never answered as "invalid" (401) nor bypassed with the
//     last successfully loaded token;
//   - dynamic token empty while RequireToken=true → 401, even for an empty
//     presented credential: the remote embed never runs unauthenticated;
//   - anything else → the lease/token verdict above.
func (p *proxyHandler) checkToken(w http.ResponseWriter, r *http.Request) (int, uint64, time.Time) {
	if p.cfg.ClientToken == nil {
		return http.StatusServiceUnavailable, 0, time.Time{} // unknown, not unauthorized
	}
	// ONE read: the key the lease verifies under, the generation the caller must
	// bind to and the trust state are the three fields of the SAME read of the
	// centre (R2-F1). The generation is not interpreted here.
	master, gen, loadOK := p.cfg.ClientToken()
	if !loadOK {
		return http.StatusServiceUnavailable, gen, time.Time{}
	}
	// Emptiness is judged like the main site's (authn.IsTokenEmpty's TrimSpace
	// rule), and an empty centre verifies nothing: the remote gate stays
	// CLOSED (§2.1 状态矩阵; the T40 divergence ended when T13 made the main
	// site fail closed too).
	if strings.TrimSpace(master) == "" {
		return http.StatusUnauthorized, gen, time.Time{}
	}

	// (1) The dsh lease is the ONLY browser credential (T45, PLAN §5.F 第 5
	// 条): the one-shot ?mw_lease= of the first navigation, and afterwards the
	// mw_dsh_<audience>_lease cookie that navigation planted. Both verify under
	// the current master token for THIS process's audience and the dsh purpose
	// only — a main or portal lease, another daemon's lease, a forged or an
	// expired lease all answer 401 (§2.5 第 4 条).
	audience := p.cfg.DaemonInstanceID
	if lease := r.URL.Query().Get(authq.LeaseQueryParam); lease != "" {
		claims, err := authn.VerifyLease(master, lease, authn.PurposeDsh, audience, p.cfg.LeaseClock)
		if err != nil {
			return http.StatusUnauthorized, gen, time.Time{}
		}
		// The cookie is planted ONLY on a navigation (GET/HEAD): a non-navigation
		// API request must not establish a browser session from a query
		// credential (§5.F 第 2 条 shape).
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			p.plantDshLeaseCookie(w, r, lease, claims.Expiry)
		}
		return http.StatusOK, gen, claims.Expiry
	}
	if name, err := authn.CookieName(authn.PurposeDsh, audience); err == nil {
		if c, cerr := r.Cookie(name); cerr == nil && c.Value != "" {
			claims, verr := authn.VerifyLease(master, c.Value, authn.PurposeDsh, audience, p.cfg.LeaseClock)
			if verr != nil {
				return http.StatusUnauthorized, gen, time.Time{}
			}
			// Deliberately NO Set-Cookie: a cookie session never renews. The
			// expiry handed back is the signed one, so the dsh session ends with
			// the MAIN lease's deadline and cannot extend it (§5.F 第 5 条
			// 禁止项 "不把主站固定会话续成新 24h").
			return http.StatusOK, gen, claims.Expiry
		}
	}

	// (2) The legacy query master token — direct API clients only, usable until
	// revoked (T40). It authenticates THIS request and plants NOTHING: no
	// cookie, no session, so it can never bootstrap the iframe; ServeHTTP still
	// 302s a token-bearing GET/HEAD to the credential-free address, where the
	// absent lease then 401s, and the document URL never keeps the token
	// (§5.F 第 5 条). The mw_token COOKIE is not consulted at all: the pre-T45
	// browser credential is not migrated and requires a fresh login (§5.F 第 2
	// 条 shape, 第 5 条). No Bearer support is added anywhere (§5.F 第 5 条).
	if tok := r.URL.Query().Get("token"); tok != "" {
		if subtle.ConstantTimeCompare([]byte(tok), []byte(master)) != 1 {
			return http.StatusUnauthorized, gen, time.Time{}
		}
		return http.StatusOK, gen, time.Time{} // zero expiry: retired by authGen alone
	}
	return http.StatusUnauthorized, gen, time.Time{}
}

// plantDshLeaseCookie writes the two Set-Cookie headers of a verified first
// navigation (PLAN §5.F 第 5 条), with the attributes of T16's
// authIssueMainLease: HttpOnly, SameSite=Lax, Secure on TLS, Path=/, and
// Max-Age = the remaining whole seconds of the lease's OWN signed expiry —
// never a fresh 24h, never recomputed from anything but the injected clock the
// verification already used. The second header is the Max-Age=0 best-effort
// clear of the legacy mw_token on the matching Path; it is a plain header write
// with no server state behind it, so it can never block the new session
// (§5.F 第 5 条). The lease value crossing into the header is the same one the
// browser just presented: the proxy mints nothing here, only replants.
func (p *proxyHandler) plantDshLeaseCookie(w http.ResponseWriter, r *http.Request, lease string, expiry time.Time) {
	name, err := authn.CookieName(authn.PurposeDsh, p.cfg.DaemonInstanceID)
	if err != nil {
		// Unreachable: VerifyLease at the call site accepted this audience.
		return
	}
	secure := p.cfg.TLSCert != "" || r.TLS != nil
	maxAge := int(expiry.Unix() - p.leaseNow().Unix())
	if maxAge <= 0 {
		// OBS-1: a remainder that collapsed to zero (the clock crossed a second
		// between the lease verification and this arithmetic, or a sub-second
		// lease) normalises to -1, which Go renders as an explicit
		// `Max-Age=0` — an instruction to delete. A literal 0 would emit NO
		// Max-Age at all and hand the browser a SESSION cookie, which outlives
		// the very lease it was minted from and is the one outcome §5.F 第 5 条
		// forbids. Fail closed toward deletion, never toward persistence.
		maxAge = -1
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    lease,
		Path:     "/",
		MaxAge:   maxAge,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   secure,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     legacyTokenCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   secure,
	})
}

// leaseNow is the gate's clock for the MaxAge arithmetic: the SAME injected
// clock the lease verification used (authn.Clock, T15), so a fake clock pins the
// verdict and the cookie's remaining lifetime together (§5.F 第 1 条).
func (p *proxyHandler) leaseNow() time.Time {
	if p.cfg.LeaseClock != nil {
		return p.cfg.LeaseClock()
	}
	return time.Now()
}

// CheckTokenGate is the narrow test seam of T41-B1 (arbitration R2-F5),
// REWRITTEN by T45 as the handoff demanded (TASK.md T41 承接 ①): the seam
// still delegates VERBATIM to the REAL gate — checkToken — so the internal/app
// iframe_src test drives the actual gate code path (lease classification,
// cookie planting, constant-time token compare) instead of replicating its
// logic, but its contract is now the lease gate: the status it answers is the
// lease gate's, and it hands back the session's absolute expiry alongside it
// (zero for a master-token query request), because that expiry is the datum
// ServeHTTP forwards to RemoteBind and a test of the src→gate→bind chain has
// to be able to see it. Production never calls this; the only production entry
// to checkToken stays ServeHTTP.
func (cfg ProxyConfig) CheckTokenGate(w http.ResponseWriter, r *http.Request) (int, time.Time) {
	status, _, expiry := (&proxyHandler{cfg: cfg}).checkToken(w, r)
	return status, expiry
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
