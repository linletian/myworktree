package framework

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Issue #167 PR review: cancelling an in-flight Start whose late Spawn
// yields a live handle hands the handle to a stopOperation and the Start
// owner waits for that first attempt. When that first Kind.Stop fails,
// the single user Stop that cancelled the Start must report the failure
// and leave stopping + stop_attempt_failed for an explicit Retry — it
// must NOT silently fire a second Kind.Stop as if the user had retried.
func TestIssue167StopStartAfterLateSpawnFirstFailureDoesNotAutoRetry(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.kind.setSpawnRespectCtx(false)
	firstErr := errors.New("first stop attempt refused")
	f.kind.setStopErrors(firstErr, nil)
	f.mgr.stopWaitBound = 3 * time.Second

	_ = f.startAsync(context.Background())
	spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")

	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(spawn.ID) }()

	// stopStartOperation persists stopping before cancel; once visible, the
	// public Stop is blocked on <-startOperation.done while Spawn is gated.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cur, ok := f.store.currentInstance(spawn.ID); ok && cur.Status == StatusStopping.String() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if cur, ok := f.store.currentInstance(spawn.ID); !ok || cur.Status != StatusStopping.String() {
		t.Fatalf("precondition: stopping not persisted, got %+v ok=%v", cur, ok)
	}
	select {
	case err := <-stopResult:
		t.Fatalf("Stop returned before Spawn gate released: %v", err)
	default:
	}

	close(spawnGate) // late live handle -> reclaimLateHandle -> first attempt fails
	var stopErr error
	select {
	case stopErr = <-stopResult:
	case <-time.After(4 * time.Second):
		t.Fatal("Stop did not return after late Spawn first attempt failed")
	}
	if !errors.Is(stopErr, firstErr) {
		t.Errorf("Stop error = %v, want first attempt error %v", stopErr, firstErr)
	}
	// Give any spurious retry loop a chance to run before counting signals.
	time.Sleep(150 * time.Millisecond)
	if n := f.kind.stopCount(); n != 1 {
		t.Errorf("Kind.Stop calls after single cancelling Stop = %d, want exactly 1", n)
	}
	got, ok := f.store.currentInstance(spawn.ID)
	if !ok || got.Status != StatusStopping.String() || got.TerminationIntent != string(TerminationIntentStartCancel) || !got.StopAttemptFailed {
		t.Errorf("after failed first attempt status=%q intent=%q flag=%v ok=%v, want stopping/start_cancel/true", got.Status, got.TerminationIntent, got.StopAttemptFailed, ok)
	}

	// An explicit subsequent Stop IS the user Retry and runs attempt 2.
	if err := f.mgr.Stop(spawn.ID); err != nil {
		t.Fatalf("explicit retry Stop returned error: %v", err)
	}
	if n := f.kind.stopCount(); n != 2 {
		t.Errorf("Kind.Stop calls after explicit retry = %d, want exactly 2", n)
	}
	got, _ = f.store.currentInstance(spawn.ID)
	if got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("after successful retry status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}
}

// Positive control: when the late handle's first reclaim attempt succeeds,
// the single cancelling Stop returns nil and Kind.Stop runs exactly once.
func TestIssue167StopStartAfterLateSpawnFirstSuccessSingleAttempt(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.kind.setSpawnRespectCtx(false)
	f.mgr.stopWaitBound = 3 * time.Second

	_ = f.startAsync(context.Background())
	spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")

	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(spawn.ID) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cur, ok := f.store.currentInstance(spawn.ID); ok && cur.Status == StatusStopping.String() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(spawnGate)
	select {
	case err := <-stopResult:
		if err != nil {
			t.Fatalf("Stop error = %v, want nil", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("Stop did not return after successful first reclaim attempt")
	}
	if n := f.kind.stopCount(); n != 1 {
		t.Errorf("Kind.Stop calls = %d, want exactly 1", n)
	}
	got, _ := f.store.currentInstance(spawn.ID)
	if got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}
}
