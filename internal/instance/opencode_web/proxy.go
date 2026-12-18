package opencode_web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
	"myworktree/internal/framework"
)

// ── batch 4a (T06 §8.1-1 / §8.2 批次4 slice 1): the served-page location proof ─
//
// Upstream v2.2.7 never REGISTERS the directory a proxy hands it: its legacy
// migration only maps directories that ALREADY exist in the project table, so a
// fresh library migrates to an EMPTY store and a library that happens to hold a
// broad row (e.g. "/") binds a FOREIGN project (T06 §8.1-1). A preseeded
// localStorage therefore proves a write happened, nothing more (§8.1-3). The one
// answer that proves this instance's directory really is a project on THIS
// upstream is GET /api/location?location[directory]=<worktree>, which echoes the
// directory upstream actually selected plus the project it belongs to — the real
// shape measured on v2.2.7 (.task-issue159-t05/fix1/location-probe.log):
//
//	{"directory":…,"project":{"id":…,"directory":…,"canonical":…}}
//
// locationProof carries that outcome into the injected page. project.canonical
// is RECORDED (the next batch has to face the canonical-vs-worktree gap of
// §8.1-2) and never applied or overwritten here. A failure is recorded honestly
// with a reason and never blocks the page.
type locationProof struct {
	OK        bool   `json:"ok"`
	Directory string `json:"directory,omitempty"`
	ProjectID string `json:"projectID,omitempty"`
	Canonical string `json:"canonical,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// Reasons a probe can fail. They are part of the served page (and of the L3
// detail), so they name what actually happened instead of a bare false.
const (
	proofReasonRequest    = "request-failed"
	proofReasonNotJSON    = "not-json"
	proofReasonOversize   = "oversized-body"
	proofReasonDirDiff    = "directory-mismatch"
	proofReasonNoProject  = "no-project-id"
	locationProofPath     = "/api/location"
	locationProofTimeout  = 5 * time.Second
	locationProofMaxBytes = 64 << 10
)

// fetchLocationProof resolves THIS instance's worktree on THIS upstream once.
// Internal Basic auth (the opencode instance token, never myworktree's own
// ?token=), Accept JSON, the caller's request context (a client that goes away
// stops the probe) plus a hard wall-clock bound and a bounded read, so a hung
// upstream cannot hold a navigation open. Read-only: nothing is posted, no
// service is started, no response is rewritten.
func fetchLocationProof(ctx context.Context, host, port, authToken, worktree string) *locationProof {
	u := "http://" + host + ":" + port + locationProofPath + "?location[directory]=" +
		strings.ReplaceAll(url.QueryEscape(worktree), "+", "%20")
	ctx, cancel := context.WithTimeout(ctx, locationProofTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return &locationProof{Reason: proofReasonRequest}
	}
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth("opencode", authToken)
	resp, err := (&http.Client{Timeout: locationProofTimeout}).Do(req)
	if err != nil {
		return &locationProof{Reason: proofReasonRequest}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &locationProof{Reason: "http-" + strconv.Itoa(resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, locationProofMaxBytes+1))
	if err != nil {
		return &locationProof{Reason: proofReasonRequest}
	}
	if len(body) > locationProofMaxBytes {
		return &locationProof{Reason: proofReasonOversize}
	}
	// Strict decode: the two fields the verdict depends on must be JSON
	// strings of the RIGHT shape. A number, a null, a missing project object or
	// a foreign directory is not a proof, so a drifted contract fails closed.
	var obj struct {
		Directory *string `json:"directory"`
		Project   *struct {
			ID        string `json:"id"`
			Canonical string `json:"canonical"`
		} `json:"project"`
	}
	if json.Unmarshal(body, &obj) != nil || obj.Directory == nil {
		return &locationProof{Reason: proofReasonNotJSON}
	}
	p := &locationProof{Directory: *obj.Directory}
	if p.Directory != worktree {
		p.Reason = proofReasonDirDiff
		return p
	}
	if obj.Project == nil || obj.Project.ID == "" {
		p.Reason = proofReasonNoProject
		return p
	}
	p.OK = true
	p.ProjectID = obj.Project.ID
	p.Canonical = obj.Project.Canonical
	return p
}

// scriptLiteral is the proof spliced into the injected script. json.Marshal
// escapes < > & by default, so a hostile directory can never terminate the
// script element; nil means no proof was collected (v1 upstream, empty
// worktree, non-navigation) and the injected script keeps the pre-batch
// legacy preseed while L3 refuses a v2 ok.
func (p *locationProof) scriptLiteral() string {
	if p == nil {
		return "null"
	}
	b, err := json.Marshal(p)
	if err != nil {
		return "null"
	}
	return string(b)
}

// ── batch 4b (T06 §8.1-2 / §8.2 批次4 slice 2): the same-project display alias ─
//
// A myworktree instance is a LINKED worktree of a Git project whose canonical
// is the main checkout. Upstream keeps ONE identity for that project: /api/location
// answers the same project.id whether it resolved the worktree or the main
// checkout, and it reports project.canonical = the main checkout. v2 takes the
// new-session directory from that canonical (T06 §8.1-2), so a session started
// from the current project lands in the main checkout — the directory chain
// breaks exactly where batch 4a's proof left off.
//
// The approved fix is a DISPLAY-metadata alias for the CURRENT project only: a
// proxied answer is rewritten when, and only when, (a) THIS instance proved its
// own directory on THIS upstream (batch 4a, kept per instance in ScopeTracker),
// (b) the answer names that proven project ID, and (c) the answer already sits
// on the proven worktree or on that project's canonical. Everything else —
// sibling linked worktrees, external directories, subdirectories, foreign
// projects, unproven instances, non-JSON, non-2xx — returns byte-for-byte as
// upstream wrote it. No request is rewritten, no ID is invented, no project or
// session is deleted: the alias makes the current project READ as this
// worktree, it does not hide or isolate anything.
//
// A rewritten object keeps every field upstream sent (unknown fields survive as
// raw JSON); only the targeted string values change. The objects that are
// touched are re-marshalled, so their key ORDER can normalise (Go marshals map
// keys sorted) — the bytes of every untouched value, numbers included, stay as
// upstream wrote them.
const (
	locationDisplayPath = "/api/location"
	projectDisplayPath  = "/api/project"
)

// isDisplayAliasPath gates the alias on the two display endpoints upstream
// itself answers with directory metadata. Anything else (per-session routes,
// assets, the HTML page) is not the alias's to touch.
func isDisplayAliasPath(rest string) string {
	p := strings.TrimRight(rest, "/")
	if p == "" {
		p = "/"
	}
	switch p {
	case locationDisplayPath:
		return locationDisplayPath
	case projectDisplayPath:
		return projectDisplayPath
	}
	return ""
}

// aliasStringKey replaces ONE key of an already-decoded JSON object with the
// worktree, and only when the key exists as a string with a different value.
// A missing key is NOT added (the alias normalises what upstream said, it does
// not invent fields), and a non-string value is left alone.
func aliasStringKey(obj map[string]json.RawMessage, key, want string) bool {
	raw, ok := obj[key]
	if !ok {
		return false
	}
	var cur string
	if json.Unmarshal(raw, &cur) != nil || cur == want {
		return false
	}
	b, err := json.Marshal(want)
	if err != nil {
		return false
	}
	obj[key] = b
	return true
}

// aliasLocationJSON normalises the display directory of an /api/location
// answer to the instance worktree when it names the proven project and sits on
// the worktree or on that project's canonical (the shape a stale draft carries).
func aliasLocationJSON(body []byte, proof InstanceProof) ([]byte, bool) {
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return nil, false
	}
	var dir string
	if json.Unmarshal(top["directory"], &dir) != nil {
		return nil, false // no directory of its own: not a location answer to alias
	}
	var proj map[string]json.RawMessage
	if json.Unmarshal(top["project"], &proj) != nil {
		return nil, false
	}
	var id string
	if json.Unmarshal(proj["id"], &id) != nil {
		return nil, false
	}
	if !proof.SameProject(id, dir) {
		return nil, false
	}
	wt := proof.Directory
	changed := aliasStringKey(top, "directory", wt)
	// The project object lives in top["project"] as raw bytes: mutating the
	// decoded copy only counts once it is written BACK, so the two project
	// fields are aliased first and spliced in below.
	projChanged := aliasStringKey(proj, "directory", wt)
	if aliasStringKey(proj, "canonical", wt) {
		projChanged = true
	}
	if projChanged {
		pb, err := json.Marshal(proj)
		if err != nil {
			return nil, false
		}
		top["project"] = pb
		changed = true
	}
	if !changed {
		return nil, false
	}
	b, err := json.Marshal(top)
	if err != nil {
		return nil, false
	}
	return b, true
}

// aliasProjectListJSON normalises the CURRENT project row of the upstream
// project array so the home row and every draft seeded from it name this
// instance's worktree. Matching is by project ID against the proven proof —
// never by display name. Other rows keep their exact bytes, the array is
// neither filtered nor reordered, and nothing is deleted.
func aliasProjectListJSON(body []byte, proof InstanceProof) ([]byte, bool) {
	var items []json.RawMessage
	if json.Unmarshal(body, &items) != nil {
		return nil, false
	}
	wt := proof.Directory
	changed := false
	for i, raw := range items {
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			continue
		}
		var id string
		if json.Unmarshal(obj["id"], &id) != nil || id != proof.ProjectID {
			continue
		}
		if !aliasStringKey(obj, "canonical", wt) {
			continue
		}
		b, err := json.Marshal(obj)
		if err != nil {
			continue
		}
		items[i] = b
		changed = true
	}
	if !changed {
		return nil, false
	}
	b, err := json.Marshal(items)
	if err != nil {
		return nil, false
	}
	return b, true
}

// aliasDisplayJSONBody rewrites a proxied display answer in place, with the
// body-handling discipline the observation batches established: the upstream
// stream is read ONCE up to a bounded size and handed back readable with its
// original Closer, so one Close still closes the upstream connection. A
// non-2xx answer, a non-JSON Content-Type, a compressed body (rewriting
// compressed bytes would corrupt them) and an oversized body all travel through
// untouched — the read prefix is stitched back onto the untouched tail.
// Reports what it changed for the log; returns false when nothing changed.
func aliasDisplayJSONBody(resp *http.Response, path string, proof InstanceProof) bool {
	if resp == nil || resp.Body == nil {
		return false
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	if !strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		return false
	}
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && enc != "identity" {
		return false
	}
	if resp.ContentLength > locationProofMaxBytes {
		return false
	}
	orig := resp.Body
	body, err := io.ReadAll(io.LimitReader(orig, locationProofMaxBytes+1))
	if err != nil {
		resp.Body = restoredBody{Reader: io.MultiReader(bytes.NewReader(body), orig), orig: orig}
		return false
	}
	if len(body) > locationProofMaxBytes {
		resp.Body = restoredBody{Reader: io.MultiReader(bytes.NewReader(body), orig), orig: orig}
		return false
	}
	var out []byte
	var changed bool
	if path == projectDisplayPath {
		out, changed = aliasProjectListJSON(body, proof)
	} else {
		out, changed = aliasLocationJSON(body, proof)
	}
	if !changed {
		resp.Body = restoredBody{Reader: bytes.NewReader(body), orig: orig}
		return false
	}
	resp.Body = restoredBody{Reader: bytes.NewReader(out), orig: orig}
	resp.ContentLength = int64(len(out))
	resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
	return true
}

// ProxyAuth is the authentication view internal/app hands this proxy for ONE
// inbound /__opencode/ request (T32, PLAN §5.C.2 第 1/2 条).
//
// It is a bridge type, not a second auth model: the authority stays in
// internal/app + internal/authn and every field is a value that request
// already carries there —
//
//   - RevokeNotify is app.AuthRevokeNotify(r): the T14 channel the
//     authentication centre closes when the generation THIS request bound at is
//     revoked, and — since T19/T17 — when the lease expiry it bound with
//     elapses. One channel therefore carries both terminal reasons, and it is
//     deliberately NOT r.Context(), so an authority teardown stays
//     distinguishable from the peer going away. nil means unbound — on this
//     mount the loopback bypass is the only path that skips the remote gate,
//     since T13 an empty token is rejected rather than passed through — and it
//     stays inert everywhere below.
//   - Purpose/Audience/Expiry mirror app.AuthRequestContext(r). T32 consumes
//     none of them for a decision: the bind behind them was already made by
//     the remote gate through Register (zero expiry) or RegisterExpiring
//     (non-zero expiry), so the proxy must NOT re-register the connection
//     (T31 承接 ①). T27 pinned this seam as the ENTIRE expiry wiring: the
//     registry's armed timer fires expiryFired → publishExpiry → the same
//     notifyRevoked that closes this same channel, so a lease deadline ends
//     proxied streams with zero expiry-specific code in the proxy (the
//     evidence is TestProxyCookieExpiryEndsSSEAndUpgradeBothEnds; a zero
//     expiry — master token — arms no timer and keeps T32's revoked-only
//     semantics, pinned by TestProxyMasterTokenClassZeroExpiryNeverExpires).
//
// No field ever carries a token, a lease value or a signature.
type ProxyAuth struct {
	RevokeNotify <-chan struct{}
	Purpose      string
	Audience     string
	Expiry       time.Time
}

// authBridge is the installed resolver, held in an atomic.Pointer so the
// one-time install is race-free against serving (same shape as the kind
// drivers' SetPublishers seam).
var authBridge atomic.Pointer[func(*http.Request) ProxyAuth]

// SetAuthBridge installs the resolver ProxyHandler consults per request.
// internal/app calls it once at mount time with a function built from
// app.AuthRevokeNotify + app.AuthRequestContext; passing nil removes the
// bridge again (tests, shutdown). An uninstalled bridge is transparent: the
// proxy behaves exactly as it did before T32, which is also the correct
// answer for a build where no authority is wired.
//
// It is a single install, not a poller and not a second ledger registration:
// revocation reaches the proxy through the channel the authority already owns
// (PLAN §2.2 第 4 条, T31 承接 ①).
func SetAuthBridge(fn func(*http.Request) ProxyAuth) {
	if fn == nil {
		authBridge.Store(nil)
		return
	}
	authBridge.Store(&fn)
}

// proxyAuthOf resolves the revocation view of r. ok=false means "nothing to
// watch on this request" and takes the transparent path: no bridge installed,
// or a bridge that handed back a nil channel — the unbound class (loopback
// bypass; since T13 the gate rejects an empty token instead of opening for
// it), for which a revoked authority can never fire in a select anyway.
func proxyAuthOf(r *http.Request) (ProxyAuth, bool) {
	fn := authBridge.Load()
	if fn == nil {
		return ProxyAuth{}, false
	}
	a := (*fn)(r)
	return a, a.RevokeNotify != nil
}

// ProxyHandler returns a single reverse-proxy handler for ALL
// opencode-web instances. Registered once at /__opencode/ in the
// main mux. The path format is /__opencode/<id>/<rest...>.
//
// Each request:
//   - extracts the instance id from the first path segment
//   - looks up the instance via the framework Manager
//   - reads the upstream host:port from the instance's KindBlob
//   - forwards <rest> to http://host:port/<rest> with Basic auth
//     (username "opencode", password = authToken)
//   - adds the x-opencode-directory=<worktree> header (SDK wire
//     spelling) for directory-less GET/HEAD requests to API paths
//   - read-only observes location.directory in a v2 session.create
//     (POST /api/session) JSON body, restoring the body for forwarding
func ProxyHandler(m *framework.Manager, authToken string, tracker *ScopeTracker) http.Handler {
	logger := proxyLogger(m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Path after StripPrefix is "/<id>/<rest...>".
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			http.Error(w, "missing instance id", http.StatusBadRequest)
			return
		}
		idx := strings.Index(path, "/")
		var id, rest string
		if idx < 0 {
			id = path
			rest = "/"
		} else {
			id = path[:idx]
			rest = path[idx:]
		}

		inst, err := m.Get(id)
		if err != nil {
			http.Error(w, `{"error":"instance not found"}`, http.StatusNotFound)
			return
		}
		if inst.Kind != "opencode-web" {
			http.Error(w, `{"error":"not an opencode-web instance"}`, http.StatusNotFound)
			return
		}

		host, port, worktree := readBlob(inst.KindBlob)

		if port == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "opencode server not yet ready",
			})
			return
		}

		// Scope monitoring (WORKTREE-ISOLATION.md §4.2): classify the
		// directory this request targets BEFORE forwarding. Only
		// directory-bearing requests (or scope=project) are recorded, so
		// static assets and directory-less global endpoints do not clobber
		// a previous out-of-scope observation.
		dir, hasDir := parseDirectory(r)
		// v2 session.create (POST /api/session) puts the directory the
		// session is ACTUALLY created in in the JSON body, at
		// location.directory — query/header alone miss the real create
		// target (T06 §8.1-5 / §8.2 batch 2). The body is read read-only
		// and restored byte-for-byte before forwarding (nothing injected,
		// nothing truncated), the body value OUTRANKS this request's
		// query/header because it is what upstream honours, and an
		// out-of-scope target is recorded but never blocked. Missing or
		// malformed bodies fall back to the query/header observation, so an
		// unparseable payload never becomes a fabricated in-scope.
		if bodyDir, ok := observeCreateSessionDirectory(r, rest); ok {
			dir, hasDir = bodyDir, true
		}
		crossProject := r.URL.Query().Get("scope") == "project"
		scope := ScopeInScope
		if hasDir || crossProject {
			scope = classify(worktree, dir, crossProject)
			tracker.Record(id, ScopeState{
				Scope:        scope,
				Directory:    dir,
				CrossProject: crossProject,
			})
		}

		// Per-request access log. SSE streams through this handler at
		// high frequency, so write via the framework's *log.Logger
		// (default: io.Discard) rather than os.Stderr — that previous
		// behaviour spammed stderr in production and racy with other
		// concurrent writers. Nil logger → skip silently.
		if logger != nil {
			logger.Printf("[opencode-proxy] %s %s → http://%s:%s%s (directory=%q scope=%s)",
				r.Method, r.URL.Path, host, port, rest, dir, scope)
		}

		target := &url.URL{Scheme: "http", Host: host + ":" + port}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.FlushInterval = -1

		// batch 4a (T06 §8.1-1): BEFORE a navigation is delivered, ask THIS
		// upstream to resolve THIS instance's worktree once, so the page can
		// carry the answer (§8.1-3: without it the v2 verdict has no project
		// identity). GET only — a HEAD has no body to inject into — and only
		// when the blob actually carries a worktree.
		var proof *locationProof
		if worktree != "" && r.Method == http.MethodGet && strings.Contains(r.Header.Get("Accept"), "text/html") {
			proof = fetchLocationProof(r.Context(), host, port, authToken, worktree)
			// batch 4b: the accepted proof is kept per instance so the display
			// answers that follow in the same instance can be judged against it
			// (§8.1-2). A refused or failed probe CLEARS the stored proof: a
			// proof upstream no longer confirms must never alias a fresh answer.
			if proof != nil && proof.OK {
				tracker.SaveProof(id, InstanceProof{ProjectID: proof.ProjectID, Directory: proof.Directory, Canonical: proof.Canonical})
			} else {
				tracker.ClearProof(id)
			}
			if logger != nil {
				logger.Printf("[opencode-proxy] %s location proof ok=%v directory=%q project=%q canonical=%q reason=%q",
					id, proof.OK, proof.Directory, proof.ProjectID, proof.Canonical, proof.Reason)
			}
		}

		origDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			origDirector(req)
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = rest
			req.URL.RawPath = ""
			// Never forward myworktree's auth query (?token=...) upstream:
			// it is a credential leak to the opencode subprocess. authq is
			// the single shared stripping path for every proxy (see
			// internal/authq).
			req.URL.RawQuery = authq.StripToken(r.URL.RawQuery)
			// Same seam, second vector (T27, PLAN §5.F.9 第 9 条): the query was
			// never the only carrier — the browser also ships myworktree's own
			// cookies on every proxied request. Strip every mw_ item (all
			// main/dsh/portal leases and the legacy mw_token) from the OUTBOUND
			// Cookie header before the request reaches the opencode subprocess;
			// third-party cookies keep their order and values (separator
			// whitespace is normalised), and an emptied header is removed
			// whole. authq is again the single shared
			// filter — the proxy mints no decision of its own here, it only
			// consumes T18's.
			authq.StripMyworktreeCookies(req.Header)
			req.Header.Set("Authorization", "Basic "+basicAuth("opencode", authToken))
			// Default directory for directory-less GET/HEAD API calls goes
			// on the x-opencode-directory header — an input v1 and v2
			// upstreams both honor (T05). Do NOT append the legacy plain
			// ?directory= query: v2.2.7 ignores it — proven on the real
			// server by the directory-echoing /api/location contract probe
			// (plain ?directory=<external> still echoes the server cwd;
			// see contract_test.go major>=2 branch). Never overrides an
			// explicit source: existence (not non-emptiness) of any of
			// location[directory] / header / plain directory suppresses
			// the default, so an explicit-but-empty user value is
			// preserved untouched. Monitoring order in parseDirectory is
			// location[directory] first (aligned with upstream v2.2.7
			// location || header || cwd, T05-fix1/R2-02 user ruling).
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				isAPIPath(rest) && worktree != "" {
				q := req.URL.Query()
				_, hasDirHeader := req.Header["X-Opencode-Directory"]
				if !hasDirHeader && !q.Has("location[directory]") && !q.Has("directory") {
					// SDK wire spelling (v2.2.7 binary): the SDK sends
					// encodeURIComponent(directory) and upstream decodes with
					// decodeURIComponent; match it exactly (QueryEscape +
					// '%20' fix == encodeURIComponent).
					req.Header.Set("x-opencode-directory", strings.ReplaceAll(url.QueryEscape(worktree), "+", "%20"))
				}
				// issue159: v2's session LIST filters ONLY on the plain
				// `directory` field of ListInput — location[directory] and
				// the x-opencode-directory header do NOT substitute for it
				// (user ruling), so a directory-less GET /api/session from
				// the Home page answers with the sessions of EVERY worktree.
				// For this ONE route fill plain directory with the request's
				// CURRENT effective directory, in this exact precedence: a
				// non-empty location[directory], else an explicit non-empty
				// x-opencode-directory percent-decoded, else — only when
				// NEITHER source is present at all — this instance's own
				// worktree. An explicit-but-empty location/header keeps the
				// status quo (existence suppresses the fill, no blind value
				// padding), an existing plain directory is NEVER overridden,
				// the explicit header/default above still travels untouched,
				// and GET /api/session (trailing slash included) is the ONLY
				// route touched — POST create and every other endpoint
				// forward exactly as before. No response is filtered, no
				// session is hidden: the list is scoped, not pruned.
				if r.Method == http.MethodGet &&
					strings.TrimRight(rest, "/") == "/api/session" && !q.Has("directory") {
					fill := ""
					_, hasExplicitHdr := r.Header["X-Opencode-Directory"]
					switch {
					case q.Get("location[directory]") != "":
						fill = q.Get("location[directory]") // url.Values.Get already percent-decodes
					case q.Has("location[directory]") ||
						!hasExplicitHdr && req.Header.Get("x-opencode-directory") == "":
						// explicit-but-empty source: status quo, no fill
					case hasExplicitHdr:
						h := req.Header.Get("x-opencode-directory")
						if d, err := url.PathUnescape(h); err == nil {
							fill = d
						} else {
							fill = h
						}
					default:
						fill = worktree
					}
					if fill != "" {
						q.Set("directory", fill)
						req.URL.RawQuery = q.Encode()
					}
				}
			}
			// Accept-Encoding negotiation: the HTML injection rewrites the
			// body, so a navigation request (Accept contains text/html) must
			// reach ModifyResponse uncompressed — force identity. SSE streams
			// (text/event-stream) are also forced to identity: gzip buys
			// nothing for an already-compressed event stream and can add
			// buffering latency on a live channel. The two display endpoints
			// (/api/location, /api/project) rank ABOVE the gzip branch for
			// the same byte-level reason: the display alias rewrites their
			// JSON in ModifyResponse, an explicit "gzip" disables the
			// Transport's transparent decompression (it only unwraps headers
			// IT added), compressed bytes would reach aliasDisplayJSONBody
			// which must skip them (rewriting compressed bytes would corrupt
			// them), and the alias would silently die — canonical keeps
			// naming the main checkout and a session created from that
			// answer lands in the wrong directory. Identity is a demand,
			// not a guarantee: an upstream that compresses anyway is
			// honestly covered by that same Content-Encoding skip (bytes
			// pass through untouched, nothing half-rewritten). Everything
			// else (JS/CSS/JSON) asks for gzip; without an explicit
			// Accept-Encoding Go's Transport negotiates gzip, transparently
			// decompresses, and strips Content-Encoding, wasting the
			// negotiated compression.
			accept := req.Header.Get("Accept")
			switch {
			case isDisplayAliasPath(rest) != "":
				req.Header.Set("Accept-Encoding", "identity")
			case strings.Contains(accept, "text/html") || strings.Contains(accept, "text/event-stream"):
				req.Header.Set("Accept-Encoding", "identity")
			default:
				req.Header.Set("Accept-Encoding", "gzip")
			}
		}

		// Rewrite HTML so all assets route through the proxy.
		// opencode SPA emits absolute paths (/assets/*.js, /favicon*,
		// /site.webmanifest, etc.) which <base> does NOT affect.
		// We rewrite every src="/…" and href="/…" to include the
		// proxy prefix, then inject <base> for the remaining
		// root-relative paths (API calls, client-side routes).
		proxyPrefix := "/__opencode/" + id
		baseTag := "<base href=\"" + proxyPrefix + "/\">"
		proxy.ModifyResponse = func(resp *http.Response) error {
			ct := resp.Header.Get("Content-Type")
			if strings.Contains(ct, "text/html") {
				missing := fixProxyHTML(resp, proxyPrefix, baseTag, worktree, proof)
				tracker.SetCSPAnchorMissing(id, missing)
				return nil
			}
			// batch 4b (T06 §8.1-2): the current project's DISPLAY metadata.
			// Only a GET of the two directory-bearing endpoints, and only
			// against a proof THIS instance collected on THIS upstream; the
			// rewrite never reaches a request, a session or another project.
			if r.Method == http.MethodGet && !strings.Contains(ct, "text/html") {
				if path := isDisplayAliasPath(rest); path != "" {
					if pr, ok := tracker.GetProof(id); ok && pr.ProjectID != "" {
						if aliasDisplayJSONBody(resp, path, pr) && logger != nil {
							logger.Printf("[opencode-proxy] %s %s display directory aliased to worktree %q (project=%q upstream canonical=%q)",
								id, r.Method, pr.Directory, pr.ProjectID, pr.Canonical)
						}
					}
				}
			}
			return nil
		}

		proxy.ErrorHandler = func(w http.ResponseWriter, req *http.Request, err error) {
			writeJSON(w, http.StatusBadGateway, map[string]string{
				"error": "opencode server unreachable",
			})
		}

		// T32 (PLAN §5.C.2 第 1/2 条): the generation this request authenticated
		// at must reach BOTH ends of every proxied connection. The remote gate
		// already bound the request (T14; lease expiry included since T19 through
		// RegisterExpiring), so the proxy only CONSUMES the notification — it
		// registers nothing and polls nothing (T31 承接 ①). An unbound request
		// (loopback; a bridge reporting no channel) takes the untouched path:
		// nil channel, no wrapper, no goroutine.
		rw, serveReq := w, r
		if auth, bound := proxyAuthOf(r); bound {
			// Revoke → cancel → the ReverseProxy stops copying: T30 q1 proved a
			// plain SSE stream unwinds in the same millisecond and closes both
			// ends, T30 q3/q8 that the upstream side goes through the stdlib
			// close of the back conn to EOF. The forwarder is parked on two
			// channels with no ticker, and the deferred cancel below is its stop
			// signal, so it cannot outlive the request it was armed for.
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			go func() {
				select {
				case <-auth.RevokeNotify:
					cancel()
				case <-ctx.Done():
				}
			}()
			// A 101 is the half stdlib cannot cover: after the hijack the pumps
			// write on the raw conn and a peer that stops reading parks the
			// handler in a Write no cancel can interrupt (T30 q4 — recorded gap,
			// the reason T31 exists). The helper captures the conn Hijack
			// actually handed out and Closes it once when the authority revokes
			// (T30 q4b: freed in the same millisecond), while keeping Flush,
			// Hijack, ReadFrom and Unwrap intact so streaming and deadline
			// setting still reach the real connection through it.
			rw = authn.NewRevocableResponseWriter(w, ctx, auth.RevokeNotify)
			serveReq = r.WithContext(ctx)
		}

		proxy.ServeHTTP(rw, serveReq)
	})
}

// fixProxyHTML rewrites absolute asset paths in the HTML so they route
// through the reverse proxy, then injects the <base> tag. The <base> tag
// alone only helps root-relative URLs — opencode emits absolute paths
// (src="/assets/…", href="/favicon…", etc.) that bypass <base>.
func fixProxyHTML(resp *http.Response, proxyPrefix, baseTag, worktree string, proof *locationProof) (cspAnchorMissing bool) {
	// Safety net: if upstream still served a compressed HTML response (e.g.
	// an XHR fetch of HTML whose Accept: */* negotiated gzip), do not splice
	// the injection into the compressed body — pass it through untouched.
	// Navigation requests are forced to identity in the Director, so the
	// normal page load still gets the injection.
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && enc != "identity" {
		return
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return
	}

	// Rewrite root-relative asset attributes (src/href/action/poster) so
	// the browser never issues a wrong first request for them. regex-based
	// (idempotent, attribute whitelist — see rewriteRootAttrs), which covers
	// more attributes than a naive src="/…" href="/…" string replace and
	// does not touch data-src / xlink:href.
	body = rewriteRootAttrs(body, proxyPrefix)

	// Inject a single inline script (right after <head>) that adapts the SPA
	// to the proxy and enforces the single-worktree view (WORKTREE-ISOLATION.md
	// §4.6): strip the proxy prefix from the URL, set defaultServerUrl, collapse
	// the localStorage server list to a single server, DISABLE cross-worktree
	// switch entries (visible but non-interactive, so opencode keeps its
	// cross-directory capability while the UI discourages accidental switches),
	// and intercept fetch/EventSource/XHR as defense-in-depth.
	worktreeB64 := base64.RawURLEncoding.EncodeToString([]byte(worktree))
	inject := buildInjectScript(proxyPrefix, worktreeB64, worktree, proof)
	injectScript := "<script>" + inject + "</script>"

	// fix5 (T06 round 5): import map prefix remap. The decisive raw evidence
	// is the helper the sandbox upstream really serves
	// (/tmp/mw-t06/preload-helper.js): vite hardcodes a leading slash onto
	// every dependency — var e=function(e){return `/`+e} — and then resolves
	// it via import.meta.resolve / native import(), so '/_assets/x.css'
	// lands BARE on the parent origin and 404s (fix4-flow measured 118 bare
	// /_assets/*.js, initiator=script). The DOM-level patches of fix3/fix4
	// rewrite the link ASSIGNMENT point but cannot intercept those: specifier
	// resolution happens before any setter or observer runs. A trailing-slash
	// prefix entry in an import map redirects BOTH import() and
	// import.meta.resolve at the source, so it is spliced at the very front
	// of <head> — Chrome only consults a map that is parsed before the first
	// module resolution. Only /_assets/ is mapped; /assets/ (Inter.ttf) is a
	// CSS url() case registered separately, not fix5's to change. If the
	// page already declares a map of its own we stand back: Chrome ignores a
	// duplicate map, and injecting ours would silently fight the upstream one
	// (the upstream mappings stay authoritative).
	importMap, importMapTag := "", ""
	if m := buildImportMap(proxyPrefix); m != "" && !existingImportMapRe.Match(body) {
		importMap = m
		importMapTag = `<script type="importmap">` + importMap + `</script>`
	}
	body = bytes.Replace(body, []byte("<head>"), []byte("<head>"+importMapTag+baseTag+injectScript), 1)

	// Patch CSP to allow the injected inline scripts. Per CSP spec the hash
	// covers the script content (between tags), not the <script> wrapper.
	// fix5 adds a second inline script (the import map — Chrome validates
	// inline import maps against script-src too), so both hashes are
	// appended, main script first. A map that was not spliced gets no hash.
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "" {
		const anchor = "'wasm-unsafe-eval'"
		if !strings.Contains(csp, anchor) {
			// CSP structure drifted: the hash cannot be appended safely, so
			// the injected script will likely be blocked. Flag it for the
			// frontend instead of silently losing the single-worktree hiding.
			cspAnchorMissing = true
		} else {
			h := sha256.Sum256([]byte(inject))
			hashes := " 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
			if importMap != "" {
				hm := sha256.Sum256([]byte(importMap))
				hashes += " 'sha256-" + base64.StdEncoding.EncodeToString(hm[:]) + "'"
			}
			csp = strings.Replace(csp, anchor, anchor+hashes, 1)
		}
		resp.Header.Set("Content-Security-Policy", csp)
	}

	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
	return cspAnchorMissing
}

// buildInjectScript builds the inline script injected into every HTML
// navigation response. It is a single IIFE so the CSP needs only one hash.
// proxyPrefix is the mount path (e.g. /__opencode/<id>); worktreeB64 is the
// base64url-encoded worktree path, used to match opencode's data-project
// attribute (opencode's base64Encode == Go base64.RawURLEncoding).
//
// Cross-worktree switch entries (project list, Open project button,
// project-switch menu) are DISABLED rather than hidden: they stay visible so
// the user can see opencode's other projects, but pointer events are blocked
// and the entries are greyed out (aria-disabled). opencode's own
// cross-directory capability (agent cd, session history across worktrees) is
// untouched — the proxy only observes the request directory and surfaces
// out-of-scope state via the ScopeTracker.
func buildInjectScript(proxyPrefix, worktreeB64, worktree string, proof *locationProof) string {
	// jsQuote produces a JS string literal that is also safe to splice into
	// an HTML <script> tag: strconv.Quote escapes quotes/backslashes/control
	// chars, and `<` becomes \u003c so a worktree path can never break out of
	// the script element (security: script-tag breakout via </script>).
	jsQuote := func(s string) string {
		return strings.ReplaceAll(strconv.Quote(s), "<", `\u003c`)
	}
	dn := jsQuote(filepath.Base(worktree)) // server displayName literal (same escaping as p/wt/wtp)
	return fmt.Sprintf(`(function(){
var p=%s,wt=%s,wtp=%s,dn=%s,lp=%s;
// lp is the served-page LOCATION PROOF this proxy collected from THIS upstream
// before the page was delivered (fetchLocationProof). It is the only evidence
// that this instance's directory is really a project upstream — a preseeded
// localStorage proves a write happened, nothing else (T06 §8.1-1/§8.1-3). It is
// never invented here: lp.ok is true only when upstream answered 2xx JSON whose
// directory equals wtp AND whose project.id is non-empty, and lp then carries
// that id plus project.canonical (recorded for the next batch, never applied).
// lp=null means no proof was collected (v1 upstream, no worktree in the blob,
// or the probe could not run); a failed proof carries an honest reason.
var lpo=false,lpi='',lreason='no-proof-collected';
if(lp&&typeof lp==='object'){
  if(lp.ok!==true){lreason=(typeof lp.reason==='string'&&lp.reason)?String(lp.reason):'proof-not-accepted';}
  else if(lp.directory!==wtp){lreason='directory-mismatch';}
  else if(typeof lp.projectID!=='string'||lp.projectID===''){lreason='empty-project-id';}
  else{lpo=true;lpi=String(lp.projectID);lreason='';}
}
var a=location.pathname.slice(p.length);
if(a)history.replaceState(null,'',a);
// Instance-scoped server store: every opencode-web instance iframe shares
// this origin (the /__opencode/<id> prefix is only a path), so the raw
// 'opencode.global.dat:server' key would be shared across instances too —
// two instances would overwrite each other's project preseed (last writer
// wins) and the losing instance's home page would show the winner's
// project. Redirect that ONE key to an instance-unique key so each instance
// keeps its own list/projects/lastProject while still presenting a single
// server (bare origin, merged with entry.tsx's canonical server below).
// batch 3 (T06 §8.1-4 / §8.2 批次3): the same argument covers the app's own
// per-window state, which the pre-batch script left on the BARE keys. Every
// localStorage key is origin-scoped, so instance B's ordinary startup writes
// clobbered instance A's layout and tab strip (and A's home page then reopened
// B's directory). ik() is the SINGLE mapping table for all of them — exact
// names (KX) plus prefix families (KP), each suffixed with THIS instance's
// prefix. The names are the real v2.2.7 ones (T06 sandbox Chrome leveldb):
// opencode.global.dat:layout + opencode.global.dat:layout.scoped (home
// selection / pane layout) and opencode.window.browser.dat:{tabs,tabs.info,
// tabs.recent,…} (tab strip, tab info, recents, closed panes). Deliberately
// NOT mapped, because they are shared by design or already unique:
// opencode.workspace.<dir>.… (keyed by directory, so two worktrees never
// collide and the shared session history the product requires keeps working),
// opencode.settings.dat:defaultServerUrl (single-server mode, written below),
// global prefs like opencode.global.dat:model, and drafts (upstream keys them
// by a random draftID). Bare keys are never written and never deleted: legacy
// bytes stay on disk untouched.
// Idempotent twice over: an already-suffixed key passes through, and every
// installed wrapper is marked, so a second run inside one realm cannot stack a
// second map (no double-prefixed keys) while the same instance reloads onto
// byte-identical keys and any other instance gets its own.
var sk='opencode.global.dat:server';
var KX=['opencode.global.dat:server','opencode.global.dat:layout'];
var KP=['opencode.window.browser.dat:','opencode.global.dat:layout.'];
function ik(k){if(typeof k!=='string')return k;var pl=p.length;if(k.length>pl&&k.slice(-pl)===p)return k;var i;for(i=0;i<KX.length;i++){if(k===KX[i])return k+p}for(i=0;i<KP.length;i++){var q=KP[i];if(k.length>q.length&&k.slice(0,q.length)===q)return k+p}return k}
try{
  var gs=localStorage.getItem, ss=localStorage.setItem, rs=localStorage.removeItem;
  if(!gs.__mwOcScope){
    var gi=function(k){return gs.call(this,ik(k))};gi.__mwOcScope=1;
    var si=function(k,v){return ss.call(this,ik(k),v)};si.__mwOcScope=1;
    var rmi=function(k){return rs.call(this,ik(k))};rmi.__mwOcScope=1;
    localStorage.getItem=gi;localStorage.setItem=si;localStorage.removeItem=rmi;
  }
}catch(_){}
// Single-server mode: the persisted server entry must use the bare origin
// (same key as opencode's own canonical server from entry.tsx), so
// resolveServerList merges them into one server and the home page renders
// the single-server layout exactly like a native opencode web launch.
// The SDK then requests against the bare origin and the r() rewrite below
// re-attaches the /__opencode/[id] prefix (URL objects + root-relative
// paths are covered). defaultServerUrl must also be the origin, otherwise
// state.active points at a key absent from the merged server list and the
// project preseed (scoped under the canonical "local" key) is never read.
try{localStorage.setItem('opencode.settings.dat:defaultServerUrl',location.origin)}catch(_){}
var sn=false,se='';
try{
  var sr=localStorage.getItem(sk);
  var sd=sr?JSON.parse(sr):{};
  if(!sd||typeof sd!=='object'||Array.isArray(sd))throw new Error('server store is not an object');
  var ch=false,i,ent;
  // Server list: exactly ONE entry, the bare origin, on EVERY load. An entry
  // that already points at this origin is kept as-is (its password/authToken
  // survive), even when it is not first; anything else in the list is dropped.
  var ls=Array.isArray(sd.list)?sd.list:[];
  if(!Array.isArray(sd.list)){sd.list=ls;ch=true;}
  var keep=null;
  for(i=0;i<ls.length;i++){ent=ls[i];if(ent&&ent.http&&ent.http.url===location.origin){keep=ent;break;}}
  if(!keep){keep={type:"http",http:{url:location.origin},displayName:dn};}
  if(ls.length!==1||ls[0]!==keep){sd.list=[keep];ch=true;}
  // A bare typeof check lets an ARRAY through (typeof [] === 'object'), and
  // assigning .local onto an array is silently dropped by JSON.stringify —
  // the marker would then claim a store the persisted bytes never received.
  // These three fields are RECORDS keyed by scope; an array is normalized.
  if(!sd.projects||typeof sd.projects!=='object'||Array.isArray(sd.projects)){sd.projects={};ch=true;}
  // batch 4a (T06 §8.1-1): with a served location proof (lpo) the instance does
  // NOT preseed the legacy migration input any more — upstream maps whatever it
  // finds in projects.local onto project IDs by ITS OWN rules and then deletes
  // the input, so on a fresh library that migration lands empty and on a shared
  // library it can bind a foreign project (the exact §8.1-1 defect). Instead the
  // store is written as CURRENT-ONLY to the REAL identity upstream just named:
  // projects.local (the migration input) is removed, usedProjectIDs.local=[id]
  // and lastProjectID.local=id. The ID is the one upstream answered — never
  // invented, never guessed from a name, never rewritten by us. Foreign scopes
  // stay untouched (they belong to other servers the app may still reach).
  // Without a proof the pre-batch writes stay byte-for-byte the same so a v1
  // upstream (which has no /api/location) keeps working; L3 then refuses the v2
  // verdict below instead of calling a prewrite a migration (§8.1-3).
  var pj,up;
  if(lpo){
    if(Object.prototype.hasOwnProperty.call(sd.projects,'local')){delete sd.projects['local'];ch=true;}
    if(!sd.usedProjectIDs||typeof sd.usedProjectIDs!=='object'||Array.isArray(sd.usedProjectIDs)){sd.usedProjectIDs={};ch=true;}
    up=sd.usedProjectIDs['local'];
    if(!(Array.isArray(up)&&up.length===1&&up[0]===lpi)){sd.usedProjectIDs['local']=[lpi];ch=true;}
    if(!sd.lastProjectID||typeof sd.lastProjectID!=='object'||Array.isArray(sd.lastProjectID)){sd.lastProjectID={};ch=true;}
    if(sd.lastProjectID['local']!==lpi){sd.lastProjectID['local']=lpi;ch=true;}
  }else{
    // Legacy migration input (v2.2.7 ServerState.projects): normalize the local
    // scope to the CURRENT worktree on every load, not only when it is missing
    // or empty — v2 only reads this list once, maps its directories to project
    // IDs via its own migration, then deletes it, so any foreign directory left
    // here (or in usedProjectIDs/lastProjectID) shows up as a switchable project.
    pj=sd.projects['local'];
    if(!(Array.isArray(pj)&&pj.length===1&&pj[0]&&pj[0].worktree===wtp&&pj[0].expanded===true)){sd.projects['local']=[{worktree:wtp,expanded:true}];ch=true;}
    // v2 presentation state: drop the used/last project residue so upstream's
    // migration above re-maps the single current directory to the current
    // project ID. We never invent or guess a project ID ourselves.
    var hu=sd.usedProjectIDs&&typeof sd.usedProjectIDs==='object';
    var hl=sd.lastProjectID&&typeof sd.lastProjectID==='object';
    // Same array hole on the v1 branch: an existing ARRAY passes the bare
    // typeof check and then swallows the .local write. A field that is ABSENT
    // stays absent (no new keys on the legacy path); a field present as an
    // array is only ever wrong, so it becomes the empty record.
    if(Array.isArray(sd.usedProjectIDs)){sd.usedProjectIDs={};hu=true;ch=true;}
    if(Array.isArray(sd.lastProjectID)){sd.lastProjectID={};hl=true;ch=true;}
    if(hu||hl){
      if(hu){up=sd.usedProjectIDs['local'];if(!(Array.isArray(up)&&up.length===0)){sd.usedProjectIDs['local']=[];ch=true;}}
      if(hl&&Object.prototype.hasOwnProperty.call(sd.lastProjectID,'local')){delete sd.lastProjectID['local'];ch=true;}
    }
  }
  if(ch)localStorage.setItem(sk,JSON.stringify(sd));
  sn=true;
}catch(e){sn=false;se=String(e&&e.message||e)}
// Normalization status marker: a failed read/parse/write must never look like
// success. runL3 reads window.__mwOcStoreNorm on every poll and refuses an
// 'ok' verdict unless ok===true AND worktree===wtp — the single data-layer
// proof that what the v2 home page renders was seeded from THIS instance's
// current worktree (v2 has no [data-project] identity anchor to check).
// Batch 4a adds the LOCATION PROOF identity beside it: proofDir/projectID are
// the directory and project ID upstream itself answered, so a v2 verdict can
// demand real evidence instead of a prewrite that merely did not throw.
try{window.__mwOcStoreNorm={ok:sn,error:se,worktree:sn?wtp:'',proof:(sn&&lpo)?true:false,proofDir:(sn&&lpo)?String(lp.directory):'',projectID:(sn&&lpo)?lpi:'',reason:lreason};}catch(_){}
var o=location.origin,pl=o.length;
function r(u){if(typeof u!=='string')return u;if(u.indexOf(p)!==-1)return u;if(u.startsWith(o+'/'))return o+p+u.slice(pl);if(u.charAt(0)==='/'&&u.charAt(1)!=='/')return o+p+u;var lo='http://127.0.0.1';if(u.startsWith(lo)){var c=u.indexOf(':',lo.length);if(c===-1)return u;var s=u.indexOf('/',c);if(s===-1)s=u.length;return o+p+u.slice(s)}var wss=u.slice(0,2)==='ws';if(wss||u.slice(0,3)==='wss'){var h=u.indexOf('/',7);if(h===-1)return u;return u.slice(0,h)+p+u.slice(h)}return u}
function ri(i){if(typeof i==='string')return r(i);if(i&&i.url){var n=r(i.url);if(n!==i.url){try{var q=new Request(n,{method:i.method,headers:i.headers,body:i.body,duplex:'half',cache:i.cache,credentials:i.credentials,integrity:i.integrity,keepalive:i.keepalive,mode:i.mode,redirect:i.redirect,referrer:i.referrer,referrerPolicy:i.referrerPolicy,signal:i.signal});if(i.timeout!==undefined)q.timeout=i.timeout;return q}catch(e){try{console.warn('[mw-oc] request rewrite failed, forwarding original request:',e)}catch(_2){}}}}if(i&&i.href&&typeof i.href==='string'){var h=r(i.href);if(h!==i.href)return new URL(h)}return i}
var OR=window.Request;
if(OR){
  // Rewrite at construction time: the SDK builds every request with
  // new Request(url, init). Prefixing the URL here means the request
  // object the SDK later hands to fetch() already carries the instance
  // prefix, so ri() below returns it unchanged — no Request rebuild, no
  // body/duplex round-trip. This matches the pre-single-server path
  // exactly (which worked on every browser, including Safari's stricter
  // ReadableStream handling). The ri() rebuild stays as a fallback for
  // any code that still constructs requests with a bare-origin string.
  // Covered URL shapes: string, URL object (href), Request copy
  // construction (url). Any other shape falls through to new OR(u,init)
  // un-prefixed — extend this list if the SDK ever changes how it builds
  // requests; do NOT move prefixing back into fetch() (Safari stream
  // upload regression, see FOLLOWUPS.md).
  window.Request=function(u,init){
    try{
      if(typeof u==='string')return new OR(r(u),init);
      if(u&&u.href&&typeof u.href==='string')return new OR(r(u.href),init);
      if(u&&u.url&&typeof u.url==='string'){
        if(init==null)return new OR(r(u.url),u);
        // Copy WITH an override init is a merge, and the native copy
        // constructor is the only thing that performs it: upstream's
        // request-queue dispatches new Request(originalRequest,{signal:…}),
        // so the override init carries no method and no body. Passing that
        // bare init to the native constructor together with the rewritten
        // URL — new OR(r(u.url),init) — builds a bodyless GET, upstream
        // answers the session list instead of creating one, and the caller
        // stores an undefined id. So merge first (method/body/headers all
        // come from u), then re-point the merged URL — and ONLY when the
        // rewrite actually changes it. Re-pointing unconditionally
        // (new OR(r(mg.url), mg), the previous shape) re-passes the merged
        // request as its own init: a SELF-copy. Chromium yields a request
        // whose body cannot be transferred (the POST reaches the proxy with an
        // empty body and the upload fails); undici hands out the very same
        // stream twice, so whoever reads one loses the other. When
        // r(mg.url) === mg.url — the normal case, because stage 1 already
        // prefixed the URL — the merge result is returned untouched: exactly
        // one native copy, owning its own body stream. Only a URL that really
        // changed costs a second construction. If merging is impossible (u is
        // not a real Request, or the override is illegal for the inherited
        // body, e.g. GET), fall back to the previous shape, which is what
        // that case used to do anyway.
        try{var mg=new OR(u,init);var nu=r(mg.url);if(nu===mg.url)return mg;return new OR(nu,mg)}catch(_){return new OR(r(u.url),init)}
      }
    }catch(_){}
    return new OR(u,init);
  };
  window.Request.prototype=OR.prototype;
}
var of=fetch;window.fetch=function(i,ni){return of.call(this,ri(i),ni)};
var OE=EventSource;window.EventSource=function(u,opts){return new OE(r(u),opts)};window.EventSource.prototype=OE.prototype;
var hp=Object.prototype.hasOwnProperty;for(var k in OE){if(hp.call(OE,k))try{window.EventSource[k]=OE[k]}catch(_){}}
var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){return xo.call(this,m,r(u))};
var OW=Worker;window.Worker=function(u,opts){return new OW(r(u),opts)};window.Worker.prototype=OW.prototype;
var nb=navigator.sendBeacon;if(typeof nb==='function'){navigator.sendBeacon=function(u,d){return nb.call(navigator,r(u),d)}}
var WS=window.WebSocket;if(WS){window.WebSocket=function(u,prot){return new WS(r(u),prot)};window.WebSocket.prototype=WS.prototype;}
// batch 3: the instance-scoped sync channel. The upstream server persisted
// store mirrors its state across tabs on a BroadcastChannel named after its
// storage key ('opencode.persist:opencode.global.dat:server'). BroadcastChannel
// is scoped by (origin, name) and both iframes are on ONE origin, so that
// channel kept syncing instances live no matter how the keys above were named:
// whichever instance wrote last pushed its server/project state into the other
// instance's memory. Wrap the constructor minimally — same prototype, same
// instance behaviour (postMessage/addEventListener/close untouched), every
// other channel name untouched — and rename ONLY that exact channel, the same
// way ik() renames the exact keys. Unwrap-free and idempotent: the mapped name
// never matches the source name again, and the marker stops a second run in the
// same realm from stacking a wrapper.
var CHS='opencode.persist:'+sk;
var OBC=window.BroadcastChannel;
if(typeof OBC==='function'&&!OBC.__mwOcBc){
  var BCW=function(n){return new OBC((typeof n==='string'&&n===CHS)?n+p:n)};
  BCW.prototype=OBC.prototype;BCW.__mwOcBc=1;window.BroadcastChannel=BCW;
}
function disable(el){if(!el)return;try{el.style.setProperty('pointer-events','none','important');el.style.setProperty('opacity','0.45','important');el.setAttribute('aria-disabled','true');}catch(_){}}
function foreign(el){var d=el.getAttribute?el.getAttribute('data-project'):null;return !!d&&d!==wt;}
// v2.2.7 dropped the [data-project] identity anchor (plan §2.4) and added two
// new ways to open another directory: the home column's add-project button and
// the add-project row inside home-projects-dropdown. Both get the SAME
// disable() rule (visible but inert), matched by data-action only — never by
// display name or data-project-name. qsel keeps the scan scoped to a subtree
// so a portal rendered outside the home aside is still covered.
//
// fix2 (T06 real-page attribution): the guard is ENTRY-LEVEL only (plan §D2).
// T04 additionally greyed every HOST/ancestor of an add entry (an ancestor
// walk, a static dropdown-container rule and a host branch in the observer).
// On the real v2.2.7
// DOM the add entry sits inside the containers that carry the project rows,
// and at scan time no row had rendered yet, so the row-presence exemption
// could not fire: 13 ancestors (content-wrap with 251 children, aside, a
// titlebar BUTTON) all ended up pointer-events:none!important and the whole
// page was a dead shell. Host-level grey-out is therefore removed: hosts
// stay reachable, late add entries appearing in a dropdown/portal are caught
// at entry level by the MutationObserver, and verify()'s currentRowCollateral
// still fails the round if anything ever greys the current project row chain.
function isAddEntry(el){var a=null;try{a=el.getAttribute?el.getAttribute('data-action'):null}catch(_){}return a==='home-add-project'||a==='home-add-project-row';}
// inertNode reads back what disable() leaves behind (aria-disabled, or an
// inline pointer-events:none) through the DOM APIs a browser really offers.
function inertNode(el){if(!el)return false;var a=null;try{a=el.getAttribute?el.getAttribute('aria-disabled'):null}catch(_){}if(a==='true')return true;var pe='';try{pe=el.style&&el.style.getPropertyValue?el.style.getPropertyValue('pointer-events'):''}catch(_){}if(pe==='none')return true;try{if(!pe&&el.style&&el.style.pointerEvents==='none')pe='none'}catch(_){}return pe==='none'}
// currentRowCollateral counts greyed nodes on the current project row and its
// host chain (row → scroll → dropdown/portal, max 8 steps, stopping at page
// landmarks). It is the R2-F2 anti-false-green anchor: v2 has no
// [data-project], so without this check a collateral host-grey (manual or by
// any future regression of the removed host rules) still verified as ok.
function currentRowCollateral(){var rows=qsel(document,'[data-component="home-project-row"]'),n=null,i,hits=0;for(i=0;i<rows.length;i++){n=rows[i];if(inertNode(n))hits++;for(var j=0;j<8&&(n=n.parentElement);j++){if(isRegion(n))break;if(inertNode(n))hits++}}return hits}
// isRegion is retained ONLY for currentRowCollateral/verify (the walk from
// the project row stops at page landmarks so a landmark itself is never
// counted as collateral); the entry-level guard needs no such stop any more.
function isRegion(el){var t='';try{t=(el&&el.tagName||'').toLowerCase()}catch(_){}return t==='html'||t==='body'||t==='main'||t==='nav'||t==='header'||t==='footer'||el===document.documentElement}
function disableSelf(el){if(!el||el.nodeType!==1||!el.getAttribute||isRegion(el))return;if(isAddEntry(el))disable(el);var t='';try{t=(el.tagName||'').toLowerCase()}catch(_){}if(t==='button'&&el.getAttribute('aria-label')==='Open project')disable(el);}
function qsel(root,sel){var out=[],i,els;try{els=(root&&root.querySelectorAll)?root.querySelectorAll(sel):null;if(!els)return out;for(i=0;i<els.length;i++)out.push(els[i])}catch(_){}return out;}
// fixAssetEl adapts root-relative URLs on runtime-created resource nodes —
// T06 real-device attribution: opencode's vite preload-helper builds
// <link rel="stylesheet"> at RUNTIME (setAttribute('href','/_assets/list-*.
// css') then head.appendChild). The absolute path BYPASSES the injected
// <base>: <base> only redirects RELATIVE resolution, a leading-slash URL is
// already origin-absolute, so the browser requests it on the myworktree
// parent origin where no /_assets/* route exists (measured: parent origin
// 404, /__opencode/<id>/_assets/… 200, upstream direct 200; user toast
// "Unable to preload CSS for …/_assets/list-BHdRw_Na.css"). fixProxyHTML
// only rewrites the served HTML's attributes, so it cannot reach these
// late nodes. fixAssetUrl is idempotent (already-prefixed values are kept)
// and never touches protocol-relative //host/x or scheme URLs (data:, blob:
// — they fail the leading-single-slash test). Covered: link→href,
// script/img/source→src, use→href, per the T06 fix3 brief.
function fixAssetUrl(u){return typeof u==='string'&&u.charAt(0)==='/'&&u.charAt(1)!=='/'&&u.slice(0,p.length)!==p}
function fixAssetAttr(el,at){try{var v=el.getAttribute?el.getAttribute(at):null;if(fixAssetUrl(v))el.setAttribute(at,p+v)}catch(_){}}
function fixAssetEl(el){if(!el||el.nodeType!==1||!el.getAttribute||!el.setAttribute)return;var t='';try{t=(el.tagName||'').toLowerCase()}catch(_){}if(t==='link'||t==='use')fixAssetAttr(el,'href');else if(t==='script'||t==='img'||t==='source')fixAssetAttr(el,'src');}
// sweepAssets fixes the node itself plus every asset descendant (the added
// node is often an innerHTML-shaped container carrying several link/script/
// img children). qsel swallows unsupported selectors, so foreign mock DOMs
// from the other fixtures keep working unchanged.
function sweepAssets(root){if(!root)return;fixAssetEl(root);var els=qsel(root,'link,script,img,source,use');for(var k=0;k<els.length;k++)fixAssetEl(els[k]);}
// isAssetAttr is the single table of (tag,url-attribute) pairs the proxy owns
// — the same set fixAssetEl sweeps, now also enforced at the ASSIGNMENT point.
function isAssetAttr(t,n){return(n==='href'&&(t==='link'||t==='use'))||(n==='src'&&(t==='script'||t==='img'||t==='source'))}
// patchAssetAssign rewrites root-relative asset URLs at the ASSIGNMENT point
// instead of after the fact. T06 fix3-flow raw (real click stream, 117 bare
// /_assets/*.js 404s on the project page): a MutationObserver callback runs
// in a MICROTASK queued after the mutation, while the browser starts a
// resource fetch synchronously at the href/src assignment — so for the real
// producer order (appendChild(node) first, then node.href='/…' — vite's
// preload-helper plus modulepreload on inserted links) an observer-level sweep
// can NEVER precede the bare request, no matter how it is scheduled. Wrapping
// the two assignment entry points makes the rewrite deterministic: the value
// the native setter sees is already prefixed, so no bare URL is ever resolved.
// Scope is deliberately the asset assignment points ONLY: fetch/XHR/
// EventSource/Worker/WebSocket/sendBeacon keep their existing r() interception
// above, history routing and the store stay untouched (fix4 brief).
// Idempotent twice over: fixAssetUrl leaves prefixed/scheme///values alone,
// and each wrapper is marked so a re-run never double-wraps. Every step is
// inside try/catch and each interface is optional, so a partial or failed
// patch (frozen prototype, exotic DOM) degrades to fix3's sweep behaviour
// rather than throwing and killing the rest of the injected script.
// SVGUseElement.href is intentionally NOT wrapped: per spec it is a read-only
// SVGAnimatedString, not a DOMString, so there is no setter to wrap — <use>
// stays covered by the setAttribute wrapper plus the observer/initial sweep.
function patchAssetAssign(){
  try{
    var D=Object.getOwnPropertyDescriptor;if(!D)return;
    var EL=window.Element&&window.Element.prototype;
    if(EL&&typeof EL.setAttribute==='function'){
      var osa=EL.setAttribute;
      if(!osa.__mwOcAsset){
        var sa=function(n,v){try{if(typeof v==='string'){var t='';try{t=(this.tagName||'').toLowerCase()}catch(_t){}if(isAssetAttr(t,n)&&fixAssetUrl(v))v=p+v}}catch(_){}return osa.call(this,n,v)};
        sa.__mwOcAsset=1;EL.setAttribute=sa;
      }
    }
    var ifs=[['HTMLLinkElement','href'],['HTMLScriptElement','src'],['HTMLImageElement','src'],['HTMLSourceElement','src']];
    // wrapProp installs the wrapper for one interface/attribute pair in its
    // OWN scope: a shared loop variable would let every installed getter close
    // over the LAST pair's native getter (var hoisting), silently breaking the
    // href/src reads of the earlier interfaces.
    function wrapProp(PR,at){
      try{
        var d=D(PR,at);if(!d||!d.get||!d.set||d.set.__mwOcAsset)return;
        var gs=d.get,ss=d.set;
        var set=function(v){try{if(fixAssetUrl(v))v=p+v}catch(_){}return ss.call(this,v)};
        set.__mwOcAsset=1;
        Object.defineProperty(PR,at,{configurable:d.configurable,enumerable:d.enumerable,get:function(){return gs.call(this)},set:set});
      }catch(_){}
    }
    for(var i=0;i<ifs.length;i++){
      try{
        var I=window[ifs[i][0]];var PR=I&&I.prototype;if(!PR)continue;
        wrapProp(PR,ifs[i][1]);
      }catch(_){}
    }
  }catch(_){}
}
patchAssetAssign();
function filter(root){
  if(!root||!root.querySelectorAll)return;
  var i,els;
  if(wt){els=root.querySelectorAll('[data-project]');for(i=0;i<els.length;i++){if(foreign(els[i]))disable(els[i]);}}
  els=root.querySelectorAll('button[aria-label="Open project"]');for(i=0;i<els.length;i++)disable(els[i]);
  els=qsel(root,'[data-action="home-add-project"]');for(i=0;i<els.length;i++)disable(els[i]);
  els=qsel(root,'[data-action="home-add-project-row"]');for(i=0;i<els.length;i++)disable(els[i]);
}
// The add-project entry rules are also static CSS: a portal entry that
// appears after the last poll is inert from the moment it renders. Only
// ENTRY-scoped selectors live here — T04's host-level aside selector over
// the projects-scroll slot was removed after it
// greyed the live column on the real v2.2.7 page.
var st=document.createElement('style');st.textContent='[data-action="project-switch"]:not([data-project="'+wt+'"]){pointer-events:none!important;opacity:.45!important}[data-action="home-add-project"],[data-action="home-add-project-row"]{pointer-events:none!important;opacity:.45!important}';(document.head||document.documentElement).appendChild(st);
function run(){filter(document);}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',run);}else{run();}
var mo=new MutationObserver(function(muts){
  for(var i=0;i<muts.length;i++){
    var ns=muts[i].addedNodes;
    for(var j=0;j<ns.length;j++){
      var n=ns[j];
      if(n&&n.nodeType===1){
        // T06 fix3: fix root-relative asset URLs on every added node and
        // its subtree (vite preload-helper's runtime <link> — see
        // fixAssetEl). Idempotent, so re-deliveries never double-prefix.
        sweepAssets(n);
        disableSelf(n);
        if(n.getAttribute&&n.getAttribute('data-project')&&foreign(n))disable(n);
        if(n.querySelectorAll)filter(n);
      }
    }
  }
});
function obs(){if(document.documentElement)mo.observe(document.documentElement,{childList:true,subtree:true});}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',obs);}else{obs();}
// One-shot sweep of the initial document: defence-in-depth for any
// root-relative asset attribute fixProxyHTML's whitelist would miss
// (attribute spellings, inline-injected markup). The added-node observer
// above covers everything created afterwards; vite sets href/src BEFORE
// appendChild, so childList-only observation is sufficient for the
// observed producers.
function sweep(){sweepAssets(document);}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',sweep);}else{sweep();}
function report(status,detail){try{parent.postMessage({type:'mw-oc/hidden-report',status:status,detail:detail},'*');}catch(_){}}
// L2 classifies the rendered structure instead of accepting any generic
// anchor. v1 keeps the project identity in the DOM ([data-project]); v2.2.7
// moved it into the store, so home-project-row / home-add-project-row /
// home-projects-dropdown are the only structural anchors it offers. A bare
// home-session-search proves only that the page shell exists — on its own it
// never unlocks the hiding verdict (plan §2.4 / §D3).
function q1(sel){var e=null;try{e=document.querySelector(sel)}catch(_){}return e}
function structure(){
  if(document.querySelectorAll('[data-project]').length>0||q1('[data-component="sidebar-rail"]')||q1('[data-action="project-switch"]'))return 'v1';
  if(q1('[data-component="home-project-row"]')||q1('[data-action="home-add-project-row"]')||q1('[data-component="home-projects-dropdown"]'))return 'v2';
  return '';
}
function enabledCount(els){var n=0;for(var i=0;i<els.length;i++){if(els[i].getAttribute&&els[i].getAttribute('aria-disabled')!=='true')n++}return n}
// verify checks what can actually be proven in this structure. Project
// identity is NEVER inferred from a visible name, a row count or
// data-project-name: in v2 the rows can only descend from the store this
// instance normalized (marker checked by the caller), and what L3 measures is
// that every known switch/add entry is inert. 'ok' therefore means "the
// mis-click guard is verified", not "foreign projects are unreachable".
function verify(kind){
  var i,el,d,els=document.querySelectorAll('[data-project]');
  var foreignEnabled=0,currentDisabled=0,emptyValue=0;
  for(i=0;i<els.length;i++){
    el=els[i];d=el.getAttribute('data-project');
    if(d===null||d===''){emptyValue++;continue;}
    if(d!==wt){if(el.getAttribute('aria-disabled')!=='true')foreignEnabled++}
    else if(el.getAttribute('aria-disabled')==='true')currentDisabled++;
  }
  if(emptyValue>0)return{state:'fail',status:'structure-changed',detail:'unverifiable project identity in '+kind+' DOM: '+emptyValue+' [data-project] anchor(s) carry an empty value'};
  var addCols=qsel(document,'[data-action="home-add-project"]');
  var addRows=qsel(document,'[data-action="home-add-project-row"]');
  var addFound=addCols.length+addRows.length;
  var addEnabled=enabledCount(addCols)+enabledCount(addRows);
  var openEnabled=enabledCount(document.querySelectorAll('button[aria-label="Open project"]'));
  if(kind==='v2'){
    if(document.querySelectorAll('[data-component="home-project-row"]').length===0)return{state:'pending',detail:'v2 project list not rendered yet (no [data-component="home-project-row"]) - data still loading, an empty list is not proof'};
    if(addFound===0)return{state:'pending',detail:'no v2 add-project entry in the DOM ([data-action="home-add-project"] / [data-action="home-add-project-row"]) - the guard cannot be verified'};
  }
  // R2-F2: in v2 the current project row is the only proof that the current
  // project stayed reachable. If it — or any host container up the chain — is
  // greyed, the guard disarmed the working project instead of the cross
  // entry, so the round must not verify as ok.
  var collateral=kind==='v2'?currentRowCollateral():0;
  if(addEnabled>0||openEnabled>0||foreignEnabled>0||currentDisabled>0||collateral>0){
    var msg=JSON.stringify({structure:kind,addProjectEnabled:addEnabled,addProjectFound:addFound,openProjectEnabled:openEnabled,foreignEnabled:foreignEnabled,currentDisabled:currentDisabled>0,currentRowHostInert:collateral});
    if(collateral>0)msg='current project row [data-component="home-project-row"] or one of its dropdown/portal hosts is greyed out (collateral damage on the current project) - '+msg;
    return{state:'fail',status:'disable-failed',detail:msg};
  }
  // The ok wording is deliberately honest about WHAT was proven. A v2 round may
  // only reach this line when the served /api/location proof is in hand (the
  // gate in tick), so the detail names the directory and project ID upstream
  // itself answered. A v1 round has no such endpoint: its ok still means only
  // "the entry-level guard held", never "the directory was migrated (§8.1-3).
  if(kind==='v2'){
    var mk=window.__mwOcStoreNorm||{};
    return{state:'ok',detail:'v2 verified: upstream /api/location proof directory='+String(mk.proofDir||'')+' project='+String(mk.projectID||'')+' (store current-only to that real ID, no legacy local preseed), add-project entries disabled ('+addFound+'), no enabled switch/add entry left in the DOM; mis-click guard only, not hard isolation'};
  }
  return{state:'ok',detail:'v1 verified: store normalized to the current worktree (window.__mwOcStoreNorm), add-project entries disabled ('+addFound+'), no enabled switch/add entry left in the DOM; mis-click guard only, not hard isolation'};
}
var checks=0,maxChecks=20,graceChecks=6,l2=null,stable=0;
function finish(status,detail){if(l2){clearInterval(l2);l2=null}report(status,detail)}
function tick(){
  checks++;
  // Without a verified current-only store nothing rendered below is provable,
  // so a failed normalization ends the round immediately as non-ok.
  var sm=window.__mwOcStoreNorm;
  if(!sm||sm.ok!==true||sm.worktree!==wtp){finish('store-normalization-failed','instance store not normalized to the current worktree, project entries unverifiable: '+String((sm&&sm.error)||'missing window.__mwOcStoreNorm marker'));return;}
  var kind=structure();
  if(!kind){
    // Nothing identifiable rendered YET. A real v2 home mounts its project
    // anchors after the shell (reviewer probe: the v2 list appeared at
    // 2500ms), so failing closed on the first poll produced a reachable false
    // red that the frontend keeps on screen without re-checking. Plan
    // README §D3 requires bounded polling while data is still loading, so the
    // unrecognised state is tolerated for graceChecks polls (≈3s) and only
    // then reported non-ok — still inside the committed fail-closed window.
    // Only generic anchors like home-session-search prove nothing, so the
    // detail still names every v1 and v2 anchor that stayed missing; a
    // recognised structure that never converges keeps maxChecks (20×500ms).
    if(checks>=graceChecks)finish('structure-changed','unrecognised structure: only generic anchors (home-session-search) - no v1 verifiable [data-project] project anchor (sidebar-rail/project-switch) and no v2 anchor (home-project-row/home-add-project-row/home-projects-dropdown) in DOM after '+graceChecks+' polls ('+(graceChecks/2)+'s of bounded polling, poll '+checks+')');
    return;
  }
  var v=verify(kind);
  if(v.state==='pending'){
    if(checks>=maxChecks)finish('structure-changed',kind+' structure recognised but its invariants stayed unverified after '+(maxChecks/2)+'s - '+v.detail);
    return;
  }
  if(v.state==='fail'){finish(v.status,v.detail);return;}
  // batch 4a (T06 §8.1-3): a v2 round only reaches ok when the served page
  // carried an ACCEPTED location proof — upstream echoed THIS instance's
  // directory and named a real project ID for it, and the store was written to
  // exactly that ID. Without it a v2 home page can render a project row for a
  // directory that is not this instance's (or none at all), so the round ends
  // non-ok with the reason instead of dressing a prewrite up as a migration.
  // v1 needs no such evidence: its identity is in the DOM ([data-project]) and
  // v1 upstreams have no /api/location at all.
  if(kind==='v2'&&!(lpo&&sm&&sm.proof===true&&sm.proofDir===wtp&&typeof sm.projectID==='string'&&sm.projectID!=='')){finish('location-proof-unavailable','v2 verdict refused: no accepted /api/location proof for directory '+wtp+' (reason='+lreason+', projectID='+String((sm&&sm.projectID)||'')+'); a preseeded store is a prewrite, not proof the directory resolved');return;}
  // One clean pass is not proof: re-verify on the next poll so a list that
  // only looks complete (or a portal that re-enables an entry) cannot slip an
  // ok through.
  if(stable<1){stable++;return}
  finish('ok',v.detail);
}
// L2 starts on the same readyState gate as run() and obs(): the polling
// budget belongs to the rendered document, not to the inline script's own
// evaluation time (an interval started there burns the grace window while the
// page is still parsing and turns a loading shell into a false red).
function startL2(){if(!l2)l2=setInterval(tick,500);}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',startL2);}else{startL2();}
})();`, jsQuote(proxyPrefix), jsQuote(worktreeB64), jsQuote(worktree), dn, proof.scriptLiteral())
}

// buildImportMap returns the import map JSON spliced as
// <script type="importmap"> in front of <head>, or "" if it cannot be
// encoded (the injection is then simply skipped). It carries a single
// trailing-slash prefix entry, /_assets/ → <proxyPrefix>/_assets/, because
// that is the prefix vite's preload-helper hardcodes onto every runtime
// dependency before resolving it through import.meta.resolve / native
// import() (see fixProxyHTML, fix5). A trailing-slash key is a prefix map,
// so it covers every module and stylesheet under that prefix while leaving
// every other specifier — bare specifiers, /assets/ included — exactly as
// the upstream resolution behaved. encoding/json escapes < > & by default,
// so a hostile mount value can never terminate the script element early;
// the CSP hash is computed over these exact bytes.
func buildImportMap(proxyPrefix string) string {
	m, err := json.Marshal(map[string]map[string]string{
		"imports": {assetPrefix: proxyPrefix + assetPrefix},
	})
	if err != nil {
		return ""
	}
	return string(m)
}

// existingImportMapRe matches a script element that already declares an
// import map (double, single or unquoted type attribute, any case), so
// fixProxyHTML can stand back instead of adding a second map — Chrome keeps
// the first map it parses and ignores later ones, so a duplicate would
// silently override the prefix remap this fix depends on.
var existingImportMapRe = regexp.MustCompile(`(?is)<script[^>]*\btype\s*=\s*["']?importmap["']?[^>]*>`)

// assetPrefix is the runtime asset prefix opencode's vite preload-helper
// hardcodes and the only prefix fix5's import map owns.
const assetPrefix = "/_assets/"

// rewriteTagRe/rewriteAttrRe match a root-relative URL inside an HTML tag
// attribute. Anchored on "<tag … " plus a whitespace/quote before the
// attribute name ([\s"']), so data-src / xlink:href are NOT matched, and
// property-style JS assignments (`el.src="/x"`) are NOT matched (no
// whitespace/quote before "src"). Idempotent: protocol-relative URLs and
// values already carrying the mount prefix are left untouched.
var (
	rewriteTagRe  = regexp.MustCompile(`(?i)<[a-zA-Z][^>]*>`)
	rewriteAttrRe = regexp.MustCompile(`(?i)([\s"'](?:src|href|action|poster)\s*=\s*["']?)(/[^"'>\s]*)`)
)

// rewriteRootAttrs prefixes every root-relative src/href/action/poster value
// with mount (e.g. /__opencode/abc123). Each whole tag is extracted first,
// then all matching attributes inside it are rewritten, so a tag with several
// rewriteable attributes (<video src=… poster=…>) is fully covered.
func rewriteRootAttrs(html []byte, mount string) []byte {
	if len(html) == 0 || mount == "" {
		return html
	}
	return rewriteTagRe.ReplaceAllFunc(html, func(tag []byte) []byte {
		return rewriteAttrRe.ReplaceAllFunc(tag, func(m []byte) []byte {
			sub := rewriteAttrRe.FindSubmatch(m)
			if len(sub) != 3 {
				return m
			}
			path := sub[2]
			if bytes.HasPrefix(path, []byte("//")) || bytes.HasPrefix(path, []byte(mount)) {
				return m // protocol-relative or already prefixed
			}
			out := make([]byte, 0, len(sub[1])+len(mount)+len(path))
			out = append(out, sub[1]...)
			out = append(out, mount...)
			out = append(out, path...)
			return out
		})
	})
}

// readBlob parses the per-kind blob persisted by the opencode-web
// driver (host/port/worktree) from the instance record.
func readBlob(raw json.RawMessage) (host, port, worktree string) {
	if len(raw) == 0 {
		return
	}
	var b struct {
		Host        string `json:"host"`
		Port        string `json:"port"`
		WorktreeAbs string `json:"worktree_abs"`
	}
	if json.Unmarshal(raw, &b) == nil {
		host = b.Host
		port = b.Port
		worktree = b.WorktreeAbs
	}
	return
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// proxyLogger returns the framework Manager's logger so the proxy
// can write per-request access lines. NewManager defaults to
// io.Discard, so production runs stay quiet unless the operator wires
// a real logger into the Manager.
func proxyLogger(m *framework.Manager) *log.Logger {
	if m == nil {
		return nil
	}
	return m.Logger
}
