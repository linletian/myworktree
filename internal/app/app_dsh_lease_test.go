package app

// T45 — the main site mints the one-shot dsh lease, and the remote iframe src
// never carries the master token (PLAN §5.F 第 5 条, §2.5 第 3/5/8/9 条,
// §4.3.1 第 6 条). Every row drives the PRODUCTION handler
// (handleInstanceDshInfo) and the PRODUCTION gate (dsh_web.
// ProxyConfig.CheckTokenGate → checkToken) over ONE authn centre installed in
// the production bridge-before-starter order (R2-F5), so src, gate and ledger
// answer from the same dynamic source the daemon uses:
//
//   - a caller holding a valid MAIN lease gets a src that carries
//     ?mw_lease=<dsh purpose lease> and no token= at all;
//   - the lease's audience is this daemon's and its expiry is the MAIN lease's
//     expiry, inherited — never a fresh 24h;
//   - with no valid main lease (absent, expired, foreign purpose, foreign
//     audience) or an empty / unknown / superseded master token the remote src
//     is EMPTY, while the loopback-mode src keeps its pre-T45 shape;
//   - the gate answers the src's lease with the MAIN lease's expiry and plants
//     mw_dsh_<audience>_lease with the REMAINING MaxAge plus the mw_token
//     clear; the redirected cookie navigation plants nothing (no renewal); the
//     legacy mw_token cookie never authenticates.
//
// No token or lease value reaches a failure message (§2.2 第 8 条): assertions
// compare lengths, booleans and parsed attributes only.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
	"myworktree/internal/instance/dsh_web"
	"myworktree/internal/store"
)

// t45Clock is a hand-driven authn.Clock (no goroutines, no sleeps): every
// expiry, MaxAge and boundary in this file is exact arithmetic.
type t45Clock struct{ now time.Time }

func (c *t45Clock) fn() time.Time           { return c.now }
func (c *t45Clock) advance(d time.Duration) { c.now = c.now.Add(d) }

// t45Fixture is the remote-mode dsh server plus the ONE authn centre its
// bridge and the test drive, and the injected lease clock.
type t45Fixture struct {
	t     *testing.T
	srv   *Server
	rev   *authn.Revocation
	clock *t45Clock
}

// t45Server builds the fixture: gate on, cookie-name-safe audience (T28
// daemonID from newServerWithMint), bridge installed over a fresh centre.
func t45Server(t *testing.T, token string) *t45Fixture {
	t.Helper()
	wt := t.TempDir()
	raw, _ := json.Marshal(dsh_web.Blob{
		ProxyHost: "0.0.0.0", ProxyPort: "40002",
		IframeURL: "http://0.0.0.0:40002/", RemoteCapable: true,
	})
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw)},
	})
	srv.dshDrv.Proxy.RequireToken = true
	f := &t45Fixture{t: t, srv: srv, rev: dshTokenBridgeRev(srv), clock: &t45Clock{now: t16Now}}
	if token != "" {
		f.refresh(token)
	}
	// The gate's lease clock is the SAME injected clock: the proxy verifies and
	// computes MaxAge on it, exactly as the main site does (authLeaseClock).
	srv.authLeaseClock = f.clock.fn
	srv.dshDrv.Proxy.LeaseClock = f.clock.fn
	return f
}

// refresh publishes a new centre state (rotation, empty, or a failed load).
func (f *t45Fixture) refresh(token string) {
	f.t.Helper()
	if res := f.rev.Refresh(func() (string, error) { return token, nil }); !res.OK {
		f.t.Fatalf("centre refresh to a %d-byte token: %+v", len(token), res)
	}
}

// loadFail freezes the centre as UNKNOWN (the §2.1 读取失败 row).
func (f *t45Fixture) loadFail() {
	f.t.Helper()
	if res := f.rev.Refresh(func() (string, error) { return "", authn.ErrNoLoader }); res.OK {
		f.t.Fatal("the load was expected to fail")
	}
}

// mainLogin mints the caller's MAIN lease through the production T16 issuer and
// returns the cookie a browser would carry to dsh-info.
func (f *t45Fixture) mainLogin(master string) *http.Cookie {
	f.t.Helper()
	name := f.cookieName(authn.PurposeMain)
	rec := httptest.NewRecorder()
	if !f.srv.authIssueMainLease(rec, httptest.NewRequest(http.MethodGet, "/", nil), master) {
		f.t.Fatal("main lease mint refused")
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return &http.Cookie{Name: c.Name, Value: c.Value}
		}
	}
	f.t.Fatal("main lease cookie missing from the issuer")
	return nil
}

// cookieName resolves a purpose cookie name through the production helper.
func (f *t45Fixture) cookieName(purpose authn.Purpose) string {
	f.t.Helper()
	name, err := authn.CookieName(purpose, f.srv.DaemonInstanceID())
	if err != nil {
		f.t.Fatal(err)
	}
	return name
}

// info calls the production dsh-info handler as a remote caller.
func (f *t45Fixture) info(cookies ...*http.Cookie) string {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
	req.Host = "192.168.1.5:50099"
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.srv.handleInstanceDshInfo(w, req)
	if w.Code != http.StatusOK {
		f.t.Fatalf("dsh info status = %d, want 200", w.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		f.t.Fatal(err)
	}
	src, _ := resp["iframe_src"].(string)
	if strings.Contains(src, "token=") {
		f.t.Fatalf("remote iframe_src carries a master token (len=%d)", len(src))
	}
	return src
}

// gate drives the REAL dsh gate on the ProxyConfig the Server installed.
func (f *t45Fixture) gate(method, target string, cookies ...*http.Cookie) (*httptest.ResponseRecorder, int, time.Time) {
	f.t.Helper()
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = "192.168.1.5:51000" // non-loopback: the gate is consulted
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	status, expiry := f.srv.dshDrv.Proxy.CheckTokenGate(rec, r)
	return rec, status, expiry
}

// srcLease parses the one-shot lease out of an iframe_src ("" when none).
func srcLease(t *testing.T, src string) string {
	t.Helper()
	if i := strings.Index(src, "?"+authq.LeaseQueryParam+"="); i >= 0 {
		rest := src[i+len("?"+authq.LeaseQueryParam+"="):]
		if j := strings.IndexAny(rest, "&#"); j >= 0 {
			return rest[:j]
		}
		return rest
	}
	return ""
}

// TestDshInfoRemoteSrcCarriesDshLeaseNotToken pins the core of the card: the
// remote src names the proxy origin with a dsh-purpose lease minted from the
// caller's MAIN lease — same audience, same expiry — and no token anywhere. A
// foreign purpose or a foreign audience never produces a src.
func TestDshInfoRemoteSrcCarriesDshLeaseNotToken(t *testing.T) {
	const master = "t45-master-alpha"
	f := t45Server(t, master)
	main := f.mainLogin(master)

	src := f.info(main)
	if !strings.HasPrefix(src, "http://192.168.1.5:40002/") {
		t.Fatalf("remote src host not rebuilt from the caller: %q", src)
	}
	lease := srcLease(t, src)
	if lease == "" {
		t.Fatalf("remote src carries no %s parameter", authq.LeaseQueryParam)
	}
	claims, err := authn.VerifyLease(master, lease, authn.PurposeDsh, f.srv.DaemonInstanceID(), f.clock.fn)
	if err != nil {
		t.Fatalf("src lease does not verify as dsh / this audience: %v", err)
	}
	if want := t16Now.Add(authn.MaxLeaseTTL); !claims.Expiry.Equal(want) {
		t.Errorf("src lease expiry = %v, want the MAIN lease's %v (never a fresh 24h)", claims.Expiry, want)
	}

	// A PORTAL lease on the request never mints a dsh src (§5.F 第 5 条: only
	// a MAIN lease bootstraps, and never across purposes). The main purpose is
	// deliberately excluded: it is the bootstrap basis asserted above.
	for _, purpose := range []authn.Purpose{authn.PurposePortal} {
		other, err := authn.IssueLease(master, purpose, f.srv.DaemonInstanceID(), authn.MaxLeaseTTL, f.clock.fn)
		if err != nil {
			t.Fatal(err)
		}
		if s := f.info(&http.Cookie{Name: f.cookieName(purpose), Value: other}); s != "" {
			t.Errorf("a %s lease produced a remote src (len=%d), want empty", purpose, len(s))
		}
	}
	// Another daemon's main lease (or this daemon after a restart, which is the
	// same shape: a new audience) yields no src.
	otherAud, err := authn.IssueLease(master, authn.PurposeMain, "t45foreignaudience", authn.MaxLeaseTTL, f.clock.fn)
	if err != nil {
		t.Fatal(err)
	}
	if s := f.info(&http.Cookie{Name: "mw_main_t45foreignaudience_lease", Value: otherAud}); s != "" {
		t.Errorf("a foreign-audience main lease produced a remote src (len=%d), want empty", len(s))
	}
}

// TestDshInfoNoMainLeaseWithholdsRemoteSrc pins the fail-closed rows: absent
// cookie, expired lease, superseded token, empty token, unknown token — every
// one yields an EMPTY remote src, while the loopback-mode src stays unchanged.
func TestDshInfoNoMainLeaseWithholdsRemoteSrc(t *testing.T) {
	const master = "t45-master-bravo"
	f := t45Server(t, master)
	main := f.mainLogin(master)

	if srcLease(t, f.info(main)) == "" {
		t.Fatal("a valid main lease must produce a lease-bearing src")
	}
	rows := []struct {
		name    string
		cookies []*http.Cookie
		mutate  func()
	}{
		{"no main lease cookie", nil, nil},
		{"expired main lease", []*http.Cookie{main}, func() { f.clock.advance(authn.MaxLeaseTTL + time.Second) }},
		{"superseded token", []*http.Cookie{main}, func() { f.refresh("t45-master-charlie-rot") }},
		{"empty token", []*http.Cookie{main}, func() { f.refresh("") }},
		{"unknown token (load failure)", []*http.Cookie{main}, f.loadFail},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			if tc.mutate != nil {
				tc.mutate()
			}
			if src := f.info(tc.cookies...); src != "" {
				t.Errorf("iframe_src = %q (len=%d), want empty", src, len(src))
			}
		})
	}

	// Loopback mode (gate off): the src keeps its pre-T45 shape — the same
	// address, no credential of any kind.
	f.srv.dshDrv.Proxy.RequireToken = false
	src := f.info(main)
	if src != "http://192.168.1.5:40002/" || strings.Contains(src, "token=") || strings.Contains(src, authq.LeaseQueryParam) {
		t.Errorf("loopback-mode src = %q, want the unchanged credential-free address", src)
	}
}

// TestDshLeaseSrcPassesGateAndPlantsCookieWithRemainingMaxAge is the vertical
// chain at the two production seams: the src the handler minted passes the REAL
// gate, which hands back the MAIN lease's expiry (the datum RemoteBind arms its
// timer from) and plants mw_dsh_<audience>_lease with the REMAINING MaxAge plus
// the mw_token clear; the credential-free cookie navigation then authenticates
// and plants nothing — no renewal — and dies at the inherited instant.
func TestDshLeaseSrcPassesGateAndPlantsCookieWithRemainingMaxAge(t *testing.T) {
	const master = "t45-master-delta"
	f := t45Server(t, master)
	main := f.mainLogin(master)
	// Six hours of the fixed 24 h are spent, so every remainder below is exact.
	f.clock.advance(6 * time.Hour)

	src := f.info(main)
	lease := srcLease(t, src)
	if lease == "" {
		t.Fatal("no lease in the remote src")
	}

	rec, status, expiry := f.gate(http.MethodGet, "http://192.168.1.5:40002/?"+authq.LeaseQueryParam+"="+lease)
	if status != http.StatusOK {
		t.Fatalf("the src the handler just minted must pass the real gate, got %d", status)
	}
	wantExpiry := t16Now.Add(authn.MaxLeaseTTL)
	if !expiry.Equal(wantExpiry) {
		t.Errorf("gate expiry = %v, want the main lease's %v", expiry, wantExpiry)
	}
	dshName := f.cookieName(authn.PurposeDsh)
	var planted, cleared *http.Cookie
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case dshName:
			planted = c
		case "mw_token":
			cleared = c
		}
	}
	if planted == nil {
		t.Fatalf("gate planted no %s cookie", dshName)
	}
	if !planted.HttpOnly || planted.Path != "/" || planted.SameSite != http.SameSiteLaxMode {
		t.Errorf("dsh cookie attributes = HttpOnly:%v Path:%q SameSite:%v, want HttpOnly / Lax (T16 style)", planted.HttpOnly, planted.Path, planted.SameSite)
	}
	if want := wantExpiry.Unix() - f.clock.now.Unix(); int64(planted.MaxAge) != want {
		t.Errorf("dsh cookie MaxAge = %d, want the remaining %d", planted.MaxAge, want)
	}
	if cleared == nil || cleared.MaxAge > 0 {
		t.Errorf("legacy mw_token not cleared on the matching Path: %+v", cleared)
	}

	// The redirected, credential-free navigation rides the cookie → 200 with
	// the SAME expiry and NO new cookie.
	_, status2, expiry2 := f.gate(http.MethodGet, "http://192.168.1.5:40002/", &http.Cookie{Name: dshName, Value: lease})
	if status2 != http.StatusOK || !expiry2.Equal(expiry) {
		t.Errorf("cookie navigation = (%d, expiry %v), want (200, %v)", status2, expiry2, expiry)
	}
	// Past the inherited instant the same cookie is refused with nothing to bind.
	f.clock.advance(authn.MaxLeaseTTL)
	rec3, status3, expiry3 := f.gate(http.MethodGet, "http://192.168.1.5:40002/", &http.Cookie{Name: dshName, Value: lease})
	if status3 != http.StatusUnauthorized || !expiry3.IsZero() {
		t.Errorf("after the inherited expiry = (%d, expiry %v), want (401, zero)", status3, expiry3)
	}
	if sc := rec3.Result().Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("an expired lease planted %d cookie(s), want none", len(sc))
	}
	// And the legacy mw_token cookie never authenticates at all (§5.F 第 5 条).
	if _, status4, _ := f.gate(http.MethodGet, "http://192.168.1.5:40002/", &http.Cookie{Name: "mw_token", Value: master}); status4 != http.StatusUnauthorized {
		t.Errorf("the legacy mw_token cookie = %d, want 401", status4)
	}
}

// t45MainLogin mints a MAIN lease through the production T16 issuer for a
// Server assembled outside the fixture (the seam test drives its own centre).
func t45MainLogin(t *testing.T, srv *Server, master string) *http.Cookie {
	t.Helper()
	name := t45CookieName(t, authn.PurposeMain, srv.DaemonInstanceID())
	rec := httptest.NewRecorder()
	if !srv.authIssueMainLease(rec, httptest.NewRequest(http.MethodGet, "/", nil), master) {
		t.Fatal("main lease mint refused")
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return &http.Cookie{Name: c.Name, Value: c.Value}
		}
	}
	t.Fatal("main lease cookie missing from the issuer")
	return nil
}

// t45CookieName resolves a purpose cookie name through the production helper.
func t45CookieName(t *testing.T, purpose authn.Purpose, audience string) string {
	t.Helper()
	name, err := authn.CookieName(purpose, audience)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

// t45SrcLease is the free-function form of srcLease for the T41 seam test.
func t45SrcLease(t *testing.T, src string) string { return srcLease(t, src) }

// assertSrcLeaseUnder pins that iframe_src carries the one-shot dsh lease and
// that it verifies under master for THIS daemon's audience — the T45 shape of
// the former "the src names the current token" assertion, with the master token
// itself gone from the URL (§5.F 第 1/5 条). Values are never printed.
func assertSrcLeaseUnder(t *testing.T, srv *Server, src, master string) {
	t.Helper()
	if strings.Contains(src, "token=") {
		t.Fatalf("remote src still carries a master token (len=%d)", len(src))
	}
	lease := srcLease(t, src)
	if lease == "" {
		t.Fatalf("remote src carries no %s parameter (len=%d)", authq.LeaseQueryParam, len(src))
	}
	if _, err := authn.VerifyLease(master, lease, authn.PurposeDsh, srv.DaemonInstanceID(), nil); err != nil {
		t.Errorf("the src lease does not verify as dsh / this audience: %v", err)
	}
}
