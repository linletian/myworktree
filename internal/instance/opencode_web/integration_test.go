package opencode_web

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/store"
)

// startMockInstance boots the framework manager against the mock opencode
// binary (mode via OPENCODE_MOCK_MODE) and waits for Running + a port.
func startMockInstance(t *testing.T, mode string) (mgr *framework.Manager, instID, port, reqLog string) {
	t.Helper()
	mockSrc := filepath.Join("testdata", "opencode-mock.go")
	mockBin := filepath.Join(t.TempDir(), "opencode")
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not available")
	}

	build := exec.Command("go", "build", "-o", mockBin, mockSrc)
	out, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("build mock opencode: %v\n%s", err, out)
	}

	wtPath := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(wtPath, 0o755); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	storePath := filepath.Join(dir, "state.json")
	fs := store.FileStore{Path: storePath}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wtPath}},
	}); err != nil {
		t.Fatal(err)
	}

	reg := framework.NewRegistry()
	reg.Register(Driver{})
	mgr = framework.NewManager(reg, fs, nil)
	mgr.DataDir = dir
	mgr.Root = wtPath
	mgr.AuthToken = "test-token"

	t.Setenv("PATH", filepath.Dir(mockBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OPENCODE_MOCK_MODE", mode)
	reqLog = filepath.Join(t.TempDir(), "reqlog")
	t.Setenv("OPENCODE_MOCK_REQLOG", reqLog)

	inst, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1",
		Kind:       "opencode-web",
		Name:       "e2e-test",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got, err := mgr.Get(inst.ID)
		if err != nil {
			continue
		}
		if got.Status == "running" {
			var b Blob
			if json.Unmarshal(got.KindBlob, &b) == nil && b.Port != "" {
				return mgr, inst.ID, b.Port, reqLog
			}
		}
		if got.Status == "failed" {
			t.Fatalf("instance failed: last_error=%s", got.LastError)
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Fatalf("port not populated within 15s")
	return nil, "", "", ""
}

// waitForReqLog polls the mock request log until it contains want (a
// health-loop hit) or the deadline passes; returns the observed lines.
// Each poll rebuilds the snapshot from the current file content, so a
// timeout reports the file once instead of every re-read appended.
func waitForReqLog(t *testing.T, reqLog, want string) []string {
	t.Helper()
	deadline := time.Now().Add(healthInterval + 10*time.Second)
	var lines []string
	for time.Now().Before(deadline) {
		lines = nil
		if b, err := os.ReadFile(reqLog); err == nil {
			for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				if l != "" {
					lines = append(lines, l)
				}
			}
		}
		for _, l := range lines {
			if l == want {
				return lines
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return lines
}

func TestStartOpencodeWebEndToEnd(t *testing.T) {
	mgr, instID, port, reqLog := startMockInstance(t, "v1")
	defer func() { _ = mgr.Stop(instID) }()

	// The health loop must probe the v1 endpoint (major version 1 is
	// known from the mock's --version) — never /api/info.
	lines := waitForReqLog(t, reqLog, "/global/health")
	for _, l := range lines {
		if l != "/global/health" {
			t.Fatalf("health loop probed %q, want only /global/health (v1 mode), seen=%v", l, lines)
		}
	}
	if len(lines) == 0 {
		t.Fatal("health loop never probed /global/health (v1 mode)")
	}

	resp, err := http.Get("http://127.0.0.1:" + port + "/global/health")
	if err != nil {
		t.Fatalf("health GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", resp.StatusCode)
	}

	got, err := mgr.Get(instID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" {
		t.Fatalf("status after healthy v1 probe = %q, want running", got.Status)
	}
}

// TestStartOpencodeWebEndToEndV2 runs the full instance against the v2
// mock (issue #159): /global/health answers the SPA HTML fallback, only
// /api/info returns JSON. The health loop must hit /api/info and stay
// healthy despite the HTML trap, and Stop must still terminate cleanly.
func TestStartOpencodeWebEndToEndV2(t *testing.T) {
	mgr, instID, port, reqLog := startMockInstance(t, "v2")
	defer func() { _ = mgr.Stop(instID) }()

	lines := waitForReqLog(t, reqLog, "/api/info")
	for _, l := range lines {
		if l != "/api/info" {
			t.Fatalf("health loop probed %q, want only /api/info (v2 mode), seen=%v", l, lines)
		}
	}
	if len(lines) == 0 {
		t.Fatal("health loop never probed /api/info (v2 mode)")
	}

	client := &http.Client{Timeout: 5 * time.Second}
	get := func(path string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+port+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("opencode", "test-token")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		return resp
	}

	resp := get("/api/info")
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/api/info status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("/api/info content-type = %q, want application/json", ct)
	}

	// The SPA fallback trap must be live on this mock — the point of the
	// issue is that 200 text/html exists and must not read as healthy.
	trap := get("/global/health")
	defer trap.Body.Close()
	if ct := trap.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("v2 mock /global/health content-type = %q, want text/html SPA fallback", ct)
	}

	got, err := mgr.Get(instID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "running" {
		t.Fatalf("status with healthy /api/info and HTML on /global/health = %q, want running", got.Status)
	}
}
