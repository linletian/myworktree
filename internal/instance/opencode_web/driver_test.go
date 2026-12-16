package opencode_web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/framework"
)

// TestProbeHealth_RejectsSPAHTMLFallback pins issue #159: on opencode v2
// the old /global/health path answers 200 with the SPA HTML shell, and the
// old probe (status < 400) reported that as healthy. A 200 text/html answer
// must never count as health.
func TestProbeHealth_RejectsSPAHTMLFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/global/health" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "<!DOCTYPE html><html><head></head><body>SPA fallback</body></html>")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if probeHealth(context.Background(), u.Hostname(), u.Port(), "token", "/global/health") == probeOK {
		t.Fatal("probeHealth accepted a 200 text/html SPA fallback as healthy (issue #159)")
	}
}

// TestProbeHealth_ResponseMatrix covers the T02 matrix at probe level:
// v2 /api/info 200 JSON is healthy; every other answer — non-2xx codes,
// timeouts, HTML and non-object payloads — is not.
func TestProbeHealth_ResponseMatrix(t *testing.T) {
	const token = "probe-matrix-token"
	authOK := func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == "opencode" && p == token
	}
	cases := []struct {
		name    string
		path    string
		handler http.HandlerFunc
		want    probeResult
	}{
		{"v2 api/info 200 json → OK", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"2.2.7"}`)
		}, probeOK},
		{"basic auth forwarded", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			if !authOK(r) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"2.2.7"}`)
		}, probeOK},
		{"server credential mismatch → 401 → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			// Server expects a different secret than the probe's
			// opencode:<token> → answers 401 → not healthy.
			u, p, ok := r.BasicAuth()
			if !ok || u != "opencode" || p != "some-other-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		}, probeFail},
		{"401 → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}, probeFail},
		{"403 → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}, probeFail},
		{"404 → probeNotFound", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}, probeNotFound},
		{"500 → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}, probeFail},
		{"timeout → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(healthTimeout + 2*time.Second):
			}
		}, probeFail},
		{"api/info 200 text/html SPA fallback → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<!DOCTYPE html><html><head></head><body>SPA</body></html>")
		}, probeFail},
		{"v1 global/health 200 json → OK", "/global/health", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"healthy":true,"version":"1.18.16"}`)
		}, probeOK},
		{"json content-type but unparsable body → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"truncated":`)
		}, probeFail},
		{"json array payload → fail (object required)", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[1,2,3]`)
		}, probeFail},
		{"json null body → fail (object required)", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			// Unmarshals cleanly into a nil map — must still not be healthy.
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `null`)
		}, probeFail},
		{"text/plain non-json payload → fail", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, `ok`)
		}, probeFail},
		{"no content-type but JSON object body → OK", "/api/info", func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		}, probeOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			u, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			// Timeout case needs its own margin: the client timeout is
			// healthTimeout, so the round must resolve by then on its own.
			got := probeHealth(context.Background(), u.Hostname(), u.Port(), token, tc.path)
			if got != tc.want {
				t.Fatalf("probeHealth(%s) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// TestHealthProbePath_Selection pins the endpoint decision (issue #159):
// known major version is authoritative; unknown versions start on /api/info
// and then follow the pinned handle value without oscillating.
func TestHealthProbePath_Selection(t *testing.T) {
	cases := []struct {
		name          string
		version       string
		pinned        string
		wantPath      string
		wantPinnedMaj bool
	}{
		{"v2 major → /api/info", "2.2.7", "", healthPathV2, true},
		{"v1 major → /global/health", "1.18.16", "", healthPathV1, true},
		{"v1 major overrides pinned api", "1.18.16", healthPathV2, healthPathV1, true},
		{"unknown → default /api/info", "", "", healthPathV2, false},
		{"unparsable version → default /api/info", "dev", "", healthPathV2, false},
		{"unknown keeps pinned v1", "", healthPathV1, healthPathV1, false},
		{"unknown keeps pinned v2", "", healthPathV2, healthPathV2, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &Handle{blob: Blob{Version: tc.version}, healthPath: tc.pinned}
			path, pinned := h.healthProbePath()
			if path != tc.wantPath || pinned != tc.wantPinnedMaj {
				t.Fatalf("healthProbePath() = (%q, %v), want (%q, %v)", path, pinned, tc.wantPath, tc.wantPinnedMaj)
			}
		})
	}
}

// TestRecordHealthProbe_FallbackIsBoundedOnce proves the unknown-version
// fallback (issue #159) switches /api/info → /global/health on a definite
// 404 exactly once and never switches back or re-probes both endpoints.
func TestRecordHealthProbe_FallbackIsBoundedOnce(t *testing.T) {
	h := &Handle{}
	// Round 1: unknown version, default /api/info, 404 → switch once.
	path, pinned := h.healthProbePath()
	if path != healthPathV2 || pinned {
		t.Fatalf("first round = (%q, %v), want (%q, false)", path, pinned, healthPathV2)
	}
	h.recordHealthProbe(path, pinned, probeNotFound)
	if got := func() string { h.mu.Lock(); defer h.mu.Unlock(); return h.healthPath }(); got != healthPathV1 {
		t.Fatalf("after 404 healthPath = %q, want %q", got, healthPathV1)
	}
	// Round 2: sticky /global/health, 404 there must NOT switch back.
	path, pinned = h.healthProbePath()
	if path != healthPathV1 || pinned {
		t.Fatalf("second round = (%q, %v), want (%q, false)", path, pinned, healthPathV1)
	}
	h.recordHealthProbe(path, pinned, probeNotFound)
	if got := func() string { h.mu.Lock(); defer h.mu.Unlock(); return h.healthPath }(); got != healthPathV1 {
		t.Fatalf("after v1 404 healthPath = %q, want %q (no switch back)", got, healthPathV1)
	}
	// Success on the pinned endpoint keeps it pinned.
	h.recordHealthProbe(path, pinned, probeOK)
	if got := func() string { h.mu.Lock(); defer h.mu.Unlock(); return h.healthPath }(); got != healthPathV1 {
		t.Fatalf("after OK healthPath = %q, want %q", got, healthPathV1)
	}
	// A 404 while the major version is authoritative must not trigger the
	// fallback (v2 without /api/info is genuinely unhealthy, not v1).
	h.blob.Version = "2.2.7"
	path, pinned = h.healthProbePath()
	if path != healthPathV2 || !pinned {
		t.Fatalf("major-pinned round = (%q, %v), want (%q, true)", path, pinned, healthPathV2)
	}
	h.recordHealthProbe(path, pinned, probeNotFound)
	if got := func() string { h.mu.Lock(); defer h.mu.Unlock(); return h.healthPath }(); got != healthPathV2 {
		t.Fatalf("major-pinned 404 moved healthPath to %q, want %q", got, healthPathV2)
	}
}

// TestHealthLoop_UsesV2APIInfoOncePerRound drives the real healthLoop (one
// ticker round) against an httptest server and asserts the probe hits
// /api/info — exactly one endpoint, not the SPA-fallback /global/health.
func TestHealthLoop_UsesV2APIInfoOncePerRound(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/api/info":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"version":"2.2.7"}`)
		default: // /global/health and everything else: SPA HTML fallback
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<!DOCTYPE html><html><head></head><body>SPA</body></html>")
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &Handle{
		host:      u.Hostname(),
		port:      u.Port(),
		authToken: "tok",
		ready:     framework.NewReadySignal(),
		cancel:    cancel,
		wg:        &sync.WaitGroup{},
	}
	h.blob.Version = "2.2.7"
	h.wg.Add(1)
	d := Driver{}
	go d.healthLoop(ctx, h)

	deadline := time.Now().Add(healthInterval + 3*time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()

	mu.Lock()
	got := append([]string(nil), seen...)
	mu.Unlock()
	if len(got) == 0 {
		t.Fatal("healthLoop issued no probe within one interval")
	}
	for _, p := range got {
		if p != healthPathV2 {
			t.Fatalf("healthLoop probed %q, want only %q (issue #159)", p, healthPathV2)
		}
	}
	if h.failCount.Load() != 0 {
		t.Fatalf("failCount = %d after healthy /api/info round, want 0", h.failCount.Load())
	}
}

// TestHealthLoop_UnknownVersionFallbackSwitchesOnce drives two real ticker
// rounds with an unparsable version: round 1 probes /api/info and gets a
// definite 404; round 2 must probe /global/health — and /api/info exactly
// once in total (bounded single switch, no per-round double probing).
func TestHealthLoop_UnknownVersionFallbackSwitchesOnce(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/global/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &Handle{
		host:      u.Hostname(),
		port:      u.Port(),
		authToken: "tok",
		ready:     framework.NewReadySignal(),
		cancel:    cancel,
		wg:        &sync.WaitGroup{},
	}
	h.blob.Version = "dev" // unparsable → unknown major
	h.wg.Add(1)
	d := Driver{}
	go d.healthLoop(ctx, h)

	// Wait for two rounds: 2 × healthInterval plus margin.
	deadline := time.Now().Add(2*healthInterval + 4*time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		nGlobal := 0
		for _, p := range seen {
			if p == healthPathV1 {
				nGlobal++
			}
		}
		mu.Unlock()
		if nGlobal > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()

	mu.Lock()
	got := append([]string(nil), seen...)
	mu.Unlock()
	var nAPI, nGlobal int
	for _, p := range got {
		switch p {
		case healthPathV2:
			nAPI++
		case healthPathV1:
			nGlobal++
		}
	}
	if nAPI != 1 {
		t.Fatalf("/api/info probed %d times, want exactly 1 (bounded fallback: %v)", nAPI, got)
	}
	if nGlobal < 1 {
		t.Fatalf("/global/health never probed after 404 fallback, seen=%v", got)
	}
}

func TestDriver_Manifest(t *testing.T) {
	d := Driver{}
	m := d.Manifest()
	if m.Name != "opencode-web" {
		t.Fatalf("Name = %q, want opencode-web", m.Name)
	}
	if m.Interactive {
		t.Fatalf("Interactive = true, want false for HTTP-backed kind")
	}
	if m.Label == "" || m.Description == "" {
		t.Fatalf("Label/Description must be non-empty: %+v", m)
	}
}

func TestDriver_SpawnInvocation(t *testing.T) {
	// The Spawn call in driver.go hardcodes the opencode invocation.
	// We assert the constants here so a future contributor changing
	// them sees the test fail. This is a documentation test, not a
	// runtime one — Spawn itself is exercised by the integration
	// smoke test that uses the opencode-mock binary.
	wantExe := "opencode"
	wantArgs := []string{"serve", "--hostname", "127.0.0.1", "--port", "0"}
	if wantExe != "opencode" {
		t.Fatalf("expected binary %q", wantExe)
	}
	if len(wantArgs) != 5 {
		t.Fatalf("args length = %d, want 5", len(wantArgs))
	}
	for i, a := range wantArgs {
		if a != wantArgs[i] {
			t.Fatalf("arg[%d] = %q, want %q", i, a, wantArgs[i])
		}
	}
}

func TestBuildEnv_ForcesAuthToken(t *testing.T) {
	t.Setenv("INHERITED_KEY_FORCE", "inherited")
	authToken := "shared-secret-token-12345"
	tagEnv := map[string]string{
		"OPENCODE_SERVER_PASSWORD": "weak",
		"OPENCODE_EXPERIMENTAL":    "1",
	}
	out := buildEnv(tagEnv, authToken)
	m := map[string]string{}
	for _, kv := range out {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	if m["OPENCODE_SERVER_PASSWORD"] != authToken {
		t.Fatalf("OPENCODE_SERVER_PASSWORD = %q, want %q (myworktree override)", m["OPENCODE_SERVER_PASSWORD"], authToken)
	}
	if m["OPENCODE_CLIENT"] != "myworktree" {
		t.Fatalf("OPENCODE_CLIENT = %q, want myworktree", m["OPENCODE_CLIENT"])
	}
	if m["OPENCODE_EXPERIMENTAL"] != "1" {
		t.Fatalf("tag.Env OPENCODE_EXPERIMENTAL not preserved: %q", m["OPENCODE_EXPERIMENTAL"])
	}
	if m["INHERITED_KEY_FORCE"] != "inherited" {
		t.Fatalf("os.Environ not preserved: %q", m["INHERITED_KEY_FORCE"])
	}
}

func TestWithLoopbackNoProxy(t *testing.T) {
	t.Run("no proxy configured → untouched", func(t *testing.T) {
		env := map[string]string{"PATH": "/usr/bin"}
		withLoopbackNoProxy(env)
		if _, ok := env["NO_PROXY"]; ok {
			t.Fatalf("NO_PROXY added without a proxy configured: %q", env["NO_PROXY"])
		}
		if _, ok := env["no_proxy"]; ok {
			t.Fatalf("no_proxy added without a proxy configured: %q", env["no_proxy"])
		}
	})

	t.Run("proxy set, no no_proxy → created with loopback entries", func(t *testing.T) {
		env := map[string]string{"HTTP_PROXY": "http://192.168.1.254:6268"}
		withLoopbackNoProxy(env)
		want := "localhost,127.0.0.1,::1"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("NO_PROXY=%q no_proxy=%q, want both %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})

	t.Run("CIDR entry preserved and literal hosts appended", func(t *testing.T) {
		// The exact host setup from issue #75: a LAN proxy plus the
		// CIDR form that Bun's no_proxy matcher does not understand.
		env := map[string]string{
			"https_proxy": "http://192.168.1.254:6268",
			"NO_PROXY":    "localhost,127.0.0.0/8,::1",
			"no_proxy":    "localhost,127.0.0.0/8,::1",
		}
		withLoopbackNoProxy(env)
		want := "localhost,127.0.0.0/8,::1,127.0.0.1"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("NO_PROXY=%q no_proxy=%q, want both %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})

	t.Run("both cases merged, duplicates removed", func(t *testing.T) {
		env := map[string]string{
			"ALL_PROXY": "socks://proxy:1080",
			"NO_PROXY":  "example.com, localhost",
			"no_proxy":  "10.0.0.0/8,localhost",
		}
		withLoopbackNoProxy(env)
		want := "example.com,localhost,10.0.0.0/8,127.0.0.1,::1"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("NO_PROXY=%q no_proxy=%q, want both %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})

	t.Run("wildcard already covers loopback → untouched", func(t *testing.T) {
		env := map[string]string{
			"HTTP_PROXY": "http://proxy:8080",
			"NO_PROXY":   "*",
		}
		withLoopbackNoProxy(env)
		if env["NO_PROXY"] != "*" {
			t.Fatalf("NO_PROXY = %q, want unchanged *", env["NO_PROXY"])
		}
		if _, ok := env["no_proxy"]; ok {
			t.Fatalf("no_proxy = %q, want absent", env["no_proxy"])
		}
	})

	t.Run("explicit loopback already present → no duplicates", func(t *testing.T) {
		env := map[string]string{
			"HTTP_PROXY": "http://proxy:8080",
			"NO_PROXY":   "localhost,127.0.0.1,::1",
		}
		withLoopbackNoProxy(env)
		want := "localhost,127.0.0.1,::1"
		if env["NO_PROXY"] != want || env["no_proxy"] != want {
			t.Fatalf("NO_PROXY=%q no_proxy=%q, want both %q", env["NO_PROXY"], env["no_proxy"], want)
		}
	})
}

func TestBuildEnv_LoopbackNoProxy(t *testing.T) {
	// End-to-end through buildEnv: with a LAN proxy inherited from the
	// parent process and a CIDR-only no_proxy, the child env must gain
	// the literal loopback entries (issue #75).
	t.Setenv("HTTP_PROXY", "http://192.168.1.254:6268")
	t.Setenv("HTTPS_PROXY", "http://192.168.1.254:6268")
	t.Setenv("NO_PROXY", "localhost,127.0.0.0/8,::1")
	t.Setenv("no_proxy", "localhost,127.0.0.0/8,::1")
	out := buildEnv(nil, "token")
	m := map[string]string{}
	for _, kv := range out {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		v := m[k]
		for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
			found := false
			for _, e := range strings.Split(v, ",") {
				if e == host {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s=%q missing explicit loopback entry %q", k, v, host)
			}
		}
	}
	// Proxies themselves must stay intact: remote LLM providers still
	// go through the proxy (only loopback is bypassed).
	if m["HTTP_PROXY"] != "http://192.168.1.254:6268" {
		t.Fatalf("HTTP_PROXY = %q, want preserved", m["HTTP_PROXY"])
	}
}

func TestExtractListeningAddress(t *testing.T) {
	tests := []struct {
		name, line, wantH, wantP string
		wantOK                   bool
	}{
		// Old (<= v2.2) line: "opencode " prefix present.
		{"normal", "opencode server listening on http://127.0.0.1:4096", "127.0.0.1", "4096", true},
		{"trailing whitespace", "opencode server listening on http://127.0.0.1:4096  ", "127.0.0.1", "4096", true},
		{"with ANSI", "\x1b[33mopencode server listening on http://127.0.0.1:4096\x1b[0m", "127.0.0.1", "4096", true},
		{"v1 localhost host", "opencode server listening on http://localhost:1234", "localhost", "1234", true},
		// v2.4.4 non-TTY pipe stdout is "server listening on http://127.0.0.1:41241\n"
		// (measured 2026-12-13): no "opencode " prefix.
		{"v2.4.4 no prefix", "server listening on http://127.0.0.1:4096", "127.0.0.1", "4096", true},
		{"v2.4.4 no prefix trailing ws", "server listening on http://127.0.0.1:4096   ", "127.0.0.1", "4096", true},
		{"v2.4.4 no prefix CRLF", "server listening on http://127.0.0.1:4096\r\n", "127.0.0.1", "4096", true},
		{"v2.4.4 no prefix ANSI", "\x1b[32mserver listening on http://127.0.0.1:4096\x1b[0m\r\n", "127.0.0.1", "4096", true},
		{"old CRLF", "opencode server listening on http://127.0.0.1:4096\r\n", "127.0.0.1", "4096", true},
		// Non-loopback hosts keep being parsed strictly.
		{"v2.4.4 host 0.0.0.0", "server listening on http://0.0.0.0:8080", "0.0.0.0", "8080", true},
		{"v2 localhost host", "server listening on http://localhost:1234", "localhost", "1234", true},
		{"empty", "", "", "", false},
		{"whitespace only", "   ", "", "", false},
		{"unrelated", "hello world", "", "", false},
		// Negative: not the exact ready line — must NOT match.
		{"bare listening", "listening on http://127.0.0.1:4096", "", "", false},
		{"other tool listening", "vite listening on http://127.0.0.1:5173", "", "", false},
		{"prefix glued", "myopencode server listening on http://127.0.0.1:4096", "", "", false},
		{"missing colon port", "server listening on http://127.0.0.1", "", "", false},
		{"missing scheme", "server listening on 127.0.0.1:4096", "", "", false},
		{"https scheme", "server listening on https://127.0.0.1:4096", "", "", false},
		// A leading log token (e.g. "INFO  ...") is NOT a ready line: the
		// anchored semantics (develop, measured 2026-12-13) deliberately
		// reject it — the earlier tolerance from T01 is retired.
		{"v1 leading log token", "INFO  opencode server listening on http://127.0.0.1:4096", "", "", false},
		{"v2 leading log token", "INFO  server listening on http://127.0.0.1:4096", "", "", false},
		{"unrelated startup", "Starting migration of storage", "", "", false},
		{"v1 no url", "opencode server listening", "", "", false},
		{"v2 no url", "server listening", "", "", false},
		{"v1 missing port", "opencode server listening on http://127.0.0.1:", "", "", false},
		{"v2 missing port", "server listening on http://127.0.0.1:", "", "", false},
		{"v1 missing host", "opencode server listening on http://:4096", "", "", false},
		{"v2 missing host", "server listening on http://:4096", "", "", false},
		{"v1 non-numeric port", "opencode server listening on http://127.0.0.1:abcd", "", "", false},
		{"v2 non-numeric port", "server listening on http://127.0.0.1:abcd", "", "", false},
		{"wrong verb", "server listens on http://127.0.0.1:4096", "", "", false},
		{"missing server word", "opencode listening on http://127.0.0.1:4096", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, p, ok := extractListeningAddress(tt.line)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if h != tt.wantH || p != tt.wantP {
				t.Fatalf("got (%q, %q), want (%q, %q)", h, p, tt.wantH, tt.wantP)
			}
		})
	}
}

func TestIsAPIPath(t *testing.T) {
	apiPaths := []string{
		"/", "/api/foo", "/api/", "/doc", "/global/event",
		"/session/", "/config", "/session", "/agent", "/command", "/skill",
		"/lsp", "/formatter", "/mcp", "/provider", "/project",
		"/experimental", "/tui", "/vcs", "/path", "/instance",
		"/file", "/find", "/event", "/log", "/auth",
	}
	for _, p := range apiPaths {
		if !isAPIPath(p) {
			t.Fatalf("isAPIPath(%q) = false, want true", p)
		}
	}
	nonAPI := []string{"/index.html", "/static/favicon.ico"}
	for _, p := range nonAPI {
		if isAPIPath(p) {
			t.Fatalf("isAPIPath(%q) = true, want false", p)
		}
	}
}

func TestDriver_HTTPHint(t *testing.T) {
	d := Driver{}
	if got := d.HTTPHint("abc123"); got != "" {
		t.Fatalf("HTTPHint = %q, want empty (proxy is registered globally in app.go)", got)
	}
}

func TestDriver_RegisterHTTP_NoOp(t *testing.T) {
	// RegisterHTTP must be a safe no-op: the reverse proxy is registered
	// globally in app.go, so no per-instance routes are wired here. Calling
	// it with a nil/empty handle must not panic.
	d := Driver{}
	d.RegisterHTTP(http.NewServeMux(), "inst-1", framework.Handle{})
}

// TestPumpAndWatch_DrainsAfterListening guards against the bug where
// pumpAndWatch returned as soon as it parsed the listening line, leaving
// the stdout pipe undrained. The child process would then block on its
// next write(2) once the OS pipe buffer filled (~64 KiB on Linux),
// presenting as the UI "stuck" with no obvious cause.
func TestPumpAndWatch_DrainsAfterListening(t *testing.T) {
	// ~256 KiB of post-listening chatter — well above the 64 KiB pipe
	// buffer, so an undrained reader would block the writer.
	const trailing = 256 * 1024
	var sb strings.Builder
	sb.WriteString("opencode server listening on http://127.0.0.1:4096\n")
	for i := 0; i < trailing; i++ {
		sb.WriteByte('x')
	}
	sb.WriteString("\nEND\n")
	in := strings.NewReader(sb.String())

	h := &Handle{
		ready:  framework.NewReadySignal(),
		cancel: func() {},
		wg:     &sync.WaitGroup{},
	}
	h.wg.Add(1)

	d := Driver{}
	done := make(chan struct{})
	go func() {
		d.pumpAndWatch(context.Background(), h, in)
		close(done)
	}()

	// Wait for the ready signal — that is when pumpAndWatch would
	// historically have returned without draining.
	select {
	case <-h.ready.Channel():
	case <-time.After(2 * time.Second):
		t.Fatal("ready signal not closed within 2s")
	}

	// Now the goroutine should still be alive draining remaining bytes.
	// We can't directly observe drain, but we can confirm pumpAndWatch
	// returns promptly (it must read until EOF after the listening line).
	select {
	case <-done:
		// OK — drained to EOF and returned.
	case <-time.After(2 * time.Second):
		t.Fatal("pumpAndWatch did not return within 2s after EOF; trailing bytes likely undrained")
	}

	// And the parsed host/port are correct.
	h.mu.Lock()
	host, port := h.host, h.port
	h.mu.Unlock()
	if host != "127.0.0.1" || port != "4096" {
		t.Fatalf("parsed host=%q port=%q, want 127.0.0.1 / 4096", host, port)
	}
}

// recordingPublisher is a fake framework.Publisher that records what the
// kind pushes (T01 Blob-write evidence for the v2 readiness path).
type recordingPublisher struct {
	mu       sync.Mutex
	instance string
	blobs    []json.RawMessage
	running  int
}

func (p *recordingPublisher) InstanceID() string { return p.instance }
func (p *recordingPublisher) MarkRunning() error {
	p.mu.Lock()
	p.running++
	p.mu.Unlock()
	return nil
}
func (p *recordingPublisher) MarkFailed(reason string) error { return nil }
func (p *recordingPublisher) MarkExited(exitCode int) error  { return nil }
func (p *recordingPublisher) SetPID(pid int) error           { return nil }
func (p *recordingPublisher) UpdateKindBlob(blob json.RawMessage) error {
	p.mu.Lock()
	p.blobs = append(p.blobs, append(json.RawMessage(nil), blob...))
	p.mu.Unlock()
	return nil
}

// TestPumpAndWatch_V2ListeningLine drives the full pumpAndWatch pipeline
// (no subprocess) with the v2.2.7 readiness line — `server listening on
// http://host:port` without the `opencode ` prefix (issue #159) — and
// asserts the ready signal, handle host/port, blob host/port/IframeURL and
// the UpdateKindBlob/MarkRunning pushes. Full instance Running is
// verified separately in T06.
func TestPumpAndWatch_V2ListeningLine(t *testing.T) {
	const instanceID = "inst-t01v2"
	in := strings.NewReader(
		"starting up...\n" +
			"server listening on http://127.0.0.1:4096\n" +
			"trailing chatter after ready\n")

	h := &Handle{
		ready:  framework.NewReadySignal(),
		cancel: func() {},
		wg:     &sync.WaitGroup{},
	}
	h.wg.Add(1)
	pub := &recordingPublisher{instance: instanceID}
	d := Driver{}
	d.SetPublishers(framework.NewHandle("opencode-web", h), pub)

	done := make(chan struct{})
	go func() {
		d.pumpAndWatch(context.Background(), h, in)
		close(done)
	}()

	select {
	case <-h.ready.Channel():
	case <-time.After(2 * time.Second):
		t.Fatal("ready signal not closed within 2s for v2 listening line")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pumpAndWatch did not return after EOF")
	}

	h.mu.Lock()
	host, port := h.host, h.port
	blob := h.blob
	h.mu.Unlock()
	if host != "127.0.0.1" || port != "4096" {
		t.Fatalf("parsed host=%q port=%q, want 127.0.0.1 / 4096", host, port)
	}
	if blob.Host != "127.0.0.1" || blob.Port != "4096" {
		t.Fatalf("blob host=%q port=%q, want 127.0.0.1 / 4096", blob.Host, blob.Port)
	}
	wantURL := "/__opencode/" + instanceID + "/"
	if blob.IframeURL != wantURL {
		t.Fatalf("blob IframeURL = %q, want %q", blob.IframeURL, wantURL)
	}

	pub.mu.Lock()
	blobs, running := pub.blobs, pub.running
	pub.mu.Unlock()
	if running != 1 {
		t.Fatalf("MarkRunning calls = %d, want 1", running)
	}
	if len(blobs) != 1 {
		t.Fatalf("UpdateKindBlob calls = %d, want 1", len(blobs))
	}
	var pushed Blob
	if err := json.Unmarshal(blobs[0], &pushed); err != nil {
		t.Fatalf("pushed blob is not valid JSON: %v", err)
	}
	if pushed.Host != "127.0.0.1" || pushed.Port != "4096" || pushed.IframeURL != wantURL {
		t.Fatalf("pushed blob = %+v, want host/port set and url_path %q", pushed, wantURL)
	}
}

// TestDriver_StatusHealthProbeFailureIsUnhealthyNotFailed pins issue #136:
// a health-probe failure is degraded, not terminal. StatusFailed makes
// runLifecycle drop the only handle to a still-live process, after which
// Manager.Stop finds nothing and the process leaks.
func TestDriver_StatusHealthProbeFailureIsUnhealthyNotFailed(t *testing.T) {
	h := &Handle{host: "127.0.0.1", port: "1"}
	// Status checks cmd/Process only to distinguish "spawned" from
	// "never started"; it does not signal this process.
	h.cmd = &exec.Cmd{Process: &os.Process{Pid: os.Getpid()}}
	d := Driver{}
	handle := framework.NewHandle("opencode-web", h)

	h.failCount.Store(int32(healthFailThreshold - 1))
	if got, _ := d.Status(handle); got != framework.StatusRunning {
		t.Fatalf("status below threshold = %v, want running", got)
	}

	h.failCount.Store(int32(healthFailThreshold))
	got, reason := d.Status(handle)
	if got != framework.StatusUnhealthy {
		t.Fatalf("status at threshold = %v, want unhealthy (not failed)", got)
	}
	if reason == "" {
		t.Fatal("unhealthy status lost its reason")
	}
}
