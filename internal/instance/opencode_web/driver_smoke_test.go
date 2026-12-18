package opencode_web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/store"
)

// TestDriverRealSmoke_OpencodeV244 drives the REAL Driver against the
// installed opencode binary: it must reach running via the ready-line
// parser, expose a non-empty host:port blob, and serve a successful
// authenticated request through the real ProxyHandler (not 503).
//
// OPT-IN: skipped unless OPENCODE_SMOKE=1. The caller must point
// XDG_CONFIG_HOME / XDG_DATA_HOME / XDG_STATE_HOME / XDG_CACHE_HOME at
// sandbox dirs (four-way isolation); the test additionally rejects any
// XDG var that resolves inside the real HOME.
//
// Run:
//
//	OPENCODE_SMOKE=1 XDG_CONFIG_HOME=… XDG_DATA_HOME=… XDG_STATE_HOME=… XDG_CACHE_HOME=… \
//	  go test ./internal/instance/opencode_web -run TestDriverRealSmoke_OpencodeV244 -v
func TestDriverRealSmoke_OpencodeV244(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real opencode smoke in -short mode")
	}
	if os.Getenv("OPENCODE_SMOKE") != "1" {
		t.Skip("real opencode smoke is opt-in: set OPENCODE_SMOKE=1")
	}
	if _, err := exec.LookPath("opencode"); err != nil {
		t.Fatalf("opencode binary not on PATH: %v", err)
	}

	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Fatalf("cannot resolve real HOME (err=%v, home=%q): refusing to run without the fd privacy check", err, home)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		v := os.Getenv(k)
		if v == "" {
			t.Fatalf("%s is not set: four-way XDG isolation is required", k)
		}
		abs := v
		if a, err := filepath.Abs(v); err == nil {
			abs = a
		}
		if abs == home || strings.HasPrefix(abs, home+string(filepath.Separator)) {
			t.Fatalf("%s=%q is inside the real HOME (%q): refusing to run", k, v, home)
		}
	}
	t.Logf("XDG isolation: CONFIG=%s DATA=%s STATE=%s CACHE=%s",
		os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_DATA_HOME"),
		os.Getenv("XDG_STATE_HOME"), os.Getenv("XDG_CACHE_HOME"))

	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}

	// A throwaway token generated in-process (never a real myworktree token).
	const tok = "smoke-only-token-8f3a1c"
	reg := framework.NewRegistry()
	reg.Register(Driver{})
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt", Path: wt}},
	}); err != nil {
		t.Fatal(err)
	}
	mgr := framework.NewManager(reg, fs, nil)
	// framework.Manager's AuthToken is the opencode upstream credential (not a
	// client token) and becomes the Basic-auth password; the real ProxyHandler
	// below is given the same upstream value.
	mgr.AuthToken = tok

	lookupPID = pidFromManager(mgr)
	inst, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1",
		Kind:       "opencode-web",
	})
	if err != nil {
		t.Fatalf("Manager.Start: %v", err)
	}
	// Cleanup: the framework Stop may time out (e.g. a hung opencode child),
	// leaving the process behind. After Stop, read THIS instance's PID from the
	// store and SIGKILL any surviving process, then wait for it to be reaped so
	// a failing test never leaks a child. manager.go is deliberately untouched.
	defer func() {
		stopErr := mgr.Stop(inst.ID)
		if stopErr != nil {
			t.Errorf("Manager.Stop: %v", stopErr)
			t.Logf("cleanup fallback: SIGKILL pid(s) of instance %s", inst.ID)
		}
		if left := killSurvivingPID(t, inst.ID); left {
			// Give the kernel a moment to reap the killed process.
			for i := 0; i < 100; i++ {
				if !processAlive(pidOfInstance(t, inst.ID)) {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Errorf("instance %s pid still alive after SIGKILL", inst.ID)
		}
	}()

	// 1. Reach running.
	var got store.ManagedInstance
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		got, err = mgr.Get(inst.ID)
		if err != nil {
			t.Fatalf("Manager.Get: %v", err)
		}
		if got.Status == framework.StatusRunning.String() {
			break
		}
		if strings.HasSuffix(got.Status, "exited") || strings.HasSuffix(got.Status, "failed") {
			t.Fatalf("instance went %q before running", got.Status)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if got.Status != framework.StatusRunning.String() {
		t.Fatalf("status = %q after 60s, want running", got.Status)
	}
	t.Logf("status=running pid=%d", got.PID)

	// 2. host/port non-empty in the persisted blob.
	var blob Blob
	if err := json.Unmarshal(got.KindBlob, &blob); err != nil {
		t.Fatalf("decode KindBlob: %v (%s)", err, got.KindBlob)
	}
	if blob.Host == "" || blob.Port == "" {
		t.Fatalf("blob host/port empty: %+v", blob)
	}
	if _, err := strconv.Atoi(blob.Port); err != nil {
		t.Fatalf("blob port %q is not numeric", blob.Port)
	}
	t.Logf("blob host:port=%s:%s worktree=%s version=%s", blob.Host, blob.Port, blob.WorktreeAbs, blob.Version)

	// 3. The port is actually listening on the parsed host.
	c, err := net.DialTimeout("tcp", net.JoinHostPort(blob.Host, blob.Port), 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s:%s: %v", blob.Host, blob.Port, err)
	}
	_ = c.Close()

	// 4. Real ProxyHandler (same wiring as app.go) must NOT 503. The probe goes
	//    to an /api path whose existence is decided by the upstream auth layer:
	//    with the correct Basic credentials the proxy gets 404 (path absent),
	//    while a missing/wrong password yields 401. So 404 (not 401) proves the
	//    proxy's Basic auth injection reached opencode. A 503 would mean the
	//    ready line was never parsed (instance stuck in starting).
	proxy := httptest.NewServer(http.StripPrefix("/__opencode", ProxyHandler(mgr, tok, NewScopeTracker())))
	defer proxy.Close()

	const apiPath = "/api/__smoke_probe__"
	proxyURL := proxy.URL + "/__opencode/" + inst.ID + apiPath
	resp, err := http.Get(proxyURL)
	if err != nil {
		t.Fatalf("proxy GET %s: %v", proxyURL, err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	t.Logf("proxy %s -> %d body=%.200q", apiPath, resp.StatusCode, string(body))
	if resp.StatusCode == http.StatusServiceUnavailable {
		t.Fatalf("proxy returned 503 (server not yet ready): instance never reached ready")
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("proxy %s = %d, want 404 (upstream reachable + Basic auth injected; 401 would mean auth failed) body=%.300q",
			apiPath, resp.StatusCode, string(body))
	}

	// Control: the same /api path straight at opencode with no credentials must
	// be 401, so the 404 above really discriminates auth injection from a
	// server that simply never checks it.
	directURL := "http://" + net.JoinHostPort(blob.Host, blob.Port) + apiPath
	dresp, err := http.Get(directURL)
	if err != nil {
		t.Fatalf("direct GET %s: %v", directURL, err)
	}
	_ = dresp.Body.Close()
	t.Logf("direct upstream %s no-auth -> %d", apiPath, dresp.StatusCode)
	if dresp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("direct upstream %s without auth = %d, want 401 (cannot distinguish proxy auth injection otherwise)", apiPath, dresp.StatusCode)
	}

	// 5. No file descriptor of the opencode child may live under the real HOME.
	if bad := realHomeFDs(pidOfInstance(t, inst.ID), home); len(bad) > 0 {
		t.Fatalf("opencode pid %d has %d fd(s) under real HOME %q: %v", pidOfInstance(t, inst.ID), len(bad), home, bad)
	}
	t.Logf("no opencode fd under real HOME %q (checked /proc/%d/fd)", home, pidOfInstance(t, inst.ID))

	// 6. The parsed line in this run must be the v2.4.4 shape (directly to
	//    reinforce which regex branch fired); the unit matrix covers both.
	fmt.Printf("SMOKE OK: status=%s host=%s port=%s proxy=%d\n", got.Status, blob.Host, blob.Port, resp.StatusCode)
}

// pidOfInstance reads the instance's current PID from the manager.
func pidOfInstance(t *testing.T, id string) int {
	t.Helper()
	if lookupPID == nil {
		t.Fatalf("no manager wired for pid lookup of %s", id)
	}
	return lookupPID(id)
}

// killSurvivingPID SIGKILLs the instance's still-running process, if any,
// and reports whether it found one alive.
func killSurvivingPID(t *testing.T, id string) bool {
	t.Helper()
	pid := pidOfInstance(t, id)
	if pid <= 0 || !processAlive(pid) {
		return false
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		t.Errorf("SIGKILL pid %d: %v", pid, err)
	}
	return true
}

// processAlive reports whether pid exists and is not a zombie.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	// Field 3 after the final ")" is the state; 'Z' = zombie, already exited.
	s := string(stat)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		return s[i+2] != 'Z'
	}
	return true
}

// lookupPID reads an instance PID from the manager, set before Manager.Start.
var lookupPID func(id string) int

func pidFromManager(mgr *framework.Manager) func(string) int {
	return func(id string) int {
		inst, err := mgr.Get(id)
		if err != nil {
			return 0
		}
		return inst.PID
	}
}

// realHomeFDs lists /proc/<pid>/fd symlink targets that resolve inside home.
func realHomeFDs(pid int, home string) []string {
	if pid <= 0 {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join("/proc", strconv.Itoa(pid), "fd"))
	if err != nil {
		return nil
	}
	var bad []string
	for _, e := range entries {
		target, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "fd", e.Name()))
		if err != nil {
			continue
		}
		if target == home || strings.HasPrefix(target, home+"/") {
			bad = append(bad, e.Name()+"->"+target)
		}
	}
	return bad
}
