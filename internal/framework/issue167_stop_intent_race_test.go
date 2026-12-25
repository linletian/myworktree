package framework

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
)

// Issue #167 PR review: a user Stop that read running -> user_stop races
// failure_teardown committing stopping+failure_teardown first. Persisted
// intent must win (PLAN §1.1 rule 5), and Manager.Stop must converge
// (join current attempt or bounded ErrStopInProgress) rather than return
// ErrInvalidLifecycleTransition.

// Variant A: concurrent failure_teardown has already registered its
// stopOperation (Kind.Stop in flight and gated). Losing user_stop joins
// with a bounded wait -> ErrStopInProgress, persisted intent untouched,
// and once gate releases the background owner finishes failed exactly once.
func TestIssue167StopRacingFailureTeardownJoinsInFlightWithoutIntentOverwrite(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, f)
	f.mgr.stopWaitBound = 200 * time.Millisecond

	kindStopGate := make(chan struct{})
	f.kind.setStopGate(kindStopGate)
	ri, ok := issue167RunningHandle(f.mgr, inst.ID)
	if !ok {
		t.Fatal("running handle not registered")
	}
	gen, handle := ri.generation, ri.handle

	var once sync.Once
	teardownErr := make(chan error, 1)
	f.store.setPreCommit(func(_ int, st store.State, _ int64) {
		for _, in := range st.Instances {
			if in.ID == inst.ID && in.Status == StatusStopping.String() && in.TerminationIntent == string(TerminationIntentUserStop) {
				once.Do(func() {
					_, err := f.mgr.beginFailureTeardown(inst.ID, gen, handle, "proxy failure")
					teardownErr <- err
				})
			}
		}
	})

	stopErr := f.mgr.Stop(inst.ID)
	select {
	case terr := <-teardownErr:
		if terr != nil {
			t.Fatalf("concurrent beginFailureTeardown err=%v", terr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("concurrent beginFailureTeardown did not complete entry")
	}
	if errors.Is(stopErr, ErrInvalidLifecycleTransition) {
		t.Fatalf("Stop returned ErrInvalidLifecycleTransition on benign failure_teardown race")
	}
	if !errors.Is(stopErr, ErrStopInProgress) {
		t.Errorf("Stop while concurrent Kind.Stop gated = %v, want ErrStopInProgress", stopErr)
	}
	mid, _ := f.store.currentInstance(inst.ID)
	if mid.Status != StatusStopping.String() || issue167Intent(mid) != "failure_teardown" {
		t.Fatalf("mid status=%q intent=%q, want stopping/failure_teardown (persisted intent wins)", mid.Status, issue167Intent(mid))
	}

	close(kindStopGate)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cur, _ := f.store.currentInstance(inst.ID)
		if cur.Status == StatusFailed.String() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	finalInst, _ := f.store.currentInstance(inst.ID)
	if finalInst.Status != StatusFailed.String() {
		t.Errorf("final status=%q, want failed (failure_teardown resolves to failed)", finalInst.Status)
	}
	if n := f.kind.stopCount(); n != 1 {
		t.Errorf("Kind.Stop calls=%d, want exactly 1 (losing user_stop must not signal or retry again)", n)
	}
}

// Variant B: failure_teardown has committed stopping+failure_teardown to
// the store, but its owner has not yet registered a stopOperation (the
// narrow window inside beginFailureTeardown between enterStoppingOnce and
// ensureStopOperation). Losing user_stop must return ErrStopInProgress
// (structured 409 at HTTP) and never ErrInvalidLifecycleTransition.
func TestIssue167StopRacingFailureTeardownBeforeOperationRegisteredConverges(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, f)
	f.mgr.stopWaitBound = 200 * time.Millisecond

	var once sync.Once
	f.store.setPreCommit(func(_ int, st store.State, _ int64) {
		for _, in := range st.Instances {
			if in.ID == inst.ID && in.Status == StatusStopping.String() && in.TerminationIntent == string(TerminationIntentUserStop) {
				once.Do(func() {
					f.store.mu.Lock()
					for i := range f.store.current.Instances {
						if f.store.current.Instances[i].ID == inst.ID {
							f.store.current.Instances[i].Status = StatusStopping.String()
							f.store.current.Instances[i].TerminationIntent = string(TerminationIntentFailureTeardown)
						}
					}
					f.store.current.Version++
					f.store.mu.Unlock()
				})
			}
		}
	})

	stopErr := f.mgr.Stop(inst.ID)
	if errors.Is(stopErr, ErrInvalidLifecycleTransition) {
		t.Fatalf("Stop returned ErrInvalidLifecycleTransition in pre-registration window")
	}
	if !errors.Is(stopErr, ErrStopInProgress) {
		t.Errorf("Stop in pre-registration window = %v, want ErrStopInProgress", stopErr)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if issue167Intent(got) != "failure_teardown" {
		t.Errorf("persisted intent overwritten to %q, want failure_teardown", issue167Intent(got))
	}
}

// Start-cancel variant: user Stop of a starting instance loses to a
// committed failure_teardown before late Spawn returns a live handle.
// Both stopStartOperation and reclaimLateHandle must adopt the persisted
// failure_teardown intent, never map to start_cancel/stopped, never loop on
// mismatched persist, and never return ErrInvalidLifecycleTransition.
func TestIssue167StartCancelRacingFailureTeardownLateSpawnAdoptsPersistedIntent(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.kind.setSpawnRespectCtx(false)
	f.mgr.stopWaitBound = 3 * time.Second

	startResult := f.startAsync(context.Background())
	spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")
	gen := f.mgr.currentGeneration(spawn.ID)

	var once sync.Once
	f.store.setPreCommit(func(_ int, st store.State, _ int64) {
		for _, in := range st.Instances {
			if in.ID == spawn.ID && in.Status == StatusStopping.String() && in.TerminationIntent == string(TerminationIntentStartCancel) {
				once.Do(func() {
					// Commit ONLY persisted stopping+failure_teardown (the narrow
					// window before ensureStopOperation registers m.stops).
					f.store.mu.Lock()
					for i := range f.store.current.Instances {
						if f.store.current.Instances[i].ID == spawn.ID {
							f.store.current.Instances[i].Status = StatusStopping.String()
							f.store.current.Instances[i].TerminationIntent = string(TerminationIntentFailureTeardown)
							f.store.current.Instances[i].LastError = "proxy failure"
						}
					}
					f.store.current.Version++
					f.store.mu.Unlock()
				})
			}
		}
	})

	stopErrCh := make(chan error, 1)
	go func() { stopErrCh <- f.mgr.Stop(spawn.ID) }()
	// Wait until user_stop/start_cancel attempt has observed the concurrent commit.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m := f.mgr; m.currentGeneration(spawn.ID) == gen {
			if cur, ok := f.store.currentInstance(spawn.ID); ok && issue167Intent(cur) == "failure_teardown" {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(spawnGate) // late live Spawn handle arrives after failure_teardown persisted
	var stopErr error
	select {
	case stopErr = <-stopErrCh:
	case <-time.After(4 * time.Second):
		t.Fatal("Stop did not return after late Spawn under concurrent failure_teardown")
	}
	issue167Receive(t, startResult, "Start completion")

	if errors.Is(stopErr, ErrInvalidLifecycleTransition) {
		t.Fatalf("Stop returned ErrInvalidLifecycleTransition: %v", stopErr)
	}
	if stopErr != nil {
		t.Errorf("Stop error = %v, want nil once failure teardown completes", stopErr)
	}
	got, _ := f.store.currentInstance(spawn.ID)
	if got.Status != StatusFailed.String() {
		t.Errorf("final status=%q, want failed (failure_teardown persisted intent decides exit)", got.Status)
	}
	if n := f.kind.stopCount(); n != 1 {
		t.Errorf("Kind.Stop calls=%d, want exactly 1", n)
	}
}
