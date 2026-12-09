package app

import (
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
// (rework M5): in THIS file, every test that reaches config.Load — directly or
// through authn.ConfigLoader — points it at a t.TempDir() path (the M3①
// fixture counts its reads through that path function itself), so nothing in
// this file reads or writes the real ~/.config/myworktree/auth.json
// (AGENTS.md §8). Tests that inject a loader never touch any file at all.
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

// writeAuthToken writes auth.json holding token ("" = a successfully loaded
// EMPTY token) without ever echoing it.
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

// authTestConfigFile points config.Load at a temp auth.json holding token and
// returns its path so a test can rotate it like an external `mw config` would.
func authTestConfigFile(t *testing.T, token string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	writeAuthToken(t, path, token)
	restore := config.SetPathForTest(func() (string, error) { return path, nil })
	t.Cleanup(restore)
	return path
}

// newAuthLifecycleServer builds the package's isolated test server with the
// exact authentication fields New() assigns (centre + ConfigLoader + 1s), so
// the production accessors are exercised without touching the real user data
// dir. The injecting tests then replace authLoader.
func newAuthLifecycleServer(t *testing.T) *Server {
	t.Helper()
	srv, _ := newIsolatedTestServer(t, store.State{})
	srv.authRev = authn.New()
	srv.authLoader = authn.ConfigLoader()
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

// TestNewEstablishesCentreBaselineAndClientToken proves §5.B 第 1 条 through the
// production constructor: New() creates the centre and performs ONE initial
// Refresh through authn.ConfigLoader, establishing the baseline and the initial
// client token — and it never consults s.cfg.AuthToken for that.
func TestNewEstablishesCentreBaselineAndClientToken(t *testing.T) {
	authTestConfigFile(t, authTokAlpha)
	out := &lockedLogBuffer{}

	srv, err := New(Config{ListenAddr: "127.0.0.1:0", AuthToken: authTokFlag}, log.New(out, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	snap := srv.AuthnCenter().Snapshot()
	if !snap.BaselineSet || !snap.LastLoadOK {
		t.Fatalf("New() must leave a baselined, healthy authority: baseline=%v lastOK=%v", snap.BaselineSet, snap.LastLoadOK)
	}
	assertToken(t, snap.Token, authTokAlpha, "centre baseline token comes from auth.json")
	tok, ok := srv.authClientToken()
	if !ok {
		t.Fatal("the initial client token must be available after New()")
	}
	assertToken(t, tok, authTokAlpha, "initial client token is the file value, not the flag")
	if strings.Contains(out.String(), "[authn] initial token load failed") {
		t.Fatal("a healthy initial load must not log the failure line")
	}
	if strings.Contains(out.String(), authTokAlpha) || strings.Contains(out.String(), authTokFlag) {
		t.Fatal("no token, fragment or path may reach the log")
	}
}

// TestNewLogsTokenFreeFailureOnUnreadableFile proves the failure side of the
// same initial refresh: the authority stays unbaselined, the log line carries
// no token and no path, and the client token reports "unknown".
func TestNewLogsTokenFreeFailureOnUnreadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"auth_token":`), 0o600); err != nil {
		t.Fatalf("write truncated auth.json: %v", err)
	}
	restore := config.SetPathForTest(func() (string, error) { return path, nil })
	t.Cleanup(restore)

	out := &lockedLogBuffer{}
	srv, err := New(Config{ListenAddr: "127.0.0.1:0", AuthToken: authTokFlag}, log.New(out, "", 0))
	if err != nil {
		t.Fatalf("New() must not fail on an unreadable token file (the gate answers 503 instead): %v", err)
	}
	t.Cleanup(srv.Shutdown)

	if _, ok := srv.authClientToken(); ok {
		t.Fatal("a parse failure must leave the client token unknown, not empty-and-fine")
	}
	if srv.AuthnCenter().Snapshot().BaselineSet {
		t.Fatal("a failed initial load must not set a baseline")
	}
	logged := out.String()
	if !strings.Contains(logged, "[authn] initial token load failed") {
		t.Fatalf("the startup failure must be observable once in the log; log=%q", logged)
	}
	if strings.Contains(logged, path) || strings.Contains(logged, authTokFlag) {
		t.Fatalf("the failure line must carry neither the path nor a token; log=%q", logged)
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
		authTestConfigFile(t, authTokAlpha)
		srv := newAuthLifecycleServer(t)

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

	t.Run("good token still 302 with cookie", func(t *testing.T) {
		authTestConfigFile(t, authTokAlpha)
		srv := newAuthLifecycleServer(t)

		rec := httptest.NewRecorder()
		srv.handleLogin(rec, loginPost(authTokAlpha))
		if rec.Code != http.StatusFound {
			t.Fatalf("POST /login with the file token = %d, want 302", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/worktrees" {
			t.Fatalf("redirect target = %q, want /worktrees", loc)
		}
		var minted string
		for _, c := range rec.Result().Cookies() {
			if c.Name == "mw_token" {
				minted = c.Value
			}
		}
		assertToken(t, minted, authTokAlpha, "successful login must set mw_token")
	})

	t.Run("empty token file keeps the pre-existing accept and the flag never overrides", func(t *testing.T) {
		authTestConfigFile(t, "")
		srv := newAuthLifecycleServer(t)
		srv.cfg.AuthToken = authTokFlag

		rec := httptest.NewRecorder()
		srv.handleLogin(rec, loginPost(authTokFlag))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("POST /login with the FLAG token while auth.json is empty = %d, want 401 (§2.1: auth.json is the client truth)", rec.Code)
		}
	})
}

// TestWithAuthGatesThroughCentre pins that withAuth's decision comes from the
// centre and that every preserved behaviour is intact: 503 on unknown, empty
// token switches the remote gate off, mismatch keeps 401/302, loopback and
// same-origin bypass run before any refresh.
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

	t.Run("empty token passes", func(t *testing.T) {
		_, h := newHandler(t, func() (string, error) { return "", nil })
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("a successfully loaded EMPTY token = %d, want 200 (remote gate off, not everyone locked out)", rec.Code)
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

	t.Run("flag token is not a client credential", func(t *testing.T) {
		srv, h := newHandler(t, func() (string, error) { return authTokAlpha, nil })
		srv.cfg.AuthToken = authTokFlag
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokFlag))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("the -auth value must not authenticate a remote client (now %d, want 401) — §4.2 第 7 条", rec.Code)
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
		authTestConfigFile(t, authTokAlpha)
		_, h := newHandler(t, nil)

		cookieReq := remoteRequest(http.MethodGet, "/test", "")
		cookieReq.Header.Set("Cookie", "foo=bar; mw_token="+authTokAlpha+"; baz=qux")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, cookieReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("cookie session = %d, want 200", rec.Code)
		}

		urlTokenReq := remoteRequest(http.MethodGet, "/?token="+authTokAlpha, "")
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, urlTokenReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("address-bar token = %d, want 200", rec.Code)
		}
		var synced string
		for _, c := range rec.Result().Cookies() {
			if c.Name == "mw_token" {
				synced = c.Value
			}
		}
		assertToken(t, synced, authTokAlpha, "the address-bar token must still sync into mw_token")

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
		authTestConfigFile(t, "")
		srv := newAuthLifecycleServer(t)
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		centreAt(t, srv)
		if err := srv.validateSecurity(); err == nil {
			t.Fatal("an empty auth.json on a non-loopback listener must fail startup")
		}
	})

	t.Run("flag token cannot mask an empty file", func(t *testing.T) {
		authTestConfigFile(t, "")
		srv := newAuthLifecycleServer(t)
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		srv.cfg.AuthToken = authTokFlag
		centreAt(t, srv)
		if err := srv.validateSecurity(); err == nil {
			t.Fatal("a non-empty --auth must not validate a listener whose auth.json is empty (§2.1 显式 -auth 新语义)")
		}
	})

	t.Run("unreadable file cannot be masked either", func(t *testing.T) {
		// A directory in place of auth.json: os.ReadFile fails with EISDIR
		// deterministically, permission bits and root included.
		path := t.TempDir()
		restore := config.SetPathForTest(func() (string, error) { return path, nil })
		t.Cleanup(restore)

		srv := newAuthLifecycleServer(t)
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		srv.cfg.AuthToken = authTokFlag
		if _, ok := srv.authClientToken(); ok {
			t.Fatal("an unreadable auth.json must report no client token")
		}
		if err := srv.validateSecurity(); err == nil {
			t.Fatal("an unreadable auth.json must fail a non-loopback startup even with --auth set")
		}
	})

	t.Run("file value wins over a different flag value", func(t *testing.T) {
		authTestConfigFile(t, authTokAlpha)
		srv := newAuthLifecycleServer(t)
		srv.cfg.ListenAddr = "0.0.0.0:8080"
		srv.cfg.AuthToken = authTokFlag
		centreAt(t, srv)
		if err := srv.validateSecurity(); err != nil {
			t.Fatalf("a non-empty auth.json must validate the listener whatever the flag says: %v", err)
		}
		assertToken(t, srv.cfg.AuthToken, authTokFlag, "--auth keeps its own value for the opencode upstream")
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
		authTestConfigFile(t, "")
		srv := newAuthLifecycleServer(t)
		srv.cfg.ListenAddr = "127.0.0.1:8080"
		if err := srv.validateSecurity(); err != nil {
			t.Fatalf("loopback keeps the existing trust model, got %v", err)
		}
	})

	t.Run("non-loopback Start fails before binding anything", func(t *testing.T) {
		authTestConfigFile(t, "")
		srv := newAuthLifecycleServer(t)
		srv.cfg.ListenAddr = "0.0.0.0:0"
		srv.cfg.AuthToken = authTokFlag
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
	path := authTestConfigFile(t, authTokAlpha)
	srv := newAuthLifecycleServer(t)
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
	path := authTestConfigFile(t, authTokAlpha)
	srv := newAuthLifecycleServer(t)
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
	path := authTestConfigFile(t, authTokAlpha)
	out := &lockedLogBuffer{}
	srv := newAuthLifecycleServer(t)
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
	authTestConfigFile(t, authTokAlpha)
	srv := newAuthLifecycleServer(t)
	srv.cfg.ListenAddr = "127.0.0.1:0"

	rogue := authn.NewPollerWithInterval(srv.AuthnCenter(), authn.ConfigLoader(), 10*time.Millisecond)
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
	authTestConfigFile(t, authTokAlpha)
	srv := newAuthLifecycleServer(t)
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
	reclaim := authn.NewPollerWithInterval(srv.AuthnCenter(), authn.ConfigLoader(), 10*time.Millisecond)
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
	if _, ok := srv.authRefreshForRequest(); !ok {
		t.Fatal("the per-request gate must still resolve a loader and answer ok")
	}
	if got := atomic.LoadInt64(&pathResolutions); got != 1 {
		t.Fatalf("one explicit request must cost exactly one resolution, got %d", got)
	}
	// Two and a half production poll intervals: enough to catch a poller that
	// exists but ticks slowly, cheap enough for the suite. The structural proof
	// above (no poller was ever built) is the primary one.
	time.Sleep(2*authn.DefaultPollInterval + 500*time.Millisecond)
	if got := atomic.LoadInt64(&pathResolutions); got != 1 {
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
	free := authn.NewPollerWithInterval(srv.AuthnCenter(), authn.ConfigLoader(), 10*time.Millisecond)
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
	reclaim := authn.NewPollerWithInterval(srv.AuthnCenter(), authn.ConfigLoader(), 10*time.Millisecond)
	if err := reclaim.Start(); err != nil {
		t.Fatalf("%s: the rollback must have released the authority's poller slot: %v", branch, err)
	}
	reclaim.Stop()
}

// TestStartRollsBackPollerWhenDataDirCreationFails guards M1 at app.go:674:
// dataDir is a path UNDER A REGULAR FILE, so os.MkdirAll fails with ENOTDIR
// deterministically (root included, no permissions involved, no sandbox).
func TestStartRollsBackPollerWhenDataDirCreationFails(t *testing.T) {
	authTestConfigFile(t, authTokAlpha)
	srv := newAuthLifecycleServer(t)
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
	authTestConfigFile(t, authTokAlpha)
	srv := newAuthLifecycleServer(t)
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
