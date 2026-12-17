package app

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/config"
	"myworktree/internal/store"
)

// auth_lifecycle_test.go — T13: the main-site gate, POST /login and the
// non-loopback startup check are served by the unified authentication centre,
// and Start/Shutdown own its single poller (PLAN §2.1, §4.2 第 4/7 条, §5.A 第
// 6/7 条, §5.B 第 1/2/7 条).
//
// Every token below is a synthetic test value and is NEVER printed, not even
// on a mismatch (§2.2 第 8 条): assertToken reports lengths only. Scoped claim
// (rework M5 + T12a): in THIS file every token file a test touches lives
// under a t.TempDir()/TestMain temp root — the process-auth store AND the
// legacy config path seam — so nothing here reads or writes the real
// ~/.config/myworktree (AGENTS.md §8). Tests that inject a loader never
// touch any file at all.
// T12a: this file's client-token tests run on the per-process token store
// (TestMain's temp root + rotateProcessToken), NOT on the legacy global
// auth.json; remaining config.SetPathForTest uses in this package belong to
// the global-config (LogBufferBytes) surfaces that still legitimately exist.
// Nothing here claims the same for tests in other files of this package.

// Synthetic, distinct and deliberately different in length, so the token-free
// mismatch report (lengths only) is still diagnostic.
const (
	authTokAlpha   = "alpha-token-aaaaaaaa"       // len 20
	authTokBravo   = "bravo-token-bbbbbbbbb"      // len 21
	authTokFlag    = "flag-token-ccccccccccccc"   // len 23
	authTokCharlie = "charlie-token-dddddddddddd" // len 26
)

// errAuthLoaderInjected names the injected load failure. It carries no token,
// no path and no fragment of either.
var errAuthLoaderInjected = errors.New("injected auth loader failure")

// assertToken fails with lengths only — never with a token value.
func assertToken(t *testing.T, got, want, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: token mismatch (len got=%d want=%d); values are never printed", what, len(got), len(want))
	}
}

// writeAuthToken writes a raw auth.json-shaped file at path ("" = a
// successfully loaded EMPTY token) without ever echoing the token. Tests use
// it on per-process token paths for the rotate/corrupt shapes; rotation of a
// healthy file normally goes through rotateProcessToken (production atomicity).'

func writeAuthToken(t *testing.T, path, token string) {
	t.Helper()
	body := `{"auth_token":""}`
	if token != "" {
		body = `{"auth_token":"` + token + `"}`
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write auth.json: %v", err)
	}
}

// newAuthLifecycleServer builds the package's isolated test server with the
// exact authentication fields New() assigns (centre + per-process loader for
// a fresh valid daemonID + 1s), so the production accessors are exercised
// without touching the real user data dir; the process-auth base is TestMain's
// temp root, so each fixture owns its own token file. The injecting tests then
// replace authLoader or rotate the per-process file.
func newAuthLifecycleServer(t *testing.T) *Server {
	t.Helper()
	srv, _ := newIsolatedTestServer(t, store.State{})
	id, err := newDaemonInstanceID()
	if err != nil {
		t.Fatalf("mint fixture daemon id: %v", err)
	}
	srv.daemonID = id
	srv.authRev = authn.New()
	srv.authLoader = authn.ProcessConfigLoader(id)
	srv.authPollInterval = authn.DefaultPollInterval
	return srv
}

// remoteRequest builds a non-loopback same-origin request; Accept json makes
// the mismatch path answer 401 instead of a browser redirect.
func remoteRequest(method, target, token string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	req.RemoteAddr = "192.168.1.5:12345"
	req.Host = "192.168.1.5:8080"
	req.Header.Set("Origin", "http://192.168.1.5:8080")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func loginPost(token string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(url.Values{"token": {token}, "next": {"/worktrees"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "192.168.1.5:12345"
	req.Host = "192.168.1.5:8080"
	return req
}

// TestNewEstablishesCentreBaselineAndClientToken proves §5.B 第 1 条 + T12a
// §6.B 第 2 条 through the production constructor: New() initializes THIS
// process's token file (explicit ClientAuthToken verbatim here), creates the
// centre and performs ONE initial Refresh through the per-process loader,
// establishing the baseline and the initial client token — and no startup
// config field other than the client token pair feeds that decision.
func TestNewEstablishesCentreBaselineAndClientToken(t *testing.T) {
	out := &lockedLogBuffer{}

	srv, err := New(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: authTokFlag, ClientAuthTokenSet: true}, log.New(out, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	snap := srv.AuthnCenter().Snapshot()
	if !snap.BaselineSet || !snap.LastLoadOK {
		t.Fatalf("New() must leave a baselined, healthy authority: baseline=%v lastOK=%v", snap.BaselineSet, snap.LastLoadOK)
	}
	assertToken(t, snap.Token, authTokFlag, "centre baseline token comes from the per-process file New() just wrote")
	tok, ok := srv.authClientToken()
	if !ok {
		t.Fatal("the initial client token must be available after New()")
	}
	assertToken(t, tok, authTokFlag, "initial client token is the per-process file value")
	if strings.Contains(out.String(), "[authn] initial token load failed") {
		t.Fatal("a healthy initial load must not log the failure line")
	}
	if strings.Contains(out.String(), authTokFlag) {
		t.Fatal("no token, fragment or path may reach the log")
	}
	// The opencode upstream credential is INDEPENDENT: no explicit
	// --opencode-auth means a fresh in-memory random value, never the client
	// token (§2.3 第 1 条, §6.B 第 5 条).
	if srv.opencodeAuthToken == authTokFlag || srv.opencodeAuthToken == "" {
		t.Fatal("the opencode upstream credential must be independent from the client token")
	}
}

// TestNewFailsTokenFreeWhenStoreUnusable is the T12a failure side: when the
// per-process store itself cannot be written (the auth directory is shadowed
// by a regular file here), New() refuses startup with a STATIC error — no
// token, no path, no account name — and no half-built Server escapes.
func TestNewFailsTokenFreeWhenStoreUnusable(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "myworktree"), 0o700); err != nil {
		t.Fatalf("seed base: %v", err)
	}
	blocker := filepath.Join(base, "myworktree", "auth")
	if err := os.WriteFile(blocker, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatalf("shadow the auth dir: %v", err)
	}
	restore := config.SetProcessAuthConfigDirForTest(func() (string, error) { return base, nil })
	t.Cleanup(restore)

	out := &lockedLogBuffer{}
	srv, err := New(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: authTokFlag, ClientAuthTokenSet: true}, log.New(out, "", 0))
	if err == nil {
		srv.Shutdown()
		t.Fatal("New() must refuse startup when its own token store cannot be written")
	}
	if srv != nil {
		t.Fatal("a refused New() must not hand back a Server")
	}
	if !strings.Contains(err.Error(), "per-process auth token initialization failed") {
		t.Fatalf("New() error must be the static initialization failure, got: %v", err)
	}
	if strings.Contains(err.Error(), base) || strings.Contains(err.Error(), blocker) || strings.Contains(err.Error(), authTokFlag) {
		t.Fatalf("the New() error must carry neither a path nor a token; err=%q", err.Error())
	}
}

// TestLoginPostSplitsConfigError503FromBadToken401 pins the one explicit status
// change of this task (§4.2 第 4 条): a centre/config load failure is 503, a
// wrong token keeps the pinned 401 body, and the success path is untouched.
func TestLoginPostSplitsConfigError503FromBadToken401(t *testing.T) {
	t.Run("centre load failure is 503", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		srv.authLoader = func() (string, error) { return "", errAuthLoaderInjected }

		rec := httptest.NewRecorder()
		srv.handleLogin(rec, loginPost(authTokAlpha))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("POST /login on a load failure = %d, want 503 (explicit change from 401)", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "auth config unavailable" {
			t.Fatalf("503 body = %q, want the fixed text (no token, no cause detail)", body)
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("a failed load must not mint a session cookie, got %d", len(cookies))
		}
	})

	t.Run("bad token stays 401", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)

		rec := httptest.NewRecorder()
		srv.handleLogin(rec, loginPost("wrong-"+authTokBravo))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST /login with a bad token = %d, want 401", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "unauthorized" {
			t.Fatalf("401 body = %q, want the pinned %q", body, "unauthorized")
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("a rejected login must not set cookies, got %d", len(cookies))
		}
	})

	t.Run("good token still 302 with lease cookie", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
		srv.daemonID = t16Audience

		rec := httptest.NewRecorder()
		srv.handleLogin(rec, loginPost(authTokAlpha))
		if rec.Code != http.StatusFound {
			t.Fatalf("POST /login with the file token = %d, want 302", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/worktrees" {
			t.Fatalf("redirect target = %q, want /worktrees", loc)
		}
		// T16 §5.F 第 2 条: the successful login mints the per-daemon main
		// lease and clears the legacy mw_token — the master token itself is
		// never in a cookie again (§2.5 第 3 条).
		var minted string
		var legacyCleared bool
		for _, c := range rec.Result().Cookies() {
			switch c.Name {
			case "mw_main_" + t16Audience + "_lease":
				minted = c.Value
			case "mw_token":
				legacyCleared = c.Value == "" && c.MaxAge <= 0
			default:
				t.Fatalf("unexpected cookie %q on a successful login", c.Name)
			}
		}
		if minted == "" || !strings.HasPrefix(minted, "v1.main."+t16Audience+".") {
			t.Fatal("successful login must mint a v1 main lease for this audience")
		}
		if !legacyCleared {
			t.Fatal("a successful login must clear the legacy mw_token cookie")
		}
	})

	t.Run("empty token file answers 400 for any form token", func(t *testing.T) {
		// #139 §2.2 (T13): the old 401-on-empty-master is REPLACED by a 400
		// "auth token not configured on server" — empty master is a config
		// state, and NO form token (the flag value here, or an empty one) can
		// log in under it. Intent preserved: the flag never overrides the file.
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), "")
		srv.cfg.OpencodeAuthToken = authTokFlag

		rec := httptest.NewRecorder()
		srv.handleLogin(rec, loginPost(authTokFlag))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /login with the FLAG token while the per-process file is EMPTY = %d, want 400 (§2.2: token-free master is a configuration state)", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "auth token not configured on server" {
			t.Fatalf("400 body = %q, want the fixed token-free text", body)
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("an empty-master login must mint nothing, got %d cookies", len(cookies))
		}
		// An EMPTY form token under an EMPTY master: same 400, never 302/200.
		rec = httptest.NewRecorder()
		srv.handleLogin(rec, loginPost(""))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("POST /login with an EMPTY form token under an EMPTY master = %d, want 400", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "auth token not configured on server" {
			t.Fatalf("empty-form 400 body = %q, want the fixed token-free text", body)
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("the empty-form rejection must mint nothing, got %d cookies", len(cookies))
		}
	})
}

// TestWithAuthGatesThroughCentre pins that withAuth's decision comes from the
// centre and that every preserved behaviour is intact: 503 on unknown, empty
// token fail-closes remote requests (#139 §2.2, T13), mismatch keeps 401/302,
// loopback and same-origin bypass run before any refresh.
func TestWithAuthGatesThroughCentre(t *testing.T) {
	newHandler := func(t *testing.T, loader authn.Loader) (*Server, http.Handler) {
		t.Helper()
		srv := newAuthLifecycleServer(t)
		if loader != nil {
			srv.authLoader = loader
		}
		return srv, srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
	}

	t.Run("read failure is 503", func(t *testing.T) {
		_, h := newHandler(t, func() (string, error) { return "", errAuthLoaderInjected })
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokAlpha))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("withAuth on an unknown token = %d, want 503 (§2.1 读取失败行)", rec.Code)
		}
		if strings.Contains(rec.Body.String(), errAuthLoaderInjected.Error()) {
			t.Fatal("the injected cause must not reach the response body")
		}
	})

	t.Run("empty token fails remote requests closed", func(t *testing.T) {
		// #139 §2.2 (T13): the old "empty token passes" 200 is EXPLICITLY
		// reversed — a successfully loaded EMPTY token is a configuration
		// state that verifies nothing, so an uncredentialed remote API client
		// now gets 401, never 200 and never a mint.
		_, h := newHandler(t, func() (string, error) { return "", nil })
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", ""))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("a successfully loaded EMPTY token = %d, want 401 for an API client (§2.2: no more uncredentialed 200)", rec.Code)
		}
		if body := strings.TrimSpace(rec.Body.String()); body != "unauthorized" {
			t.Fatalf("401 body = %q, want the pinned %q", body, "unauthorized")
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("the empty-token rejection must mint nothing, got %d cookies", len(cookies))
		}
		// Browsers take the SAME re-login shape as a mismatch: 302 with next.
		browserReq := remoteRequest(http.MethodGet, "/worktrees/wt-1", "")
		browserReq.Header.Set("Accept", "text/html")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, browserReq)
		if rec.Code != http.StatusFound {
			t.Fatalf("empty-token browser request = %d, want 302", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/login?next=%2Fworktrees%2Fwt-1" {
			t.Fatalf("empty-token redirect = %q, want the next-carrying login redirect", loc)
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("the empty-token redirect must mint nothing, got %d cookies", len(cookies))
		}
		// A presented credential changes nothing in this state: still 401.
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokBravo))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("any credential under an EMPTY master = %d, want 401", rec.Code)
		}
	})

	t.Run("mismatch is 401 for api clients", func(t *testing.T) {
		_, h := newHandler(t, func() (string, error) { return authTokAlpha, nil })
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokBravo))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("token mismatch = %d, want 401", rec.Code)
		}
	})

	t.Run("mismatch redirects browsers with next", func(t *testing.T) {
		_, h := newHandler(t, func() (string, error) { return authTokAlpha, nil })
		req := remoteRequest(http.MethodGet, "/worktrees/wt-1", authTokBravo)
		req.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("browser mismatch = %d, want 302", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/login?next=%2Fworktrees%2Fwt-1" {
			t.Fatalf("browser mismatch redirect = %q, want the next-carrying login redirect", loc)
		}
	})

	t.Run("centre token passes", func(t *testing.T) {
		_, h := newHandler(t, func() (string, error) { return authTokAlpha, nil })
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokAlpha))
		if rec.Code != http.StatusOK {
			t.Fatalf("the centre token = %d, want 200", rec.Code)
		}
	})

	t.Run("opencode upstream token is not a client credential", func(t *testing.T) {
		srv, h := newHandler(t, func() (string, error) { return authTokAlpha, nil })
		srv.cfg.OpencodeAuthToken = authTokFlag
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokFlag))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("the opencode upstream credential must not authenticate a remote client (now %d, want 401) — §2.3 第 1 条, §4.2 第 7 条", rec.Code)
		}
	})

	t.Run("loopback bypass runs before any refresh", func(t *testing.T) {
		calls := 0
		_, h := newHandler(t, func() (string, error) {
			calls++
			return "", errAuthLoaderInjected
		})
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback = %d, want 200", rec.Code)
		}
		if calls != 0 {
			t.Fatalf("loopback must not consult the token source at all, loader calls=%d", calls)
		}
	})

	t.Run("foreign origin is 403 before any refresh", func(t *testing.T) {
		calls := 0
		_, h := newHandler(t, func() (string, error) {
			calls++
			return authTokAlpha, nil
		})
		req := remoteRequest(http.MethodGet, "/test", authTokAlpha)
		req.Header.Set("Origin", "http://evil.example")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("origin mismatch = %d, want 403", rec.Code)
		}
		if calls != 0 {
			t.Fatalf("the origin gate must run before the refresh, loader calls=%d", calls)
		}
	})

	t.Run("login and csrf-token stay open", func(t *testing.T) {
		_, h := newHandler(t, func() (string, error) { return "", errAuthLoaderInjected })
		for _, target := range []string{"/login", "/api/csrf-token"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, remoteRequest(http.MethodGet, target, ""))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s must stay reachable while the token source is unknown, got %d", target, rec.Code)
			}
		}
	})

	t.Run("cookie session and rate limit survive", func(t *testing.T) {
		srv, h := newHandler(t, nil)
		rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
		srv.daemonID = t16Audience

		// T16: the legacy mw_token cookie no longer authenticates — re-login.
		legacyReq := remoteRequest(http.MethodGet, "/test", "")
		legacyReq.Header.Set("Cookie", "foo=bar; mw_token="+authTokAlpha+"; baz=qux")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, legacyReq)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("legacy mw_token cookie = %d, want 401 (not migrated, re-login)", rec.Code)
		}

		// The navigation bootstrap mints the lease the cookie session runs on.
		bootstrapReq := remoteRequest(http.MethodGet, "/?token="+authTokAlpha, "")
		bootstrapReq.Header.Set("Accept", "text/html")
		bootstrapReq.Header.Set("Sec-Fetch-Mode", "navigate")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, bootstrapReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("address-bar token navigation = %d, want 200", rec.Code)
		}
		var lease string
		for _, c := range rec.Result().Cookies() {
			if c.Name == "mw_main_"+t16Audience+"_lease" {
				lease = c.Value
			}
		}
		if lease == "" {
			t.Fatal("the address-bar token navigation must mint the main lease cookie")
		}

		cookieReq := remoteRequest(http.MethodGet, "/test", "")
		cookieReq.Header.Set("Cookie", "foo=bar; mw_main_"+t16Audience+"_lease="+lease+"; baz=qux")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, cookieReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("lease cookie session = %d, want 200", rec.Code)
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("an ordinary authenticated request must not re-mint the lease (non-sliding §2.5 第 2 条), got %d cookies", len(cookies))
		}

		// authFailLimit consecutive failures from one IP tip the limiter (20/min).
		var last int
		for i := 0; i < authFailLimit+1; i++ {
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokBravo))
			last = rec.Code
		}
		if last != http.StatusTooManyRequests {
			t.Fatalf("after %d failures the limiter must answer 429, got %d", authFailLimit+1, last)
		}
	})
}

// TestValidateSecurityUsesCentreClientToken pins §5.B 第 7 条 / §4.2 第 7 条:
// the non-loopback startup check reads the centre's initial client token, and a
// non-empty --auth can no longer mask an empty or unreadable auth.json.
func TestValidateSecurityUsesCentreClientToken(t *testing.T) {
	centreAt := func(t *testing.T, srv *Server) {
		t.Helper()
		srv.authInitialize()
	}

	t.Run("empty file on non-loopback fails", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), "")
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		centreAt(t, srv)
		if err := srv.validateSecurity(); err == nil {
			t.Fatal("an empty auth.json on a non-loopback listener must fail startup")
		}
	})

	t.Run("flag token cannot mask an empty file", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), "")
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		srv.cfg.OpencodeAuthToken = authTokFlag
		centreAt(t, srv)
		if err := srv.validateSecurity(); err == nil {
			t.Fatal("a non-empty --auth must not validate a listener whose auth.json is empty (§2.1 显式 -auth 新语义)")
		}
	})

	t.Run("damaged file cannot be masked either", func(t *testing.T) {
		// Truncated JSON in the per-process file: the parse fails
		// deterministically, permission bits and root included, and the
		// loader never repairs or regenerates it.
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
		path := processAuthPathOfTest(t, srv.DaemonInstanceID())
		if err := os.WriteFile(path, []byte(`{"auth_token":`), 0o600); err != nil {
			t.Fatalf("corrupt process token file: %v", err)
		}
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		srv.cfg.OpencodeAuthToken = authTokFlag
		if _, ok := srv.authClientToken(); ok {
			t.Fatal("a damaged per-process token file must report no client token")
		}
		if err := srv.validateSecurity(); err == nil {
			t.Fatal("a damaged per-process token file must fail a non-loopback startup")
		}
	})

	t.Run("file value wins over a different flag value", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		srv.cfg.OpencodeAuthToken = authTokFlag
		centreAt(t, srv)
		if err := srv.validateSecurity(); err != nil {
			t.Fatalf("a non-empty auth.json must validate the listener whatever the flag says: %v", err)
		}
		assertToken(t, srv.cfg.OpencodeAuthToken, authTokFlag, "--auth keeps its own value for the opencode upstream")
		h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokAlpha))
		if rec.Code != http.StatusOK {
			t.Fatalf("the FILE token must authenticate, got %d", rec.Code)
		}
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokFlag))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("the FLAG token must not authenticate while the file holds another, got %d", rec.Code)
		}
	})

	t.Run("loopback is unaffected", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), "")
		srv.cfg.ListenAddr = "127.0.0.1:8080"
		if err := srv.validateSecurity(); err != nil {
			t.Fatalf("loopback keeps the existing trust model, got %v", err)
		}
	})

	t.Run("non-loopback Start fails before binding anything", func(t *testing.T) {
		srv := newAuthLifecycleServer(t)
		rotateProcessToken(t, srv.DaemonInstanceID(), "")
		srv.cfg.ListenAddr = "0.0.0.0:0"
		srv.cfg.OpencodeAuthToken = authTokFlag
		if _, err := srv.Start(); err == nil {
			srv.Shutdown()
			t.Fatal("Start must refuse a non-loopback listener without a client token")
		}
		if srv.ln != nil {
			t.Fatal("a refused Start must not have bound a listener")
		}
		if srv.authPollerRunning() {
			t.Fatal("the poller must not outlive a refused Start")
		}
	})
}

// TestStartRunsPollerAndDetectsExternalRotation proves §2.2 第 2 条 end to end
// inside the process: Start runs the single poller, an external rotation of the
// temp auth.json bumps authGen without any request, and the gate then accepts
// the new token and rejects the old one.
func TestStartRunsPollerAndDetectsExternalRotation(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	srv.authPollInterval = 20 * time.Millisecond
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("the initial refresh must establish the baseline, ok=%v initialized=%v", res.OK, res.Initialized)
	}

	url, err := srv.Start()
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	if url == "" {
		t.Fatal("Start returned an empty url")
	}
	if !srv.authPollerRunning() {
		t.Fatal("Start must run the poller")
	}

	// Rotate as an external `mw config` would, then wait for the poller — NOT
	// a request — to notice it: the bump counter is the proof.
	writeAuthToken(t, path, authTokBravo)
	deadline := time.Now().Add(3 * time.Second)
	for {
		stats, ok := srv.authPollerStats()
		if !ok {
			t.Fatal("Start must have built the poller")
		}
		if stats.Bumps >= 1 && stats.Ticks >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the poller never observed the rotation: ticks=%d bumps=%d errors=%d", stats.Ticks, stats.Bumps, stats.Errors)
		}
		time.Sleep(5 * time.Millisecond)
	}
	assertToken(t, srv.AuthnCenter().Snapshot().Token, authTokBravo, "the centre holds the rotated token")
	if gen := srv.AuthnCenter().Snapshot().AuthGen; gen != 1 {
		t.Fatalf("one rotation must bump authGen to exactly 1, got %d", gen)
	}

	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokBravo))
	if rec.Code != http.StatusOK {
		t.Fatalf("the NEW token must authenticate after rotation, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokAlpha))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the REVOKED token must answer 401 after rotation, got %d", rec.Code)
	}
}

// TestShutdownStopsPollerAndJoins proves §5.A 第 6 条 "停止并 join": after
// Shutdown the loop is gone (no further ticks, no detection), Shutdown is
// idempotent, and the authority's poller slot is free again.
func TestShutdownStopsPollerAndJoins(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	srv.authPollInterval = 20 * time.Millisecond
	if _, err := srv.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if !srv.authPollerRunning() {
		t.Fatal("Start must run the poller")
	}

	srv.Shutdown()
	if srv.authPollerRunning() {
		t.Fatal("Shutdown must stop the poller")
	}
	srv.Shutdown() // idempotent, and must not hang or double-close
	before, _ := srv.authPollerStats()

	writeAuthToken(t, path, authTokCharlie)
	time.Sleep(8 * srv.authPollInterval)
	after, _ := srv.authPollerStats()
	if after.Ticks != before.Ticks {
		t.Fatalf("no tick may survive Shutdown: ticks %d -> %d", before.Ticks, after.Ticks)
	}
	assertToken(t, srv.AuthnCenter().Snapshot().Token, authTokAlpha, "a stopped poller freezes the centre")

	// The single poller slot must be claimable again after the join.
	if err := srv.startAuthPoller(); err != nil {
		t.Fatalf("a joined poller must be restartable, got %v", err)
	}
	if err := srv.startAuthPoller(); err != nil {
		t.Fatalf("a second Start on the running poller is the poller's idempotent no-op, got %v", err)
	}
	srv.stopAuthPoller()
	if srv.authPollerRunning() {
		t.Fatal("stopAuthPoller must leave the loop stopped")
	}
	assertToken(t, srv.AuthnCenter().Snapshot().Token, authTokCharlie, "the restarted poller picks the rotation up")
}

// TestPollEventHookIsTokenFreeAndNonBlocking is the T12 K1 hard check made
// executable (仲裁 K1, §5.A 第 7 条): the wired hook fires, it reports
// generations and counts only, it never prints a token or a path, and the
// poller stays alive and keeps ticking through it — i.e. the hook neither
// self-joined Stop nor blocked the daemon's only detector.
func TestPollEventHookIsTokenFreeAndNonBlocking(t *testing.T) {
	out := &lockedLogBuffer{}
	srv := newAuthLifecycleServer(t)
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	srv.logger = log.New(out, "", 0)
	srv.authPollInterval = 20 * time.Millisecond
	// Baseline BEFORE Start, exactly as New() does it in production. Without
	// this the poller's own seed refresh could load the already-rotated file
	// and the rotation would never be a change — a test-ordering race, not a
	// product behaviour, and the reason this line is not optional here.
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("the initial refresh must establish the baseline first, ok=%v initialized=%v", res.OK, res.Initialized)
	}

	if _, err := srv.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	writeAuthToken(t, path, authTokBravo)
	deadline := time.Now().Add(3 * time.Second)
	for {
		stats, ok := srv.authPollerStats()
		if !ok {
			t.Fatal("Start must have built the poller")
		}
		if stats.Bumps >= 1 && stats.Events >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the hook never reported the rotation: events=%d bumps=%d ticks=%d errors=%d", stats.Events, stats.Bumps, stats.Ticks, stats.Errors)
		}
		time.Sleep(5 * time.Millisecond)
	}

	logged := out.String()
	if !strings.Contains(logged, "[authn] authn poll revoked") {
		t.Fatalf("the revocation must be logged (§5.A 第 7 条); log=%q", logged)
	}
	if !strings.Contains(logged, "gen=0->1") || !strings.Contains(logged, "revoked=0") {
		t.Fatalf("the line must carry generations and the fan-out count; log=%q", logged)
	}
	for _, forbidden := range []string{authTokAlpha, authTokBravo, path} {
		if strings.Contains(logged, forbidden) {
			t.Fatal("the poller log must carry no token, fragment or auth.json path")
		}
	}
	if !srv.authPollerRunning() {
		t.Fatal("the hook must not stop the poller it runs on (K1: a Stop here self-joins)")
	}
	stats, _ := srv.authPollerStats()
	if stats.Panics != 0 {
		t.Fatalf("the hook must not panic, panics=%d", stats.Panics)
	}
}

// TestNoRegisterCallSitesYet records the G2/H4 carry-over explicitly: T13
// binds no connection to a generation (T14 does), so the register-path hard
// rejection and the nil-handle guard have no production call site in this task.
func TestNoRegisterCallSitesYet(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("T13 must register nothing, live=%d", got)
	}
	// The rejection contract, asserted so the T14 caller inherits the knowledge:
	// a nil handle is a no-op false, and a future generation is refused, never
	// clamped (仲裁 G2/H4).
	var nilHandle *authn.Registration
	if nilHandle.Unregister() {
		t.Fatal("a nil registration must be a no-op returning false")
	}
	if _, err := srv.AuthnCenter().Register(srv.AuthnCenter().Snapshot().AuthGen+1, func() {}); !errors.Is(err, authn.ErrFutureGeneration) {
		t.Fatalf("a future generation must be refused with ErrFutureGeneration, got %v", err)
	}
	if _, err := srv.AuthnCenter().Register(0, nil); !errors.Is(err, authn.ErrNoCloseHook) {
		t.Fatalf("a nil hook must be refused with ErrNoCloseHook, got %v", err)
	}
}

// TestStartRollsBackPollerWhenRoguePollerHoldsSlot is rework M1①/M2: the
// authority's single poller slot is held by a poller that is not this server's,
// so startAuthPoller must refuse, Start must surface the error, and nothing may
// be bound. It also pins the converse: the rollback of a failed Start must not
// touch the FOREIGN poller that is legitimately holding the slot.
func TestStartRollsBackPollerWhenRoguePollerHoldsSlot(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	srv.cfg.ListenAddr = "127.0.0.1:0"

	rogue := authn.NewPollerWithInterval(srv.AuthnCenter(), func() (string, error) { return authTokAlpha, nil }, 10*time.Millisecond)
	if err := rogue.Start(); err != nil {
		t.Fatalf("the foreign poller must be able to claim the slot: %v", err)
	}
	t.Cleanup(rogue.Stop)

	if _, err := srv.Start(); err == nil {
		t.Cleanup(srv.Shutdown)
		t.Fatal("Start must fail when the authority's single poller slot is already held (§2.2 第 1/4 条)")
	} else if !errors.Is(err, authn.ErrPollerAlreadyRunning) {
		t.Fatalf("Start error = %v, want ErrPollerAlreadyRunning", err)
	}
	if srv.ln != nil {
		t.Fatal("M2: a refused Start must not have bound a listener")
	}
	if srv.authPollerRunning() {
		t.Fatal("the server's own poller must not be running after the refusal")
	}
	if !rogue.Running() {
		t.Fatal("a failed Start must not stop the foreign poller that holds the slot")
	}
}

// TestStartRollsBackPollerWhenListenFails is rework M1/M7 made executable: the
// poller is already up when net.Listen fails deterministically (port 99999 is
// not a valid port, so no traffic and no sandbox is needed), and Start must
// hand back the goroutine and release the authority's single slot. Removing the
// stopPollerOnErr() call at the bind site turns this red (变异探针).
func TestStartRollsBackPollerWhenListenFails(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	// ":99999" is non-loopback to the host splitter, so the centre's client
	// token has to be loaded for validateSecurity to let Start proceed as far
	// as the bind — which is exactly where this test wants to fail.
	srv.cfg.ListenAddr = ":99999"
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("the initial refresh must succeed here, ok=%v", res.OK)
	}

	if _, err := srv.Start(); err == nil {
		t.Fatalf("Start must fail on the invalid listen address %q", srv.cfg.ListenAddr)
	}
	if srv.ln != nil {
		t.Fatal("a failed bind must leave no listener")
	}
	if srv.authPollerRunning() {
		t.Fatal("M1/M7: the poller started before the bind must be stopped and joined on the failure path")
	}
	stats, ok := srv.authPollerStats()
	if !ok {
		t.Fatal("the poller had been built before the bind was attempted")
	}
	if stats.Running {
		t.Fatalf("the poller still reports running after the rollback: %+v", stats)
	}
	// The authoritative proof of the join: the authority's single slot is free
	// again, so another poller can claim it.
	reclaim := authn.NewPollerWithInterval(srv.AuthnCenter(), func() (string, error) { return authTokAlpha, nil }, 10*time.Millisecond)
	if err := reclaim.Start(); err != nil {
		t.Fatalf("the rollback must have released the poller slot: %v", err)
	}
	reclaim.Stop()
}

// TestStartStartsNoPollerWithoutExplicitLoader is rework M3① and its forensic
// proof: a hand-assembled server (newIsolatedTestServer — zero-value auth
// fields, as the package's fixtures build it) completes Start, starts NO
// poller, and performs ZERO background reads of the config path. The read
// counter rides config.SetPathForTest itself, i.e. it counts every
// config.Load→configPath resolution — a strace of this process's token reads.
func TestStartStartsNoPollerWithoutExplicitLoader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	writeAuthToken(t, path, authTokAlpha)
	var pathResolutions int64
	restore := config.SetPathForTest(func() (string, error) {
		atomic.AddInt64(&pathResolutions, 1)
		return path, nil
	})
	t.Cleanup(restore)

	srv, _ := newIsolatedTestServer(t, store.State{})
	if srv.authLoader != nil {
		t.Fatal("the fixture must stay loader-less, that is the subject of this test")
	}

	url, err := srv.Start()
	if err != nil {
		t.Fatalf("Start must still complete for a hand-assembled server: %v", err)
	}
	t.Cleanup(srv.Shutdown)
	if url == "" {
		t.Fatal("Start returned an empty url")
	}
	if srv.authPollerRunning() {
		t.Fatal("M3①: no explicit loader means no background poller, not ConfigLoader")
	}
	if _, ok := srv.authPollerStats(); ok {
		t.Fatal("M3①: no poller may even be built without an explicit loader")
	}
	if got := atomic.LoadInt64(&pathResolutions); got != 0 {
		t.Fatalf("Start must not read the config path for a loader-less server, resolutions=%d", got)
	}

	// The gate itself still works through the request-path loader (M3①
	// withdraws the background poll only), and then the counter stays frozen
	// across six production poll intervals: no goroutine is polling behind the
	// scenes.
	// T12a (§6.B 第 3 条) hardened M3① further: with NO loader there is also
	// no global fallback any more. The per-request gate answers "unknown"
	// (its caller answers 503) and the legacy config path is resolved ZERO
	// times — a loader-less server touches no token source at all.
	if _, ok := srv.authRefreshForRequest(); ok {
		t.Fatal("T12a: a loader-less server must answer unknown (503), not fall back to the legacy global config")
	}
	if got := atomic.LoadInt64(&pathResolutions); got != 0 {
		t.Fatalf("T12a: no request path may resolve the legacy config, got %d", got)
	}
	// Two and a half production poll intervals: enough to catch a poller that
	// exists but ticks slowly, cheap enough for the suite. The structural proof
	// above (no poller was ever built) is the primary one.
	time.Sleep(2*authn.DefaultPollInterval + 500*time.Millisecond)
	if got := atomic.LoadInt64(&pathResolutions); got != 0 {
		t.Fatalf("M3①: the background must stay silent, resolutions=%d after 2.5 poll intervals", got)
	}
	// The goroutine-level proof: no poller loop exists anywhere in this process
	// for this server, which is the "无后台 poller goroutine" the rework asks
	// for in words.
	stack := make([]byte, 1<<20)
	stack = stack[:runtime.Stack(stack, true)]
	if strings.Contains(string(stack), "authn.(*Poller).loop") {
		t.Fatal("M3①: a poller goroutine is live on a server that has no loader")
	}

	// And because nothing claimed it, the authority's slot is free.
	free := authn.NewPollerWithInterval(srv.AuthnCenter(), func() (string, error) { return authTokAlpha, nil }, 10*time.Millisecond)
	if err := free.Start(); err != nil {
		t.Fatalf("the poller slot must be unclaimed, got %v", err)
	}
	free.Stop()
}

// assertPollerRolledBack is the shared assertion tail of the two rollback
// branches rework R2-R1 asked to guard (M1 at app.go:674 MkdirAll and :690
// resolveRepoListenAddr): the poller was provably BUILT before the failing
// step, so the failure path had something to stop — it must report stopped,
// Start must have bound nothing, and the authority's single poller slot must
// be free again. Deleting stopPollerOnErr() at either site leaves a live
// poller on a half-built server, which is exactly what this turns red on
// (mutations m1b / m1c).
func assertPollerRolledBack(t *testing.T, srv *Server, branch string) {
	t.Helper()
	if srv.ln != nil {
		t.Fatalf("%s: the failed Start must not have bound a listener", branch)
	}
	if srv.authPollerRunning() {
		t.Fatalf("%s: the poller started before the failure must be stopped and joined (M1/M7)", branch)
	}
	stats, ok := srv.authPollerStats()
	if !ok {
		t.Fatalf("%s: the poller is built before MkdirAll, so there must be one to roll back", branch)
	}
	if stats.Running {
		t.Fatalf("%s: the poller still reports running after the rollback: %+v", branch, stats)
	}
	reclaim := authn.NewPollerWithInterval(srv.AuthnCenter(), func() (string, error) { return authTokAlpha, nil }, 10*time.Millisecond)
	if err := reclaim.Start(); err != nil {
		t.Fatalf("%s: the rollback must have released the authority's poller slot: %v", branch, err)
	}
	reclaim.Stop()
}

// TestStartRollsBackPollerWhenDataDirCreationFails guards M1 at app.go:674:
// dataDir is a path UNDER A REGULAR FILE, so os.MkdirAll fails with ENOTDIR
// deterministically (root included, no permissions involved, no sandbox).
func TestStartRollsBackPollerWhenDataDirCreationFails(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	srv.cfg.ListenAddr = "127.0.0.1:0"
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write blocker file: %v", err)
	}
	srv.dataDir = filepath.Join(blocker, "nested")

	if _, err := srv.Start(); err == nil {
		t.Cleanup(srv.Shutdown)
		t.Fatalf("Start must fail: dataDir %q sits under a regular file", srv.dataDir)
	}
	assertPollerRolledBack(t, srv, "MkdirAll branch (app.go:674)")
}

// TestStartRollsBackPollerWhenListenAddrResolutionFails guards M1 at
// app.go:690: the listen addr carries port 0 (so resolveRepoListenAddr runs at
// all) and dataDir/server.json is a DIRECTORY, so readRepoListenPort answers
// EISDIR — a real read error, deliberately NOT errInvalidRepoListenPort, which
// is the branch resolveRepoListenAddr propagates as its own failure.
func TestStartRollsBackPollerWhenListenAddrResolutionFails(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	rotateProcessToken(t, srv.DaemonInstanceID(), authTokAlpha)
	srv.cfg.ListenAddr = "127.0.0.1:0"
	if err := os.MkdirAll(filepath.Join(srv.dataDir, "server.json"), 0o755); err != nil {
		t.Fatalf("make server.json a directory: %v", err)
	}

	if _, err := srv.Start(); err == nil {
		t.Cleanup(srv.Shutdown)
		t.Fatal("Start must fail while resolving the persisted listen port from a directory")
	}
	assertPollerRolledBack(t, srv, "resolveRepoListenAddr branch (app.go:690)")
}

// ---------------------------------------------------------------------------
// T14 — generation binding and the revocation context (§5.B 第 2 条, §2.2 第 7
// 条). Every case below reports generations, counts and channel states only;
// tokens never reach an assertion message (assertToken above is the only token
// comparison and it prints lengths).
// ---------------------------------------------------------------------------

// requireClosed fails (test goroutine only) unless ch is closed within 2s. A
// bounded wait, never a bare sleep: the close is caused by the action the test
// just took, so a miss is a product bug, not a scheduling habit.
func requireClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: revoke channel still open after 2s", what)
	}
}

// requireOpen fails if ch is already closed. A nil channel takes the default
// branch, which is the correct reading of "not bound": inert, never revoked.
func requireOpen(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s: revoke channel is closed, want open", what)
	default:
	}
}

// captureBoundHandler records the request it is served with — the bound request
// withAuth hands a handler — and answers 200.
type captureBoundHandler struct {
	mu     sync.Mutex
	bound  *http.Request
	served int
}

func (c *captureBoundHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.bound = r
	c.served++
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (c *captureBoundHandler) request() *http.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bound
}

func (c *captureBoundHandler) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.served
}

// TestWithAuthBindsRemoteTokenMatchAndUnregistersOnReturn pins the ordinary
// remote path of §5.B 第 2 条: the request that passed the gate is bound to the
// generation its token was compared against, the ledger holds exactly one entry
// while the handler runs, and the handler's return detaches it again — with no
// false revocation report afterwards, and with a notification channel that is
// NOT the network context (the "可区分的撤销通知" of the card).
func TestWithAuthBindsRemoteTokenMatchAndUnregistersOnReturn(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline required: ok=%v initialized=%v", res.OK, res.Initialized)
	}
	wantGen := srv.AuthnCenter().Snapshot().AuthGen

	var (
		genDuring     uint64
		boundDuring   bool
		revokedDuring bool
		liveDuring    int
		notifyDuring  <-chan struct{}
		netDoneDuring <-chan struct{}
	)
	seen := &captureBoundHandler{}
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		genDuring, boundDuring = AuthGeneration(r)
		revokedDuring = AuthRevoked(r)
		notifyDuring = AuthRevokeNotify(r)
		netDoneDuring = r.Context().Done()
		liveDuring = int(srv.AuthnCenter().LiveRegistrations())
		requireOpen(t, notifyDuring, "freshly bound request")
		seen.ServeHTTP(w, r)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokAlpha))
	if rec.Code != http.StatusOK {
		t.Fatalf("the centre token = %d, want 200", rec.Code)
	}
	if genDuring != wantGen || !boundDuring {
		t.Fatalf("bound gen=%d bound=%v, want gen=%d bound", genDuring, boundDuring, wantGen)
	}
	if revokedDuring {
		t.Fatal("a freshly bound, unrevoked request must not report revoked")
	}
	if liveDuring != 1 {
		t.Fatalf("the ledger must hold exactly this one request during the handler, live=%d", liveDuring)
	}
	if notifyDuring == netDoneDuring {
		t.Fatal("the revoke channel must be distinguishable from r.Context().Done()")
	}

	bound := seen.request()
	if b := authBindingFromRequest(bound); b == nil || b.reg == nil {
		t.Fatal("a served remote request must own a live binding with a handle")
	}
	// Symmetric unregister on return: terminal ledger state, no leak.
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("the request must detach itself on return, live=%d", live)
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 1 || st.Published != 0 || st.Panics != 0 {
		t.Fatalf("ledger accounting after one clean request: registered=%d published=%d panics=%d", st.Registered, st.Published, st.Panics)
	}
	// Detached but never revoked stays SAFE-NEUTRAL: the channel stays open and
	// can never fire again, because the ledger no longer holds the entry — so a
	// later revoke of the generation cannot double-notify a finished request.
	if AuthRevoked(bound) {
		t.Fatal("an unregistered, never-revoked request must not report revoked")
	}
	requireOpen(t, AuthRevokeNotify(bound), "unregistered request")
	if res := srv.AuthnCenter().Refresh(func() (string, error) { return authTokBravo, nil }); !res.Bumped || res.RevokedConns != 0 {
		t.Fatalf("a bump after the request is gone must notify nothing: bumped=%v gen=%d revokedConns=%d", res.Bumped, res.Gen, res.RevokedConns)
	}
	requireOpen(t, AuthRevokeNotify(bound), "request detached before the bump")
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 1 || st.Published != 0 {
		t.Fatalf("a bump with an empty ledger changes no counters: registered=%d published=%d", st.Registered, st.Published)
	}
	// Unregister is idempotent (T11) and the accessor surface survives it.
	if b := authBindingFromRequest(bound); b.reg.Unregister() {
		t.Fatal("the second unregister must report false")
	}
	srv.authUnbindRequest(bound) // repeated teardown must not panic
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("repeated unbind must not resurrect or leak, live=%d", live)
	}
}

// TestWithAuthEmptyTokenPassThroughBindsAndSetAuthRevokesIt is the #139 §2.2
// rework of the old "空 token 放行也绑定" pin: since T13 an EMPTY token admits
// NOTHING, so the empty-token era leaves no connection to revoke — the
// fail-closed gate is the strongest form of the original guarantee. The test
// keeps the same shape and intent: remote requests under an empty token are
// rejected without ever entering the ledger; the set-auth bump therefore
// revokes zero connections; and the empty → non-empty transition restores
// authentication for the new token, bound to the new generation.
func TestWithAuthEmptyTokenPassThroughBindsAndSetAuthRevokesIt(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	var loaded atomic.Value
	loaded.Store("")
	srv.authLoader = func() (string, error) { return loaded.Load().(string), nil }
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("an empty token must still baseline the authority: ok=%v initialized=%v", res.OK, res.Initialized)
	}
	genAtEmpty := srv.AuthnCenter().Snapshot().AuthGen

	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("an empty-token request must never reach the handler")
		w.WriteHeader(http.StatusOK)
	}))

	// The very request the old pass-through served (a log-stream GET, Accept
	// json) is now an API 401 that binds nothing.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/stream/logs", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("empty-token remote request = %d, want 401 (fail-closed, no pass-through)", rec.Code)
	}
	// And a browser GET takes the 302 re-login shape, again binding nothing.
	browserReq := remoteRequest(http.MethodGet, "/stream/logs", "")
	browserReq.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, browserReq)
	if rec.Code != http.StatusFound {
		t.Fatalf("empty-token browser request = %d, want 302", rec.Code)
	}
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("empty-token rejections must bind nothing, live=%d", live)
	}

	// `mw config set-auth` from another process, as the poller would see it.
	// Nothing was admitted while the token was empty, so the bump revokes
	// exactly zero connections — the original "set-auth revokes the
	// empty-token-era connections" guarantee, now vacuously and structurally
	// true because such connections were never established.
	loaded.Store(authTokBravo)
	if res := srv.AuthnCenter().Refresh(srv.tokenLoader()); !res.Bumped || res.Gen != genAtEmpty+1 || res.RevokedConns != 0 {
		t.Fatalf("empty → non-empty must bump without revoking phantom connections: bumped=%v gen=%d revokedConns=%d", res.Bumped, res.Gen, res.RevokedConns)
	}

	// 空 → 非空: authentication resumes for the NEW token, bound to the NEW
	// generation (§2.2 空 → 非空 行).
	var (
		boundGen  uint64
		boundLive bool
	)
	served := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		boundGen, boundLive = AuthGeneration(r)
		w.WriteHeader(http.StatusOK)
	}))
	rec = httptest.NewRecorder()
	served.ServeHTTP(rec, remoteRequest(http.MethodGet, "/stream/logs", authTokBravo))
	if rec.Code != http.StatusOK {
		t.Fatalf("the new token after set-auth = %d, want 200", rec.Code)
	}
	if !boundLive || boundGen != genAtEmpty+1 {
		t.Fatalf("the post-set-auth request must bind the new generation: gen=%d bound=%v", boundGen, boundLive)
	}
	// The old (empty-credential) request still answers 401 in the new state.
	rec = httptest.NewRecorder()
	served.ServeHTTP(rec, remoteRequest(http.MethodGet, "/stream/logs", ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no credential after set-auth = %d, want 401", rec.Code)
	}
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("finished requests must detach, live=%d", live)
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 1 || st.Published != 0 || st.Panics != 0 {
		t.Fatalf("ledger accounting across two rejections and one bound request: %+v", st)
	}
}

// TestWithAuthBindsNothingOnLoopbackPassthroughAndRejections pins the negative
// side of the bind rule: the loopback bypass and the /login + csrf-token
// passthrough bind nothing, and neither does any request the gate rejected
// (unknown → 503, mismatch → 401). Only authenticated remote requests may
// occupy the ledger (§5.B 第 2 条).
func TestWithAuthBindsNothingOnLoopbackPassthroughAndRejections(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline required: ok=%v", res.OK)
	}

	var seen *captureBoundHandler
	serve := func(req *http.Request) int {
		t.Helper()
		seen = &captureBoundHandler{}
		rec := httptest.NewRecorder()
		srv.withAuth(seen).ServeHTTP(rec, req)
		return rec.Code
	}

	// loopback bypass: served, and unbound.
	loop := httptest.NewRequest(http.MethodGet, "/test", nil)
	loop.RemoteAddr = "127.0.0.1:5555"
	if code := serve(loop); code != http.StatusOK {
		t.Fatalf("loopback = %d, want 200", code)
	}
	if b := authBindingFromRequest(seen.request()); b != nil {
		t.Fatal("the loopback bypass must not bind a generation")
	}
	if AuthRevokeNotify(seen.request()) != nil {
		t.Fatal("an unbound request must carry a nil (inert) revoke channel")
	}
	if g, ok := AuthGeneration(seen.request()); ok || g != 0 {
		t.Fatalf("an unbound request reports gen=%d bound=%v, want 0 false", g, ok)
	}
	if AuthRevoked(seen.request()) {
		t.Fatal("an unbound loopback request is not revoked")
	}

	// /login and /api/csrf-token passthrough: served remotely, still unbound.
	for _, target := range []string{"/login", "/api/csrf-token"} {
		if code := serve(remoteRequest(http.MethodGet, target, "")); code != http.StatusOK {
			t.Fatalf("%s = %d, want 200", target, code)
		}
		if authBindingFromRequest(seen.request()) != nil {
			t.Fatalf("%s passthrough must not bind a generation", target)
		}
	}

	// Unknown token source → 503, wrong token → 401: rejected, so unbound.
	srv.authLoader = func() (string, error) { return "", errAuthLoaderInjected }
	if code := serve(remoteRequest(http.MethodGet, "/test", authTokAlpha)); code != http.StatusServiceUnavailable {
		t.Fatalf("unknown = %d, want 503", code)
	}
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	if code := serve(remoteRequest(http.MethodGet, "/test", authTokBravo)); code != http.StatusUnauthorized {
		t.Fatalf("mismatch = %d, want 401", code)
	}

	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("none of these paths may occupy the ledger, live=%d", got)
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 0 || st.Published != 0 {
		t.Fatalf("the unbound paths must register nothing: registered=%d published=%d", st.Registered, st.Published)
	}
}

// TestBindRefusalMapsToRejectionAndNilHandleIsRevoked pins the arbitration
// carry-over on this card (G2 nil semantics option a, H4 no clamp / no retry)
// and the status mapping of §2.2 第 7 条. Generations only, no tokens.
func TestBindRefusalMapsToRejectionAndNilHandleIsRevoked(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	out := &lockedLogBuffer{}
	srv.logger = log.New(out, "", 0)
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline required: ok=%v initialized=%v", res.OK, res.Initialized)
	}
	// Two bumps, so the stale generation is a non-zero number and the
	// AuthGeneration assertion below cannot be satisfied by accident.
	for _, tok := range []string{authTokBravo, authTokCharlie} {
		if res := srv.AuthnCenter().Refresh(func() (string, error) { return tok, nil }); !res.Bumped {
			t.Fatalf("expected a bump to gen %d: bumped=%v gen=%d revokedConns=%d", res.Gen, res.Bumped, res.Gen, res.RevokedConns)
		}
	}
	cur := srv.AuthnCenter().Snapshot().AuthGen
	if cur != 2 {
		t.Fatalf("two bumps must leave gen 2, got %d", cur)
	}
	staleGen, futureGen := uint64(1), cur+7

	// (a) a stale bind: refused, no handle, and the binding IS the revoked state.
	bound, err := srv.authBindRemoteRequest(remoteRequest(http.MethodGet, "/test", authTokCharlie), staleGen)
	if !errors.Is(err, authn.ErrStaleGeneration) {
		t.Fatalf("stale bind err = %v, want ErrStaleGeneration", err)
	}
	if b := authBindingFromRequest(bound); b == nil || b.reg != nil {
		t.Fatal("a refused bind must carry a binding with a nil handle")
	}
	if g, ok := AuthGeneration(bound); ok || g != staleGen {
		t.Fatalf("refused bind reports gen=%d bound=%v, want the attempted gen %d unbound", g, ok, staleGen)
	}
	if !AuthRevoked(bound) {
		t.Fatal("a nil handle (refused bind) is the revoked state (G2 option a)")
	}
	requireClosed(t, AuthRevokeNotify(bound), "refused-bind revoke channel")
	srv.authUnbindRequest(bound) // unregistering a refusal must not panic
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("a refused bind never entered the ledger, live=%d", live)
	}

	// (b) the stale refusal at the HTTP boundary: the old credential may not
	// keep being served. API client 401, browser the existing login redirect.
	seen := &captureBoundHandler{}
	rec := httptest.NewRecorder()
	srv.authBindAndServeRemote(rec, remoteRequest(http.MethodGet, "/test", authTokCharlie), staleGen, seen)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("stale bind for an api client = %d, want 401", rec.Code)
	}
	browserReq := remoteRequest(http.MethodGet, "/test", authTokCharlie)
	browserReq.Header.Set("Accept", "text/html")
	rec = httptest.NewRecorder()
	srv.authBindAndServeRemote(rec, browserReq, staleGen, seen)
	if rec.Code != http.StatusFound {
		t.Fatalf("stale bind for a browser = %d, want the login redirect", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/login?next=%2Ftest" {
		t.Fatalf("browser refusal redirect = %q, want the existing next-carrying shape", loc)
	}
	if got := seen.count(); got != 0 {
		t.Fatalf("a refused bind must never reach the handler, served=%d", got)
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 0 || st.Published != 0 || st.Live != 0 {
		t.Fatalf("refusals must not touch the ledger: %+v", st)
	}

	// (c) a future generation is an internal bug: 500, non-retryable, logged
	// token-free, and never clamped down to the live generation.
	rec = httptest.NewRecorder()
	srv.authBindAndServeRemote(rec, remoteRequest(http.MethodGet, "/test", authTokCharlie), futureGen, seen)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("future bind = %d, want 500 (H4: refuse, do not clamp)", rec.Code)
	}
	if got := seen.count(); got != 0 {
		t.Fatalf("a future-generation request must never be served, served=%d", got)
	}
	logged := out.String()
	if !strings.Contains(logged, "bind refused") || !strings.Contains(logged, "not retryable") {
		t.Fatalf("the internal refusal must be logged once as non-retryable; log=%q", logged)
	}
	// No hardcoded generation: the line must name the generation THIS test asked
	// to be refused, and must carry none of the four synthetic credentials (§2.2
	// 第 8 条).
	wantGenField := fmt.Sprintf("gen %d", futureGen)
	if !strings.Contains(logged, wantGenField) {
		t.Fatalf("the log must name the rejected generation %q; log=%q", wantGenField, logged)
	}
	for _, forbidden := range []string{authTokAlpha, authTokBravo, authTokCharlie, authTokFlag} {
		if strings.Contains(logged, forbidden) {
			t.Fatal("the bind-refusal log must carry no token")
		}
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Registered != 0 || st.Live != 0 {
		t.Fatalf("a refused future bind must enter nothing: %+v", st)
	}

	// (d) nil / unbound accessor robustness (the G2 guard lives in one place).
	if AuthRevoked(nil) {
		t.Fatal("nil request is not revoked")
	}
	if AuthRevokeNotify(nil) != nil {
		t.Fatal("nil request has no revoke channel")
	}
	if g, ok := AuthGeneration(nil); ok || g != 0 {
		t.Fatalf("nil request reports gen=%d bound=%v, want 0 false", g, ok)
	}
	srv.authUnbindRequest(nil)
	plain := httptest.NewRequest(http.MethodGet, "/x", nil)
	if authBindingFromRequest(plain) != nil || AuthRevoked(plain) || AuthRevokeNotify(plain) != nil {
		t.Fatal("a request that never passed the gate carries no binding")
	}
}

// TestRevokeChannelSemanticsAcrossRevokeAndUnbind pins the channel contract by
// itself, without HTTP in the way: revoke closes it and the close survives the
// request's own unregister; a normal unregister of a live request must NOT make
// it report revoked; and registering afterwards at a revoked generation fails.
func TestRevokeChannelSemanticsAcrossRevokeAndUnbind(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	srv.authInitialize()

	// Live → unregistered: open and silent, forever.
	live, err := srv.authBindRemoteRequest(remoteRequest(http.MethodGet, "/test", authTokAlpha), srv.AuthnCenter().Snapshot().AuthGen)
	if err != nil {
		t.Fatalf("binding the live generation: %v", err)
	}
	requireOpen(t, AuthRevokeNotify(live), "live request")
	srv.authUnbindRequest(live)
	requireOpen(t, AuthRevokeNotify(live), "unregistered request")
	if AuthRevoked(live) {
		t.Fatal("unregistering must not look like a revocation")
	}

	// Bound → revoked → unregistered: closed stays closed.
	bound, err := srv.authBindRemoteRequest(remoteRequest(http.MethodGet, "/test", authTokBravo), srv.AuthnCenter().Snapshot().AuthGen)
	if err != nil {
		t.Fatalf("binding after the pass-through: %v", err)
	}
	gen := srv.AuthnCenter().Snapshot().AuthGen
	if res := srv.AuthnCenter().Refresh(func() (string, error) { return authTokCharlie, nil }); !res.Bumped || res.RevokedConns != 1 {
		t.Fatalf("the bump must revoke exactly the bound request: bumped=%v gen=%d revokedConns=%d", res.Bumped, res.Gen, res.RevokedConns)
	}
	requireClosed(t, AuthRevokeNotify(bound), "revoked request")
	if !AuthRevoked(bound) {
		t.Fatal("a revoked request must report revoked")
	}
	srv.authUnbindRequest(bound)
	requireClosed(t, AuthRevokeNotify(bound), "revoked channel after unregister")
	if !AuthRevoked(bound) {
		t.Fatal("the revocation survives the request's own unregister")
	}
	if st := srv.AuthnCenter().RegistryStats(); st.Published != 1 || st.Panics != 0 {
		t.Fatalf("exactly one non-panicking notification: %+v", st)
	}

	// Post-revoke, the revoked generation can no longer bind at all (§2.2 第 7 条).
	old, err := srv.authBindRemoteRequest(remoteRequest(http.MethodGet, "/test", authTokCharlie), gen)
	if !errors.Is(err, authn.ErrStaleGeneration) {
		t.Fatalf("binding the revoked gen %d = %v, want ErrStaleGeneration", gen, err)
	}
	if !AuthRevoked(old) || !isClosedChan(AuthRevokeNotify(old)) {
		t.Fatal("a refused bind is revoked-and-notified by definition")
	}
	if live := srv.AuthnCenter().LiveRegistrations(); live != 0 {
		t.Fatalf("no registration survives this test, live=%d", live)
	}
}

// isClosedChan reports a closed channel without failing, for assertions made
// inside a handler goroutine (where t.Fatalf must not run).
func isClosedChan(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// TestRaceWithAuthAgainstRevocationNeverLeavesABoundRequest is the 撤销竞态 of
// §2.2 第 7 条 at the request layer, in T11's style: barriers and WaitGroups,
// no test sleeps. Eight remote requests run through the real withAuth while a
// revoker bumps the generation three times, so the snapshot-read-vs-Register
// window is hit by construction. Every accepted handler holds its request open
// until the revoker is joined, and authBindAndServeRemote arms its unregister
// BEFORE ServeHTTP, so a request that is still inside its handler is still in
// the ledger — which is where the 不漏断 check runs, and why it is exact rather
// than lucky (checked after the join it would be false: a request that finished
// early is legitimately unrevoked at an old generation). The invariants, EVERY
// round:
//
//   - the ledger is empty once everyone joined (对称注销, no leak);
//   - exactly one ledger entry was accepted per SERVED request, and every client
//     got exactly one outcome (served or refused — a bind refusal registers
//     nothing and must never be served);
//   - inside a live handler, across a bracket whose two generation reads both
//     still say "unmoved": unrevoked, and its channel open; as soon as the
//     bracket shows the generation moved: revoked, and the channel closed within
//     a bound;
//   - a bind can never sit ahead of the authority, and a closed channel always
//     implies revoked;
//   - a revocation never produces a 500 at this call site (the generation bound
//     comes from the authority's own snapshot, so it can be stale, never ahead).
//
// The bracket is what keeps this free of false reds: PLAN §2.2 第 6 条 / §5.A
// 第 4 条 require the revoke hooks to run OUTSIDE the authority mutex, so
// Registration.Revoked() is set a moment BEFORE the hook closes the channel, and
// a bump can land between two adjacent reads. Generations only grow, so "both
// bracket reads still equal the bound generation" is a statement about the whole
// window — an instantaneous "revoked ⇒ channel closed" check is not, and is
// therefore never asserted.
func TestRaceWithAuthAgainstRevocationNeverLeavesABoundRequest(t *testing.T) {
	const (
		rounds      = 100
		clients     = 8
		revokeBound = 2 * time.Second
	)
	tokens := []string{authTokAlpha, authTokBravo, authTokCharlie}

	srv := newAuthLifecycleServer(t)
	var live atomic.Value
	live.Store(tokens[0])
	srv.authLoader = func() (string, error) { return live.Load().(string), nil }
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline required: ok=%v initialized=%v", res.OK, res.Initialized)
	}

	var (
		mu         sync.Mutex
		captured   []*http.Request
		violations []string
		served     atomic.Int64
		rejected   atomic.Int64
		unexpected atomic.Int64
		badCode    atomic.Int64
	)
	// violation records a broken invariant from a handler goroutine; t.Fatalf must
	// not run there, so the test goroutine reports it after the join.
	violation := func(format string, args ...any) {
		mu.Lock()
		violations = append(violations, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	// handlerFor builds the withAuth chain for one round, holding every ACCEPTED
	// request open until the revoker of that round is joined.
	handlerFor := func(release <-chan struct{}) http.Handler {
		return srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b := authBindingFromRequest(r)
			if b == nil || b.reg == nil {
				violation("a served remote request must be bound with a handle")
				return
			}
			genAtBind := b.reg.Gen()
			mu.Lock()
			captured = append(captured, r)
			mu.Unlock()
			served.Add(1)
			<-release

			// Bracket the observation window with two monotone generation reads and
			// keep the revoked/closed reads inside it.
			genBefore := srv.AuthnCenter().Snapshot().AuthGen
			revokedMid := AuthRevoked(r)
			closedMid := isClosedChan(AuthRevokeNotify(r))
			genAfter := srv.AuthnCenter().Snapshot().AuthGen

			switch {
			case genAtBind > genAfter:
				violation("bound at gen %d, ahead of the authority's %d", genAtBind, genAfter)
			case genAtBind < genBefore || revokedMid:
				// The generation moved past us while we were still bound, or the
				// ledger already says revoked: revoked must hold immediately (the
				// unregister runs after this handler), and the notification must
				// arrive within the bound — never an instantaneous channel check,
				// because the hook runs outside the mutex (§2.2 第 6 条).
				if !AuthRevoked(r) {
					violation("live across the bump %d->%d yet reports unrevoked", genAtBind, genBefore)
				}
				select {
				case <-AuthRevokeNotify(r):
				case <-time.After(revokeBound):
					violation("revoked across the bump %d->%d but the channel stayed open for %s", genAtBind, genBefore, revokeBound)
				}
			case genBefore == genAtBind && genAfter == genAtBind:
				// No bump anywhere across the bracket ⇒ never detached ⇒ unrevoked
				// and still open. This is the only window in which the "open" half
				// may be asserted at all.
				if revokedMid || closedMid {
					violation("revoked=%v closed=%v while gen %d never moved across the bracket %d..%d", revokedMid, closedMid, genAtBind, genBefore, genAfter)
				}
			}
			// One-directional corollary, sound at any instant: a closed channel
			// means the hook already ran, and the detach it follows is permanent.
			if isClosedChan(AuthRevokeNotify(r)) && !AuthRevoked(r) {
				violation("channel closed at gen %d while the handle reports unrevoked", genAtBind)
			}
			w.WriteHeader(http.StatusOK)
		}))
	}

	for round := 0; round < rounds; round++ {
		release := make(chan struct{})
		h := handlerFor(release)
		var inFlight, revoker sync.WaitGroup
		start := make(chan struct{})
		regBefore := srv.AuthnCenter().RegistryStats().Registered

		for i := 0; i < clients; i++ {
			inFlight.Add(1)
			go func() {
				defer inFlight.Done()
				<-start
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", live.Load().(string)))
				switch rec.Code {
				case http.StatusOK:
				case http.StatusUnauthorized, http.StatusTooManyRequests:
					rejected.Add(1)
				default:
					unexpected.Add(1)
					badCode.Store(int64(rec.Code))
				}
			}()
		}
		// The revoker bumps while the registrars are in flight: this is the
		// interleave the card asks for, not a joined-up approximation of it.
		revoker.Add(1)
		go func() {
			defer revoker.Done()
			<-start
			for k := 0; k < 3; k++ {
				live.Store(tokens[(round+k+1)%len(tokens)])
				if _, _, ok := srv.authRefreshRemoteGate(); !ok {
					t.Errorf("round %d: the revoker's refresh must succeed", round)
				}
			}
		}()

		close(start)
		revoker.Wait()
		close(release)
		inFlight.Wait()

		finalGen := srv.AuthnCenter().Snapshot().AuthGen
		servedNow := int(served.Swap(0))
		mu.Lock()
		roundCaptures := captured
		captured = nil
		mu.Unlock()

		// Every serve captured exactly one request, and every captured request
		// is a ledger entry the ledger accepted in this round: refusals register
		// nothing, so the two counters must be equal, not merely correlated.
		if len(roundCaptures) != servedNow {
			t.Fatalf("round %d: %d captures for %d served requests", round, len(roundCaptures), servedNow)
		}
		if got := srv.AuthnCenter().RegistryStats().Registered - regBefore; got != uint64(servedNow) {
			t.Fatalf("round %d: the ledger accepted %d registrations for %d served requests", round, got, servedNow)
		}
		for _, r := range roundCaptures {
			b := authBindingFromRequest(r)
			if b == nil || b.reg == nil {
				t.Fatalf("round %d: a served remote request must be bound with a handle", round)
			}
			// A bind can never sit ahead of the authority (generations only grow),
			// and the two faces of the signal must agree once everyone joined —
			// every publish completed before this join, so the equality is exact
			// here and only here.
			if gen := b.reg.Gen(); gen > finalGen {
				t.Fatalf("round %d: served at gen %d, ahead of the authority's %d", round, gen, finalGen)
			}
			if AuthRevoked(r) != isClosedChan(AuthRevokeNotify(r)) {
				t.Fatalf("round %d: revoked=%v but the channel disagrees, gen %d", round, AuthRevoked(r), b.reg.Gen())
			}
		}
		if len(violations) != 0 {
			first := violations[0]
			n := len(violations)
			violations = nil
			t.Fatalf("round %d: %d in-handler binding violations, first: %s", round, n, first)
		}

		if got := unexpected.Load(); got != 0 {
			t.Fatalf("round %d: %d requests got the wrong status (last %d); a revoked generation must be refused, an ahead one is impossible here", round, got, badCode.Load())
		}
		unexpected.Store(0)
		rejectedNow := int(rejected.Swap(0))
		// One request, one outcome: served or refused, never silently dropped.
		if servedNow+rejectedNow != clients {
			t.Fatalf("round %d: %d served + %d refused != %d clients", round, servedNow, rejectedNow, clients)
		}

		if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
			t.Fatalf("round %d: %d bindings leaked past the join", round, got)
		}
		if st := srv.AuthnCenter().RegistryStats(); st.Panics != 0 {
			t.Fatalf("round %d: a revoke hook panicked, panics=%d", round, st.Panics)
		}
	}
}

// TestRefreshRemoteGateTokenAndGenerationAreOneSnapshot pins the invariant the
// whole T14 binding rests on, and which nothing else here proves: the token the
// main-site gate compares against and the generation the request binds to are
// read from ONE authority snapshot, so they can never be torn apart. Because a
// generation bumps exactly when the raw token changes, "generation → credential"
// is a function: one generation can never map to two different credentials, and
// an unadvanced generation implies an unchanged credential (§2.2 第 7 条's
// precondition). Failure output names generations, counters and synthetic
// credential indexes only — never a credential value (§2.2 第 8 条; the
// credentials here are labels "cred-<n>" and only <n> is ever printed).
//
// Four segments, in increasing exposure to concurrency:
//
//   - S1 deterministic spine: no concurrency, the loader hands over a fresh
//     credential every call, so the gate MUST bump exactly one generation per
//     call; the ledger stays single-valued and the returned pair is re-checked
//     against the authority. Scheduler-free: this is where a gate that takes its
//     generation from the wrong source dies without any race at all.
//   - S2 ack spine: the rotator advances only when asked, and the round is
//     joined on its install counter before the gate is called. Single actor
//     again, so the credential the rotator installed is provably the one the
//     gate must return, at prevGen+1. Liveness is workload-decided here: N acked
//     rotations and exactly N generation steps, no wall-clock, no threshold.
//   - S3 concurrent gate (carries mutation (d)): six goroutines post rotation
//     requests and call the gate, recording every returned pair and re-checking
//     it against the authority, so a bump landing between the token read and the
//     generation read shows up as a torn pair.
//   - S4 concurrent gate through withAuth (carries mutation (t)): the same
//     property from behind the gate — a request served at the authority's current
//     generation must carry that generation's credential. A gate that refreshes
//     twice, comparing the token of the first and binding the generation of the
//     second, serves exactly that contradiction.
//
// The rotator is request-driven on purpose. A free-spinning rotator starves when
// the machine is busy, which made the old liveness gate (a count of observed
// generations) red on correct code and thinned the S3/S4 interleaves; now
// rotation progress is a function of gate work, and the gates below are counts
// of work the test itself performed.
func TestRefreshRemoteGateTokenAndGenerationAreOneSnapshot(t *testing.T) {
	const (
		spineCalls = 64
		ackSpine   = 64
		// Four readers over 15000 calls keeps the total interleaving volume high
		// while letting each generation live long enough that an honest observation
		// of the same generation exists: a torn pair is only provable when the
		// generation it names was also read honestly. Ten concurrent readers mint a
		// generation every microsecond and the witness window disappears.
		gateRoutines = 4
		gateCalls    = 15000
		e2eRoutines  = 6
		e2eCalls     = 700
		ackBound     = 10 * time.Second
	)
	const credPrefix = "cred-"

	var (
		mu         sync.Mutex
		byGen      = map[uint64]uint64{}
		violations []string
	)
	violation := func(format string, args ...any) {
		mu.Lock()
		violations = append(violations, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	var issued atomic.Uint64
	cred := func() string { return credPrefix + strconv.FormatUint(issued.Add(1), 10) }
	credIndex := func(tok string) (uint64, bool) {
		if !strings.HasPrefix(tok, credPrefix) {
			return 0, false
		}
		n, err := strconv.ParseUint(strings.TrimPrefix(tok, credPrefix), 10, 64)
		return n, err == nil
	}
	// record installs gen→credential-index: one generation carries exactly one
	// credential, because a generation is minted by exactly one applied raw value
	// and never re-minted (T10's state machine). The message is built under the
	// lock and reported after it is dropped: mu is not reentrant and violation
	// takes it too.
	//
	// There is deliberately no credential→generation ledger here. Over a mutable
	// token source that direction is NOT sound: before the PR #166 review fix
	// (arbitration VALID) a refresh that read an older value could be applied
	// after a newer one and lift that older credential onto a fresh generation;
	// Refresh is now serialised by refreshMu so application order is load-start
	// order, but a credential-keyed ledger would still be the wrong shape for a
	// concurrent observer and is not added here.
	record := func(who string, gen uint64, idx uint64) {
		var msg string
		mu.Lock()
		if prev, seen := byGen[gen]; seen && prev != idx {
			msg = fmt.Sprintf("%s: gen %d maps to credential #%d and #%d (torn token/generation)", who, gen, prev, idx)
		}
		byGen[gen] = idx
		mu.Unlock()
		if msg != "" {
			violation("%s", msg)
		}
	}
	pollViolations := func(when string) {
		t.Helper()
		mu.Lock()
		n := len(violations)
		first := ""
		if n != 0 {
			first = violations[0]
		}
		violations = nil
		mu.Unlock()
		if n != 0 {
			t.Fatalf("%s: %d invariant violations, first: %s", when, n, first)
		}
	}

	srv := newAuthLifecycleServer(t)
	var live atomic.Value
	first := cred()
	live.Store(first)
	srv.authLoader = func() (string, error) { return live.Load().(string), nil }
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("the baseline must be established before any segment: ok=%v initialized=%v", res.OK, res.Initialized)
	}
	idx0, ok := credIndex(first)
	if !ok {
		t.Fatal("the baseline credential must be inside the synthetic index space")
	}
	record("baseline", 0, idx0)

	// recheck is the same-source judgment: while the authority still sits at the
	// generation the gate returned, it must still hold the credential the gate
	// returned with it. The pair is read in one Snapshot.
	recheck := func(who string, gen uint64, idx uint64) {
		snap := srv.AuthnCenter().Snapshot()
		if snap.AuthGen != gen {
			return
		}
		want, known := credIndex(snap.Token)
		if !known {
			violation("%s: the authority holds a credential outside the synthetic space at gen %d", who, gen)
			return
		}
		if want != idx {
			violation("%s: returned gen %d with credential #%d while gen %d holds #%d (torn read)", who, gen, idx, gen, want)
		}
	}

	// The request-driven rotator: it advances the credential only when the gate
	// side asks, bumps the install counter, and is joined on it.
	req := make(chan struct{}, 512)
	var posted, installed atomic.Int64
	quit := make(chan struct{})
	rotDone := make(chan struct{})
	go func() {
		defer close(rotDone)
		for {
			select {
			case <-quit:
				return
			case <-req:
				live.Store(cred())
				installed.Add(1)
			}
		}
	}()
	// post asks for one rotation; a full queue means the rotator already has a
	// backlog, so the caller proceeds — rotations are already in flight.
	post := func() {
		select {
		case req <- struct{}{}:
			posted.Add(1)
		default:
		}
	}
	// waitInstalled joins on installed rotations. Count-based, so machine load
	// changes only how long it takes, never whether it can pass.
	waitInstalled := func(n int64, who string) {
		deadline := time.Now().Add(ackBound)
		for installed.Load() < n {
			if time.Now().After(deadline) {
				t.Fatalf("%s: rotator installed %d rotations, want %d — no rotation, no proof", who, installed.Load(), n)
			}
			runtime.Gosched()
		}
	}

	// S1 — deterministic spine.
	start := srv.AuthnCenter().Snapshot().AuthGen
	for k := 0; k < spineCalls; k++ {
		live.Store(cred())
		tok, gen, ok := srv.authRefreshRemoteGate()
		if !ok {
			t.Fatalf("S1 call %d reported an unknown token source", k)
		}
		idx, known := credIndex(tok)
		if !known {
			t.Fatalf("S1 call %d returned a credential outside the synthetic space (len %d)", k, len(tok))
		}
		record("S1", gen, idx)
		recheck("S1", gen, idx)
		// A fresh credential every call means exactly one generation per call.
		if want := start + uint64(k+1); gen != want {
			t.Fatalf("S1 call %d: gen=%d, want exactly %d (one bump per changed credential)", k, gen, want)
		}
	}
	if end := srv.AuthnCenter().Snapshot().AuthGen; end != start+spineCalls {
		t.Fatalf("S1 spine advanced %d generations, want %d", end-start, spineCalls)
	}
	pollViolations("S1 deterministic spine")

	// S2 — ack spine: one rotation, joined, then the gate must return exactly the
	// credential that was installed, one generation further.
	for k := 0; k < ackSpine; k++ {
		before := installed.Load()
		select {
		case req <- struct{}{}:
			posted.Add(1)
		case <-time.After(ackBound):
			t.Fatalf("S2 round %d: the rotator stopped consuming rotation requests", k)
		}
		waitInstalled(before+1, fmt.Sprintf("S2 round %d", k))
		wantTok := live.Load().(string)
		wantIdx, known := credIndex(wantTok)
		if !known {
			t.Fatalf("S2 round %d: the installed credential is outside the synthetic space", k)
		}
		tok, gen, ok := srv.authRefreshRemoteGate()
		if !ok {
			t.Fatalf("S2 round %d: the gate reported an unknown token source", k)
		}
		if tok != wantTok {
			t.Fatalf("S2 round %d: the gate returned a different credential than the one installed (lens %d vs %d)", k, len(tok), len(wantTok))
		}
		if want := start + uint64(spineCalls+k+1); gen != want {
			t.Fatalf("S2 round %d: gen=%d, want exactly %d", k, gen, want)
		}
		record("S2", gen, wantIdx)
		recheck("S2", gen, wantIdx)
	}
	pollViolations("S2 ack spine")

	// S3 — concurrent gate: the interleave mutation (d) is caught here.
	var wg sync.WaitGroup
	s3Start := make(chan struct{})
	for i := 0; i < gateRoutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-s3Start
			for k := 0; k < gateCalls; k++ {
				post()
				tok, gen, ok := srv.authRefreshRemoteGate()
				if !ok {
					violation("S3 call %d reported an unknown token source", k)
					return
				}
				idx, known := credIndex(tok)
				if !known {
					violation("S3 call %d returned a credential outside the synthetic space (len %d)", k, len(tok))
					return
				}
				record("S3", gen, idx)
				recheck("S3", gen, idx)
			}
		}()
	}
	close(s3Start)
	wg.Wait()
	waitInstalled(posted.Load(), "S3")
	pollViolations("S3 concurrent gate")

	// S4 — the same property behind withAuth: the credential of a served request
	// must belong to the generation it bound. Each client first asks the gate for
	// the (credential, generation) pair the authority actually holds, records that
	// truth pair, and then sends exactly that credential through withAuth. The
	// handler records the credential it was served with against the generation it
	// bound, so a gate that compares one snapshot and binds another leaves the same
	// credential recorded at two generations — retroactive, and therefore still red
	// long after the generations have moved on.
	var served, refused, unexpected atomic.Int64
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		genBound, bound := AuthGeneration(r)
		if !bound {
			violation("a served remote request must be bound to a generation")
			return
		}
		got, ok1 := credIndex(extractAuthToken(r))
		if !ok1 {
			violation("served at gen %d with a credential outside the synthetic space", genBound)
			return
		}
		// Retroactive ledger: this credential was just served at this generation.
		record("S4", genBound, got)
		// The credential on the request and the generation it bound are immutable
		// after the bind, so comparing them against one atomic Snapshot is exact
		// whenever the authority has not moved on since.
		snap := srv.AuthnCenter().Snapshot()
		if snap.AuthGen == genBound {
			want, ok2 := credIndex(snap.Token)
			if !ok2 {
				violation("the authority holds a credential outside the synthetic space at gen %d", genBound)
			} else if got != want {
				violation("served at the current gen %d with credential #%d while the authority holds #%d", genBound, got, want)
			}
		}
		served.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	s4Start := make(chan struct{})
	for i := 0; i < e2eRoutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-s4Start
			// One source address per goroutine: the failure limiter is per-IP.
			src := fmt.Sprintf("192.168.7.%d:12345", 10+i)
			for k := 0; k < e2eCalls; k++ {
				post()
				// Truth pair first: whatever the authority says it holds right now is
				// both the credential the request carries and the generation it must
				// bind to.
				tok, genT, okT := srv.authRefreshRemoteGate()
				if !okT {
					violation("S4 call %d: the truth refresh reported an unknown token source", k)
					return
				}
				idxT, known := credIndex(tok)
				if !known {
					violation("S4 call %d: the truth credential is outside the synthetic space", k)
					return
				}
				record("S4-truth", genT, idxT)
				rq := remoteRequest(http.MethodGet, "/test", tok)
				rq.RemoteAddr = src
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, rq)
				switch rec.Code {
				case http.StatusOK:
				case http.StatusUnauthorized, http.StatusTooManyRequests:
					refused.Add(1)
				default:
					unexpected.Add(1)
					violation("request %d from %s got status %d", k, src, rec.Code)
				}
			}
		}()
	}
	close(s4Start)
	wg.Wait()
	// Drain before retiring the rotator: posts still queued must be installed,
	// otherwise the join below could never reach equality and the segment would
	// report its own teardown as a product failure.
	waitInstalled(posted.Load(), "S4")
	close(quit)
	<-rotDone
	if got := served.Load(); got == 0 {
		t.Fatalf("S4 served nothing (refused=%d): the check proved nothing", refused.Load())
	}
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("S4: %d requests got a status outside 200/401/429", got)
	}
	pollViolations("S4 concurrent gate through withAuth")

	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("every segment must leave the ledger empty, live=%d", got)
	}
	mu.Lock()
	gensSeen := len(byGen)
	mu.Unlock()
	// Workload-decided floor: S1 and S2 alone account for spineCalls+ackSpine
	// distinct generations, each produced by one gate call the test made itself.
	if min := uint64(spineCalls + ackSpine); uint64(gensSeen) < min {
		t.Fatalf("the ledger holds %d generations, the spine produced %d", gensSeen, min)
	}
}
