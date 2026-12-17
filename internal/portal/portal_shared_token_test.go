package portal

// T50 (PLAN §5.C.4 第 1 条, §2.2 第 1/2/8 条, T50 卡): the Portal login,
// route check and cookie refresh authenticate against the SHARED dynamic
// token — the daemon-wide authn centre's current in-memory snapshot behind
// cfg.ClientToken, which after T20b is the ONLY client-token source
// portal.Config has (the retired startup-snapshot / -auth field is gone, so
// there is no second value that could mask the shared state). These tests
// pin the full status matrix on the one protected surface (/api/list,
// withAuth) and POST /api/auth:
//
//	unknown (nil bridge / failed refresh) → 503, never 401, no last-good pass
//	empty centre                            → protected route 401, /api/auth 400
//	non-empty centre                        → exact verdict, identical to main
//
// plus the banner ruling of §4.2.1 (彻底移除 token 值输出, DoD 8: full value
// AND fragments). CSRF, logout, the sliding cookie parameters and the route
// scope are deliberately NOT changed here (T50 禁止, T51's lease domain) —
// TestPortalLogoutSemanticsUnchangedAcrossRotation pins exactly that.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// dynCentre is the test double of the authn centre: one mutex-guarded
// token+trust state, read through the verbatim T40 bridge shape. Production
// hands the same signature straight from app.dshClientTokenSource.
type dynCentre struct {
	mu     sync.Mutex
	token  string
	loadOK bool
	gen    uint64
}

func (d *dynCentre) source() func() (string, uint64, bool) {
	return func() (string, uint64, bool) {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.gen++
		return d.token, d.gen, d.loadOK
	}
}

func (d *dynCentre) set(token string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.token = token
}

func (d *dynCentre) setLoadOK(ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadOK = ok
}

// mintCSRF mints a CSRF token pair through the UNTOUCHED /api/csrf-token
// flow, pacing per-portal mints to the pre-existing 1-request-per-second
// allowCSRFRequest limiter (429 otherwise) — the limiter itself is CSRF
// domain (T50 禁止 touch), so the tests simply honour its cadence.
var csrfMintTimes sync.Map // *Portal -> time.Time

func mintCSRF(t *testing.T, p *Portal) (body, cookie string) {
	t.Helper()
	if last, ok := csrfMintTimes.Load(p); ok {
		if d := time.Since(last.(time.Time)); d < 1050*time.Millisecond {
			time.Sleep(1050*time.Millisecond - d)
		}
	}
	csrfRec := httptest.NewRecorder()
	p.handleCSRFToken(csrfRec, httptest.NewRequest("GET", "/api/csrf-token", nil))
	if csrfRec.Code != http.StatusOK {
		t.Fatalf("csrf mint: status=%d", csrfRec.Code)
	}
	csrfMintTimes.Store(p, time.Now())
	var resp map[string]string
	if err := json.NewDecoder(csrfRec.Body).Decode(&resp); err != nil {
		t.Fatalf("csrf body: %v", err)
	}
	for _, c := range csrfRec.Result().Cookies() {
		if c.Name == "mw_csrf" {
			cookie = c.Value
		}
	}
	return resp["csrf_token"], cookie
}

// portalLogin drives the untouched CSRF flow: mint a token, then POST
// /api/auth with the cookie the CSRF endpoint planted. Returns the recorder.
func portalLogin(t *testing.T, p *Portal, token string) *httptest.ResponseRecorder {
	t.Helper()
	csrfBody, csrfCookie := mintCSRF(t, p)
	req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(
		`{"token":"`+token+`","csrf_token":"`+csrfBody+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie})
	rec := httptest.NewRecorder()
	p.handleAuth(rec, req)
	return rec
}

// postNoCSRF POSTs /api/auth with NO CSRF pair — legal only for the states
// that short-circuit before the CSRF gate is consulted (the dynamic 503 and
// the confirmed-empty 400 of T50), and fails 403 everywhere else, which is
// itself the proof the CSRF flow was not weakened.
func postNoCSRF(p *Portal, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.handleAuth(rec, req)
	return rec
}

// portalList hits the one withAuth-guarded route with an optional
// LEGACY mw_token cookie / query / bearer credential. Since T51 the cookie
// argument carries no session any more — mw_token is never consulted and
// never planted — so a cookie-only call is a pinned 401 and the browser
// session rides portalListWithLease instead (§2.5 第 3/4 条).
func portalList(p *Portal, cookieToken, queryToken, bearer string) *httptest.ResponseRecorder {
	target := "/api/list"
	if queryToken != "" {
		target += "?token=" + queryToken
	}
	req := httptest.NewRequest("GET", target, nil)
	if cookieToken != "" {
		req.AddCookie(&http.Cookie{Name: "mw_token", Value: cookieToken})
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	// T20: every /api/list answer rides listHandler, the route entry that
	// plants Cache-Control: no-store before withAuth — so these helpers test
	// what newServer actually serves, header included.
	p.listHandler()(rec, req)
	return rec
}

func cookieValue(t *testing.T, rec *httptest.ResponseRecorder, name string) string {
	t.Helper()
	var got string
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			got = c.Value
		}
	}
	return got
}

// portalLease mints a lease for THIS fixture's audience under the given
// master token through the production primitive (T51, §2.5 第 1/11 条). A
// test gets an adversarial credential by changing ONE input: another master
// token (post-rotation / forged), another audience (a foreign daemon), a
// purpose (main/dsh instead of portal) or an explicit clock.
func portalLease(t *testing.T, p *Portal, master string, purpose authn.Purpose, audience string, ttl time.Duration, clock authn.Clock) string {
	t.Helper()
	lease, err := authn.IssueLease(master, purpose, audience, ttl, clock)
	if err != nil {
		t.Fatalf("mint lease: %v", err)
	}
	return lease
}

// leaseCookieName is the fixture's own mw_portal_<instance_id>_lease name.
func leaseCookieName(t *testing.T, p *Portal) string {
	t.Helper()
	name, ok := p.portalLeaseCookieName()
	if !ok {
		t.Fatal("fixture has no cookie-name-safe audience")
	}
	return name
}

// portalListWithLease hits /api/list carrying ONLY this daemon's portal
// lease cookie — the sole browser credential since T51 (§5.F 第 6 条).
func portalListWithLease(p *Portal, lease string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", "/api/list", nil)
	if lease != "" {
		name, ok := p.portalLeaseCookieName()
		if ok {
			req.AddCookie(&http.Cookie{Name: name, Value: lease})
		}
	}
	rec := httptest.NewRecorder()
	p.listHandler()(rec, req)
	return rec
}

// leaseFromRec returns the portal lease cookie a response planted, or nil.
func leaseFromRec(t *testing.T, p *Portal, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	name := leaseCookieName(t, p)
	var got *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			got = c
		}
	}
	return got
}

// cookieDigest describes a response's Set-Cookie headers WITHOUT any value:
// cookie name, whether the value is a v1 lease, its segment count and the
// attribute text (Path/Max-Age/SameSite/HttpOnly/Secure). Every failure
// output in this package prints this digest instead of Cookies(), so a red
// test never writes a cookie value, a lease signature or the master token to
// the log or to evidence (the T16 t16CookieDigest discipline, PLAN §2.2 第 8
// 条; T51 review F2).
func cookieDigest(rec *httptest.ResponseRecorder) []string {
	out := []string{}
	for _, raw := range rec.Header().Values("Set-Cookie") {
		head, attrs, _ := strings.Cut(raw, ";")
		name, value, _ := strings.Cut(head, "=")
		out = append(out, fmt.Sprintf("%s(v1=%t,segs=%d,attrs=%q)",
			name, strings.HasPrefix(value, "v1."), strings.Count(value, ".")+1, strings.TrimSpace(attrs)))
	}
	return out
}

// legacyCleared reports whether the response carries the Max-Age<=0 empty
// deletion of the legacy mw_token on Path / (§5.F 第 2/6 条 best effort).
func legacyCleared(rec *httptest.ResponseRecorder) bool {
	for _, c := range rec.Result().Cookies() {
		if c.Name == legacyTokenCookie && c.Value == "" && c.MaxAge <= 0 && c.Path == "/" {
			return true
		}
	}
	return false
}

// assertNoTokenLeak scans a response body for the centre token's FULL value
// and prefix/middle/suffix fragments (PLAN §2.2 DoD 8, T50 review F2). A
// failure answer is a static sentence; it must never echo the credential,
// the request body or any state behind it.
func assertNoTokenLeak(t *testing.T, rec *httptest.ResponseRecorder, secret, where string) {
	t.Helper()
	body := rec.Body.String()
	if len(secret) < 12 {
		t.Fatalf("fixture secret too short to split fragments: %q", secret)
	}
	for _, frag := range []string{secret, secret[:8], secret[8:], secret[4:12]} {
		if strings.Contains(body, frag) {
			t.Errorf("%s: body leaks token fragment %q: %q", where, frag, body)
		}
	}
}

func TestSharedTokenRotationOldAndNew(t *testing.T) {
	centre := &dynCentre{token: "OLD-TOKEN-aaaaaaaa", loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12391,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})

	// Login against the current centre token lands a portal lease minted
	// from that CURRENT value — never the token itself — and clears the
	// legacy mw_token on the same Path (T51 §5.F 第 6 条, §2.5 第 3 条).
	rec := portalLogin(t, p, "OLD-TOKEN-aaaaaaaa")
	if rec.Code != http.StatusOK {
		t.Fatalf("login OLD: status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	lc := leaseFromRec(t, p, rec)
	if lc == nil || lc.MaxAge <= 0 {
		t.Fatalf("login must plant the sliding portal lease, cookies=%v", cookieDigest(rec))
	}
	if _, err := authn.VerifyLease("OLD-TOKEN-aaaaaaaa", lc.Value, authn.PurposePortal, p.instanceID, nil); err != nil {
		t.Fatalf("login lease must verify under the CURRENT centre token: %v", err)
	}
	if got := cookieValue(t, rec, "mw_token"); got != "" || !legacyCleared(rec) {
		t.Fatalf("login must plant no master token and must clear legacy mw_token; cookies=%v", cookieDigest(rec))
	}
	// A not-yet-issued token is 401.
	if rec := portalLogin(t, p, "NEW-TOKEN-bbbbbbbb"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login NEW-before-rotation: status=%d want 401", rec.Code)
	}
	if r := portalListWithLease(p, lc.Value); r.Code != http.StatusOK {
		t.Fatalf("lease before rotation: status=%d want 200", r.Code)
	}
	if r := portalList(p, "OLD-TOKEN-aaaaaaaa", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("raw master in a cookie never authenticates after T51: status=%d want 401", r.Code)
	}

	// Rotation WITHOUT a restart: the old credential dies, the new lives.
	centre.set("NEW-TOKEN-bbbbbbbb")
	if r := portalListWithLease(p, lc.Value); r.Code != http.StatusUnauthorized {
		t.Fatalf("OLD lease after rotation: status=%d want 401 (key rotated, §2.5 第 1 条)", r.Code)
	}
	if r := portalList(p, "", "OLD-TOKEN-aaaaaaaa", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("query OLD after rotation: status=%d want 401", r.Code)
	}
	if r := portalLogin(t, p, "OLD-TOKEN-aaaaaaaa"); r.Code != http.StatusUnauthorized {
		t.Fatalf("login OLD after rotation: status=%d want 401", r.Code)
	}
	rec = portalLogin(t, p, "NEW-TOKEN-bbbbbbbb")
	if rec.Code != http.StatusOK {
		t.Fatalf("login NEW after rotation: status=%d want 200", rec.Code)
	}
	newLease := leaseFromRec(t, p, rec)
	if newLease == nil || newLease.MaxAge <= 0 {
		t.Fatalf("login after rotation must mint a fresh portal lease, cookies=%v", cookieDigest(rec))
	}
	if _, err := authn.VerifyLease("NEW-TOKEN-bbbbbbbb", newLease.Value, authn.PurposePortal, p.instanceID, nil); err != nil {
		t.Fatalf("post-rotation lease must verify under the NEW centre token: %v", err)
	}
	// The cookie refresh on a verified cookie-session request replants the
	// lease minted from the VERIFIED CURRENT credential, never a startup
	// snapshot, and replaces the same-named cookie (§2.5 第 2 条).
	if r := portalListWithLease(p, newLease.Value); r.Code != http.StatusOK {
		t.Fatalf("lease NEW: status=%d want 200", r.Code)
	} else if slid := leaseFromRec(t, p, r); slid == nil || slid.MaxAge <= 0 {
		t.Fatalf("cookie-authenticated request must slide the portal lease, cookies=%v", cookieDigest(r))
	} else if _, err := authn.VerifyLease("NEW-TOKEN-bbbbbbbb", slid.Value, authn.PurposePortal, p.instanceID, nil); err != nil {
		t.Fatalf("slid lease must verify under the verified NEW token: %v", err)
	}
	if r := portalList(p, "", "NEW-TOKEN-bbbbbbbb", ""); r.Code != http.StatusOK {
		t.Fatalf("query NEW: status=%d want 200", r.Code)
	}
	if r := portalList(p, "", "", "NEW-TOKEN-bbbbbbbb"); r.Code != http.StatusOK {
		t.Fatalf("bearer NEW: status=%d want 200", r.Code)
	}
}

// TestFlagSnapshotNoLongerMasksSharedFile pins T50 第 1 条 after T20b: the
// seam the -auth flag used to own no longer exists on portal.Config at all
// (TestConfigCarriesNoTokenSnapshotField pins that structurally), so a
// flag-shaped foreign credential masks nothing — it is 401 everywhere, the
// bridge value passes everywhere, and the session lease verifies only under
// the bridge value.
func TestFlagSnapshotNoLongerMasksSharedFile(t *testing.T) {
	centre := &dynCentre{token: "FILE-TOKEN-cccccccc", loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12392,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})

	if rec := portalLogin(t, p, "FLAG-TOKEN-dddddddd"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login with flag/snapshot token: status=%d want 401 (flag must not mask)", rec.Code)
	}
	if r := portalList(p, "FLAG-TOKEN-dddddddd", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("cookie flag token: status=%d want 401", r.Code)
	}
	if r := portalList(p, "", "FLAG-TOKEN-dddddddd", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("query flag token: status=%d want 401", r.Code)
	}
	rec := portalLogin(t, p, "FILE-TOKEN-cccccccc")
	if rec.Code != http.StatusOK {
		t.Fatalf("login with shared-file token: status=%d want 200", rec.Code)
	}
	lc := leaseFromRec(t, p, rec)
	if lc == nil {
		t.Fatal("login must plant the portal lease")
	}
	if _, err := authn.VerifyLease("FILE-TOKEN-cccccccc", lc.Value, authn.PurposePortal, p.instanceID, nil); err != nil {
		t.Fatalf("session lease must be minted from the shared-file token: %v", err)
	}
	if _, err := authn.VerifyLease("FLAG-TOKEN-dddddddd", lc.Value, authn.PurposePortal, p.instanceID, nil); err == nil {
		t.Fatal("session lease must NOT verify under the flag/snapshot token (flag masks nothing)")
	}
	if cookieValue(t, rec, "mw_token") != "" {
		t.Fatal("login must plant no master-token cookie")
	}
	if r := portalListWithLease(p, lc.Value); r.Code != http.StatusOK {
		t.Fatalf("cookie session on the shared-file lease: status=%d want 200", r.Code)
	}
}

// TestEmptyTokenStatusDifferenceIsIntentional is the independent pin of the
// deliberate asymmetry the T50 card names: a CONFIRMED empty dynamic token
// keeps POST /api/auth on its existing "not configured" 400 while every
// protected route answers 401 — and the empty token NEVER turns into an
// unauthenticated pass-through. (The main site passes an empty token; that
// divergence lives on the main surface and is pinned there. Here: the
// portal never runs open.) Also covers non-empty→empty→non-empty.
func TestEmptyTokenStatusDifferenceIsIntentional(t *testing.T) {
	centre := &dynCentre{token: "TOK-A-eeeeeeee0000", loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12393,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})
	var leaseA string
	if rec := portalLogin(t, p, "TOK-A-eeeeeeee0000"); rec.Code != http.StatusOK {
		t.Fatalf("stable non-empty login: status=%d want 200", rec.Code)
	} else if lc := leaseFromRec(t, p, rec); lc == nil {
		t.Fatal("stable login must plant the portal lease")
	} else {
		leaseA = lc.Value
	}

	// non-empty → empty: nothing from the previous state is honoured.
	centre.set("")
	if rec := portalLogin(t, p, "TOK-A-eeeeeeee0000"); rec.Code != http.StatusBadRequest {
		t.Fatalf("/api/auth with empty centre: status=%d want 400", rec.Code)
	} else if !strings.Contains(rec.Body.String(), "auth token not configured") {
		t.Fatalf("/api/auth empty body = %q, want the existing 400 message", rec.Body.String())
	} else if leaseFromRec(t, p, rec) != nil || cookieValue(t, rec, "mw_token") != "" {
		t.Fatal("empty centre must mint no session cookie")
	}
	// The same empty centre answers 401 — NOT 400, NOT a pass — on the
	// protected route, whatever credential is presented: the still-unexpired
	// lease from the previous state, query, bearer, the deliberately empty
	// credential, or none at all (an empty key verifies nothing, §5.F 第 1
	// 条; the legacy mw_token is not even consulted, §2.5 第 4 条).
	if r := portalListWithLease(p, leaseA); r.Code != http.StatusUnauthorized {
		t.Fatalf("protected route, live lease, empty centre: status=%d want 401", r.Code)
	}
	if r := portalList(p, "", "anything", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("protected route, query token, empty centre: status=%d want 401", r.Code)
	}
	if r := portalList(p, "", "", "anything"); r.Code != http.StatusUnauthorized {
		t.Fatalf("protected route, bearer, empty centre: status=%d want 401", r.Code)
	}
	if r := portalList(p, "", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("protected route, no credential, empty centre: status=%d want 401", r.Code)
	}
	// An empty presented token must not match an empty centre either —
	// still 400 (short-circuited before CSRF), never a cookie-minting 200
	// (the pre-T50 empty==empty bypass).
	centre.mu.Lock()
	centreTokenEmpty := centre.token == ""
	centre.mu.Unlock()
	if !centreTokenEmpty {
		t.Fatal("centre should be empty at this point")
	}
	if rec := postNoCSRF(p, `{"token":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("login with empty credential on empty centre: status=%d want 400", rec.Code)
	} else if leaseFromRec(t, p, rec) != nil || cookieValue(t, rec, "mw_token") != "" {
		t.Fatal("empty==empty must never mint a session cookie")
	}
	// CSRF itself is untouched: a valid-token POST without CSRF still 403s.
	centre.set("TOK-B-ffffffff1111")
	if rec := postNoCSRF(p, `{"token":"TOK-B-ffffffff1111"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("valid token without CSRF: status=%d want 403 (CSRF unchanged)", rec.Code)
	}

	// empty → non-empty: the portal recovers without a restart, and the
	// stale pre-rotation credential stays 401 (covered above, re-pinned).
	centre.set("TOK-B-ffffffff1111")
	if rec := portalLogin(t, p, "TOK-A-eeeeeeee0000"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("login stale token after empty→non-empty: status=%d want 401", rec.Code)
	}
	if rec := portalLogin(t, p, "TOK-B-ffffffff1111"); rec.Code != http.StatusOK {
		t.Fatalf("login new token after empty→non-empty: status=%d want 200", rec.Code)
	} else if lc := leaseFromRec(t, p, rec); lc == nil {
		t.Fatal("recovery login must plant a fresh portal lease")
	} else if r := portalListWithLease(p, lc.Value); r.Code != http.StatusOK {
		t.Fatalf("cookie session after recovery: status=%d want 200", r.Code)
	}
}

// TestLoadFailureIs503Never401NorPass pins §5.C.4 第 1 条: a failed refresh
// of the shared token is answered 503 on login AND on the protected route —
// never as an invalid-credential 401, never bypassed with the last
// successfully loaded token — and normal 401/200 classification returns once
// the centre loads successfully again.
func TestLoadFailureIs503Never401NorPass(t *testing.T) {
	centre := &dynCentre{token: "GOOD-TOKEN-9999", loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12394,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})
	var leaseGood string
	if rec := portalLogin(t, p, "GOOD-TOKEN-9999"); rec.Code != http.StatusOK {
		t.Fatalf("baseline login: status=%d want 200", rec.Code)
	} else if lc := leaseFromRec(t, p, rec); lc == nil {
		t.Fatal("baseline login must plant the portal lease")
	} else {
		leaseGood = lc.Value
	}

	centre.setLoadOK(false)
	// The last successfully loaded token must NOT keep the session alive —
	// and every failure answer here is static text carrying neither the
	// centre token (full value or fragment) nor the request body (F2, DoD 8).
	if r := portalListWithLease(p, leaseGood); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("protected route during load failure: status=%d want 503", r.Code)
	} else {
		assertNoTokenLeak(t, r, "GOOD-TOKEN-9999", "route 503 body")
	}
	if r := portalList(p, "", "", ""); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("uncredentialed route during load failure: status=%d want 503 (unknown, not unauthorized)", r.Code)
	} else {
		assertNoTokenLeak(t, r, "GOOD-TOKEN-9999", "uncredentialed 503 body")
	}
	// 503 short-circuits before CSRF — the state, not the client, failed.
	req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(`{"token":"GOOD-TOKEN-9999"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.handleAuth(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("login during load failure: status=%d want 503", rec.Code)
	} else {
		assertNoTokenLeak(t, rec, "GOOD-TOKEN-9999", "login 503 body")
	}
	if leaseFromRec(t, p, rec) != nil || cookieValue(t, rec, "mw_token") != "" {
		t.Fatal("load failure must mint no session cookie")
	}

	// Recovery: full classification is back, and the pre-failure token is
	// judged against the CURRENT centre value only (no last-good caching in
	// the portal: after a rotation that landed behind the failure it is 401).
	centre.setLoadOK(true)
	centre.set("ROTATED-TOKEN-8888")
	if r := portalListWithLease(p, leaseGood); r.Code != http.StatusUnauthorized {
		t.Fatalf("stale lease after recovery: status=%d want 401", r.Code)
	} else {
		assertNoTokenLeak(t, r, "GOOD-TOKEN-9999", "mismatch 401 body (stale)")
		assertNoTokenLeak(t, r, "ROTATED-TOKEN-8888", "mismatch 401 body (current)")
	}
	if rec := portalLogin(t, p, "ROTATED-TOKEN-8888"); rec.Code != http.StatusOK {
		t.Fatalf("login after recovery: status=%d want 200", rec.Code)
	}
}

// TestConfigCarriesNoTokenSnapshotField is T20b's structural pin: no member
// of portal.Config may hold a client token. The bridge is a func, and every
// other member is a plain non-credential value (port, host, paths, identity),
// so a startup snapshot or an explicit -auth copy has nowhere to live and no
// gate can fall back to one. A future field named *Token with a value type
// fails here instead of quietly reintroducing the T50 hazard.
func TestConfigCarriesNoTokenSnapshotField(t *testing.T) {
	rt := reflect.TypeOf(Config{})
	bridges := 0
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !strings.Contains(f.Name, "Token") {
			continue
		}
		if f.Type.Kind() != reflect.Func {
			t.Fatalf("portal.Config exposes a value-typed token field %s (%s): a snapshot source is back", f.Name, f.Type)
		}
		bridges++
	}
	if bridges != 1 {
		t.Fatalf("portal.Config token sources = %d, want exactly the one ClientToken bridge", bridges)
	}
	if _, ok := rt.FieldByName("AuthToken"); ok {
		t.Fatal("portal.AuthToken must be retired (T20b)")
	}
}

// TestNilBridgeFailsClosed documents the un-wired state: a hand-assembled
// Portal without the bridge reports UNKNOWN everywhere — 503, and after
// T20b there is no snapshot field on Config to fall back to at all, so the
// only credential the presented value can ever be checked against is the
// bridge that is missing.
func TestNilBridgeFailsClosed(t *testing.T) {
	p, err := New(Config{
		PortalPort:  12395,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		InstanceID:  fixturePortalID(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if r := portalList(p, "SNAPSHOT-VALUE-7777", "", ""); r.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil-bridge route: status=%d want 503", r.Code)
	} else {
		assertNoTokenLeak(t, r, "SNAPSHOT-VALUE-7777", "nil-bridge route 503 body")
	}
	req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(`{"token":"SNAPSHOT-VALUE-7777"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.handleAuth(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil-bridge login: status=%d want 503", rec.Code)
	} else {
		assertNoTokenLeak(t, rec, "SNAPSHOT-VALUE-7777", "nil-bridge login 503 body")
	}
}

// TestLogoutSemanticsUnchangedAcrossRotation pins T50 禁止 + T51 §5.F 第 6
// 条 / §2.5 第 9 条: logout clears exactly the legacy mw_token AND this
// holder's own portal lease cookie, before and after a rotation — no other
// cookie, no registry, no global revocation.
func TestLogoutSemanticsUnchangedAcrossRotation(t *testing.T) {
	centre := &dynCentre{token: "LOGIN-TOKEN-6666", loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12396,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})
	var loginLease string
	if rec := portalLogin(t, p, "LOGIN-TOKEN-6666"); rec.Code != http.StatusOK {
		t.Fatalf("login: status=%d want 200", rec.Code)
	} else if lc := leaseFromRec(t, p, rec); lc == nil {
		t.Fatal("login must plant the portal lease")
	} else {
		loginLease = lc.Value
	}

	logout := func() *httptest.ResponseRecorder {
		csrfBody, csrfCookie := mintCSRF(t, p)
		req := httptest.NewRequest("POST", "/api/logout", strings.NewReader(`{"csrf_token":"`+csrfBody+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie})
		rec := httptest.NewRecorder()
		p.handleLogout(rec, req)
		return rec
	}

	rec := logout()
	if rec.Code != http.StatusOK {
		t.Fatalf("logout: status=%d want 200", rec.Code)
	}
	if !legacyCleared(rec) {
		t.Fatalf("logout must clear mw_token with MaxAge<=0, cookies=%v", cookieDigest(rec))
	}
	lc := leaseFromRec(t, p, rec)
	if lc == nil || lc.Value != "" || lc.MaxAge > 0 {
		t.Fatalf("logout must clear THIS holder's portal lease with MaxAge<=0, cookies=%v", cookieDigest(rec))
	}
	// Nothing else is touched: no main/dsh cookie of this or any other
	// daemon rides the logout response (§2.5 第 9 条).
	for _, c := range rec.Result().Cookies() {
		if strings.HasPrefix(c.Name, "mw_main_") || strings.HasPrefix(c.Name, "mw_dsh_") {
			t.Fatalf("logout must never clear another subsystem's cookie: %s", c.Name)
		}
	}
	if r := portalListWithLease(p, loginLease); r.Code != http.StatusOK {
		// The lease itself is still cryptographically valid server-side —
		// logout clears THIS browser's cookies, it mints no revocation
		// (stateless lease, §5.F 第 1/6 条; no registry, T50 禁止).
		t.Logf("note: an unrevoked lease stays valid after portal logout (pre-existing stateless semantics): %d", r.Code)
	}

	centre.set("ROTATED-5555")
	if r := portalListWithLease(p, loginLease); r.Code != http.StatusUnauthorized {
		t.Fatalf("old lease after rotation: status=%d want 401", r.Code)
	}
	if rec := logout(); rec.Code != http.StatusOK {
		t.Fatalf("logout after rotation: status=%d want 200", rec.Code)
	} else if !legacyCleared(rec) {
		t.Fatalf("logout after rotation still clears mw_token, cookies=%v", cookieDigest(rec))
	}
}

// TestPortalConcurrentBridgeReadsRaceClean runs the gate concurrently with
// centre rotation so -race can see the bridge contract holds under the
// centre mutex (the same lock discipline app.dshClientTokenSource relies on).
func TestPortalConcurrentBridgeReadsRaceClean(t *testing.T) {
	centre := &dynCentre{token: "RACE-0", loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12397,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				r := portalList(p, "", "RACE-"+byteToString(byte('0'+i%10)), "")
				if code := r.Code; code != http.StatusOK && code != http.StatusUnauthorized {
					t.Errorf("concurrent route verdict=%d want 200/401", code)
					return
				}
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			centre.set("RACE-1")
			centre.set("RACE-0")
		}
	}()
	wg.Wait()
}

func byteToString(b byte) string { return string([]byte{b}) }

// TestPortalStartupBannerCarriesNoToken pins PLAN §4.2.1 owner 裁定 and
// §2.2 DoD 8 on the holder banner: the remote access token value — full
// value and prefix/suffix fragments — never appears in the banner output,
// and NO printf in portal.go may reference a token source again. The value
// now reaches the Portal only through the ClientToken bridge (T20b removed
// the snapshot field that used to be printed verbatim pre-T50).
func TestPortalStartupBannerCarriesNoToken(t *testing.T) {
	const secret = "BANNER-SECRET-a1b2c3d4"
	p := newTestPortal(Config{
		PortalPort:  12398,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: (&dynCentre{token: secret, loadOK: true}).source(),
	})

	var buf bytes.Buffer
	origOut := log.Writer()
	origFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() { log.SetOutput(origOut); log.SetFlags(origFlags) }()

	p.logAccessBanner()
	out := buf.String()
	if !strings.Contains(out, "[portal]") {
		t.Fatalf("banner lost the [portal] prefix: %q", out)
	}
	if !strings.Contains(out, "Portal dashboard at: http://0.0.0.0:12398/") {
		t.Fatalf("banner lost the dashboard URL line: %q", out)
	}
	// DoD 8: no full value, no prefix, no suffix, no middle fragment.
	for _, frag := range []string{
		secret,
		secret[:8],
		secret[len(secret)-8:],
		secret[4:16],
	} {
		if strings.Contains(out, frag) {
			t.Fatalf("banner leaked token fragment %q: %q", frag, out)
		}
	}

	// Structural guarantee: no printf/Println anywhere in the production
	// source still references a token source (bridge field or any future
	// snapshot field). Scanning the WHOLE file, not just the banner, so a
	// future re-print fails here (§2.2 DoD 8). The pattern is deliberately
	// "Token"-shaped rather than one fixed field name, so it survives T20b's
	// removal of the snapshot field and still fails if any token value is
	// ever printed again.
	src, err := os.ReadFile(filepath.Join(".", "portal.go"))
	if err != nil {
		t.Fatalf("read portal.go: %v", err)
	}
	printTokenRef := regexp.MustCompile(`(Printf|Println|Print)\([^\n]*[A-Za-z_]Token`)
	if loc := printTokenRef.FindIndex(src); loc != nil {
		line := 1 + bytes.Count(src[:loc[0]], []byte("\n"))
		t.Fatalf("portal.go:%d prints a token source again: %s", line, bytes.TrimRight(src[loc[0]:loc[1]], "\n"))
	}
}

// TestValidCSRFCookieWrongOrMissingBodyTokenIs403 pins T50 review F3 with
// ZERO change to the CSRF production block: a legitimately minted mw_csrf
// cookie does NOT rescue a body whose csrf_token is wrong or absent — both
// answer the pre-existing 403 and mint no mw_token session cookie, even
// though the auth token in the body is the current centre value.
func TestValidCSRFCookieWrongOrMissingBodyTokenIs403(t *testing.T) {
	const secret = "CSRF-BOUND-4321"
	centre := &dynCentre{token: secret, loadOK: true}
	p := newTestPortal(Config{
		PortalPort:  12399,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: centre.source(),
	})

	// Legit mw_csrf cookie, WRONG csrf_token in the body → 403.
	csrfBody, csrfCookie := mintCSRF(t, p)
	wrong := httptest.NewRequest("POST", "/api/auth", strings.NewReader(
		`{"token":"`+secret+`","csrf_token":"WRONG-`+csrfBody[:8]+`"}`))
	wrong.Header.Set("Content-Type", "application/json")
	wrong.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie})
	rec := httptest.NewRecorder()
	p.handleAuth(rec, wrong)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong body csrf: status=%d want 403", rec.Code)
	}
	assertNoTokenLeak(t, rec, secret, "csrf 403 body")
	if leaseFromRec(t, p, rec) != nil || cookieValue(t, rec, "mw_token") != "" {
		t.Fatal("csrf 403 must mint no session cookie")
	}

	// Legit mw_csrf cookie, csrf_token ABSENT from the body → 403.
	time.Sleep(1050 * time.Millisecond) // honour the 1/s mint cadence for the next pair
	csrfBody2, csrfCookie2 := mintCSRF(t, p)
	_ = csrfBody2
	missing := httptest.NewRequest("POST", "/api/auth", strings.NewReader(`{"token":"`+secret+`"}`))
	missing.Header.Set("Content-Type", "application/json")
	missing.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookie2})
	rec2 := httptest.NewRecorder()
	p.handleAuth(rec2, missing)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("missing body csrf: status=%d want 403", rec2.Code)
	}
	assertNoTokenLeak(t, rec2, secret, "csrf-missing 403 body")
	if leaseFromRec(t, p, rec2) != nil || cookieValue(t, rec2, "mw_token") != "" {
		t.Fatal("csrf-missing 403 must mint no session cookie")
	}
}

// TestRefreshCookieNeverRereadsBridge pins T50 review F4 on the T51 sliding
// path: one authenticated cookie-session request reads the bridge EXACTLY
// ONCE (at checkAuthStatus); the lease it replants is minted from the
// credential that request VERIFIED and must not re-read the bridge. The
// bridge flips OLD→NEW after its second answer, so a re-read during the
// refresh would visibly plant a NEW-signed lease — the planted lease verifies
// under OLD and fails under NEW.
func TestRefreshCookieNeverRereadsBridge(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	bridge := func() (string, uint64, bool) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls <= 2 {
			return "OLD-REFRESH-aaaaaaaa", 1, true
		}
		return "NEW-REFRESH-bbbbbbbb", 2, true
	}
	p := newTestPortal(Config{
		PortalPort:  12400,
		Host:        "localhost",
		RegistryDir: t.TempDir(),
		ClientToken: bridge,
	})

	rec := portalLogin(t, p, "OLD-REFRESH-aaaaaaaa")
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status=%d want 200", rec.Code)
	}
	lc := leaseFromRec(t, p, rec)
	if lc == nil {
		t.Fatal("login must plant the portal lease")
	}

	rec = portalListWithLease(p, lc.Value)
	if rec.Code != http.StatusOK {
		t.Fatalf("verified request: status=%d want 200", rec.Code)
	}
	mu.Lock()
	gotCalls := calls
	mu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("login+verified request read the bridge %d times, want exactly 2 (refresh must not reread)", gotCalls)
	}
	slid := leaseFromRec(t, p, rec)
	if slid == nil {
		t.Fatal("a cookie-authenticated request must replant the sliding lease")
	}
	if _, err := authn.VerifyLease("OLD-REFRESH-aaaaaaaa", slid.Value, authn.PurposePortal, p.instanceID, nil); err != nil {
		t.Fatalf("refreshed lease must verify under the VERIFIED OLD token: %v", err)
	}
	if _, err := authn.VerifyLease("NEW-REFRESH-bbbbbbbb", slid.Value, authn.PurposePortal, p.instanceID, nil); err == nil {
		t.Fatal("refreshed lease must NOT be minted from the bridge's next value")
	}

	// The very next request now reads NEW: the OLD-signed lease is 401 and
	// the rejected request plants nothing.
	rec2 := portalListWithLease(p, lc.Value)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("OLD lease after bridge flipped to NEW: status=%d want 401", rec2.Code)
	}
	if leaseFromRec(t, p, rec2) != nil || cookieValue(t, rec2, "mw_token") != "" {
		t.Fatal("rejected request must plant no session cookie")
	}
}

// TestDashboardSlicesDistinguish503From401 is the F1 directed regression on
// the REAL served source (PLAN §5.D.6 shape — slice the shipped JS, do not
// re-implement a parallel state machine): fetchList must branch on 503
// BEFORE r.json() and reuse the page's existing unreachable wording without
// latching the login form, and login must keep 'Invalid token' for 401
// while routing 503 to the same existing unreachable wording.
func TestDashboardSlicesDistinguish503From401(t *testing.T) {
	src, err := os.ReadFile("dashboard.html")
	if err != nil {
		t.Fatalf("read dashboard.html: %v", err)
	}
	s := string(src)

	flStart := strings.Index(s, "function fetchList()")
	if flStart < 0 {
		t.Fatal("fetchList not found in served source")
	}
	fl := s[flStart : flStart+strings.Index(s[flStart:], "\n\t\t}")+3]
	i503 := strings.Index(fl, "r.status === 503")
	iJSON := strings.Index(fl, "r.json()")
	if i503 < 0 || iJSON < 0 || i503 > iJSON {
		t.Fatalf("fetchList must branch on 503 before r.json(): 503@%d json@%d", i503, iJSON)
	}
	if !strings.Contains(fl, "'Could not reach the server. Try again.'") {
		t.Fatal("fetchList 503 branch must reuse the existing unreachable wording")
	}
	// The 503 branch must NOT latch the login form (that stays 401-only):
	// it only REMOVES the form's visibility.
	branch := fl[i503:]
	if !strings.Contains(branch, "token-form').classList.remove('visible')") ||
		strings.Contains(branch, "token-form').classList.add('visible')") {
		t.Fatalf("fetchList 503 branch must not show the login form: %q", branch)
	}

	lgStart := strings.Index(s, "function login()")
	if lgStart < 0 {
		t.Fatal("login not found in served source")
	}
	lg := s[lgStart : lgStart+strings.Index(s[lgStart:], "\n\t\t}")+3]
	if !strings.Contains(lg, "r.status === 503 ? 'Could not reach the server. Try again.' : 'Invalid token. Try again.'") {
		t.Fatalf("login must split 503 from 401 with the existing wordings, slice=%q", lg)
	}
}
