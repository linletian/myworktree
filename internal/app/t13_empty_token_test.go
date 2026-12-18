package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"myworktree/internal/authn"
)

// t13_empty_token_test.go — T13: the per-process EMPTY token and read-failure
// semantics wired into every main-site gate (PLAN §2.2 空 token 矩阵 /
// 读失败 / loopback / 各入口 400/401/503).
//
// Matrix pinned here for the MAIN site:
//
//	remote API client, loaded EMPTY master   → 401 "unauthorized", never 200
//	remote browser,   loaded EMPTY master    → 302 /login (+next off-root)
//	any credential presented, EMPTY master   → still 401/302, never a mint
//	loopback,         EMPTY master           → 200 (trust model unchanged)
//	POST /login,      EMPTY master           → 400 "auth token not configured on server"
//	                                            for ANY form token, cookie-free
//	POST /login,      read failure           → 503 (existing split)
//	POST /login,      non-empty wrong token  → 401 "unauthorized"
//	POST /login,      correct token          → 302 + per-daemon main lease
//	EMPTY master, 20+ requests               → still 401/302, NEVER 429: an
//	                                            empty token is configuration,
//	                                            not a failed credential
//	EMPTY + NON-EMPTY daemons side by side   → fully independent gates
//
// dsh (TestProxyTokenGateEmptyTokenKeepsRemoteClosed,
// TestProxyTokenGateLoadFailureAnswersNewSessions503 in internal/instance/
// dsh_web) and Portal (TestPortalEmptyTokenStatusDifferenceIsIntentional,
// TestLoadFailureIs503Never401NorPass in internal/portal) already pin their
// own empty 401 / 400 / 503 rows with the production code unchanged; the
// VALIDATION evidence runs those packages in the same pass.
//
// Every token here is synthetic and never printed; failures report lengths
// and fixed texts only (§2.2 第 8 条).

// t13RemoteBrowser is remoteRequest() retyped as a browser navigation:
// Accept text/html makes isAPIClient false, so the re-login shape is 302.
func t13RemoteBrowser(target string) *http.Request {
	req := remoteRequest(http.MethodGet, target, "")
	req.Header.Set("Accept", "text/html")
	return req
}

// TestT13EmptyTokenRemoteGateMatrix pins the withAuth empty-token row end to
// end: API 401, browser 302 with the preserved redirect shape, nothing
// minted, nothing served, nothing bound, and the loopback bypass untouched.
func TestT13EmptyTokenRemoteGateMatrix(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	rotateProcessToken(t, srv.DaemonInstanceID(), "") // successful EMPTY load
	srv.daemonID = t16Audience

	served := map[string]int{}
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served[r.URL.Path]++
		w.WriteHeader(http.StatusOK)
	}))

	// Remote API client, no credential: 401, not the old pass-through 200.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/api/worktrees", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty-token remote API = %d, want 401 (§2.2: no uncredentialed 200 any more)", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != "unauthorized" {
		t.Fatalf("401 body = %q, want the pinned %q", body, "unauthorized")
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("the empty-token gate must mint no lease, got %d cookies", len(cookies))
	}

	// Browser navigation to the ROOT: 302 /login, no next parameter.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, t13RemoteBrowser("/"))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login" {
		t.Fatalf("empty-token browser GET / = %d %q, want 302 /login", rec.Code, rec.Header().Get("Location"))
	}
	// Browser navigation to a DEEP path: the existing next-carrying shape.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, t13RemoteBrowser("/worktrees/wt-1"))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/login?next=%2Fworktrees%2Fwt-1" {
		t.Fatalf("empty-token browser GET /worktrees/wt-1 = %d %q, want 302 /login?next=…", rec.Code, rec.Header().Get("Location"))
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("the empty-token redirect must mint no lease, got %d cookies", len(cookies))
	}

	// Presenting ANY credential under an EMPTY master changes nothing: the
	// empty master verifies nothing, so this stays a rejection — and it is a
	// rejection of a CONFIGURATION state, not of the presented credential.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/api/worktrees", authTokBravo))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("credential under EMPTY master = %d, want 401", rec.Code)
	}

	// Nothing above reached the handler or the ledger: no bind, no serve.
	for _, gated := range []string{"/api/worktrees", "/", "/worktrees/wt-1"} {
		if served[gated] != 0 {
			t.Fatalf("an empty-token rejection must never serve %s, served=%d", gated, served[gated])
		}
	}
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("an empty-token rejection must bind nothing, live=%d", live)
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 0 {
		t.Fatalf("the ledger must stay empty, registered=%d", st.Registered)
	}

	// /login and /api/csrf-token stay reachable in this state (the login page
	// is how an operator reaches the 400/302 flow).
	for _, target := range []string{"/login", "/api/csrf-token"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, t13RemoteBrowser(target))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s must stay open under an empty master, got %d", target, rec.Code)
		}
	}

	// loopback bypass completely unchanged, even with an EMPTY token.
	lb := httptest.NewRequest(http.MethodGet, "/api/worktrees", nil)
	lb.RemoteAddr = "127.0.0.1:12345"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, lb)
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback under an empty token = %d, want 200 (existing trust model, no new gate)", rec.Code)
	}
	// Only the two always-open passthroughs and the loopback request may have
	// reached the handler; every gated remote path stayed at zero.
	if served["/api/worktrees"] != 1 || served["/login"] != 1 || served["/api/csrf-token"] != 1 || served["/"] != 0 || served["/worktrees/wt-1"] != 0 {
		t.Fatalf("serve accounting: %v, want only the loopback and the two open passthroughs", served)
	}
}

// TestT13LoginPostEmptyTokenMatrix pins POST /login across the whole §2.2
// row set: EMPTY master answers 400 with the fixed token-free text for BOTH
// an empty and a non-empty form token (never 200, never 302, never a lease);
// a read failure stays 503; a non-empty master keeps 401 for a wrong token
// and 302 + main lease for the right one.
func TestT13LoginPostEmptyTokenMatrix(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	// The per-process token file keeps the fixture's VALID daemon id even when
	// the cookie audience below is overridden to t16Audience (the same
	// rotate-then-override order the T16 tests use), so rotations address it
	// through origID.
	origID := srv.DaemonInstanceID()
	rotateProcessToken(t, origID, "")
	srv.daemonID = t16Audience

	// EMPTY master + EMPTY form token → 400, fixed text, cookie-free.
	rec := httptest.NewRecorder()
	srv.handleLogin(rec, loginPost(""))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /login (empty form, empty master) = %d, want 400", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != "auth token not configured on server" {
		t.Fatalf("400 body = %q, want the fixed token-free text (same wording as the Portal's /api/auth)", body)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("an empty-master login must mint nothing, got %d cookies", len(cookies))
	}

	// EMPTY master + NON-EMPTY form token → the same 400, never the old 401:
	// no token can log in under a token-free master.
	rec = httptest.NewRecorder()
	srv.handleLogin(rec, loginPost(authTokBravo))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /login (non-empty form, empty master) = %d, want 400", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, authTokBravo) {
		t.Fatal("the 400 body must never echo the presented token")
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("the empty-master rejection must mint nothing, got %d cookies", len(cookies))
	}

	// GET /login under an EMPTY master still serves the form (200): the page
	// is unaffected; only the POST classification changed.
	getReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	getReq.RemoteAddr = "192.168.1.5:12345"
	rec = httptest.NewRecorder()
	srv.handleLogin(rec, getReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="/login"`) {
		t.Fatalf("GET /login under an empty master = %d, want the form (200)", rec.Code)
	}

	// Read failure stays 503 — unknown ≠ invalid ≠ unconfigured.
	srv.authLoader = func() (string, error) { return "", errAuthLoaderInjected }
	rec = httptest.NewRecorder()
	srv.handleLogin(rec, loginPost(authTokBravo))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /login on a read failure = %d, want 503", rec.Code)
	}

	// Back to a NON-empty master: the pre-existing rows are untouched —
	// wrong token 401, right token 302 + minted main lease.
	rotateProcessToken(t, origID, authTokAlpha)
	srv.authLoader = authn.ProcessConfigLoader(origID) // restore the production loader

	rec = httptest.NewRecorder()
	srv.handleLogin(rec, loginPost(authTokBravo))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token under a non-empty master = %d, want 401", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.handleLogin(rec, loginPost(authTokAlpha))
	if rec.Code != http.StatusFound {
		t.Fatalf("correct token = %d, want 302", rec.Code)
	}
	c := t16Cookie(t, rec, t16LeaseName(t16Audience))
	if c == nil || !strings.HasPrefix(c.Value, "v1.main."+t16Audience+".") {
		t.Fatal("the correct token must mint the per-daemon main lease (names only on failure)")
	}

	// And the gate then serves that token remotely while the EMPTY state did
	// not — the empty → non-empty transition restores the main gate.
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/api/worktrees", authTokAlpha))
	if rec.Code != http.StatusOK {
		t.Fatalf("gate after the empty → non-empty transition = %d, want 200", rec.Code)
	}
}

// TestT13EmptyTokenNeverCountsTowardFailureLimiter proves the §2.2 rule that
// an EMPTY token is a configuration state, not a failed credential: 25
// consecutive rejections from one IP — over the 20-per-window limit — still
// answer 401/302 and NEVER 429, and they leave the IP's limiter window
// completely untouched. The non-empty mismatch → 429 path stays pinned by
// the limiter subtest in TestWithAuthGatesThroughCentre (production reject()
// still calls allowAuthAttempt there).
func TestT13EmptyTokenNeverCountsTowardFailureLimiter(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	rotateProcessToken(t, srv.DaemonInstanceID(), "")

	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("an empty-token request must never be served")
		w.WriteHeader(http.StatusOK)
	}))

	const probes = authFailLimit + 5 // one full limiter window plus five
	for i := 0; i < probes; i++ {
		rec := httptest.NewRecorder()
		if i%2 == 0 {
			h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/api/worktrees", ""))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("probe %d (API) = %d, want 401 — never 429 under an EMPTY token", i, rec.Code)
			}
		} else {
			h.ServeHTTP(rec, t13RemoteBrowser("/worktrees"))
			if rec.Code != http.StatusFound {
				t.Fatalf("probe %d (browser) = %d, want 302 — never 429 under an EMPTY token", i, rec.Code)
			}
		}
	}

	// The same IP's limiter budget must be exactly as full as before the
	// probes: consuming it directly still takes authFailLimit allowed calls
	// before the first refusal. (clientIP of the probe requests.)
	ip := "192.168.1.5"
	for i := 1; i <= authFailLimit; i++ {
		if !srv.allowAuthAttempt(ip) {
			t.Fatalf("limiter slot %d must still be available after %d empty-token rejections", i, probes)
		}
	}
	if srv.allowAuthAttempt(ip) {
		t.Fatal("the limiter must still trip once the budget is genuinely spent")
	}
}

// TestT13EmptyTokenAndNonEmptyServersIndependent is the A/B half of §2.2:
// daemon A running EMPTY and daemon B running a non-empty token live side by
// side on separate per-process files; neither gate reads the other's state —
// A fails closed for every credential including B's token, B authenticates
// its own token and fails closed for no-credential, and flipping A's file
// cannot move B's verdict (no cross-process token authority, §3 第 3 条).
func TestT13EmptyTokenAndNonEmptyServersIndependent(t *testing.T) {
	a := newAuthLifecycleServer(t)
	b := newAuthLifecycleServer(t)
	rotateProcessToken(t, a.DaemonInstanceID(), "")
	rotateProcessToken(t, b.DaemonInstanceID(), authTokCharlie)

	serve := func(srv *Server, req *http.Request) int {
		rec := httptest.NewRecorder()
		srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rec, req)
		return rec.Code
	}

	if got := serve(a, remoteRequest(http.MethodGet, "/api/worktrees", authTokCharlie)); got != http.StatusUnauthorized {
		t.Fatalf("A(empty) with B's token = %d, want 401 (tokens are per-process, §2.2 其他 daemon 列)", got)
	}
	if got := serve(a, remoteRequest(http.MethodGet, "/api/worktrees", "")); got != http.StatusUnauthorized {
		t.Fatalf("A(empty) uncredentialed = %d, want 401", got)
	}
	if got := serve(b, remoteRequest(http.MethodGet, "/api/worktrees", authTokCharlie)); got != http.StatusOK {
		t.Fatalf("B(non-empty) with its own token = %d, want 200 (A's empty state must not lock B out)", got)
	}
	if got := serve(b, remoteRequest(http.MethodGet, "/api/worktrees", "")); got != http.StatusUnauthorized {
		t.Fatalf("B(non-empty) uncredentialed = %d, want 401 (existing mismatch path unchanged)", got)
	}

	// A later rotation on A leaves B's file, token and verdict alone (§2.2:
	// the bump and fail-closed never cross process boundaries).
	rotateProcessToken(t, a.DaemonInstanceID(), authTokBravo)
	if got := serve(a, remoteRequest(http.MethodGet, "/api/worktrees", authTokBravo)); got != http.StatusOK {
		t.Fatalf("A after set-auth = %d, want 200 (empty → non-empty restores A's own gate)", got)
	}
	if got := serve(b, remoteRequest(http.MethodGet, "/api/worktrees", authTokCharlie)); got != http.StatusOK {
		t.Fatalf("B after A's rotation = %d, want 200 (B's token/gen/Cookie domain unchanged)", got)
	}
	if got := serve(b, remoteRequest(http.MethodGet, "/api/worktrees", authTokBravo)); got != http.StatusUnauthorized {
		t.Fatalf("B with A's new token = %d, want 401 (no cross-daemon credential authority)", got)
	}
}
