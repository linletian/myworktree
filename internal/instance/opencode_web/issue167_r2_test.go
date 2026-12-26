package opencode_web

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/framework"
)

// descendants167 enumerates the process tree below pid from
// /proc/<pid>/task/*/children on Linux or ps on macOS (recursively).
// Enumeration errors are returned, never silently treated as an empty tree.
func descendants167(pid int) ([]int, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("descendants167: invalid pid %d", pid)
	}
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("ps", "-axo", "pid=,ppid=").CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("descendants167: ps: %w (%s)", err, out)
		}
		children := map[int][]int{}
		foundRoot := false
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			if len(fields) != 2 {
				return nil, fmt.Errorf("descendants167: unexpected ps line %q", line)
			}
			p, err := strconv.Atoi(fields[0])
			if err != nil {
				return nil, fmt.Errorf("descendants167: parse ps pid %q: %w", fields[0], err)
			}
			ppid, err := strconv.Atoi(fields[1])
			if err != nil {
				return nil, fmt.Errorf("descendants167: parse ps ppid %q: %w", fields[1], err)
			}
			if p == pid {
				foundRoot = true
			}
			children[ppid] = append(children[ppid], p)
		}
		if !foundRoot {
			return nil, fmt.Errorf("descendants167: pid %d not found in ps output", pid)
		}
		seen := map[int]bool{pid: true}
		var walk func(int)
		walk = func(p int) {
			for _, c := range children[p] {
				if !seen[c] {
					seen[c] = true
					walk(c)
				}
			}
		}
		walk(pid)
		result := make([]int, 0, len(seen)-1)
		for p := range seen {
			if p != pid {
				result = append(result, p)
			}
		}
		return result, nil
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err != nil {
		return nil, fmt.Errorf("descendants167: stat /proc/%d: %w", pid, err)
	}
	seen := map[int]bool{}
	var walk func(int) error
	walk = func(p int) error {
		if seen[p] {
			return nil
		}
		seen[p] = true
		entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", p))
		if err != nil {
			return fmt.Errorf("descendants167: readir /proc/%d/task: %w", p, err)
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join("/proc", fmt.Sprintf("%d", p), "task", e.Name(), "children"))
			if err != nil {
				continue // task exited mid-enumeration
			}
			for _, f := range strings.Fields(string(b)) {
				c, err := strconv.Atoi(f)
				if err != nil {
					return fmt.Errorf("descendants167: parse child pid %q: %w", f, err)
				}
				if err := walk(c); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(pid); err != nil {
		return nil, err
	}
	delete(seen, pid)
	out := make([]int, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	return out, nil
}

func waitDead167(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !processAlive167(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pid %d still alive after 3s wait", pid)
}

// D-05: opencode mirror of dsh pump-cancel — a ready line arriving
// after cancellation must not publish ready.
func TestIssue167R2PumpCancelSuppressesLateReady(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	runCtx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{ready: framework.NewReadySignal(), exited: make(chan struct{}), cancel: cancel, wg: wg, instanceID: "r2-oc-pump"}
	go (Driver{}).pumpAndWatch(runCtx, h, pr)
	cancel()
	if _, err := io.WriteString(pw, "server listening on http://127.0.0.1:41143\n"); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	select {
	case <-h.ready.Channel():
		t.Fatal("ready published after cancellation")
	default:
	}
}

// D-02/F07R: Stop (and retry) reaps the old tree before a new
// Start; new/old PIDs never co-exist.
func TestIssue167R2ManagerRestartReapsOldTree(t *testing.T) {
	writeFakeOpencode(t, freePort167(t))
	mgr := newFakeManager167(t)
	inst, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "opencode-web", Name: "r2-oc-tree",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitRunning167(t, mgr, inst.ID)
	got, _ := mgr.Get(inst.ID)
	oldPID := got.PID
	oldDesc, err := descendants167(oldPID)
	if err != nil {
		t.Fatalf("enumerate old tree: %v", err)
	}
	t.Logf("old pid=%d descendants=%v", oldPID, oldDesc)
	if len(oldDesc) == 0 {
		t.Fatal("old process tree is empty: forking fake premise not established")
	}
	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := mgr.Stop(inst.ID); err != nil { // retry / re-entrant
		t.Fatalf("retry Stop: %v", err)
	}
	waitDead167(t, oldPID)
	for _, d := range oldDesc {
		waitDead167(t, d)
	}
	inst2, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "opencode-web", Name: "r2-oc-tree-2",
	})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	// LIFO: this cleanup runs before the t.TempDir cleanups. It
	// waits for the new leader AND every captured descendant, and
	// retains a leader-only path if newDesc was never captured.
	var newPID int
	var newDesc []int
	t.Cleanup(func() {
		if newPID == 0 {
			if g, gerr := mgr.Get(inst2.ID); gerr == nil {
				newPID = g.PID
			}
		}
		if newPID > 0 {
			_ = mgr.Stop(inst2.ID)
			waitDead167(t, newPID)
			for _, d := range newDesc {
				waitDead167(t, d)
			}
		}
	})
	waitRunning167(t, mgr, inst2.ID)
	got2, _ := mgr.Get(inst2.ID)
	newPID = got2.PID
	newDesc, err = descendants167(got2.PID)
	if err != nil {
		t.Fatalf("enumerate new tree: %v", err)
	}
	t.Logf("new pid=%d descendants=%v", got2.PID, newDesc)
	if len(newDesc) == 0 {
		t.Fatal("new process tree is empty: forking fake premise not established")
	}
	if got2.PID == oldPID || got2.PID <= 0 {
		t.Fatalf("new pid = %d, want distinct from old %d", got2.PID, oldPID)
	}
	waitDead167(t, oldPID)
	for _, d := range oldDesc {
		waitDead167(t, d)
	}
}

var _ = time.Second
