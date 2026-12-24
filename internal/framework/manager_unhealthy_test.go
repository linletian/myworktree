package framework

// Issue #159 batch 1 (docs/plans/fix-issue159/T06-PROCESS.md §8.2):
// a kind may report StatusUnhealthy while its process stays alive and
// stoppable (opencode_web/driver.go:264-283 does exactly that, see
// issue #136 for why it must not report Failed). runLifecycle polled
// only the terminal states, so "unhealthy" never reached the store and
// the API/UI kept showing the instance as healthy.
//
// These tests pin both halves of the fix: the degraded state (with its
// reason) is persisted, and the in-memory handle survives so Stop still
// reaches the kind and the record still lands in "stopped".

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
)

// unhealthyKind is a Kind whose reported Status is driven by the test, so
// one lifecycle poll can be observed across running → unhealthy → running.
type unhealthyKind struct {
	manifest  KindInfo
	spawned   chan struct{}
	stopped   chan struct{}
	mu        sync.Mutex
	status    Status
	statusErr string
}

func newUnhealthyKind(name string) *unhealthyKind {
	return &unhealthyKind{
		manifest: KindInfo{Name: name, Label: "Unhealthy probe kind"},
		spawned:  make(chan struct{}, 4),
		stopped:  make(chan struct{}, 4),
		status:   StatusRunning,
	}
}

func (k *unhealthyKind) Manifest() KindInfo { return k.manifest }

func (k *unhealthyKind) Spawn(ctx context.Context, p SpawnParams) (Handle, *ReadySignal, error) {
	k.spawned <- struct{}{}
	ready := NewReadySignal()
	ready.Close() // ready immediately: runLifecycle writes "running" at once
	return NewHandle(k.manifest.Name, "inner"), ready, nil
}

func (k *unhealthyKind) Stop(h Handle, grace int) error {
	k.stopped <- struct{}{}
	return nil
}

func (k *unhealthyKind) Status(h Handle) (Status, string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.status, k.statusErr
}

// report is what the test flips: the kind reports st/errStr from its next
// Status call onward, standing in for a failing / healing health probe.
func (k *unhealthyKind) report(st Status, errStr string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.status, k.statusErr = st, errStr
}

func (k *unhealthyKind) ReadLogs(h Handle, since, max int64) (string, int64, error) {
	return "", since, nil
}

func (k *unhealthyKind) KindBlob(h Handle) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (k *unhealthyKind) HTTPHint(id string) string                            { return "" }
func (k *unhealthyKind) RegisterHTTP(mux *http.ServeMux, id string, h Handle) {}

// newUnhealthyManager wires a manager around a controllable kind.
func newUnhealthyManager(t *testing.T, name string) (*Manager, *unhealthyKind) {
	t.Helper()
	k := newUnhealthyKind(name)
	reg := NewRegistry()
	reg.Register(k)
	mgr, _ := newTestManager(t, reg, t.TempDir())
	return mgr, k
}

// unhealthyStartRunning starts an instance and waits until the framework
// persisted "running" (ready signal path), so a later change to the store
// can only come from the health poll.
func unhealthyStartRunning(t *testing.T, mgr *Manager, name string) store.ManagedInstance {
	t.Helper()
	inst, err := mgr.Start(context.Background(), StartParams{WorktreeID: "wt1", Kind: name, Name: "u1"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return waitStoreStatus(t, mgr, inst.ID, StatusRunning.String())
}

// waitStoreStatus polls the record as persisted in state.json (Manager.Get
// reads through Store.Load, so this proves persistence, not memory) until it
// carries want. The lifecycle polls kinds on a 2s ticker; 10s is the
// ceiling for two ticks plus store contention on a loaded box.
func waitStoreStatus(t *testing.T, mgr *Manager, id, want string) store.ManagedInstance {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last store.ManagedInstance
	for time.Now().Before(deadline) {
		got, err := mgr.Get(id)
		if err != nil {
			t.Fatalf("Get(%s): %v", id, err)
		}
		last = got
		if got.Status == want {
			return got
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("store status of %s stayed %q (last_error=%q) within 10s, want %q",
		id, last.Status, last.LastError, want)
	return last
}

// hasRunningHandle reads the in-memory running map (white-box: the whole
// point of batch 1 is that a degraded instance keeps its handle so Stop
// still reaches the kind instead of leaking the process).
func hasRunningHandle(mgr *Manager, id string) bool {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	_, ok := mgr.running[id]
	return ok
}

// TestUnhealthyStatusIsPersistedAndInstanceStaysStoppable is the gap test:
// a degraded kind must surface as "unhealthy" in the store with its reason,
// must keep its handle, and must still stop into "stopped".
func TestUnhealthyStatusIsPersistedAndInstanceStaysStoppable(t *testing.T) {
	t.Parallel()
	mgr, k := newUnhealthyManager(t, "fake-unhealthy")
	inst := unhealthyStartRunning(t, mgr, "fake-unhealthy")

	k.report(StatusUnhealthy, "health probe failed: connection refused")

	got := waitStoreStatus(t, mgr, inst.ID, StatusUnhealthy.String())
	if !strings.Contains(got.LastError, "health probe failed") {
		t.Fatalf("unhealthy record carries no visible last error: last_error=%q", got.LastError)
	}
	if !hasRunningHandle(mgr, inst.ID) {
		t.Fatal("unhealthy dropped the running handle: the process leaks and Stop becomes a no-op")
	}

	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop after unhealthy: %v", err)
	}
	select {
	case <-k.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("kind.Stop was never called once the instance had been unhealthy")
	}
	stopped := waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())
	if stopped.StoppedAt == "" {
		t.Errorf("stopped record has no stopped_at")
	}
	if hasRunningHandle(mgr, inst.ID) {
		t.Errorf("running handle still present after Stop")
	}
}

// TestUnhealthyRecoversToRunningWhenKindHeals pins the other half: the
// poll loop must keep running after a degraded state and clear it once the
// probe heals, instead of wedging the row at "unhealthy".
func TestUnhealthyRecoversToRunningWhenKindHeals(t *testing.T) {
	t.Parallel()
	mgr, k := newUnhealthyManager(t, "fake-unhealthy-heal")
	inst := unhealthyStartRunning(t, mgr, "fake-unhealthy-heal")

	k.report(StatusUnhealthy, "health probe failed")
	waitStoreStatus(t, mgr, inst.ID, StatusUnhealthy.String())

	k.report(StatusRunning, "")
	if !hasRunningHandle(mgr, inst.ID) {
		t.Fatal("running handle was dropped while the instance was unhealthy")
	}
	healed := waitStoreStatus(t, mgr, inst.ID, StatusRunning.String())
	if healed.Status != StatusRunning.String() {
		t.Fatalf("status=%q want running", healed.Status)
	}
	// Recovery with no new error means there is no known fault: a Running
	// row must not keep serving the reason that made it Unhealthy (the
	// API/UI read last_error from the stored record).
	if healed.LastError != "" {
		t.Fatalf("recovered record still carries last_error=%q: healing to running must clear the stale reason", healed.LastError)
	}

	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop after recovery: %v", err)
	}
	waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())
}

// TestStopAfterUnhealthyKeepsLastError is the review guardrail: R1 made a
// Running transition with no new reason CLEAR last_error, so pin the other
// side of that rule — Stop (which carries no reason of its own) must NOT
// clear the reason an Unhealthy transition wrote. A Stopped / Failed /
// Exited row keeps the reason it came with; only Running clears it.
func TestStopAfterUnhealthyKeepsLastError(t *testing.T) {
	t.Parallel()
	mgr, k := newUnhealthyManager(t, "fake-unhealthy-stop-keeps-err")
	inst := unhealthyStartRunning(t, mgr, "fake-unhealthy-stop-keeps-err")

	k.report(StatusUnhealthy, "health probe failed")
	got := waitStoreStatus(t, mgr, inst.ID, StatusUnhealthy.String())
	if !strings.Contains(got.LastError, "health probe failed") {
		t.Fatalf("setup: unhealthy row lost its reason: last_error=%q", got.LastError)
	}

	// Stop writes status=stopped with an empty reason (manager.go:414):
	// the existing write-only-when-non-empty rule must preserve the
	// reason, not the Running-clear branch.
	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop after unhealthy: %v", err)
	}
	stopped := waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())
	if stopped.LastError == "" {
		t.Fatalf("stopped record cleared the unhealthy reason: last_error=%q, want it preserved", stopped.LastError)
	}
	if !strings.Contains(stopped.LastError, "health probe failed") {
		t.Fatalf("stopped record last_error=%q, want the unhealthy reason preserved", stopped.LastError)
	}
}

// TestRestartRejectedWhileUnhealthyIsStillLive is the R1 gap test: batch 1
// made "unhealthy" persist while the process and its running handle stay
// alive, so Restart — which only refused "running"/"starting" — started a
// second live process under a fresh id while the old one still ran. An
// unhealthy instance must be rejected with "instance is running", must not
// trigger a second Spawn, must keep its single store record and handle, and
// must still be stoppable afterwards.
func TestRestartRejectedWhileUnhealthyIsStillLive(t *testing.T) {
	t.Parallel()
	mgr, k := newUnhealthyManager(t, "fake-unhealthy-restart")
	inst := unhealthyStartRunning(t, mgr, "fake-unhealthy-restart")

	// Drain the initial Spawn token so any later token on the channel is
	// unambiguously a second, forbidden spawn.
	select {
	case <-k.spawned:
	case <-time.After(5 * time.Second):
		t.Fatal("initial Spawn never fired")
	}

	k.report(StatusUnhealthy, "health probe failed")
	waitStoreStatus(t, mgr, inst.ID, StatusUnhealthy.String())

	if _, err := mgr.Restart(inst.ID); err == nil || !strings.Contains(err.Error(), "instance is running") {
		t.Fatalf("Restart on persisted-unhealthy instance: err=%v, want \"instance is running\" rejection", err)
	}
	select {
	case <-k.spawned:
		t.Fatal("Restart spawned a second process while the unhealthy instance still held its handle")
	default:
	}
	st, err := mgr.Store.Load()
	if err != nil {
		t.Fatalf("Store.Load after rejected Restart: %v", err)
	}
	for _, inst2 := range st.Instances {
		if inst2.Kind == "fake-unhealthy-restart" && inst2.ID != inst.ID {
			t.Fatalf("Restart created a new instance %s while %s was still live", inst2.ID, inst.ID)
		}
	}
	if !hasRunningHandle(mgr, inst.ID) {
		t.Fatal("running handle lost after rejected Restart: the live process leaked")
	}

	if err := mgr.Stop(inst.ID); err != nil {
		t.Fatalf("Stop after rejected Restart: %v", err)
	}
	select {
	case <-k.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("kind.Stop was never called after the Restart rejection")
	}
	waitStoreStatus(t, mgr, inst.ID, StatusStopped.String())
}

// survivorProbeKind reuses unhealthyKind's zero-process fake and adds
// RestartSurvivor: Reattach always succeeds, standing in for a kind whose
// process outlives the server. No real subprocess is ever spawned, so the
// reconcile test stays lifecycle-free.
type survivorProbeKind struct{ *unhealthyKind }

func (k *survivorProbeKind) Reattach(ctx context.Context, instanceID string) (Handle, *ReadySignal, error) {
	ready := NewReadySignal()
	ready.Close()
	return NewHandle(k.manifest.Name, "reattached"), ready, nil
}

// TestReconcileRunningOnStartupMarksStaleUnhealthyStopped is the R2 gap
// test: batch 1 persists "unhealthy" while the process is alive, so after a
// daemon restart a plain (non-RestartSurvivor) kind's row is stale — its
// process is gone but ReconcileRunningOnStartup only swept
// "running"/"starting" and left the record stuck at "unhealthy" forever.
// A fresh manager's reconcile must move it to "stopped", count it once, and
// leave decoys untouched: the stopped row keeps its original stopped_at
// (no re-stamping) and the survivor's running row stays running with its
// re-attached handle. Seeded straight into the store — no Start, no poll.
func TestReconcileRunningOnStartupMarksStaleUnhealthyStopped(t *testing.T) {
	t.Parallel()
	plain := newUnhealthyKind("fake-unhealthy-reconcile")
	surv := &survivorProbeKind{unhealthyKind: newUnhealthyKind("fake-survivor-reconcile")}
	reg := NewRegistry()
	reg.Register(plain)
	reg.Register(surv)

	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	const decoyStoppedAt = "2020-01-02T00:00:00Z"
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{
			{ID: "stale-u", WorktreeID: "wt1", Kind: plain.manifest.Name, Name: "u",
				Status: StatusUnhealthy.String(), LastError: "health probe failed: connection refused",
				CreatedAt: "2020-01-01T00:00:00Z"},
			{ID: "decoy-s", WorktreeID: "wt1", Kind: plain.manifest.Name, Name: "s",
				Status: StatusStopped.String(), StoppedAt: decoyStoppedAt,
				CreatedAt: "2020-01-01T00:00:00Z"},
			{ID: "decoy-r", WorktreeID: "wt1", Kind: surv.manifest.Name, Name: "r",
				Status: StatusRunning.String(), CreatedAt: "2020-01-01T00:00:00Z"},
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
	if changed != 1 {
		t.Fatalf("reconcile changed %d instances, want 1 (only stale-u)", changed)
	}

	st, err := fs.Load()
	if err != nil {
		t.Fatalf("Load after reconcile: %v", err)
	}
	var u, s, r store.ManagedInstance
	for _, inst := range st.Instances {
		switch inst.ID {
		case "stale-u":
			u = inst
		case "decoy-s":
			s = inst
		case "decoy-r":
			r = inst
		}
	}
	if u.Status != StatusStopped.String() {
		t.Fatalf("stale unhealthy record status = %q, want stopped", u.Status)
	}
	if u.StoppedAt == "" {
		t.Errorf("stale unhealthy record marked stopped without stopped_at")
	}
	if s.Status != StatusStopped.String() || s.StoppedAt != decoyStoppedAt {
		t.Errorf("stopped decoy was rewritten: status=%q stopped_at=%q, want stopped/%s",
			s.Status, s.StoppedAt, decoyStoppedAt)
	}
	if r.Status != StatusRunning.String() {
		t.Fatalf("survivor running decoy status = %q, want running (re-attach path untouched)", r.Status)
	}

	// White-box: reconcile must not register a handle for the dead plain
	// kind, and must have wired one for the re-attached survivor. Cancel
	// the survivor watcher so the fake stops polling after this point.
	mgr.mu.Lock()
	_, plainHandle := mgr.running["stale-u"]
	survHandle := mgr.running["decoy-r"]
	mgr.mu.Unlock()
	if plainHandle {
		t.Errorf("in-memory running handle for dead plain kind stale-u")
	}
	if survHandle == nil {
		t.Fatal("survivor decoy-r lost its re-attached running handle")
	}
	// Cancel AND join the re-attached lifecycle watcher before returning:
	// its ready-path setStatus can otherwise race t.TempDir cleanup
	// ("directory not empty"), and the fake has no process to wait on.
	survHandle.cancel()
	survHandle.wg.Wait()
}

// TestIssue167ReconcileStoppingByIntent pins T13: persisted stopping is
// swept by termination_intent (never by LastError), stale
// starting/running/unhealthy get recovery_unconfirmed, and a missing
// intent falls back conservatively to stopped with the reason stated.
// This only proves record convergence, not OS-process reclamation.
func TestIssue167ReconcileStoppingByIntent(t *testing.T) {
	t.Parallel()
	plain := newUnhealthyKind("fake-reconcile-t13")
	reg := NewRegistry()
	reg.Register(plain)
	dir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dir, "state.json")}
	mk := func(id, status, intent, lastErr string) store.ManagedInstance {
		return store.ManagedInstance{ID: id, WorktreeID: "wt1", Kind: plain.manifest.Name, Name: id,
			Status: status, TerminationIntent: intent, LastError: lastErr, CreatedAt: "2020-01-01T00:00:00Z"}
	}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{
			mk("stop-user", StatusStopping.String(), "user_stop", ""),
			mk("stop-cancel", StatusStopping.String(), "start_cancel", "startup cancelled"),
			mk("stop-fail", StatusStopping.String(), "failure_teardown", "ready timeout"),
			mk("stop-missing", StatusStopping.String(), "", "health probe failed: connection refused"),
			mk("stop-bogus", StatusStopping.String(), "bogus", ""),
			mk("stale-run", StatusRunning.String(), "", ""),
			mk("stale-start", StatusStarting.String(), "", ""),
			mk("stale-unhealthy", StatusUnhealthy.String(), "", "probe failed"),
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
	if changed != 8 {
		t.Fatalf("changed = %d, want 8", changed)
	}
	st, err := fs.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"stop-user": "stopped", "stop-cancel": "stopped", "stop-fail": "failed",
		"stop-missing": "stopped", "stop-bogus": "stopped",
		"stale-run": "stopped", "stale-start": "stopped", "stale-unhealthy": "stopped",
	}
	for _, inst := range st.Instances {
		if inst.Status != want[inst.ID] {
			t.Errorf("%s status = %q, want %q", inst.ID, inst.Status, want[inst.ID])
		}
		if !inst.RecoveryUnconfirmed {
			t.Errorf("%s RecoveryUnconfirmed = false, want true", inst.ID)
		}
		if !strings.Contains(inst.LastError, recoveryUnconfirmedDiagnostic) {
			t.Errorf("%s LastError = %q, want fixed unconfirmed diagnostic", inst.ID, inst.LastError)
		}
	}
	byID := map[string]store.ManagedInstance{}
	for _, inst := range st.Instances {
		byID[inst.ID] = inst
	}
	if !strings.Contains(byID["stop-missing"].LastError, "health probe failed: connection refused") {
		t.Errorf("missing-intent record lost original LastError: %q", byID["stop-missing"].LastError)
	}
	if byID["stop-fail"].TerminationIntent != "failure_teardown" {
		t.Errorf("failure_teardown intent not retained: %q", byID["stop-fail"].TerminationIntent)
	}
}

// conflictStore flips a stopping record's intent and bumps the
// version on the first SaveWithVersion, then returns a conflict —
// the reconcile retry must recompute from the CURRENT intent.
type conflictStore struct {
	InstanceStore
	once sync.Once
	base store.FileStore
}

func (s *conflictStore) SaveWithVersion(st store.State, expectedVersion int64) error {
	var firstErr error
	s.once.Do(func() {
		cur, err := s.base.Load()
		if err != nil {
			firstErr = err
			return
		}
		for i := range cur.Instances {
			if cur.Instances[i].ID == "conflict-stop" {
				cur.Instances[i].TerminationIntent = "failure_teardown"
			}
		}
		if err := s.base.SaveWithVersion(cur, cur.Version); err != nil {
			firstErr = err
			return
		}
		firstErr = store.ErrVersionConflict
	})
	if firstErr != nil {
		err := firstErr
		firstErr = nil
		return err
	}
	return s.InstanceStore.SaveWithVersion(st, expectedVersion)
}

func TestIssue167ReconcileConflictRecomputesIntent(t *testing.T) {
	plain := newUnhealthyKind("fake-reconcile-conflict")
	reg := NewRegistry()
	reg.Register(plain)
	dir := t.TempDir()
	base := store.FileStore{Path: filepath.Join(dir, "state.json")}
	if err := base.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{{
			ID: "conflict-stop", WorktreeID: "wt1", Kind: plain.manifest.Name, Name: "c",
			Status: StatusStopping.String(), TerminationIntent: "user_stop",
			CreatedAt: "2020-01-01T00:00:00Z",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	wrapped := &conflictStore{InstanceStore: base, base: base}
	mgr := NewManager(reg, wrapped, nil)
	mgr.DataDir = dir
	changed, err := mgr.ReconcileRunningOnStartup()
	if err != nil || changed != 1 {
		t.Fatalf("changed=%d err=%v, want 1/nil", changed, err)
	}
	st, _ := base.Load()
	if len(st.Instances) != 1 || st.Instances[0].Status != StatusFailed.String() {
		t.Fatalf("reconciled status = %+v, want failed by CURRENT intent", st.Instances)
	}
	if !st.Instances[0].RecoveryUnconfirmed {
		t.Error("RecoveryUnconfirmed not set on conflict-retry reconcile")
	}
}

// terminalizingStore serves a stale Load#1 snapshot, then on the
// first SaveWithVersion terminalizes the first record on disk and
// bumps the version, so the reconcile mutation sees it already
// terminal (ErrLifecycleAlreadyTerminal).
type terminalizingStore struct {
	InstanceStore
	base   store.FileStore
	snap   store.State
	loaded int
	saved  bool
}

func (s *terminalizingStore) Load() (store.State, error) {
	s.loaded++
	if s.loaded == 1 {
		return s.snap, nil
	}
	return s.base.Load()
}

func (s *terminalizingStore) SaveWithVersion(st store.State, expectedVersion int64) error {
	if !s.saved {
		s.saved = true
		cur, err := s.base.Load()
		if err == nil {
			for i := range cur.Instances {
				if cur.Instances[i].ID == "first-stale" {
					cur.Instances[i].Status = StatusStopped.String()
				}
			}
			_ = s.base.SaveWithVersion(cur, cur.Version)
		}
	}
	return s.InstanceStore.SaveWithVersion(st, expectedVersion)
}

// R2-05/R5-02: an already-terminal first record must not abort
// the whole reconcile; the remaining stale record still converges.
func TestIssue167ReconcileAlreadyTerminalContinues(t *testing.T) {
	plain := newUnhealthyKind("fake-reconcile-continue")
	reg := NewRegistry()
	reg.Register(plain)
	dir := t.TempDir()
	base := store.FileStore{Path: filepath.Join(dir, "state.json")}
	mk := func(id string) store.ManagedInstance {
		return store.ManagedInstance{ID: id, WorktreeID: "wt1", Kind: plain.manifest.Name, Name: id,
			Status: StatusStopping.String(), TerminationIntent: "user_stop", CreatedAt: "2020-01-01T00:00:00Z"}
	}
	snap := store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: dir}},
		Instances: []store.ManagedInstance{mk("first-stale"), mk("second-stale")},
	}
	if err := base.Save(snap); err != nil {
		t.Fatal(err)
	}
	wrapped := &terminalizingStore{InstanceStore: base, base: base, snap: snap}
	mgr := NewManager(reg, wrapped, nil)
	mgr.DataDir = dir
	changed, err := mgr.ReconcileRunningOnStartup()
	if err != nil {
		t.Fatalf("reconcile error = %v, want nil (already-terminal must continue)", err)
	}
	if changed != 1 {
		t.Fatalf("changed = %d, want 1 (only second-stale)", changed)
	}
	st, _ := base.Load()
	for _, inst := range st.Instances {
		if inst.ID == "second-stale" && (inst.Status != StatusStopped.String() || !inst.RecoveryUnconfirmed) {
			t.Errorf("second-stale not converged: %+v", inst)
		}
	}
}
