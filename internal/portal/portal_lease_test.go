package portal

// T51 (TASK T51 卡, PLAN §5.F 第 6 条, §2.5 第 2/3/4/9/11 条, §4.3.1 第
// 3/8 条): the Portal holder issues its OWN per-daemon portal lease
// `mw_portal_<instance_id>_lease` and slides it 24h on every cookie-
// authenticated request. These tests run on an injected fake clock through
// the Config.LeaseClock seam (the T15/T16/T45 precedent) and pin the five
// boundaries of the card:
//
//	login                → the lease is purpose=portal, audience=this instance,
//	                     expiry now+24h, MaxAge the remaining lifetime, and the
//	                     legacy mw_token is cleared on the same Path
//	cookie auth        → every verified cookie request replants a fresh 24h
//	                     lease under the SAME name (one session cookie per
//	                     daemon, §2.5 第 13 条)
//	natural expiry     → a lease nobody refreshed dies at its signed second
//	                     with no grace and is never resurrected by the request
//	                     that discovers it
//	isolation          → tampered, wrong purpose, wrong audience (another
//	                     daemon / a migrated holder) and post-rotation leases
//	                     all answer 401; the master-token surfaces stay
//	                     stateless and mint nothing
//	logout / Open URL  → logout clears the legacy mw_token and THIS holder's
//	                     lease only, never a main/dsh cookie, and the
//	                     Dashboard Open link is a plain URL with no credential
//
// The main/dsh fixed 24h policy is untouched by this task (§5.F 禁止): the
// sliding lives here and nowhere else.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// fakeClock is the injected authn.Clock of this file: one movable instant,
// advanced explicitly by the test, so every expiry and Max-Age below is a
// stated number rather than a race against the real clock.
type fakeClock struct{ now time.Time }

func (f *fakeClock) source() authn.Clock { return func() time.Time { return f.now } }
func (f *fakeClock) advance(d time.Duration) {
	f.now = f.now.Add(d)
}

// newLeasePortal builds a fixture on a frozen clock at t0 with a dynamic
// centre holding masterToken.
func newLeasePortal(t *testing.T, masterToken string, t0 time.Time) (*Portal, *dynCentre, *fakeClock) {
	t.Helper()
	centre := &dynCentre{token: masterToken, loadOK: true}
	clock := &fakeClock{now: t0}
	p := newTestPortal(Config{
		PortalPort:  12410,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
		LeaseClock:  clock.source(),
	})
	return p, centre, clock
}

// loginLease performs the explicit dashboard login and returns the lease
// cookie it planted, failing the test when the login or the plant is not the
// pinned shape (lease + legacy clear, never the master token).
func loginLease(t *testing.T, p *Portal, master string) *http.Cookie {
	t.Helper()
	rec := portalLogin(t, p, master)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	lc := leaseFromRec(t, p, rec)
	if lc == nil {
		t.Fatalf("login planted no portal lease: %v", cookieDigest(rec))
	}
	return lc
}

func TestPortalLeaseLoginMintsSlidingLease(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	p, _, clock := newLeasePortal(t, "LEASE-MASTER-1111", t0)

	rec := portalLogin(t, p, "LEASE-MASTER-1111")
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	lc := leaseFromRec(t, p, rec)
	if lc == nil {
		t.Fatalf("login planted no portal lease: %v", cookieDigest(rec))
	}
	if lc.Name != "mw_portal_"+p.instanceID+"_lease" {
		t.Fatalf("lease cookie name = %q, want mw_portal_<instance_id>_lease", lc.Name)
	}
	if !lc.HttpOnly || lc.SameSite != http.SameSiteLaxMode || lc.Path != "/" {
		t.Fatalf("lease cookie attributes (digest, no values) must be HttpOnly, SameSite=Lax, Path=/: %v", cookieDigest(rec))
	}
	if lc.MaxAge != 86400 {
		t.Fatalf("lease MaxAge = %d, want the full sliding window 86400", lc.MaxAge)
	}
	claims, err := authn.VerifyLease("LEASE-MASTER-1111", lc.Value, authn.PurposePortal, p.instanceID, clock.source())
	if err != nil {
		t.Fatalf("login lease must verify on the injected clock: %v", err)
	}
	if want := t0.Add(24 * time.Hour); !claims.Expiry.Equal(want) {
		t.Fatalf("login lease expiry = %v, want now+24h %v", claims.Expiry, want)
	}
	if !legacyCleared(rec) {
		t.Fatalf("login must clear the legacy mw_token on Path /: %v", cookieDigest(rec))
	}
}

func TestPortalLeaseSlidesOnEveryCookieAuth(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 2, 0, 0, 0, time.UTC)
	p, _, clock := newLeasePortal(t, "SLIDE-MASTER-2222", t0)

	first := loginLease(t, p, "SLIDE-MASTER-2222")

	// Active use at +12h: the session still rides the original lease and the
	// verified request replants a fresh 24h window (now+24h = t0+36h).
	clock.advance(12 * time.Hour)
	rec := portalListWithLease(p, first.Value)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie auth at +12h: status=%d want 200", rec.Code)
	}
	slid := leaseFromRec(t, p, rec)
	if slid == nil || slid.Name != first.Name {
		t.Fatalf("renewal must replant the SAME cookie name, cookies=%v", cookieDigest(rec))
	}
	claims, err := authn.VerifyLease("SLIDE-MASTER-2222", slid.Value, authn.PurposePortal, p.instanceID, clock.source())
	if err != nil {
		t.Fatalf("slid lease must verify on the injected clock: %v", err)
	}
	if want := t0.Add(36 * time.Hour); !claims.Expiry.Equal(want) {
		t.Fatalf("slid expiry = %v, want the new now+24h %v", claims.Expiry, want)
	}
	if slid.MaxAge != 86400 {
		t.Fatalf("slid MaxAge = %d, want 86400", slid.MaxAge)
	}

	// At +30h the ORIGINAL lease has lapsed but the session lives on the
	// refreshed one, and the use slides it again to +54h (§2.5 第 2 条).
	clock.advance(18 * time.Hour)
	if r := portalListWithLease(p, first.Value); r.Code != http.StatusUnauthorized {
		t.Fatalf("original lease at +30h: status=%d want 401 (expiry reached)", r.Code)
	}
	rec2 := portalListWithLease(p, slid.Value)
	if rec2.Code != http.StatusOK {
		t.Fatalf("slid lease at +30h: status=%d want 200", rec2.Code)
	}
	again := leaseFromRec(t, p, rec2)
	claims2, err := authn.VerifyLease("SLIDE-MASTER-2222", again.Value, authn.PurposePortal, p.instanceID, clock.source())
	if err != nil {
		t.Fatalf("second renewal must verify: %v", err)
	}
	if want := t0.Add(54 * time.Hour); !claims2.Expiry.Equal(want) {
		t.Fatalf("second renewal expiry = %v, want %v", claims2.Expiry, want)
	}
}

func TestPortalLeaseNaturalExpiryIsNotResurrected(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	p, _, clock := newLeasePortal(t, "EXPIRE-MASTER-3333", t0)

	lc := loginLease(t, p, "EXPIRE-MASTER-3333")

	// One second before the signed second the session is still alive.
	clock.advance(24*time.Hour - time.Second)
	if r := portalListWithLease(p, lc.Value); r.Code != http.StatusOK {
		t.Fatalf("one second before expiry: status=%d want 200", r.Code)
	}
	// Nothing was refreshed since login except that last verified request, so
	// restart the fixture clock semantics: log in again to obtain a lease
	// nobody refreshes, then let the clock run past its signed second.
	live := loginLease(t, p, "EXPIRE-MASTER-3333")
	clock.advance(24 * time.Hour)
	rec := portalListWithLease(p, live.Value)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired lease with no refresh: status=%d want 401 (no grace)", rec.Code)
	}
	if leaseFromRec(t, p, rec) != nil || cookieValue(t, rec, "mw_token") != "" {
		t.Fatalf("a rejected request must plant nothing (no resurrection): %v", cookieDigest(rec))
	}
	// One hour later it stays 401, and the dashboard can only be reached
	// again by an explicit login — the master token itself still works.
	clock.advance(time.Hour)
	if r := portalListWithLease(p, live.Value); r.Code != http.StatusUnauthorized {
		t.Fatalf("long-expired lease: status=%d want 401", r.Code)
	}
	if fresh := loginLease(t, p, "EXPIRE-MASTER-3333"); fresh == nil {
		t.Fatal("explicit login must still work after the lease lapsed (master token unchanged)")
	} else if _, err := authn.VerifyLease("EXPIRE-MASTER-3333", fresh.Value, authn.PurposePortal, p.instanceID, clock.source()); err != nil {
		t.Fatalf("post-expiry login lease must verify: %v", err)
	}
}

func TestPortalLeaseRejectsTamperedWrongPurposeWrongAudience(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 4, 0, 0, 0, time.UTC)
	master := "ISOLATE-MASTER-4444"
	p, centre, clock := newLeasePortal(t, master, t0)

	good := portalLease(t, p, master, authn.PurposePortal, p.instanceID, authn.MaxLeaseTTL, clock.source())
	if r := portalListWithLease(p, good); r.Code != http.StatusOK {
		t.Fatalf("baseline portal lease: status=%d want 200", r.Code)
	}

	// Tampered payload: a later expiry behind an unchanged signature (§2.5 第
	// 1 条 — the expiry is a signed component).
	parts := strings.Split(good, ".")
	if len(parts) != 5 {
		t.Fatalf("unexpected lease shape: segs=%d", len(parts))
	}
	tampered := strings.Join([]string{parts[0], parts[1], parts[2], "9999999999", parts[4]}, ".")

	// Another daemon's audience, and the holder's OWN audience under another
	// purpose: both must stay out of the dashboard (§2.5 第 1/4 条, §5.F 第 6
	// 条 "portal purpose/audience 不能用于 main/dsh 或其他 daemon").
	foreignAudience := "daemon-" + p.instanceID + "-b"
	mainLease := portalLease(t, p, master, authn.PurposeMain, p.instanceID, authn.MaxLeaseTTL, clock.source())
	dshLease := portalLease(t, p, master, authn.PurposeDsh, p.instanceID, authn.MaxLeaseTTL, clock.source())
	foreignLease := portalLease(t, p, master, authn.PurposePortal, foreignAudience, authn.MaxLeaseTTL, clock.source())
	rotatedLease := portalLease(t, p, "OTHER-MASTER-5555", authn.PurposePortal, p.instanceID, authn.MaxLeaseTTL, clock.source())

	for name, lease := range map[string]string{
		"tampered-expiry": tampered,
		"main-purpose":    mainLease,
		"dsh-purpose":     dshLease,
		"foreign-daemon":  foreignLease,
		"post-rotation":   rotatedLease,
		"garbage":         "v1.portal." + p.instanceID + ".9999999999.AAAAAAAAAAA",
		"empty":           "",
	} {
		rec := portalListWithLease(p, lease)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s lease: status=%d want 401", name, rec.Code)
		}
		if leaseFromRec(t, p, rec) != nil {
			t.Fatalf("%s lease rejected yet a cookie was planted", name)
		}
	}

	// The token rotation of §2.5 第 1 条 end-to-end: the centre flips, the
	// window-valid lease stops verifying, an explicit login restores it.
	if r := portalListWithLease(p, good); r.Code != http.StatusOK {
		t.Fatalf("pre-rotation lease: status=%d want 200", r.Code)
	}
	centre.set("OTHER-MASTER-5555")
	if r := portalListWithLease(p, good); r.Code != http.StatusUnauthorized {
		t.Fatalf("lease after centre rotation: status=%d want 401 (key rotated)", r.Code)
	}
	if fresh := loginLease(t, p, "OTHER-MASTER-5555"); fresh == nil {
		t.Fatal("login under the rotated token must mint a working lease")
	} else if r := portalListWithLease(p, fresh.Value); r.Code != http.StatusOK {
		t.Fatalf("lease minted after rotation: status=%d want 200", r.Code)
	}
}

func TestPortalLogoutClearsOnlyCurrentPortalCookies(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 5, 0, 0, 0, time.UTC)
	p, _, _ := newLeasePortal(t, "LOGOUT-MASTER-6666", t0)
	lc := loginLease(t, p, "LOGOUT-MASTER-6666")

	csrfBody, csrfCookie := mintCSRF(t, p)
	req := httptest.NewRequest("POST", "/api/logout", strings.NewReader(`{"csrf_token":"`+csrfBody+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie})
	rec := httptest.NewRecorder()
	p.handleLogout(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("logout: status=%d want 200", rec.Code)
	}

	legacy, lease := false, false
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case "mw_token":
			legacy = c.Value == "" && c.MaxAge <= 0 && c.Path == "/"
		case lc.Name:
			lease = c.Value == "" && c.MaxAge <= 0 && c.Path == "/"
		default:
			if strings.HasPrefix(c.Name, "mw_main_") || strings.HasPrefix(c.Name, "mw_dsh_") {
				t.Fatalf("logout cleared another subsystem's cookie: %s", c.Name)
			}
			if c.Name != "mw_csrf" && strings.HasPrefix(c.Name, "mw_portal_") {
				t.Fatalf("logout cleared another daemon's portal cookie: %s", c.Name)
			}
		}
	}
	if !legacy || !lease {
		t.Fatalf("logout must clear the legacy mw_token and THIS holder's lease: %v", cookieDigest(rec))
	}
	// No global revocation: the Portal owns no registry, so an unrevoked
	// lease replayed by a client that kept it is still valid (§2.5 第 9 条,
	// T50 禁止 registry) — logout ends the browser's copy, not the token.
	if r := portalListWithLease(p, lc.Value); r.Code != http.StatusOK {
		t.Logf("note: a stateless lease replayed after logout stays valid by design: %d", r.Code)
	}
	// A cookie-less browser is back at the login wall.
	if r := portalListWithLease(p, ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("after logout without a cookie: status=%d want 401", r.Code)
	}
}

// TestPortalOpenLinkCarriesNoCredential pins §2.5 第 11 条 / §5.F 第 6 条
// on the SERVED dashboard source (slice it, do not re-implement it): the
// per-process Open link is a plain target-daemon URL — no token, no lease,
// no handoff parameter — so the target asks for its own login. The dashboard
// root page likewise consumes no query token and plants no cookie.
func TestPortalOpenLinkCarriesNoCredential(t *testing.T) {
	src, err := os.ReadFile("dashboard.html")
	if err != nil {
		t.Fatalf("read dashboard.html: %v", err)
	}
	s := string(src)
	i := strings.Index(s, "a.href =")
	if i < 0 {
		t.Fatal("Open link href not found in served source")
	}
	hrefLine := s[i : strings.Index(s[i:], "\n")+i]
	if !strings.Contains(hrefLine, "window.location.hostname") || !strings.Contains(hrefLine, "p.open_port") {
		t.Fatalf("Open link must point at the target daemon origin: %q", hrefLine)
	}
	for _, forbidden := range []string{"token", "mw_", "lease", "handoff", "csrf"} {
		if strings.Contains(strings.ToLower(hrefLine), forbidden) {
			t.Fatalf("Open link must carry no %q credential: %q", forbidden, hrefLine)
		}
	}

	// The root page is unchanged: it renders the dashboard, consumes no
	// ?token= and plants no session cookie (T51 第 3 条).
	p, _, _ := newLeasePortal(t, "ROOT-MASTER-7777", time.Unix(0, 0).UTC())
	rec := httptest.NewRecorder()
	p.handleDashboard(rec, httptest.NewRequest("GET", "/?token=ROOT-MASTER-7777", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("root page: status=%d want 200", rec.Code)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("root page must plant no cookie: %v", cookieDigest(rec))
	}
}
