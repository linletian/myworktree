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

// Issue #167 PR review: a spontaneous process exit whose terminal write
// fails is parked at stopping with empty intent and exit evidence. Stop
// on that park must complete only cleanup + persistence (never Kind.Stop
// or a new Spawn), never return ErrInvalidLifecycleTransition, and while
// persistence is still unconfirmed at the bound return ErrStopInProgress.
func TestIssue167StopOnExitPersistParkConvergesWithoutSignalOrSpawn(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, f)
	f.mgr.stopWaitBound = 250 * time.Millisecond
	releaseRetry := holdPersistRetrySleeps(f)
	defer releaseRetry()

	diskErr := errors.New("disk write refused")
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
	parked, ok := f.store.currentInstance(inst.ID)
	if !ok || parked.Status != StatusStopping.String() || parked.TerminationIntent != "" ||
		parked.StopAttemptFailed || parked.ExitCode != 7 {
		t.Fatalf("parked record status=%q intent=%q flag=%v exit_code=%d ok=%v, want stopping/empty/false/7/true",
			parked.Status, parked.TerminationIntent, parked.StopAttemptFailed, parked.ExitCode, ok)
	}

	// Persistence still failing: Stop waits bounded and reports ErrStopInProgress.
	start := time.Now()
	stopErr := f.mgr.Stop(inst.ID)
	elapsed := time.Since(start)
	if !errors.Is(stopErr, ErrStopInProgress) {
		t.Errorf("Stop while exit write failing = %v, want ErrStopInProgress (not ErrInvalidLifecycleTransition)", stopErr)
	}
	if elapsed > 2*time.Second {
		t.Errorf("bounded park Stop took %v, want near stopWaitBound (250ms)", elapsed)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls during exit-park convergence = %d, want 0 (process already exited)", n)
	}
	if got := f.kind.spawnCount(); got != 1 {
		t.Errorf("Spawn calls during exit-park convergence = %d, want unchanged 1", got)
	}

	// Clear disk failure and release background retry: Stop now converges to exited(7).
	f.store.setSaveFailureRule(nil)
	releaseRetry()
	if err := f.mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop after store recovered returned error: %v", err)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusExited.String() || got.ExitCode != 7 || got.StopAttemptFailed {
		t.Errorf("converged record status=%q exit_code=%d flag=%v, want exited/7/false", got.Status, got.ExitCode, got.StopAttemptFailed)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls after converged park = %d, want still 0", n)
	}
}

// When a transient single exit-write failure happens and no background
// sleep is holding the retry owner, Manager.Stop on the park completes
// the terminal persist synchronously and returns nil without Kind.Stop.
func TestIssue167StopOnTransientExitParkCompletesPersistSynchronously(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, f)
	f.mgr.stopWaitBound = 2 * time.Second
	// Keep the background owner asleep briefly so Stop itself proves it
	// can converge (bounded wait or its own retry registration) cleanly.
	releaseRetry := holdPersistRetrySleeps(f)
	defer releaseRetry()

	failedOnce := false
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		for _, in := range st.Instances {
			if in.ID == inst.ID && in.Status == StatusExited.String() && !failedOnce {
				failedOnce = true
				return errors.New("transient disk error")
			}
		}
		return nil
	})
	_ = f.mgr.MarkExited(inst.ID, 7)
	parked, _ := f.store.currentInstance(inst.ID)
	if parked.Status != StatusStopping.String() || parked.StopAttemptFailed {
		t.Fatalf("expected parked stopping with flag=false, got %+v", parked)
	}

	// Release sleeps now and call Stop; either the unique owner or Stop's
	// bounded wait lands exited(7) and returns nil.
	releaseRetry()
	if err := f.mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop on transient exit park returned %v, want nil", err)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusExited.String() || got.ExitCode != 7 {
		t.Errorf("final status=%q exit_code=%d, want exited/7", got.Status, got.ExitCode)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls = %d, want 0", n)
	}
}

// Exit-park committed while a startOperation is still registered in
// m.starts must also converge via Manager.Stop's startOperation branch,
// never mapping the empty intent to a new user_stop Kind.Stop signal.
func TestIssue167StopOnExitParkDuringInFlightStartConverges(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.mgr.stopWaitBound = 2 * time.Second
	startResult := f.startAsync(context.Background())
	issue167Receive(t, f.kind.spawnEntered, "spawn entry")

	// Simulate exit-park placeholder visible on the starting record's ID
	// (status=stopping, intent="", flag=false) with a failed single exit write.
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
	// Drive arbitrateExit directly against the visible starting record.
	id := ""
	for _, in := range f.store.currentState().Instances {
		id = in.ID
	}
	if id == "" {
		t.Fatal("no visible instance after spawn entered")
	}
	_ = f.mgr.arbitrateExit(id, f.mgr.currentGeneration(id), 9)
	parked, _ := f.store.currentInstance(id)
	if parked.Status != StatusStopping.String() || parked.TerminationIntent != "" {
		t.Fatalf("precondition park status=%q intent=%q, want stopping/empty", parked.Status, parked.TerminationIntent)
	}

	// Manager.Stop finds lookupStart first and enters stopStartOperation:
	// must route to convergeParkedStoppingExit, not enterStoppingOnce(user_stop).
	stopErr := f.mgr.Stop(id)
	if errors.Is(stopErr, ErrInvalidLifecycleTransition) {
		t.Fatalf("Stop on exit-park with startOperation returned ErrInvalidLifecycleTransition")
	}
	if stopErr != nil {
		t.Fatalf("Stop on exit-park with startOperation err=%v, want nil after persist converges", stopErr)
	}
	got, _ := f.store.currentInstance(id)
	if got.Status != StatusExited.String() {
		t.Errorf("final status=%q, want exited", got.Status)
	}
	if n := f.kind.stopCount(); n != 0 {
		t.Errorf("Kind.Stop calls = %d, want 0", n)
	}
	close(spawnGate)
	issue167Receive(t, startResult, "start completion")
}
