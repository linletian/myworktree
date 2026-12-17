package app

import (
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// auth_lease_test.go — T16: the main site signs and verifies a fixed 24h
// per-daemon main lease (PLAN §5.F 第 2 条, §2.5 第 2/3/4/5/6/10/12 条,
// §4.3.1 八项 1/2/5). Every token below is synthetic; no assertion ever
// prints a token value, lease value or lease signature.

// t16Audience is the fixture process audience (T28 daemonID), fixed so the
// expected cookie name mw_main_<audience>_lease is checkable verbatim.
const t16Audience = "t16mainaud0123"

// t16Now is the fixed epoch of the injected lease clock: mint expiry is
// exactly t16Now+86400, so boundary tests are arithmetic, not sleeps.
var t16Now = time.Unix(1_765_000_000, 0).UTC()

// t16Clock is a manually driven authn.Clock (tests only, no goroutines).
type t16Clock struct{ now time.Time }

func (c *t16Clock) fn() time.Time { return c.now }

// t16Server builds an auth-lifecycle fixture with a cookie-safe audience and
// the injected lease clock, gated on token.
func t16Server(t *testing.T, token string) (*Server, *t16Clock) {
	t.Helper()
	srv := newAuthLifecycleServer(t)
	srv.daemonID = t16Audience
	srv.authLoader = func() (string, error) { return token, nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline required: ok=%v", res.OK)
	}
	clock := &t16Clock{now: t16Now}
	srv.authLeaseClock = clock.fn
	return srv, clock
}

func t16LeaseName(audience string) string { return "mw_main_" + audience + "_lease" }

// t16Login posts a login form and returns the recorder.
func t16Login(t *testing.T, srv *Server, token string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleLogin(rec, loginPost(token))
	return rec
}

// t16Cookie returns the parsed cookie of that name or nil.
func t16Cookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// t16RawSetCookies returns the raw Set-Cookie header lines. Only for shape
// CHECKS (iteration/length) — never hand the result to a Fatalf: a raw line
// carries the lease value. Failure output uses t16CookieDigest instead.
func t16RawSetCookies(rec *httptest.ResponseRecorder) []string {
	return rec.Header().Values("Set-Cookie")
}

// t16CookieDigest describes the cookies WITHOUT any value (F4 discipline,
// §2.2 第 8 条): per cookie the name, whether the value starts with the "v1."
// version tag, the segment count and the attributes. Full values, tokens and
// signatures never reach a failure message.
func t16CookieDigest(rec *httptest.ResponseRecorder) []string {
	out := []string{}
	for _, raw := range t16RawSetCookies(rec) {
		head, attrs, _ := strings.Cut(raw, ";")
		name, value, _ := strings.Cut(head, "=")
		out = append(out, fmt.Sprintf("%s(v1=%t,segs=%d,attrs=%q)", name, strings.HasPrefix(value, "v1."), strings.Count(value, ".")+1, strings.TrimSpace(attrs)))
	}
	return out
}

// t16NavRequest is a remote browser page-navigation request (Accept html,
// Sec-Fetch-Mode navigate — the §5.F 第 2 条 ruling), carrying a token via
// the address bar when token != "".
func t16NavRequest(method, target, token string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "192.168.1.5:12345"
	req.Host = "192.168.1.5:8080"
	req.Header.Set("Origin", "http://192.168.1.5:8080")
	req.Header.Set("Accept", "text/html")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	if token != "" {
		req.URL.RawQuery = url.Values{"token": {token}}.Encode()
	}
	return req
}

// t16MintLease logs in and returns the minted lease value.
func t16MintLease(t *testing.T, srv *Server, token string) string {
	t.Helper()
	rec := t16Login(t, srv, token)
	if rec.Code != http.StatusFound {
		t.Fatalf("login = %d, want 302", rec.Code)
	}
	c := t16Cookie(t, rec, t16LeaseName(t16Audience))
	if c == nil {
		t.Fatalf("login must mint the main lease cookie (digest, no values): %v", t16CookieDigest(rec))
	}
	return c.Value
}

// t16ServeAuthed serves r through srv.withAuth with a 200-passthrough next.
func t16ServeAuthed(srv *Server, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, r)
	return rec
}

// TestT16LoginPostMintsLeaseAndClearsLegacy pins the login success cookie
// set: exactly the per-daemon lease (HttpOnly, SameSite=Lax, Path=/,
// MaxAge = the full remaining 24h of the injected clock, Secure only behind
// https) plus the Max-Age=0 deletion of the legacy mw_token. The master
// token never appears in any cookie (§2.5 第 3 条).
func TestT16LoginPostMintsLeaseAndClearsLegacy(t *testing.T) {
	srv, _ := t16Server(t, authTokAlpha)
	rec := t16Login(t, srv, authTokAlpha)
	if rec.Code != http.StatusFound {
		t.Fatalf("POST /login good token = %d, want 302", rec.Code)
	}

	c := t16Cookie(t, rec, t16LeaseName(t16Audience))
	if c == nil {
		t.Fatalf("cookie digest (no values): %v", t16CookieDigest(rec))
	}
	if !c.HttpOnly {
		t.Fatal("lease cookie must be HttpOnly")
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("lease cookie SameSite = %v, want Lax (existing style, §2.5 第 12 条)", c.SameSite)
	}
	if c.Path != "/" {
		t.Fatalf("lease cookie Path = %q, want /", c.Path)
	}
	if c.MaxAge != 86400 {
		t.Fatalf("lease cookie MaxAge = %d, want 86400 (remaining lifetime at mint)", c.MaxAge)
	}
	if c.Secure {
		t.Fatal("plain http without the proxy header must not mark the cookie Secure (existing rule)")
	}
	if !strings.HasPrefix(c.Value, fmt.Sprintf("v1.main.%s.%d.", t16Audience, t16Now.Add(24*time.Hour).Unix())) {
		t.Fatalf("lease must be v1.main.<audience>.<now+24h> — prefix checked, value not printed (len=%d)", len(c.Value))
	}
	for _, cc := range rec.Result().Cookies() {
		if strings.Contains(cc.Value, authTokAlpha) {
			t.Fatal("no cookie may carry the master token")
		}
	}
	var legacyRaw string
	for _, raw := range t16RawSetCookies(rec) {
		if strings.HasPrefix(raw, "mw_token=") {
			legacyRaw = raw
		}
	}
	if legacyRaw == "" || !strings.Contains(legacyRaw, "Max-Age=0") || !strings.Contains(legacyRaw, "Path=/") {
		t.Fatalf("legacy mw_token must be cleared on the matching Path with Max-Age=0; raw=%q", legacyRaw)
	}

	// Same mint behind the reverse proxy: Secure follows the existing rule.
	sreq := loginPost(authTokAlpha)
	sreq.Header.Set("X-Forwarded-Proto", "https")
	srec := httptest.NewRecorder()
	srv.handleLogin(srec, sreq)
	if c := t16Cookie(t, srec, t16LeaseName(t16Audience)); c == nil || !c.Secure {
		t.Fatal("behind X-Forwarded-Proto https the lease cookie must be Secure")
	}
}

// TestT16NavigationRulingMatrix pins the fixed page-navigation ruling of
// §5.F 第 2 条 as the gate for query-token cookie bootstrap ONLY — the
// query master token still authenticates every API call unchanged (§5.F
// 禁止项): GET/HEAD, non-/api/, Sec-Fetch-Mode must be navigate when
// present, Accept text/html only when the header is absent.
func TestT16NavigationRulingMatrix(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		target     string
		secFetch   string // "" = header absent
		accept     string // "" = header absent
		wantCookie bool
	}{
		{"navigate get", http.MethodGet, "/", "navigate", "text/html", true},
		{"navigate head", http.MethodHead, "/", "navigate", "text/html", true},
		{"no secfetch accept html", http.MethodGet, "/", "", "text/html,application/xhtml+xml", true},
		{"no secfetch accept json", http.MethodGet, "/", "", "application/json", false},
		{"no secfetch no accept", http.MethodGet, "/", "", "", false},
		{"no-cors with html accept", http.MethodGet, "/", "no-cors", "text/html", false},
		{"cors with html accept", http.MethodGet, "/", "cors", "text/html", false},
		{"websocket mode", http.MethodGet, "/", "websocket", "text/html", false},
		{"navigate but api path", http.MethodGet, "/api/worktrees", "navigate", "text/html", false},
		{"api path via accept html", http.MethodGet, "/api/list", "", "text/html", false},
		{"navigate but post", http.MethodPost, "/", "navigate", "text/html", false},
		{"put with html accept", http.MethodPut, "/", "", "text/html", false},
		{"non-api boundary /api", http.MethodGet, "/api", "", "text/html", true},
	}
	for i, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			srv, _ := t16Server(t, authTokAlpha)
			req := t16NavRequest(tt.method, tt.target, authTokAlpha)
			req.RemoteAddr = fmt.Sprintf("192.168.7.%d:12345", i+1)
			if tt.secFetch == "" {
				req.Header.Del("Sec-Fetch-Mode")
			} else {
				req.Header.Set("Sec-Fetch-Mode", tt.secFetch)
			}
			if tt.accept == "" {
				req.Header.Del("Accept")
			} else {
				req.Header.Set("Accept", tt.accept)
			}
			rec := t16ServeAuthed(srv, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("query token must still authenticate (%d), bootstrap is the only question", rec.Code)
			}
			has := t16Cookie(t, rec, t16LeaseName(t16Audience)) != nil
			if has != tt.wantCookie {
				t.Fatalf("lease minted = %v, want %v", has, tt.wantCookie)
			}
			for _, raw := range t16RawSetCookies(rec) {
				if strings.HasPrefix(raw, "mw_token=") && !strings.Contains(raw, "Max-Age=0") {
					t.Fatal("mw_token may only ever be emitted as a deletion, never as a credential")
				}
			}
		})
	}
}

// TestT16CookieAuthRejectsInvalidLeases pins the rejection matrix of §2.5
// 第 4 条 in both response shapes (API 401, browser 302): expired at the
// exact boundary, forged, tampered, wrong purpose, wrong audience (in the
// right cookie name AND a foreign cookie name), the legacy mw_token-only
// cookie, and the valid lease itself one second before expiry.
func TestT16CookieAuthRejectsInvalidLeases(t *testing.T) {
	lease := func(srv *Server, clock *t16Clock) string {
		return t16MintLease(t, srv, authTokAlpha)
	}
	otherPurpose := func(srv *Server, clock *t16Clock) string {
		v, err := authn.IssueLease(authTokAlpha, authn.PurposeDsh, t16Audience, authn.MaxLeaseTTL, clock.fn)
		if err != nil {
			t.Fatalf("mint dsh-purpose lease: %v", err)
		}
		return v
	}
	otherAudience := func(srv *Server, clock *t16Clock) string {
		v, err := authn.IssueLease(authTokAlpha, authn.PurposeMain, "t16otheraudience", authn.MaxLeaseTTL, clock.fn)
		if err != nil {
			t.Fatalf("mint foreign-audience lease: %v", err)
		}
		return v
	}

	cases := []struct {
		name string
		put  func(srv *Server, clock *t16Clock) (cookieName, value string)
	}{
		{"expired at boundary", func(srv *Server, clock *t16Clock) (string, string) {
			v := lease(srv, clock)
			clock.now = t16Now.Add(24 * time.Hour) // expiry second reached, no grace
			return t16LeaseName(t16Audience), v
		}},
		{"valid one second before expiry", func(srv *Server, clock *t16Clock) (string, string) {
			v := lease(srv, clock)
			clock.now = t16Now.Add(24*time.Hour - time.Second)
			return t16LeaseName(t16Audience), v
		}},
		{"forged garbage", func(_ *Server, _ *t16Clock) (string, string) {
			return t16LeaseName(t16Audience), "v1.main.t16mainaud0123.9999999999.forged"
		}},
		{"tampered signature", func(srv *Server, clock *t16Clock) (string, string) {
			return t16LeaseName(t16Audience), lease(srv, clock) + "xy"
		}},
		{"wrong purpose", func(srv *Server, clock *t16Clock) (string, string) {
			return t16LeaseName(t16Audience), otherPurpose(srv, clock)
		}},
		{"wrong audience value", func(srv *Server, clock *t16Clock) (string, string) {
			return t16LeaseName(t16Audience), otherAudience(srv, clock)
		}},
		{"wrong audience cookie name", func(srv *Server, clock *t16Clock) (string, string) {
			return t16LeaseName("t16otheraudience"), lease(srv, clock)
		}},
		{"legacy mw_token only", func(_ *Server, _ *t16Clock) (string, string) {
			return "mw_token", authTokAlpha
		}},
	}

	for i, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			srv, clock := t16Server(t, authTokAlpha)
			name, value := tt.put(srv, clock)

			// API shape: 401.
			apiReq := remoteRequest(http.MethodGet, "/test", "")
			apiReq.RemoteAddr = fmt.Sprintf("192.168.8.%d:12345", i+1)
			apiReq.Header.Set("Cookie", name+"="+value)
			rec := t16ServeAuthed(srv, apiReq)
			want := http.StatusUnauthorized
			if tt.name == "valid one second before expiry" {
				want = http.StatusOK
			}
			if rec.Code != want {
				t.Fatalf("cookie auth on %q = %d, want %d", tt.name, rec.Code, want)
			}

			// Browser shape: the matching redirect (or pass).
			brReq := t16NavRequest(http.MethodGet, "/worktrees/wt-1", "")
			brReq.Header.Set("Cookie", name+"="+value)
			rec = t16ServeAuthed(srv, brReq)
			if want == http.StatusOK {
				if rec.Code != http.StatusOK {
					t.Fatalf("valid lease browser request = %d, want 200", rec.Code)
				}
				return
			}
			if rec.Code != http.StatusFound {
				t.Fatalf("browser shape of %q = %d, want 302 re-login", tt.name, rec.Code)
			}
			if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/login") {
				t.Fatalf("re-login redirect = %q, want a /login target", loc)
			}
			if len(t16RawSetCookies(rec)) != 0 {
				t.Fatal("a rejected cookie request must not mint cookies")
			}
		})
	}
}

// TestT16LeaseIsFixedNotSliding pins §2.5 第 2 条: ordinary authenticated
// requests never re-mint the lease; the session dies at the original expiry.
func TestT16LeaseIsFixedNotSliding(t *testing.T) {
	srv, clock := t16Server(t, authTokAlpha)
	lease := t16MintLease(t, srv, authTokAlpha)

	for i := 0; i < 5; i++ {
		clock.now = clock.now.Add(time.Hour)
		req := remoteRequest(http.MethodGet, "/test", "")
		req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+lease)
		rec := t16ServeAuthed(srv, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("hour %d of the fixed 24h lease = %d, want 200", i+1, rec.Code)
		}
		if cookies := t16RawSetCookies(rec); len(cookies) != 0 {
			t.Fatalf("ordinary requests must not re-mint or slide the lease, got %d Set-Cookie", len(cookies))
		}
	}
	// The boundary stays where it was minted, hours of use notwithstanding.
	clock.now = t16Now.Add(24*time.Hour - time.Second)
	req := remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+lease)
	if rec := t16ServeAuthed(srv, req); rec.Code != http.StatusOK {
		t.Fatalf("expiry-1s = %d, want 200", rec.Code)
	}
	req = remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+lease)
	clock.now = t16Now.Add(24 * time.Hour) // the minted expiry, un-moved by 5h of use
	if rec := t16ServeAuthed(srv, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expiry = %d, want 401 (fixed lifetime, no grace)", rec.Code)
	}
}

// TestT16TokenRotationInvalidatesLease pins §2.5 第 1 条: the lease key is
// the CURRENT master token, so a rotation retires every old lease until the
// user logs in again.
func TestT16TokenRotationInvalidatesLease(t *testing.T) {
	token := authTokAlpha
	srv := newAuthLifecycleServer(t)
	srv.daemonID = t16Audience
	clock := &t16Clock{now: t16Now}
	srv.authLeaseClock = clock.fn
	srv.authLoader = func() (string, error) { return token, nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline required: ok=%v", res.OK)
	}
	lease := t16MintLease(t, srv, authTokAlpha)

	// Rotate the master token as set-auth would.
	token = authTokBravo
	if res := srv.AuthnCenter().Refresh(srv.tokenLoader()); !res.Bumped {
		t.Fatal("rotation must bump the centre")
	}
	req := remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+lease)
	if rec := t16ServeAuthed(srv, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("old lease after rotation = %d, want 401", rec.Code)
	}

	// Re-login mints a lease that works again.
	lease = t16MintLease(t, srv, authTokBravo)
	req = remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+lease)
	if rec := t16ServeAuthed(srv, req); rec.Code != http.StatusOK {
		t.Fatalf("fresh lease after re-login = %d, want 200", rec.Code)
	}
}

// TestT16LoginGetRedirectsOnlyWithValidLease pins §5.F 第 2 条: the GET
// /login auto-redirect needs a valid lease; ?token= alone never redirects.
func TestT16LoginGetRedirectsOnlyWithValidLease(t *testing.T) {
	srv, clock := t16Server(t, authTokAlpha)
	lease := t16MintLease(t, srv, authTokAlpha)

	getLogin := func(cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/login", nil)
		req.RemoteAddr = "192.168.9.9:12345"
		req.Host = "192.168.1.5:8080"
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		rec := httptest.NewRecorder()
		srv.handleLogin(rec, req)
		return rec
	}

	if rec := getLogin(t16LeaseName(t16Audience) + "=" + lease); rec.Code != http.StatusFound {
		t.Fatalf("GET /login with a valid lease = %d, want 302 to /", rec.Code)
	}
	if rec := getLogin(""); rec.Code != http.StatusOK {
		t.Fatalf("GET /login without a lease = %d, want the form", rec.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/login?token="+url.QueryEscape(authTokAlpha), nil)
	req.RemoteAddr = "192.168.9.9:12345"
	req.Host = "192.168.1.5:8080"
	rec := httptest.NewRecorder()
	srv.handleLogin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /login?token= without a lease = %d, want the form (no auto-redirect without a lease)", rec.Code)
	}
	if len(t16RawSetCookies(rec)) != 0 {
		t.Fatal("GET /login never mints cookies — the lease comes from POST /login or a navigation bootstrap")
	}
	if rec := getLogin(t16LeaseName(t16Audience) + "=" + lease[:len(lease)-1] + "Q"); rec.Code != http.StatusOK {
		t.Fatalf("GET /login with a tampered lease = %d, want the form", rec.Code)
	}
	clock.now = t16Now.Add(24 * time.Hour)
	if rec := getLogin(t16LeaseName(t16Audience) + "=" + lease); rec.Code != http.StatusOK {
		t.Fatalf("GET /login with an expired lease = %d, want the form", rec.Code)
	}
}

// TestT16EmptyTokenAndErrorPathsMintNothing pins §5.F 第 2 条: the empty
// master token path never mints, and the pinned 503/401/400 shapes stay
// cookie-free. #139 §2.2 (T13) updated the empty-token answers: POST /login
// is 400 (not the old 302 accept) and the remote gate fail-closes (401, not
// the old 200 pass-through) — minting nothing either way.
func TestT16EmptyTokenAndErrorPathsMintNothing(t *testing.T) {
	t.Run("empty token login answers 400 without any cookie", func(t *testing.T) {
		srv, _ := t16Server(t, "")
		rec := t16Login(t, srv, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /login with the EMPTY gate token = %d, want 400 (§2.2: token-free master)", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "auth token not configured on server" {
			t.Fatalf("400 body = %q, want the fixed token-free text", body)
		}
		if cookies := t16RawSetCookies(rec); len(cookies) != 0 {
			t.Fatalf("empty master token must mint nothing, got %d Set-Cookie", len(cookies))
		}
	})
	t.Run("empty token remote gate is closed and does not mint", func(t *testing.T) {
		srv, _ := t16Server(t, "")
		req := t16NavRequest(http.MethodGet, "/", "")
		rec := t16ServeAuthed(srv, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("empty-token remote browser request = %d, want 302 to /login (§2.2 fail-closed)", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/login" {
			t.Fatalf("root redirect = %q, want /login", loc)
		}
		if cookies := t16RawSetCookies(rec); len(cookies) != 0 {
			t.Fatalf("no lease may be minted without a signing token, got %d Set-Cookie", len(cookies))
		}
	})
	t.Run("config error stays 503 bad token stays 401 without cookies", func(t *testing.T) {
		srv, _ := t16Server(t, authTokAlpha)
		srv.authLoader = func() (string, error) { return "", errAuthLoaderInjected }
		rec := t16Login(t, srv, authTokAlpha)
		if rec.Code != http.StatusServiceUnavailable || len(t16RawSetCookies(rec)) != 0 {
			t.Fatalf("config error = %d with %d cookies, want 503 cookie-free", rec.Code, len(t16RawSetCookies(rec)))
		}
		srv.authLoader = func() (string, error) { return authTokAlpha, nil }
		rec = t16Login(t, srv, "wrong-"+authTokBravo)
		if rec.Code != http.StatusUnauthorized || len(t16RawSetCookies(rec)) != 0 {
			t.Fatalf("bad token = %d with %d cookies, want 401 cookie-free", rec.Code, len(t16RawSetCookies(rec)))
		}
	})
}

// TestT16CrossOriginCookiePostStays403BeforeState pins §2.5 第 12 条: with
// the lease-only cookie the cross-site Origin POST still returns 403 before
// any state change — the origin check was untouched.
func TestT16CrossOriginCookiePostStays403BeforeState(t *testing.T) {
	srv, _ := t16Server(t, authTokAlpha)
	lease := t16MintLease(t, srv, authTokAlpha)

	served := 0
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served++
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/worktrees", strings.NewReader("{}"))
	req.RemoteAddr = "192.168.9.10:12345"
	req.Host = "192.168.1.5:8080"
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+lease)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site cookie POST = %d, want 403 before any state change", rec.Code)
	}
	if served != 0 {
		t.Fatal("the handler must not run")
	}
	if len(t16RawSetCookies(rec)) != 0 {
		t.Fatal("a refused request must mint nothing")
	}
}

// TestT16PerDaemonsKeepDistinctCookieNames pins §2.5 第 3/9 条: two servers
// sharing one token and one cookie jar get distinct names, and neither can
// ride the other's lease — not under its own name, not under the victim's.
func TestT16PerDaemonsKeepDistinctCookieNames(t *testing.T) {
	a, _ := t16Server(t, authTokAlpha)
	srvB, clockB := t16Server(t, authTokAlpha)
	srvB.daemonID = "t16daemonb4567"
	clockB.now = t16Now

	leaseA := t16MintLease(t, a, authTokAlpha)
	recB := t16Login(t, srvB, authTokAlpha)
	leaseB := t16Cookie(t, recB, t16LeaseName(srvB.DaemonInstanceID()))
	if leaseB == nil {
		t.Fatalf("daemon B must mint under its own name (digest, no values): %v", t16CookieDigest(recB))
	}
	if t16LeaseName(t16Audience) == t16LeaseName(srvB.DaemonInstanceID()) {
		t.Fatal("cookie names must differ per daemon")
	}

	// A rides its own lease, B rides its own; cross rides all fail.
	req := remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+leaseA)
	if rec := t16ServeAuthed(a, req); rec.Code != http.StatusOK {
		t.Fatalf("A with A lease = %d, want 200", rec.Code)
	}
	req = remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+leaseA)
	if rec := t16ServeAuthed(srvB, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("B cannot see A's cookie name, got %d, want 401", rec.Code)
	}
	req = remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(srvB.DaemonInstanceID())+"="+leaseA)
	if rec := t16ServeAuthed(srvB, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("B must reject A's lease even under B's cookie name, got %d, want 401", rec.Code)
	}
	req = remoteRequest(http.MethodGet, "/test", "")
	req.Header.Set("Cookie", t16LeaseName(t16Audience)+"="+leaseA+"; "+t16LeaseName(srvB.DaemonInstanceID())+"="+leaseB.Value)
	if rec := t16ServeAuthed(srvB, req); rec.Code != http.StatusOK {
		t.Fatalf("B rides its own lease among coexisting names = %d, want 200", rec.Code)
	}
}

// TestT16MintFailureIsTokenFreeAndNonBlocking pins §5.F: a server without
// the T28 audience cannot mint; the login redirect still completes, no cookie
// is emitted, and neither the log nor any header carries the token.
func TestT16MintFailureIsTokenFreeAndNonBlocking(t *testing.T) {
	out := &lockedLogBuffer{}
	srv := newAuthLifecycleServer(t)
	// This test pins the AUDIENCE-LESS mint-failure branch. The shared
	// fixture mints an ID for its per-process loader, so the test clears the
	// audience explicitly and swaps in an in-memory loader — the mint path
	// still sees no daemonID and must refuse.
	srv.daemonID = ""
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	srv.logger = log.New(out, "", 0)
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline required: ok=%v", res.OK)
	}
	if srv.DaemonInstanceID() != "" {
		t.Fatal("fixture must stay audience-less")
	}
	rec := t16Login(t, srv, authTokAlpha)
	if rec.Code != http.StatusFound {
		t.Fatalf("a mint failure must not block the login redirect, got %d", rec.Code)
	}
	if cookies := t16RawSetCookies(rec); len(cookies) != 0 {
		t.Fatalf("no mint, no cookies, got %d", len(cookies))
	}
	logged := out.String()
	if !strings.Contains(logged, "[authn] main lease mint refused") {
		t.Fatalf("the mint refusal must be observable, log=%q", logged)
	}
	if strings.Contains(logged, authTokAlpha) {
		t.Fatal("the mint-refusal log must carry no token")
	}
}
