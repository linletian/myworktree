package dsh_web

// T45 — the dsh proxy's lease gate (PLAN §5.F 第 5 条, §2.5 第 3/4/5/8/9 条,
// §4.3.1 第 6 条). Every row drives the REAL gate (checkToken through
// ServeHTTP) with the REAL authn primitives (IssueLease/VerifyLease/CookieName)
// and an injected clock, so the assertions are about the contract and not about
// a replicated rule set:
//
//   - the one-shot ?mw_lease= of the first navigation authenticates, plants
//     mw_dsh_<audience>_lease with MaxAge = the lease's REMAINING seconds and
//     clears the legacy mw_token on the matching Path, and the proxy 302s to a
//     URL carrying neither token nor lease;
//   - the cookie then authenticates WITHOUT any Set-Cookie — the dsh session
//     inherits the main lease's expiry and can never renew it;
//   - expired, forged, tampered, wrong purpose, wrong audience (including a
//     daemon restart's new audience), the legacy mw_token cookie and an empty /
//     unknown master token all refuse, and only an exact query master token
//     still authenticates a direct API call — with no cookie at all;
//   - the verified expiry is what reaches RemoteBind (T19 shape), so the
//     ledger's timer, and therefore both ends of WS / SSE / bridge, ends with
//     the lease;
//   - upstream never sees an mw_ or browser dsh-auth-* cookie, and unrelated
//     cookies survive.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
)

// leaseTestAudience is this fixture daemon's audience (the value app.New would
// carry in ProxyConfig.DaemonInstanceID, T28).
const leaseTestAudience = "daemon-t45"

// fakeClock is the injected authn.Clock of these tests: one mutable instant,
// moved by the test itself, so mint, verify and the cookie's MaxAge all move
// together exactly as they do on the real clock (§5.F 第 1 条).
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// mintDsh mints a dsh-purpose lease for the fixture audience. ttl is the
// REMAINING lifetime the main lease would still have — the same inheritance
// internal/app/dshBootstrapLease performs — so the fixture mirrors production
// rather than inventing its own expiry policy.
func mintDsh(t *testing.T, master string, ttl time.Duration, clock *fakeClock) string {
	t.Helper()
	lease, err := authn.IssueLease(master, authn.PurposeDsh, leaseTestAudience, ttl, clock.now)
	if err != nil {
		t.Fatalf("mint dsh lease: %v", err)
	}
	return lease
}

// mintPurpose mints a lease of an arbitrary purpose/audience under the same
// key, for the cross-purpose and cross-audience rows.
func mintPurpose(t *testing.T, master string, purpose authn.Purpose, audience string, clock *fakeClock) string {
	t.Helper()
	lease, err := authn.IssueLease(master, purpose, audience, time.Hour, clock.now)
	if err != nil {
		t.Fatalf("mint %s lease: %v", purpose, err)
	}
	return lease
}

// leaseGateFixture is the remote-gate proxy with the daemon audience and the
// injected clock installed, plus the expiries RemoteBind was handed (T45: the
// bind's second argument is the datum under test).
type leaseGateFixture struct {
	ph       *proxyHandler
	src      *dynToken
	clock    *fakeClock
	mu       sync.Mutex
	expiry   []time.Time
	upstream *httptest.Server
}

func leaseGate(t *testing.T, master string, clock *fakeClock) *leaseGateFixture {
	t.Helper()
	src := newDynToken(master)
	f := &leaseGateFixture{src: src, clock: clock}
	f.upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"path":   r.URL.Path,
			"query":  r.URL.RawQuery,
			"cookie": r.Header.Get("Cookie"),
		})
	}))
	t.Cleanup(f.upstream.Close)
	cfg := ProxyConfig{
		BindHost:         "0.0.0.0",
		RequireToken:     true,
		ClientToken:      src.source,
		DaemonInstanceID: leaseTestAudience,
		LeaseClock:       clock.now,
		RemoteBind: func(gen uint64, expiry time.Time) (<-chan struct{}, func()) {
			f.mu.Lock()
			f.expiry = append(f.expiry, expiry)
			f.mu.Unlock()
			return nil, func() {}
		},
	}
	u, port, _ := splitHostPortT(t, f.upstream.URL)
	f.ph = &proxyHandler{
		upstreamHost: u,
		upstreamPort: port,
		worktree:     "/wt",
		instanceID:   "inst-1",
		cfg:          cfg,
		tracker:      NewScopeTracker(),
		h:            &Handle{instanceID: "inst-1", cwd: "/wt"},
	}
	return f
}

func splitHostPortT(t *testing.T, rawURL string) (string, string, string) {
	t.Helper()
	h, p, err := net.SplitHostPort(strings.TrimPrefix(rawURL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	return h, p, ""
}

// leaseGet sends one non-loopback request (the documentation-range RemoteAddr
// so the loopback bypass never applies) with an optional raw query and cookies.
func leaseGet(t *testing.T, ph *proxyHandler, pathAndQuery string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://192.0.0.1:40002"+pathAndQuery, nil)
	req.RemoteAddr = "192.0.2.7:51000"
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	return rec.Result()
}

// dshCookieName is the cookie name the gate must plant for the fixture
// audience, resolved through the production helper rather than hand-built.
func dshCookieName(t *testing.T) string {
	t.Helper()
	name, err := authn.CookieName(authn.PurposeDsh, leaseTestAudience)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

// TestProxyDshLeaseBootstrapPlantsCookieAndStripsQuery pins the main chain of
// PLAN §5.F 第 5 条: the first navigation carrying ?mw_lease= is answered 302
// to a URL that names neither token nor lease, plants
// mw_dsh_<audience>_lease with MaxAge = the lease's REMAINING seconds (never a
// fresh 24h) and clears the legacy mw_token on the same Path, and the redirected
// cookie navigation then rides the cookie to a 200 with NO further Set-Cookie.
func TestProxyDshLeaseBootstrapPlantsCookieAndStripsQuery(t *testing.T) {
	master := "master-t45-alpha"
	clock := newFakeClock(time.Unix(1_800_000_000, 0))
	f := leaseGate(t, master, clock)
	lease := mintDsh(t, master, 3*time.Hour, clock)

	resp := leaseGet(t, f.ph, "/?"+authq.LeaseQueryParam+"="+lease)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("first navigation with a lease = %d, want 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want the credential-free %q", loc, "/")
	}
	if strings.Contains(resp.Header.Get("Location"), "token=") ||
		strings.Contains(resp.Header.Get("Location"), authq.LeaseQueryParam) {
		t.Errorf("Location keeps a credential: %q", resp.Header.Get("Location"))
	}
	var planted, cleared *http.Cookie
	for _, c := range resp.Cookies() {
		switch c.Name {
		case dshCookieName(t):
			planted = c
		case "mw_token":
			cleared = c
		}
	}
	if planted == nil {
		t.Fatalf("gate planted no %s cookie (Set-Cookie: %v)", dshCookieName(t), resp.Header.Values("Set-Cookie"))
	}
	if planted.Value != lease {
		t.Error("planted cookie value is not the presented lease")
	}
	if !planted.HttpOnly || planted.SameSite != http.SameSiteLaxMode || planted.Path != "/" {
		t.Errorf("planted cookie attributes = HttpOnly:%v SameSite:%v Path:%q, want HttpOnly Lax /", planted.HttpOnly, planted.SameSite, planted.Path)
	}
	if planted.Secure {
		t.Error("Secure set on a plain-HTTP proxy")
	}
	if want := 3 * 3600; planted.MaxAge != want {
		t.Errorf("planted MaxAge = %d, want the remaining %d (never a fresh 24h)", planted.MaxAge, want)
	}
	if cleared == nil || (cleared.MaxAge > 0 && cleared.Value != "") {
		t.Errorf("legacy mw_token not cleared on the matching Path: %+v", cleared)
	}

	// The redirected navigation rides the cookie → 200, upstream reached, and
	// NO Set-Cookie: a cookie session never renews its own deadline.
	resp2 := leaseGet(t, f.ph, "/", &http.Cookie{Name: dshCookieName(t), Value: lease})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("cookie navigation = %d, want 200", resp2.StatusCode)
	}
	if sc := resp2.Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("cookie authentication re-issued cookies (%d Set-Cookie), want none — no renewal (§5.F 第 5 条)", len(sc))
	}
	body, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	var echo map[string]any
	_ = json.Unmarshal(body, &echo)
	if q, _ := echo["query"].(string); strings.Contains(q, "token=") || strings.Contains(q, authq.LeaseQueryParam) {
		t.Errorf("upstream query keeps a credential: %q", q)
	}

	// And the same cookie, one second before the deadline, still authenticates
	// with the SAME expiry handed to the bind — the whole session is bounded by
	// the main lease's instant.
	f.mu.Lock()
	n := len(f.expiry)
	f.mu.Unlock()
	if n < 2 {
		t.Fatalf("RemoteBind saw %d registrations, want 2", n)
	}
	if f.expiry[0].IsZero() || f.expiry[0].Unix() != clock.now().Add(3*time.Hour).Unix() {
		t.Errorf("lease session bind expiry = %v, want the lease's own deadline", f.expiry[0])
	}
	if !f.expiry[1].Equal(f.expiry[0]) {
		t.Errorf("cookie session expiry %v differs from the bootstrap's %v", f.expiry[1], f.expiry[0])
	}
}

// TestProxyDshLeaseCookieExpiresWithMainLease pins the inherited expiry: the
// session lives exactly up to the signed instant and dies at it, with no traffic
// and an unchanged master token — the dsh side of "保持主站 expiry" (§5.F 第 5
// 条). The master token is deliberately kept identical across the boundary so
// only the lease's own clock can change the verdict.
func TestProxyDshLeaseCookieExpiresWithMainLease(t *testing.T) {
	master := "master-t45-bravo"
	clock := newFakeClock(time.Unix(1_800_001_000, 0))
	f := leaseGate(t, master, clock)
	lease := mintDsh(t, master, 90*time.Second, clock)
	cookie := &http.Cookie{Name: dshCookieName(t), Value: lease}

	if resp := leaseGet(t, f.ph, "/", cookie); resp.StatusCode != http.StatusOK {
		t.Fatalf("before the deadline = %d, want 200", resp.StatusCode)
	}
	clock.advance(89 * time.Second)
	if resp := leaseGet(t, f.ph, "/", cookie); resp.StatusCode != http.StatusOK {
		t.Fatalf("one second before the deadline = %d, want 200", resp.StatusCode)
	}
	clock.advance(time.Second)
	resp := leaseGet(t, f.ph, "/", cookie)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("at the deadline = %d, want 401", resp.StatusCode)
	}
	assertRefusalIsTokenFree(t, resp, master, lease)
	if sc := resp.Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("an expired lease planted %d cookie(s) — no re-mint, no renewal", len(sc))
	}
}

// TestProxyDshLeaseGateRefusesForgedForeignAndLegacy is the refusal matrix of
// T45's 验证 column: expired, forged (another master token), tampered, wrong
// purpose, wrong audience, a daemon restart's new audience, the legacy mw_token
// cookie, no credential, and the empty / unknown master token. Every refusal is
// 401 (503 where the centre is unknown) and never plants a cookie (§2.5 第 4
// 条, §5.F 第 5 条).
func TestProxyDshLeaseGateRefusesForgedForeignAndLegacy(t *testing.T) {
	master := "master-t45-charlie"
	clock := newFakeClock(time.Unix(1_800_002_000, 0))
	f := leaseGate(t, master, clock)
	ph := f.ph
	name := dshCookieName(t)

	valid := mintDsh(t, master, time.Hour, clock)

	// A correctly signed lease of the WRONG purpose, and of the right purpose at
	// ANOTHER daemon's audience (the restart row: same token, new audience).
	mainLease := mintPurpose(t, master, authn.PurposeMain, leaseTestAudience, clock)
	portalLease := mintPurpose(t, master, authn.PurposePortal, leaseTestAudience, clock)
	otherAudience := mintPurpose(t, master, authn.PurposeDsh, "daemon-other", clock)

	// Forged: signed with a key the centre never held.
	forged := mintDsh(t, "attacker-key", time.Hour, clock)

	// Tampered: a valid lease whose expiry segment was rewritten.
	segs := strings.Split(valid, ".")
	tampered := strings.Join([]string{segs[0], segs[1], segs[2], segs[3] + "9", segs[4]}, ".")
	// And one whose signature segment is merely malformed.
	badSig := strings.Join(append([]string{}, segs[:4]...), ".") + ".not-base64!!"

	// Expired on the injected clock, with the token unchanged.
	expired := mintDsh(t, master, 5*time.Second, clock)
	clock.advance(6 * time.Second)
	restored := newFakeClock(clock.now())

	rows := []struct {
		name    string
		query   string
		cookies []*http.Cookie
		bridge  string // "", "empty", "loadFail", "none"
		want    int
	}{
		{"no credential", "/", nil, "", http.StatusUnauthorized},
		{"legacy mw_token cookie", "/", []*http.Cookie{{Name: "mw_token", Value: master}}, "", http.StatusUnauthorized},
		{"forged key", "/?" + authq.LeaseQueryParam + "=" + forged, nil, "", http.StatusUnauthorized},
		{"tampered expiry", "/?" + authq.LeaseQueryParam + "=" + tampered, nil, "", http.StatusUnauthorized},
		{"malformed signature", "/?" + authq.LeaseQueryParam + "=" + badSig, nil, "", http.StatusUnauthorized},
		{"wrong purpose main", "/?" + authq.LeaseQueryParam + "=" + mainLease, nil, "", http.StatusUnauthorized},
		{"wrong purpose portal", "/?" + authq.LeaseQueryParam + "=" + portalLease, nil, "", http.StatusUnauthorized},
		{"wrong audience", "/?" + authq.LeaseQueryParam + "=" + otherAudience, nil, "", http.StatusUnauthorized},
		{"expired lease cookie", "/", []*http.Cookie{{Name: name, Value: expired}}, "", http.StatusUnauthorized},
		{"empty lease", "/?" + authq.LeaseQueryParam + "=", nil, "", http.StatusUnauthorized},
		{"empty master token", "/?" + authq.LeaseQueryParam + "=" + valid, nil, "empty", http.StatusUnauthorized},
		{"unknown master token", "/?" + authq.LeaseQueryParam + "=" + valid, nil, "loadFail", http.StatusServiceUnavailable},
		{"no bridge", "/?" + authq.LeaseQueryParam + "=" + valid, nil, "none", http.StatusServiceUnavailable},
	}
	_ = restored
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			target := ph
			if tc.bridge != "" {
				cfg := ProxyConfig{
					BindHost: "0.0.0.0", RequireToken: true,
					DaemonInstanceID: leaseTestAudience, LeaseClock: clock.now,
				}
				switch tc.bridge {
				case "none":
					// ClientToken stays nil: unknown, not unauthorized.
				case "loadFail":
					cfg.ClientToken = func() (string, uint64, bool) { return master, 7, false }
				default: // "empty": a known, empty centre snapshot
					cfg.ClientToken = func() (string, uint64, bool) { return "", 3, true }
				}
				cfg.RemoteBind = func(uint64, time.Time) (<-chan struct{}, func()) { return nil, func() {} }
				target = &proxyHandler{
					upstreamHost: ph.upstreamHost, upstreamPort: ph.upstreamPort,
					worktree: "/wt", instanceID: "inst-1", cfg: cfg,
					tracker: NewScopeTracker(), h: &Handle{instanceID: "inst-1", cwd: "/wt"},
				}
			}
			resp := leaseGet(t, target, tc.query, tc.cookies...)
			if resp.StatusCode != tc.want {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.want)
			}
			assertRefusalIsTokenFree(t, resp, master, valid, mainLease, forged)
		})
	}
}

// TestProxyMasterTokenQueryStaysDirectAPISetNoCookie pins the transitional
// semantics of PLAN §5.F 第 5 条: the query master token still authenticates a
// direct (non-navigation) API call until revoked, but sets NO cookie, cannot
// bootstrap a session, and a token-bearing GET/HEAD still 302s to a token-free
// Location that also sets no cookie — the redirected request then 401s, which is
// the documented outcome. No Bearer is accepted anywhere.
func TestProxyMasterTokenQueryStaysDirectAPISetNoCookie(t *testing.T) {
	master := "master-t45-delta"
	clock := newFakeClock(time.Unix(1_800_003_000, 0))
	f := leaseGate(t, master, clock)
	ph := f.ph

	// POST (a direct API call, never a navigation) with the current token.
	req := httptest.NewRequest(http.MethodPost, "http://192.0.2.7:40002/api/session/list?token="+master, strings.NewReader(`{}`))
	req.RemoteAddr = "192.0.2.7:51000"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("direct API with the master token = %d, want 200 until revoked", rec.Code)
	}
	if sc := rec.Result().Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("master-token API set %d cookie(s), want none (§5.F 第 5 条)", len(sc))
	}
	body, _ := io.ReadAll(rec.Result().Body)
	var echo map[string]any
	_ = json.Unmarshal(body, &echo)
	if q, _ := echo["query"].(string); strings.Contains(q, "token=") {
		t.Errorf("master token leaked upstream in the query: %q", q)
	}
	// The master-token bind carries the ZERO expiry: plain Register, retired by
	// authGen alone (§2.5 第 4 条).
	f.mu.Lock()
	last := f.expiry[len(f.expiry)-1]
	f.mu.Unlock()
	if !last.IsZero() {
		t.Errorf("master-token bind expiry = %v, want zero", last)
	}

	// A token-bearing GET still 302s, Location token-free, no cookie planted.
	resp := leaseGet(t, ph, "/?token="+master)
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("token GET = %d, want 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); strings.Contains(loc, "token=") || loc != "/" {
		t.Errorf("token GET Location = %q, want %q without a credential", loc, "/")
	}
	if sc := resp.Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("token GET planted %d cookie(s), want none — no cookie session from a master token", len(sc))
	}
	// After the redirect there is no lease, so the document 401s.
	if resp2 := leaseGet(t, ph, "/"); resp2.StatusCode != http.StatusUnauthorized {
		t.Errorf("post-redirect navigation = %d, want 401 for want of a lease", resp2.StatusCode)
	}
	// A HEAD behaves the same way, and a superseded token never passes.
	if resp3 := leaseGet(t, ph, "/?token=superseded"); resp3.StatusCode != http.StatusUnauthorized {
		t.Errorf("superseded token = %d, want 401", resp3.StatusCode)
	}
	headReq := httptest.NewRequest(http.MethodHead, "http://192.0.2.7:40002/?token="+master, nil)
	headReq.RemoteAddr = "192.0.2.7:51000"
	headRec := httptest.NewRecorder()
	ph.ServeHTTP(headRec, headReq)
	if headRec.Code != http.StatusFound || strings.Contains(headRec.Header().Get("Location"), "token=") {
		t.Errorf("token HEAD = %d Location %q, want 302 to a token-free address", headRec.Code, headRec.Header().Get("Location"))
	}
	if sc := headRec.Header().Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("token HEAD planted %d cookie(s), want none", len(sc))
	}
}

// TestProxyUpstreamSeesNoMyworktreeOrBrowserDshAuthCookies pins §5.F 第 9 条
// through the Director: every mw_ cookie — the proxy's own lease, the legacy
// mw_token and a foreign daemon's lease — is gone upstream, a browser-carried
// dsh-auth-* is gone, and every unrelated cookie survives with its value.
func TestProxyUpstreamSeesNoMyworktreeOrBrowserDshAuthCookies(t *testing.T) {
	master := "master-t45-echo"
	clock := newFakeClock(time.Unix(1_800_004_000, 0))
	f := leaseGate(t, master, clock)
	lease := mintDsh(t, master, time.Hour, clock)

	req := httptest.NewRequest(http.MethodGet, "http://192.0.2.7:40002/api/x", nil)
	req.RemoteAddr = "192.0.2.7:51000"
	// Deliberately NOT myworktree cookies, and a case variant the shared filter
	// must not over-delete (§5.F 第 9 条).
	req.AddCookie(&http.Cookie{Name: dshCookieName(t), Value: lease})
	req.AddCookie(&http.Cookie{Name: "mw_token", Value: master})
	req.AddCookie(&http.Cookie{Name: "mw_main_other_lease", Value: "whatever"})
	req.AddCookie(&http.Cookie{Name: "mw_tty_metrics", Value: "1"})
	req.AddCookie(&http.Cookie{Name: "dsh-auth-token", Value: "browser-forged"})
	req.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	req.AddCookie(&http.Cookie{Name: "MW_token", Value: "third-party"})
	rec := httptest.NewRecorder()
	f.ph.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (the lease authenticates)", rec.Code)
	}
	body, _ := io.ReadAll(rec.Result().Body)
	var echo map[string]any
	_ = json.Unmarshal(body, &echo)
	upstream, _ := echo["cookie"].(string)
	for _, forbidden := range []string{"mw_", "dsh-auth-", "browser-forged", lease, master} {
		if strings.Contains(upstream, forbidden) {
			t.Errorf("upstream Cookie carries %q: %q", forbidden, upstream)
		}
	}
	for _, required := range []string{"theme=dark", "MW_token=third-party"} {
		if !strings.Contains(upstream, required) {
			t.Errorf("upstream Cookie lost an unrelated cookie (%s): %q", required, upstream)
		}
	}
	if i, j := strings.Index(upstream, "theme=dark"), strings.Index(upstream, "MW_token=third-party"); i > j {
		t.Errorf("unrelated cookies were reordered: %q", upstream)
	}
}

// TestProxyDshLeaseAcrossDaemonRestart pins §5.F 第 1 条's restart row: the
// audience is per process, so a new daemon (the T28 audience changing) refuses
// every lease the old one handed out — signed with the SAME unchanged master
// token, so only the audience can be the reason.
func TestProxyDshLeaseAcrossDaemonRestart(t *testing.T) {
	master := "master-t45-fixed"
	clock := newFakeClock(time.Unix(1_800_005_000, 0))
	f := leaseGate(t, master, clock)
	lease := mintDsh(t, master, 6*time.Hour, clock)

	if resp := leaseGet(t, f.ph, "/", &http.Cookie{Name: dshCookieName(t), Value: lease}); resp.StatusCode != http.StatusOK {
		t.Fatalf("before restart = %d, want 200", resp.StatusCode)
	}
	// "Restart": the same proxy config with the NEW per-process audience. The
	// cookie name changes with it, so the browser presents the old name only —
	// a name the new process does not even own.
	f.ph.cfg.DaemonInstanceID = "daemon-after-restart"
	resp := leaseGet(t, f.ph, "/", &http.Cookie{Name: dshCookieName(t), Value: lease})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old lease after a new audience = %d, want 401", resp.StatusCode)
	}
	resp2 := leaseGet(t, f.ph, "/?"+authq.LeaseQueryParam+"="+lease)
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Errorf("old lease in the query after a new audience = %d, want 401", resp2.StatusCode)
	}
	assertRefusalIsTokenFree(t, resp2, master, lease)
}

// TestProxyCheckTokenGateSeamReturnsLeaseExpiry drives the REWRITTEN exported
// seam (T41 handoff ①, R2-F5): it delegates verbatim to the real gate and hands
// back the expiry the bind consumes, so the app-level src test can prove the
// src→gate→RegisterExpiring chain without replicating the gate.
func TestProxyCheckTokenGateSeamReturnsLeaseExpiry(t *testing.T) {
	master := "master-t45-seam"
	clock := newFakeClock(time.Unix(1_800_006_000, 0))
	cfg := ProxyConfig{
		BindHost: "0.0.0.0", RequireToken: true,
		ClientToken: newDynToken(master).source, DaemonInstanceID: leaseTestAudience, LeaseClock: clock.now,
	}
	lease := mintDsh(t, master, 2*time.Hour, clock)
	r := httptest.NewRequest(http.MethodGet, "http://192.0.2.7:40002/?"+authq.LeaseQueryParam+"="+lease, nil)
	r.RemoteAddr = "192.0.2.7:51000"
	rec := httptest.NewRecorder()
	status, expiry := cfg.CheckTokenGate(rec, r)
	if status != http.StatusOK {
		t.Fatalf("seam status = %d, want 200", status)
	}
	if want := clock.now().Add(2 * time.Hour); !expiry.Equal(want) {
		t.Errorf("seam expiry = %v, want the lease's %v", expiry, want)
	}
	var planted *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == dshCookieName(t) {
			planted = c
		}
	}
	if planted == nil || planted.MaxAge != 2*3600 {
		t.Errorf("seam cookie = %+v, want MaxAge 7200", planted)
	}
	// The master-token row answers with the ZERO expiry, which is precisely what
	// selects the plain Register at RemoteBind.
	r2 := httptest.NewRequest(http.MethodGet, "http://192.0.2.7:40002/?token="+master, nil)
	r2.RemoteAddr = "192.0.2.7:51000"
	status2, expiry2 := cfg.CheckTokenGate(httptest.NewRecorder(), r2)
	if status2 != http.StatusOK || !expiry2.IsZero() {
		t.Errorf("master-token seam answer = (%d,%v), want (200,zero)", status2, expiry2)
	}
	// And an expired lease answers 401 with no expiry to bind.
	clock.advance(3 * time.Hour)
	status3, expiry3 := cfg.CheckTokenGate(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://192.0.2.7:40002/?"+authq.LeaseQueryParam+"="+lease, nil))
	if status3 != http.StatusUnauthorized || !expiry3.IsZero() {
		t.Errorf("expired seam answer = (%d,%v), want (401,zero)", status3, expiry3)
	}
}

// TestProxyHMACRecipeStillCoversEveryField guards the fixture's own minting:
// the lease the gate accepts must be exactly the §5.F 第 1 条 wire form, so a
// fixture that minted something else could not prove anything.
func TestProxyHMACRecipeStillCoversEveryField(t *testing.T) {
	master := "master-t45-recipe"
	clock := newFakeClock(time.Unix(1_800_007_000, 0))
	lease := mintDsh(t, master, time.Hour, clock)
	parts := strings.Split(lease, ".")
	if len(parts) != 5 || parts[0] != "v1" || parts[1] != string(authn.PurposeDsh) || parts[2] != leaseTestAudience {
		t.Fatalf("lease wire form wrong: %q", lease)
	}
	body := fmt.Sprintf("%s.%s.%s.%s", parts[0], parts[1], parts[2], parts[3])
	mac := hmac.New(sha256.New, []byte(master))
	mac.Write([]byte(body))
	if !hmac.Equal([]byte(parts[4]), []byte(base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))) {
		t.Error("signature does not cover the documented signing string")
	}
}

// steppingClock is the cross-second probe of OBS-1: it answers the first
// `hold` reads with one instant and every later read with a later one. The gate
// reads the clock three times on a bootstrap navigation — mint (test side),
// VerifyLease, then the MaxAge arithmetic in plantDshLeaseCookie — so hold=2
// freezes mint+verify at `first` and lets ONLY the MaxAge read cross the second,
// which is exactly the real-clock race OBS-1 names: the remainder collapses to
// zero, and the planted cookie must become an EXPLICIT delete (Max-Age=0) and
// never a session cookie that outlives the lease it was minted from (§5.F 第 5
// 条). Values are never reported.
type steppingClock struct {
	first time.Time
	later time.Time
	hold  int
	calls int
}

func (c *steppingClock) now() time.Time {
	c.calls++
	if c.calls <= c.hold {
		return c.first
	}
	return c.later
}

// TestProxyDshLeaseCookieMaxAgeNeverDegradesToSessionCookie pins the boundary:
// a lease that verified at second X and is planted at second X+1 (remaining
// whole seconds = 0) is planted with Max-Age=0 plus the legacy clear, never as
// a cookie without Max-Age. Values are never reported (§2.2 第 8 条).
func TestProxyDshLeaseCookieMaxAgeNeverDegradesToSessionCookie(t *testing.T) {
	master := "master-t45-crosssecond"
	first := time.Unix(1_800_008_000, 0)
	clock := &steppingClock{first: first, later: first.Add(time.Second), hold: 2}
	cfg := ProxyConfig{
		BindHost: "0.0.0.0", RequireToken: true,
		ClientToken:      newDynToken(master).source,
		DaemonInstanceID: leaseTestAudience,
		LeaseClock:       clock.now,
	}
	// ttl 1 s: the signed expiry is exactly `first`+1s, so at the second read
	// the remainder is zero.
	lease, err := authn.IssueLease(master, authn.PurposeDsh, leaseTestAudience, time.Second, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "http://192.0.2.7:40002/?"+authq.LeaseQueryParam+"="+lease, nil)
	r.RemoteAddr = "192.0.2.7:51000"
	rec := httptest.NewRecorder()
	status, expiry := cfg.CheckTokenGate(rec, r)
	if status != http.StatusOK {
		t.Fatalf("gate status = %d, want 200 (verified at the first read)", status)
	}
	if !expiry.Equal(first.Add(time.Second)) {
		t.Errorf("gate expiry = %v, want %v", expiry, first.Add(time.Second))
	}
	var planted *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == dshCookieName(t) {
			planted = c
		}
	}
	if planted == nil {
		t.Fatal("no dsh lease cookie planted on the bootstrap navigation")
	}
	if planted.MaxAge >= 0 {
		t.Errorf("cross-second MaxAge = %d: the cookie degrades to a session cookie that outlives its lease, want the explicit delete (Max-Age<0 → 0 on the wire)", planted.MaxAge)
	}
	found := false
	for _, raw := range rec.Result().Header.Values("Set-Cookie") {
		if strings.Contains(raw, dshCookieName(t)+"=") {
			found = strings.Contains(raw, "Max-Age=0")
		}
	}
	if !found {
		t.Error("the planted cookie's wire form carries no explicit Max-Age=0")
	}
}
