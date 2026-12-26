package framework

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"encoding/json"

	"myworktree/internal/store"
)

func parkHandleRunningPresent(m *Manager, id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.running[id]
	return ok
}

func parkWaitUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// PR round 2 review (reclaimLateHandle ErrLifecycleAlreadyTerminal branch):
// the store row already reached a terminal exited status before a late Spawn
// handle handed over. reclaimLateHandle must NOT drop a live handle just
// because the row is terminal: it runs stopOperation which skips Kind.Stop
// if k.Status(handle) is already exited and signals/reclaims if still alive,
// never overwriting the terminal row.
func TestIssue167LateHandleOnTerminalExitedRecordStillReclaimed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		handleDead bool
		wantStops  int
	}{
		{name: "terminal-row-live-late-handle-reclaimed", handleDead: false, wantStops: 1},
		{name: "terminal-row-dead-late-handle-zero-signal", handleDead: true, wantStops: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIssue167Fixture(t)
			spawnGate := make(chan struct{})
			f.kind.setSpawnGate(spawnGate)
			f.kind.setSpawnRespectCtx(false)
			f.mgr.stopWaitBound = 3 * time.Second

			startResult := f.startAsync(context.Background())
			spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")
			id := spawn.ID

			// Healthy store: early exit fact lands directly as terminal exited
			// while Spawn is still blocked. Record becomes terminal BEFORE
			// late handle returns.
			if err := f.mgr.MarkExited(id, 5); err != nil {
				t.Fatalf("MarkExited before late handover: %v", err)
			}
			if cur, _ := f.store.currentInstance(id); cur.Status != StatusExited.String() {
				t.Fatalf("precondition status=%q, want exited", cur.Status)
			}
			if tc.handleDead {
				spawn.State.setAlive(false)
			}

			close(spawnGate)
			res := issue167Receive(t, startResult, "start completion")
			if res.Err != nil {
				t.Fatalf("Start returned error: %v", res.Err)
			}
			cur, _ := f.store.currentInstance(id)
			if cur.Status != StatusExited.String() || cur.ExitCode != 5 {
				t.Errorf("final record status=%q exit_code=%d, want exited/5 (terminal not overwritten)", cur.Status, cur.ExitCode)
			}
			if n := f.kind.stopCount(); n != tc.wantStops {
				t.Errorf("Kind.Stop calls = %d, want %d (live handle reclaimed / dead handle zero-signal)", n, tc.wantStops)
			}
			if f.kind.liveHandleCount() != 0 {
				t.Errorf("liveHandleCount = %d, want 0 (no leaked live handle)", f.kind.liveHandleCount())
			}
			_ = parkWaitUntil(time.Second, func() bool { return !parkHandleRunningPresent(f.mgr, id) })
			if f.mgr.lookupStart(id) != nil || parkHandleRunningPresent(f.mgr, id) {
				t.Errorf("registries not cleaned after handover: lookupStart=%v running=%v",
					f.mgr.lookupStart(id) != nil, parkHandleRunningPresent(f.mgr, id))
			}
		})
	}
}

// PR round 2 comment 2: spawnCommitted detects empty-intent stopping park after
// SetPublishers (real path: driver Publisher.MarkExited -> arbitrateExit ->
// parkExitPersistFailure). Handle must NOT be dropped from m.running without
// reclaim, attempt/persist errors must NOT be swallowed by `_ =`, and returned
// inst must reflect fresh persisted status (never stale "starting").
func TestIssue167SpawnCommittedExitParkKeepsHandleAndReportsFreshState(t *testing.T) {
	t.Run("persistent-store-failure-returns-error-and-cleans-later", func(t *testing.T) {
		f := newIssue167Fixture(t)
		f.mgr.stopWaitBound = 200 * time.Millisecond
		releaseRetry := holdPersistRetrySleeps(f)
		defer releaseRetry()

		pubGate := make(chan struct{})
		f.kind.setPublisherGate(pubGate)
		startResult := f.startAsync(context.Background())
		bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")

		// Persistent exit write failure; fake process still alive (k.Status live).
		f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
			for _, in := range st.Instances {
				if in.ID == bound.ID && in.Status == StatusExited.String() {
					return errors.New("exit persist disk failure")
				}
			}
			return nil
		})
		if err := bound.Publisher.MarkExited(7); err == nil {
			t.Fatal("MarkExited returned nil despite failing exit persist")
		}
		parked, _ := f.store.currentInstance(bound.ID)
		if parked.Status != StatusStopping.String() || parked.StopAttemptFailed {
			t.Fatalf("precondition park status=%q flag=%v, want stopping/false", parked.Status, parked.StopAttemptFailed)
		}

		close(pubGate) // SetPublishers unblocks -> spawnCommitted line ~484 park branch
		res := issue167Receive(t, startResult, "start result")
		if res.Err == nil || errors.Is(res.Err, ErrInvalidLifecycleTransition) {
			t.Errorf("Start err = %v, want propagated non-nil persist failure (not swallowed and not transition error)", res.Err)
		}
		storeRow, _ := f.store.currentInstance(bound.ID)
		if storeRow.Status != StatusStopping.String() {
			t.Errorf("store status = %q while failure held, want stopping", storeRow.Status)
		}
		if res.Instance.Status != storeRow.Status {
			t.Errorf("returned Instance.Status = %q, want fresh store status %q (not stale starting)", res.Instance.Status, storeRow.Status)
		}
		// Handle must have been reclaimed even though persist is still unconfirmed.
		if f.kind.liveHandleCount() != 0 {
			t.Errorf("liveHandleCount = %d after first attempt, want 0 (handle reclaimed)", f.kind.liveHandleCount())
		}

		// Once store recovers, background persist retry owner finishes persist
		// and calls finishStopOperation, removing ri/sop from m.running/m.stops.
		f.store.setSaveFailureRule(nil)
		releaseRetry()
		if !parkWaitUntil(2*time.Second, func() bool {
			row, _ := f.store.currentInstance(bound.ID)
			return row.Status == StatusExited.String() && !parkHandleRunningPresent(f.mgr, bound.ID) && f.mgr.lookupStop(bound.ID) == nil
		}) {
			row, _ := f.store.currentInstance(bound.ID)
			t.Errorf("after store recovery status=%q running=%v lookupStop=%v, want exited and registries cleaned",
				row.Status, parkHandleRunningPresent(f.mgr, bound.ID), f.mgr.lookupStop(bound.ID) != nil)
		}
	})

	t.Run("transient-store-failure-returns-fresh-terminal-and-zero-signal", func(t *testing.T) {
		f := newIssue167Fixture(t)
		f.mgr.stopWaitBound = 200 * time.Millisecond
		releaseRetry := holdPersistRetrySleeps(f)
		defer releaseRetry()

		pubGate := make(chan struct{})
		f.kind.setPublisherGate(pubGate)
		startResult := f.startAsync(context.Background())
		bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")
		bound.State.setAlive(false) // real spontaneous exit: handle process already dead

		failedOnce := false
		f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
			for _, in := range st.Instances {
				if in.ID == bound.ID && in.Status == StatusExited.String() && !failedOnce {
					failedOnce = true
					return errors.New("one-shot exit persist failure")
				}
			}
			return nil
		})
		_ = bound.Publisher.MarkExited(7)

		close(pubGate)
		res := issue167Receive(t, startResult, "start result")
		if res.Err != nil {
			t.Errorf("Start err = %v, want nil when first attempt persisted exit", res.Err)
		}
		storeRow, _ := f.store.currentInstance(bound.ID)
		if storeRow.Status != StatusExited.String() || storeRow.ExitCode != 7 {
			t.Errorf("store status=%q exit_code=%d, want exited/7", storeRow.Status, storeRow.ExitCode)
		}
		if res.Instance.Status != StatusExited.String() {
			t.Errorf("returned Instance.Status = %q, want exited (fresh record, not pre-Spawn starting snapshot)", res.Instance.Status)
		}
		if n := f.kind.stopCount(); n != 0 {
			t.Errorf("Kind.Stop calls = %d, want 0 (process already exited -> k.Status gate skips signal)", n)
		}
		if f.kind.liveHandleCount() != 0 || parkHandleRunningPresent(f.mgr, bound.ID) {
			t.Errorf("registries/handle leaked: liveHandles=%d running=%v", f.kind.liveHandleCount(), parkHandleRunningPresent(f.mgr, bound.ID))
		}
	})
}

// --- Real OS process probe kind (sleep) -------------------------------------

type parkOSProc struct {
	pid      int
	cmd      *exec.Cmd
	waitOnce sync.Once
}

type parkOSKind struct {
	name  string
	gate  chan struct{}
	mu    sync.Mutex
	procs []*parkOSProc
	stops int
}

func (k *parkOSKind) Manifest() KindInfo { return KindInfo{Name: k.name, Label: k.name} }
func (k *parkOSKind) Spawn(ctx context.Context, p SpawnParams) (Handle, *ReadySignal, error) {
	c := exec.Command("sleep", "30")
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		return Handle{}, nil, err
	}
	pr := &parkOSProc{pid: c.Process.Pid, cmd: c}
	k.mu.Lock()
	k.procs = append(k.procs, pr)
	k.mu.Unlock()
	<-k.gate // late Spawn ignores ctx cancel, hands over live OS process
	return NewHandle(k.name, pr), NewReadySignal(), nil
}
func (k *parkOSKind) Stop(h Handle, grace int) error {
	pr := h.Unwrap().(*parkOSProc)
	k.mu.Lock()
	k.stops++
	k.mu.Unlock()
	_ = syscall.Kill(-pr.pid, syscall.SIGKILL)
	pr.waitOnce.Do(func() { _ = pr.cmd.Wait() })
	return nil
}
func (k *parkOSKind) Status(h Handle) (Status, string) {
	pr := h.Unwrap().(*parkOSProc)
	if parkOSProcAlive(pr.pid) {
		return StatusRunning, ""
	}
	return StatusExited, ""
}
func (k *parkOSKind) ReadLogs(Handle, int64, int64) (string, int64, error) { return "", 0, nil }
func (k *parkOSKind) HTTPHint(string) string                               { return "" }
func (k *parkOSKind) RegisterHTTP(*http.ServeMux, string, Handle)          {}
func (k *parkOSKind) KindBlob(Handle) (json.RawMessage, error)             { return json.RawMessage(`{}`), nil }
func (k *parkOSKind) cleanupAll() {
	k.mu.Lock()
	procs := append([]*parkOSProc(nil), k.procs...)
	k.mu.Unlock()
	for _, pr := range procs {
		_ = syscall.Kill(-pr.pid, syscall.SIGKILL)
		pr.waitOnce.Do(func() { _ = pr.cmd.Wait() })
	}
}
func (k *parkOSKind) stopCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stops
}

func parkOSProcAlive(pid int) bool {
	if runtime.GOOS == "darwin" {
		return syscall.Kill(pid, 0) == nil
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	return len(f) >= 3 && f[2] != "Z" && f[2] != "X"
}

// Real OS process proof for both round-2 paths: parked starting with Spawn in
// flight, and record already terminal exited before late Spawn handle arrives.
func TestIssue167ExitParkLateHandleRealOSProcessReclaimed(t *testing.T) {
	for _, mode := range []string{"exit-persist-park", "already-exited-terminal"} {
		t.Run(mode, func(t *testing.T) {
			log := newIssue167EventLog()
			kind := &parkOSKind{name: "park-os-sleep", gate: make(chan struct{})}
			st := newIssue167FakeStore(log)
			reg := NewRegistry()
			reg.Register(kind)
			mgr := NewManager(reg, st, nil)
			t.Cleanup(kind.cleanupAll) // guaranteed process-group kill + Wait even on failure

			// Use worktree Root directly so resolveWorktree uses temp dir.
			startDone := make(chan struct {
				inst store.ManagedInstance
				err  error
			}, 1)
			go func() {
				in, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt-1", Root: t.TempDir(), Kind: kind.name, Name: "os-proc"})
				startDone <- struct {
					inst store.ManagedInstance
					err  error
				}{in, err}
			}()

			// Wait until sleep process exists as child of this test binary and Spawn gate blocked.
			var spawnedPID int
			if !parkWaitUntil(3*time.Second, func() bool {
				kind.mu.Lock()
				if len(kind.procs) > 0 {
					spawnedPID = kind.procs[0].pid
				}
				kind.mu.Unlock()
				return spawnedPID > 0 && parkOSProcAlive(spawnedPID)
			}) {
				t.Fatal("real OS sleep child not running before gate release")
			}
			var id string
			for _, in := range st.currentState().Instances {
				id = in.ID
			}
			if id == "" {
				t.Fatal("starting row not visible")
			}
			gen := mgr.currentGeneration(id)

			if mode == "exit-persist-park" {
				failedOnce := false
				st.setSaveFailureRule(func(_ int, s store.State, _ int64) error {
					for _, in := range s.Instances {
						if in.ID == id && in.Status == StatusExited.String() && !failedOnce {
							failedOnce = true
							return errors.New("one-shot exit persist failure")
						}
					}
					return nil
				})
				_ = mgr.arbitrateExit(id, gen, 9)
				mgr.stopWaitBound = 200 * time.Millisecond

				// Spawn still gated: Stop must NOT return nil success while handover incomplete.
				stop1Err := mgr.Stop(id)
				if !errors.Is(stop1Err, ErrStopInProgress) {
					t.Errorf("Stop #1 while Spawn blocked on exit park err=%v, want ErrStopInProgress (409 stop_in_progress at HTTP)", stop1Err)
				}
				close(kind.gate)
				res := <-startDone
				_ = res
				if !parkWaitUntil(3*time.Second, func() bool { return !parkOSProcAlive(spawnedPID) }) {
					t.Errorf("real OS process %d still alive after late handle handover", spawnedPID)
				}
			} else {
				// Healthy store: early exit fact writes terminal exited while Spawn still gated.
				if err := mgr.MarkExited(id, 0); err != nil {
					t.Fatalf("MarkExited healthy store: %v", err)
				}
				close(kind.gate)
				res := <-startDone
				_ = res
				if !parkWaitUntil(3*time.Second, func() bool { return !parkOSProcAlive(spawnedPID) }) {
					t.Errorf("real OS process %d still alive after late handle on terminal exited row", spawnedPID)
				}
			}

			if kind.stopCount() != 1 {
				t.Errorf("Kind.Stop calls on real OS handle = %d, want exactly 1", kind.stopCount())
			}
			// A subsequent Stop must not claim to need to stop anything still running.
			_ = mgr.Stop(id)
			if parkOSProcAlive(spawnedPID) {
				t.Errorf("real OS process %d alive after final Stop", spawnedPID)
			}
		})
	}
}
