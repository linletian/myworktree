package framework

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
	"myworktree/internal/tag"
)

type issue167rRestartResult struct {
	Sequence int
	Instance store.ManagedInstance
	Err      error
}

func issue167rErrorState(err error) string {
	if err == nil {
		return "nil"
	}
	return "non-nil"
}

// issue167rAssertReplaced requires err to be a *InstanceReplacedError
// (via errors.As, not just errors.Is) carrying the exact OldID/NewID.
func issue167rAssertReplaced(t *testing.T, scenario string, err error, wantOld, wantNew string) {
	t.Helper()
	var replaced *InstanceReplacedError
	if err == nil || !errors.As(err, &replaced) {
		t.Errorf("%s: error=%v, want *InstanceReplacedError", scenario, err)
		return
	}
	if replaced.OldID != wantOld || replaced.NewID != wantNew {
		t.Errorf("%s: replaced OldID=%q NewID=%q, want %q -> %q", scenario, replaced.OldID, replaced.NewID, wantOld, wantNew)
	}
}

func issue167rSeedStore(t *testing.T, f *issue167Fixture, st store.State) {
	t.Helper()
	if st.Version == 0 {
		st.Version = 5
	}
	if st.TabOrder == nil {
		st.TabOrder = make(map[string][]string)
	}
	f.store.mu.Lock()
	f.store.current = issue167CloneState(st)
	f.store.mu.Unlock()
}

func issue167rInstance(f *issue167Fixture, id, worktreeID, status string) store.ManagedInstance {
	return store.ManagedInstance{
		ID: id, WorktreeID: worktreeID, WorktreeName: worktreeID + "-name", TagID: "adhoc",
		Name: "synthetic-" + id, Command: "synthetic-cmd", Cwd: "/synthetic/wt",
		Kind: f.kind.Manifest().Name, Status: status, CreatedAt: "2026-01-02T03:04:05Z",
	}
}

func issue167rState(f *issue167Fixture, instances []store.ManagedInstance, orders map[string][]string) store.State {
	return store.State{
		Version: 5,
		Worktrees: []store.ManagedWorktree{
			{ID: "wt-1", Name: "wt1", Path: "/synthetic/wt", CreatedAt: "2026-01-02T03:04:05Z"},
			{ID: "wt-2", Name: "wt2", Path: "/synthetic/wt-two", CreatedAt: "2026-01-02T03:04:05Z"},
		},
		Instances: instances,
		TabOrder:  orders,
	}
}

func issue167rIDSet(instances []store.ManagedInstance) map[string]int {
	out := make(map[string]int, len(instances))
	for _, inst := range instances {
		out[inst.ID]++
	}
	return out
}

func issue167rContainsID(instances []store.ManagedInstance, id string) bool {
	for _, inst := range instances {
		if inst.ID == id {
			return true
		}
	}
	return false
}

func issue167rUnknownIDs(st store.State, initial map[string]int) []string {
	var ids []string
	for _, inst := range st.Instances {
		if initial[inst.ID] == 0 {
			ids = append(ids, inst.ID)
		}
	}
	return ids
}

func issue167rReplacements(st store.State) (map[string]string, bool) {
	data, err := json.Marshal(st)
	if err != nil {
		return nil, false
	}
	fields := make(map[string]any)
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, false
	}
	value, exists := fields["replacements"]
	if !exists || value == nil {
		return nil, false
	}
	data, err = json.Marshal(value)
	if err != nil {
		return nil, false
	}
	out := make(map[string]string)
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, false
	}
	return out, true
}

func issue167rAssertReplacementIntegrity(t *testing.T, scenario string, st store.State) {
	t.Helper()
	replacements, present := issue167rReplacements(st)
	if !present {
		t.Errorf("%s: replacements object missing from persisted State JSON", scenario)
		return
	}
	current := issue167rIDSet(st.Instances)
	for oldID, newID := range replacements {
		if _, chained := replacements[newID]; chained {
			t.Errorf("%s: replacement %q points to another alias key %q, want one hop", scenario, oldID, newID)
		}
		if current[newID] != 1 {
			t.Errorf("%s: replacement %q points to %q with current row count=%d, want 1", scenario, oldID, newID, current[newID])
		}
	}
}

func issue167rTrackGroup(t *testing.T, f *issue167Fixture, wg *sync.WaitGroup) {
	t.Helper()
	t.Cleanup(func() {
		f.release()
		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	})
}

func issue167rRestartAsync(wg *sync.WaitGroup, mgr *Manager, id string, sequence int) <-chan issue167rRestartResult {
	result := make(chan issue167rRestartResult, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		inst, err := mgr.Restart(id)
		result <- issue167rRestartResult{Sequence: sequence, Instance: inst, Err: err}
	}()
	return result
}

func issue167rErrorAsync(wg *sync.WaitGroup, fn func() error) <-chan error {
	result := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		result <- fn()
	}()
	return result
}

func issue167rAwaitRestart(result <-chan issue167rRestartResult, budget time.Duration) (issue167rRestartResult, bool) {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case got := <-result:
		return got, true
	case <-timer.C:
		return issue167rRestartResult{}, false
	}
}

func issue167rAwaitError(result <-chan error, budget time.Duration) (error, bool) {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	select {
	case err := <-result:
		return err, true
	case <-timer.C:
		return nil, false
	}
}

func issue167rRawFileState(path string) (map[string]any, map[string]string, bool, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, false, false
	}
	raw := make(map[string]any)
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, nil, false, false
	}
	value, exists := raw["replacements"]
	if !exists || value == nil {
		return raw, nil, false, true
	}
	data, err = json.Marshal(value)
	if err != nil {
		return raw, nil, false, true
	}
	replacements := make(map[string]string)
	if err := json.Unmarshal(data, &replacements); err != nil {
		return raw, nil, false, true
	}
	return raw, replacements, true, true
}

func issue167rRawIDs(raw map[string]any) map[string]int {
	out := make(map[string]int)
	rows, _ := raw["instances"].([]any)
	for _, value := range rows {
		row, _ := value.(map[string]any)
		id, _ := row["id"].(string)
		if id != "" {
			out[id]++
		}
	}
	return out
}

func issue167rRawOrder(raw map[string]any, worktreeID string) []string {
	orders, _ := raw["tab_order"].(map[string]any)
	values, _ := orders[worktreeID].([]any)
	out := make([]string, 0, len(values))
	for _, value := range values {
		id, _ := value.(string)
		out = append(out, id)
	}
	return out
}

func TestIssue167FixtureRestartSeedHarness(t *testing.T) {
	f := newIssue167Fixture(t)
	oldID := "fixture-old-restart"
	seed := issue167rState(f, []store.ManagedInstance{issue167rInstance(f, oldID, "wt-1", StatusStopped.String())}, map[string][]string{"wt-1": {oldID}})
	issue167rSeedStore(t, f, seed)
	seed.Instances[0].Status = StatusFailed.String()
	seed.TabOrder["wt-1"][0] = "mutated-outside"
	got := f.store.currentState()
	if got.Version != 5 || got.Instances[0].Status != StatusStopped.String() || got.TabOrder["wt-1"][0] != oldID {
		t.Fatalf("seed clone version=%d status=%q order=%v", got.Version, got.Instances[0].Status, got.TabOrder["wt-1"])
	}
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	result, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 3*time.Second)
	if !returned || result.Err != nil {
		t.Fatalf("ordinary Restart returned=%t error=%s, want true/nil", returned, issue167rErrorState(result.Err))
	}
	if f.kind.spawnCount() != 1 || result.Instance.ID == "" || result.Instance.ID == oldID {
		t.Fatalf("ordinary Restart spawns=%d freshID=%t", f.kind.spawnCount(), result.Instance.ID != "" && result.Instance.ID != oldID)
	}
	if current, ok := f.store.currentInstance(result.Instance.ID); !ok || current.ID != result.Instance.ID {
		t.Fatalf("ordinary Restart current row present=%t", ok)
	}
	if issue167rErrorState(nil) != "nil" || issue167rErrorState(errors.New("synthetic")) != "non-nil" {
		t.Fatal("error category helper returned an unexpected category")
	}
}

// TestIssue167RestartConcurrentOldIDSingleCommit covers PLAN §3.2 steps 1-4.
// Contract owner: T17.
func TestIssue167RestartConcurrentOldIDSingleCommit(t *testing.T) {
	f := newIssue167Fixture(t)
	const oldID = "restart-concurrent-old"
	initialInstances := []store.ManagedInstance{
		issue167rInstance(f, "restart-before", "wt-1", StatusStopped.String()),
		issue167rInstance(f, oldID, "wt-1", StatusStopped.String()),
		issue167rInstance(f, "restart-after", "wt-1", StatusStopped.String()),
		issue167rInstance(f, "restart-other-worktree", "wt-2", StatusStopped.String()),
	}
	otherOrder := []string{"restart-other-worktree"}
	issue167rSeedStore(t, f, issue167rState(f, initialInstances, map[string][]string{
		"wt-1": {"restart-before", oldID, "restart-after"}, "wt-2": otherOrder,
	}))
	initialIDs := issue167rIDSet(initialInstances)
	spawnGate := make(chan struct{})
	var spawnOnce sync.Once
	releaseSpawn := func() { spawnOnce.Do(func() { close(spawnGate) }) }
	t.Cleanup(releaseSpawn)
	f.kind.setSpawnGate(spawnGate)
	spawnBefore := f.kind.spawnCount()
	const callers = 4
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	barrier := make(chan struct{})
	results := make(chan issue167rRestartResult, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(sequence int) {
			defer wg.Done()
			<-barrier
			inst, err := f.mgr.Restart(oldID)
			results <- issue167rRestartResult{Sequence: sequence, Instance: inst, Err: err}
		}(i)
	}
	close(barrier)
	entered := 0
	entryTimer := time.NewTimer(2 * time.Second)
collectEntries:
	for entered < callers {
		select {
		case <-f.kind.spawnEntered:
			entered++
		case <-entryTimer.C:
			break collectEntries
		}
	}
	entryTimer.Stop()
	enteredBeforeRelease := entered
	for {
		select {
		case <-f.kind.spawnEntered:
			enteredBeforeRelease++
		default:
			goto entriesDrained
		}
	}
entriesDrained:
	releaseSpawn()
	returned := make([]issue167rRestartResult, 0, callers)
	resultTimer := time.NewTimer(3 * time.Second)
	complete := true
collectResults:
	for len(returned) < callers {
		select {
		case result := <-results:
			returned = append(returned, result)
		case <-resultTimer.C:
			complete = false
			break collectResults
		}
	}
	resultTimer.Stop()
	if !complete {
		t.Errorf("concurrent Restart returned count=%d, want %d", len(returned), callers)
	}
	if got := f.kind.spawnCount() - spawnBefore; got != 1 {
		t.Errorf("concurrent oldID Restart Spawn delta=%d, want exactly 1", got)
	}
	if enteredBeforeRelease != 1 {
		t.Errorf("Spawn entries before release=%d, want exactly 1 serialized replacement", enteredBeforeRelease)
	}
	successes := 0
	for _, result := range returned {
		if result.Err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Errorf("concurrent oldID Restart nil-error returns=%d, want exactly 1", successes)
	}
	final := f.store.currentState()
	finalIDs := issue167rIDSet(final.Instances)
	if len(final.Instances) != len(initialInstances) {
		t.Errorf("final instance count=%d, want original count %d with exactly one replacement", len(final.Instances), len(initialInstances))
	}
	for id, count := range finalIDs {
		if count != 1 {
			t.Errorf("final current ID %q row count=%d, want no duplicates", id, count)
		}
	}
	if issue167rContainsID(final.Instances, oldID) {
		t.Errorf("old current ID %q remains in instances", oldID)
	}
	newIDs := issue167rUnknownIDs(final, initialIDs)
	if len(newIDs) != 1 {
		t.Errorf("new visible IDs=%v, want exactly one", newIDs)
	}
	order := final.TabOrder["wt-1"]
	if len(order) != 3 || order[0] != "restart-before" || order[2] != "restart-after" {
		t.Errorf("wt-1 tab_order=%v, want unchanged length and neighbours", order)
	}
	for _, id := range order {
		if id == oldID {
			t.Errorf("oldID remains in wt-1 tab_order=%v", order)
		}
	}
	if len(newIDs) == 1 {
		count := 0
		for index, id := range order {
			if id == newIDs[0] {
				count++
				if index != 1 {
					t.Errorf("newID tab index=%d, want original oldID index 1", index)
				}
			}
		}
		if count != 1 {
			t.Errorf("newID occurrences in wt-1 tab_order=%d, want 1", count)
		}
		replacements, present := issue167rReplacements(final)
		if !present || replacements[oldID] != newIDs[0] {
			t.Errorf("replacements[oldID]=%q present=%t, want direct current ID %q", replacements[oldID], present, newIDs[0])
		}
	}
	if !reflect.DeepEqual(final.TabOrder["wt-2"], otherOrder) {
		t.Errorf("unrelated wt-2 tab_order=%v, want %v", final.TabOrder["wt-2"], otherOrder)
	}
	if len(newIDs) == 1 {
		for _, result := range returned {
			if result.Err != nil {
				issue167rAssertReplaced(t, "concurrent Restart loser", result.Err, oldID, newIDs[0])
			}
		}
	}
	issue167rAssertReplacementIntegrity(t, "concurrent Restart", final)
}

// TestIssue167RestartCommitsBeforeSpawnAndTabOrderInPlace covers PLAN §3.2 step 3.
// Contract owner: T17.
func TestIssue167RestartCommitsBeforeSpawnAndTabOrderInPlace(t *testing.T) {
	f := newIssue167Fixture(t)
	const oldID = "restart-order-old"
	issue167rSeedStore(t, f, issue167rState(f, []store.ManagedInstance{
		issue167rInstance(f, "restart-order-b1", "wt-1", StatusStopped.String()),
		issue167rInstance(f, oldID, "wt-1", StatusStopped.String()),
		issue167rInstance(f, "restart-order-b2", "wt-1", StatusStopped.String()),
	}, map[string][]string{"wt-1": {"restart-order-b1", oldID, "restart-order-b2"}}))
	marker := f.log.sequence()
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	result, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 5*time.Second)
	if !returned {
		t.Errorf("Restart return observed=%t, want true before snapshot analysis", returned)
	}
	commits := f.store.committedStates()
	commitIndex := -1
	committedNewID := ""
	for i, st := range commits {
		if st.Version <= 5 || issue167rContainsID(st.Instances, oldID) {
			continue
		}
		for _, inst := range st.Instances {
			if inst.ID != oldID && inst.ID != "restart-order-b1" && inst.ID != "restart-order-b2" {
				commitIndex = i
				committedNewID = inst.ID
				break
			}
		}
		if commitIndex >= 0 {
			break
		}
	}
	if commitIndex < 0 {
		t.Errorf("replacement commit missing: no committed snapshot removes oldID and adds a new record")
		return
	}
	commit := commits[commitIndex]
	var newRecord store.ManagedInstance
	for _, inst := range commit.Instances {
		if inst.ID == committedNewID {
			newRecord = inst
		}
	}
	if returned && result.Err == nil && result.Instance.ID != committedNewID {
		t.Errorf("returned new ID=%q, atomic committed new ID=%q", result.Instance.ID, committedNewID)
	}
	if newRecord.Status != StatusStarting.String() || newRecord.RestartedFrom != oldID || newRecord.WorktreeID != "wt-1" || newRecord.Kind != f.kind.Manifest().Name {
		t.Errorf("atomic new record status=%q restarted_from=%q worktree=%q kind=%q, want starting/oldID/original config", newRecord.Status, newRecord.RestartedFrom, newRecord.WorktreeID, newRecord.Kind)
	}
	wantOrder := []string{"restart-order-b1", committedNewID, "restart-order-b2"}
	if !reflect.DeepEqual(commit.TabOrder["wt-1"], wantOrder) {
		t.Errorf("atomic replacement commit tab_order=%v, want in-place %v", commit.TabOrder["wt-1"], wantOrder)
	}
	replacements, present := issue167rReplacements(commit)
	if !present || replacements[oldID] != committedNewID {
		t.Errorf("atomic replacement commit replacements[oldID]=%q present=%t, want %q", replacements[oldID], present, committedNewID)
	}
	commitSeq := 0
	spawnSeq := 0
	for _, ev := range f.log.snapshot() {
		if ev.Seq <= marker {
			continue
		}
		if ev.Type == "store_commit" && ev.Version == commit.Version && (commitSeq == 0 || ev.Seq < commitSeq) {
			commitSeq = ev.Seq
		}
		if ev.Type == "kind_spawn_enter" && ev.ID == committedNewID && (spawnSeq == 0 || ev.Seq < spawnSeq) {
			spawnSeq = ev.Seq
		}
	}
	if commitSeq <= 0 || spawnSeq <= 0 || commitSeq >= spawnSeq {
		t.Errorf("atomic replacement commit seq=%d happened after Spawn entry seq=%d; old Restart migrated records only after Spawn", commitSeq, spawnSeq)
	}
	final := f.store.currentState()
	if issue167rContainsID(final.Instances, oldID) {
		t.Errorf("final instances still contain oldID %q", oldID)
	}
	count := 0
	for _, inst := range final.Instances {
		if inst.ID == committedNewID {
			count++
		}
	}
	if count != 1 {
		t.Errorf("final committed new ID row count=%d, want 1", count)
	}
	issue167rAssertReplacementIntegrity(t, "commit-before-Spawn", final)
}

// TestIssue167RestartCommitFailureAbortsBeforeSpawnAndCleansUp covers PLAN §2.1 step 6 and §3.2 step 4.
// Contract owner: T17 (with T08).
func TestIssue167RestartCommitFailureAbortsBeforeSpawnAndCleansUp(t *testing.T) {
	scenarios := []struct {
		name string
		err  error
	}{
		{name: "non-conflict", err: errors.New("synthetic replacement commit failure")},
		{name: "version-conflict", err: store.ErrVersionConflict},
	}
	for _, scenario := range scenarios {
		f := newIssue167Fixture(t)
		oldID := "restart-commit-failure-old-" + scenario.name
		keepID := "restart-commit-failure-keep-" + scenario.name
		seedInstances := []store.ManagedInstance{
			issue167rInstance(f, keepID, "wt-1", StatusStopped.String()),
			issue167rInstance(f, oldID, "wt-1", StatusStopped.String()),
		}
		initialOrder := []string{keepID, oldID}
		issue167rSeedStore(t, f, issue167rState(f, seedInstances, map[string][]string{"wt-1": initialOrder}))
		initialIDs := issue167rIDSet(seedInstances)
		spawnBefore := f.kind.spawnCount()
		f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
			if !issue167rContainsID(st.Instances, oldID) {
				return scenario.err
			}
			return nil
		})
		var wg sync.WaitGroup
		issue167rTrackGroup(t, f, &wg)
		first, completed := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 5*time.Second)
		if !completed || first.Err == nil {
			t.Errorf("%s: replacement commit failure completed=%t error=%s, want true/non-nil", scenario.name, completed, issue167rErrorState(first.Err))
		}
		if got := f.kind.spawnCount() - spawnBefore; got != 0 {
			t.Errorf("%s: Spawn delta after rejected replacement commit=%d, want 0", scenario.name, got)
		}
		afterFailure := f.store.currentState()
		if !reflect.DeepEqual(issue167rIDSet(afterFailure.Instances), initialIDs) {
			t.Errorf("%s: instances after rejected commit=%v, want unchanged %v", scenario.name, issue167rIDSet(afterFailure.Instances), initialIDs)
		}
		if old, ok := f.store.currentInstance(oldID); !ok || old.Status != StatusStopped.String() {
			t.Errorf("%s: old record present=%t status=%q, want preserved stopped", scenario.name, ok, old.Status)
		}
		if !reflect.DeepEqual(afterFailure.TabOrder["wt-1"], initialOrder) {
			t.Errorf("%s: tab_order after rejected commit=%v, want unchanged %v", scenario.name, afterFailure.TabOrder["wt-1"], initialOrder)
		}
		abandoned := make(map[string]bool)
		for _, attempt := range f.store.saveAttempts() {
			for _, inst := range attempt.State.Instances {
				if initialIDs[inst.ID] == 0 {
					abandoned[inst.ID] = true
				}
			}
		}
		f.store.setSaveFailureRule(nil)
		spawnAfterFailure := f.kind.spawnCount()
		second, secondCompleted := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 2), 5*time.Second)
		if !secondCompleted || second.Err != nil {
			t.Errorf("%s: retry after pre-commit cleanup completed=%t error=%s, want true/nil", scenario.name, secondCompleted, issue167rErrorState(second.Err))
		}
		if got := f.kind.spawnCount() - spawnAfterFailure; got != 1 {
			t.Errorf("%s: retry Spawn delta=%d, want exactly 1", scenario.name, got)
		}
		final := f.store.currentState()
		if issue167rContainsID(final.Instances, oldID) {
			t.Errorf("%s: oldID remains after successful retry", scenario.name)
		}
		newIDs := issue167rUnknownIDs(final, initialIDs)
		if len(newIDs) != 1 {
			t.Errorf("%s: visible new IDs after retry=%v, want exactly 1", scenario.name, newIDs)
		}
		for id := range abandoned {
			if issue167rContainsID(final.Instances, id) {
				t.Errorf("%s: abandoned pre-commit new ID %q remains in instances", scenario.name, id)
			}
			for _, orderedID := range final.TabOrder["wt-1"] {
				if orderedID == id {
					t.Errorf("%s: abandoned pre-commit new ID %q remains in tab_order", scenario.name, id)
				}
			}
		}
		if len(newIDs) == 1 {
			replacements, present := issue167rReplacements(final)
			if !present || replacements[oldID] != newIDs[0] {
				t.Errorf("%s: retry replacements[oldID]=%q present=%t, want %q", scenario.name, replacements[oldID], present, newIDs[0])
			}
			wantOrder := []string{keepID, newIDs[0]}
			if !reflect.DeepEqual(final.TabOrder["wt-1"], wantOrder) {
				t.Errorf("%s: retry tab_order=%v, want single in-place %v", scenario.name, final.TabOrder["wt-1"], wantOrder)
			}
		}
		issue167rAssertReplacementIntegrity(t, scenario.name+" retry", final)
	}
}

// TestIssue167RestartPostCommitSpawnFailureSingleVisibleOutcome covers PLAN §3.2 step 5 and §2.4.
// Contract owner: T17 (with T08/T10).
func TestIssue167RestartPostCommitSpawnFailureSingleVisibleOutcome(t *testing.T) {
	scenarios := []struct {
		name         string
		keepAlive    bool
		returnHandle bool
	}{
		{name: "pre-process", keepAlive: false, returnHandle: false},
		{name: "partial-process", keepAlive: true, returnHandle: true},
	}
	for _, scenario := range scenarios {
		f := newIssue167Fixture(t)
		oldID := "restart-spawn-failure-old-" + scenario.name
		seedInstances := []store.ManagedInstance{issue167rInstance(f, oldID, "wt-1", StatusStopped.String())}
		issue167rSeedStore(t, f, issue167rState(f, seedInstances, map[string][]string{"wt-1": {oldID}}))
		initialIDs := issue167rIDSet(seedInstances)
		f.kind.setSpawnErrorMode(errors.New("synthetic "+scenario.name+" spawn failure"), scenario.keepAlive, scenario.returnHandle)
		marker := f.log.sequence()
		var wg sync.WaitGroup
		issue167rTrackGroup(t, f, &wg)
		_, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 5*time.Second)
		if !returned {
			t.Errorf("%s: Restart return observed=%t, want true", scenario.name, returned)
		}
		current := f.store.currentState()
		if issue167rContainsID(current.Instances, oldID) {
			t.Errorf("%s: oldID restored as a second startable instance row", scenario.name)
		}
		for _, id := range current.TabOrder["wt-1"] {
			if id == oldID {
				t.Errorf("%s: oldID restored as a second startable tab", scenario.name)
			}
		}
		var replacementRows []store.ManagedInstance
		for _, inst := range current.Instances {
			if inst.RestartedFrom == oldID {
				replacementRows = append(replacementRows, inst)
			}
		}
		if len(replacementRows) != 1 {
			t.Errorf("%s: visible records with restarted_from=oldID=%d, want exactly 1", scenario.name, len(replacementRows))
		}
		newID := ""
		if len(replacementRows) > 0 {
			newID = replacementRows[0].ID
		} else if ids := issue167rUnknownIDs(current, initialIDs); len(ids) > 0 {
			newID = ids[0]
		}
		if newID != "" {
			if got := current.TabOrder["wt-1"]; !reflect.DeepEqual(got, []string{newID}) {
				t.Errorf("%s: final tab_order=%v, want only replacement in original slot [%s]", scenario.name, got, newID)
			}
			failedEvent, failedSeen := f.log.waitSince(marker, 3*time.Second, func(ev issue167Event) bool {
				return ev.Type == "store_commit" && ev.ID == newID && ev.Status == StatusFailed.String()
			})
			got, present := f.store.currentInstance(newID)
			if !present || got.Status != StatusFailed.String() || got.LastError == "" || !failedSeen {
				t.Errorf("%s: replacement terminal record present=%t status=%q lastErrorEmpty=%t failedCommit=%t, want failed with reason", scenario.name, present, got.Status, got.LastError == "", failedSeen)
			}
			replacements, aliasesPresent := issue167rReplacements(f.store.currentState())
			if !aliasesPresent || replacements[oldID] != newID {
				t.Errorf("%s: replacements[oldID]=%q present=%t, want persistent alias to %q", scenario.name, replacements[oldID], aliasesPresent, newID)
			}
			if spawn, ok := f.kind.spawnCall(1); ok && spawn.State != nil {
				if scenario.keepAlive {
					stopReturn, stopSeen := f.log.first(func(ev issue167Event) bool {
						return ev.Seq > marker && ev.Type == "kind_stop_return" && ev.Handle == spawn.State && ev.Err == ""
					})
					if got := f.kind.stopCountFor(spawn.State); got < 1 || spawn.State.isAlive() {
						t.Errorf("%s: partial handle Kind.Stop calls=%d alive=%t, want reclaimed before failed", scenario.name, got, spawn.State.isAlive())
					}
					if !stopSeen || !failedSeen || failedEvent.Seq < stopReturn.Seq {
						t.Errorf("%s: failed commit seq=%d present=%t successful reclaim seq=%d present=%t, want reclaim first", scenario.name, failedEvent.Seq, failedSeen, stopReturn.Seq, stopSeen)
					}
				} else if spawn.State.isAlive() {
					t.Errorf("%s: pre-process failure left a live fake process", scenario.name)
				}
			} else {
				t.Errorf("%s: Spawn call/state present=%t, want controlled handle evidence", scenario.name, ok && spawn.State != nil)
			}
		}
		issue167rAssertReplacementIntegrity(t, scenario.name+" Spawn failure", f.store.currentState())
	}
}

// TestIssue167RestartDeleteAndStopSerialization covers PLAN §3.2 operation ordering.
// Contract owner: T17.
func TestIssue167RestartDeleteAndStopSerialization(t *testing.T) {
	for _, operation := range []string{"delete", "stop"} {
		f := newIssue167Fixture(t)
		oldID := "restart-serialization-old-" + operation
		seedInstances := []store.ManagedInstance{issue167rInstance(f, oldID, "wt-1", StatusStopped.String())}
		issue167rSeedStore(t, f, issue167rState(f, seedInstances, map[string][]string{"wt-1": {oldID}}))
		initialIDs := issue167rIDSet(seedInstances)
		spawnGate := make(chan struct{})
		var spawnOnce sync.Once
		releaseSpawn := func() { spawnOnce.Do(func() { close(spawnGate) }) }
		t.Cleanup(releaseSpawn)
		f.kind.setSpawnGate(spawnGate)
		var wg sync.WaitGroup
		issue167rTrackGroup(t, f, &wg)
		restartResult := issue167rRestartAsync(&wg, f.mgr, oldID, 1)
		spawnEntered := false
		entryTimer := time.NewTimer(2 * time.Second)
		select {
		case <-f.kind.spawnEntered:
			spawnEntered = true
		case <-entryTimer.C:
		}
		entryTimer.Stop()
		if !spawnEntered {
			t.Errorf("%s: first replacement Spawn entry observed=%t, want true", operation, spawnEntered)
		}
		var operationResult <-chan error
		if operation == "delete" {
			operationResult = issue167rErrorAsync(&wg, func() error { return f.mgr.Delete(oldID) })
		} else {
			operationResult = issue167rErrorAsync(&wg, func() error { return f.mgr.Stop(oldID) })
		}
		operationErr, operationReturned := issue167rAwaitError(operationResult, 2*time.Second)
		if !operationReturned || operationErr == nil {
			t.Errorf("%s old alias after replacement commit returned=%t error=%s, want true/non-nil replaced error", operation, operationReturned, issue167rErrorState(operationErr))
		} else if firstSpawn, ok := f.kind.spawnCall(1); ok {
			issue167rAssertReplaced(t, operation+" alias after commit", operationErr, oldID, firstSpawn.ID)
		}
		releaseSpawn()
		first, firstReturned := issue167rAwaitRestart(restartResult, 3*time.Second)
		if !firstReturned || first.Err != nil {
			t.Errorf("%s: first Restart returned=%t error=%s, want true/nil", operation, firstReturned, issue167rErrorState(first.Err))
		}
		if operation == "delete" {
			spawnBeforeSecond := f.kind.spawnCount()
			second, secondReturned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 2), 3*time.Second)
			if !secondReturned || second.Err == nil {
				t.Errorf("second old-alias Restart returned=%t error=%s, want true/non-nil", secondReturned, issue167rErrorState(second.Err))
			} else if firstSpawn, ok := f.kind.spawnCall(1); ok {
				issue167rAssertReplaced(t, "second old-alias Restart", second.Err, oldID, firstSpawn.ID)
			}
			if got := f.kind.spawnCount() - spawnBeforeSecond; got != 0 {
				t.Errorf("second old-alias Restart Spawn delta=%d, want 0", got)
			}
		} else if spawn, ok := f.kind.spawnCall(1); ok && spawn.State != nil {
			marker := f.log.sequence()
			spawn.Ready.Close()
			f.log.waitSince(marker, 2500*time.Millisecond, func(ev issue167Event) bool {
				return ev.Type == "store_commit" && ev.ID == spawn.ID && ev.Status == StatusRunning.String()
			})
			if got := f.kind.stopCountFor(spawn.State); got != 0 {
				t.Errorf("Stop(old alias) reached the new handle: Kind.Stop calls=%d, want 0", got)
			}
			if got, present := f.store.currentInstance(spawn.ID); !present || got.Status == StatusStopped.String() {
				t.Errorf("new instance after old-alias Stop present=%t status=%q, want present and not stopped", present, got.Status)
			}
		} else {
			t.Errorf("stop scenario new Spawn state present=%t, want true", ok && spawn.State != nil)
		}
		final := f.store.currentState()
		if issue167rContainsID(final.Instances, oldID) {
			t.Errorf("%s: oldID remains in final instances", operation)
		}
		newIDs := issue167rUnknownIDs(final, initialIDs)
		if len(newIDs) != 1 {
			t.Errorf("%s: final new visible IDs=%v, want exactly one surviving replacement", operation, newIDs)
		}
		if len(newIDs) == 1 {
			replacements, present := issue167rReplacements(final)
			if !present || replacements[oldID] != newIDs[0] {
				t.Errorf("%s: replacements[oldID]=%q present=%t, alias must survive invalid old-ID operation", operation, replacements[oldID], present)
			}
			count := 0
			for _, id := range final.TabOrder["wt-1"] {
				if id == oldID {
					t.Errorf("%s: oldID remains in final tab_order", operation)
				}
				if id == newIDs[0] {
					count++
				}
			}
			if count != 1 {
				t.Errorf("%s: newID tab occurrences=%d, want 1", operation, count)
			}
		}
		if got := f.kind.spawnCount(); got != 1 {
			t.Errorf("%s: total Spawn calls=%d, want only the first replacement", operation, got)
		}
	}

	// Delete-first is expressed by completing Delete before Restart begins.
	// Blocking inside SaveWithVersion would contend with the target's instance
	// operation lock and could make the two public operations wait on each other.
	f := newIssue167Fixture(t)
	const oldID = "restart-delete-first-old"
	const keepID = "restart-delete-first-keep"
	issue167rSeedStore(t, f, issue167rState(f, []store.ManagedInstance{
		issue167rInstance(f, keepID, "wt-1", StatusStopped.String()),
		issue167rInstance(f, oldID, "wt-1", StatusStopped.String()),
	}, map[string][]string{"wt-1": {keepID, oldID}}))
	spawnBefore := f.kind.spawnCount()
	if delErr := f.mgr.Delete(oldID); delErr != nil {
		t.Errorf("Delete-first setup error=%s, want nil", issue167rErrorState(delErr))
	}
	if issue167rContainsID(f.store.currentState().Instances, oldID) {
		t.Errorf("Delete-first setup left oldID in instances")
	}
	_, restartErr := f.mgr.Restart(oldID)
	if !errors.Is(restartErr, ErrInstanceNotFound) {
		t.Errorf("Delete-first Restart ErrInstanceNotFound=%t, want true", errors.Is(restartErr, ErrInstanceNotFound))
	}
	if got := f.kind.spawnCount() - spawnBefore; got != 0 {
		t.Errorf("Delete-first Restart Spawn delta=%d, want 0", got)
	}
	final := f.store.currentState()
	if len(final.Instances) != 1 || final.Instances[0].ID != keepID {
		t.Errorf("Delete-first final instances=%v, want only %q", issue167rIDSet(final.Instances), keepID)
	}
	for _, id := range final.TabOrder["wt-1"] {
		if id != keepID && id != oldID {
			t.Errorf("Delete-first tab_order contains failed Restart new ID %q", id)
		}
	}
	if replacements, present := issue167rReplacements(final); present {
		if _, exists := replacements[oldID]; exists {
			t.Errorf("Delete-first failed Restart left an alias for oldID")
		}
		issue167rAssertReplacementIntegrity(t, "Delete-first failed Restart", final)
	}
}

// TestIssue167RestartCrashRecoveryBeforeAndAfterCommit covers PLAN §2.5 and §3.2 step 6.
// Contract owner: T17 (with T13).
func TestIssue167RestartCrashRecoveryBeforeAndAfterCommit(t *testing.T) {
	f := newIssue167Fixture(t)
	const oldID = "restart-pre-crash-old"
	seedInstances := []store.ManagedInstance{issue167rInstance(f, oldID, "wt-1", StatusStopped.String())}
	initialOrder := []string{oldID}
	issue167rSeedStore(t, f, issue167rState(f, seedInstances, map[string][]string{"wt-1": initialOrder}))
	initialIDs := issue167rIDSet(seedInstances)
	spawnBefore := f.kind.spawnCount()
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if !issue167rContainsID(st.Instances, oldID) {
			return errors.New("synthetic pre-commit crash equivalent")
		}
		return nil
	})
	var beforeWG sync.WaitGroup
	issue167rTrackGroup(t, f, &beforeWG)
	result, returned := issue167rAwaitRestart(issue167rRestartAsync(&beforeWG, f.mgr, oldID, 1), 5*time.Second)
	f.store.setSaveFailureRule(nil)
	m2 := NewManager(f.mgr.Registry, f.store, nil)
	m2.DataDir, m2.Root = f.mgr.DataDir, f.mgr.Root
	_, reconcileErr := m2.ReconcileRunningOnStartup()
	if reconcileErr != nil {
		t.Errorf("pre-commit crash recovery returned error=%s, want nil", issue167rErrorState(reconcileErr))
	}
	if !returned || result.Err == nil {
		t.Errorf("pre-commit crash-equivalent Restart returned=%t error=%s, want true/non-nil", returned, issue167rErrorState(result.Err))
	}
	if got := f.kind.spawnCount() - spawnBefore; got != 0 {
		t.Errorf("pre-commit crash-equivalent Spawn delta=%d, want 0", got)
	}
	recovered := f.store.currentState()
	if !reflect.DeepEqual(issue167rIDSet(recovered.Instances), initialIDs) {
		t.Errorf("pre-commit recovery instances=%v, want exactly original %v", issue167rIDSet(recovered.Instances), initialIDs)
	}
	if !reflect.DeepEqual(recovered.TabOrder["wt-1"], initialOrder) {
		t.Errorf("pre-commit recovery tab_order=%v, want original %v", recovered.TabOrder["wt-1"], initialOrder)
	}

	f = newIssue167Fixture(t)
	const crashOldID = "restart-post-crash-old"
	const neighbourID = "restart-post-crash-neighbour"
	seedInstances = []store.ManagedInstance{
		issue167rInstance(f, neighbourID, "wt-1", StatusStopped.String()),
		issue167rInstance(f, crashOldID, "wt-1", StatusStopped.String()),
	}
	issue167rSeedStore(t, f, issue167rState(f, seedInstances, map[string][]string{"wt-1": {neighbourID, crashOldID}}))
	initialIDs = issue167rIDSet(seedInstances)
	spawnBefore = f.kind.spawnCount()
	spawnGate := make(chan struct{})
	hookGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	committedCh := make(chan struct{}, 1)
	f.store.setPostCommit(func(_ int, st store.State) {
		if issue167rContainsID(st.Instances, crashOldID) {
			return
		}
		newStarting := false
		for _, inst := range st.Instances {
			if initialIDs[inst.ID] == 0 && inst.Status == StatusStarting.String() {
				newStarting = true
			}
		}
		if !newStarting {
			return
		}
		select {
		case committedCh <- struct{}{}:
		default:
		}
		f.store.waitForTestGate(hookGate)
	})
	restartDone := make(chan error, 1)
	var restartWG sync.WaitGroup
	restartWG.Add(1)
	go func() {
		defer restartWG.Done()
		_, err := f.mgr.Restart(crashOldID)
		restartDone <- err
	}()
	t.Cleanup(func() {
		f.kind.setSpawnErrorMode(errors.New("synthetic post-crash stale restart"), false, false)
		close(hookGate)
		f.kind.release()
		restartDoneCh := make(chan struct{})
		go func() {
			restartWG.Wait()
			close(restartDoneCh)
		}()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-restartDoneCh:
		case <-timer.C:
		}
	})
	commitFirst := false
	spawnFirst := false
	observeTimer := time.NewTimer(3 * time.Second)
	select {
	case <-committedCh:
		commitFirst = true
	case <-f.kind.spawnEntered:
		spawnFirst = true
	case <-observeTimer.C:
	}
	observeTimer.Stop()
	if commitFirst {
		if got := f.kind.spawnCount(); got != spawnBefore {
			t.Errorf("post-commit pre-Spawn crash window Spawn calls=%d before=%d, want unchanged", got, spawnBefore)
		}
	}
	if spawnFirst || !commitFirst {
		t.Errorf("replacement atomic commit did not precede Spawn in crash window (spawn observed first=%t commit observed first=%t)", spawnFirst, commitFirst)
	}
	m2 = NewManager(f.mgr.Registry, f.store, nil)
	m2.DataDir, m2.Root = f.mgr.DataDir, f.mgr.Root
	changed, reconcileErr := m2.ReconcileRunningOnStartup()
	if reconcileErr != nil || changed < 1 {
		t.Errorf("post-commit stale recovery changed=%d error=%s, want at least 1/nil", changed, issue167rErrorState(reconcileErr))
	}
	recovered = f.store.currentState()
	if issue167rContainsID(recovered.Instances, crashOldID) {
		t.Errorf("post-commit recovery restored oldID as an instance row")
	}
	newIDs := issue167rUnknownIDs(recovered, initialIDs)
	if len(newIDs) != 1 {
		t.Errorf("post-commit recovery new rows=%v, want exactly one", newIDs)
	}
	if len(newIDs) == 1 {
		newID := newIDs[0]
		got, present := f.store.currentInstance(newID)
		if !present || got.Status != StatusStopped.String() {
			t.Errorf("post-commit recovered new record present=%t status=%q, want stale starting converged to stopped", present, got.Status)
		}
		if unconfirmed, _ := issue167InstanceFields(got)["recovery_unconfirmed"].(bool); !unconfirmed {
			t.Errorf("post-commit recovered new record recovery_unconfirmed=%t, want true", unconfirmed)
		}
		replacements, aliasesPresent := issue167rReplacements(recovered)
		if !aliasesPresent || replacements[crashOldID] != newID {
			t.Errorf("post-commit recovery replacements[oldID]=%q present=%t, want direct alias to %q", replacements[crashOldID], aliasesPresent, newID)
		}
		wantOrder := []string{neighbourID, newID}
		if !reflect.DeepEqual(recovered.TabOrder["wt-1"], wantOrder) {
			t.Errorf("post-commit recovery tab_order=%v, want in-place %v", recovered.TabOrder["wt-1"], wantOrder)
		}
	}
}

// TestIssue167StartPreCommitCleanupAndPostCommitCancelTerminal covers PLAN §2.1 steps 6-7.
// Contract owner: T08.
func TestIssue167StartPreCommitCleanupAndPostCommitCancelTerminal(t *testing.T) {
	f := newIssue167Fixture(t)
	issue167rSeedStore(t, f, issue167rState(f, nil, map[string][]string{"wt-1": {}}))
	type preCommitHookState struct {
		gate        chan struct{}
		entered     chan string
		failErr     error
		armed       bool
		existingIDs map[string]bool
	}
	var hookMu sync.Mutex
	hookState := preCommitHookState{}
	snapshotHook := func() preCommitHookState {
		hookMu.Lock()
		defer hookMu.Unlock()
		return hookState
	}
	newInstanceID := func(st store.State, existingIDs map[string]bool) string {
		for _, inst := range st.Instances {
			if !existingIDs[inst.ID] {
				return inst.ID
			}
		}
		return ""
	}
	f.store.setPreCommit(func(_ int, st store.State, _ int64) {
		snapshot := snapshotHook()
		newID := newInstanceID(st, snapshot.existingIDs)
		if !snapshot.armed || newID == "" {
			return
		}
		select {
		case snapshot.entered <- newID:
		default:
		}
		f.store.waitForTestGate(snapshot.gate)
	})
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		snapshot := snapshotHook()
		if snapshot.armed && newInstanceID(st, snapshot.existingIDs) != "" {
			return snapshot.failErr
		}
		return nil
	})
	var waiterWG sync.WaitGroup
	issue167rTrackGroup(t, f, &waiterWG)
	handoffBarrier := func() {
		ping := make(chan struct{})
		pong := make(chan struct{})
		helperDone := make(chan struct{})
		go func() {
			for i := 0; i < 200; i++ {
				<-ping
				pong <- struct{}{}
			}
			close(helperDone)
		}()
		for i := 0; i < 200; i++ {
			ping <- struct{}{}
			<-pong
		}
		close(ping)
		<-helperDone
	}
	var abortedIDs []string
	for attempt := 1; attempt <= 5; attempt++ {
		gate := make(chan struct{})
		entered := make(chan string, 4)
		currentBefore := f.store.currentState()
		existingIDs := make(map[string]bool, len(currentBefore.Instances))
		for _, inst := range currentBefore.Instances {
			existingIDs[inst.ID] = true
		}
		failure := errors.New("synthetic pre-commit save failure")
		if attempt == 2 {
			failure = store.ErrVersionConflict
		}
		hookMu.Lock()
		hookState = preCommitHookState{gate: gate, entered: entered, failErr: failure, armed: true, existingIDs: existingIDs}
		hookMu.Unlock()
		startResult := f.startAsync(context.Background())
		newID := ""
		enteredOK := false
		enteredTimer := time.NewTimer(2 * time.Second)
		select {
		case newID = <-entered:
			enteredOK = true
		case <-enteredTimer.C:
		}
		enteredTimer.Stop()
		if !enteredOK {
			close(gate)
			startReturned := false
			startTimer := time.NewTimer(2 * time.Second)
			select {
			case <-startResult:
				startReturned = true
			case <-startTimer.C:
			}
			startTimer.Stop()
			hookMu.Lock()
			hookState.armed = false
			hookMu.Unlock()
			t.Errorf("attempt=%d: pre-commit entry observed=%t startReturned=%t, want true", attempt, enteredOK, startReturned)
			continue
		}
		waiterCh := make(chan error, 1)
		waiterWG.Add(1)
		go func(id string) {
			defer waiterWG.Done()
			waiterCh <- f.mgr.Stop(id)
		}(newID)
		handoffBarrier()
		stopReturnedEarly := false
		waiterConsumed := false
		select {
		case <-waiterCh:
			stopReturnedEarly = true
			waiterConsumed = true
		default:
		}
		close(gate)
		startReturned := false
		var completedStart issue167StartResult
		startTimer := time.NewTimer(2 * time.Second)
		select {
		case completedStart = <-startResult:
			startReturned = true
		case <-startTimer.C:
		}
		startTimer.Stop()
		waiterDone := waiterConsumed
		if !waiterConsumed {
			_, waiterDone = issue167rAwaitError(waiterCh, 2*time.Second)
		}
		hookMu.Lock()
		hookState.armed = false
		hookMu.Unlock()
		abortedIDs = append(abortedIDs, newID)
		if stopReturnedEarly {
			t.Errorf("attempt=%d: pre-commit waiter returned early=%t, want false while Save is blocked", attempt, stopReturnedEarly)
		}
		if !startReturned || completedStart.Err == nil {
			t.Errorf("attempt=%d: pre-commit Start returned=%t error=%s, want true/non-nil", attempt, startReturned, issue167rErrorState(completedStart.Err))
		}
		if !waiterDone {
			t.Errorf("attempt=%d: waiter returned after abort=%t, want true from done close", attempt, waiterDone)
		}
		if _, getErr := f.mgr.Get(newID); !errors.Is(getErr, ErrInstanceNotFound) {
			t.Errorf("attempt=%d: post-abort Get ErrInstanceNotFound=%t, want true", attempt, errors.Is(getErr, ErrInstanceNotFound))
		}
		if postStopErr := f.mgr.Stop(newID); !errors.Is(postStopErr, ErrInstanceNotFound) {
			t.Errorf("attempt=%d: post-abort Stop ErrInstanceNotFound=%t, want true", attempt, errors.Is(postStopErr, ErrInstanceNotFound))
		}
		if got := f.kind.spawnCount(); got != 0 {
			t.Errorf("attempt=%d: cumulative Spawn calls=%d, want 0 across failed pre-commit generations", attempt, got)
		}
		current := f.store.currentState()
		if len(current.Instances) != len(existingIDs) {
			t.Errorf("attempt=%d: committed instance rows=%d, want unchanged %d", attempt, len(current.Instances), len(existingIDs))
		}
		for _, abortedID := range abortedIDs {
			if issue167rContainsID(current.Instances, abortedID) {
				t.Errorf("attempt=%d: aborted generation %q remains in instances", attempt, abortedID)
			}
			for _, order := range current.TabOrder {
				for _, id := range order {
					if id == abortedID {
						t.Errorf("attempt=%d: aborted generation %q remains in tab_order", attempt, abortedID)
					}
				}
			}
		}
	}
	hookMu.Lock()
	hookState.armed = false
	hookMu.Unlock()
	success := f.startAsync(context.Background())
	var successResult issue167StartResult
	successReturned := false
	successTimer := time.NewTimer(3 * time.Second)
	select {
	case successResult = <-success:
		successReturned = true
	case <-successTimer.C:
	}
	successTimer.Stop()
	if !successReturned || successResult.Err != nil {
		t.Errorf("Start after repeated pre-commit failures returned=%t error=%s, want true/nil", successReturned, issue167rErrorState(successResult.Err))
	}
	if got := f.kind.spawnCount(); got != 1 {
		t.Errorf("Start after pre-commit recovery Spawn calls=%d, want 1", got)
	}
	for _, abortedID := range abortedIDs {
		if successResult.Instance.ID == abortedID {
			t.Errorf("fresh Start reused aborted generation ID %q", abortedID)
		}
	}
	if successResult.Instance.ID == "" {
		t.Errorf("fresh Start returned an empty ID")
	}
	if spawn, ok := f.kind.spawnCall(1); ok {
		marker := f.log.sequence()
		spawn.Ready.Close()
		_, runningSeen := issue167WaitCommit(f.store, successResult.Instance.ID, StatusRunning.String(), marker, 2*time.Second)
		if !runningSeen {
			t.Errorf("Start after pre-commit recovery running commit=%t, want true", runningSeen)
		}
	} else {
		t.Errorf("successful Start Spawn call present=%t, want true", ok)
	}

	f = newIssue167Fixture(t)
	issue167rSeedStore(t, f, issue167rState(f, nil, map[string][]string{"wt-1": {}}))
	spawnGate := make(chan struct{})
	f.kind.setSpawnGate(spawnGate)
	f.kind.setSpawnErrorMode(errors.New("synthetic post-commit preStart validation failure"), false, false)
	startResult := f.startAsync(context.Background())
	spawnEntered := false
	var spawn issue167SpawnCall
	entryTimer := time.NewTimer(2 * time.Second)
	select {
	case spawn = <-f.kind.spawnEntered:
		spawnEntered = true
	case <-entryTimer.C:
	}
	entryTimer.Stop()
	if !spawnEntered {
		t.Errorf("post-commit cancellation Spawn entry observed=%t, want true", spawnEntered)
	}
	stopResult := make(chan error, 1)
	marker := f.log.sequence()
	go func() { stopResult <- f.mgr.Stop(spawn.ID) }()
	race := issue167FirstStoppingOrStopReturn(f.store, spawn.ID, marker, stopResult)
	close(spawnGate)
	started := false
	var completedStart issue167StartResult
	startTimer := time.NewTimer(3 * time.Second)
	select {
	case completedStart = <-startResult:
		started = true
	case <-startTimer.C:
	}
	startTimer.Stop()
	if !started {
		t.Errorf("post-commit cancelled Start return observed=%t, want true", started)
	}
	stopCompleted := race.Observed == "stop_returned"
	if !stopCompleted {
		_, stopCompleted = issue167rAwaitError(stopResult, 3*time.Second)
	}
	if !stopCompleted {
		t.Errorf("post-commit cancellation Stop return observed=%t, want true", stopCompleted)
	}
	_ = completedStart
	got, present := f.store.currentInstance(spawn.ID)
	if !present {
		t.Errorf("post-commit cancelled visible starting record was removed")
	} else {
		if got.Status != StatusStopped.String() {
			t.Errorf("post-commit cancelled Start completed with status=%q, want stopped persisted before Start return", got.Status)
		}
		intent := issue167Intent(got)
		if intent != "start_cancel" && intent != "user_stop" {
			t.Errorf("post-commit cancelled termination_intent=%q, want start_cancel or user_stop", intent)
		}
	}

	f = newIssue167Fixture(t)
	issue167rSeedStore(t, f, issue167rState(f, nil, map[string][]string{"wt-1": {}}))
	f.kind.setSpawnErrorMode(errors.New("synthetic post-commit preStart failure"), false, false)
	_, startErr := f.mgr.Start(context.Background(), StartParams{WorktreeID: "wt-1", Kind: f.kind.Manifest().Name, Name: "synthetic"})
	if startErr == nil {
		t.Errorf("post-commit preStart Start error=nil, want non-nil")
	}
	current := f.store.currentState()
	if len(current.Instances) != 1 {
		t.Errorf("post-commit failure visible rows=%d, want 1", len(current.Instances))
	} else if got := current.Instances[0]; got.Status != StatusFailed.String() || got.LastError == "" {
		t.Errorf("post-commit failure record status=%q lastErrorEmpty=%t, want failed with reason", got.Status, got.LastError == "")
	}
	if f.kind.spawnCount() != 1 || f.kind.liveHandleCount() != 0 {
		t.Errorf("post-commit failure Spawn calls=%d liveHandles=%d, want 1/0", f.kind.spawnCount(), f.kind.liveHandleCount())
	}
}

// TestIssue167ReplacementsSingleHopConsecutiveAndDeletionReclaim covers PLAN §3.1 rules 1-5.
// Contract owner: T16 (with T18).
func TestIssue167ReplacementsSingleHopConsecutiveAndDeletionReclaim(t *testing.T) {
	f := newIssue167Fixture(t)
	fs := store.FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	const oldA = "replacement-chain-old-a"
	const otherOld = "replacement-chain-other-old"
	seed := issue167rState(f, []store.ManagedInstance{
		issue167rInstance(f, oldA, "wt-1", StatusStopped.String()),
		issue167rInstance(f, otherOld, "wt-1", StatusStopped.String()),
	}, map[string][]string{"wt-1": {oldA, otherOld}})
	if err := fs.Save(seed); err != nil {
		t.Errorf("FileStore seed save failed=%t", err != nil)
		return
	}
	f.mgr.Store = fs
	instB, errB := f.mgr.Restart(oldA)
	if errB != nil || instB.ID == "" {
		t.Errorf("first consecutive Restart error=%s freshID=%t, want nil/true", issue167rErrorState(errB), instB.ID != "")
		return
	}
	if err := f.mgr.Stop(instB.ID); err != nil {
		t.Errorf("Stop intermediate current error=%s, want nil", issue167rErrorState(err))
	}
	if stopped, err := fs.Load(); err != nil {
		t.Errorf("intermediate state Load failed=%t", err != nil)
	} else {
		for _, inst := range stopped.Instances {
			if inst.ID == instB.ID && inst.Status != StatusStopped.String() {
				t.Errorf("intermediate current status=%q after Stop return, want stopped", inst.Status)
			}
		}
	}
	instC, errC := f.mgr.Restart(instB.ID)
	if errC != nil || instC.ID == "" {
		t.Errorf("second consecutive Restart error=%s freshID=%t, want nil/true", issue167rErrorState(errC), instC.ID != "")
		return
	}
	otherNew, errOther := f.mgr.Restart(otherOld)
	if errOther != nil || otherNew.ID == "" {
		t.Errorf("unrelated Restart error=%s freshID=%t, want nil/true", issue167rErrorState(errOther), otherNew.ID != "")
		return
	}
	beforeReorder, err := fs.Load()
	if err != nil {
		t.Errorf("pre-reorder Load failed=%t", err != nil)
	} else if err := f.mgr.ReorderInstances("wt-1", []string{otherNew.ID, instC.ID}, beforeReorder.Version); err != nil {
		t.Errorf("valid current-ID reorder error=%s, want nil", issue167rErrorState(err))
	}
	raw, replacements, aliasesPresent, readOK := issue167rRawFileState(fs.Path)
	if !readOK {
		t.Errorf("raw state readable=%t, want true", readOK)
		return
	}
	if !aliasesPresent || replacements[oldA] != instC.ID || replacements[instB.ID] != instC.ID || replacements[otherOld] != otherNew.ID {
		t.Errorf("consecutive replacements=%v present=%t, want oldA/intermediate directly to final plus unrelated alias", replacements, aliasesPresent)
	}
	for oldID, newID := range replacements {
		if _, chained := replacements[newID]; chained {
			t.Errorf("replacement %q points to alias key %q, want single hop", oldID, newID)
		}
	}
	ids := issue167rRawIDs(raw)
	if ids[oldA] != 0 || ids[instB.ID] != 0 || ids[otherOld] != 0 || ids[instC.ID] != 1 || ids[otherNew.ID] != 1 {
		t.Errorf("instances contain historical aliases or miss current rows: %v", ids)
	}
	order := issue167rRawOrder(raw, "wt-1")
	for _, id := range order {
		if id == oldA || id == instB.ID || id == otherOld {
			t.Errorf("tab_order contains historical alias %q: %v", id, order)
		}
	}
	if err := f.mgr.Stop(instC.ID); err != nil {
		t.Errorf("Stop final current error=%s, want nil", issue167rErrorState(err))
	}
	if err := f.mgr.Delete(instC.ID); err != nil {
		t.Errorf("Delete final current error=%s, want nil", issue167rErrorState(err))
	}
	raw, replacements, aliasesPresent, readOK = issue167rRawFileState(fs.Path)
	if !readOK {
		t.Errorf("post-delete raw state readable=%t, want true", readOK)
		return
	}
	ids = issue167rRawIDs(raw)
	if ids[instC.ID] != 0 {
		t.Errorf("deleted current ID remains in instances: %v", ids)
	}
	for oldID, newID := range replacements {
		if newID == instC.ID {
			t.Errorf("alias %q still points to deleted current ID", oldID)
		}
	}
	if !aliasesPresent || replacements[otherOld] != otherNew.ID {
		t.Errorf("unrelated alias after Delete=%q present=%t, want preserved %q", replacements[otherOld], aliasesPresent, otherNew.ID)
	}
	if _, err := f.mgr.Get(oldA); !errors.Is(err, ErrInstanceNotFound) {
		t.Errorf("Get(oldA) not-found=%t after alias reclaim, want true", errors.Is(err, ErrInstanceNotFound))
	}
	if _, err := f.mgr.Get(instB.ID); !errors.Is(err, ErrInstanceNotFound) {
		t.Errorf("Get(intermediate) not-found=%t after alias reclaim, want true", errors.Is(err, ErrInstanceNotFound))
	}
}

// TestIssue167RestartPreservesAdhocConfigAndSpawnParams covers F-01:
// an ad-hoc Restart must carry the old record's non-nil sentinel
// Command/Cwd/Env through the atomic commit into the actual Spawn.
func TestIssue167RestartPreservesAdhocConfigAndSpawnParams(t *testing.T) {
	f := newIssue167Fixture(t)
	const oldID = "restart-adhoc-config-old"
	old := issue167rInstance(f, oldID, "wt-1", StatusStopped.String())
	old.Command = "sentinel-adhoc-cmd"
	old.Cwd = "/synthetic/adhoc-cwd"
	old.Name = "sentinel-adhoc-name"
	old.Env = map[string]string{"ADHOC_SENTINEL": "adhoc-value", "SECOND": "2"}
	issue167rSeedStore(t, f, issue167rState(f, []store.ManagedInstance{old}, map[string][]string{"wt-1": {oldID}}))
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	result, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 5*time.Second)
	if !returned || result.Err != nil || result.Instance.ID == "" {
		t.Fatalf("adhoc Restart returned=%t error=%s freshID=%t", returned, issue167rErrorState(result.Err), result.Instance.ID != "")
	}
	// Atomic commit record carries the full ad-hoc config.
	var committed store.ManagedInstance
	for _, st := range f.store.committedStates() {
		if issue167rContainsID(st.Instances, oldID) {
			continue
		}
		for _, inst := range st.Instances {
			if inst.ID == result.Instance.ID {
				committed = inst
			}
		}
	}
	if committed.ID != result.Instance.ID {
		t.Fatalf("atomic commit missing new record %q", result.Instance.ID)
	}
	if committed.Command != "sentinel-adhoc-cmd" || committed.Cwd != "/synthetic/adhoc-cwd" ||
		committed.WorktreeID != "wt-1" || committed.WorktreeName != "wt-1-name" ||
		committed.TagID != "adhoc" || committed.Name != "sentinel-adhoc-name" {
		t.Errorf("atomic commit config=%+v, want sentinel command/cwd/worktree/tag/name", committed)
	}
	if !reflect.DeepEqual(committed.Env, old.Env) {
		t.Errorf("atomic commit Env=%v, want %v", committed.Env, old.Env)
	}
	params, ok := f.kind.spawnParams(1)
	if !ok {
		t.Fatalf("SpawnParams snapshot missing for call 1")
	}
	if params.Command != "sentinel-adhoc-cmd" || params.WorktreePath != "/synthetic/adhoc-cwd" ||
		params.WorktreeID != "wt-1" || params.WorktreeName != "wt-1-name" ||
		params.Name != "sentinel-adhoc-name" || params.InstanceID != result.Instance.ID || params.TagID != "" {
		t.Errorf("Spawn received params=%+v, want sentinel command/path/worktree/name/id and normalized empty TagID", params)
	}
	if !reflect.DeepEqual(params.ExtraEnv, old.Env) {
		t.Errorf("Spawn received ExtraEnv=%v, want %v", params.ExtraEnv, old.Env)
	}
	// Mutating the returned snapshot must not corrupt the recorded one.
	params.ExtraEnv["ADHOC_SENTINEL"] = "mutated"
	if again, _ := f.kind.spawnParams(1); again.ExtraEnv["ADHOC_SENTINEL"] != "adhoc-value" {
		t.Errorf("SpawnParams snapshot aliases the recorded Env: %v", again.ExtraEnv)
	}
	// REV2-03: a kind-side mutation of the ExtraEnv map it received
	// must not reach the already-committed record, the live store
	// record, or the seed's old.Env — i.e. restartConfig must copy
	// old.Env, not alias it.
	if spawn, ok := f.kind.spawnCall(1); !ok || spawn.ReceivedEnv == nil {
		t.Fatalf("ReceivedEnv not recorded for Spawn call 1 (ok=%t)", ok)
	} else {
		spawn.ReceivedEnv["ADHOC_SENTINEL"] = "kind-mutated"
		spawn.ReceivedEnv["KIND_ONLY"] = "1"
		if current, present := f.store.currentInstance(result.Instance.ID); !present ||
			current.Env["ADHOC_SENTINEL"] != "adhoc-value" || current.Env["KIND_ONLY"] != "" {
			t.Errorf("kind-side ExtraEnv mutation leaked into live record: present=%t Env=%v", present, current.Env)
		}
		if committed.Env["ADHOC_SENTINEL"] != "adhoc-value" || committed.Env["KIND_ONLY"] != "" {
			t.Errorf("kind-side ExtraEnv mutation leaked into committed record: Env=%v", committed.Env)
		}
		if old.Env["ADHOC_SENTINEL"] != "adhoc-value" || old.Env["KIND_ONLY"] != "" {
			t.Errorf("kind-side ExtraEnv mutation leaked into seed old.Env (shallow copy): %v", old.Env)
		}
	}
}

// TestIssue167RestartUsesRealTagDefinition covers F-02: a Restart of
// an instance with a real TagID re-resolves the tag definition.
func TestIssue167RestartUsesRealTagDefinition(t *testing.T) {
	f := newIssue167Fixture(t)
	tagsPath := filepath.Join(t.TempDir(), "tags.json")
	payload, err := json.Marshal(tag.File{Tags: []tag.Tag{{
		ID: "real-tag", Command: "sentinel-tag-cmd", Cwd: "sub/dir",
		PreStart: "sentinel-prestart", Env: map[string]string{"TAG_SENTINEL": "real-tag-value"},
	}}})
	if err != nil {
		t.Fatalf("marshal tags fixture: %v", err)
	}
	if err := os.WriteFile(tagsPath, payload, 0o600); err != nil {
		t.Fatalf("write tags fixture: %v", err)
	}
	f.mgr.Tags = tag.Manager{GlobalPath: tagsPath}
	const oldID = "restart-real-tag-old"
	old := issue167rInstance(f, oldID, "wt-1", StatusStopped.String())
	old.TagID = "real-tag"
	old.Command = "stale-command"
	old.Cwd = "/stale/cwd"
	old.Env = map[string]string{"STALE": "1"}
	issue167rSeedStore(t, f, issue167rState(f, []store.ManagedInstance{old}, map[string][]string{"wt-1": {oldID}}))
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	result, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 5*time.Second)
	if !returned || result.Err != nil || result.Instance.ID == "" {
		t.Fatalf("real-tag Restart returned=%t error=%s freshID=%t", returned, issue167rErrorState(result.Err), result.Instance.ID != "")
	}
	got, present := f.store.currentInstance(result.Instance.ID)
	wantCwd := filepath.Join("/synthetic/wt", "sub/dir")
	if !present || got.Command != "sentinel-tag-cmd" || got.Cwd != wantCwd ||
		got.TagID != "real-tag" || !reflect.DeepEqual(got.Env, map[string]string{"TAG_SENTINEL": "real-tag-value"}) {
		t.Errorf("real-tag new record present=%t record=%+v, want tag command/Cwd-joined/Env/TagID", present, got)
	}
	params, ok := f.kind.spawnParams(1)
	if !ok || params.Command != "sentinel-tag-cmd" || params.WorktreePath != wantCwd ||
		params.PreStart != "sentinel-prestart" || params.TagID != "real-tag" ||
		!reflect.DeepEqual(params.ExtraEnv, map[string]string{"TAG_SENTINEL": "real-tag-value"}) {
		t.Errorf("real-tag Spawn params ok=%t params=%+v, want tag command/Cwd/PreStart/Env/TagID", ok, params)
	}
}

// TestIssue167RestartCommitFailureAbortsOperationAndLockBoundary
// covers F-03 and R3: repeated commit failures (both error classes)
// abort the new startOperation — unregistered, context cancelled,
// done closed — and the old-ID lock is held during the commit attempt
// but released before the abort's cancel is observable after return.
func TestIssue167RestartCommitFailureAbortsOperationAndLockBoundary(t *testing.T) {
	for _, scenario := range []struct {
		name string
		err  error
	}{
		{name: "non-conflict", err: errors.New("synthetic commit failure")},
		{name: "version-conflict", err: store.ErrVersionConflict},
	} {
		f := newIssue167Fixture(t)
		oldID := "restart-abort-old-" + scenario.name
		initial := []store.ManagedInstance{issue167rInstance(f, oldID, "wt-1", StatusStopped.String())}
		initialIDs := issue167rIDSet(initial)
		issue167rSeedStore(t, f, issue167rState(f, initial, map[string][]string{"wt-1": {oldID}}))
		f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
			if !issue167rContainsID(st.Instances, oldID) {
				return scenario.err
			}
			return nil
		})
		var wg sync.WaitGroup
		issue167rTrackGroup(t, f, &wg)
		var abandoned []string
		for attempt := 0; attempt < 3; attempt++ {
			gate := make(chan struct{})
			entered := make(chan string, 1)
			var captured *startOperation
			var capturedMu sync.Mutex
			f.store.setPreCommit(func(_ int, st store.State, _ int64) {
				for _, inst := range st.Instances {
					if initialIDs[inst.ID] == 0 {
						if op := f.mgr.lookupStart(inst.ID); op != nil {
							capturedMu.Lock()
							captured = op
							capturedMu.Unlock()
							select {
							case entered <- inst.ID:
							default:
							}
						}
						f.store.waitForTestGate(gate)
						return
					}
				}
			})
			resultCh := issue167rRestartAsync(&wg, f.mgr, oldID, attempt+1)
			var newID string
			select {
			case newID = <-entered:
			case <-time.After(2 * time.Second):
				close(gate)
				t.Fatalf("%s attempt %d: pre-commit entry not observed", scenario.name, attempt)
			}
			// Lock held while the commit attempt is in flight.
			acquired := make(chan func(), 1)
			go func() { acquired <- f.mgr.lockInstance(oldID) }()
			select {
			case <-acquired:
				t.Errorf("%s attempt %d: old-ID lock acquirable during commit attempt, want held", scenario.name, attempt)
			case <-time.After(300 * time.Millisecond):
			}
			close(gate)
			result, returned := issue167rAwaitRestart(resultCh, 5*time.Second)
			if !returned || result.Err == nil {
				t.Errorf("%s attempt %d: Restart returned=%t error=%s, want true/non-nil", scenario.name, attempt, returned, issue167rErrorState(result.Err))
			}
			capturedMu.Lock()
			op := captured
			capturedMu.Unlock()
			if op == nil {
				t.Fatalf("%s attempt %d: captured startOperation is nil for %q", scenario.name, attempt, newID)
			}
			if f.mgr.lookupStart(newID) != nil {
				t.Errorf("%s attempt %d: lookupStart(%q) still registered after abort", scenario.name, attempt, newID)
			}
			if op.ctx.Err() == nil {
				t.Errorf("%s attempt %d: aborted operation context not cancelled", scenario.name, attempt)
			}
			select {
			case <-op.done:
			default:
				t.Errorf("%s attempt %d: aborted operation done not closed", scenario.name, attempt)
			}
			abandoned = append(abandoned, newID)
			// Lock free again after the failed commit.
			select {
			case unlock := <-acquired:
				unlock()
			case <-time.After(2 * time.Second):
				t.Errorf("%s attempt %d: old-ID lock not released after failed commit", scenario.name, attempt)
			}
			f.store.setPreCommit(nil)
		}
		f.store.setSaveFailureRule(nil)
		spawnBefore := f.kind.spawnCount()
		result, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 99), 5*time.Second)
		if !returned || result.Err != nil {
			t.Errorf("%s: retry after repeated failures returned=%t error=%s, want true/nil", scenario.name, returned, issue167rErrorState(result.Err))
		}
		if got := f.kind.spawnCount() - spawnBefore; got != 1 {
			t.Errorf("%s: retry Spawn delta=%d, want 1", scenario.name, got)
		}
		for _, id := range abandoned {
			if f.mgr.lookupStart(id) != nil {
				t.Errorf("%s: abandoned newID %q still in starts registry", scenario.name, id)
			}
		}
		if len(result.Instance.ID) > 0 {
			issue167rAssertReplacementIntegrity(t, scenario.name+" retry", f.store.currentState())
		}
	}
}

// TestIssue167RestartThenStopOldIDAfterCommitReturnsReplaced covers
// R1/F-04: Stop on the old ID after the replacement commit must
// return a typed replaced error and never touch the new handle.
func TestIssue167RestartThenStopOldIDAfterCommitReturnsReplaced(t *testing.T) {
	f := newIssue167Fixture(t)
	const oldID = "restart-stop-alias-old"
	issue167rSeedStore(t, f, issue167rState(f, []store.ManagedInstance{
		issue167rInstance(f, oldID, "wt-1", StatusStopped.String()),
	}, map[string][]string{"wt-1": {oldID}}))
	spawnGate := make(chan struct{})
	var spawnOnce sync.Once
	releaseSpawn := func() { spawnOnce.Do(func() { close(spawnGate) }) }
	t.Cleanup(releaseSpawn)
	f.kind.setSpawnGate(spawnGate)
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	restartResult := issue167rRestartAsync(&wg, f.mgr, oldID, 1)
	select {
	case spawn := <-f.kind.spawnEntered:
		stopErr := f.mgr.Stop(oldID)
		issue167rAssertReplaced(t, "Stop(old alias)", stopErr, oldID, spawn.ID)
		if got := f.kind.stopCountFor(spawn.State); got != 0 {
			t.Errorf("Stop(old alias) called Kind.Stop on new handle: calls=%d, want 0", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("replacement Spawn entry not observed")
	}
	releaseSpawn()
	if result, returned := issue167rAwaitRestart(restartResult, 3*time.Second); !returned || result.Err != nil {
		t.Errorf("Restart returned=%t error=%s, want true/nil", returned, issue167rErrorState(result.Err))
	}
}

// TestIssue167RestartCommitFailureReleasesLockBeforeAbort pins
// REV2-01: in Restart's commit-failure branch, restartPreAbortHook
// fires after release() and before abortBeforeCommit's cancel — so
// at hook time the old-ID lock must be immediately acquirable.
func TestIssue167RestartCommitFailureReleasesLockBeforeAbort(t *testing.T) {
	f := newIssue167Fixture(t)
	const oldID = "restart-pre-abort-hook-old"
	issue167rSeedStore(t, f, issue167rState(f, []store.ManagedInstance{
		issue167rInstance(f, oldID, "wt-1", StatusStopped.String()),
	}, map[string][]string{"wt-1": {oldID}}))
	f.store.setSaveFailureRule(func(_ int, st store.State, _ int64) error {
		if !issue167rContainsID(st.Instances, oldID) {
			return errors.New("synthetic pre-abort hook commit failure")
		}
		return nil
	})
	type hookReport struct {
		acquired bool
	}
	reportCh := make(chan hookReport, 1)
	prevHook := restartPreAbortHook
	t.Cleanup(func() { restartPreAbortHook = prevHook })
	restartPreAbortHook = func(gotID string) {
		if gotID != oldID {
			reportCh <- hookReport{acquired: false}
			return
		}
		acquired := make(chan func(), 1)
		go func() { acquired <- f.mgr.lockInstance(oldID) }()
		select {
		case unlock := <-acquired:
			unlock()
			reportCh <- hookReport{acquired: true}
		case <-time.After(2 * time.Second):
			reportCh <- hookReport{acquired: false}
		}
	}
	var wg sync.WaitGroup
	issue167rTrackGroup(t, f, &wg)
	result, returned := issue167rAwaitRestart(issue167rRestartAsync(&wg, f.mgr, oldID, 1), 5*time.Second)
	if !returned || result.Err == nil {
		t.Fatalf("Restart returned=%t error=%s, want true/non-nil commit failure", returned, issue167rErrorState(result.Err))
	}
	select {
	case report := <-reportCh:
		if !report.acquired {
			t.Error("old-ID lock not acquirable at restartPreAbortHook time; release must precede abortBeforeCommit")
		}
	case <-time.After(2 * time.Second):
		t.Error("restartPreAbortHook did not fire on commit failure")
	}
}

// TestIssue167StopDoesNotHoldInstanceLockAcrossStartWait pins
// REV2-02: while Stop waits (bounded) on a pending startOperation,
// the per-ID operation lock must already be free for a competitor.
func TestIssue167StopDoesNotHoldInstanceLockAcrossStartWait(t *testing.T) {
	f := newIssue167Fixture(t)
	issue167rSeedStore(t, f, issue167rState(f, nil, map[string][]string{"wt-1": {}}))
	spawnGate := make(chan struct{})
	var spawnOnce sync.Once
	releaseSpawn := func() { spawnOnce.Do(func() { close(spawnGate) }) }
	t.Cleanup(releaseSpawn)
	f.kind.setSpawnGate(spawnGate)
	startResult := f.startAsync(context.Background())
	var spawn issue167SpawnCall
	select {
	case spawn = <-f.kind.spawnEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("Spawn entry not observed")
	}
	stopResult := make(chan error, 1)
	go func() { stopResult <- f.mgr.Stop(spawn.ID) }()
	// Wait until Stop has claimed the start and persisted stopping,
	// i.e. it is now in the bounded wait on op.done.
	marker := f.log.sequence()
	if _, ok := issue167WaitCommit(f.store, spawn.ID, StatusStopping.String(), marker, 2*time.Second); !ok {
		t.Fatal("stopping commit not observed before lock probe")
	}
	acquired := make(chan func(), 1)
	go func() { acquired <- f.mgr.lockInstance(spawn.ID) }()
	select {
	case unlock := <-acquired:
		unlock()
	case <-time.After(2 * time.Second):
		t.Fatal("lockInstance(sameID) blocked while Stop waits on startOperation; lock must not cross the wait")
	}
	select {
	case <-stopResult:
		t.Fatal("Stop returned before Spawn was released; probe did not observe the wait")
	default:
	}
	releaseSpawn()
	if _, ok := issue167rAwaitError(stopResult, 3*time.Second); !ok {
		t.Error("Stop did not return after Spawn release")
	}
	<-startResult
}

// TestIssue167RestartAcceptsFailedRecordWithPendingStartOperation
// covers the R1 critical window: the old Start's failed record is
// visible but its startOperation has not completed yet; Restart
// legally replaces the failed record, and a subsequent Stop(oldID)
// returns replaced, not a stale startOperation cancel.
func TestIssue167RestartAcceptsFailedRecordWithPendingStartOperation(t *testing.T) {
	f := newIssue167Fixture(t)
	issue167rSeedStore(t, f, issue167rState(f, nil, map[string][]string{"wt-1": {}}))
	f.kind.setSpawnErrorMode(errors.New("synthetic pending failed record"), false, false)
	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	f.store.setPostCommit(func(_ int, st store.State) {
		for _, inst := range st.Instances {
			if inst.Status == StatusFailed.String() {
				select {
				case entered <- struct{}{}:
				default:
				}
				f.store.waitForTestGate(gate)
				return
			}
		}
	})
	startResult := f.startAsync(context.Background())
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("failed record commit not observed")
	}
	// Old record is visible as failed while its operation is pending.
	var oldID string
	for _, inst := range f.store.currentState().Instances {
		if inst.Status == StatusFailed.String() {
			oldID = inst.ID
		}
	}
	if oldID == "" || f.mgr.lookupStart(oldID) == nil {
		t.Fatalf("pending window precondition failed: oldID=%q startOperation registered=%v", oldID, f.mgr.lookupStart(oldID) != nil)
	}
	f.kind.setSpawnErrorMode(nil, false, false)
	restarted, restartErr := f.mgr.Restart(oldID)
	if restartErr != nil {
		close(gate)
		t.Fatalf("Restart of pending-failed record error=%s, want nil", issue167rErrorState(restartErr))
	}
	issue167rAssertReplaced(t, "Stop(old alias) after pending-failed replacement", f.mgr.Stop(oldID), oldID, restarted.ID)
	if spawn, ok := f.kind.spawnCall(2); ok && spawn.State != nil {
		if got := f.kind.stopCountFor(spawn.State); got != 0 {
			t.Errorf("Stop(old alias) called Kind.Stop on replacement handle: calls=%d, want 0", got)
		}
	} else {
		t.Errorf("replacement Spawn call 2 present=%t, want true", ok)
	}
	close(gate)
	select {
	case <-startResult:
	case <-time.After(3 * time.Second):
		t.Error("original failed Start did not return after gate release")
	}
}
