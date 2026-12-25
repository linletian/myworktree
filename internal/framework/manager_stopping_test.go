package framework

// Stopping-status tests (docs/plans/stopping-status/PLAN.md §3):
// Manager.Stop must persist "stopping" while kind.Stop is still in
// flight and converge to "stopped", the setStatus guard must keep
// concurrent watcher writes from resurrecting a stopping record, and
// Restart / startup reconcile must treat stopping as live / stale
// respectively. Where this file's original #176 interim expectations
// (swallowing Kind.Stop errors into stopped, signalling despite a failed
// initial stopping persist, terminal setStatus without intent resolution,
// legacy Restart error text) conflict with issue #167's lifecycle contract
// (PLAN §1.1–§2.3, API.md), the tests below assert #167 semantics while
// keeping #176's coverage of stopping visibility, anti-resurrection guards,
// optimistic-retry guards, zero-Spawn Restart rejection and startup sweep.
// The fake kind below blocks in Stop until the test
// releases it, so the intermediate state is observable deterministically
// instead of racing a SIGTERM that returns immediately.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/store"
)

// stoppingKind is a Kind whose Stop blocks on release and whose
// reported Status the test drives. Every Status call is counted and
// signalled so watcher tests can wait until a poll has actually run
// (a second poll proves the previous tick's setStatus has returned,
// because runLifecycle handles ticks sequentially).
type stoppingKind struct {
	manifest KindInfo

	spawnCount  atomic.Int32
	stopCount   atomic.Int32
	statusCalls atomic.Int64

	spawned      chan struct{}
	stopEntered  chan struct{}
	stopRelease  chan struct{}
	statusCallCh chan struct{}

	mu        sync.Mutex
	status    Status
	statusErr string
	stopErr   error
}

func newStoppingKind(name string) *stoppingKind {
	return &stoppingKind{
		manifest:     KindInfo{Name: name, Label: "Stopping probe kind"},
		status:       StatusRunning,
		spawned:      make(chan struct{}, 4),
		stopEntered:  make(chan struct{}, 4),
		stopRelease:  make(chan struct{}),
		statusCallCh: make(chan struct{}, 128),
	}
}

func (k *stoppingKind) Manifest() KindInfo { return k.manifest }

func (k *stoppingKind) Spawn(ctx context.Context, p SpawnParams) (Handle, *ReadySignal, error) {
	k.spawnCount.Add(1)
	k.spawned <- struct{}{}
	ready := NewReadySignal()
	ready.Close()
	return NewHandle(k.manifest.Name, "inner"), ready, nil
}

func (k *stoppingKind) Stop(h Handle, grace int) error {
	k.stopCount.Add(1)
	k.stopEntered <- struct{}{}
	<-k.stopRelease
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.stopErr
}

func (k *stoppingKind) Status(h Handle) (Status, string) {
	k.statusCalls.Add(1)
	select {
	case k.statusCallCh <- struct{}{}:
	default:
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status, k.statusErr
}

func (k *stoppingKind) report(st Status, errStr string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.status, k.statusErr = st, errStr
}

func (k *stoppingKind) ReadLogs(h Handle, since, max int64) (string, int64, error) {
	return "", since, nil
}

func (k *stoppingKind) KindBlob(h Handle) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (k *stoppingKind) HTTPHint(id string) string                            { return "" }
func (k *stoppingKind) RegisterHTTP(mux *http.ServeMux, id string, h Handle) {}

func (k *stoppingKind) release() { close(k.stopRelease) }

func newStoppingManager(t *testing.T, k *stoppingKind) (*Manager, store.FileStore) {
	t.Helper()
	reg := NewRegistry()
	reg.Register(k)
	mgr, fs := newTestManager(t, reg, t.TempDir())
	// Issue #167 bounded Stop: default stopWaitBound is 1s, shorter than the
	// 2s watcher poll window these tests intentionally span before release.
	// Give the bounded wait a 10s budget matching the helpers' 10s ceilings.
	mgr.stopWaitBound = 10 * time.Second
	return mgr, fs
}

func stoppingStartRunning(t *testing.T, mgr *Manager, name string) store.ManagedInstance {
	t.Helper()
	inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: name, Name: "s1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return waitStoreStatus(t, mgr, inst.ID, StatusRunning.String())
}

func waitChan(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func waitStatusCalls(t *testing.T, k *stoppingKind, want int64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if k.statusCalls.Load() >= want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("statusCalls = %d, want >= %d within 10s", k.statusCalls.Load(), want)
}

// startBlockingStop launches Manager.Stop and waits until kind.Stop has
// been entered, which proves the "stopping" write already completed
// (Stop writes it before calling the kind). Returns a done channel
// carrying Stop's return value.
func startBlockingStop(t *testing.T, mgr *Manager, k *stoppingKind, id string) chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- mgr.Stop(id) }()
	waitChan(t, k.stopEntered, "kind.Stop entry")
	return done
}

func waitStopDone(t *testing.T, done chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Stop returned error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return within 10s after release")
	}
}

func assertStoppedFinal(t *testing.T, mgr *Manager, k *stoppingKind, inst store.ManagedInstance, wantStops ...int32) {
	wantCount := int32(1)
	if len(wantStops) > 0 {
		wantCount = wantStops[0]
	}
	t.Helper()
	got := waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())
	if got.StoppedAt == "" {
		t.Errorf("stopped record has no stopped_at")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && hasRunningHandle(mgr, inst.ID) {
		time.Sleep(5 * time.Millisecond)
	}
	if hasRunningHandle(mgr, inst.ID) {
		t.Errorf("running handle still present after Stop")
	}
	if n := k.stopCount.Load(); n != wantCount {
		t.Errorf("kind.Stop called %d times, want %d", n, wantCount)
	}
	if n := k.spawnCount.Load(); n != 1 {
		t.Errorf("kind.Spawn called %d times, want exactly 1", n)
	}
}

// 1. A blocked kind.Stop exposes the persisted "stopping" state.
func TestStoppingBlockedStopExposesPersistedStopping(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-blocked")
	mgr, _ := newStoppingManager(t, k)
	inst := stoppingStartRunning(t, mgr, k.manifest.Name)

	done := startBlockingStop(t, mgr, k, inst.ID)

	got, err := mgr.Get(inst.ID)
	if err != nil {
		t.Fatalf("Get during Stop: %v", err)
	}
	if got.Status != StatusStopping.String() {
		t.Fatalf("status during blocked Stop = %q, want stopping", got.Status)
	}
	if got.StoppedAt != "" {
		t.Errorf("stopping record already has stopped_at %q", got.StoppedAt)
	}
	if !hasRunningHandle(mgr, inst.ID) {
		t.Fatal("running handle dropped while kind.Stop still blocked")
	}

	k.release()
	waitStopDone(t, done)
	assertStoppedFinal(t, mgr, k, inst)
}

// 2. All three ending paths converge to "stopped".
func TestStoppingStopEndingPathsConvergeToStopped(t *testing.T) {
	t.Run("NormalRelease", func(t *testing.T) {
		t.Parallel()
		k := newStoppingKind("fake-stopping-normal")
		mgr, _ := newStoppingManager(t, k)
		inst := stoppingStartRunning(t, mgr, k.manifest.Name)
		done := startBlockingStop(t, mgr, k, inst.ID)
		waitStoreStatus(t, mgr, inst.ID, StatusStopping.String())
		k.release()
		waitStopDone(t, done)
		assertStoppedFinal(t, mgr, k, inst)
	})

	// Issue #167 PLAN §2.3 / API.md: a Kind.Stop error is returned to the
	// caller and keeps stopping + stop_attempt_failed for explicit Retry
	// rather than being swallowed into a false "stopped" write.
	t.Run("KindStopErrorPropagatesAndRetrySucceeds", func(t *testing.T) {
		t.Parallel()
		k := newStoppingKind("fake-stopping-stoperr")
		k.mu.Lock()
		k.stopErr = errors.New("kind stop boom")
		k.mu.Unlock()
		mgr, _ := newStoppingManager(t, k)
		inst := stoppingStartRunning(t, mgr, k.manifest.Name)
		done := startBlockingStop(t, mgr, k, inst.ID)
		waitStoreStatus(t, mgr, inst.ID, StatusStopping.String())
		k.release()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("Stop returned nil after Kind.Stop failed; want propagated error")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("first Stop did not return after Kind.Stop failed")
		}
		got, gerr := mgr.Get(inst.ID)
		if gerr != nil || got.Status != StatusStopping.String() || !got.StopAttemptFailed {
			t.Fatalf("after failed attempt status=%q flag=%v err=%v, want stopping/true", got.Status, got.StopAttemptFailed, gerr)
		}
		if !hasRunningHandle(mgr, inst.ID) {
			t.Fatal("handle dropped after failed attempt; must be kept for retry")
		}
		// Clear driver error and run an explicit user Retry.
		k.mu.Lock()
		k.stopErr = nil
		k.mu.Unlock()
		if err := mgr.Stop(inst.ID); err != nil {
			t.Fatalf("explicit retry Stop returned error: %v", err)
		}
		assertStoppedFinal(t, mgr, k, inst, 2)
	})

	// Issue #167 PLAN §1.1 rule 3: process exit while stopping resolves by
	// persisted termination_intent and never exposes an intermediate exited.
	t.Run("EarlyExitDuringStopResolvesByIntent", func(t *testing.T) {
		t.Parallel()
		k := newStoppingKind("fake-stopping-earlyexit")
		mgr, _ := newStoppingManager(t, k)
		inst := stoppingStartRunning(t, mgr, k.manifest.Name)
		done := startBlockingStop(t, mgr, k, inst.ID)
		waitStoreStatus(t, mgr, inst.ID, StatusStopping.String())

		k.report(StatusExited, "")
		// Intent user_stop resolves the exit directly to stopped (not exited).
		waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())

		k.release()
		waitStopDone(t, done)
		assertStoppedFinal(t, mgr, k, inst)
	})
}

// 3. Stop with no running handle is a no-op for terminal records.
func TestStoppingStopWithoutHandleIsNoOp(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-nohandle")
	mgr, fs := newStoppingManager(t, k)
	dir := t.TempDir()
	records := []store.ManagedInstance{
		{ID: "term-stopped", WorktreeID: "wt1", Kind: k.manifest.Name, Name: "s",
			Status: StatusStopped.String(), StoppedAt: "2020-01-02T00:00:00Z", CreatedAt: "2020-01-01T00:00:00Z"},
		{ID: "term-failed", WorktreeID: "wt1", Kind: k.manifest.Name, Name: "f",
			Status: StatusFailed.String(), LastError: "boom", CreatedAt: "2020-01-01T00:00:00Z"},
		{ID: "term-exited", WorktreeID: "wt1", Kind: k.manifest.Name, Name: "e",
			Status: StatusExited.String(), ExitCode: 3, CreatedAt: "2020-01-01T00:00:00Z"},
	}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: records, Version: 7,
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	for _, r := range records {
		if err := mgr.Stop(r.ID); err != nil {
			t.Fatalf("Stop(%s): %v", r.ID, err)
		}
	}
	st, err := fs.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if st.Version != 7 {
		t.Errorf("state version = %d, want unchanged 7 (no stopping/stopped write)", st.Version)
	}
	if !reflect.DeepEqual(st.Instances, records) {
		t.Errorf("records changed by handle-less Stop:\n got %+v\nwant %+v", st.Instances, records)
	}
	if n := k.stopCount.Load(); n != 0 {
		t.Errorf("kind.Stop called %d times, want 0", n)
	}
}

// failStoppingStore rejects only saves carrying a "stopping" record,
// simulating a transient stopping-write failure.
type failStoppingStore struct {
	inner InstanceStore
	fail  atomic.Bool
}

func (s *failStoppingStore) Load() (store.State, error) { return s.inner.Load() }

func (s *failStoppingStore) SaveWithVersion(st store.State, expected int64) error {
	if s.fail.Load() {
		for _, inst := range st.Instances {
			if inst.Status == StatusStopping.String() {
				return errors.New("injected stopping save failure")
			}
		}
	}
	return s.inner.SaveWithVersion(st, expected)
}

// 4. Issue #167 PLAN §1.2 / §2.3: if the initial stopping persist fails, NO
// process signal is sent and the failed owner is released; after storage
// recovers a subsequent Stop submits a fresh first attempt and converges.
func TestStoppingWriteFailurePreventsSignalAndAllowsResubmit(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-writefail")
	mgr, fs := newStoppingManager(t, k)
	wrapper := &failStoppingStore{inner: fs}
	wrapper.fail.Store(true)
	mgr.Store = wrapper
	inst := stoppingStartRunning(t, mgr, k.manifest.Name)

	err := mgr.Stop(inst.ID)
	if err == nil {
		t.Fatal("Stop returned nil while initial stopping persist failed")
	}
	if n := k.stopCount.Load(); n != 0 {
		t.Fatalf("Kind.Stop called %d times despite failed stopping persist, want 0 signals", n)
	}
	if got, _ := mgr.Get(inst.ID); got.Status != StatusRunning.String() {
		t.Fatalf("status after rejected stopping persist = %q, want unchanged running", got.Status)
	}

	// Restore store via atomic failure switch (never reassign mgr.Store while
	// watcher/retry goroutines may read it): fresh Stop now succeeds.
	wrapper.fail.Store(false)
	done := startBlockingStop(t, mgr, k, inst.ID)
	k.release()
	waitStopDone(t, done)
	assertStoppedFinal(t, mgr, k, inst)
}

// failStoppedStore rejects saves carrying a "stopped" record,
// simulating a transient final stopped-write failure. When targetID
// is set only that instance's "stopped" saves are rejected; an empty
// targetID rejects any "stopped" record. starting/running/stopping
// saves always pass through.
type failStoppedStore struct {
	inner    InstanceStore
	targetID string
	fail     atomic.Bool
}

func (s *failStoppedStore) Load() (store.State, error) { return s.inner.Load() }

func (s *failStoppedStore) SaveWithVersion(st store.State, expected int64) error {
	if s.fail.Load() {
		for _, inst := range st.Instances {
			if inst.Status == StatusStopped.String() && (s.targetID == "" || inst.ID == s.targetID) {
				return errors.New("injected stopped save failure")
			}
		}
	}
	return s.inner.SaveWithVersion(st, expected)
}

// 4b. Issue #167 §1.1 rule 6 / §2.3: a failed final terminal persist is
// returned as an error and leaves stopping (with visible flag/retry state and
// the stopOperation owner retained); once storage is writable again the
// unique persistence-retry owner lands stopped and cleans registries. A
// non-target instance is unaffected by the target-scoped write failure.
func TestStoppingFailedFinalWriteRetriesToStopped(t *testing.T) {
	t.Parallel()
	kTarget := newStoppingKind("fake-stopping-stoppedwritefail-target")
	kOther := newStoppingKind("fake-stopping-stoppedwritefail-other")
	reg := NewRegistry()
	reg.Register(kTarget)
	reg.Register(kOther)
	mgr, fs := newTestManager(t, reg, t.TempDir())
	wrapper := &failStoppedStore{inner: fs}
	mgr.Store = wrapper // installed before Start; fail flag starts false
	target := stoppingStartRunning(t, mgr, kTarget.manifest.Name)
	other := stoppingStartRunning(t, mgr, kOther.manifest.Name)
	wrapper.targetID = target.ID // only target's "stopped" saves fail once armed
	wrapper.fail.Store(true)

	done := startBlockingStop(t, mgr, kTarget, target.ID)
	kTarget.release()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Stop returned nil despite failed final stopped write")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("target Stop did not return after failed final write")
	}
	got, err := mgr.Get(target.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != StatusStopping.String() || !got.StopAttemptFailed {
		t.Errorf("status after failed final write = %q flag=%v, want stopping/true", got.Status, got.StopAttemptFailed)
	}

	// Non-target instance's "stopped" save passes through: converges normally.
	done2 := startBlockingStop(t, mgr, kOther, other.ID)
	kOther.release()
	waitStopDone(t, done2)
	assertStoppedFinal(t, mgr, kOther, other)

	// Restore writable store: background persistence-retry owner (or retry)
	// lands stopped and cleans both m.stops and m.running without new Spawn.
	wrapper.fail.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		row, gerr := mgr.Get(target.ID)
		if gerr == nil && row.Status == StatusStopped.String() && !hasRunningHandle(mgr, target.ID) && mgr.lookupStop(target.ID) == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ = mgr.Get(target.ID)
	if got.Status != StatusStopped.String() || hasRunningHandle(mgr, target.ID) || mgr.lookupStop(target.ID) != nil {
		t.Errorf("after store recovery target status=%q running=%v sop=%v, want stopped and cleaned",
			got.Status, hasRunningHandle(mgr, target.ID), mgr.lookupStop(target.ID) != nil)
	}
}

// seedStoppingRecord writes a single stopping record directly to fs.
func seedStoppingRecord(t *testing.T, fs store.FileStore, id, lastErr string) {
	t.Helper()
	dir := t.TempDir()
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{
			{ID: id, WorktreeID: "wt1", Kind: "fake-stopping-guard", Name: "g",
				Status: StatusStopping.String(), TerminationIntent: string(TerminationIntentUserStop), LastError: lastErr, CreatedAt: "2020-01-01T00:00:00Z"},
		},
		Version: 3,
	}); err != nil {
		t.Fatalf("seed stopping record: %v", err)
	}
}

// 5. setStatus guard: non-terminal writes rejected from stopping,
// terminal writes still land, and the guard re-checks on retry.
func TestStoppingSetStatusGuard(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-guard")
	mgr, fs := newStoppingManager(t, k)

	for _, target := range []string{StatusStarting.String(), StatusRunning.String(), StatusUnhealthy.String()} {
		seedStoppingRecord(t, fs, "guard-1", "sentinel-reason")
		if err := mgr.setStatus("guard-1", target, "should-not-persist"); err == nil {
			t.Fatalf("setStatus(stopping -> %s) returned nil, want rejection", target)
		}
		got, err := mgr.Get("guard-1")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Status != StatusStopping.String() {
			t.Errorf("after rejected %s write: status = %q, want stopping", target, got.Status)
		}
		if got.LastError != "sentinel-reason" {
			t.Errorf("after rejected %s write: last_error = %q, want sentinel preserved", target, got.LastError)
		}
		st, _ := fs.Load()
		if st.Version != 3 {
			t.Errorf("after rejected %s write: version = %d, want unchanged 3", target, st.Version)
		}
	}
	// Issue #167: while stopping, terminal writes resolve by persisted
	// termination_intent (user_stop -> stopped, failure_teardown -> failed).
	for _, tc := range []struct {
		id     string
		intent TerminationIntent
		want   string
	}{
		{"guard-term-user", TerminationIntentUserStop, StatusStopped.String()},
		{"guard-term-fail", TerminationIntentFailureTeardown, StatusFailed.String()},
	} {
		seedStoppingRecord(t, fs, tc.id, "sentinel-reason")
		// Give the record the specific intent under test.
		st0, _ := fs.Load()
		for i := range st0.Instances {
			if st0.Instances[i].ID == tc.id {
				st0.Instances[i].TerminationIntent = string(tc.intent)
			}
		}
		if err := fs.Save(st0); err != nil {
			t.Fatalf("seed intent: %v", err)
		}
		if err := mgr.setStatus(tc.id, StatusExited.String(), "terminal reason"); err != nil {
			t.Fatalf("setStatus(stopping terminal write, intent %s): %v", tc.intent, err)
		}
		got, err := mgr.Get(tc.id)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Status != tc.want {
			t.Errorf("terminal write with intent %s: status = %q, want %s", tc.intent, got.Status, tc.want)
		}
		if got.StoppedAt == "" {
			t.Errorf("terminal write to %s left stopped_at empty", tc.want)
		}
	}
}

type conflictOnceStore struct {
	inner    InstanceStore
	targetID string
	loads    atomic.Int32
	saves    atomic.Int32
}

func (s *conflictOnceStore) Load() (store.State, error) {
	n := s.loads.Add(1)
	st, err := s.inner.Load()
	if err != nil {
		return st, err
	}
	if n == 2 {
		// The concurrent writer landed "stopping" between our first
		// Load and the retry's Load.
		for i := range st.Instances {
			if st.Instances[i].ID == s.targetID {
				st.Instances[i].Status = StatusStopping.String()
				st.Instances[i].LastError = "concurrent stopping"
			}
		}
	}
	return st, err
}

func (s *conflictOnceStore) SaveWithVersion(st store.State, expected int64) error {
	if s.saves.Add(1) == 1 {
		return store.ErrVersionConflict
	}
	return s.inner.SaveWithVersion(st, expected)
}

func TestStoppingGuardAppliesOnOptimisticRetry(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-retry")
	mgr, fs := newStoppingManager(t, k)
	dir := t.TempDir()
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{
			{ID: "retry-1", WorktreeID: "wt1", Kind: k.manifest.Name, Name: "r",
				Status: StatusRunning.String(), LastError: "original", CreatedAt: "2020-01-01T00:00:00Z"},
		},
		Version: 1,
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	wrapper := &conflictOnceStore{inner: fs, targetID: "retry-1"}
	mgr.Store = wrapper

	if err := mgr.setStatus("retry-1", StatusRunning.String(), "should-not-persist"); err == nil {
		t.Fatal("setStatus(running) after retry onto stopping returned nil, want rejection")
	}
	if n := wrapper.saves.Load(); n != 1 {
		t.Errorf("saves = %d, want 1 (retry must reject before saving)", n)
	}
	st, err := fs.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(st.Instances) != 1 || st.Instances[0].Status != StatusRunning.String() || st.Instances[0].LastError != "original" {
		t.Errorf("persisted record mutated by rejected retry: %+v", st.Instances)
	}
}

// 6. Watcher non-terminal writes during stopping are intercepted.
func TestStoppingWatcherHealWriteIsIntercepted(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-heal")
	mgr, _ := newStoppingManager(t, k)
	inst := stoppingStartRunning(t, mgr, k.manifest.Name)

	// Degrade first so the next poll would be a heal (Unhealthy->Running).
	k.report(StatusUnhealthy, "probe down")
	waitStoreStatus(t, mgr, inst.ID, StatusUnhealthy.String())

	done := startBlockingStop(t, mgr, k, inst.ID)
	waitStoreStatus(t, mgr, inst.ID, StatusStopping.String())

	baseline := k.statusCalls.Load()
	k.report(StatusRunning, "")
	// Two further polls prove the heal tick's setStatus has returned.
	waitStatusCalls(t, k, baseline+2)
	got, err := mgr.Get(inst.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != StatusStopping.String() {
		t.Fatalf("watcher heal resurrected record: status = %q, want stopping", got.Status)
	}

	k.release()
	waitStopDone(t, done)
	assertStoppedFinal(t, mgr, k, inst)
}

func TestStoppingWatcherUnhealthyWriteIsIntercepted(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-watchunhealthy")
	mgr, _ := newStoppingManager(t, k)
	inst := stoppingStartRunning(t, mgr, k.manifest.Name)

	done := startBlockingStop(t, mgr, k, inst.ID)
	waitStoreStatus(t, mgr, inst.ID, StatusStopping.String())

	baseline := k.statusCalls.Load()
	k.report(StatusUnhealthy, "probe down during stop")
	waitStatusCalls(t, k, baseline+2)
	got, err := mgr.Get(inst.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status != StatusStopping.String() {
		t.Fatalf("watcher unhealthy write during stop: status = %q, want stopping", got.Status)
	}
	if strings.Contains(got.LastError, "probe down during stop") {
		t.Errorf("rejected unhealthy write leaked its reason: last_error=%q", got.LastError)
	}

	k.release()
	waitStopDone(t, done)
	assertStoppedFinal(t, mgr, k, inst)
}

// 7. Restart on a stopping instance spawns nothing.
func TestStoppingRestartRejectedWithZeroSpawn(t *testing.T) {
	t.Parallel()
	k := newStoppingKind("fake-stopping-restart")
	mgr, _ := newStoppingManager(t, k)
	inst := stoppingStartRunning(t, mgr, k.manifest.Name)
	if n := k.spawnCount.Load(); n != 1 {
		t.Fatalf("setup: spawnCount = %d, want 1", n)
	}

	done := startBlockingStop(t, mgr, k, inst.ID)
	waitStoreStatus(t, mgr, inst.ID, StatusStopping.String())

	if _, err := mgr.Restart(inst.ID); err == nil {
		t.Fatal("Restart(stopping) returned nil, want rejection")
	} else {
		var inv *InvalidInstanceStateError
		if !errors.As(err, &inv) || inv.Status != StatusStopping.String() {
			t.Fatalf("Restart(stopping): err = %T %v, want InvalidInstanceStateError with status stopping", err, err)
		}
	}
	if n := k.spawnCount.Load(); n != 1 {
		t.Errorf("Restart spawned: spawnCount = %d, want still 1", n)
	}
	got, err := mgr.Get(inst.ID)
	if err != nil {
		t.Fatalf("old record deleted by rejected Restart: %v", err)
	}
	if got.Status != StatusStopping.String() {
		t.Errorf("old record status = %q, want stopping", got.Status)
	}

	k.release()
	waitStopDone(t, done)
	waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())
}

// stoppingSurvivorKind adds a counted Reattach so reconcile tests can
// prove stopping never reaches the re-attach branch.
type stoppingSurvivorKind struct {
	*stoppingKind
	reattachCount atomic.Int32
}

func (k *stoppingSurvivorKind) Reattach(ctx context.Context, instanceID string) (Handle, *ReadySignal, error) {
	k.reattachCount.Add(1)
	ready := NewReadySignal()
	ready.Close()
	return NewHandle(k.manifest.Name, "reattached"), ready, nil
}

// 8. Startup reconcile converges stale stopping without Reattach.
func TestStoppingReconcileMarksStaleStoppingStopped(t *testing.T) {
	t.Parallel()
	plain := newStoppingKind("fake-stopping-reconcile-plain")
	surv := &stoppingSurvivorKind{stoppingKind: newStoppingKind("fake-stopping-reconcile-surv")}
	reg := NewRegistry()
	reg.Register(plain)
	reg.Register(surv)

	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	const keptStoppedAt = "2020-01-02T00:00:00Z"
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{
			{ID: "stale-stop-empty", WorktreeID: "wt1", Kind: plain.manifest.Name, Name: "a",
				Status: StatusStopping.String(), CreatedAt: "2020-01-01T00:00:00Z"},
			{ID: "stale-stop-kept", WorktreeID: "wt1", Kind: surv.manifest.Name, Name: "b",
				Status: StatusStopping.String(), StoppedAt: keptStoppedAt, CreatedAt: "2020-01-01T00:00:00Z"},
			{ID: "decoy-stopped", WorktreeID: "wt1", Kind: plain.manifest.Name, Name: "c",
				Status: StatusStopped.String(), StoppedAt: keptStoppedAt, CreatedAt: "2020-01-01T00:00:00Z"},
		},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}

	mgr := NewManager(reg, fs, nil)
	mgr.DataDir = dir
	changed, err := mgr.ReconcileRunningOnStartup()
	if err != nil {
		t.Fatalf("ReconcileRunningOnStartup: %v", err)
	}
	if changed != 2 {
		t.Fatalf("reconcile changed %d, want 2 (both stopping records)", changed)
	}
	if n := surv.reattachCount.Load(); n != 0 {
		t.Errorf("Reattach called %d times for stopping records, want 0", n)
	}

	st, err := fs.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	byID := map[string]store.ManagedInstance{}
	for _, inst := range st.Instances {
		byID[inst.ID] = inst
	}
	if got := byID["stale-stop-empty"]; got.Status != StatusStopped.String() || got.StoppedAt == "" {
		t.Errorf("stale-stop-empty = %+v, want stopped with filled stopped_at", got)
	}
	if got := byID["stale-stop-kept"]; got.Status != StatusStopped.String() || got.StoppedAt != keptStoppedAt {
		t.Errorf("stale-stop-kept = %+v, want stopped with preserved stopped_at %s", got, keptStoppedAt)
	}
	if got := byID["decoy-stopped"]; got.Status != StatusStopped.String() || got.StoppedAt != keptStoppedAt {
		t.Errorf("decoy rewritten: %+v", got)
	}
	for _, id := range []string{"stale-stop-empty", "stale-stop-kept"} {
		if hasRunningHandle(mgr, id) {
			t.Errorf("reconcile registered a running handle for %s", id)
		}
	}
}
