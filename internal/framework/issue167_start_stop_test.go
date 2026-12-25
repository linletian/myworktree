package framework

import (
	"context"
	"errors"
	"testing"
	"time"

	"myworktree/internal/store"
)

type issue167StopRace struct {
	Observed string
	Err      error
	Event    issue167Event
}

func issue167FirstStoppingOrStopReturn(st *issue167FakeStore, id string, marker int, stopResult <-chan error) issue167StopRace {
	eventResult := make(chan issue167StopRace, 1)
	go func() {
		ev, ok := st.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
			if ev.Type != "store_commit" || ev.ID != id {
				return false
			}
			switch ev.Status {
			case StatusStopping.String(), StatusRunning.String(), StatusStopped.String():
				return true
			default:
				return false
			}
		})
		if ok && ev.Status == StatusStopping.String() {
			eventResult <- issue167StopRace{Observed: "stopping", Event: ev}
			return
		}
		eventResult <- issue167StopRace{Observed: "neither"}
	}()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case err := <-stopResult:
		return issue167StopRace{Observed: "stop_returned", Err: err}
	case race := <-eventResult:
		return race
	case <-timer.C:
		return issue167StopRace{Observed: "neither"}
	}
}

func issue167FirstHandleStopOrRunning(f *issue167Fixture, id string, state *issue167HandleState, marker int) issue167StopRace {
	ev, ok := f.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
		if ev.Type == "kind_stop_enter" && ev.ID == id && ev.Handle == state {
			return true
		}
		return ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusRunning.String()
	})
	if !ok {
		return issue167StopRace{Observed: "neither"}
	}
	if ev.Type == "kind_stop_enter" {
		return issue167StopRace{Observed: "kind_stop", Event: ev}
	}
	return issue167StopRace{Observed: "running", Event: ev}
}

func issue167CollectErrors(results <-chan error, want int, budget time.Duration) ([]error, bool) {
	errs := make([]error, 0, want)
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for len(errs) < want {
		select {
		case err := <-results:
			errs = append(errs, err)
		case <-timer.C:
			return errs, false
		}
	}
	return errs, true
}

func issue167AssertCancelConvergence(t *testing.T, f *issue167Fixture, id string, state *issue167HandleState, marker int, scenario string) {
	t.Helper()
	race := issue167FirstHandleStopOrRunning(f, id, state, marker)
	if race.Observed != "kind_stop" {
		t.Errorf("%s: late handle reclaim observation=%s kindStopCalls=%d, want Kind.Stop on the returned handle", scenario, race.Observed, f.kind.stopCountFor(state))
	}
	if got := f.kind.stopCountFor(state); race.Observed == "kind_stop" && got != 1 {
		t.Errorf("%s: Kind.Stop calls for late handle=%d, want exactly 1", scenario, got)
	}
	if stopping, ok := issue167FirstCommit(f.log, id, StatusStopping.String()); ok {
		if stop, stopOK := issue167FirstKindEvent(f.log, "kind_stop_enter", id, state); stopOK && stopping.Seq > stop.Seq {
			t.Errorf("%s: stopping commit seq=%d follows Kind.Stop seq=%d", scenario, stopping.Seq, stop.Seq)
		}
	} else {
		t.Errorf("%s: no stopping commit was persisted for cancellation", scenario)
	}
	for _, ev := range f.log.snapshot() {
		if ev.Seq > marker && ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusRunning.String() {
			t.Errorf("%s: running was committed after cancellation at seq=%d", scenario, ev.Seq)
		}
	}
	var stopped issue167Event
	var stoppedOK bool
	var successfulStop issue167Event
	var reclaimOK bool
	if race.Observed == "kind_stop" {
		successfulStop, reclaimOK = f.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
			return ev.Type == "kind_stop_return" && ev.ID == id && ev.Handle == state && ev.Err == ""
		})
		if !reclaimOK {
			t.Errorf("%s: successful late handle reclaim observed=%t, want Kind.Stop success", scenario, reclaimOK)
		}
		stoppedMarker := marker
		if reclaimOK {
			stoppedMarker = successfulStop.Seq
		}
		stopped, stoppedOK = issue167WaitCommit(f.store, id, StatusStopped.String(), stoppedMarker, 2*time.Second)
	} else {
		inst, _ := f.store.currentInstance(id)
		stoppedOK = inst.Status == StatusStopped.String()
	}
	if !stoppedOK {
		inst, _ := f.store.currentInstance(id)
		t.Errorf("%s: final status=%q, want stopped after late handle reclaim", scenario, inst.Status)
	}
	if stoppedOK && reclaimOK && stopped.Seq < successfulStop.Seq {
		t.Errorf("%s: stopped commit seq=%d precedes successful reclaim seq=%d", scenario, stopped.Seq, successfulStop.Seq)
	}
}

func issue167AssertStopReturned(t *testing.T, results <-chan error, alreadyReturned bool, scenario string) {
	t.Helper()
	if alreadyReturned {
		return
	}
	errs, complete := issue167CollectErrors(results, 1, 2*time.Second)
	if !complete {
		t.Errorf("%s: Stop completion observed=%t, want bounded return", scenario, complete)
		return
	}
	if errs[0] != nil {
		t.Logf("%s: Stop returned lifecycle status error: %v", scenario, errs[0])
	}
}

// TestIssue167StartCancelBeforeSpawnVisibleStarting covers PLAN §2.1 and §2.2.
// Contract owner: T08.
func TestIssue167StartCancelBeforeSpawnVisibleStarting(t *testing.T) {
	f := newIssue167Fixture(t)
	needsGate := make(chan struct{})
	spawnGate := make(chan struct{})
	f.kind.setNeedsGate(needsGate)
	f.kind.setSpawnGate(spawnGate)
	startResult := f.startAsync(context.Background())
	issue167Receive(t, f.kind.needsEntered, "pre-Spawn cancellation window")
	state := f.store.currentState()
	if len(state.Instances) != 1 {
		t.Fatalf("fixture instances=%d, want 1", len(state.Instances))
	}
	id := state.Instances[0].ID
	if state.Instances[0].Status != StatusStarting.String() {
		t.Fatalf("fixture pre-Spawn status=%q, want starting", state.Instances[0].Status)
	}
	marker := f.log.sequence()
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(id) }()
	race := issue167FirstStoppingOrStopReturn(f.store, id, marker, stopResult)
	if race.Observed != "stopping" {
		t.Errorf("visible starting Stop returned before cancellation commit: observation=%s err=%v", race.Observed, race.Err)
	}
	inst, _ := f.store.currentInstance(id)
	if inst.Status != StatusStopping.String() {
		t.Errorf("visible starting status after Stop=%q, want stopping", inst.Status)
	}
	if intent := issue167Intent(inst); intent != "start_cancel" && intent != "user_stop" {
		t.Errorf("visible starting termination_intent=%q, want start_cancel or user_stop", intent)
	}
	close(needsGate)
	var spawn issue167SpawnCall
	var completedStart issue167StartResult
	spawnEntered := false
	startCompleted := false
	timer := time.NewTimer(2 * time.Second)
	select {
	case spawn = <-f.kind.spawnEntered:
		spawnEntered = true
	case completedStart = <-startResult:
		startCompleted = true
	case <-timer.C:
	}
	timer.Stop()
	if spawnEntered {
		close(spawnGate)
		spawn.Ready.Close()
		issue167AssertCancelConvergence(t, f, id, spawn.State, marker, "pre-Spawn cancel")
		issue167AssertStopReturned(t, stopResult, race.Observed == "stop_returned", "pre-Spawn cancel")
		if !startCompleted {
			completedStart = issue167Receive(t, startResult, "Start completion after late Spawn")
		}
		_ = completedStart
		return
	}
	if startCompleted {
		if got := f.kind.spawnCount(); got != 0 {
			t.Errorf("pre-Spawn cancellation completed without entering Spawn but spawnCount=%d, want 0", got)
		}
		stopping, ok := f.log.first(func(ev issue167Event) bool {
			return ev.Seq > marker && ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusStopping.String()
		})
		if !ok {
			t.Errorf("pre-Spawn no-process path has no stopping commit")
		} else if intent := issue167Intent(stopping.Instance); intent != "start_cancel" && intent != "user_stop" {
			t.Errorf("pre-Spawn no-process termination_intent=%q, want start_cancel or user_stop", intent)
		}
		issue167AssertStopReturned(t, stopResult, race.Observed == "stop_returned", "pre-Spawn no-process cancel")
		got, _ := f.store.currentInstance(id)
		if got.Status != StatusStopped.String() {
			t.Errorf("pre-Spawn no-process final status=%q, want stopped", got.Status)
		}
		_ = completedStart
		return
	}
	got, _ := f.store.currentInstance(id)
	if got.Status != StatusStopped.String() {
		t.Errorf("pre-Spawn cancellation unresolved status=%q, want stopped", got.Status)
	}
	if stopping, ok := f.log.first(func(ev issue167Event) bool {
		return ev.Seq > marker && ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusStopping.String()
	}); !ok {
		t.Errorf("pre-Spawn cancellation has no stopping commit")
	} else if intent := issue167Intent(stopping.Instance); intent != "start_cancel" && intent != "user_stop" {
		t.Errorf("pre-Spawn cancellation termination_intent=%q, want start_cancel or user_stop", intent)
	}
	issue167AssertStopReturned(t, stopResult, race.Observed == "stop_returned", "pre-Spawn unresolved cancel")
}

// TestIssue167StartCancelAfterSpawnBeforeRegister covers PLAN §2.1 step 4 and §2.2.
// Contract owner: T08.
func TestIssue167StartCancelAfterSpawnBeforeRegister(t *testing.T) {
	f := newIssue167Fixture(t)
	publisherGate := make(chan struct{})
	stopGate := make(chan struct{})
	f.kind.setPublisherGate(publisherGate)
	f.kind.setStopGate(stopGate)
	startResult := f.startAsync(context.Background())
	bound := issue167Receive(t, f.kind.publisherEntered, "post-Spawn publisher window")
	id := bound.ID
	marker := f.log.sequence()
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(id) }()
	race := issue167FirstStoppingOrStopReturn(f.store, id, marker, stopResult)
	if race.Observed != "stopping" {
		t.Errorf("post-Spawn Stop observation=%s err=%v, want stopping commit", race.Observed, race.Err)
	}
	inst, _ := f.store.currentInstance(id)
	if inst.Status != StatusStopping.String() {
		t.Errorf("post-Spawn status with reclaim blocked=%q, want stopping", inst.Status)
	}
	if intent := issue167Intent(inst); intent != "start_cancel" && intent != "user_stop" {
		t.Errorf("post-Spawn termination_intent=%q, want start_cancel or user_stop", intent)
	}
	close(publisherGate)
	spawn, ok := f.kind.spawnCall(1)
	if !ok || spawn.State != bound.State {
		t.Fatalf("fixture Spawn handle identity mismatch")
	}
	spawn.Ready.Close()
	firstReclaimOrRunning, found := f.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
		if ev.Type == "kind_stop_enter" && ev.ID == id && ev.Handle == bound.State {
			return true
		}
		return ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusRunning.String()
	})
	if !found || firstReclaimOrRunning.Type != "kind_stop_enter" {
		t.Errorf("post-Spawn first reclaim/ready event=%q found=%t, want Kind.Stop before running", firstReclaimOrRunning.Type, found)
	}
	if !bound.State.isAlive() {
		t.Errorf("post-Spawn process exited while Kind.Stop gate was still closed")
	}
	inst, _ = f.store.currentInstance(id)
	if inst.Status != StatusStopping.String() {
		t.Errorf("post-Spawn status before reclaim release=%q, want stopping", inst.Status)
	}
	stoppedBeforeRelease := 0
	for _, ev := range f.log.snapshot() {
		if ev.Seq > marker && ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusStopped.String() {
			stoppedBeforeRelease++
		}
	}
	if stoppedBeforeRelease != 0 {
		t.Errorf("post-Spawn stopped commits before reclaim release=%d, want 0", stoppedBeforeRelease)
	}
	close(stopGate)
	stoppedEvent := issue167Event{}
	stoppedSeen := false
	if firstReclaimOrRunning.Type == "kind_stop_enter" {
		stoppedEvent, stoppedSeen = f.log.waitSince(marker, 2*time.Second, func(ev issue167Event) bool {
			return ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusStopped.String()
		})
	} else {
		inst, _ = f.store.currentInstance(id)
		stoppedSeen = inst.Status == StatusStopped.String()
	}
	inst, _ = f.store.currentInstance(id)
	if !stoppedSeen || inst.Status != StatusStopped.String() {
		t.Errorf("post-Spawn final status=%q stoppedCommit=%t, want stopped after reclaim", inst.Status, stoppedSeen)
	}
	if got := f.kind.stopCountFor(bound.State); got != 1 {
		t.Errorf("post-Spawn Kind.Stop calls=%d, want exactly 1", got)
	}
	successfulStop, stopOK := f.log.first(func(ev issue167Event) bool {
		return ev.Seq > marker && ev.Type == "kind_stop_return" && ev.ID == id && ev.Handle == bound.State && ev.Err == ""
	})
	if stoppedSeen && (!stopOK || stoppedEvent.Seq < successfulStop.Seq) {
		t.Errorf("post-Spawn stopped seq=%d successful reclaim seq=%d present=%t, want reclaim first", stoppedEvent.Seq, successfulStop.Seq, stopOK)
	}
	stoppingSeq := 0
	if race.Observed == "stopping" {
		stoppingSeq = race.Event.Seq
	}
	for _, ev := range f.log.snapshot() {
		if stoppingSeq > 0 && ev.Seq > stoppingSeq && ev.Type == "store_commit" && ev.ID == id && ev.Status == StatusRunning.String() {
			t.Errorf("post-Spawn running commit seq=%d follows stopping seq=%d", ev.Seq, stoppingSeq)
		}
	}
	stopCompleted := race.Observed == "stop_returned"
	if !stopCompleted {
		_, stopCompleted = issue167CollectErrors(stopResult, 1, 2*time.Second)
	}
	if !stopCompleted {
		t.Errorf("post-Spawn Stop completed=%t, want result collected", stopCompleted)
	}
	startCompleted := false
	timer := time.NewTimer(2 * time.Second)
	select {
	case <-startResult:
		startCompleted = true
	case <-timer.C:
	}
	timer.Stop()
	if !startCompleted {
		t.Errorf("post-Spawn Start completed=%t, want result collected", startCompleted)
	}
}

// TestIssue167StartCancelStuckSpawnBoundedStopAndLateReclaim covers PLAN §2.2 bounded Stop.
// Contract owner: T08.
func TestIssue167StartCancelStuckSpawnBoundedStopAndLateReclaim(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	startResult := f.startAsync(context.Background())
	spawn := issue167Receive(t, f.kind.spawnEntered, "stuck Spawn entry")
	id := spawn.ID
	marker := f.log.sequence()
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(id) }()
	race := issue167FirstStoppingOrStopReturn(f.store, id, marker, stopResult)
	if race.Observed != "stopping" {
		t.Errorf("stuck Spawn Stop observation=%s err=%v, want stopping while Spawn remains blocked", race.Observed, race.Err)
	}
	inst, _ := f.store.currentInstance(id)
	if inst.Status != StatusStopping.String() {
		t.Errorf("stuck Spawn status before Spawn return=%q, want stopping (not starting or stopped)", inst.Status)
	}
	if inst.Status == StatusStopped.String() {
		t.Errorf("stuck Spawn was reported stopped before a handle existed to reclaim")
	}
	if race.Observed == "stopping" {
		errs, complete := issue167CollectErrors(stopResult, 1, 2*time.Second)
		if !complete {
			t.Errorf("stuck Spawn bounded Stop completion observed=%t, want return while Spawn is blocked", complete)
		} else if errs[0] == nil {
			t.Logf("stuck Spawn Stop returned nil after handing reclamation to the Start owner")
		}
	}
	if got := f.kind.spawnCount(); got != 1 {
		t.Errorf("Spawn calls while cancellation is stuck=%d, want 1", got)
	}
	close(spawnGate)
	spawn.Ready.Close()
	issue167AssertCancelConvergence(t, f, id, spawn.State, marker, "stuck Spawn cancel")
	issue167Receive(t, startResult, "stuck Spawn Start completion")
}

// TestIssue167StartRequestContextDisconnectDoesNotCancelStartup covers PLAN §2.1 step 1.
// Contract owner: T08.
func TestIssue167StartRequestContextDisconnectDoesNotCancelStartup(t *testing.T) {
	f := newIssue167Fixture(t)
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.kind.setSpawnRespectCtx(true)
	requestCtx, requestCancel := context.WithCancel(context.Background())
	f.trackCancel(requestCancel)
	startResult := f.startAsync(requestCtx)
	spawn := issue167Receive(t, f.kind.spawnEntered, "request-context Spawn entry")
	markerBeforeCancel := f.log.sequence()
	requestCancel()
	ping := make(chan struct{})
	pong := make(chan struct{})
	helperDone := make(chan struct{})
	const roundTrips = 200
	go func() {
		for i := 0; i < roundTrips; i++ {
			<-ping
			pong <- struct{}{}
		}
		close(helperDone)
	}()
	for i := 0; i < roundTrips; i++ {
		ping <- struct{}{}
		<-pong
	}
	close(ping)
	<-helperDone
	cancelledBeforeGateRelease := false
	select {
	case <-spawn.Ctx.Done():
		cancelledBeforeGateRelease = true
	default:
	}
	close(spawnGate)
	result := issue167StartResult{}
	startReceived := false
	startTimer := time.NewTimer(2 * time.Second)
	select {
	case result = <-startResult:
		startReceived = true
	case <-startTimer.C:
	}
	startTimer.Stop()
	call, ok := f.kind.spawnCall(1)
	if !ok || call.State == nil {
		t.Errorf("fixture Spawn call present=%t after request disconnect", ok && call.State != nil)
		return
	}
	call.Ready.Close()
	runningSeen := false
	if startReceived && result.Err == nil {
		_, runningSeen = issue167WaitCommit(f.store, spawn.ID, StatusRunning.String(), markerBeforeCancel, 1500*time.Millisecond)
	}
	stabilityTimer := time.NewTimer(400 * time.Millisecond)
	<-stabilityTimer.C
	if cancelledBeforeGateRelease {
		t.Errorf("Spawn context was cancelled before gate release by request disconnect; startup must use an operation-owned context")
	}
	if call.CtxErrAtReturn != nil {
		t.Errorf("Spawn context error at return=%v, want nil after request disconnect", call.CtxErrAtReturn)
	}
	if !startReceived || result.Err != nil {
		t.Errorf("startup after request disconnect completed=%t err=%v, want successful start", startReceived, result.Err)
	}
	if !runningSeen {
		t.Errorf("startup after request disconnect running commit=%t, want running", runningSeen)
	}
	got, _ := f.store.currentInstance(spawn.ID)
	if got.Status != StatusRunning.String() {
		t.Errorf("startup after request disconnect status=%q, want running", got.Status)
	}
	// The operation context may be cancelled after handover without violating the startOperation contract; the running process must remain alive regardless.
	if !call.State.isAlive() {
		t.Errorf("startup process was killed by request disconnect")
	}
}

// TestIssue167StopPersistsStoppingBeforeKindStopAndSurfacesError covers PLAN §1.1 rule 6 and §2.3.
// Contract owner: T09.
func TestIssue167StopPersistsStoppingBeforeKindStopAndSurfacesError(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, _ := issue167StartRunning(t, f)
	stopFailure := errors.New("injected kind stop failure")
	f.kind.setStopErrors(stopFailure)
	err := f.mgr.Stop(inst.ID)
	if err == nil {
		t.Errorf("Stop returned nil after Kind.Stop error; error was swallowed")
	}
	stopping, stoppingOK := issue167FirstCommit(f.log, inst.ID, StatusStopping.String())
	kindStop, kindStopOK := issue167FirstKindEvent(f.log, "kind_stop_enter", inst.ID, state)
	if !stoppingOK || !kindStopOK || stopping.Seq > kindStop.Seq {
		t.Errorf("stop order stopping(seq=%d,present=%t) Kind.Stop(seq=%d,present=%t), want stopping first", stopping.Seq, stoppingOK, kindStop.Seq, kindStopOK)
	}
	if got := issue167CommitCount(f.log, inst.ID, StatusStopped.String()); got != 0 {
		t.Errorf("stopped commits after failed Kind.Stop=%d, want 0", got)
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopping.String() {
		t.Errorf("status after failed Kind.Stop=%q, want stopping", got.Status)
	}
	if intent := issue167Intent(got); intent != "user_stop" && intent != "start_cancel" {
		t.Errorf("termination_intent after failed Stop=%q, want user_stop or start_cancel", intent)
	}
	if got.LastError == "" {
		t.Errorf("last_error is empty after failed Kind.Stop")
	}
	callsBeforeRetry := f.kind.stopCountFor(state)
	f.kind.setStopErrors()
	retryErr := f.mgr.Stop(inst.ID)
	if retryErr != nil {
		t.Errorf("Stop retry after clearing injected error=%v, want success", retryErr)
	}
	if got := f.kind.stopCountFor(state); got != callsBeforeRetry+1 {
		t.Errorf("Kind.Stop calls before retry=%d after retry=%d, want one real retry on the same handle", callsBeforeRetry, got)
	}
	got, _ = f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Errorf("status after successful Stop retry=%q, want stopped", got.Status)
	}
}

// TestIssue167StopRetryAfterFailureCallsKindStopTwice covers PLAN §2.3 stopAttempt retry.
// Contract owner: T09.
func TestIssue167StopRetryAfterFailureCallsKindStopTwice(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, _ := issue167StartRunning(t, f)
	f.kind.setStopErrors(errors.New("first stop attempt failed"), nil)
	firstErr := f.mgr.Stop(inst.ID)
	if firstErr == nil {
		t.Errorf("first Stop returned nil after failed attempt")
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopping.String() {
		t.Errorf("status after first failed attempt=%q, want stopping", got.Status)
	}
	secondErr := f.mgr.Stop(inst.ID)
	if secondErr != nil {
		t.Errorf("retry Stop returned error=%v after scripted successful second Kind.Stop", secondErr)
	}
	if got := f.kind.stopCountFor(state); got != 2 {
		t.Errorf("Kind.Stop calls after explicit retry=%d, want exactly 2", got)
	}
	got, _ = f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Errorf("final status after successful retry=%q, want stopped", got.Status)
	}
	if got := issue167CommitCount(f.log, inst.ID, StatusStopped.String()); got != 1 {
		t.Errorf("successful stopped commits=%d, want exactly 1", got)
	}
}

// TestIssue167ConcurrentStopJoinsSingleAttempt covers PLAN §2.3 concurrent attempt joining.
// Contract owner: T09.
func TestIssue167ConcurrentStopJoinsSingleAttempt(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, _ := issue167StartRunning(t, f)
	const callers = 4
	kindGate := make(chan struct{})
	stoppedPreGate := make(chan struct{})
	f.kind.setStopGate(kindGate)
	stoppedPreEntered := make(chan struct{}, 64)
	f.store.setPreCommit(func(_ int, st store.State, _ int64) {
		for _, record := range st.Instances {
			if record.ID == inst.ID && record.Status == StatusStopped.String() {
				select {
				case stoppedPreEntered <- struct{}{}:
				default:
				}
				f.store.waitForTestGate(stoppedPreGate)
			}
		}
	})
	startBarrier := make(chan struct{})
	results := make(chan error, callers)
	collected := make([]error, 0, callers)
	drainNonBlocking := func() {
		for {
			select {
			case err := <-results:
				collected = append(collected, err)
			default:
				return
			}
		}
	}
	for i := 0; i < callers; i++ {
		go func() {
			<-startBarrier
			results <- f.mgr.Stop(inst.ID)
		}()
	}
	close(startBarrier)
	issue167Receive(t, f.kind.stopEntered, "first concurrent Kind.Stop")
	current, _ := f.store.currentInstance(inst.ID)
	if current.Status != StatusStopping.String() {
		remaining := callers - 1
		timer := time.NewTimer(2 * time.Second)
		for remaining > 0 {
			select {
			case <-f.kind.stopEntered:
				remaining--
			case <-timer.C:
				remaining = 0
			}
		}
		timer.Stop()
	}
	drainNonBlocking()
	if len(collected) != 0 {
		t.Errorf("concurrent Stop callers returned before Kind.Stop completion: count=%d, want 0", len(collected))
	}
	close(kindGate)
	stoppedPreSeen := false
	stoppedTimer := time.NewTimer(2 * time.Second)
	select {
	case <-stoppedPreEntered:
		stoppedPreSeen = true
	case <-stoppedTimer.C:
	}
	stoppedTimer.Stop()
	if !stoppedPreSeen {
		t.Errorf("concurrent Stop reached stopped pre-commit=%t, want true", stoppedPreSeen)
	}
	if stoppedPreSeen {
		drainNonBlocking()
		if len(collected) != 0 {
			t.Errorf("concurrent Stop callers returned before stopped commit: count=%d, want 0", len(collected))
		}
	}
	close(stoppedPreGate)
	complete := true
	resultTimer := time.NewTimer(2 * time.Second)
collectResults:
	for len(collected) < callers {
		select {
		case err := <-results:
			collected = append(collected, err)
		case <-resultTimer.C:
			complete = false
			break collectResults
		}
	}
	resultTimer.Stop()
	if !complete {
		t.Errorf("concurrent Stop returns=%d, want %d", len(collected), callers)
	}
	for i, err := range collected {
		if err != nil {
			t.Errorf("concurrent Stop caller %d error=%v, want joined successful attempt", i, err)
		}
	}
	stopping, stoppingOK := issue167FirstCommit(f.log, inst.ID, StatusStopping.String())
	kindStop, kindStopOK := issue167FirstKindEvent(f.log, "kind_stop_enter", inst.ID, state)
	if !stoppingOK || !kindStopOK || stopping.Seq > kindStop.Seq {
		t.Errorf("concurrent Stop order stopping=%d/%t Kind.Stop=%d/%t, want stopping first", stopping.Seq, stoppingOK, kindStop.Seq, kindStopOK)
	}
	if got := f.kind.stopCountFor(state); got != 1 {
		t.Errorf("concurrent Stop produced Kind.Stop calls=%d, want exactly 1", got)
	}
	if got := issue167CommitCount(f.log, inst.ID, StatusStopped.String()); got != 1 {
		t.Errorf("concurrent Stop produced stopped commits=%d, want exactly 1", got)
	}
	current, _ = f.store.currentInstance(inst.ID)
	if current.Status != StatusStopped.String() {
		t.Errorf("concurrent Stop final status=%q, want stopped", current.Status)
	}
}

// TestIssue167ConcurrentRetryStopMergesNextAttempt covers PLAN §2.3 retry notification.
// Contract owner: T09.
func TestIssue167ConcurrentRetryStopMergesNextAttempt(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, _ := issue167StartRunning(t, f)
	firstFailure := errors.New("attempt one failed")
	f.kind.setStopErrors(firstFailure, nil)
	secondGate := make(chan struct{})
	f.kind.setStopGateForCall(2, secondGate)
	_ = f.mgr.Stop(inst.ID)
	issue167Receive(t, f.kind.stopEntered, "first attempt Kind.Stop entry")
	const callers = 4
	startBarrier := make(chan struct{})
	results := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			<-startBarrier
			results <- f.mgr.Stop(inst.ID)
		}()
	}
	current, _ := f.store.currentInstance(inst.ID)
	close(startBarrier)
	if current.Status == StatusStopping.String() {
		issue167Receive(t, f.kind.stopEntered, "merged retry Kind.Stop")
	}
	close(secondGate)
	errs, complete := issue167CollectErrors(results, callers, 2*time.Second)
	if !complete {
		t.Errorf("concurrent Retry returns=%d, want %d", len(errs), callers)
	}
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent Retry caller %d error=%v, want next attempt result rather than stale attempt error", i, err)
		}
	}
	if got := f.kind.stopCountFor(state); got != 2 {
		t.Errorf("Kind.Stop calls after merged concurrent Retry=%d, want exactly 2", got)
	}
	current, _ = f.store.currentInstance(inst.ID)
	if current.Status != StatusStopped.String() {
		t.Errorf("status after merged Retry=%q, want stopped", current.Status)
	}
}

// TestIssue167StopWithSyncPublisherAndReadyCallbacks covers PLAN §1.2 and §1.3.
// Contract owner: T07 (with T09 stop ordering).
func TestIssue167StopWithSyncPublisherAndReadyCallbacks(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, publisher := issue167StartRunning(t, f)
	spawn, _ := f.kind.spawnCall(1)
	f.kind.setOnStop(func(issue167StopCall) {
		_ = publisher.MarkExited(0)
		_ = publisher.MarkRunning()
		spawn.Ready.Close()
	})
	spawn.Ready.Close()
	marker := f.log.sequence()
	result := make(chan error, 1)
	go func() { result <- f.mgr.Stop(inst.ID) }()
	errs, complete := issue167CollectErrors(result, 1, 2*time.Second)
	if !complete {
		t.Errorf("Stop with synchronous Publisher callbacks completion observed=%t, want lock-free return", complete)
	} else if errs[0] != nil {
		t.Errorf("Stop with synchronous Publisher callbacks error=%v", errs[0])
	}
	stopping, stoppingOK := issue167FirstCommit(f.log, inst.ID, StatusStopping.String())
	kindStop, kindStopOK := issue167FirstKindEvent(f.log, "kind_stop_enter", inst.ID, state)
	if !stoppingOK || !kindStopOK || stopping.Seq > kindStop.Seq {
		t.Errorf("synchronous Publisher stop order stopping=%d/%t Kind.Stop=%d/%t, want stopping first", stopping.Seq, stoppingOK, kindStop.Seq, kindStopOK)
	}
	for _, ev := range f.log.snapshot() {
		if stoppingOK && ev.Seq > stopping.Seq && ev.Type == "store_commit" && ev.ID == inst.ID && ev.Status == StatusRunning.String() {
			t.Errorf("late MarkRunning resurrected running at seq=%d after stopping seq=%d", ev.Seq, stopping.Seq)
		}
		if ev.Seq > marker && ev.Type == "store_commit" && ev.ID == inst.ID && ev.Status == StatusExited.String() {
			t.Errorf("exit callback exposed exited during user Stop at seq=%d", ev.Seq)
		}
	}
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() || issue167Intent(got) != "user_stop" {
		t.Errorf("final callback arbitration status=%q intent=%q, want stopped/user_stop", got.Status, issue167Intent(got))
	}
	if got := issue167CommitCount(f.log, inst.ID, StatusStopped.String()); got != 1 {
		t.Errorf("stopped terminal commits with synchronous callbacks=%d, want exactly 1", got)
	}
}

// TestIssue167LateReadyAfterTerminalRejected covers PLAN §1.2 generation and terminal arbitration.
// Contract owner: T07.
func TestIssue167LateReadyAfterTerminalRejected(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, _, publisher := issue167StartRunning(t, f)
	spawn, _ := f.kind.spawnCall(1)
	if err := f.mgr.Stop(inst.ID); err != nil {
		t.Fatalf("fixture Stop before late callbacks: %v", err)
	}
	marker := f.log.sequence()
	_ = publisher.MarkRunning()
	_ = f.mgr.MarkRunning(inst.ID)
	spawn.Ready.Close()
	_ = publisher.MarkFailed("stale failure")
	got, _ := f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Errorf("late callbacks changed terminal status to %q, want stopped", got.Status)
	}
	for _, ev := range f.log.snapshot() {
		if ev.Seq <= marker || ev.Type != "store_commit" || ev.ID != inst.ID {
			continue
		}
		if ev.Status == StatusRunning.String() || ev.Status == StatusFailed.String() {
			t.Errorf("late callback committed %s at seq=%d after terminal stopped", ev.Status, ev.Seq)
		}
	}
}

// TestIssue167InitialStoppingPersistFailureNoSignalAndReleasesOwner covers PLAN §1.2 and §2.3 initial-save failure.
// Contract owner: T09.
func TestIssue167InitialStoppingPersistFailureNoSignalAndReleasesOwner(t *testing.T) {
	scenarios := []struct {
		name string
		err  error
	}{
		{name: "non-conflict", err: errors.New("injected initial stopping save failure")},
		{name: "version-conflict", err: store.ErrVersionConflict},
	}
	for _, scenario := range scenarios {
		f := newIssue167Fixture(t)
		inst, state, _ := issue167StartRunning(t, f)
		remaining := 1
		f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
			if remaining == 0 {
				return nil
			}
			for _, record := range st.Instances {
				if record.ID == inst.ID && (record.Status == StatusStopping.String() || record.Status == StatusStopped.String()) {
					remaining--
					return scenario.err
				}
			}
			return nil
		})
		firstErr := f.mgr.Stop(inst.ID)
		callsAfterFirst := f.kind.stopCountFor(state)
		if firstErr == nil {
			t.Errorf("%s: first Stop returned nil after initial stopping save failure", scenario.name)
		}
		if callsAfterFirst != 0 {
			t.Errorf("%s: Kind.Stop calls after initial stopping save failure=%d, want 0 signals", scenario.name, callsAfterFirst)
		}
		got, _ := f.store.currentInstance(inst.ID)
		if got.Status != StatusRunning.String() {
			t.Errorf("%s: record after rejected initial stopping save=%q, want running", scenario.name, got.Status)
		}
		f.store.setSaveFailureRule(nil)
		secondErr := f.mgr.Stop(inst.ID)
		if secondErr != nil {
			t.Errorf("%s: fresh Stop after store recovery error=%v", scenario.name, secondErr)
		}
		callsAfterSecond := f.kind.stopCountFor(state)
		if callsAfterSecond != callsAfterFirst+1 || callsAfterSecond != 1 {
			t.Errorf("%s: Kind.Stop calls first=%d second=%d, want 0 then exactly 1 from a fresh owner", scenario.name, callsAfterFirst, callsAfterSecond)
		}
		got, _ = f.store.currentInstance(inst.ID)
		if got.Status != StatusStopped.String() {
			t.Errorf("%s: final status after fresh Stop=%q, want stopped", scenario.name, got.Status)
		}
	}
}

// TestIssue167ReapTimeoutStopFailureKeepsStoppingAndRetries covers PLAN §2.3 bounded reap and retry.
// Contract owner: T09.
func TestIssue167ReapTimeoutStopFailureKeepsStoppingAndRetries(t *testing.T) {
	f := newIssue167Fixture(t)
	inst, state, _ := issue167StartRunning(t, f)
	reapErr := errors.New("SIGKILL sent but process reap did not complete")
	f.kind.setStopErrors(reapErr, nil)
	firstErr := f.mgr.Stop(inst.ID)
	got, _ := f.store.currentInstance(inst.ID)
	if firstErr == nil && got.LastError == "" {
		t.Errorf("reap timeout was not surfaced by Stop error or last_error")
	}
	if got.Status != StatusStopping.String() {
		t.Errorf("status after reap timeout=%q, want stopping", got.Status)
	}
	if !state.isAlive() {
		t.Errorf("fixture process should remain alive after scripted reap timeout")
	}
	secondErr := f.mgr.Stop(inst.ID)
	if secondErr != nil {
		t.Errorf("reap retry error=%v", secondErr)
	}
	if got := f.kind.stopCountFor(state); got != 2 {
		t.Errorf("Kind.Stop calls after reap retry=%d, want 2", got)
	}
	if state.isAlive() {
		t.Errorf("process remains alive after successful reap retry")
	}
	got, _ = f.store.currentInstance(inst.ID)
	if got.Status != StatusStopped.String() {
		t.Errorf("status after successful reap retry=%q, want stopped", got.Status)
	}
	stopped, stoppedOK := issue167FirstCommit(f.log, inst.ID, StatusStopped.String())
	successfulStop, stopOK := f.log.first(func(ev issue167Event) bool {
		return ev.Type == "kind_stop_return" && ev.ID == inst.ID && ev.Handle == state && ev.Err == ""
	})
	if !stoppedOK || !stopOK || stopped.Seq < successfulStop.Seq {
		t.Errorf("reap completion order stopped=%d/%t successful Kind.Stop=%d/%t, want reclaim before stopped", stopped.Seq, stoppedOK, successfulStop.Seq, stopOK)
	}
}
