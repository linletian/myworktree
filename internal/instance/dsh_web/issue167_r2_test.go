package dsh_web

import (
	"context"
	"errors"
	"fmt"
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

// F03R: closeProxy waits for an in-flight starter instead of
// returning success before the proxy exists.
func TestIssue167R2CloseWaitsForStarter(t *testing.T) {
	h := &Handle{instanceID: "r2-starter"}
	h.beginProxyStarter()
	done := make(chan error, 1)
	go func() { done <- h.closeProxy() }()
	select {
	case err := <-done:
		t.Fatalf("closeProxy returned while starter in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	calls := 0
	h.installProxyClose(func() { calls++ })
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("closeProxy after install: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closeProxy still blocked after install")
	}
	if calls != 1 {
		t.Fatalf("closeFn calls = %d, want 1", calls)
	}
}

// F03R: concurrent closeProxy calls wait for the in-flight close
// and both observe the same real close error.
func TestIssue167R2ConcurrentCloseWaitsAndSharesError(t *testing.T) {
	h := &Handle{instanceID: "r2-concurrent"}
	sentinel := errors.New("proxy close boom")
	release := make(chan struct{})
	var calls int32
	var mu sync.Mutex
	h.installProxyClose(h.wrapProxyClose(func() error {
		<-release
		mu.Lock()
		calls++
		mu.Unlock()
		return sentinel
	}))
	// install with no prior request does not run the fn; start two
	// closers now.
	results := make(chan error, 2)
	go func() { results <- h.closeProxy() }()
	go func() { results <- h.closeProxy() }()
	select {
	case err := <-results:
		t.Fatalf("closeProxy returned while close in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	for i := 0; i < 2; i++ {
		select {
		case err := <-results:
			if !errors.Is(err, sentinel) {
				t.Fatalf("closeProxy error = %v, want sentinel", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent closeProxy did not return")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("closeFn calls = %d, want 1", calls)
	}
}

// D-04: Stop surfaces a failing proxy close via errors.Is.
func TestIssue167R2StopReturnsProxyCloseError(t *testing.T) {
	h, _, _ := revHandle167(t, "sh", "-c", "sleep 30")
	sentinel := errors.New("stop proxy boom")
	h.installProxyClose(h.wrapProxyClose(func() error { return sentinel }))
	err := (&Driver{}).Stop(framework.NewHandle(kindName, h), 1)
	if !errors.Is(err, sentinel) {
		t.Fatalf("Stop error = %v, want errors.Is sentinel", err)
	}
}

// D-07: proxy death before binding is cached and reported once.
func TestIssue167R2MarkProxyDeadBeforeBinding(t *testing.T) {
	h, _, _ := revHandle167(t, "sh", "-c", "sleep 30")
	h.markProxyDead("pre-bind death")
	p := &revPublisher{}
	(&Driver{}).SetPublishers(framework.NewHandle(kindName, h), p)
	if len(p.failed) != 1 || p.failed[0] != "pre-bind death" {
		t.Fatalf("MarkFailed after binding = %v, want [pre-bind death]", p.failed)
	}
	_ = (&Driver{}).Stop(framework.NewHandle(kindName, h), 1)
}

// buildForkingDshWrapper wraps the mock dsh with a shell that
// forks a real sleep child and kills both on SIGTERM, so the
// process tree under the managed PID is non-empty.
func buildForkingDshWrapper(t *testing.T, mockBin string) string {
	t.Helper()
	wrapper := filepath.Join(t.TempDir(), "dsh-fork")
	script := "#!/bin/sh\n" +
		"\"$MOCK_DSH\" \"$@\" & mockpid=$!\n" +
		"sleep 30 & child=$!\n" +
		"trap 'kill $mockpid $child 2>/dev/null; exit 143' TERM INT\n" +
		"wait $mockpid; rc=$?\n" +
		"kill $child 2>/dev/null\n" +
		"exit $rc\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MOCK_DSH", mockBin)
	return wrapper
}

// D-02/F07R2: Stop (and retry) reaps the whole old tree — including
// captured descendant PIDs — before a new Start; new/old never
// co-exist. Hermetic: waits for full reap and stops the new
// instance via t.Cleanup registered after all t.TempDir calls.
func TestIssue167R2ManagerRestartReapsOldTree(t *testing.T) {
	mockBin := buildMockDsh(t)
	wrapper := buildForkingDshWrapper(t, mockBin)
	mgr, wtPath := newTestManager(t, wrapper)
	inst, err := mgr.Start(context.Background(), framework.StartParams{
		WorktreeID: "wt1", Kind: "dsh-web", Name: "r2-tree",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	_ = waitRunning(t, mgr, inst.ID)
	got, _ := mgr.Get(inst.ID)
	oldPID := got.PID
	oldDesc, err := descendants167(oldPID)
	if err != nil {
		t.Fatalf("enumerate old tree: %v", err)
	}
	t.Logf("old pid=%d descendants=%v", oldPID, oldDesc)
	if len(oldDesc) == 0 {
		t.Fatal("old process tree is empty: forking wrapper premise not established")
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
		WorktreeID: "wt1", Kind: "dsh-web", Name: "r2-tree-2",
	})
	if err != nil {
		t.Fatalf("second Start: %v", err)
	}
	// LIFO: this cleanup runs before the t.TempDir cleanups. It
	// waits for both leaders AND every captured descendant, retains
	// a leader-only path if newDesc was never captured, and removes
	// the store/driver temp dirs with a bounded retry before
	// t.TempDir's own RemoveAll runs. That absorbs late background
	// state.json.lock / state.json.tmp writes (SaveWithVersion uses
	// os.MkdirAll + temp rename) after leader/descendant reap under
	// cold-cache parallel load, which otherwise race RemoveAll's
	// readdir/rmdir into ENOTEMPTY.
	var newPID int
	var newDesc []int
	t.Cleanup(func() {
		_ = mgr.Stop(inst.ID)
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
		// Pre-remove t.TempDir-managed store/data dirs within a bounded
		// window; t.TempDir's subsequent RemoveAll on an absent path is a no-op.
		for _, dir := range []string{mgr.DataDir, filepath.Dir(wtPath)} {
			if dir == "" {
				continue
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				err := os.RemoveAll(dir)
				if err == nil {
					if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Logf("cleanup: %s still settling after 3s (last err=%v)", dir, err)
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	})
	_ = waitRunning(t, mgr, inst2.ID)
	got2, _ := mgr.Get(inst2.ID)
	newPID = got2.PID
	newDesc, err = descendants167(got2.PID)
	if err != nil {
		t.Fatalf("enumerate new tree: %v", err)
	}
	t.Logf("new pid=%d descendants=%v", got2.PID, newDesc)
	if len(newDesc) == 0 {
		t.Fatal("new process tree is empty: forking wrapper premise not established")
	}
	if got2.PID == oldPID || got2.PID <= 0 {
		t.Fatalf("new pid = %d, want distinct from old %d", got2.PID, oldPID)
	}
	waitDead167(t, oldPID)
	for _, d := range oldDesc {
		waitDead167(t, d)
	}
	_ = exec.Command
}

// F03R2: a close requested before starter registration forbids
// the starter; a late install still closes the handed fn once.
func TestIssue167R2CloseBeforeStarterRegistrationForbidsStarter(t *testing.T) {
	h := &Handle{instanceID: "r2-close-first"}
	if err := h.closeProxy(); err != nil {
		t.Fatalf("first closeProxy: %v", err)
	}
	if h.beginProxyStarter() {
		t.Fatal("beginProxyStarter returned true after a close request; starter must be forbidden")
	}
	calls := 0
	h.installProxyClose(func() { calls++ })
	if calls != 1 {
		t.Fatalf("late install close calls = %d, want 1", calls)
	}
}
