package opencode_web

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/store"
)

func processAlive167(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}

func freePort167(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// writeFakeOpencode installs a scripted `opencode` on PATH: --version
// reports 2.4.4; serve prints the listening line then sleeps until
// SIGTERM (trap exits 0) or SIGKILL.
func writeFakeOpencode(t *testing.T, port int) {
	t.Helper()
	binDir := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo \"opencode 2.4.4\"; exit 0; fi\n" +
		"echo \"server listening on http://127.0.0.1:" + itoa167(port) + "\"\n" +
		"sleep 30 & child=$!\n" +
		"trap 'kill $child 2>/dev/null; exit 0' TERM\n" +
		"while true; do sleep 0.2; done\n"
	if err := os.WriteFile(filepath.Join(binDir, "opencode"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func itoa167(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func newFakeManager167(t *testing.T) *framework.Manager {
	t.Helper()
	dir := t.TempDir()
	wt := filepath.Join(dir, "wt")
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
	}); err != nil {
		t.Fatal(err)
	}
	reg := framework.NewRegistry()
	reg.Register(Driver{})
	mgr := framework.NewManager(reg, fs, nil)
	mgr.DataDir = dir
	mgr.Root = wt
	mgr.AuthToken = "issue167-fake-token"
	return mgr
}

func waitRunning167(t *testing.T, mgr *framework.Manager, id string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got, err := mgr.Get(id)
		if err == nil && got.Status == "running" {
			return
		}
		if err == nil && got.Status == "failed" {
			t.Fatalf("instance failed: %s", got.LastError)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("instance did not become running")
}

// Issue167: preStart honours the startup ctx with its own bound.
func TestIssue167SpawnPreStartCancellation(t *testing.T) {
	d := Driver{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := d.Spawn(ctx, framework.SpawnParams{
			InstanceID: "oc-cancel-1", WorktreePath: t.TempDir(),
			PreStart: "sleep 30",
		})
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Spawn error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Spawn did not return after startup ctx cancellation")
	}
}

// Issue167: Stop escalates SIGTERM→SIGKILL with bounded reap wait
// and is re-entrant on a stubborn helper.
func TestIssue167StopSIGKILLEscalationBounded(t *testing.T) {
	d := Driver{}
	cmd := exec.Command("sh", "-c", "trap '' TERM; while true; do sleep 0.2; done")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Logf("stubborn helper old pid=%d", pid)
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg}
	go d.wait(runCtx, h)
	// Let the helper install its TERM trap before signalling.
	time.Sleep(300 * time.Millisecond)
	start := time.Now()
	if err := d.Stop(framework.NewHandle("opencode-web", h), 1); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed < time.Second || elapsed > 12*time.Second {
		t.Fatalf("Stop elapsed = %s, want bounded [1s, 12s)", elapsed)
	}
	if processAlive167(pid) {
		t.Fatalf("pid %d still alive after Stop", pid)
	}
	if err := d.Stop(framework.NewHandle("opencode-web", h), 1); err != nil {
		t.Fatalf("second Stop (re-entrant): %v", err)
	}
}

// Issue167: mgr Stop reaps old PID; a fresh Start gets a distinct
// PID with the old one still dead.
func TestIssue167ManagerStopThenRestartNewPID(t *testing.T) {
	writeFakeOpencode(t, freePort167(t))
	mgr := newFakeManager167(t)
	inst, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "opencode-web", Name: "issue167-oc",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunning167(t, mgr, inst.ID)
	got, _ := mgr.Get(inst.ID)
	if got.PID <= 0 {
		t.Fatalf("old pid missing: %+v", got)
	}
	oldPID := got.PID
	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if processAlive167(oldPID) {
		t.Fatalf("old pid %d still alive after mgr.Stop", oldPID)
	}
	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("second mgr.Stop: %v", err)
	}
	inst2, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "opencode-web", Name: "issue167-oc-2",
	})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	defer func() { _ = mgr.Stop(inst2.ID) }()
	waitRunning167(t, mgr, inst2.ID)
	got2, _ := mgr.Get(inst2.ID)
	t.Logf("old pid=%d new pid=%d", oldPID, got2.PID)
	if got2.PID == oldPID || got2.PID <= 0 {
		t.Fatalf("new pid = %d, want distinct from old %d", got2.PID, oldPID)
	}
	if processAlive167(oldPID) {
		t.Fatalf("old pid %d alive alongside new pid %d", oldPID, got2.PID)
	}
}
