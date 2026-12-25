package framework

import (
	"errors"
	"testing"
	"time"

	"myworktree/internal/store"
)

// Issue #167 C3: StopAttemptFailed is an explicit flag, never derived
// from LastError. These tests pin its set/clear points so a historical
// unhealthy reason on a stopping record does not masquerade as a failed
// stop attempt.

func seedStopAttemptState(t *testing.T, inst store.ManagedInstance) (*Manager, store.FileStore) {
	t.Helper()
	_, fs := newTestManager(t, NewRegistry(), t.TempDir())
	mgr := NewManager(NewRegistry(), fs, nil)
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: "/tmp/wt"}},
		Instances: []store.ManagedInstance{inst},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return mgr, fs
}

func TestIssue167StopAttemptFailedRecordStopFailureSetsFlag(t *testing.T) {
	mgr, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "s1", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
		TerminationIntent: string(TerminationIntentUserStop),
		LastError:         "health probe failed", // historical unhealthy reason
		CreatedAt:         "2026-01-01T00:00:00Z",
	})
	mgr.recordStopFailure(&stopOperation{id: "s1", intent: TerminationIntentUserStop}, errors.New("stop signal refused"))
	got, err := mgr.Get("s1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != StatusStopping.String() {
		t.Errorf("status=%q, want stopping", got.Status)
	}
	if !got.StopAttemptFailed {
		t.Error("StopAttemptFailed=false after recordStopFailure, want true")
	}
	if got.LastError != "stop signal refused" {
		t.Errorf("LastError=%q, want the attempt cause", got.LastError)
	}
}

func TestIssue167StopAttemptFailedEnterStoppingOnceClears(t *testing.T) {
	// Same-intent re-entry: a new attempt clears the flag.
	mgr, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "s1", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
		TerminationIntent: string(TerminationIntentUserStop),
		LastError:         "stop signal refused", StopAttemptFailed: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	if err := mgr.enterStoppingOnce("s1", 0, TerminationIntentUserStop, ""); err != nil {
		t.Fatalf("re-enter stopping: %v", err)
	}
	if got, _ := mgr.Get("s1"); got.StopAttemptFailed {
		t.Error("same-intent re-entry did not clear StopAttemptFailed")
	}

	// Fresh entry from a live state clears a stale flag too.
	mgr2, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "s2", WorktreeID: "wt1", Kind: "pty", Status: StatusUnhealthy.String(),
		LastError: "health probe failed", StopAttemptFailed: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	if err := mgr2.enterStoppingOnce("s2", 0, TerminationIntentUserStop, ""); err != nil {
		t.Fatalf("enter stopping: %v", err)
	}
	if got, _ := mgr2.Get("s2"); got.Status != StatusStopping.String() || got.StopAttemptFailed {
		t.Errorf("fresh entry status=%q flag=%v, want stopping/false", got.Status, got.StopAttemptFailed)
	}
}

func TestIssue167StopAttemptFailedTerminalWritesClear(t *testing.T) {
	stopping := func(id string) store.ManagedInstance {
		return store.ManagedInstance{
			ID: id, WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
			TerminationIntent: string(TerminationIntentUserStop),
			LastError:         "health probe failed", StopAttemptFailed: true,
			CreatedAt: "2026-01-01T00:00:00Z",
		}
	}

	// arbitrateStatus finalizes a stopping record by intent.
	mgr, _ := seedStopAttemptState(t, stopping("a1"))
	if err := mgr.arbitrateStatus("a1", 0, StatusStopped, ""); err != nil {
		t.Fatalf("arbitrateStatus: %v", err)
	}
	if got, _ := mgr.Get("a1"); got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("arbitrateStatus status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}

	// writeExitFact resolves a stopping exit by intent.
	mgr, _ = seedStopAttemptState(t, stopping("a2"))
	if err := mgr.writeExitFact("a2", 0, 7); err != nil {
		t.Fatalf("writeExitFact: %v", err)
	}
	if got, _ := mgr.Get("a2"); got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("writeExitFact status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}

	// writeExitDirect resolves a stopping exit by intent.
	mgr, _ = seedStopAttemptState(t, stopping("a3"))
	if err := mgr.writeExitDirect("a3", 0, 7); err != nil {
		t.Fatalf("writeExitDirect: %v", err)
	}
	if got, _ := mgr.Get("a3"); got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("writeExitDirect status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}

	// writeExitDirect from a live state lands on exited.
	mgr, _ = seedStopAttemptState(t, store.ManagedInstance{
		ID: "a4", WorktreeID: "wt1", Kind: "pty", Status: StatusRunning.String(),
		LastError: "health probe failed", StopAttemptFailed: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	if err := mgr.writeExitDirect("a4", 0, 137); err != nil {
		t.Fatalf("writeExitDirect live: %v", err)
	}
	if got, _ := mgr.Get("a4"); got.Status != StatusExited.String() || got.StopAttemptFailed {
		t.Errorf("writeExitDirect live status=%q flag=%v, want exited/false", got.Status, got.StopAttemptFailed)
	}

	// Daemon reconcile converges stopping to a terminal state.
	mgr, _ = seedStopAttemptState(t, stopping("a5"))
	if err := mgr.reconcileStaleToTerminal("a5"); err != nil {
		t.Fatalf("reconcileStaleToTerminal: %v", err)
	}
	got, _ := mgr.Get("a5")
	if got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("reconcile status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}
	if !got.RecoveryUnconfirmed {
		t.Error("reconcile did not set RecoveryUnconfirmed")
	}
	if got.LastError == "" {
		t.Error("reconcile cleared LastError; the historical reason must be preserved")
	}
}

// D2: a retry joining an existing stopOperation must persist-clear
// StopAttemptFailed before re-signalling, not only on the
// needsPersist path.
func TestIssue167StopAttemptFailedClearedBeforeRetrySignal(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, _ := issue167StartRunning(t, f)
	f.kind.setStopErrors(errors.New("first stop attempt failed"), nil)
	if err := f.mgr.Stop(inst.ID); err == nil {
		t.Fatal("first Stop returned nil after failed Kind.Stop, want error")
	}
	_ = issue167Receive(t, f.kind.stopEntered, "first Kind.Stop entry")
	got, ok := f.store.currentInstance(inst.ID)
	if !ok || got.Status != StatusStopping.String() || !got.StopAttemptFailed {
		t.Fatalf("after first failure status=%q flag=%v present=%v, want stopping/true", got.Status, got.StopAttemptFailed, ok)
	}
	// Block the second Kind.Stop so the cleared flag can be observed
	// mid-attempt; widen the join bound so the retry caller does not
	// time out while gated.
	secondGate := make(chan struct{})
	f.kind.setStopGateForCall(2, secondGate)
	f.mgr.stopWaitBound = 5 * time.Second
	result := make(chan error, 1)
	go func() { result <- f.mgr.Stop(inst.ID) }()
	_ = issue167Receive(t, f.kind.stopEntered, "second Kind.Stop entry")
	if got := f.kind.stopCountFor(state); got != 2 {
		t.Fatalf("Kind.Stop calls while second attempt is blocked=%d, want 2", got)
	}
	mid, ok := f.store.currentInstance(inst.ID)
	if !ok || mid.Status != StatusStopping.String() {
		t.Fatalf("mid-retry status=%q present=%v, want stopping", mid.Status, ok)
	}
	if mid.StopAttemptFailed {
		t.Error("StopAttemptFailed still true while second attempt is in Kind.Stop; clear must persist before the signal")
	}
	close(secondGate)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("retry Stop returned error=%v, want success", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("retry Stop did not return after second Kind.Stop released")
	}
	got, _ = f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() || got.StopAttemptFailed {
		t.Errorf("final status=%q flag=%v, want stopped/false", got.Status, got.StopAttemptFailed)
	}
	if got := f.kind.stopCountFor(state); got != 2 {
		t.Errorf("Kind.Stop calls after retry=%d, want exactly 2", got)
	}
}

// parkExitPersistFailure leaves StopAttemptFailed=true only when the
// record was already stopping with a valid stop/teardown intent (a real
// stop attempt is underway); an exit-fact persist park from a live state
// (or re-park on an empty-intent stopping placeholder) is NOT a failed
// stop attempt, so the flag is false and Retry Stop is not offered.
func TestIssue167ParkExitPersistFailureSetsFlag(t *testing.T) {
	cause := errors.New("exit persist failed")

	// From a live state (spontaneous exit, no stop attempt) the record is
	// parked at stopping with exit evidence but StopAttemptFailed=false.
	mgr, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "p1", WorktreeID: "wt1", Kind: "pty", Status: StatusRunning.String(),
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	mgr.parkExitPersistFailure("p1", 0, 7, cause)
	got, err := mgr.Get("p1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != StatusStopping.String() || got.StopAttemptFailed || got.LastError != cause.Error() {
		t.Errorf("park from running: status=%q flag=%v last_error=%q, want stopping/false/%q", got.Status, got.StopAttemptFailed, got.LastError, cause.Error())
	}
	if got.ExitCode != 7 {
		t.Errorf("park from running: exit_code=%d, want 7", got.ExitCode)
	}

	// From stopping with a valid stop intent it stays stopping with a
	// Retry-capable stop flag set.
	mgr2, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "p2", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
		TerminationIntent: string(TerminationIntentUserStop),
		CreatedAt:         "2026-01-01T00:00:00Z",
	})
	mgr2.parkExitPersistFailure("p2", 0, 3, cause)
	got, _ = mgr2.Get("p2")
	if got.Status != StatusStopping.String() || !got.StopAttemptFailed || got.LastError != cause.Error() {
		t.Errorf("park from stopping (valid intent): status=%q flag=%v last_error=%q, want stopping/true/%q", got.Status, got.StopAttemptFailed, got.LastError, cause.Error())
	}

	// From an already-parked empty-intent stopping record it never flips
	// StopAttemptFailed to true (or if stale true, clears it to false).
	mgr4, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "p4", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
		TerminationIntent: "", ExitCode: 7, StopAttemptFailed: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	mgr4.parkExitPersistFailure("p4", 0, 7, cause)
	got, _ = mgr4.Get("p4")
	if got.Status != StatusStopping.String() || got.StopAttemptFailed {
		t.Errorf("park on empty-intent stopping: status=%q flag=%v, want stopping/false", got.Status, got.StopAttemptFailed)
	}

	// Terminal records are untouched.
	mgr3, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "p3", WorktreeID: "wt1", Kind: "pty", Status: StatusStopped.String(),
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	mgr3.parkExitPersistFailure("p3", 0, 1, cause)
	got, _ = mgr3.Get("p3")
	if got.Status != StatusStopped.String() || got.StopAttemptFailed || got.LastError != "" {
		t.Errorf("park on terminal: status=%q flag=%v last_error=%q, want stopped/false/empty", got.Status, got.StopAttemptFailed, got.LastError)
	}
}

// R3-01: clearStopAttemptFailed's gated-out error branch. When the
// record is stopping but carries a different termination_intent than
// the operation, or is already terminal, the clear must return an
// error and leave the persisted StopAttemptFailed untouched.
func TestIssue167StopAttemptFailedClearMismatchPreservesFlag(t *testing.T) {
	// stopping, but the persisted intent differs from the op's intent.
	mgr, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "c1", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
		TerminationIntent: string(TerminationIntentFailureTeardown),
		LastError:         "stop signal refused", StopAttemptFailed: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	if err := mgr.clearStopAttemptFailed(&stopOperation{id: "c1", intent: TerminationIntentUserStop}); err == nil {
		t.Error("clearStopAttemptFailed with mismatched intent returned nil, want error")
	}
	if got, err := mgr.Get("c1"); err != nil || !got.StopAttemptFailed || got.Status != StatusStopping.String() {
		t.Errorf("after mismatched-intent clear: err=%v status=%q flag=%v, want stopping/true preserved", err, got.Status, got.StopAttemptFailed)
	}

	// Already terminal: the gate rejects it the same way.
	mgr2, _ := seedStopAttemptState(t, store.ManagedInstance{
		ID: "c2", WorktreeID: "wt1", Kind: "pty", Status: StatusStopped.String(),
		TerminationIntent: string(TerminationIntentUserStop),
		LastError:         "stop signal refused", StopAttemptFailed: true,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	if err := mgr2.clearStopAttemptFailed(&stopOperation{id: "c2", intent: TerminationIntentUserStop}); err == nil {
		t.Error("clearStopAttemptFailed on terminal record returned nil, want error")
	}
	if got, err := mgr2.Get("c2"); err != nil || !got.StopAttemptFailed || got.Status != StatusStopped.String() {
		t.Errorf("after terminal-record clear: err=%v status=%q flag=%v, want stopped/true preserved", err, got.Status, got.StopAttemptFailed)
	}
}
