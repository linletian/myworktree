package framework

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/store"
)

// R2-F2: sustained persist failures hold BOTH the finalize and
// exit jobs in one owner; newest-first recovery lands stopped
// with the real ExitCode.
func TestIssue167ExitAndFinalizeSustainedFailureMergesExitCode(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, publisher := issue167StartRunning(t, f)
	var armed atomic.Bool
	armed.Store(true)
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if !armed.Load() {
			return nil
		}
		for _, rec := range st.Instances {
			if rec.ID == inst.ID && (rec.Status == StatusStopped.String() || rec.Status == StatusExited.String()) {
				return errors.New("sustained final-state persist failure")
			}
		}
		return nil
	})
	if err := f.mgr.Stop(inst.ID); err == nil {
		t.Fatal("first Stop returned nil after finalize persist failure")
	}
	// Exit fact also fails to persist while armed: the owner must
	// hold both jobs.
	_ = publisher.MarkExited(5)
	time.Sleep(150 * time.Millisecond) // let the exit write fail + merge
	armed.Store(false)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := f.store.currentInstance(inst.ID); got.Status == StatusStopped.String() && got.ExitCode == 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() || got.ExitCode != 5 {
		t.Fatalf("record=%q exit_code=%d, want stopped/5 (exit fact must not be dropped)", got.Status, got.ExitCode)
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
	// Both jobs must have run and every owner must have exited:
	// no stranded stopOperation, no leaked persistence owner.
	settle := time.Now().Add(3 * time.Second)
	for time.Now().Before(settle) {
		if f.mgr.lookupStop(inst.ID) == nil && !f.mgr.persistRetryActive(inst.ID) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if f.mgr.lookupStop(inst.ID) != nil {
		t.Fatal("stopOperation stranded after merged recovery")
	}
	if f.mgr.persistRetryActive(inst.ID) {
		t.Fatal("persistence owner leaked after merged recovery")
	}
}

// R2-F3: handover attempt gated in Kind.Stop when op.done closes;
// Stop returns that attempt's result, Kind.Stop stays 1.
func TestIssue167HandoverAttemptGatedDoneBranchReturnsAttemptResult(t *testing.T) {
	f := newIssue167Fixture(t)
	publisherGate := make(chan struct{})
	stopGate := make(chan struct{})
	f.kind.setPublisherGate(publisherGate)
	f.kind.setStopGate(stopGate)
	startResult := f.startAsync(context.Background())
	bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(bound.ID) }()
	close(publisherGate)
	// Wait until the handover attempt is actually in Kind.Stop.
	issue167Receive(t, f.kind.stopEntered, "handover attempt entry")
	close(stopGate)
	if err := issue167Receive(t, stopResult, "Stop done-branch result"); err != nil {
		t.Fatalf("Stop done-branch result=%v, want attempt success (nil)", err)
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

// R2-F4: runStopOperation exits via case <-op.done when the
// finalize-persistence owner finishes the stopOperation.
func TestIssue167RunStopOperationExitsOnOwnerDone(t *testing.T) {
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
	op := f.mgr.lookupStop(inst.ID)
	if op == nil {
		t.Fatal("stopOperation missing after failed attempt")
	}
	// The persistence owner finishes it; runStopOperation must exit
	// via the op.done branch (observable via ownerExited).
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-op.ownerExited:
			break
		default:
		}
		if got, _ := f.store.currentInstance(inst.ID); got.Status == StatusStopped.String() && f.mgr.lookupStop(inst.ID) == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-op.ownerExited:
	default:
		t.Fatal("runStopOperation did not exit via op.done branch")
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
}

// R2-F5: stopping commit seq must precede Spawn entry (hence ctx
// cancellation) in the visible-before-setCommitted window.
func TestIssue167StoppingCommitPrecedesSpawnEntrySeq(t *testing.T) {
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
	// F2: when the stopping commit lands (postCommit hook), the
	// startOperation ctx must still be alive: cancel comes only
	// after the stopping persist.
	var sawStopping, sawCtxAlive atomic.Bool
	f.store.setPostCommit(func(_ int, st store.State) {
		for _, rec := range st.Instances {
			if rec.Status == StatusStopping.String() {
				sawStopping.Store(true)
				if op := f.mgr.lookupStart(rec.ID); op != nil && op.ctx.Err() == nil {
					sawCtxAlive.Store(true)
				}
			}
		}
	})
	st := f.store.currentState()
	if len(st.Instances) != 1 {
		t.Fatalf("visible instances=%d, want 1", len(st.Instances))
	}
	id := st.Instances[0].ID
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(id) }()
	stopping, ok := issue167WaitCommit(f.store, id, StatusStopping.String(), f.log.sequence(), 2*time.Second)
	if !ok {
		t.Fatal("no stopping commit in visible-before-setCommitted window")
	}
	close(postGate)
	spawnEv, spawnOK := f.log.waitSince(0, 2*time.Second, func(ev issue167Event) bool {
		return ev.Type == "kind_spawn_enter" && ev.ID == id
	})
	if !spawnOK {
		t.Fatal("Spawn entry not observed")
	}
	if stopping.Seq >= spawnEv.Seq {
		t.Fatalf("stopping commit seq=%d not before Spawn entry seq=%d", stopping.Seq, spawnEv.Seq)
	}
	_ = issue167Receive(t, stopResult, "Stop result")
	_ = issue167Receive(t, startResult, "Start completion")
	if !sawStopping.Load() || !sawCtxAlive.Load() {
		t.Fatalf("stopping persist ordering: sawStopping=%v sawCtxAlive=%v, want both true", sawStopping.Load(), sawCtxAlive.Load())
	}
}

// R2-F6: old-generation exit callback must not remove the new
// handle from m.running.
func TestIssue167StaleGenerationExitKeepsNewHandle(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, publisher := issue167StartRunning(t, f)
	ri, ok := issue167RunningHandle(f.mgr, inst.ID)
	if !ok {
		t.Fatal("running handle missing")
	}
	// Advance the generation; the publisher is bound to the old one.
	f.mgr.newGeneration(inst.ID)
	if err := publisher.MarkExited(9); err == nil {
		t.Fatal("stale generation MarkExited returned nil")
	}
	if cur, ok := issue167RunningHandle(f.mgr, inst.ID); !ok || cur != ri {
		t.Fatalf("new handle removed by stale exit callback: present=%t same=%v", ok, cur == ri)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusRunning.String() {
		t.Fatalf("status=%q, want running after stale exit rejection", got.Status)
	}
}

// R2-P3-B: append during owner execution is merged and executed,
// never stranded.
func TestIssue167PersistRetryAppendDuringExecutionNotStranded(t *testing.T) {
	f := newIssue167Fixture(t)
	firstEntered := make(chan struct{}, 1)
	release := make(chan struct{})
	executed := make(chan string, 2)
	f.mgr.ensurePersistRetry("append-id", 1, func() error {
		select {
		case firstEntered <- struct{}{}:
		default:
		}
		<-release
		executed <- "first"
		return nil
	})
	issue167Receive(t, firstEntered, "first job entry")
	f.mgr.ensurePersistRetry("append-id", 1, func() error {
		executed <- "second"
		return nil
	})
	close(release)
	seen := map[string]bool{}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(seen) < 2 {
		select {
		case name := <-executed:
			seen[name] = true
		case <-time.After(100 * time.Millisecond):
		}
	}
	if !seen["first"] || !seen["second"] {
		t.Fatalf("executed jobs=%v, want both first and second", seen)
	}
}

// R3-P3-A: three merged jobs each execute exactly once (the buggy
// in-place reversal duplicated/lost jobs).
func TestIssue167PersistRetryThreeJobsEachExactlyOnce(t *testing.T) {
	f := newIssue167Fixture(t)
	var mu sync.Mutex
	counts := map[string]int{}
	mkJob := func(name string) func() error {
		return func() error {
			mu.Lock()
			counts[name]++
			mu.Unlock()
			return nil
		}
	}
	f.mgr.ensurePersistRetry("three-jobs-id", 1, mkJob("first"))
	f.mgr.ensurePersistRetry("three-jobs-id", 1, mkJob("second"))
	f.mgr.ensurePersistRetry("three-jobs-id", 1, mkJob("third"))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !f.mgr.persistRetryActive("three-jobs-id") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.mgr.persistRetryActive("three-jobs-id") {
		t.Fatal("three-job persistence owner did not exit")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, name := range []string{"first", "second", "third"} {
		if counts[name] != 1 {
			t.Fatalf("job %q executed %d times, want exactly 1 (counts=%v)", name, counts[name], counts)
		}
	}
}

// F3: old-generation watcher cleanup must not delete a new
// generation's handle from m.running.
func TestIssue167StaleWatcherCleanupKeepsNewGenerationHandle(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, f)
	ri1, ok := issue167RunningHandle(f.mgr, inst.ID)
	if !ok {
		t.Fatal("old ri not registered")
	}
	// Register a new-generation handle for the same id.
	gen2 := f.mgr.newGeneration(inst.ID)
	_, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	wg2 := &sync.WaitGroup{}
	ri2 := &runningInstance{handle: ri1.handle, ready: ri1.ready, cancel: cancel2, wg: wg2, generation: gen2, done: make(chan struct{})}
	f.mgr.mu.Lock()
	f.mgr.running[inst.ID] = ri2
	f.mgr.mu.Unlock()
	// Mark the record terminal, then let the OLD watcher's defer
	// cleanup run by closing its done channel.
	f.store.mu.Lock()
	for i := range f.store.current.Instances {
		if f.store.current.Instances[i].ID == inst.ID {
			f.store.current.Instances[i].Status = StatusStopped.String()
		}
	}
	f.store.mu.Unlock()
	ri1.closeDone()
	done := make(chan struct{})
	go func() { ri1.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("old watcher did not exit")
	}
	if cur, ok := issue167RunningHandle(f.mgr, inst.ID); !ok || cur != ri2 {
		t.Fatalf("new-generation handle removed by stale watcher cleanup: present=%t same=%v", ok, cur == ri2)
	}
}
