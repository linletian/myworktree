package portal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
)

func i189CookieByPurpose(t *testing.T, p *Portal, purpose authn.Purpose, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	name, err := authn.CookieName(purpose, p.instanceID)
	if err != nil {
		t.Fatalf("cookie name for purpose %s: %v", purpose, err)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func i189SelfMainIssuer(p *Portal, clock *fakeClock, calls *int, wantMaster string, failMint bool) func(http.ResponseWriter, *http.Request, string) bool {
	return func(w http.ResponseWriter, r *http.Request, master string) bool {
		(*calls)++
		if master != wantMaster {
			return false
		}
		if failMint {
			return false
		}
		now := clock.now
		lease, err := authn.IssueLease(master, authn.PurposeMain, p.instanceID, authn.MaxLeaseTTL, func() time.Time { return now })
		if err != nil {
			return false
		}
		maxAge := int(now.Add(authn.MaxLeaseTTL).Unix() - now.Unix())
		http.SetCookie(w, &http.Cookie{
			Name:     "mw_main_" + p.instanceID + "_lease",
			Value:    lease,
			Path:     "/",
			MaxAge:   maxAge,
			SameSite: http.SameSiteLaxMode,
			HttpOnly: true,
			Secure:   cookieIsSecure(r),
		})
		return true
	}
}

func TestPortalSelfMainLoginPlantsPortalAndFixedMainOnly(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 1, 2, 3, 0, time.UTC)
	master := "i189-self-master-0123456789abcdef"
	otherAudience := fixturePortalID()
	centre := &dynCentre{token: master, loadOK: true}
	clock := &fakeClock{now: t0}
	calls := 0

	for _, secureProxy := range []bool{false, true} {
		calls = 0
		p := newTestPortal(Config{
			PortalPort:  12450,
			Host:        "localhost",
			RegistryDir: t.TempDir(),
			ClientToken: centre.source(),
			LeaseClock:  clock.source(),
		})
		p.cfg.IssueSelfMainLease = i189SelfMainIssuer(p, clock, &calls, master, false)

		var rec *httptest.ResponseRecorder
		if !secureProxy {
			rec = portalLogin(t, p, master)
		} else {
			csrfBody, csrfCookie := mintCSRF(t, p)
			req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(`{"token":"`+master+`","csrf_token":"`+csrfBody+`"}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Forwarded-Proto", "https")
			req.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie})
			rec = httptest.NewRecorder()
			p.handleAuth(rec, req)
		}

		if rec.Code != http.StatusOK {
			t.Fatalf("login: status=%d want 200, cookies=%v", rec.Code, cookieDigest(rec))
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["status"] != "ok" {
			t.Fatalf("login body is not the unchanged status=ok JSON: %v", err)
		}
		if calls != 1 {
			t.Fatalf("self main issuer calls = %d, want 1", calls)
		}
		for _, raw := range rec.Header().Values("Set-Cookie") {
			if strings.Contains(raw, master) {
				t.Fatal("a Set-Cookie header contains the master token")
			}
		}
		if !legacyCleared(rec) {
			t.Fatalf("legacy mw_token not cleared: %v", cookieDigest(rec))
		}
		if i189CookieByPurpose(t, p, authn.PurposeDsh, rec) != nil {
			t.Fatalf("login must not plant a dsh lease: %v", cookieDigest(rec))
		}

		pc := i189CookieByPurpose(t, p, authn.PurposePortal, rec)
		if pc == nil || !pc.HttpOnly || pc.SameSite != http.SameSiteLaxMode || pc.Path != "/" || pc.MaxAge != 86400 || pc.Secure != secureProxy {
			t.Fatalf("portal lease attributes mismatch (secureProxy=%v): %v", secureProxy, cookieDigest(rec))
		}
		pcClaims, err := authn.VerifyLease(master, pc.Value, authn.PurposePortal, p.instanceID, clock.source())
		if err != nil || pcClaims.Purpose != authn.PurposePortal || pcClaims.Audience != p.instanceID || !pcClaims.Expiry.Equal(t0.Add(24*time.Hour)) {
			t.Fatalf("portal lease claims mismatch: err=%v", err)
		}
		if _, err := authn.VerifyLease(master, pc.Value, authn.PurposeMain, p.instanceID, clock.source()); err == nil {
			t.Fatal("portal-purpose lease verified for main purpose")
		}

		mc := i189CookieByPurpose(t, p, authn.PurposeMain, rec)
		if mc == nil || !mc.HttpOnly || mc.SameSite != http.SameSiteLaxMode || mc.Path != "/" || mc.MaxAge != 86400 || mc.Secure != secureProxy {
			t.Fatalf("self main lease attributes mismatch (secureProxy=%v): %v", secureProxy, cookieDigest(rec))
		}
		mcClaims, err := authn.VerifyLease(master, mc.Value, authn.PurposeMain, p.instanceID, clock.source())
		if err != nil || mcClaims.Purpose != authn.PurposeMain || mcClaims.Audience != p.instanceID || !mcClaims.Expiry.Equal(t0.Add(24*time.Hour)) {
			t.Fatalf("self main lease claims mismatch: err=%v", err)
		}
		if _, err := authn.VerifyLease(master, mc.Value, authn.PurposeDsh, p.instanceID, clock.source()); err == nil {
			t.Fatal("self main lease verified for dsh purpose")
		}
		if _, err := authn.VerifyLease(master, mc.Value, authn.PurposeMain, otherAudience, clock.source()); err == nil {
			t.Fatal("self main lease verified for a foreign audience")
		}
	}
}

func TestPortalSelfMainLoginFailureMatrixMintsNothing(t *testing.T) {
	const (
		master     = "i189-matrix-master-abcdef012345"
		wrongToken = "i189-wrong-master-9876543210"
	)
	now := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)

	cases := []struct {
		name       string
		method     string
		rawBody    string
		csrfCookie string
		seedCSRF   string
		rateLimit  bool
		nilBridge  bool
		mutateCfg  func(*Config)
		wantStatus int
	}{
		{name: "method not allowed", method: http.MethodGet, rawBody: `{"token":"` + master + `"}`, wantStatus: http.StatusMethodNotAllowed},
		{name: "nil token bridge", method: http.MethodPost, rawBody: `{"token":"` + master + `"}`, nilBridge: true, wantStatus: http.StatusServiceUnavailable},
		{name: "token load failure", method: http.MethodPost, rawBody: `{"token":"` + master + `"}`, mutateCfg: func(c *Config) {
			c.ClientToken = func() (string, uint64, bool) { return master, 1, false }
		}, wantStatus: http.StatusServiceUnavailable},
		{name: "empty centre token", method: http.MethodPost, rawBody: `{"token":""}`, mutateCfg: func(c *Config) { c.ClientToken = staticTokenBridge("") }, wantStatus: http.StatusBadRequest},
		{name: "blank centre token", method: http.MethodPost, rawBody: `{"token":"   "}`, mutateCfg: func(c *Config) { c.ClientToken = staticTokenBridge("   ") }, wantStatus: http.StatusBadRequest},
		{name: "empty presented token against configured centre", method: http.MethodPost, rawBody: `{"token":"","csrf_token":"` + strings.Repeat("e", 64) + `"}`, csrfCookie: strings.Repeat("e", 64), seedCSRF: strings.Repeat("e", 64), wantStatus: http.StatusUnauthorized},
		{name: "malformed json", method: http.MethodPost, rawBody: `{"token":`, wantStatus: http.StatusBadRequest},
		{name: "missing csrf cookie", method: http.MethodPost, rawBody: `{"token":"` + master + `","csrf_token":"` + strings.Repeat("a", 64) + `"}`, wantStatus: http.StatusForbidden},
		{name: "csrf cookie body mismatch", method: http.MethodPost, rawBody: `{"token":"` + master + `","csrf_token":"` + strings.Repeat("f", 64) + `"}`, csrfCookie: strings.Repeat("9", 64), seedCSRF: strings.Repeat("f", 64), wantStatus: http.StatusForbidden},
		{name: "unknown csrf pair", method: http.MethodPost, rawBody: `{"token":"` + master + `","csrf_token":"` + strings.Repeat("b", 64) + `"}`, csrfCookie: strings.Repeat("b", 64), wantStatus: http.StatusForbidden},
		{name: "wrong master token", method: http.MethodPost, rawBody: `{"token":"` + wrongToken + `","csrf_token":"` + strings.Repeat("c", 64) + `"}`, csrfCookie: strings.Repeat("c", 64), seedCSRF: strings.Repeat("c", 64), wantStatus: http.StatusUnauthorized},
		{name: "rate limited", method: http.MethodPost, rawBody: `{"token":"` + master + `","csrf_token":"` + strings.Repeat("d", 64) + `"}`, csrfCookie: strings.Repeat("d", 64), rateLimit: true, wantStatus: http.StatusTooManyRequests},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := &fakeClock{now: now}
			centre := &dynCentre{token: master, loadOK: true}
			calls := 0
			cfg := Config{
				PortalPort:  12451,
				Host:        "localhost",
				RegistryDir: t.TempDir(),
				ClientToken: centre.source(),
				LeaseClock:  clock.source(),
			}
			if tc.mutateCfg != nil {
				tc.mutateCfg(&cfg)
			}
			p := newTestPortal(cfg)
			if tc.nilBridge {
				p.cfg.ClientToken = nil
			}
			p.cfg.IssueSelfMainLease = i189SelfMainIssuer(p, clock, &calls, master, false)

			if tc.seedCSRF != "" {
				p.csrfState.pending[tc.seedCSRF] = time.Now()
			}
			if tc.rateLimit {
				times := make([]time.Time, 20)
				for i := range times {
					times[i] = time.Now()
				}
				p.csrfState.authLimits["192.0.2.1"] = times
			}

			req := httptest.NewRequest(tc.method, "/api/auth", strings.NewReader(tc.rawBody))
			req.Header.Set("Content-Type", "application/json")
			if tc.csrfCookie != "" {
				req.AddCookie(&http.Cookie{Name: "mw_csrf", Value: tc.csrfCookie})
			}

			rec := httptest.NewRecorder()
			p.handleAuth(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d want %d, cookies=%v", rec.Code, tc.wantStatus, cookieDigest(rec))
			}
			if calls != 0 {
				t.Fatalf("self main issuer called %d times on a failed login", calls)
			}
			if got := rec.Header().Values("Set-Cookie"); len(got) != 0 {
				t.Fatalf("failed login planted Set-Cookie headers: %v", cookieDigest(rec))
			}
			if strings.Contains(rec.Body.String(), master) || strings.Contains(rec.Body.String(), wrongToken) {
				t.Fatal("failure body leaks a master token")
			}
		})
	}
}

func TestPortalSelfMainMintFailureStillReturns200WithPortalLease(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)}
	master := "i189-never-block-master-5555"
	centre := &dynCentre{token: master, loadOK: true}
	calls := 0
	p := newTestPortal(Config{
		PortalPort:  12452,
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
		LeaseClock:  clock.source(),
	})
	p.cfg.IssueSelfMainLease = i189SelfMainIssuer(p, clock, &calls, master, true)

	rec := portalLogin(t, p, master)
	if rec.Code != http.StatusOK || calls != 1 {
		t.Fatalf("self main mint failure must not block 200: status=%d calls=%d", rec.Code, calls)
	}
	if i189CookieByPurpose(t, p, authn.PurposePortal, rec) == nil || i189CookieByPurpose(t, p, authn.PurposeMain, rec) != nil {
		t.Fatalf("expected portal lease without main lease on main mint failure: %v", cookieDigest(rec))
	}
}

func TestPortalSelfMainRenewalStatelessAndLogoutNeverCallSelfMainIssuer(t *testing.T) {
	t0 := time.Date(2026, 12, 26, 4, 0, 0, 0, time.UTC)
	master := "i189-renew-master-abcdefghij"
	clock := &fakeClock{now: t0}
	centre := &dynCentre{token: master, loadOK: true}
	calls := 0
	p := newTestPortal(Config{
		PortalPort:  12453,
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
		LeaseClock:  clock.source(),
	})
	p.cfg.IssueSelfMainLease = i189SelfMainIssuer(p, clock, &calls, master, false)

	login := portalLogin(t, p, master)
	if login.Code != http.StatusOK || calls != 1 {
		t.Fatalf("login failed: status=%d calls=%d", login.Code, calls)
	}
	main0 := i189CookieByPurpose(t, p, authn.PurposeMain, login)
	portal0 := i189CookieByPurpose(t, p, authn.PurposePortal, login)
	if main0 == nil || portal0 == nil {
		t.Fatalf("login did not plant both leases: %v", cookieDigest(login))
	}

	clock.advance(2 * time.Hour)
	slid := portalListWithLease(p, portal0.Value)
	if slid.Code != http.StatusOK {
		t.Fatalf("sliding portal list: status=%d want 200", slid.Code)
	}
	if calls != 1 || i189CookieByPurpose(t, p, authn.PurposeMain, slid) != nil || i189CookieByPurpose(t, p, authn.PurposeDsh, slid) != nil {
		t.Fatalf("ordinary portal renewal touched main/dsh issuance: calls=%d cookies=%v", calls, cookieDigest(slid))
	}
	slidPortal := i189CookieByPurpose(t, p, authn.PurposePortal, slid)
	if slidPortal == nil {
		t.Fatalf("ordinary portal request did not slide portal lease: %v", cookieDigest(slid))
	}
	if claims, err := authn.VerifyLease(master, slidPortal.Value, authn.PurposePortal, p.instanceID, clock.source()); err != nil || !claims.Expiry.Equal(t0.Add(26*time.Hour)) {
		t.Fatalf("slid portal expiry mismatch: err=%v", err)
	}
	if claims, err := authn.VerifyLease(master, main0.Value, authn.PurposeMain, p.instanceID, clock.source()); err != nil || !claims.Expiry.Equal(t0.Add(24*time.Hour)) {
		t.Fatalf("original main lease expiry changed: err=%v", err)
	}

	stateless := portalList(p, "", "", master)
	if stateless.Code != http.StatusOK || len(stateless.Result().Cookies()) != 0 || calls != 1 {
		t.Fatalf("stateless master-token request changed cookie/callback state: status=%d calls=%d", stateless.Code, calls)
	}

	csrfBody, csrfCookie := mintCSRF(t, p)
	logoutReq := httptest.NewRequest(http.MethodPost, "/api/logout", strings.NewReader(`{"csrf_token":"`+csrfBody+`"}`))
	logoutReq.Header.Set("Content-Type", "application/json")
	logoutReq.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie})
	logout := httptest.NewRecorder()
	p.handleLogout(logout, logoutReq)
	if logout.Code != http.StatusOK || calls != 1 {
		t.Fatalf("logout status/calls changed: status=%d calls=%d", logout.Code, calls)
	}
	for _, c := range logout.Result().Cookies() {
		if strings.HasPrefix(c.Name, "mw_main_") || strings.HasPrefix(c.Name, "mw_dsh_") {
			t.Fatalf("logout cleared a main/dsh cookie: %s", c.Name)
		}
	}
	if i189CookieByPurpose(t, p, authn.PurposePortal, logout) == nil || !legacyCleared(logout) {
		t.Fatalf("logout did not clear portal lease and legacy cookie: %v", cookieDigest(logout))
	}
}

func TestPortalSelfMainNilIssuerKeepsUnwiredFixtureCompatible(t *testing.T) {
	master := "i189-nil-issuer-master-777"
	p := newTestPortal(Config{
		PortalPort:  12454,
		RegistryDir: t.TempDir(),
		ClientToken: staticTokenBridge(master),
	})
	rec := portalLogin(t, p, master)
	if rec.Code != http.StatusOK || i189CookieByPurpose(t, p, authn.PurposePortal, rec) == nil {
		t.Fatalf("unwired fixture login failed: status=%d cookies=%v", rec.Code, cookieDigest(rec))
	}
	if i189CookieByPurpose(t, p, authn.PurposeMain, rec) != nil {
		t.Fatalf("nil issuer fixture planted a main cookie: %v", cookieDigest(rec))
	}
}
