package dsh_web

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
	"myworktree/internal/framework"
)

// newProxyFixture wires a proxyHandler against a mock upstream that
// echoes request facts (Host, Origin, query, body) so tests can assert
// the Director's rewriting.
func newProxyFixture(t *testing.T, cfg ProxyConfig, worktree string) (*proxyHandler, *httptest.Server, *ScopeTracker, *Handle) {
	t.Helper()
	tracker := NewScopeTracker()
	h := &Handle{instanceID: "inst-1", cwd: worktree}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		echo := map[string]any{
			"host":    r.Host,
			"origin":  r.Header.Get("Origin"),
			"referer": r.Header.Get("Referer"),
			"query":   r.URL.RawQuery,
			"path":    r.URL.Path,
			"token":   r.URL.Query().Get("token"),
			"cookie":  r.Header.Get("Cookie"),
		}
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			echo["body"] = string(b)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(echo)
	}))
	t.Cleanup(upstream.Close)

	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))
	ph := &proxyHandler{
		upstreamHost: u,
		upstreamPort: portOf(t, upstream.URL),
		worktree:     worktree,
		instanceID:   "inst-1",
		cfg:          cfg,
		tracker:      tracker,
		h:            h,
	}
	return ph, upstream, tracker, h
}

func portOf(t *testing.T, rawURL string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(strings.TrimPrefix(rawURL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func doProxy(t *testing.T, ph *proxyHandler, method, path string, body []byte, token string) (*http.Response, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:39999"+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", "http://127.0.0.1:39999")
	if token != "" {
		req.URL.RawQuery = "token=" + token
	}
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	resp := rec.Result()
	var echo map[string]any
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(resp.Body).Decode(&echo)
	}
	return resp, echo
}

func TestProxyLocalModeForwardsAndRewrites(t *testing.T) {
	ph, _, _, _ := newProxyFixture(t, ProxyConfig{BindHost: "127.0.0.1"}, "/wt")

	resp, echo := doProxy(t, ph, http.MethodGet, "/api/some/path", nil, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if echo["host"] == "127.0.0.1:39999" {
		t.Errorf("upstream Host not rewritten: %v", echo["host"])
	}
	if echo["origin"] != "" {
		t.Errorf("Origin not deleted: %q", echo["origin"])
	}
	if echo["token"] != "" {
		t.Errorf("token leaked upstream: %q", echo["token"])
	}
}

func TestProxyTokenGate(t *testing.T) {
	// T40: the gate answers from the shared dynamic source. AuthToken here is
	// a deliberate decoy (the startup snapshot / explicit -auth shape): the
	// gate must never read it, so a client presenting it gets 401 below.
	src := newDynToken("sekret")
	cfg := ProxyConfig{BindHost: "127.0.0.1", RequireToken: true, AuthToken: "startup-snapshot-decoy", ClientToken: src.source}
	ph, _, _, _ := newProxyFixture(t, cfg, "/wt")

	// No token, non-loopback client → 401, nothing forwarded.
	resp, _ := doProxy(t, ph, http.MethodGet, "/", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", resp.StatusCode)
	}
	assertRefusalIsTokenFree(t, resp, "sekret", "startup-snapshot-decoy")

	// Wrong token → 401.
	resp, _ = doProxy(t, ph, http.MethodGet, "/", nil, "wrong")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with wrong token = %d, want 401", resp.StatusCode)
	}
	assertRefusalIsTokenFree(t, resp, "sekret", "startup-snapshot-decoy")

	// T40: the startup snapshot an explicit -auth produced is NOT a credential
	// for this gate any more — only the shared dynamic source is.
	resp, _ = doProxy(t, ph, http.MethodGet, "/", nil, "startup-snapshot-decoy")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with the startup snapshot token = %d, want 401", resp.StatusCode)
	}
	assertRefusalIsTokenFree(t, resp, "sekret", "startup-snapshot-decoy")

	// Query token (first navigation) → 302 to the token-free URL, cookie
	// synced, nothing forwarded upstream. The embedded document must
	// never retain the token in its own location.search.
	resp, _ = doProxy(t, ph, http.MethodGet, "/", nil, "sekret")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status with token = %d, want 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("redirect Location = %q, want token-free %q", loc, "/")
	}
	// T45 (§5.F 第 5 条): the master token is no longer planted as a cookie.
	// The credential that opens a browser session here is the dsh lease, and
	// the query master token authenticates its own request only — so a
	// token-bearing navigation redirects WITHOUT any Set-Cookie at all.
	if sc := resp.Cookies(); len(sc) != 0 {
		t.Errorf("query-token navigation planted %d cookie(s), want none (lease-only cookies, T45)", len(sc))
	}

	// The legacy mw_token COOKIE no longer authenticates: the redirected
	// navigation has no lease, so it 401s and plants nothing (§5.F 第 2/5 条).
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/", nil)
	req.AddCookie(&http.Cookie{Name: "mw_token", Value: "sekret"})
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status with the legacy mw_token cookie = %d, want 401", rec.Code)
	}
	if sc := rec.Result().Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("a cookie refusal planted %d cookie(s), want none", len(sc))
	}

	// Loopback client bypasses the gate entirely — a local browser must
	// reach the embed even when the proxy binds the main listener's
	// non-loopback host (default 0.0.0.0 listen + remote token gate).
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/", nil)
	req.RemoteAddr = "127.0.0.1:53123"
	rec = httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status for loopback client = %d, want 200 (gate bypass)", rec.Code)
	}
}

// dynToken is the T40 test stand-in for the daemon-wide authn centre behind
// ProxyConfig.ClientToken: a mutable (token, loadOK) pair read per request
// from memory. It performs no file I/O — the real bridge is
// app.dshClientTokenSource over authn.Revocation.Snapshot, whose load
// semantics (error freezes the value, empty is a successful empty load) are
// pinned in internal/authn; what lives here is only the shape the dsh gate
// consumes.
type dynToken struct {
	mu     sync.Mutex
	token  string
	loadOK bool
	// gen rides along since R2-F1: the real bridge answers the generation from
	// the SAME Snapshot as the token, so this stand-in bumps it on a token
	// change and keeps it otherwise — no T40 assertion depends on its value.
	gen uint64
}

func newDynToken(token string) *dynToken { return &dynToken{token: token, loadOK: true} }

// set publishes a new state (rotation, empty, or a failed load).
func (d *dynToken) set(token string, loadOK bool) {
	d.mu.Lock()
	if token != d.token {
		d.gen++ // a rotation is a generation bump, as authn does it
	}
	d.token, d.loadOK = token, loadOK
	d.mu.Unlock()
}

// source is the bridge handed to ProxyConfig.ClientToken.
func (d *dynToken) source() (string, uint64, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.token, d.gen, d.loadOK
}

// remoteGateFixture is newProxyFixture with the mandatory remote token gate
// on, a non-loopback bind and an explicit upstream, so a test can watch what
// the upstream sees while the shared gate state changes underneath it.
func remoteGateFixture(t *testing.T, src *dynToken, authToken string, upstream *httptest.Server) *proxyHandler {
	t.Helper()
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))
	return &proxyHandler{
		upstreamHost: u,
		upstreamPort: portOf(t, upstream.URL),
		worktree:     "/wt",
		instanceID:   "inst-1",
		cfg: ProxyConfig{
			BindHost:     "0.0.0.0",
			RequireToken: true,
			AuthToken:    authToken,
			ClientToken:  src.source,
			// T45: the lease audience of this fixture daemon; a lease only ever
			// verifies for the process that minted it (§2.5 第 4 条).
			DaemonInstanceID: remoteAudience,
		},
		tracker: NewScopeTracker(),
		h:       &Handle{instanceID: "inst-1", cwd: "/wt"},
	}
}

// remoteAudience is the fixture daemon audience of the remote gate rows.
const remoteAudience = "remote-gate-fixture-aud"

// remoteGet serves one non-loopback request through ph carrying the dsh lease
// cookie MINTED UNDER `credential` (T45 §5.F 第 5 条: the browser credential is
// a lease, never the master token — so a row that names a superseded, foreign or
// decoy credential presents a lease signed with that same key and must be
// refused, while a row naming the current credential gets a valid lease). The
// loopback bypass never applies, so RemoteAddr stays in the documentation range.
func remoteGet(t *testing.T, ph *proxyHandler, path, credential string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999"+path, nil)
	if credential != "" {
		name, err := authn.CookieName(authn.PurposeDsh, remoteAudience)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := authn.IssueLease(credential, authn.PurposeDsh, remoteAudience, time.Hour, nil)
		if err != nil {
			t.Fatalf("mint fixture lease: %v", err)
		}
		req.AddCookie(&http.Cookie{Name: name, Value: lease})
	}
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	return rec.Result()
}

// assertRefusalIsTokenFree pins the shape of a REFUSAL (401 or 503): the
// body carries the classification only — never the startup / explicit -auth
// value, never the current or superseded dynamic token — and a refusal never
// plants a cookie on the proxy origin, because only a query-token SUCCESS may
// sync mw_token (§2.2 第 8 条, PLAN §5.C.3 第 1 条). The forbidden values are
// deliberately never printed into the failure message.
func assertRefusalIsTokenFree(t *testing.T, resp *http.Response, forbidden ...string) {
	t.Helper()
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(b)
	for _, f := range forbidden {
		if f != "" && strings.Contains(body, f) {
			t.Errorf("refusal body (status %d) carries a token value", resp.StatusCode)
		}
	}
	if sc := resp.Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("refusal (status %d) sent %d Set-Cookie header(s), want none", resp.StatusCode, len(sc))
	}
}

// TestProxyTokenGateDynamicRotation pins the core T40 behaviour: the gate
// reads the shared dynamic source per request, so a token rotated after the
// proxy was built authenticates new sessions and retires the old credential
// with 401 — no restart, no reload, no startup snapshot involved (PLAN
// §5.C.3 第 1 条). The first navigation with the NEW token still performs the
// existing cookie sync (302 to the token-free URL, cookie carrying the new
// value, never the superseded one).
func TestProxyTokenGateDynamicRotation(t *testing.T) {
	src := newDynToken("token-A")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	t.Cleanup(upstream.Close)
	ph := remoteGateFixture(t, src, "startup-snapshot-decoy", upstream)

	if resp := remoteGet(t, ph, "/", "token-A"); resp.StatusCode != http.StatusOK {
		t.Fatalf("status with the current token = %d, want 200", resp.StatusCode)
	}

	// Rotation by another process (`mw config set-auth`) — visible through the
	// shared snapshot, nothing re-created here.
	src.set("token-B", true)

	// The superseded credential is refused, and the refusal itself carries no
	// token value and plants no cookie.
	rejected := remoteGet(t, ph, "/", "token-A")
	if rejected.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with the superseded token = %d, want 401", rejected.StatusCode)
	}
	assertRefusalIsTokenFree(t, rejected, "token-A", "token-B", "startup-snapshot-decoy")
	if resp := remoteGet(t, ph, "/", "token-B"); resp.StatusCode != http.StatusOK {
		t.Fatalf("status with the rotated token = %d, want 200", resp.StatusCode)
	}

	// First navigation with ?token=B: 302 to the token-free URL and the
	// proxy-origin cookie synced to the CURRENT token.
	resp, _ := doProxy(t, ph, http.MethodGet, "/", nil, "token-B")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status with query token = %d, want 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("redirect Location = %q, want token-free %q", loc, "/")
	}
	// T45 (§5.F 第 5 条): the master token is never planted as a cookie any
	// more, so this navigation answers 302 with NO Set-Cookie at all.
	if sc := resp.Cookies(); len(sc) != 0 {
		t.Errorf("the query-token navigation planted %d cookie(s), want none", len(sc))
	}
	// The bootstrap credential after the rotation is a dsh lease minted under
	// the CURRENT token: 302 to the credential-free URL, and the proxy-origin
	// lease cookie planted with the remaining MaxAge (lengths and attributes
	// only — no lease or token value reaches test output, §2.2 第 8 条).
	freshLease, err := authn.IssueLease("token-B", authn.PurposeDsh, remoteAudience, 90*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	req2 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/?"+authq.LeaseQueryParam+"="+freshLease, nil)
	rec2 := httptest.NewRecorder()
	ph.ServeHTTP(rec2, req2)
	resp2 := rec2.Result()
	if resp2.StatusCode != http.StatusFound || resp2.Header.Get("Location") != "/" {
		t.Errorf("post-rotation lease bootstrap = %d Location %q, want 302 to %q", resp2.StatusCode, resp2.Header.Get("Location"), "/")
	}
	name, err := authn.CookieName(authn.PurposeDsh, remoteAudience)
	if err != nil {
		t.Fatal(err)
	}
	planted := ""
	maxAge := 0
	for _, c := range resp2.Cookies() {
		if c.Name == name {
			planted, maxAge = c.Value, c.MaxAge
		}
	}
	if planted == "" || maxAge <= 0 || maxAge > 90*60 {
		t.Errorf("planted lease cookie unusable (present=%v MaxAge=%d)", planted == "", maxAge)
	}
	// And the same lease minted under the SUPERSEDED token is refused: the
	// rotation retires every lease signed with the old key, no restart needed.
	staleLease, err := authn.IssueLease("token-A", authn.PurposeDsh, remoteAudience, 90*time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp3 := remoteGet(t, ph, "/?"+authq.LeaseQueryParam+"="+staleLease, ""); resp3.StatusCode != http.StatusUnauthorized {
		t.Errorf("a lease minted under the superseded token = %d, want 401", resp3.StatusCode)
	}
}

// TestProxyTokenGateEmptyTokenKeepsRemoteClosed pins the DELIBERATE
// divergence from the main site (PLAN §5.C.3 第 1 条, T40 卡): when the
// shared token goes empty while RequireToken=true, the remote embed stays
// closed — every non-loopback new session answers 401, including a request
// presenting no credential at all, which the main site would pass through.
// The gate never degrades into unauthenticated remote access.
func TestProxyTokenGateEmptyTokenKeepsRemoteClosed(t *testing.T) {
	src := newDynToken("token-A")
	var mu sync.Mutex
	hits := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	t.Cleanup(upstream.Close)
	ph := remoteGateFixture(t, src, "token-A", upstream)

	// Non-empty → empty through the shared source.
	src.set("", true)

	for _, tc := range []struct{ name, path, cookie string }{
		{"no credential", "/", ""},
		{"superseded cookie", "/", "token-A"},
	} {
		resp := remoteGet(t, ph, tc.path, tc.cookie)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with an empty dynamic token = %d, want 401", tc.name, resp.StatusCode)
		}
		assertRefusalIsTokenFree(t, resp, "token-A")
	}
	// An empty ?token= navigation must 401 too, never 302 + cookie sync.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/?token=", nil)
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("empty query token = %d, want 401", rec.Code)
	}
	assertRefusalIsTokenFree(t, rec.Result(), "token-A")
	mu.Lock()
	if hits != 0 {
		t.Errorf("upstream saw %d requests while the dynamic token was empty, want 0", hits)
	}
	mu.Unlock()

	// Loopback still bypasses the gate — the divergence is about remote
	// clients only, and the local browser keeps its existing behaviour.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/", nil)
	req.RemoteAddr = "127.0.0.1:53123"
	rec = httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("loopback client with an empty dynamic token = %d, want 200 (bypass)", rec.Code)
	}
}

// TestProxyTokenGateEmptyToNonEmptyReopens pins the other half of the
// empty-token cycle: once a non-empty token is set again the gate reopens on
// the CURRENT value only — the credential accepted while the source was empty
// (none) and the superseded pre-empty one both stay 401.
func TestProxyTokenGateEmptyToNonEmptyReopens(t *testing.T) {
	src := newDynToken("token-A")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	t.Cleanup(upstream.Close)
	ph := remoteGateFixture(t, src, "startup-snapshot-decoy", upstream)

	src.set("", true)
	if resp := remoteGet(t, ph, "/", "token-A"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status while empty = %d, want 401", resp.StatusCode)
	}

	// Empty → non-empty through the shared source.
	src.set("token-C", true)
	if resp := remoteGet(t, ph, "/", "token-A"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("pre-empty token after reopening = %d, want 401", resp.StatusCode)
	}
	if resp := remoteGet(t, ph, "/", "startup-snapshot-decoy"); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("startup snapshot after reopening = %d, want 401", resp.StatusCode)
	}
	if resp := remoteGet(t, ph, "/", "token-C"); resp.StatusCode != http.StatusOK {
		t.Errorf("current token after reopening = %d, want 200", resp.StatusCode)
	}
}

// TestProxyTokenGateLoadFailureAnswersNewSessions503 pins the error
// classification of PLAN §5.C.3 第 1 条 against the main site (§2.1 读取失败
// row): once the shared centre has OBSERVED a refresh failure the token is
// unknown, so a new non-loopback session answers 503 — not 401 (the
// credential may be perfectly valid) and never a pass-through on the last
// successfully loaded token. A connection already established through the gate
// is untouched: the gate rules at session entry only.
func TestProxyTokenGateLoadFailureAnswersNewSessions503(t *testing.T) {
	src := newDynToken("token-A")
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fl, _ := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: one\n\n")
		if fl != nil {
			fl.Flush()
		}
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		_, _ = io.WriteString(w, "data: two\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	t.Cleanup(upstream.Close)
	ph := remoteGateFixture(t, src, "startup-snapshot-decoy", upstream)

	// An established stream that passed the gate on the healthy snapshot.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/api/stream", nil)
	streamLease, err := authn.IssueLease("token-A", authn.PurposeDsh, remoteAudience, time.Hour, nil)
	if err != nil {
		t.Fatal(err)
	}
	streamName, err := authn.CookieName(authn.PurposeDsh, remoteAudience)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: streamName, Value: streamLease})
	rec := httptest.NewRecorder()
	done := make(chan *http.Response, 1)
	go func() {
		ph.ServeHTTP(rec, req)
		done <- rec.Result()
	}()
	<-entered // the gate let it through and the upstream is mid-body

	// The centre now observes a read/parse failure: token UNKNOWN.
	src.set("token-A", false)

	close(release)
	resp := <-done
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("in-flight stream status = %d, want 200 (old connections unaffected)", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "data: two") {
		t.Errorf("in-flight stream was cut short: %q", body)
	}

	// New sessions while the state is unknown: 503, whatever they present,
	// including the still-retained token — no fallback to the last good value.
	for _, tc := range []struct{ name, path, cookie string }{
		{"retained valid cookie", "/", "token-A"},
		{"no credential", "/", ""},
	} {
		got := remoteGet(t, ph, tc.path, tc.cookie)
		if got.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("%s with an unknown token state = %d, want 503", tc.name, got.StatusCode)
		}
		assertRefusalIsTokenFree(t, got, "token-A", "startup-snapshot-decoy")
	}
	// A query-token navigation is refused as well: no cookie sync, no 302.
	got, _ := doProxy(t, ph, http.MethodGet, "/", nil, "token-A")
	if got.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("query token with an unknown token state = %d, want 503", got.StatusCode)
	}
	assertRefusalIsTokenFree(t, got, "token-A", "startup-snapshot-decoy")

	// Recovery: the next successful load reopens the gate on the same value.
	src.set("token-A", true)
	if got := remoteGet(t, ph, "/", "token-A"); got.StatusCode != http.StatusOK {
		t.Errorf("status after recovery = %d, want 200", got.StatusCode)
	}
}

// TestProxyTokenGateNoBridgeIsUnknownNotUnauthorized pins the fail-closed
// shape of an uninstalled bridge (a hand-assembled handler, never production,
// where app.New always installs the centre): unknown is 503, and the gate
// does NOT fall back to the AuthToken startup snapshot it no longer reads.
func TestProxyTokenGateNoBridgeIsUnknownNotUnauthorized(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))
	ph := &proxyHandler{
		upstreamHost: u,
		upstreamPort: portOf(t, upstream.URL),
		worktree:     "/wt",
		instanceID:   "inst-1",
		cfg:          ProxyConfig{BindHost: "0.0.0.0", RequireToken: true, AuthToken: "sekret"},
		tracker:      NewScopeTracker(),
		h:            &Handle{instanceID: "inst-1", cwd: "/wt"},
	}
	got := remoteGet(t, ph, "/", "sekret")
	if got.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status without a bridge = %d, want 503", got.StatusCode)
	}
	assertRefusalIsTokenFree(t, got, "sekret")
	mu.Lock()
	gatedHits := hits
	mu.Unlock()
	if gatedHits != 0 {
		t.Errorf("upstream saw %d gated requests without a token authority, want 0", gatedHits)
	}
	// Loopback bypass is unaffected by the missing bridge.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/", nil)
	req.RemoteAddr = "127.0.0.1:53123"
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("loopback status without a bridge = %d, want 200 (bypass)", rec.Code)
	}
}

// TestProxyStripsMwTokenCookieUpstream pins the credential-leak fix at the
// Director (T45 shape, PLAN §5.F 第 9 条): the browser authenticates this
// origin with mw_dsh_<audience>_lease — planted only by a verified lease
// bootstrap, which also clears the legacy mw_token — and the Director removes
// EVERY myworktree cookie (the lease, the legacy mw_token and any other mw_
// name) before forwarding, so the unauthenticated dsh subprocess never sees a
// myworktree credential — while unrelated cookies the SPA itself set still ride
// through in their original order.
func TestProxyStripsMwTokenCookieUpstream(t *testing.T) {
	cfg := ProxyConfig{BindHost: "127.0.0.1", RequireToken: true, AuthToken: "sekret"}
	ph, _, _, _ := newProxyFixture(t, cfg, "/wt")

	// Loopback client + mixed cookies: mw_token must not reach the
	// upstream; a foreign cookie (e.g. the dsh SPA's own) must.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/", nil)
	req.RemoteAddr = "127.0.0.1:53123"
	req.AddCookie(&http.Cookie{Name: "mw_token", Value: "sekret"})
	req.AddCookie(&http.Cookie{Name: "spa_pref", Value: "dark"})
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var echo map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&echo)
	upstreamCookie, _ := echo["cookie"].(string)
	if strings.Contains(upstreamCookie, "mw_token") {
		t.Errorf("mw_token leaked upstream in Cookie header %q", upstreamCookie)
	}
	if !strings.Contains(upstreamCookie, "spa_pref=dark") {
		t.Errorf("non-auth cookie dropped upstream: %q", upstreamCookie)
	}

	// mw_token alone → no Cookie header at all upstream.
	req = httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/", nil)
	req.RemoteAddr = "127.0.0.1:53123"
	req.AddCookie(&http.Cookie{Name: "mw_token", Value: "sekret"})
	rec = httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	_ = json.NewDecoder(rec.Body).Decode(&echo)
	if c, _ := echo["cookie"].(string); c != "" {
		t.Errorf("Cookie header %q still forwarded upstream, want empty", c)
	}
}

// TestProxyStripsRefererUpstream pins the Referer credential-leak fix: the
// first navigation may carry the legacy `?token=<master token>` or the T45
// one-shot `?mw_lease=<dsh lease>`, and the browser then replays that full URL
// in `Referer` on its same-origin follow-ups. The Director deletes the header
// outright, so BOTH credential shapes — the legacy token and the lease — are
// stripped and the dsh subprocess never sees either (§5.F 第 5/9 条).
func TestProxyStripsRefererUpstream(t *testing.T) {
	cfg := ProxyConfig{BindHost: "127.0.0.1", RequireToken: true, AuthToken: "sekret"}
	ph, _, _, _ := newProxyFixture(t, cfg, "/wt")

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999/api/some/path", nil)
	req.RemoteAddr = "127.0.0.1:53123" // loopback: gate bypassed, request forwarded
	req.Header.Set("Referer", "http://127.0.0.1:39999/?token=sekret")
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var echo map[string]any
	_ = json.NewDecoder(rec.Body).Decode(&echo)
	if ref, _ := echo["referer"].(string); ref != "" {
		t.Errorf("Referer leaked upstream: %q", ref)
	}
}

func TestProxyScopeRecording(t *testing.T) {
	ph, _, tracker, _ := newProxyFixture(t, ProxyConfig{BindHost: "127.0.0.1"}, "/wt")

	// dsh 0.2.x envelope: `<namespace>/<method>` endpoint + the verb's
	// object argument nested at payload.args.request.
	envelope := func(method string, request any) []byte {
		b, _ := json.Marshal(map[string]any{
			"type": "client-request", "rpcId": "r1", "method": method,
			"payload": map[string]any{"args": map[string]any{"request": request}},
		})
		return b
	}

	// Out-of-scope session/create {cwd} → recorded out-of-scope.
	doProxy(t, ph, http.MethodPost, "/api/session/create", envelope("session/create", map[string]string{"cwd": "/other"}), "")
	st, ok := tracker.Get("inst-1")
	if !ok || st.Scope != ScopeOutOfScope || st.Directory != "/other" {
		t.Errorf("out-of-scope record = %+v ok=%v", st, ok)
	}

	// In-scope workspace/create {path} → recorded in-scope.
	doProxy(t, ph, http.MethodPost, "/api/workspace/create", envelope("workspace/create", map[string]string{"path": "/wt"}), "")
	st, ok = tracker.Get("inst-1")
	if !ok || st.Scope != ScopeInScope {
		t.Errorf("in-scope record = %+v ok=%v", st, ok)
	}

	// GET (not POST) → no record (the observation is body-based).
	doProxy(t, ph, http.MethodGet, "/api/whatever", nil, "")
	st, _ = tracker.Get("inst-1")
	if st.Scope != ScopeInScope {
		t.Errorf("GET clobbered scope = %+v", st)
	}

	// Non-RPC body → no record.
	doProxy(t, ph, http.MethodPost, "/api", []byte(`{"hello":"world"}`), "")
	st, _ = tracker.Get("inst-1")
	if st.Scope != ScopeInScope {
		t.Errorf("non-RPC body clobbered scope = %+v", st)
	}

	// The 0.1.x flat payload (no args.request) carries nothing the 0.2
	// classifier can read: the last good record must survive untouched.
	doProxy(t, ph, http.MethodPost, "/api/session/create",
		[]byte(`{"type":"client-request","rpcId":"r1","method":"session/create","payload":{"cwd":"/legacy"}}`), "")
	st, _ = tracker.Get("inst-1")
	if st.Scope != ScopeInScope || st.Directory == "/legacy" {
		t.Errorf("flat 0.1 payload was classified: %+v", st)
	}
}

func TestClassifyRPCBody(t *testing.T) {
	// dsh 0.2.x envelope: `<namespace>/<method>` method names, target
	// fields at payload.args.request (verified live on 0.2.0-rc.2).
	env := func(method string, request any) []byte {
		b, _ := json.Marshal(map[string]any{
			"type": "client-request", "rpcId": "r1", "method": method,
			"payload": map[string]any{"args": map[string]any{"request": request}},
		})
		return b
	}

	cases := []struct {
		name     string
		body     []byte
		worktree string
		wsID     string // worktree's own workspace id (from bootstrap)
		want     Scope
		dir      string
		ok       bool
	}{
		{"session cwd in-scope", env("session/create", map[string]string{"cwd": "/wt"}), "/wt", "w1", ScopeInScope, "/wt", true},
		{"session cwd out-of-scope", env("session/create", map[string]string{"cwd": "/other"}), "/wt", "w1", ScopeOutOfScope, "/other", true},
		{"workspace/create in-scope", env("workspace/create", map[string]string{"path": "/wt"}), "/wt", "w1", ScopeInScope, "/wt", true},
		{"workspace/create out-of-scope", env("workspace/create", map[string]string{"path": "/x"}), "/wt", "w1", ScopeOutOfScope, "/x", true},
		{"session workspaceId in-scope", env("session/create", map[string]string{"workspaceId": "w1"}), "/wt", "w1", ScopeInScope, "w1", true},
		{"session workspaceId out-of-scope", env("session/create", map[string]string{"workspaceId": "w2"}), "/wt", "w1", ScopeOutOfScope, "w2", true},
		{"session workspaceId unknown worktree ws", env("session/create", map[string]string{"workspaceId": "w1"}), "/wt", "", ScopeInScope, "", false},
		{"non-RPC body", []byte(`{"foo":1}`), "/wt", "w1", ScopeInScope, "", false},
		{"wrong type", env("server-response", nil), "/wt", "w1", ScopeInScope, "", false},
		{"unknown method", env("settings/get", map[string]string{}), "/wt", "w1", ScopeInScope, "", false},
		{"empty request", env("session/create", map[string]string{}), "/wt", "w1", ScopeInScope, "", false},
		// `request:null` is ABSENT, not an empty object: decoding "null"
		// into a struct is a silent no-op, so the guard inside
		// decodeArgsRequest (not classifyRPC's empty-dir fallthrough)
		// must reject it.
		{"null request", env("session/create", nil), "/wt", "w1", ScopeInScope, "", false},
		{"null request workspace/create", env("workspace/create", nil), "/wt", "w1", ScopeInScope, "", false},
		// 0.1.x shapes are NOT understood any more (support dropped): the
		// dotted method name and the flat payload both classify nothing.
		{"legacy dotted method", []byte(`{"type":"client-request","rpcId":"r1","method":"session.create","payload":{"cwd":"/other"}}`), "/wt", "w1", ScopeInScope, "", false},
		{"legacy dotted workspace.create", []byte(`{"type":"client-request","rpcId":"r1","method":"workspace.create","payload":{"path":"/wt"}}`), "/wt", "w1", ScopeInScope, "", false},
		{"legacy flat payload", []byte(`{"type":"client-request","rpcId":"r1","method":"session/create","payload":{"cwd":"/other"}}`), "/wt", "w1", ScopeInScope, "", false},
		// The subagent namespace is PLURAL upstream — a singular
		// `subagent/prompt` names nothing and classifies nothing.
		{"singular subagent/prompt classifies nothing", env("subagent/prompt", map[string]string{"sessionId": "s1"}), "/wt", "w1", ScopeInScope, "", false},
	}
	for _, c := range cases {
		st, ok := classifyRPCBody(c.body, c.worktree, c.wsID)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
			continue
		}
		if ok {
			if st.Scope != c.want || st.Directory != c.dir {
				t.Errorf("%s: state = %+v, want scope=%s dir=%s", c.name, st, c.want, c.dir)
			}
		}
	}
}

// TestDecodeArgsRequestNullIsAbsent pins the structural guard: a
// payload whose args.request is `null` must fail to decode. `"null"` is
// 4 bytes (so a len()==0 emptiness check misses it) and unmarshalling
// "null" into a struct is a documented silent no-op returning nil —
// without the explicit comparison the call would "succeed" with an
// all-zero dst.
func TestDecodeArgsRequestNullIsAbsent(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		ok      bool
	}{
		{"null request", `{"args":{"request":null}}`, false},
		{"null request with whitespace", `{"args":{"request":  null  }}`, false},
		{"missing request", `{"args":{}}`, false},
		{"null args", `{"args":null}`, false},
		{"present request", `{"args":{"request":{"sessionId":"s1"}}}`, true},
		{"empty object request", `{"args":{"request":{}}}`, true},
	}
	for _, c := range cases {
		var dst struct {
			SessionID string `json:"sessionId"`
		}
		got := decodeArgsRequest(json.RawMessage(c.payload), &dst)
		if got != c.ok {
			t.Errorf("%s: decodeArgsRequest = %v, want %v", c.name, got, c.ok)
		}
	}
}

// TestProxyBridgeGatedOnRemoteCapable pins the remote bridge gate:
// with cfg.RequireToken=true but blob.RemoteCapable=false (a pre-0.2
// dsh shape — token-bearing but below the 0.2.0 remote floor),
// startProxyListener must NOT construct the bridge. The shim URL, the
// bridge endpoint and HTML injection all belong to the bridge, so each
// falls through to the upstream untouched.
func TestProxyBridgeGatedOnRemoteCapable(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<html><head><title>x</title></head></html>")
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))

	// RequireToken=true but RemoteCapable zero-value false: no bridge.
	h := &Handle{instanceID: "inst-1", cwd: "/wt"}
	host, port, closeFn, err := startProxyListener(h, ProxyConfig{
		BindHost:     "127.0.0.1",
		RequireToken: true,
		AuthToken:    "sekret",
	}, u, portOf(t, upstream.URL), NewScopeTracker(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	base := "http://" + net.JoinHostPort(host, port)

	// Loopback client: the token gate bypasses, so every request is
	// forwarded — what matters is WHO answers.
	resp, err := http.Get(base + "/__mw/dsh-bridge.js")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), "MWWebSocket") {
		t.Error("bridge shim served by mw despite RemoteCapable=false")
	}
	resp, err = http.Get(base + "/api/remote.mux?mwbridge=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp, err = http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), `<script src="/__mw/dsh-bridge.js"></script>`) {
		t.Error("shim injected into HTML despite RemoteCapable=false")
	}

	mu.Lock()
	defer mu.Unlock()
	if seen["/__mw/dsh-bridge.js"] != 1 {
		t.Errorf("upstream saw /__mw/dsh-bridge.js %d times, want 1 (fell through)", seen["/__mw/dsh-bridge.js"])
	}
	if seen["/api/remote.mux"] != 1 {
		t.Errorf("upstream saw /api/remote.mux %d times, want 1 (fell through)", seen["/api/remote.mux"])
	}
}

// TestProxyWebSocketPassthrough drives a raw Upgrade handshake through
// the proxy and round-trips bytes — the dsh event channel
// (/api/remote.mux) depends on this path. The passthrough is
// path-generic: the proxy does not special-case the carrier path.
func TestProxyWebSocketPassthrough(t *testing.T) {
	// Upstream: an echo "websocket" that hijacks the connection.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "websocket" {
			http.Error(w, "not an upgrade", http.StatusBadRequest)
			return
		}
		conn, bufrw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		defer conn.Close()
		_, _ = bufrw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = bufrw.Flush()
		// Echo one line.
		line, err := bufrw.ReadString('\n')
		if err != nil {
			return
		}
		_, _ = bufrw.WriteString("echo:" + line)
		_ = bufrw.Flush()
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))
	ph := &proxyHandler{
		upstreamHost: u,
		upstreamPort: portOf(t, upstream.URL),
		worktree:     "/wt",
		instanceID:   "inst-1",
		cfg:          ProxyConfig{BindHost: "127.0.0.1"},
	}

	// Serve the proxy handler on a real listener.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: ph}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	conn, err := net.DialTimeout("tcp", ln.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := "GET /api/remote.mux HTTP/1.1\r\nHost: " + ln.Addr().String() + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "101") {
		t.Fatalf("handshake status = %q, want 101", strings.TrimSpace(status))
	}
	// Drain the remaining handshake headers.
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	if _, err := conn.Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	echo, err := br.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(echo) != "echo:ping" {
		t.Errorf("echo = %q, want echo:ping", strings.TrimSpace(echo))
	}
}

// fakePublisher is a minimal framework.Publisher for unit tests.
type fakePublisher struct {
	id         string
	markFailed func(reason string)
	updateBlob func(b json.RawMessage)
}

func (f *fakePublisher) InstanceID() string { return f.id }
func (f *fakePublisher) MarkRunning() error { return nil }
func (f *fakePublisher) MarkFailed(r string) error {
	if f.markFailed != nil {
		f.markFailed(r)
	}
	return nil
}
func (f *fakePublisher) MarkExited(c int) error { return nil }
func (f *fakePublisher) SetPID(p int) error     { return nil }
func (f *fakePublisher) UpdateKindBlob(b json.RawMessage) error {
	if f.updateBlob != nil {
		f.updateBlob(b)
	}
	return nil
}

// TestProxyListenerDeathFailsLoud pins the fail-loud contract for an
// unexpected proxy-listener death: the health loop probes only the
// UPSTREAM, so a dead proxy must mark the instance failed, clear the
// dead iframe URL from the blob, and tear the handle down (no silent
// white iframe, no orphaned "running" state).
func TestProxyListenerDeathFailsLoud(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("up"))
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))

	h := &Handle{instanceID: "inst-1", cwd: "/wt"}
	h.blob = Blob{IframeURL: "http://127.0.0.1:39998/"}

	marked := make(chan string, 1)
	var pp framework.Publisher = &fakePublisher{
		markFailed: func(r string) { marked <- r },
	}
	h.publisher.Store(&pp)

	// ServeTLS with a certificate that cannot load fails immediately
	// inside the serve goroutine → the death path must fire.
	dir := t.TempDir()
	_, _, closeFn, err := startProxyListener(h, ProxyConfig{
		BindHost: "127.0.0.1",
		TLSCert:  filepath.Join(dir, "missing-cert.pem"),
		TLSKey:   filepath.Join(dir, "missing-key.pem"),
	}, u, portOf(t, upstream.URL), NewScopeTracker(), log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()

	select {
	case reason := <-marked:
		if reason == "" {
			t.Error("MarkFailed called with empty reason")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy death did not mark the instance failed within 2s")
	}

	h.mu.Lock()
	dead := h.proxyDead
	iframe := h.blob.IframeURL
	h.mu.Unlock()
	if !dead {
		t.Error("proxyDead flag not set")
	}
	if iframe != "" {
		t.Errorf("blob.IframeURL = %q after listener death, want cleared", iframe)
	}
}

// TestProxyUpstreamMidBodyFailureAbortsConnection pins the fail-loud
// behavior when the upstream dies AFTER response headers were written
// (REVIEW-2026-08-15.md #4): a 502 is impossible at that point, so the
// proxy must abort the connection — the client sees an error, not a
// truncated response that looks like a success.
func TestProxyUpstreamMidBodyFailureAbortsConnection(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Declare 5 bytes, write 2, then return: the stdlib server
		// closes the connection mid-body.
		w.Header().Set("Content-Length", "5")
		_, _ = w.Write([]byte("ab"))
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))

	h := &Handle{instanceID: "inst-1", cwd: "/wt"}
	host, port, closeFn, err := startProxyListener(h, ProxyConfig{BindHost: "127.0.0.1"}, u, portOf(t, upstream.URL), NewScopeTracker(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()

	resp, err := http.Get("http://" + net.JoinHostPort(host, port) + "/")
	if err != nil {
		t.Fatalf("GET via proxy: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 (the failure is in the body stream)", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err == nil {
		t.Fatalf("mid-body upstream failure produced a clean body %q; want connection abort", body)
	}
	if strings.Contains(string(body), "dsh server unreachable") {
		t.Errorf("body contains the 502 JSON, but headers were already sent: %q", body)
	}
}

// TestProxySessionOwnMarking pins the write-driving RPC attribution: a
// verb that mutates the session log marks its args.request.sessionId as
// owned by this instance in the session watch, while a read-only
// session/list must NOT (listing sessions is not writing — marking it
// would suppress the foreign-activity warning exactly when it matters).
// Names/shapes are the dsh 0.2.x wire (`<namespace>/<method>` +
// payload.args.request; the subagent namespace is PLURAL).
//
// The table covers EVERY entry of ownSessionWriteMethods (proxy.go) and
// the coverage guard fails if the map grows a verb this table does not
// exercise: an unverified entry is a silent hole — a typo there
// (`session/promt`, a dropped `session/selectModel`) disables own
// attribution for that verb only, so a session this daemon really drives
// gets reported as foreign activity with every test still green.
func TestProxySessionOwnMarking(t *testing.T) {
	ph, _, _, _ := newProxyFixture(t, ProxyConfig{BindHost: "127.0.0.1"}, "/wt")

	envelope := func(method, request string) []byte {
		return []byte(`{"type":"client-request","rpcId":"r1","method":"` + method +
			`","payload":{"args":{"request":` + request + `}}}`)
	}
	ownIDs := func(w *SessionWatch) []string {
		w.mu.Lock()
		defer w.mu.Unlock()
		out := make([]string, 0, len(w.own))
		for id := range w.own {
			out = append(out, id)
		}
		sort.Strings(out)
		return out
	}

	// One case per entry of ownSessionWriteMethods. `want` is the exact
	// owned set after that single request: subagents/prompt contributes
	// TWO ids (parent + child), every other verb exactly one. Distinct ids
	// per verb, so a shared/misread id cannot pass by accident. The final
	// row is the `request:null` negative: decodeArgsRequest treats a null
	// request as absent (json.Unmarshal of "null" into a struct is a
	// silent no-op), so nothing is marked.
	cases := []struct {
		name    string
		method  string
		request string
		want    []string
	}{
		{"session/prompt", "session/prompt", `{"sessionId":"s-prompt"}`, []string{"s-prompt"}},
		{"session/cancel", "session/cancel", `{"sessionId":"s-cancel"}`, []string{"s-cancel"}},
		{"session/fork", "session/fork", `{"sessionId":"s-fork"}`, []string{"s-fork"}},
		{"session/rename", "session/rename", `{"sessionId":"s-rename"}`, []string{"s-rename"}},
		{"session/selectModel", "session/selectModel", `{"sessionId":"s-model"}`, []string{"s-model"}},
		{"session/attachment", "session/attachment", `{"sessionId":"s-attach"}`, []string{"s-attach"}},
		{"session/updateQueue", "session/updateQueue", `{"sessionId":"s-queue"}`, []string{"s-queue"}},
		{"subagents/prompt marks parent AND child", "subagents/prompt",
			`{"parentSessionId":"s-parent","childSessionId":"s-child"}`, []string{"s-child", "s-parent"}},
		{"request:null marks nothing", "session/prompt", `null`, []string{}},
	}

	// Coverage guard: the map is the source of truth — the table must
	// neither lag behind it nor invent verbs it does not own.
	covered := map[string]bool{}
	for _, c := range cases {
		covered[c.method] = true
	}
	for m := range ownSessionWriteMethods {
		if !covered[m] {
			t.Errorf("ownSessionWriteMethods entry %q has no case here — its own attribution is unverified", m)
		}
	}
	for m := range covered {
		if !ownSessionWriteMethods[m] {
			t.Errorf("table case %q is not in ownSessionWriteMethods (map and table drifted apart)", m)
		}
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			watch := NewSessionWatch(t.TempDir(), nil)
			ph.h.watch = watch
			resp, _ := doProxy(t, ph, http.MethodPost, "/api/"+c.method, envelope(c.method, c.request), "")
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("POST /api/%s status = %d, want 200", c.method, resp.StatusCode)
			}
			if got := ownIDs(watch); !reflect.DeepEqual(got, c.want) {
				t.Errorf("owned sessions = %v, want exactly %v", got, c.want)
			}
		})
	}

	// NEGATIVE: a read-only verb marks nothing (and must stay out of the
	// write set — that membership check is the load-bearing half).
	t.Run("session/list is read-only", func(t *testing.T) {
		if ownSessionWriteMethods["session/list"] {
			t.Fatal("session/list is in ownSessionWriteMethods — listing sessions is not writing")
		}
		watch := NewSessionWatch(t.TempDir(), nil)
		ph.h.watch = watch
		doProxy(t, ph, http.MethodPost, "/api/session/list", envelope("session/list", `{"sessionId":"s-readonly"}`), "")
		if got := ownIDs(watch); len(got) != 0 {
			t.Errorf("owned sessions = %v, want none for a read-only verb", got)
		}
	})

	// NEGATIVE: flat 0.1.x payload (no args.request) marks nothing — the
	// id simply is not there for the 0.2 reader.
	t.Run("flat 0.1.x payload marks nothing", func(t *testing.T) {
		watch := NewSessionWatch(t.TempDir(), nil)
		ph.h.watch = watch
		doProxy(t, ph, http.MethodPost, "/api/session/prompt",
			[]byte(`{"type":"client-request","rpcId":"r1","method":"session/prompt","payload":{"sessionId":"s-flat"}}`), "")
		if got := ownIDs(watch); len(got) != 0 {
			t.Errorf("owned sessions = %v, want none for a flat 0.1.x payload", got)
		}
	})

	// NEGATIVE: the SINGULAR `subagent/prompt` names nothing upstream (the
	// namespace is PLURAL) — it must neither classify nor mark, and must
	// stay out of the write set.
	t.Run("singular subagent/prompt marks nothing", func(t *testing.T) {
		if ownSessionWriteMethods["subagent/prompt"] {
			t.Fatal("singular subagent/prompt is in ownSessionWriteMethods — upstream the namespace is PLURAL")
		}
		watch := NewSessionWatch(t.TempDir(), nil)
		ph.h.watch = watch
		doProxy(t, ph, http.MethodPost, "/api/subagent/prompt", envelope("subagent/prompt", `{"sessionId":"s-singular"}`), "")
		if got := ownIDs(watch); len(got) != 0 {
			t.Errorf("owned sessions = %v, want none for the singular subagent namespace", got)
		}
	})

	// NEGATIVE: the dotted 0.1.x `workspace.create` is not a route and
	// not a known method — it classifies nothing (mirror of the
	// classifyRPCBody table case).
	t.Run("dotted workspace.create classifies nothing", func(t *testing.T) {
		body := []byte(`{"type":"client-request","rpcId":"r1","method":"workspace.create","payload":{"args":{"request":{"path":"/wt"}}}}`)
		if _, ok := classifyRPCBody(body, "/wt", "w1"); ok {
			t.Error("dotted workspace.create classified — 0.1.x dotted names are dead")
		}
		watch := NewSessionWatch(t.TempDir(), nil)
		ph.h.watch = watch
		doProxy(t, ph, http.MethodPost, "/api/workspace.create", body, "")
		if got := ownIDs(watch); len(got) != 0 {
			t.Errorf("owned sessions = %v, want none for a dotted workspace.create", got)
		}
	})
}

// TestProxySessionCreateResponseMarking pins the response tee: the
// session id of a session/create lives in the response VALUE
// ({sessionId}), not the request — the proxy must parse the streamed
// envelope and mark it owned.
func TestProxySessionCreateResponseMarking(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"server-response","rpcId":"r1","result":{"ok":true,"value":{"sessionId":"s-created"}}}`))
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))

	h := &Handle{instanceID: "inst-1", cwd: "/wt"}
	watch := NewSessionWatch(t.TempDir(), nil)
	h.watch = watch
	ph := &proxyHandler{
		upstreamHost: u,
		upstreamPort: portOf(t, upstream.URL),
		worktree:     "/wt",
		instanceID:   "inst-1",
		cfg:          ProxyConfig{BindHost: "127.0.0.1"},
		h:            h,
	}

	body := []byte(`{"type":"client-request","rpcId":"r1","method":"session/create","payload":{"args":{"request":{"cwd":"/wt"}}}}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:39999/api/session/create", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	watch.mu.Lock()
	_, marked := watch.own["s-created"]
	watch.mu.Unlock()
	if !marked {
		t.Error("session/create response id not marked as owned")
	}
}

// TestStartProxyListenerLifecycle starts the listener and verifies
// closeFn releases the port.
func TestStartProxyListenerLifecycle(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("up"))
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))

	h := &Handle{instanceID: "inst-1", cwd: "/wt"}
	host, port, closeFn, err := startProxyListener(h, ProxyConfig{BindHost: "127.0.0.1"}, u, portOf(t, upstream.URL), NewScopeTracker(), nil)
	if err != nil {
		t.Fatal(err)
	}
	addr := net.JoinHostPort(host, port)

	resp, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatalf("GET via proxy: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	closeFn()
	// The port must be released (idempotent close is exercised by
	// calling twice).
	closeFn()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err != nil {
			return // closed — good
		}
		conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("proxy port still accepting after closeFn")
}

// --- upstream browser-auth relay (auth.go; proxy Director/ModifyResponse) ---

// relayUpstream is a fake dsh >=0.1.2 server: the browser-auth token
// exchange (GET /?token=tok → 303 + `Set-Cookie: dsh-auth-x=y;
// HttpOnly`) and an /api surface gated on the minted cookie (401
// without it). It records what the proxy actually forwarded so tests
// assert on the wire truth, not on internals. (auth_test.go's
// newAuthUpstream fakes the exchange alone; this one also gates /api.)
type relayUpstream struct {
	srv *httptest.Server

	exchangeHits atomic.Int32 // token-exchange invocations
	slowExchange atomic.Bool  // exchange hangs until the caller's deadline fires
	plantCookie  atomic.Bool  // plant Set-Cookie: dsh-auth-planted=zzz on every response

	mu         sync.Mutex
	lastCookie string // last Cookie header seen on /api/*
}

func newRelayUpstream(t *testing.T) *relayUpstream {
	t.Helper()
	up := &relayUpstream{}
	up.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.URL.Query().Get("token") != "" {
			up.exchangeHits.Add(1)
			if up.slowExchange.Load() {
				// A wedged upstream: hang until the caller's own
				// deadline (the Director's 3 s cap) kills the request,
				// then return fast so httptest cleanup never waits.
				<-r.Context().Done()
				return
			}
			if r.URL.Query().Get("token") != "tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Add("Set-Cookie", "dsh-auth-x=y; Path=/; HttpOnly")
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api") {
			if up.plantCookie.Load() {
				// The response-side fence probe: the browser-facing
				// answer carries an upstream credential cookie that
				// must be stripped, plus a benign one that must survive.
				w.Header().Add("Set-Cookie", "dsh-auth-planted=zzz; Path=/; HttpOnly")
				w.Header().Add("Set-Cookie", "theme=light; Path=/")
			}
			up.mu.Lock()
			up.lastCookie = r.Header.Get("Cookie")
			up.mu.Unlock()
			if r.URL.Path == "/api/expire" {
				// Simulates upstream secret rotation: the relayed
				// cookie is suddenly rejected — the proxy must
				// invalidate and the NEXT request must re-mint.
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if !strings.Contains(r.Header.Get("Cookie"), "dsh-auth-x=y") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(up.srv.Close)
	return up
}

func (up *relayUpstream) lastAPICookie() string {
	up.mu.Lock()
	defer up.mu.Unlock()
	return up.lastCookie
}

// newAuthProxyFixture wires a proxyHandler whose Handle carries the
// SINGLE shared relay — built exactly like pumpAndWatch builds it — and
// the handler reads it back through the locking accessor, the same path
// startProxyListener uses.
func newAuthProxyFixture(t *testing.T, up *relayUpstream) (*proxyHandler, *Handle) {
	t.Helper()
	host, port, err := net.SplitHostPort(authorityOf(up.srv))
	if err != nil {
		t.Fatal(err)
	}
	h := &Handle{instanceID: "inst-1", cwd: "/wt"}
	h.auth = newUpstreamAuth("tok", authorityOf(up.srv))
	ph := &proxyHandler{
		upstreamHost: host,
		upstreamPort: port,
		worktree:     "/wt",
		instanceID:   "inst-1",
		cfg:          ProxyConfig{BindHost: "127.0.0.1"},
		h:            h,
		auth:         h.upstreamAuthRelay(),
	}
	return ph, h
}

// getViaProxy drives a browser-style GET through the handler; each
// cookieHdrs entry becomes its own Cookie header line (browsers send
// one, but the filter must cope with several).
func getViaProxy(t *testing.T, ph *proxyHandler, path string, cookieHdrs ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:39999"+path, nil)
	for _, c := range cookieHdrs {
		req.Header.Add("Cookie", c)
	}
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	return rec
}

// TestProxyAuthRelayInjectsCookie pins the happy path: a browser-style
// request carrying NO cookies gets the relay-minted dsh-auth-* pair
// injected (the upstream gate passes), and the mint is cached — the
// exchange stays off the per-request hot path.
func TestProxyAuthRelayInjectsCookie(t *testing.T) {
	up := newRelayUpstream(t)
	ph, _ := newAuthProxyFixture(t, up)

	rec := getViaProxy(t, ph, "/api/whoami")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (relay cookie must satisfy the upstream gate)", rec.Code)
	}
	if got := up.lastAPICookie(); got != "dsh-auth-x=y" {
		t.Errorf("upstream Cookie = %q, want exactly the relay pair %q", got, "dsh-auth-x=y")
	}
	if n := up.exchangeHits.Load(); n != 1 {
		t.Fatalf("exchange hits = %d, want 1 (first mint)", n)
	}

	// Cached: a second request must not re-mint.
	if rec := getViaProxy(t, ph, "/api/whoami"); rec.Code != http.StatusOK {
		t.Fatalf("second status = %d, want 200", rec.Code)
	}
	if n := up.exchangeHits.Load(); n != 1 {
		t.Errorf("exchange hits = %d after second request, want 1 (cached)", n)
	}
}

// TestProxyAuthRelayDropsBrowserForgedCookies pins the credential
// fence: browser-sent dsh-auth-* cookies (forged or stale) must NEVER
// reach the upstream — upstream credentials come only from the relay.
// Probes malformed/edge placements: forged cookie alone in its own
// header line, forged name mid-header with weird spacing, mw_token
// riding along, and a lookalike dsh-auth- VALUE under a benign name
// (only names are stripped).
func TestProxyAuthRelayDropsBrowserForgedCookies(t *testing.T) {
	up := newRelayUpstream(t)
	ph, _ := newAuthProxyFixture(t, up)

	rec := getViaProxy(t, ph, "/api/whoami",
		"dsh-auth-fake=1",
		"spa_pref=dark; dsh-auth-mid=2 ; mw_token=zzz",
		"pref=dsh-auth-just-a-value",
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	want := "spa_pref=dark; pref=dsh-auth-just-a-value; dsh-auth-x=y"
	if got := up.lastAPICookie(); got != want {
		t.Errorf("upstream Cookie = %q, want %q (forged dsh-auth-* and mw_token stripped, relay pair appended)", got, want)
	}
}

// TestProxyAuthRelayInvalidatesOnUpstream401 pins the rotation
// recovery: a 401 means the relayed cookie died (secret rotation,
// restart, expiry) — ModifyResponse must drop the cached cookie so the
// NEXT request re-mints.
func TestProxyAuthRelayInvalidatesOnUpstream401(t *testing.T) {
	up := newRelayUpstream(t)
	ph, _ := newAuthProxyFixture(t, up)

	if rec := getViaProxy(t, ph, "/api/ok"); rec.Code != http.StatusOK {
		t.Fatalf("first status = %d, want 200", rec.Code)
	}
	if n := up.exchangeHits.Load(); n != 1 {
		t.Fatalf("exchange hits = %d, want 1 (first mint)", n)
	}
	if rec := getViaProxy(t, ph, "/api/expire"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("rotation status = %d, want 401", rec.Code)
	}
	if rec := getViaProxy(t, ph, "/api/ok"); rec.Code != http.StatusOK {
		t.Fatalf("post-rotation status = %d, want 200 (re-mint must recover)", rec.Code)
	}
	if n := up.exchangeHits.Load(); n != 2 {
		t.Errorf("exchange hits = %d after rotation + retry, want 2 (invalidate forced a re-mint)", n)
	}
}

// TestProxyAuthRelayLegacyPassthrough pins the legacy contract: dsh
// <0.1.2 has no browser auth, so the relay is nil (Handle built outside
// Spawn) or disabled (empty token). Requests must pass with NO Cookie
// header added, and an upstream 401 must not produce invalidate side
// effects — no exchange is ever attempted.
func TestProxyAuthRelayLegacyPassthrough(t *testing.T) {
	up := newRelayUpstream(t)
	host, port, err := net.SplitHostPort(authorityOf(up.srv))
	if err != nil {
		t.Fatal(err)
	}

	for name, auth := range map[string]*upstreamAuth{
		"nil relay":      nil,
		"disabled relay": newUpstreamAuth("", authorityOf(up.srv)),
	} {
		t.Run(name, func(t *testing.T) {
			h := &Handle{instanceID: "inst-1", cwd: "/wt", auth: auth}
			ph := &proxyHandler{
				upstreamHost: host,
				upstreamPort: port,
				worktree:     "/wt",
				instanceID:   "inst-1",
				cfg:          ProxyConfig{BindHost: "127.0.0.1"},
				h:            h,
				auth:         auth,
			}
			rec := getViaProxy(t, ph, "/api/ok")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 (no relay cookie minted for legacy)", rec.Code)
			}
			if got := up.lastAPICookie(); got != "" {
				t.Errorf("upstream Cookie = %q, want empty (no header added)", got)
			}
			// The 401 invalidated nothing — a legacy relay never mints.
			if n := up.exchangeHits.Load(); n != 0 {
				t.Errorf("exchange hits = %d, want 0 (legacy relay never mints)", n)
			}
		})
	}
}

// TestProxyAuthRelayStripsUpstreamSetCookie pins the response-side
// fence: an upstream-planted dsh-auth-* Set-Cookie must never reach the
// browser — the proxy is the credential holder. Benign cookies survive.
func TestProxyAuthRelayStripsUpstreamSetCookie(t *testing.T) {
	up := newRelayUpstream(t)
	up.plantCookie.Store(true)
	ph, _ := newAuthProxyFixture(t, up)

	rec := getViaProxy(t, ph, "/api/ok")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	got := rec.Result().Header.Values("Set-Cookie")
	for _, v := range got {
		name, _, _ := strings.Cut(v, "=")
		if strings.HasPrefix(name, "dsh-auth-") {
			t.Errorf("upstream credential cookie reached the browser: %q", v)
		}
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "theme=light") {
		t.Errorf("Set-Cookie = %v, want only the benign cookie to survive", got)
	}
}

// TestProxyAuthRelaySlowExchange pins the hung-upstream bound: a wedged
// token exchange must not wedge the proxied request — the Director mint
// is capped and the request proceeds WITHOUT the cookie (the upstream
// 401 + SPA retry recovers). Healing the upstream must restore 200s.
func TestProxyAuthRelaySlowExchange(t *testing.T) {
	up := newRelayUpstream(t)
	up.slowExchange.Store(true)
	ph, _ := newAuthProxyFixture(t, up)

	start := time.Now()
	rec := getViaProxy(t, ph, "/api/ok")
	elapsed := time.Since(start)
	if elapsed > 8*time.Second {
		t.Fatalf("request took %s — the mint timeout failed to bound a wedged exchange", elapsed)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (forwarded without cookie)", rec.Code)
	}
	if got := up.lastAPICookie(); got != "" {
		t.Errorf("upstream Cookie = %q, want empty after mint timeout", got)
	}

	up.slowExchange.Store(false)
	if rec := getViaProxy(t, ph, "/api/ok"); rec.Code != http.StatusOK {
		t.Fatalf("post-heal status = %d, want 200 (retry recovers)", rec.Code)
	}
}

// === T28: the daemon audience travels with the proxy config ===
//
// The dsh proxy has TWO identities and they must never be confused:
// proxyHandler.instanceID names the dsh-web FRAMEWORK instance inside this
// daemon, while ProxyConfig.DaemonInstanceID names the myworktree PROCESS that
// owns the lease audience (mw_dsh_<audience>_lease, PLAN §2.5 第 3 条).
// dsh_web mints nothing: it carries whatever app.New minted.

// fixtureDaemonID is the test-only stand-in for app.New's mint (TASK T28:
// the generation fallback lives in _test.go files only).
func fixtureDaemonID(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("fixture daemon id: %v", err)
	}
	return hex.EncodeToString(b)
}

func TestProxyConfigCarriesDaemonAudienceIntoHandler(t *testing.T) {
	audience := fixtureDaemonID(t)
	ph, _, _, _ := newProxyFixture(t, ProxyConfig{
		BindHost:         "127.0.0.1",
		DaemonInstanceID: audience,
	}, "/wt")

	if ph.cfg.DaemonInstanceID != audience {
		t.Fatalf("proxy audience = %q, want the injected daemon id", ph.cfg.DaemonInstanceID)
	}
	if ph.instanceID == ph.cfg.DaemonInstanceID {
		t.Fatal("the framework instance id and the daemon audience are the same value; they name different things")
	}

	name, err := authn.CookieName(authn.PurposeDsh, ph.cfg.DaemonInstanceID)
	if err != nil {
		t.Fatalf("authn.CookieName(dsh, daemon audience): %v", err)
	}
	if want := "mw_dsh_" + audience + "_lease"; name != want {
		t.Fatalf("dsh cookie name = %q, want %q", name, want)
	}

	// Another daemon's audience yields another, non-colliding name — the
	// per-daemon cookie coexistence of §2.5 第 3/13 条.
	other, err := authn.CookieName(authn.PurposeDsh, fixtureDaemonID(t))
	if err != nil {
		t.Fatalf("authn.CookieName(dsh, other daemon): %v", err)
	}
	if other == name {
		t.Fatal("two daemons derived the same dsh cookie name")
	}
}

// TestProxyStarterSnapshotStillServesWithAudience pins that T28's new field
// changed no proxy behaviour: a listener started through ProxyStarterFn with an
// audience-bearing config still binds and still proxies, and a fixture without
// an audience still starts — dsh_web deliberately adds no identity gate here,
// because the driver fixtures in integration_test.go / integration_remote_test.go
// (off-limits to this task) build ProxyConfig without one, and the authority on
// the audience is the minting daemon plus authn's own validation.
func TestProxyStarterSnapshotStillServesWithAudience(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("up"))
	}))
	t.Cleanup(upstream.Close)
	u, _, _ := net.SplitHostPort(strings.TrimPrefix(upstream.URL, "http://"))

	audience := fixtureDaemonID(t)
	drv := &Driver{
		DataDir: t.TempDir(),
		Tracker: NewScopeTracker(),
	}
	drv.Proxy = ProxyConfig{BindHost: "127.0.0.1", DaemonInstanceID: audience}
	starter := drv.ProxyStarterFn()

	h := &Handle{instanceID: "inst-aud", cwd: t.TempDir()}
	// F3: the narrow observation seam (proxy.go observeProxyHandler) lets this
	// test read the handler the REAL startup path built, so the assertion is
	// about the production copy of ProxyConfig and not about a fixture-built
	// handler. Restored immediately — the package's other tests must not see
	// the hook.
	var seen *proxyHandler
	origObserver := observeProxyHandler
	observeProxyHandler = func(ph *proxyHandler) { seen = ph }
	defer func() { observeProxyHandler = origObserver }()

	host, port, closeFn, err := starter(h, u, portOf(t, upstream.URL))
	if err != nil {
		t.Fatalf("starter: %v", err)
	}
	defer closeFn()
	if host != "127.0.0.1" || port == "" || port == "0" {
		t.Fatalf("proxy bound %s:%s", host, port)
	}

	if seen == nil {
		t.Fatal("startProxyListener never built a handler for the observer")
	}
	if seen.cfg.DaemonInstanceID != audience {
		t.Fatalf("started handler audience = %q, want the injected daemon id", seen.cfg.DaemonInstanceID)
	}
	if seen.instanceID != "inst-aud" {
		t.Fatalf("started handler framework instance id = %q, want the Handle's instance id", seen.instanceID)
	}
	if seen.instanceID == seen.cfg.DaemonInstanceID {
		t.Fatal("the framework instance id leaked into the daemon audience slot")
	}

	resp, err := http.Get("http://" + net.JoinHostPort(host, port) + "/")
	if err != nil {
		t.Fatalf("GET through the started listener: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "up" {
		t.Fatalf("proxied through the audience-bearing listener: status %d body %q", resp.StatusCode, body)
	}

	// The audience-less fixture keeps starting: no new gate in this package.
	h2 := &Handle{instanceID: "inst-bare", cwd: t.TempDir()}
	_, _, closeBare, err := startProxyListener(h2, ProxyConfig{BindHost: "127.0.0.1"}, u, portOf(t, upstream.URL), NewScopeTracker(), nil)
	if err != nil {
		t.Fatalf("audience-less fixture listener must still start: %v", err)
	}
	closeBare()
}
