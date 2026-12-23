package framework

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
)

func issue167StartWithControlledTimer(t *testing.T, f *issue167Fixture) (store.ManagedInstance, issue167SpawnCall, chan time.Time) {
	t.Helper()
	timerCh := make(chan time.Time, 1)
	armed := make(chan time.Duration, 1)
	f.mgr.readyTimeoutOverride = time.Second
	f.mgr.readyTimerAfter = func(timeout time.Duration) <-chan time.Time {
		armed <- timeout
		return timerCh
	}
	startResult := f.startAsync(context.Background())
	result := issue167Receive(t, startResult, "Start with controlled ready timer")
	if result.Err != nil {
		t.Fatalf("fixture Start with controlled timer: %v", result.Err)
	}
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing for controlled timer")
	}
	if got := issue167Receive(t, armed, "ready timer armed"); got != time.Second {
		t.Fatalf("ready timer duration=%s, want 1s", got)
	}
	return result.Instance, spawn, timerCh
}

func issue167FirstFailureTransition(st *issue167FakeStore, id string, marker int) (issue167Event, bool) {
	return st.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
		if ev.Type != "store_commit" || ev.ID != id {
			return false
		}
		switch ev.Status {
		case StatusStopping.String(), StatusFailed.String(), StatusStopped.String():
			return true
		default:
			return false
		}
	})
}

func issue167AwaitFailed(f *issue167Fixture, id string, marker int, budget time.Duration) (store.ManagedInstance, bool) {
	ev, ok := f.log.waitSince(marker, budget, func(ev issue167Event) bool {
		if ev.Type != "store_commit" || ev.ID != id {
			return false
		}
		switch ev.Status {
		case StatusFailed.String(), StatusRunning.String(), StatusStopped.String():
			return true
		default:
			return false
		}
	})
	current, _ := f.store.currentInstance(id)
	return current, ok && ev.Status == StatusFailed.String() && current.Status == StatusFailed.String()
}

// TestIssue167ReadyTimeoutTeardownBeforeFailedAndHandleReclaim covers PLAN §2.4 ready timeout.
// Contract owner: T10.
func TestIssue167ReadyTimeoutTeardownBeforeFailedAndHandleReclaim(t *testing.T) {
	f := newIssue167Fixture(t)
	stopGate := make(chan struct{})
	f.kind.setStopGate(stopGate)
	inst, spawn, timerCh := issue167StartWithControlledTimer(t, f)
	marker := f.log.sequence()
	timerCh <- time.Now()
	first, ok := issue167FirstFailureTransition(f.store, inst.ID, marker)
	if !ok {
		t.Errorf("ready timeout produced no stopping/failed/stopped commit")
	} else {
		if first.Status != StatusStopping.String() {
			t.Errorf("first status after ready timeout=%q, want stopping", first.Status)
		}
		if intent := issue167Intent(first.Instance); intent != "failure_teardown" {
			t.Errorf("ready timeout termination_intent=%q, want failure_teardown", intent)
		}
	}
	if first.Status == StatusStopping.String() {
		issue167Receive(t, f.kind.stopEntered, "timeout failure teardown Kind.Stop")
	}
	beforeReclaim, _ := f.store.currentInstance(inst.ID)
	if beforeReclaim.Status == StatusFailed.String() && (f.kind.stopCountFor(spawn.State) == 0 || spawn.State.isAlive()) {
		t.Errorf("instance marked failed before process reclaim: kindStopCalls=%d processAlive=%t", f.kind.stopCountFor(spawn.State), spawn.State.isAlive())
	}
	if first.Status == StatusStopping.String() && beforeReclaim.Status == StatusFailed.String() {
		t.Errorf("failed became visible while Kind.Stop was still blocked")
	}
	close(stopGate)
	got, failed := issue167AwaitFailed(f, inst.ID, marker, 2*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Errorf("status after ready timeout teardown=%q, want failed", got.Status)
	}
	if got := f.kind.stopCountFor(spawn.State); got != 1 {
		t.Errorf("Kind.Stop calls for ready timeout=%d, want exactly 1", got)
	}
	if spawn.State.isAlive() {
		t.Errorf("process remains alive after ready timeout teardown")
	}
	failedEvent, failedOK := issue167FirstCommit(f.log, inst.ID, StatusFailed.String())
	stopReturn, stopOK := f.log.first(func(ev issue167Event) bool {
		return ev.Type == "kind_stop_return" && ev.ID == inst.ID && ev.Handle == spawn.State && ev.Err == ""
	})
	if !failedOK || !stopOK || failedEvent.Seq < stopReturn.Seq {
		t.Errorf("ready timeout order failed=%d/%t successful reclaim=%d/%t, want reclaim first", failedEvent.Seq, failedOK, stopReturn.Seq, stopOK)
	}
}

// TestIssue167ReadyTimeoutLateReadyIgnored covers PLAN §2.4 and the first late ready after ready timeout.
// Contract owner: T10 (with T07 arbitration).
func TestIssue167ReadyTimeoutLateReadyIgnored(t *testing.T) {
	f := newIssue167Fixture(t)
	stopGate := make(chan struct{})
	f.kind.setStopGate(stopGate)
	inst, spawn, timerCh := issue167StartWithControlledTimer(t, f)
	publisher := f.kind.publisherFor(spawn.State)
	if publisher == nil {
		t.Fatal("fixture Publisher was not bound for late ready test")
	}
	marker := f.log.sequence()
	timerCh <- time.Now()
	first, ok := issue167FirstFailureTransition(f.store, inst.ID, marker)
	if !ok {
		t.Errorf("ready timeout late-ready case produced no stopping/failed/stopped commit")
	} else {
		if first.Status != StatusStopping.String() {
			t.Errorf("first status before late ready=%q, want stopping", first.Status)
		}
		if intent := issue167Intent(first.Instance); intent != "failure_teardown" {
			t.Errorf("late-ready teardown termination_intent=%q, want failure_teardown", intent)
		}
	}
	spawn.Ready.Close()
	_ = publisher.MarkRunning()
	teardownObserved := first.Status == StatusStopping.String()
	if !teardownObserved {
		_, teardownObserved = f.log.first(func(ev issue167Event) bool {
			return ev.Seq > marker && ev.Type == "kind_stop_enter" && ev.ID == inst.ID && ev.Handle == spawn.State
		})
	}
	if teardownObserved {
		got, _ := f.store.currentInstance(inst.ID)
		if got.Status != StatusStopping.String() {
			t.Errorf("late ready changed gated teardown status to %q, want stopping", got.Status)
		}
		if got.LastError == "" {
			t.Errorf("late ready cleared the timeout failure reason during gated teardown")
		}
		for _, ev := range f.log.snapshot() {
			if ev.Seq > marker && ev.Type == "store_commit" && ev.ID == inst.ID && ev.Status == StatusRunning.String() {
				t.Errorf("late ready committed running at seq=%d after timeout teardown", ev.Seq)
			}
		}
	}
	close(stopGate)
	_, failedSeen := f.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
		return ev.Type == "store_commit" && ev.ID == inst.ID && ev.Status == StatusFailed.String()
	})
	got, _ := f.store.currentInstance(inst.ID)
	if !failedSeen || got.Status != StatusFailed.String() {
		t.Errorf("late-ready final status=%q failedCommit=%t, want failed", got.Status, failedSeen)
	}
	if intent := issue167Intent(got); intent != "failure_teardown" {
		t.Errorf("late-ready final termination_intent=%q, want failure_teardown", intent)
	}
	if got.LastError == "" {
		t.Errorf("late-ready final last_error is empty")
	}
	if got := f.kind.stopCountFor(spawn.State); got != 1 {
		t.Errorf("late-ready Kind.Stop calls=%d, want exactly 1", got)
	}
	if spawn.State.isAlive() {
		t.Errorf("late-ready process remains alive after teardown")
	}
}

// TestIssue167FailureTeardownLateReadyIgnored covers PLAN §1.2 and §2.4 late driver events.
// Contract owner: T07 (with T10 failure teardown).
func TestIssue167FailureTeardownLateReadyIgnored(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, publisher := issue167StartRunning(t, f)
	spawn, _ := f.kind.spawnCall(1)
	marker := f.log.sequence()
	_ = publisher.MarkFailed("boom")
	_ = publisher.MarkRunning()
	_ = publisher.SetPID(4321)
	spawn.Ready.Close()
	got, failed := issue167AwaitFailed(f, inst.ID, marker, 2*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Errorf("late ready changed failure teardown outcome to %q, want failed", got.Status)
	}
	if got.LastError == "" {
		t.Errorf("late MarkRunning cleared last_error during failure teardown")
	}
	for _, ev := range f.log.snapshot() {
		if ev.Seq > marker && ev.Type == "store_commit" && ev.ID == inst.ID && ev.Status == StatusRunning.String() {
			t.Errorf("late ready committed running at seq=%d after failure", ev.Seq)
		}
	}
}

// TestIssue167FailureTeardownVsUserStopKeepsFailureIntent covers PLAN §1.1 rule 5 and §2.4 failure-vs-Stop.
// Contract owner: T10.
func TestIssue167FailureTeardownVsUserStopKeepsFailureIntent(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, publisher := issue167StartRunning(t, f)
	stopGate := make(chan struct{})
	f.kind.setStopGate(stopGate)
	marker := f.log.sequence()
	failureResult := make(chan error, 1)
	go func() { failureResult <- publisher.MarkFailed("driver failure requiring teardown") }()
	_, ok := issue167FirstFailureTransition(f.store, inst.ID, marker)
	if !ok {
		t.Errorf("driver failure produced no teardown transition")
	}
	userStopResult := make(chan error, 1)
	go func() { userStopResult <- f.mgr.Stop(inst.ID) }()
	issue167Receive(t, f.kind.stopEntered, "failure teardown owner")
	got, _ := f.store.currentInstance(inst.ID)
	if intent := issue167Intent(got); intent != "failure_teardown" {
		t.Errorf("intent after concurrent user Stop=%q, want failure_teardown", intent)
	}
	if got.Status != StatusStopping.String() {
		t.Errorf("status during failure teardown and user Stop=%q, want stopping", got.Status)
	}
	if got := f.kind.stopCountFor(spawn); got != 1 {
		t.Errorf("failure teardown plus user Stop created Kind.Stop calls=%d, want one owner", got)
	}
	close(stopGate)
	issue167CollectErrors(failureResult, 1, 2*time.Second)
	issue167CollectErrors(userStopResult, 1, 2*time.Second)
	got, failed := issue167AwaitFailed(f, inst.ID, marker, 2*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Errorf("final failure-vs-Stop status=%q, want failed", got.Status)
	}
	if intent := issue167Intent(got); intent != "failure_teardown" {
		t.Errorf("final termination_intent=%q, want failure_teardown", intent)
	}
	if got := f.kind.stopCountFor(spawn); got != 1 {
		t.Errorf("final Kind.Stop calls=%d, want exactly 1", got)
	}
	if issue167CommitCount(f.log, inst.ID, StatusStopped.String()) != 0 {
		t.Errorf("failure teardown completed as stopped instead of failed")
	}
}

// TestIssue167PublisherProxyFailureReclaimsBeforeFailed covers PLAN §2.4 proxy failure.
// Contract owner: T10.
func TestIssue167PublisherProxyFailureReclaimsBeforeFailed(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, spawn, publisher := issue167StartRunning(t, f)
	marker := f.log.sequence()
	_ = publisher.MarkFailed("proxy listener died")
	got, failed := issue167AwaitFailed(f, inst.ID, marker, 2*time.Second)
	if !failed || got.Status != StatusFailed.String() {
		t.Errorf("proxy failure final status=%q, want failed", got.Status)
	}
	if got.Status == StatusFailed.String() && (f.kind.stopCountFor(spawn) == 0 || spawn.isAlive()) {
		t.Errorf("proxy failure marked failed with unreclaimed process: kindStopCalls=%d processAlive=%t", f.kind.stopCountFor(spawn), spawn.isAlive())
	}
	if got := f.kind.stopCountFor(spawn); got != 1 {
		t.Errorf("proxy failure Kind.Stop calls=%d, want exactly 1", got)
	}
	if spawn.isAlive() {
		t.Errorf("proxy failure left the process alive")
	}
	failedEvent, failedOK := issue167FirstCommit(f.log, inst.ID, StatusFailed.String())
	stopReturn, stopOK := f.log.first(func(ev issue167Event) bool {
		return ev.Type == "kind_stop_return" && ev.ID == inst.ID && ev.Handle == spawn && ev.Err == ""
	})
	if !failedOK || !stopOK || failedEvent.Seq < stopReturn.Seq {
		t.Errorf("proxy failure order failed=%d/%t reclaim=%d/%t, want reclaim before failed", failedEvent.Seq, failedOK, stopReturn.Seq, stopOK)
	}
}

// TestIssue167NaturalExitEndsReadyWaitAndKeepsExitCode covers PLAN §1.2 ready-wait ownership and §2.4 natural exit.
// Contract owner: T10.
func TestIssue167NaturalExitEndsReadyWaitAndKeepsExitCode(t *testing.T) {
	for _, exitCode := range []int{0, 7} {
		f := newIssue167Fixture(t)
		inst, spawn, timerCh := issue167StartWithControlledTimer(t, f)
		publisher := f.kind.publisherFor(spawn.State)
		if publisher == nil {
			t.Fatal("fixture Publisher was not bound for natural exit")
		}
		ri, ok := issue167RunningHandle(f.mgr, inst.ID)
		if !ok {
			t.Fatalf("fixture precondition: running handle not registered after Start returned")
		}
		// ri.wg is only a rendezvous for watcher exit timing, not an assertion about map ownership or transition internals.
		exitMarker := f.log.sequence()
		_ = f.kind.markExited(spawn.State, exitCode)
		watchDone := make(chan struct{})
		go func() {
			ri.wg.Wait()
			close(watchDone)
		}()
		watchEndedBeforeTimer := false
		beforeTimer := time.NewTimer(300 * time.Millisecond)
		select {
		case <-watchDone:
			watchEndedBeforeTimer = true
		case <-beforeTimer.C:
		}
		beforeTimer.Stop()
		timerCh <- time.Now()
		watcherExitedEventually := watchEndedBeforeTimer
		if !watcherExitedEventually {
			joinTimer := time.NewTimer(2 * time.Second)
			select {
			case <-watchDone:
				watcherExitedEventually = true
			case <-joinTimer.C:
			}
			joinTimer.Stop()
		}
		spawn.Ready.Close()
		_ = publisher.MarkRunning()
		if !watcherExitedEventually {
			finalJoinTimer := time.NewTimer(2 * time.Second)
			select {
			case <-watchDone:
				watcherExitedEventually = true
			case <-finalJoinTimer.C:
			}
			finalJoinTimer.Stop()
		}
		if !watchEndedBeforeTimer {
			t.Errorf("exit=%d: natural exit did not end ready watcher before test timer release (ended=%t)", exitCode, watchEndedBeforeTimer)
		}
		if !watcherExitedEventually {
			t.Errorf("exit=%d: watcher eventual completion=%t, want true", exitCode, watcherExitedEventually)
		}
		got, _ := f.store.currentInstance(inst.ID)
		if got.Status != StatusExited.String() || got.ExitCode != exitCode {
			t.Errorf("exit=%d: final status after late ready/timer=%q exit_code=%d, want exited/%d", exitCode, got.Status, got.ExitCode, exitCode)
		}
		for _, ev := range f.log.snapshot() {
			if ev.Seq <= exitMarker || ev.Type != "store_commit" || ev.ID != inst.ID {
				continue
			}
			if ev.Status == StatusRunning.String() || ev.Status == StatusFailed.String() {
				t.Errorf("exit=%d: late ready/timer committed %s at seq=%d after natural exit", exitCode, ev.Status, ev.Seq)
			}
		}
	}
}

func issue167MinimumAttemptInterval(times []time.Time) (time.Duration, bool) {
	if len(times) < 2 {
		return 0, false
	}
	minimum := times[1].Sub(times[0])
	for i := 2; i < len(times); i++ {
		if interval := times[i].Sub(times[i-1]); interval < minimum {
			minimum = interval
		}
	}
	return minimum, true
}

// TestIssue167FinalSaveFailureSingleRetryOwnerAndBackoff covers PLAN §1.2 final persistence retry ownership.
// Contract owner: T10.
func TestIssue167FinalSaveFailureSingleRetryOwnerAndBackoff(t *testing.T) {
	scenarios := []struct {
		name string
		err  error
	}{
		{name: "non-conflict", err: errors.New("persistent terminal save failure")},
		{name: "version-conflict", err: store.ErrVersionConflict},
	}
	for _, scenario := range scenarios {
		f := newIssue167Fixture(t)
		inst, spawn, _ := issue167StartRunning(t, f)
		f.kind.setStatus(StatusStarting, "")
		markerBeforeExit := f.log.sequence()
		isExitSave := func(st store.State) bool {
			for _, record := range st.Instances {
				if record.ID == inst.ID && record.Status == StatusExited.String() && record.ExitCode == 7 {
					return true
				}
			}
			return false
		}
		f.store.setTerminalFilter(func(incoming, current store.State) bool {
			if !isExitSave(incoming) {
				return false
			}
			for _, record := range current.Instances {
				if record.ID == inst.ID {
					return record.Status != StatusExited.String()
				}
			}
			return true
		})
		f.store.setTerminalFailure(scenario.err, 0)

		var statsMu sync.Mutex
		enteredCount := 0
		gateCh := make(chan struct{})
		enteredNotify := make(chan struct{}, 256)
		f.store.setPreCommit(func(_ int, st store.State, _ int64) {
			if !isExitSave(st) {
				return
			}
			statsMu.Lock()
			enteredCount++
			statsMu.Unlock()
			select {
			case enteredNotify <- struct{}{}:
			default:
			}
			f.store.waitForTestGate(gateCh)
		})

		const exitFacts = 8
		startBarrier := make(chan struct{})
		results := make(chan error, exitFacts)
		returned := make([]error, 0, exitFacts)
		for i := 0; i < exitFacts; i++ {
			go func() {
				<-startBarrier
				results <- f.kind.markExited(spawn, 7)
			}()
		}
		close(startBarrier)
		sawFirst := false
		firstTimer := time.NewTimer(2 * time.Second)
		select {
		case <-enteredNotify:
			sawFirst = true
		case <-firstTimer.C:
		}
		firstTimer.Stop()
		windowTimer := time.NewTimer(250 * time.Millisecond)
	blockedWindow:
		for {
			select {
			case <-enteredNotify:
			case err := <-results:
				returned = append(returned, err)
			case <-windowTimer.C:
				break blockedWindow
			}
		}
		windowTimer.Stop()
		for {
			select {
			case err := <-results:
				returned = append(returned, err)
			default:
				goto resultsDrained
			}
		}
	resultsDrained:
		statsMu.Lock()
		enteredWhileBlocked := enteredCount
		statsMu.Unlock()
		returnedWhileBlocked := len(returned)
		if !sawFirst {
			t.Errorf("%s: initial terminal save entry observed=%t, want true", scenario.name, sawFirst)
		}
		if enteredWhileBlocked != 1 {
			t.Errorf("%s: terminal saves entered while gate closed=%d, want exactly 1 owner", scenario.name, enteredWhileBlocked)
		}
		if got := f.store.maxTerminalConcurrent(); got != 1 {
			t.Errorf("%s: max terminal saves in flight while gate closed=%d, want 1", scenario.name, got)
		}
		if returnedWhileBlocked < exitFacts-1 {
			t.Errorf("%s: exit fact callers returned while first save was gated=%d, want at least %d", scenario.name, returnedWhileBlocked, exitFacts-1)
		}
		close(gateCh)
		returnTimer := time.NewTimer(2 * time.Second)
	collectReturned:
		for len(returned) < exitFacts {
			select {
			case err := <-results:
				returned = append(returned, err)
			case <-returnTimer.C:
				break collectReturned
			}
		}
		returnTimer.Stop()
		if len(returned) != exitFacts {
			t.Errorf("%s: exit fact callers returned after release=%d, want %d", scenario.name, len(returned), exitFacts)
		}

		terminalMatches := func() []issue167SaveAttempt {
			attempts := f.store.saveAttempts()
			matches := make([]issue167SaveAttempt, 0, len(attempts))
			for _, attempt := range attempts {
				if isExitSave(attempt.State) {
					matches = append(matches, attempt)
				}
			}
			return matches
		}
		before := terminalMatches()
		anchorCount := len(before)
		if anchorCount < 1 {
			t.Errorf("%s: terminal save anchor count=%d, want at least 1", scenario.name, anchorCount)
			continue
		}
		retryTimer := time.NewTimer(2500 * time.Millisecond)
	retryWindow:
		for {
			if len(terminalMatches()) > anchorCount {
				break retryWindow
			}
			select {
			case <-enteredNotify:
			case <-retryTimer.C:
				break retryWindow
			}
		}
		retryTimer.Stop()
		after := terminalMatches()
		postCount := len(after) - anchorCount
		if postCount < 1 {
			t.Errorf("%s: background retry attempts after all fact callers returned=%d, want at least 1", scenario.name, postCount)
		}
		if postCount >= 1 {
			firstNew := after[anchorCount]
			previous := after[anchorCount-1]
			gap := firstNew.StartedAt.Sub(previous.FinishedAt)
			if gap < 100*time.Millisecond {
				t.Errorf("%s: backoff gap from previous failed save completion to next attempt=%s, want at least 100ms", scenario.name, gap)
			}
		}
		if got := f.store.maxTerminalConcurrent(); got != 1 {
			t.Errorf("%s: max terminal saves in flight after anchor=%d, want 1", scenario.name, got)
		}
		_, stoppingCommitted := issue167WaitCommit(f.store, inst.ID, StatusStopping.String(), markerBeforeExit, 500*time.Millisecond)
		if !stoppingCommitted {
			t.Errorf("%s: stopping commit observed=%t, want true", scenario.name, stoppingCommitted)
		}
		got, _ := f.store.currentInstance(inst.ID)
		if got.Status != StatusStopping.String() || got.LastError == "" {
			t.Errorf("%s: during terminal save failure status=%q last_error=%q, want stopping with visible error", scenario.name, got.Status, got.LastError)
		}
		spawnsBefore := f.kind.spawnCount()
		if _, err := f.mgr.Restart(inst.ID); err == nil {
			t.Errorf("%s: Restart succeeded while final exit state was not persisted", scenario.name)
		}
		if got := f.kind.spawnCount(); got != spawnsBefore {
			t.Errorf("%s: Spawn calls changed from %d to %d during protected persistence failure", scenario.name, spawnsBefore, got)
		}
		f.store.setTerminalFailure(nil, 0)
		issue167WaitCommit(f.store, inst.ID, StatusExited.String(), markerBeforeExit, 2500*time.Millisecond)
		got, _ = f.store.currentInstance(inst.ID)
		if got.Status != StatusExited.String() || got.ExitCode != 7 {
			t.Errorf("%s: final status after store recovery: got status=%q exit_code=%d, want exited/7", scenario.name, got.Status, got.ExitCode)
		}
	}
}
