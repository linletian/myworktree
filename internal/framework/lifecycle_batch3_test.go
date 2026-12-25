package framework

import (
	"context"
	"errors"
	"testing"
	"time"

	"myworktree/internal/store"
)

// D-R8: finalize persist failure, then explicit Retry succeeds
// while the persistence owner is also retrying: finish must be
// exactly-once (no close-of-closed panic), Kind.Stop stays 1.
func TestIssue167FinalizePersistFailureRetryNoDoubleFinish(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, _ := issue167StartRunning(t, f)
	remaining := 1
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if remaining == 0 {
			return nil
		}
		for _, rec := range st.Instances {
			if rec.ID == inst.ID && rec.Status == StatusStopped.String() {
				remaining--
				return errors.New("injected finalize persist failure")
			}
		}
		return nil
	})
	if err := f.mgr.Stop(inst.ID); err == nil {
		t.Fatal("first Stop returned nil after finalize persist failure")
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopping.String() {
		t.Fatalf("status after finalize failure=%q, want stopping", got.Status)
	}
	if err := f.mgr.Stop(inst.ID); err != nil {
		t.Fatalf("explicit Retry: %v", err)
	}
	// Let the persistence owner fire its backoff pass too.
	time.Sleep(300 * time.Millisecond)
	got, _ = f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped", got.Status)
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
	if f.mgr.lookupStop(inst.ID) != nil {
		t.Fatal("stopOperation leaked after finish")
	}
	if f.mgr.persistRetryActive(inst.ID) {
		t.Fatal("persist retry owner leaked after finish")
	}
}

// D-R1: record visible (postCommit gated) before setCommitted:
// Stop must persist stopping BEFORE cancelling the start.
func TestIssue167StopBeforeSetCommittedPersistsStoppingFirst(t *testing.T) {
	f := newIssue167Fixture(t)
	postGate := make(chan struct{})
	postEntered := make(chan struct{}, 1)
	f.store.setPostCommit(func(_ int, st store.State) {
		for _, rec := range st.Instances {
			if rec.Status == StatusStarting.String() {
				select {
				case postEntered <- struct{}{}:
				default:
				}
				f.store.waitForTestGate(postGate)
				return
			}
		}
	})
	f.kind.setSpawnRespectCtx(true)
	startResult := f.startAsync(context.Background())
	issue167Receive(t, postEntered, "post-commit gate")
	st := f.store.currentState()
	if len(st.Instances) != 1 {
		t.Fatalf("visible instances=%d, want 1", len(st.Instances))
	}
	id := st.Instances[0].ID
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(id) }()
	// stopping must commit while Start is still gated post-commit.
	ev, ok := issue167WaitCommit(f.store, id, StatusStopping.String(), f.log.sequence(), 2*time.Second)
	if !ok {
		t.Fatal("no stopping commit before cancel in visible-but-uncommitted window")
	}
	_ = ev
	// Start still gated; Stop's bounded wait expires.
	select {
	case <-stopResult:
	case <-time.After(3 * time.Second):
		t.Fatal("Stop did not return while Start gated")
	}
	close(postGate)
	result := issue167Receive(t, startResult, "Start after post-commit gate")
	// Spawn observes the (post-stopping) cancellation and returns
	// its ctx error; the record must still converge to stopped.
	if result.Err == nil {
		t.Fatal("Start returned nil, want ctx cancellation after stopping persist")
	}
	// Spawn saw a cancelled context only after stopping committed.
	if call, ok := f.kind.spawnCall(1); ok && call.CtxErrAtReturn == nil {
		t.Fatal("Spawn context not cancelled after stopping persist")
	}
	got, _ := f.store.currentInstance(id)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped", got.Status)
	}
}

// D-R9: pre-registration exit (0 and non-zero) deregisters the
// handle so Delete succeeds.
func TestIssue167PreRegistrationExitThenDelete(t *testing.T) {
	for _, code := range []int{0, 7} {
		f := newIssue167Fixture(t)
		publisherGate := make(chan struct{})
		f.kind.setPublisherGate(publisherGate)
		startResult := f.startAsync(context.Background())
		bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")
		if err := bound.Publisher.MarkExited(code); err != nil {
			t.Fatalf("code=%d MarkExited: %v", code, err)
		}
		close(publisherGate)
		issue167Receive(t, startResult, "Start completion")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, ok := issue167RunningHandle(f.mgr, bound.ID); !ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, ok := issue167RunningHandle(f.mgr, bound.ID); ok {
			t.Fatalf("code=%d: running handle leaked after pre-registration exit", code)
		}
		got, _ := f.store.currentInstance(bound.ID)
		if got.Status != StatusExited.String() || got.ExitCode != code {
			t.Fatalf("code=%d: record=%q/%d, want exited/%d", code, got.Status, got.ExitCode, code)
		}
		if err := f.mgr.Delete(bound.ID); err != nil {
			t.Fatalf("code=%d: Delete after pre-registration exit: %v", code, err)
		}
	}
}

// R8-P4: Stop returns via the done branch after handover, joining
// the same stopOperation; Kind.Stop stays 1.
func TestIssue167StopDoneBranchJoinsHandoverStopOperation(t *testing.T) {
	f := newIssue167Fixture(t)
	publisherGate := make(chan struct{})
	stopGate := make(chan struct{})
	f.kind.setPublisherGate(publisherGate)
	f.kind.setStopGate(stopGate)
	startResult := f.startAsync(context.Background())
	bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(bound.ID) }()
	// Release publisher so Start hands over promptly; Stop's
	// bounded wait is still open when done closes.
	close(publisherGate)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.mgr.lookupStop(bound.ID) != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if f.mgr.lookupStop(bound.ID) == nil {
		t.Fatal("handover stopOperation not registered")
	}
	close(stopGate)
	if err := issue167Receive(t, stopResult, "Stop via done branch"); err != nil {
		t.Fatalf("Stop via done branch: %v", err)
	}
	issue167Receive(t, startResult, "Start completion")
	if n := f.kind.stopCountFor(bound.State); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
	got, _ := f.store.currentInstance(bound.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped", got.Status)
	}
}

// R8-P5: reclaimLateHandle stopping persist failure: no signal,
// owner retries persist, then signals and converges.
func TestIssue167ReclaimPersistFailureRetriesBeforeSignal(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	startResult := f.startAsync(context.Background())
	spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")
	// Cancel via Stop; stopping persist succeeds here.
	_ = f.mgr.Stop(spawn.ID)
	// Arm stopping-persist failures for the reclaim attempts.
	remaining := 2
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if remaining == 0 {
			return nil
		}
		for _, rec := range st.Instances {
			if rec.ID == spawn.ID && rec.Status == StatusStopping.String() {
				remaining--
				return errors.New("injected reclaim stopping persist failure")
			}
		}
		return nil
	})
	close(spawnGate)
	issue167Receive(t, startResult, "Start completion after reclaim failure")
	if n := f.kind.stopCountFor(spawn.State); n != 0 {
		t.Fatalf("Kind.Stop calls=%d, want 0 while stopping persist fails", n)
	}
	f.store.setSaveFailureRule(nil)
	if err := f.mgr.Stop(spawn.ID); err != nil {
		t.Fatalf("Retry after clearing persist failure: %v", err)
	}
	if n := f.kind.stopCountFor(spawn.State); n != 1 {
		t.Fatalf("Kind.Stop calls after retry=%d, want 1", n)
	}
	got, _ := f.store.currentInstance(spawn.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped", got.Status)
	}
}

// R8-P6: after finalize persist failure recovered by the owner,
// the stopOperation is finished and the owner goroutine exits.
func TestIssue167FinalizeRetryOwnerFinishesStopOperation(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, _ := issue167StartRunning(t, f)
	remaining := 1
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if remaining == 0 {
			return nil
		}
		for _, rec := range st.Instances {
			if rec.ID == inst.ID && rec.Status == StatusStopped.String() {
				remaining--
				return errors.New("injected finalize persist failure")
			}
		}
		return nil
	})
	if err := f.mgr.Stop(inst.ID); err == nil {
		t.Fatal("first Stop returned nil after finalize persist failure")
	}
	// No explicit Retry: the persistence owner must finish it.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := f.store.currentInstance(inst.ID); got.Status == StatusStopped.String() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("status=%q, want stopped via persistence owner", got.Status)
	}
	if f.mgr.lookupStop(inst.ID) != nil || f.mgr.persistRetryActive(inst.ID) {
		t.Fatal("stopOperation or persist owner leaked after owner finish")
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1 (no re-signal)", n)
	}
}

// R8-P7: Spawn error with a live handle returned must go through
// stopping+failure_teardown → Kind.Stop → failed, not direct failed.
func TestIssue167SpawnErrorWithHandleTearsDownToFailed(t *testing.T) {
	f := newIssue167Fixture(t)
	f.kind.setSpawnErrorMode(errors.New("synthetic partial spawn failure"), true, true)
	_, startErr := f.mgr.Start(context.Background(), StartParams{WorktreeID: "wt-1", Kind: f.kind.Manifest().Name, Name: "synthetic"})
	if startErr == nil {
		t.Fatal("Start returned nil after partial Spawn error")
	}
	// Find the visible record.
	st := f.store.currentState()
	if len(st.Instances) != 1 {
		t.Fatalf("visible instances=%d, want 1", len(st.Instances))
	}
	got := st.Instances[0]
	if got.Status != StatusFailed.String() {
		t.Fatalf("final status=%q, want failed after teardown", got.Status)
	}
	if intent := issue167Intent(got); intent != "failure_teardown" {
		t.Fatalf("intent=%q, want failure_teardown", intent)
	}
	if n := f.kind.stopCount(); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
	if f.kind.liveHandleCount() != 0 {
		t.Fatal("partial Spawn handle left alive")
	}
}

// R8-P3: exit fact and Stop final persist both failing must not
// lose the later exit target; record converges to a terminal state.
func TestIssue167ExitFactAndStopFinalizeBothFailMerge(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, publisher := issue167StartRunning(t, f)
	remaining := 1
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if remaining == 0 {
			return nil
		}
		for _, rec := range st.Instances {
			if rec.ID == inst.ID && rec.Status == StatusStopped.String() {
				remaining--
				return errors.New("injected finalize persist failure")
			}
		}
		return nil
	})
	if err := f.mgr.Stop(inst.ID); err == nil {
		t.Fatal("first Stop returned nil after finalize persist failure")
	}
	// Exit fact arrives while finalize retry owner is pending.
	_ = publisher.MarkExited(5)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := f.store.currentInstance(inst.ID); got.Status == StatusStopped.String() || got.Status == StatusExited.String() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() && got.Status != StatusExited.String() {
		t.Fatalf("status=%q, want terminal (stopped or exited)", got.Status)
	}
	// The retry owner must still drain and finish the stopOperation.
	settle := time.Now().Add(3 * time.Second)
	for time.Now().Before(settle) {
		if f.mgr.lookupStop(inst.ID) == nil && !f.mgr.persistRetryActive(inst.ID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if f.mgr.lookupStop(inst.ID) != nil || f.mgr.persistRetryActive(inst.ID) {
		t.Fatal("owner leaked after merged finalize+exit recovery")
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
}
