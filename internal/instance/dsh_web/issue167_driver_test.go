package dsh_web

import (
	"context"
	"errors"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"myworktree/internal/framework"
)

// Issue167: preStart must honour the startup ctx (not a Background
// timeout), returning promptly on cancel without spawning the child.
func TestIssue167SpawnPreStartCancellation(t *testing.T) {
	mockBin := buildMockDsh(t)
	d := &Driver{DataDir: t.TempDir(), DshBin: mockBin}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := d.Spawn(ctx, framework.SpawnParams{
			InstanceID: "cancel-1", WorktreePath: t.TempDir(),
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

// Issue167: Stop escalates SIGTERM→SIGKILL with a bounded reap wait,
// returns once the stubborn process is reaped, and is re-entrant.
func TestIssue167StopSIGKILLEscalationBounded(t *testing.T) {
	d := &Driver{}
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
	if err := d.Stop(framework.NewHandle(kindName, h), 1); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed < time.Second || elapsed > 12*time.Second {
		t.Fatalf("Stop elapsed = %s, want bounded [1s, 12s)", elapsed)
	}
	if processAlive167(pid) {
		t.Fatalf("pid %d still alive after Stop", pid)
	}
	if err := d.Stop(framework.NewHandle(kindName, h), 1); err != nil {
		t.Fatalf("second Stop (re-entrant): %v", err)
	}
}

func processAlive167(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}

// Issue167: mgr Stop reaps the old PID before returning, a second
// Stop is a no-op, and a fresh Start gets a different PID with the
// old one still dead (no old/new co-existence).
func TestIssue167ManagerStopThenRestartNewPID(t *testing.T) {
	mockBin := buildMockDsh(t)
	mgr, _ := newTestManager(t, mockBin)
	inst, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "dsh-web", Name: "issue167-pid",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_ = waitRunning(t, mgr, inst.ID)
	got, err := mgr.Get(inst.ID)
	if err != nil || got.PID <= 0 {
		t.Fatalf("Get pid: got=%+v err=%v", got, err)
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
		WorktreeID: "wt1", Kind: "dsh-web", Name: "issue167-pid-2",
	})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	defer func() { _ = mgr.Stop(inst2.ID) }()
	_ = waitRunning(t, mgr, inst2.ID)
	got2, _ := mgr.Get(inst2.ID)
	t.Logf("old pid=%d new pid=%d", oldPID, got2.PID)
	if got2.PID == oldPID || got2.PID <= 0 {
		t.Fatalf("new pid = %d, want distinct from old %d", got2.PID, oldPID)
	}
	if processAlive167(oldPID) {
		t.Fatalf("old pid %d alive alongside new pid %d", oldPID, got2.PID)
	}
}
