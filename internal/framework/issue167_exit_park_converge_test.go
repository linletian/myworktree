package framework

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
)

// holdPersistRetrySleeps gates runPersistRetry's backoff sleep without
// racing: once hold is closed, current and future sleeps return at once.
func holdPersistRetrySleeps(f *issue167Fixture) (release func()) {
	hold := make(chan struct{})
	f.mgr.persistRetrySleep = func(time.Duration) {
		<-hold
	}
	var once sync.Once
	return func() { once.Do(func() { close(hold) }) }
}

// seedNoHandleRunningRecord writes a running record directly into the fake
// store WITHOUT a startOperation or m.running handle, so Manager.Stop has
// no handle to reclaim (pure exit-persist park convergence path).
func seedNoHandleRunningRecord(f *issue167Fixture, id string) {
	f.store.mu.Lock()
	f.store.current.Instances = append(f.store.current.Instances, store.ManagedInstance{
		ID: id, WorktreeID: "wt-1", Kind: f.kind.name, Status: StatusRunning.String(),
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	f.store.current.Version++
	f.store.mu.Unlock()
}

// Pure exit-persist park with NO handle and NO startOperation: Stop never
// signals Kind.Stop and never Spawns; on persistent store failure it waits
// bounded and returns ErrStopInProgress, and once store recovers it lands exited.
func TestIssue167StopOnExitPersistParkConvergesWithoutSignalOrSpawn(t *testing.T) {
	f := newIssue167Fixture(t)
	const id = "park-no-handle"
	seedNoHandleRunningRecord(f, id)
	f.mgr.stopWaitBound = 250 * time.Millisecond
	releaseRetry := holdPersistRetrySleeps(f)
	defer releaseRetry()

	diskErr := errors.New("disk write refused")
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		for _, in := range st.Instances {
			if in.ID == id && in.Status == StatusExited.String() {
				return diskErr
			}
		}
		return nil
	})

	if err := f.mgr.MarkExited(id, 7); !errors.Is(err, diskErr) {
		t.Fatalf("MarkExited error = %v, want %v", err, diskErr)
	}
	parked, ok := f.store.currentInstance(id)
	if !ok || parked.Status != StatusStopping.String() || parked.TerminationIntent != "" ||
		parked.StopAttemptFailed || parked.ExitCode != 7 {
		t.Fatalf("parked record status=%q intent=%q flag=%v exit_code=%d ok=%v, want stopping/empty/false/7/true",
			parked.Status, parked.TerminationIntent, parked.StopAttemptFailed, parked.ExitCode, ok)
	}

	start := time.Now()
	stopErr := f.mgr.Stop(id)
	elapsed := time.Since(start)
	if !errors.Is(stopErr, ErrStopInProgress) {
		t.Errorf("Stop while exit write failing = %v, want ErrStopInProgress (not ErrInvalidLifecycleTransition)", stopErr)
	}
	if elapsed > 2*time.Second {
		t.Errorf("bounded park Stop took %v, want near stopWaitBound (250ms)", elapsed)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls during pure no-handle exit-park convergence = %d, want 0", n)
	}
	if got := f.kind.spawnCount(); got != 0 {
		t.Errorf("Spawn calls during exit-park convergence = %d, want 0 (never Spawn again)", got)
	}

	f.store.setSaveFailureRule(nil)
	releaseRetry()
	if err := f.mgr.Stop(id); err != nil {
		t.Fatalf("Stop after store recovered returned error: %v", err)
	}
	got, _ := f.store.currentInstance(id)
	if got.Status != StatusExited.String() || got.ExitCode != 7 || got.StopAttemptFailed {
		t.Errorf("converged record status=%q exit_code=%d flag=%v, want exited/7/false", got.Status, got.ExitCode, got.StopAttemptFailed)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls after converged park = %d, want still 0", n)
	}
}

// Pure no-handle park with a transient one-shot exit-write failure:
// Stop bounded-waits on the unique persistence-retry owner and returns nil
// once exited(7) lands — zero Kind.Stop, zero Spawn.
func TestIssue167StopOnTransientExitParkCompletesPersistSynchronously(t *testing.T) {
	f := newIssue167Fixture(t)
	const id = "park-transient-no-handle"
	seedNoHandleRunningRecord(f, id)
	f.mgr.stopWaitBound = 2 * time.Second

	failedOnce := false
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		for _, in := range st.Instances {
			if in.ID == id && in.Status == StatusExited.String() && !failedOnce {
				failedOnce = true
				return errors.New("transient disk error")
			}
		}
		return nil
	})
	_ = f.mgr.MarkExited(id, 7)
	parked, _ := f.store.currentInstance(id)
	if parked.Status != StatusStopping.String() || parked.StopAttemptFailed {
		t.Fatalf("expected parked stopping with flag=false, got %+v", parked)
	}

	if err := f.mgr.Stop(id); err != nil {
		t.Fatalf("Stop on transient exit park returned %v, want nil", err)
	}
	got, _ := f.store.currentInstance(id)
	if got.Status != StatusExited.String() || got.ExitCode != 7 {
		t.Errorf("final status=%q exit_code=%d, want exited/7", got.Status, got.ExitCode)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls = %d, want 0", n)
	}
	if got := f.kind.spawnCount(); got != 0 {
		t.Errorf("Spawn calls = %d, want 0", got)
	}
}

// Park WITH a still-registered handle whose process ALREADY exited
// (k.Status(handle) == StatusExited): Stop routes handle through stopOperation
// which skips Kind.Stop (zero signals) and persists exit via writeExitDirect.
// A persist failure surfaces its real error without setting StopAttemptFailed
// and is finished by the unique background persistence-retry owner.
func TestIssue167StopOnParkWithExitedHandleSkipsKindStop(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawnState, _ := issue167StartRunning(t, f)
	f.mgr.stopWaitBound = 2 * time.Second
	releaseRetry := holdPersistRetrySleeps(f)
	defer releaseRetry()

	// Real exit: handle process is dead before MarkExited is reported.
	spawnState.setAlive(false)
	diskErr := errors.New("exit terminal disk error")
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		for _, in := range st.Instances {
			if in.ID == inst.ID && in.Status == StatusExited.String() {
				return diskErr
			}
		}
		return nil
	})
	if err := f.mgr.MarkExited(inst.ID, 7); !errors.Is(err, diskErr) {
		t.Fatalf("MarkExited error = %v, want %v", err, diskErr)
	}

	stopErr := f.mgr.Stop(inst.ID)
	if errors.Is(stopErr, ErrInvalidLifecycleTransition) || stopErr == nil {
		t.Fatalf("Stop on exited-handle park while persist failing = %v, want non-nil persist error", stopErr)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopping.String() || got.StopAttemptFailed || got.ExitCode != 7 {
		t.Errorf("while persist failing record status=%q flag=%v exit_code=%d, want stopping/false/7", got.Status, got.StopAttemptFailed, got.ExitCode)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls on already-exited handle = %d, want 0 (k.Status gate skipped signal)", n)
	}

	// Recover store: background persistence-retry owner finishes persist and
	// cleans m.running/m.stops via finishStopOperation — still zero Kind.Stop.
	f.store.setSaveFailureRule(nil)
	releaseRetry()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := f.store.currentInstance(inst.ID)
		if cur.Status == StatusExited.String() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, _ = f.store.currentInstance(inst.ID)
	if got.Status != StatusExited.String() || got.ExitCode != 7 || got.StopAttemptFailed {
		t.Errorf("after recovery status=%q exit_code=%d flag=%v, want exited/7/false", got.Status, got.ExitCode, got.StopAttemptFailed)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls after converged exit park = %d, want still 0", n)
	}
}

// Exit-park committed while startOperation is still in Spawn: Stop must NOT
// write terminal before handover or drop late handles. Run Stop async, verify
// it does not prematurely return success while Spawn is blocked, then release
// Spawn and verify the late handle's fate according to k.Status(handle).
func TestIssue167StopOnExitParkDuringInFlightStartConverges(t *testing.T) {
	for _, tc := range []struct {
		name       string
		handleDied bool
		wantStops  int
	}{
		{name: "late-handle-still-alive-gets-reclaimed", handleDied: false, wantStops: 1},
		{name: "late-handle-already-exited-zero-signal", handleDied: true, wantStops: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIssue167Fixture(t)
			spawnGate := make(chan struct{})
			f.kind.setSpawnGate(spawnGate)
			f.kind.setSpawnRespectCtx(false)
			f.mgr.stopWaitBound = 3 * time.Second
			releaseRetry := holdPersistRetrySleeps(f)
			defer releaseRetry()

			startResult := f.startAsync(context.Background())
			spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")
			id := spawn.ID
			if tc.handleDied {
				spawn.State.setAlive(false) // process died while Spawn still blocked
			}

			failedOnce := false
			f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
				for _, in := range st.Instances {
					if in.Status == StatusExited.String() && !failedOnce {
						failedOnce = true
						return errors.New("exit write failed")
					}
				}
				return nil
			})
			_ = f.mgr.arbitrateExit(id, f.mgr.currentGeneration(id), 9)
			parked, _ := f.store.currentInstance(id)
			if parked.Status != StatusStopping.String() || parked.TerminationIntent != "" {
				t.Fatalf("precondition park status=%q intent=%q, want stopping/empty", parked.Status, parked.TerminationIntent)
			}

			stopErrCh := make(chan error, 1)
			go func() { stopErrCh <- f.mgr.Stop(id) }()

			// Wait until start context cancelled by stopStartOperation.
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) && spawn.Ctx.Err() == nil {
				time.Sleep(5 * time.Millisecond)
			}
			if spawn.Ctx.Err() == nil {
				t.Fatal("stopStartOperation did not cancel start context")
			}
			// While Spawn is still gated, Stop must NOT claim success/finish handover.
			select {
			case e := <-stopErrCh:
				t.Fatalf("Stop returned before Spawn handover while Spawn still gated: %v", e)
			case <-time.After(100 * time.Millisecond):
			}

			close(spawnGate) // late handle handed over now
			var stopErr error
			select {
			case stopErr = <-stopErrCh:
			case <-time.After(4 * time.Second):
				t.Fatal("Stop did not return after Spawn gate released")
			}
			issue167Receive(t, startResult, "start completion")

			if errors.Is(stopErr, ErrInvalidLifecycleTransition) || stopErr != nil {
				t.Fatalf("Stop error = %v, want nil after late handle converged", stopErr)
			}
			got, _ := f.store.currentInstance(id)
			if st, perr := ParseStatus(got.Status); perr != nil || !IsTerminal(st) {
				t.Errorf("final status=%q, want a terminal status (exited/stopped/failed per owner)", got.Status)
			}
			if f.kind.liveHandleCount() != 0 {
				t.Errorf("liveHandleCount = %d after handover, want 0 (no leaked live handle)", f.kind.liveHandleCount())
			}
			if n := f.kind.stopCount(); n != tc.wantStops {
				t.Errorf("Kind.Stop calls = %d, want %d", n, tc.wantStops)
			}
			// Subsequent Stop on converged terminal record is idempotent and never leaks.
			if err := f.mgr.Stop(id); err != nil {
				t.Errorf("follow-up Stop err = %v", err)
			}
			if f.kind.liveHandleCount() != 0 {
				t.Errorf("liveHandleCount after follow-up Stop = %d, want 0", f.kind.liveHandleCount())
			}
		})
	}
}
