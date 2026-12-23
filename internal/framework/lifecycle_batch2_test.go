package framework

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
)

// F2: poll StatusFailed enters failure teardown first; no early
// failed and no dropped handle while teardown is gated.
func TestIssue167PollStatusFailedTeardownBeforeFailed(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, _ := issue167StartRunning(t, f)
	stopGate := make(chan struct{})
	f.kind.setStopGate(stopGate)
	f.kind.setStatus(StatusFailed, "poll failure")
	marker := f.log.sequence()
	// Poll tick is 2s; wait for teardown entry.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := issue167FirstCommit(f.log, inst.ID, StatusStopping.String()); ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopping.String() {
		t.Fatalf("status during gated teardown=%q, want stopping", got.Status)
	}
	if issue167Intent(got) != "failure_teardown" {
		t.Fatalf("intent=%q, want failure_teardown", issue167Intent(got))
	}
	if issue167CommitCount(f.log, inst.ID, StatusFailed.String()) != 0 {
		t.Fatal("failed committed before teardown reclaim")
	}
	if _, ok := issue167RunningHandle(f.mgr, inst.ID); !ok {
		t.Fatal("handle dropped while teardown gated")
	}
	close(stopGate)
	got, failed := issue167AwaitFailed(f, inst.ID, marker, 3*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Fatalf("final status=%q, want failed after teardown", got.Status)
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want 1", n)
	}
}

// F2 (entry failure): teardown entry failure keeps handle/record and
// retries on the next poll; no direct-failed fallback.
func TestIssue167PollStatusFailedTeardownEntryFailureRetries(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, _ := issue167StartRunning(t, f)
	f.kind.setStatus(StatusFailed, "poll failure")
	remaining := 1
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if remaining == 0 {
			return nil
		}
		for _, rec := range st.Instances {
			if rec.ID == inst.ID && rec.Status == StatusStopping.String() {
				remaining--
				return errors.New("injected teardown entry failure")
			}
		}
		return nil
	})
	time.Sleep(2600 * time.Millisecond) // one poll tick fails entry
	if issue167CommitCount(f.log, inst.ID, StatusFailed.String()) != 0 {
		t.Fatal("direct failed fallback after teardown entry failure")
	}
	if _, ok := issue167RunningHandle(f.mgr, inst.ID); !ok {
		t.Fatal("handle dropped after teardown entry failure")
	}
	f.store.setSaveFailureRule(nil)
	got, failed := issue167AwaitFailed(f, inst.ID, f.log.sequence(), 5*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Fatalf("final status=%q, want failed after retried teardown", got.Status)
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want 1", n)
	}
}

// F3: first attempt fails, process then exits; Retry must not call
// Kind.Stop again, only finalize by intent.
func TestIssue167RetryAfterExitFactDoesNotResignal(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, _ := issue167StartRunning(t, f)
	f.kind.setStopErrors(errors.New("first attempt failed"))
	if err := f.mgr.Stop(inst.ID); err == nil {
		t.Fatal("first Stop returned nil after failed attempt")
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls after first attempt=%d, want 1", n)
	}
	// Process exits on its own while stopping.
	if err := f.kind.markExited(spawn, 3); err != nil {
		t.Logf("markExited during stopping: %v", err)
	}
	if err := f.mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Retry after exit fact: %v", err)
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls after Retry=%d, want still 1", n)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped by user_stop intent", got.Status)
	}
}

// F4: joiners during a gated failed attempt get the same error and
// never start the next attempt themselves.
func TestIssue167JoinersDuringFailedAttemptGetSameError(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, _ := issue167StartRunning(t, f)
	firstErr := errors.New("gated attempt failure")
	f.kind.setStopErrors(firstErr, nil)
	stopGate := make(chan struct{})
	f.kind.setStopGate(stopGate)
	claimResult := make(chan error, 1)
	go func() { claimResult <- f.mgr.Stop(inst.ID) }()
	issue167Receive(t, f.kind.stopEntered, "gated attempt entry")
	const joiners = 3
	results := make(chan error, joiners)
	for i := 0; i < joiners; i++ {
		go func() { results <- f.mgr.Stop(inst.ID) }()
	}
	// Deterministic rendezvous: wait until every joiner is blocked
	// on the in-flight attempt, then release the gate.
	op := f.mgr.lookupStop(inst.ID)
	if op == nil {
		t.Fatal("stopOperation not registered")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		op.mu.Lock()
		n := op.inFlightWaiters
		op.mu.Unlock()
		if n >= joiners {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	op.mu.Lock()
	if op.inFlightWaiters < joiners {
		t.Fatalf("joiners blocked on attempt=%d, want %d", op.inFlightWaiters, joiners)
	}
	op.mu.Unlock()
	close(stopGate)
	if err := issue167Receive(t, claimResult, "claimer result"); !errors.Is(err, firstErr) {
		t.Fatalf("claimer error=%v, want %v", err, firstErr)
	}
	for i := 0; i < joiners; i++ {
		if err := issue167Receive(t, results, "joiner result"); !errors.Is(err, firstErr) {
			t.Fatalf("joiner %d error=%v, want same %v", i, err, firstErr)
		}
	}
	if n := f.kind.stopCountFor(spawn); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
	if err := f.mgr.Stop(inst.ID); err != nil {
		t.Fatalf("explicit Retry: %v", err)
	}
	if n := f.kind.stopCountFor(spawn); n != 2 {
		t.Fatalf("Kind.Stop calls after explicit Retry=%d, want 2", n)
	}
}

// F5: concurrent ensureStopOperation for same id/gen yields one op.
func TestIssue167EnsureStopOperationSingleOwner(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, f)
	ri, ok := issue167RunningHandle(f.mgr, inst.ID)
	if !ok {
		t.Fatal("running handle missing")
	}
	if err := f.mgr.enterStoppingOnce(inst.ID, ri.generation, TerminationIntentUserStop, ""); err != nil {
		t.Fatalf("enter stopping: %v", err)
	}
	stopGate := make(chan struct{})
	f.kind.setStopGate(stopGate)
	var wg sync.WaitGroup
	barrier := make(chan struct{})
	ops := make(chan *stopOperation, 2)
	created := make(chan bool, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			op, cr, err := f.mgr.ensureStopOperation(inst.ID, ri.generation, ri.handle, TerminationIntentUserStop, "", ri, false)
			if err != nil {
				t.Errorf("ensureStopOperation: %v", err)
				return
			}
			ops <- op
			created <- cr
		}()
	}
	close(barrier)
	wg.Wait()
	close(ops)
	close(created)
	var first *stopOperation
	nCreated := 0
	for op := range ops {
		if first == nil {
			first = op
		} else if op != first {
			t.Fatal("concurrent ensureStopOperation returned different ops")
		}
	}
	for cr := range created {
		if cr {
			nCreated++
		}
	}
	if nCreated != 1 {
		t.Fatalf("created count=%d, want exactly 1", nCreated)
	}
	if first == nil {
		t.Fatal("no stopOperation returned")
	}
	close(stopGate)
	if err := f.mgr.joinStopOperation(first); err != nil {
		t.Fatalf("join: %v", err)
	}
	if n := f.kind.stopCount(); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want exactly 1", n)
	}
}

// F6: concurrent ensurePersistRetry creates only one executor.
func TestIssue167EnsurePersistRetrySingleExecutor(t *testing.T) {
	f := newIssue167Fixture(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	runs := 0
	attempt := func() error {
		mu.Lock()
		runs++
		mu.Unlock()
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	f.mgr.ensurePersistRetry("persist-id", 1, attempt)
	issue167Receive(t, entered, "first persist retry attempt")
	// Second registration while owner is running merges into the
	// single owner (R8-P3): it must run after the first, not be
	// discarded, and there must still be only one executor loop.
	f.mgr.ensurePersistRetry("persist-id", 1, func() error {
		mu.Lock()
		runs++
		mu.Unlock()
		return nil
	})
	mu.Lock()
	got := runs
	mu.Unlock()
	if got != 1 {
		t.Fatalf("persist retry executions while gated=%d, want exactly 1", got)
	}
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !f.mgr.persistRetryActive("persist-id") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.mgr.persistRetryActive("persist-id") {
		t.Fatal("persist retry owner did not finish after successful attempt")
	}
}

// F7: backoff sequence 100ms→200→400→800→1.6s→2s→2s with counted attempts.
func TestIssue167PersistRetryBackoffSequence(t *testing.T) {
	f := newIssue167Fixture(t)
	var mu sync.Mutex
	var sleeps []time.Duration
	attempts := 0
	f.mgr.persistRetrySleep = func(d time.Duration) {
		mu.Lock()
		sleeps = append(sleeps, d)
		mu.Unlock()
	}
	f.mgr.ensurePersistRetry("backoff-id", 1, func() error {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n < 7 {
			return errors.New("transient persist failure")
		}
		return nil
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !f.mgr.persistRetryActive("backoff-id") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if f.mgr.persistRetryActive("backoff-id") {
		t.Fatal("backoff owner did not finish")
	}
	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond, 1600 * time.Millisecond, 2 * time.Second, 2 * time.Second}
	mu.Lock()
	defer mu.Unlock()
	if attempts != 7 {
		t.Fatalf("attempts=%d, want 7", attempts)
	}
	if len(sleeps) != len(want) {
		t.Fatalf("sleeps=%v, want %v", sleeps, want)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Fatalf("sleep[%d]=%s, want %s (all %v)", i, sleeps[i], want[i], sleeps)
		}
	}
}

// R2: bounded Stop during stuck Spawn, then a second Stop re-claims
// the registered handle's stopOperation after handover.
func TestIssue167StopAfterHandoverReclaimsRegisteredHandle(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	stopGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.kind.setStopGate(stopGate)
	startResult := f.startAsync(context.Background())
	spawn := issue167Receive(t, f.kind.spawnEntered, "spawn entry")
	if err := f.mgr.Stop(spawn.ID); !errors.Is(err, ErrStopInProgress) {
		t.Fatalf("bounded Stop during stuck Spawn error=%v, want ErrStopInProgress", err)
	}
	close(spawnGate)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if f.mgr.lookupStop(spawn.ID) != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if f.mgr.lookupStop(spawn.ID) == nil {
		t.Fatal("stopOperation not registered after handover")
	}
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(spawn.ID) }()
	close(stopGate)
	if err := issue167Receive(t, stopResult, "second Stop"); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	issue167Receive(t, startResult, "Start completion")
	if n := f.kind.stopCountFor(spawn.State); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want 1", n)
	}
	got, _ := f.store.currentInstance(spawn.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped", got.Status)
	}
}

// R3: MarkFailed while Publisher is still gated (pre-registration)
// finds the registered handle and tears down before failed.
func TestIssue167PreRegistrationMarkFailedTearsDown(t *testing.T) {
	f := newIssue167Fixture(t)
	publisherGate := make(chan struct{})
	stopGate := make(chan struct{})
	f.kind.setPublisherGate(publisherGate)
	f.kind.setStopGate(stopGate)
	startResult := f.startAsync(context.Background())
	bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")
	marker := f.log.sequence()
	// ri is registered before SetPublishers returns; MarkFailed now
	// must tear down, not direct-fail.
	if err := bound.Publisher.MarkFailed("pre-registration failure"); err != nil {
		t.Fatalf("pre-registration MarkFailed: %v", err)
	}
	got, _ := f.store.currentInstance(bound.ID)
	if got.Status != StatusStopping.String() || issue167Intent(got) != "failure_teardown" {
		t.Fatalf("status=%q intent=%q, want stopping/failure_teardown", got.Status, issue167Intent(got))
	}
	if issue167CommitCount(f.log, bound.ID, StatusFailed.String()) != 0 {
		t.Fatal("failed committed before teardown")
	}
	close(publisherGate)
	close(stopGate)
	issue167Receive(t, startResult, "Start completion")
	got, failed := issue167AwaitFailed(f, bound.ID, marker, 2*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Fatalf("final status=%q, want failed", got.Status)
	}
	if n := f.kind.stopCountFor(bound.State); n != 1 {
		t.Fatalf("Kind.Stop calls=%d, want 1", n)
	}
}

// F9: early handoff (stopping path) must not leak the watcher wg.
func TestIssue167EarlyHandoffWatcherWGBalanced(t *testing.T) {
	f := newIssue167Fixture(t)
	publisherGate := make(chan struct{})
	stopGate := make(chan struct{})
	f.kind.setPublisherGate(publisherGate)
	f.kind.setStopGate(stopGate)
	startResult := f.startAsync(context.Background())
	bound := issue167Receive(t, f.kind.publisherEntered, "publisher entry")
	_ = f.mgr.Stop(bound.ID)
	close(publisherGate)
	ri, ok := issue167RunningHandle(f.mgr, bound.ID)
	if !ok {
		t.Fatal("ri not registered in stopping handoff")
	}
	// wg must be balanced (no watcher was started on this path).
	done := make(chan struct{})
	go func() { ri.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher wg leaked on early handoff")
	}
	close(stopGate)
	issue167Receive(t, startResult, "Start completion")
	got, _ := f.store.currentInstance(bound.ID)
	if got.Status != StatusStopped.String() {
		t.Fatalf("final status=%q, want stopped", got.Status)
	}
}
