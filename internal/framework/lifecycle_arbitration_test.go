package framework

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/store"
)

// arbFakeKind is a PublisherBinder-capable fake with a blocked ready
// signal, countable Stop calls and a settable Status.
type arbFakeKind struct {
	manifest  KindInfo
	status    atomic.Value // Status
	stopCalls atomic.Int32

	mu        sync.Mutex
	publisher Publisher
	ready     *ReadySignal
	gate      chan struct{} // if set, SetPublishers blocks until closed
	entered   chan struct{} // signalled once per SetPublishers entry
}

func newArbFakeKind(name string) *arbFakeKind {
	k := &arbFakeKind{manifest: KindInfo{Name: name, Label: name, Interactive: true}}
	k.status.Store(StatusRunning)
	return k
}

func (k *arbFakeKind) Manifest() KindInfo { return k.manifest }

func (k *arbFakeKind) Spawn(ctx context.Context, p SpawnParams) (Handle, *ReadySignal, error) {
	k.ready = NewReadySignal()
	return NewHandle(k.manifest.Name, "arb-inner"), k.ready, nil
}

func (k *arbFakeKind) closeReady() {
	if k.ready != nil {
		k.ready.Close()
	}
}

func (k *arbFakeKind) Stop(h Handle, grace int) error {
	k.stopCalls.Add(1)
	return nil
}

func (k *arbFakeKind) Status(h Handle) (Status, string) {
	return k.status.Load().(Status), ""
}

func (k *arbFakeKind) ReadLogs(h Handle, since int64, maxBytes int64) (string, int64, error) {
	return "", since, nil
}

func (k *arbFakeKind) KindBlob(h Handle) (json.RawMessage, error)           { return json.RawMessage(`{}`), nil }
func (k *arbFakeKind) HTTPHint(id string) string                            { return "" }
func (k *arbFakeKind) RegisterHTTP(mux *http.ServeMux, id string, h Handle) {}

func (k *arbFakeKind) SetPublishers(handle Handle, p Publisher) {
	k.mu.Lock()
	k.publisher = p
	gate := k.gate
	k.mu.Unlock()
	if k.entered != nil {
		select {
		case k.entered <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
}

func (k *arbFakeKind) pub() Publisher {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.publisher
}

func (k *arbFakeKind) setStatus(s Status) { k.status.Store(s) }

func waitStatus(t *testing.T, mgr *Manager, id, want string, budget time.Duration) store.ManagedInstance {
	t.Helper()
	deadline := time.Now().Add(budget)
	for time.Now().Before(deadline) {
		got, err := mgr.Get(id)
		if err == nil && got.Status == want {
			return got
		}
		time.Sleep(100 * time.Millisecond)
	}
	got, _ := mgr.Get(id)
	t.Fatalf("status=%q, want %q (budget %s)", got.Status, want, budget)
	return got
}

// R1-01: rejected Delete must not drop the generation; publisher
// writes still succeed and Stop really calls Kind.Stop once.
func TestLifecycleDeleteRejectedKeepsGeneration(t *testing.T) {
	k := newArbFakeKind("arb-delete")
	reg := NewRegistry()
	reg.Register(k)
	mgr, _ := newTestManager(t, reg, t.TempDir())
	inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: k.manifest.Name})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := mgr.Delete(inst.ID); err == nil || !strings.Contains(err.Error(), "running") {
		t.Fatalf("Delete of live instance err=%v, want running rejection", err)
	}
	if err := k.pub().SetPID(4242); err != nil {
		t.Fatalf("publisher SetPID after rejected Delete: %v", err)
	}
	if got, _ := mgr.Get(inst.ID); got.PID != 4242 {
		t.Fatalf("PID=%d after rejected Delete, want 4242", got.PID)
	}
	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := k.stopCalls.Load(); got != 1 {
		t.Fatalf("Kind.Stop calls=%d, want 1", got)
	}
	waitStatus(t, mgr, inst.ID, StatusStopped.String(), 2*time.Second)
}

// R1-02: terminal fact arbitrated before handle registration still
// ends the watcher via the post-registration re-check.
func TestLifecyclePreRegisterTerminalFactEndsWatcher(t *testing.T) {
	k := newArbFakeKind("arb-prereg")
	k.gate = make(chan struct{})
	k.entered = make(chan struct{}, 1)
	reg := NewRegistry()
	reg.Register(k)
	mgr, _ := newTestManager(t, reg, t.TempDir())
	type startResult struct {
		inst store.ManagedInstance
		err  error
	}
	resCh := make(chan startResult, 1)
	go func() {
		inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: k.manifest.Name})
		resCh <- startResult{inst, err}
	}()
	select {
	case <-k.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("SetPublishers not entered")
	}
	// Handle ownership is registered before SetPublishers returns;
	// capture the ri from the committed record, then submit the
	// exit fact while gated.
	items, lerr := mgr.List()
	if lerr != nil || len(items) != 1 {
		t.Fatalf("committed instances=%d err=%v, want 1", len(items), lerr)
	}
	ri, ok := issue167RunningHandle(mgr, items[0].ID)
	if !ok {
		t.Fatal("running handle not registered before SetPublishers return")
	}
	if err := k.pub().MarkExited(7); err != nil {
		t.Fatalf("pre-register MarkExited: %v", err)
	}
	close(k.gate)
	res := <-resCh
	if res.err != nil {
		t.Fatalf("Start: %v", res.err)
	}
	done := make(chan struct{})
	go func() { ri.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not end on pre-registration terminal fact")
	}
	got, _ := mgr.Get(res.inst.ID)
	if got.Status != StatusExited.String() || got.ExitCode != 7 {
		t.Fatalf("record=%q/%d, want exited/7", got.Status, got.ExitCode)
	}
	// D-R9: the terminal fact deregisters the handle by generation.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := issue167RunningHandle(mgr, res.inst.ID); !ok {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := issue167RunningHandle(mgr, res.inst.ID); ok {
		t.Fatal("running handle leaked after pre-registration terminal fact")
	}
}

// R1-03: ready timeout uses the watcher's captured generation; a
// stale watcher timer must not commit against a newer generation.
func TestLifecycleReadyTimeoutUsesCapturedGeneration(t *testing.T) {
	k := newArbFakeKind("arb-timeout")
	reg := NewRegistry()
	reg.Register(k)
	mgr, _ := newTestManager(t, reg, t.TempDir())
	timerCh := make(chan time.Time, 1)
	mgr.readyTimerAfter = func(d time.Duration) <-chan time.Time { return timerCh }
	inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: k.manifest.Name})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	ri, ok := issue167RunningHandle(mgr, inst.ID)
	if !ok {
		t.Fatal("running handle not registered")
	}
	mgr.newGeneration(inst.ID) // advance: ri.generation is now stale
	timerCh <- time.Now()
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if got, _ := mgr.Get(inst.ID); got.Status != StatusStarting.String() {
			t.Fatalf("stale timeout committed status=%q, want starting", got.Status)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Watcher must have exited without touching the record.
	done := make(chan struct{})
	go func() { ri.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stale watcher did not exit after timer fire")
	}
	if got, _ := mgr.Get(inst.ID); got.Status != StatusStarting.String() {
		t.Fatalf("record=%q after stale timeout, want starting", got.Status)
	}
}

// R1-05: ResolveExitTarget live states accept only empty intent.
func TestLifecycleResolveExitTargetRejectsAnyNonEmptyIntent(t *testing.T) {
	for _, s := range []Status{StatusStarting, StatusRunning, StatusUnhealthy} {
		if got, err := ResolveExitTarget(s, ""); err != nil || got != StatusExited {
			t.Errorf("ResolveExitTarget(%v,\"\") = %v,%v want exited,nil", s, got, err)
		}
		if _, err := ResolveExitTarget(s, "bogus"); err == nil {
			t.Errorf("ResolveExitTarget(%v,\"bogus\") expected error", s)
		}
		if _, err := ResolveExitTarget(s, TerminationIntentUserStop); err == nil {
			t.Errorf("ResolveExitTarget(%v,user_stop) expected error", s)
		}
	}
}

// F4(1): stale generation write on a non-terminal record errors and
// commits nothing.
func TestLifecycleArbitrateStaleGenerationNoCommit(t *testing.T) {
	k := newArbFakeKind("arb-stale")
	reg := NewRegistry()
	reg.Register(k)
	mgr, fs := newTestManager(t, reg, t.TempDir())
	inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: k.manifest.Name})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	before, _ := fs.Load()
	mgr.newGeneration(inst.ID) // ri generation is stale now
	err = mgr.setStatusGen(inst.ID, mgr.currentGeneration(inst.ID)-1, StatusRunning, "")
	// currentGeneration was advanced by one; the previous value is stale.
	if !errors.Is(err, ErrStaleLifecycleGeneration) {
		t.Fatalf("stale arbitrate err=%v, want ErrStaleLifecycleGeneration", err)
	}
	after, _ := fs.Load()
	if after.Version != before.Version {
		t.Fatalf("stale write bumped version %d→%d", before.Version, after.Version)
	}
	if got, _ := mgr.Get(inst.ID); got.Status != StatusStarting.String() {
		t.Fatalf("status=%q after stale write, want starting", got.Status)
	}
}

// F4(2): from stopping, the persisted intent — not the requested
// target — decides the final status.
func TestLifecycleArbitrateStoppingIntentDecidesFinalStatus(t *testing.T) {
	cases := []struct {
		intent string
		pass   Status
		want   Status
	}{
		{string(TerminationIntentUserStop), StatusFailed, StatusStopped},
		{string(TerminationIntentStartCancel), StatusFailed, StatusStopped},
		{string(TerminationIntentFailureTeardown), StatusStopped, StatusFailed},
	}
	for _, c := range cases {
		_, fs := newTestManager(t, NewRegistry(), t.TempDir())
		mgr := NewManager(NewRegistry(), fs, nil)
		if err := fs.Save(store.State{
			Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: "/tmp/wt"}},
			Instances: []store.ManagedInstance{{
				ID: "s1", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
				TerminationIntent: c.intent, CreatedAt: "2026-01-01T00:00:00Z",
			}},
		}); err != nil {
			t.Fatalf("seed %s: %v", c.intent, err)
		}
		if err := mgr.arbitrateStatus("s1", 0, c.pass, ""); err != nil {
			t.Fatalf("arbitrate stopping %s: %v", c.intent, err)
		}
		got, _ := mgr.Get("s1")
		if got.Status != c.want.String() {
			t.Errorf("intent %s passing %v → %q, want %s", c.intent, c.pass, got.Status, c.want)
		}
		if got.TerminationIntent != c.intent {
			t.Errorf("intent %s not retained: %q", c.intent, got.TerminationIntent)
		}
	}
	for _, bad := range []string{"", "bogus"} {
		_, fs := newTestManager(t, NewRegistry(), t.TempDir())
		mgr := NewManager(NewRegistry(), fs, nil)
		if err := fs.Save(store.State{
			Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: "/tmp/wt"}},
			Instances: []store.ManagedInstance{{
				ID: "s1", WorktreeID: "wt1", Kind: "pty", Status: StatusStopping.String(),
				TerminationIntent: bad, CreatedAt: "2026-01-01T00:00:00Z",
			}},
		}); err != nil {
			t.Fatalf("seed %q: %v", bad, err)
		}
		if err := mgr.arbitrateStatus("s1", 0, StatusStopped, ""); err == nil {
			t.Errorf("stopping with intent %q expected arbitration error", bad)
		}
		if got, _ := mgr.Get("s1"); got.Status != StatusStopping.String() {
			t.Errorf("intent %q: status=%q, want stopping unchanged", bad, got.Status)
		}
	}
}

// gatedSurvivorKind blocks in Reattach until released.
type gatedSurvivorKind struct {
	manifest KindInfo
	entered  chan struct{}
	release  chan struct{}
}

func (k *gatedSurvivorKind) Manifest() KindInfo { return k.manifest }
func (k *gatedSurvivorKind) Spawn(ctx context.Context, p SpawnParams) (Handle, *ReadySignal, error) {
	return NewHandle(k.manifest.Name, "inner"), NewReadySignal(), nil
}
func (k *gatedSurvivorKind) Stop(h Handle, grace int) error { return nil }
func (k *gatedSurvivorKind) Status(h Handle) (Status, string) {
	return StatusRunning, ""
}
func (k *gatedSurvivorKind) ReadLogs(h Handle, since int64, maxBytes int64) (string, int64, error) {
	return "", since, nil
}
func (k *gatedSurvivorKind) KindBlob(h Handle) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (k *gatedSurvivorKind) HTTPHint(id string) string                            { return "" }
func (k *gatedSurvivorKind) RegisterHTTP(mux *http.ServeMux, id string, h Handle) {}
func (k *gatedSurvivorKind) Reattach(ctx context.Context, instanceID string) (Handle, *ReadySignal, error) {
	select {
	case k.entered <- struct{}{}:
	default:
	}
	<-k.release
	ready := NewReadySignal()
	ready.Close()
	return NewHandle(k.manifest.Name, "reattached"), ready, nil
}

// R1-04: a blocked Reattach must not hold locks that stall short
// operations; reconcile still registers the survivor.
func TestLifecycleReconcileReattachDoesNotHoldLocks(t *testing.T) {
	k := &gatedSurvivorKind{
		manifest: KindInfo{Name: "gated-survivor", Label: "Gated", Interactive: true},
		entered:  make(chan struct{}, 1),
		release:  make(chan struct{}),
	}
	reg := NewRegistry()
	reg.Register(k)
	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{{
			ID: "surv-1", WorktreeID: "wt1", Kind: k.manifest.Name, Name: "s",
			Status: StatusRunning.String(), CreatedAt: "2026-01-01T00:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	mgr := NewManager(reg, fs, nil)
	type res struct {
		n   int
		err error
	}
	done := make(chan res, 1)
	go func() { n, err := mgr.ReconcileRunningOnStartup(); done <- res{n, err} }()
	select {
	case <-k.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("Reattach not entered")
	}
	// stateMu-guarded short op must progress while Reattach is blocked.
	prog := make(chan int64, 1)
	go func() { prog <- mgr.BufferCapBytesFor("surv-1") }()
	select {
	case <-prog:
	case <-time.After(2 * time.Second):
		t.Fatal("BufferCapBytesFor blocked during Reattach: lock held")
	}
	close(k.release)
	select {
	case r := <-done:
		if r.err != nil || r.n != 0 {
			t.Fatalf("reconcile n=%d err=%v, want 0/nil (survivor kept)", r.n, r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reconcile did not finish after release")
	}
	if got, _ := mgr.Get("surv-1"); got.Status != StatusRunning.String() {
		t.Fatalf("survivor status=%q, want running", got.Status)
	}
	if _, ok := issue167RunningHandle(mgr, "surv-1"); !ok {
		t.Fatal("survivor handle not registered")
	}
	// Stop the reattached survivor before returning: Stop joins the
	// lifecycle watcher (wg.Wait), so the goroutine no longer touches
	// t.TempDir() when cleanup removes it.
	if err := mgr.Stop("surv-1"); err != nil {
		t.Fatalf("Stop reattached survivor: %v", err)
	}
	if got, _ := mgr.Get("surv-1"); got.Status != StatusStopped.String() {
		t.Fatalf("survivor status after Stop=%q, want stopped", got.Status)
	}
}

// E1: the from==to idempotent short-circuit still applies diagnostic
// field semantics.
func TestLifecycleSameStateArbitrateAppliesLastError(t *testing.T) {
	seed := func(t *testing.T, status, lastErr string) (*Manager, store.FileStore) {
		t.Helper()
		_, fs := newTestManager(t, NewRegistry(), t.TempDir())
		if err := fs.Save(store.State{
			Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: "/tmp/wt"}},
			Instances: []store.ManagedInstance{{
				ID: "d1", WorktreeID: "wt1", Kind: "pty", Status: status, LastError: lastErr,
				CreatedAt: "2026-01-01T00:00:00Z",
			}},
		}); err != nil {
			t.Fatalf("seed %s: %v", status, err)
		}
		return NewManager(NewRegistry(), fs, nil), fs
	}

	mgr, _ := seed(t, StatusRunning.String(), "old")
	if err := mgr.arbitrateStatus("d1", 0, StatusRunning, "new reason"); err != nil {
		t.Fatalf("running→running with reason: %v", err)
	}
	if got, _ := mgr.Get("d1"); got.Status != StatusRunning.String() || got.LastError != "new reason" {
		t.Fatalf("running→running reason: %q/%q, want running/\"new reason\"", got.Status, got.LastError)
	}

	mgr, _ = seed(t, StatusUnhealthy.String(), "first")
	if err := mgr.arbitrateStatus("d1", 0, StatusUnhealthy, "second"); err != nil {
		t.Fatalf("unhealthy→unhealthy with reason: %v", err)
	}
	if got, _ := mgr.Get("d1"); got.LastError != "second" {
		t.Fatalf("unhealthy→unhealthy LastError=%q, want \"second\"", got.LastError)
	}

	mgr, _ = seed(t, StatusUnhealthy.String(), "probe failed")
	if err := mgr.arbitrateStatus("d1", 0, StatusRunning, ""); err != nil {
		t.Fatalf("unhealthy→running: %v", err)
	}
	if got, _ := mgr.Get("d1"); got.Status != StatusRunning.String() || got.LastError != "" {
		t.Fatalf("unhealthy→running: %q/%q, want running/\"\"", got.Status, got.LastError)
	}
}

// D2: a reattached running instance must not repeatedly attempt
// running→running writes (rejected by the pure table) on each tick.
func TestLifecycleReattachRunningNoRepeatedInvalidWrite(t *testing.T) {
	surv := &survivorProbeKind{unhealthyKind: newUnhealthyKind("fake-survivor-d2")}
	reg := NewRegistry()
	reg.Register(surv)
	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{{
			ID: "surv-d2", WorktreeID: "wt1", Kind: surv.manifest.Name, Name: "d2",
			Status: StatusRunning.String(), CreatedAt: "2026-01-01T00:00:00Z",
		}},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var logBuf bytes.Buffer
	mgr := NewManager(reg, fs, nil)
	mgr.DataDir = dir
	mgr.Logger = log.New(&logBuf, "", 0)
	if _, err := mgr.ReconcileRunningOnStartup(); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	// Observe at least two 2s poll ticks.
	time.Sleep(4500 * time.Millisecond)
	if strings.Contains(logBuf.String(), "invalid lifecycle transition") {
		t.Fatalf("repeated invalid lifecycle transition logged: %s", logBuf.String())
	}
	if err := mgr.Stop("surv-d2"); err != nil {
		t.Fatalf("Stop reattached survivor: %v", err)
	}
}

// failStatusStore fails the first SaveWithVersion carrying a given
// instance status, simulating a transient persistence error.
type failStatusStore struct {
	InstanceStore
	mu   sync.Mutex
	fail map[string]int
}

func (s *failStatusStore) SaveWithVersion(st store.State, expected int64) error {
	s.mu.Lock()
	for i := range st.Instances {
		if s.fail[st.Instances[i].Status] > 0 {
			s.fail[st.Instances[i].Status]--
			s.mu.Unlock()
			return errors.New("injected save failure")
		}
	}
	s.mu.Unlock()
	return s.InstanceStore.SaveWithVersion(st, expected)
}

func (s *failStatusStore) failNext(status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail == nil {
		s.fail = map[string]int{}
	}
	s.fail[status]++
}

// R1-06: a single injected save failure on ready/unhealthy/running
// must be observable and retried by the poll, landing eventually.
func TestLifecyclePollSaveFailureIsRetried(t *testing.T) {
	k := newArbFakeKind("arb-retry")
	reg := NewRegistry()
	reg.Register(k)
	mgr, fs := newTestManager(t, reg, t.TempDir())
	var logBuf bytes.Buffer
	mgr.Logger = log.New(&logBuf, "", 0)
	wrapped := &failStatusStore{InstanceStore: fs, fail: map[string]int{}}
	mgr.Store = wrapped
	inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: k.manifest.Name})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Fail the ready write once: poll must retry and land running.
	wrapped.failNext(StatusRunning.String())
	k.closeReady()
	waitStatus(t, mgr, inst.ID, StatusRunning.String(), 6*time.Second)
	if !strings.Contains(logBuf.String(), "lifecycle:") {
		t.Error("save failure was not logged/observable")
	}
	// Fail unhealthy once, then running-once on the way back.
	wrapped.failNext(StatusUnhealthy.String())
	k.setStatus(StatusUnhealthy)
	waitStatus(t, mgr, inst.ID, StatusUnhealthy.String(), 6*time.Second)
	wrapped.failNext(StatusRunning.String())
	k.setStatus(StatusRunning)
	waitStatus(t, mgr, inst.ID, StatusRunning.String(), 6*time.Second)
	_ = mgr.Stop(inst.ID)
}
