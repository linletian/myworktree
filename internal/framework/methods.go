package framework

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"myworktree/internal/store"
)

// --- instance record edits ---

// UpdateName renames an instance.
func (m *Manager) UpdateName(id, name string) (store.ManagedInstance, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return store.ManagedInstance{}, errors.New("id is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return store.ManagedInstance{}, errors.New("name cannot be empty")
	}
	var updated store.ManagedInstance
	err := m.updateStore(id, func(inst *store.ManagedInstance) error {
		inst.Name = name
		updated = *inst
		return nil
	})
	if err != nil {
		return store.ManagedInstance{}, err
	}
	return updated, nil
}

// Delete removes an instance from the store. The instance MUST be in
// a terminal state; running instances must be Stopped first.
func (m *Manager) Delete(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("id is required")
	}
	m.mu.Lock()
	_, isRunning := m.running[id]
	m.mu.Unlock()
	if isRunning {
		// Early rejection must not touch the generation: the instance
		// is still live and its publisher/Stop still need it.
		status := "running"
		if inst, gerr := m.Get(id); gerr == nil {
			status = inst.Status
		}
		return &InvalidInstanceStateError{ID: id, Status: status}
	}

	// Buffer/subscriber/connection cleanup is a POST-COMMIT phase
	// (see below): a refused or failed Delete must leave every
	// resource exactly as it was.

	// Serialize the removal against a concurrent Restart of the same
	// ID: the per-ID lock covers only this Load+Save commit, never any
	// wait. If Restart committed first, the alias check below reports
	// the replacement instead of deleting (or silently ignoring) it.
	unlock := m.lockInstance(id)
	m.stateMu.Lock()
	st, err := m.Store.Load()
	if err != nil {
		m.stateMu.Unlock()
		unlock()
		return err
	}
	idx := -1
	kindName := ""
	for i, inst := range st.Instances {
		if inst.ID == id {
			idx = i
			kindName = inst.Kind
			break
		}
	}
	if idx == -1 {
		m.stateMu.Unlock()
		unlock()
		// Not a current instance: a replacement alias reports the
		// replacement; a truly unknown id is not-found (404 at the
		// HTTP layer), never a silent success.
		if newID, ok := st.LookupReplacement(id); ok {
			return &InstanceReplacedError{OldID: id, NewID: newID}
		}
		return fmt.Errorf("%w: %s", ErrInstanceNotFound, id)
	}
	if from, perr := ParseStatus(st.Instances[idx].Status); perr != nil || !IsTerminal(from) {
		// R1: release BOTH locks before returning. Returning here
		// while holding lockInstance(id) and m.stateMu wedges every
		// later operation on this id forever.
		m.stateMu.Unlock()
		unlock()
		return &InvalidInstanceStateError{ID: id, Status: st.Instances[idx].Status}
	}
	st.Instances = append(st.Instances[:idx], st.Instances[idx+1:]...)
	// Reclaim every replacement entry related to the deleted current
	// instance (aliases pointing at it and any entry keyed by it):
	// old IDs become plain not-found after this commit.
	st.RemoveReplacementsFor(id)
	if err := m.Store.SaveWithVersion(st, st.Version); err != nil {
		m.stateMu.Unlock()
		unlock()
		return err
	}
	m.stateMu.Unlock()
	unlock()
	// Post-commit cleanup only: the deletion is persisted, so the
	// buffer, subscribers, connections and generation are all
	// dropped now — a failed save above leaves every one intact.
	m.dropBuffer(id)
	m.mu.Lock()
	delete(m.subscribers, id)
	m.mu.Unlock()
	m.connsMu.Lock()
	delete(m.conns, id)
	m.connsMu.Unlock()
	m.mu.Lock()
	delete(m.generations, id)
	m.mu.Unlock()
	// Out of the state lock: kind-owned per-instance resources that only
	// Delete should wipe. Best-effort; the id is
	// never reused after teardown.
	m.cleanupKind(kindName, id)
	return nil
}

// restartPreAbortHook is a package-level test seam, following the
// scopeDropHook convention in internal/app: when non-nil it is called
// from Restart's commit-failure branch after the old-ID lock has been
// released and before abortBeforeCommit cancels the new startOperation.
// Production leaves it nil.
var restartPreAbortHook func(oldID string)

// RestartCommittedError wraps a Spawn-phase error from Restart: the
// atomic replacement commit already succeeded, so the old ID is a
// replacement alias and the new instance owns a (failed) record.
// Callers that perform post-Restart teardown of the old ID (e.g. the
// HTTP handler's scope drop) must treat this like a successful
// Restart, unlike pre-commit or claim failures. Unwrap exposes the
// underlying Spawn error.
type RestartCommittedError struct {
	NewID string
	Err   error
}

func (e *RestartCommittedError) Error() string { return e.Err.Error() }
func (e *RestartCommittedError) Unwrap() error { return e.Err }

// Restart atomically replaces a stopped/failed/exited instance with a
// fresh instance carrying the old record's full startup configuration
// (PLAN §3.2). The old ID is removed, the new "starting" record is
// added, every replacement alias pointing at the old ID is rewritten
// directly to the new ID, and tab_order is replaced in place — all in
// ONE SaveWithVersion commit, before any Spawn. A failed commit spawns
// nothing, leaves the old record and tab_order untouched, aborts the
// new startOperation and returns the real error. Only after a
// successful commit does the new instance enter the normal Spawn
// path; a Spawn failure then yields exactly one visible new terminal
// record, never a second startable old tab.
//
// Restart is serialized against other operations on the old ID by the
// per-ID operation lock, held only for the claim/commit phase. An
// alias request returns a typed *InstanceReplacedError; a truly
// unknown ID returns ErrInstanceNotFound.
func (m *Manager) Restart(id string) (store.ManagedInstance, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return store.ManagedInstance{}, errors.New("id is required")
	}

	unlock := m.lockInstance(id)
	// release is idempotent: early returns defer it, and the Spawn
	// phase releases it explicitly before any Kind call.
	release := sync.OnceFunc(unlock)
	defer release()

	st, err := m.Store.Load()
	if err != nil {
		return store.ManagedInstance{}, err
	}
	oldIdx := -1
	for i, inst := range st.Instances {
		if inst.ID == id {
			oldIdx = i
			break
		}
	}
	if oldIdx < 0 {
		if newID, ok := st.LookupReplacement(id); ok {
			return store.ManagedInstance{}, &InstanceReplacedError{OldID: id, NewID: newID}
		}
		return store.ManagedInstance{}, fmt.Errorf("%w: %s", ErrInstanceNotFound, id)
	}
	old := st.Instances[oldIdx]
	// Only terminal states are Start-able. Unhealthy is rejected too:
	// it persists while the process and its running handle stay alive,
	// so Restart from here would spawn a second live instance over
	// the old one. stopping (including a parked final-persist
	// failure) is not a Start-able terminal state either.
	if from, perr := ParseStatus(old.Status); perr != nil || !CanStart(from) {
		return store.ManagedInstance{}, &InvalidInstanceStateError{ID: id, Status: old.Status}
	}
	kindName := old.Kind
	if kindName == "" {
		kindName = "pty"
	}
	k, err := m.Registry.Get(kindName)
	if err != nil {
		return store.ManagedInstance{}, fmt.Errorf("kind %q not registered", kindName)
	}
	command, cwd, wtName, preStart, extraEnv, effectiveTagID, err := m.restartConfig(old)
	if err != nil {
		return store.ManagedInstance{}, err
	}
	capBytes, err := ResolveCap(m.LogBufferBytes, m.sampler(), m.totalBufBytes.Load())
	if err != nil {
		return store.ManagedInstance{}, err
	}

	newID, err := newID()
	if err != nil {
		return store.ManagedInstance{}, err
	}
	instName := strings.TrimSpace(old.Name)
	if instName == "" {
		instName = effectiveTagID
	}
	if len(extraEnv) == 0 {
		extraEnv = nil
	}
	inst := store.ManagedInstance{
		ID:            newID,
		WorktreeID:    old.WorktreeID,
		WorktreeName:  wtName,
		TagID:         effectiveTagID,
		Name:          instName,
		Command:       command,
		Cwd:           cwd,
		Env:           extraEnv,
		Kind:          kindName,
		Status:        StatusStarting.String(),
		RestartedFrom: id,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	// Register the new startOperation before the replacement record
	// becomes visible (PLAN §2.1), bound to the new generation.
	generation := m.newGeneration(newID)
	opCtx, opCancel := context.WithCancel(context.Background())
	op := &startOperation{
		id: newID, generation: generation, ctx: opCtx, cancel: opCancel,
		done: make(chan struct{}),
	}
	m.mu.Lock()
	if m.starts == nil {
		m.starts = map[string]*startOperation{}
	}
	m.starts[newID] = op
	m.mu.Unlock()

	// Single atomic commit: remove old, add new starting, rewrite the
	// alias set in one hop, replace tab_order in place. Helpers copy
	// the map/slice before mutating so a failed Save cannot leak
	// partial changes into the loaded snapshot.
	st.Instances = append(st.Instances[:oldIdx], st.Instances[oldIdx+1:]...)
	st.Instances = append(st.Instances, inst)
	st.ApplyReplacement(id, newID)
	st.ReplaceTabOrderID(old.WorktreeID, id, newID)
	if err := m.Store.SaveWithVersion(st, st.Version); err != nil {
		// Release the old-ID lock before aborting: cancel/done must
		// never be observed while the lock is still held (R3). The
		// deferred release remains the fallback for other returns.
		release()
		// Test seam (scopeDropHook convention): invoked after
		// release() and before abortBeforeCommit cancels the
		// operation, so tests can pin release-before-abort.
		if restartPreAbortHook != nil {
			restartPreAbortHook(id)
		}
		// Pre-commit: no handle exists. Unique abort path cancels
		// the context, closes done and removes the registration;
		// the old record and tab_order stay usable.
		op.abortBeforeCommit(m)
		return store.ManagedInstance{}, err
	}
	op.setCommitted()

	// The atomic commit is the lock's whole job: release before
	// Spawn so a blocked Spawn never stalls Delete/Stop/Restart
	// claims on the (now aliased) old ID.
	release()

	params := SpawnParams{
		WorktreeID:   old.WorktreeID,
		WorktreePath: cwd,
		WorktreeName: wtName,
		TagID:        restartSpawnTagID(old.TagID),
		Name:         instName,
		AuthToken:    m.AuthToken,
		ExtraEnv:     extraEnv,
		Command:      command,
		PreStart:     preStart,
		InstanceID:   newID,
	}
	newInst, spawnErr := m.spawnCommitted(inst, op, k, params, capBytes)
	// The restart migrates onto a fresh id, so the old kind-managed
	// state dir is dropped rather than left to accumulate under the old
	// id. Exactly once, lock-free and best-effort: a cleanup failure
	// must not rewrite the atomic record.
	m.cleanupKind(old.Kind, id)
	if spawnErr != nil {
		return store.ManagedInstance{}, &RestartCommittedError{NewID: newID, Err: spawnErr}
	}
	return newInst, nil
}

// restartSpawnTagID normalizes a persisted TagID for SpawnParams the
// same way Start does: the "adhoc"/"idle" sentinels mean "no tag".
func restartSpawnTagID(tagID string) string {
	if tagID == "adhoc" || tagID == "idle" {
		return ""
	}
	return tagID
}

// restartConfig resolves the full startup configuration for a
// replacement from the old record. "adhoc"/"idle" records reuse the
// persisted resolved Command/Env/Cwd verbatim (preserving ad-hoc
// commands and env that a TagID-only Restart would drop); a real tag
// is re-resolved from the tag store exactly as Start does, so
// command/cwd/preStart/env follow the current tag definition.
func (m *Manager) restartConfig(old store.ManagedInstance) (command, cwd, wtName, preStart string, extraEnv map[string]string, effectiveTagID string, err error) {
	tagID := strings.TrimSpace(old.TagID)
	if tagID == "" || tagID == "adhoc" || tagID == "idle" {
		command = old.Command
		cwd = old.Cwd
		wtName = old.WorktreeName
		if tagID == "adhoc" {
			effectiveTagID = "adhoc"
		} else {
			effectiveTagID = "idle"
			if command != "" {
				effectiveTagID = "adhoc"
			}
		}
		if old.Env != nil {
			extraEnv = make(map[string]string, len(old.Env))
			for key, value := range old.Env {
				extraEnv[key] = value
			}
		}
		return command, cwd, wtName, "", extraEnv, effectiveTagID, nil
	}
	if m.Tags.GlobalPath == "" && m.Tags.ProjectPath == "" {
		return "", "", "", "", nil, "", errors.New("tag support is not configured")
	}
	tags, err := m.Tags.LoadMerged()
	if err != nil {
		return "", "", "", "", nil, "", err
	}
	t, ok := tags[tagID]
	if !ok {
		return "", "", "", "", nil, "", fmt.Errorf("unknown tag id: %s", tagID)
	}
	resolveIn := StartParams{WorktreeID: old.WorktreeID}
	if old.WorktreeID == MainWorktreeID && m.Root != "" {
		resolveIn.Root = m.Root
	}
	wtPath, wtName, err := m.resolveWorktree(resolveIn)
	if err != nil {
		return "", "", "", "", nil, "", err
	}
	if strings.TrimSpace(t.Cwd) != "" && t.Cwd != "." {
		wtPath = filepath.Join(wtPath, t.Cwd)
	}
	return t.Command, wtPath, wtName, t.PreStart, t.Env, tagID, nil
}

// ReorderInstances sets the tab order for a worktree.
func (m *Manager) ReorderInstances(worktreeID string, orderIDs []string, expectedVersion int64) error {
	worktreeID = strings.TrimSpace(worktreeID)
	if worktreeID == "" {
		return errors.New("worktree_id is required")
	}
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	st, err := m.Store.Load()
	if err != nil {
		return err
	}
	idSet := make(map[string]bool, len(orderIDs))
	for _, id := range orderIDs {
		idSet[id] = true
	}
	for _, inst := range st.Instances {
		if inst.WorktreeID == worktreeID && !idSet[inst.ID] {
			return fmt.Errorf("order list is missing instance: %s", inst.ID)
		}
	}
	for _, id := range orderIDs {
		found := false
		for _, inst := range st.Instances {
			if inst.ID == id && inst.WorktreeID == worktreeID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("instance %s does not belong to worktree %s", id, worktreeID)
		}
	}
	idToInst := make(map[string]store.ManagedInstance, len(st.Instances))
	for _, inst := range st.Instances {
		idToInst[inst.ID] = inst
	}
	newOrder := make([]store.ManagedInstance, 0, len(st.Instances))
	for _, id := range orderIDs {
		newOrder = append(newOrder, idToInst[id])
	}
	for _, inst := range st.Instances {
		if inst.WorktreeID != worktreeID {
			newOrder = append(newOrder, inst)
		}
	}
	st.Instances = newOrder
	if st.TabOrder == nil {
		st.TabOrder = map[string][]string{}
	}
	st.TabOrder[worktreeID] = orderIDs
	return m.Store.SaveWithVersion(st, expectedVersion)
}

// recoveryUnconfirmedDiagnostic is the fixed diagnostic appended to
// records converged by daemon-startup reconcile (PLAN §2.5). It marks
// the pre-restart final result as unconfirmed; it is NOT proof that a
// process was reaped (the cmd.Start-then-crash window is uncovered).
const recoveryUnconfirmedDiagnostic = "daemon 重启前最终结果未确认"

func isStaleOnStartup(s Status) bool {
	switch s {
	case StatusRunning, StatusStarting, StatusUnhealthy, StatusStopping:
		return true
	default:
		return false
	}
}

// ReconcileRunningOnStartup marks stale "running" / "starting" /
// "unhealthy" / "stopping" instances terminal. The previous server's
// PIDs are dead — with one exception: kinds implementing
// RestartSurvivor may keep a live subprocess across restarts, so the
// framework asks the kind to re-attach; on success the record stays
// "running" and gets an in-memory handle, on failure it is marked
// stopped like any other. "unhealthy" is swept too (issue #159 R2):
// batch 1 persists it while the process is still alive, so after a
// restart it is exactly as stale as "running" and would otherwise
// wedge there forever. "stopping" is swept by persisted
// termination_intent (user_stop/start_cancel → stopped,
// failure_teardown → failed); a missing or damaged intent falls back
// to the existing conservative stopped policy without guessing from
// LastError. Every converged record gets recovery_unconfirmed=true
// and the fixed diagnostic appended, preserving any prior LastError.
// This only converges management records; it does not scan PIDs,
// reattach, or prove OS-process reclamation.
func (m *Manager) ReconcileRunningOnStartup() (int, error) {
	// No state lock is held across Reattach, generation allocation or
	// handle registration: a blocked Reattach must not stall short
	// lock operations. Generation 0: no in-memory generation exists yet
	// for a freshly started daemon.
	st, err := m.Store.Load()
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, inst := range st.Instances {
		from, perr := ParseStatus(inst.Status)
		if perr != nil || !isStaleOnStartup(from) {
			continue
		}
		// RestartSurvivor re-attach applies only to live states; a
		// stopping record is already on its way out and must converge.
		if from != StatusStopping {
			kindName := inst.Kind
			if kindName == "" {
				kindName = "pty"
			}
			if k, kerr := m.Registry.Get(kindName); kerr == nil {
				if rs, ok := k.(RestartSurvivor); ok {
					handle, ready, rerr := rs.Reattach(context.Background(), inst.ID)
					if rerr == nil {
						m.registerReattached(inst, handle, ready)
						continue
					}
				}
			}
		}
		// The terminal write recomputes target/diagnostic from the
		// CURRENT record inside the mutation (including version
		// conflict retries), so an intent changed before the first
		// save wins — never the stale snapshot above.
		if err := m.reconcileStaleToTerminal(idString(inst)); err != nil {
			if errors.Is(err, ErrLifecycleAlreadyTerminal) {
				// Already converged (e.g. a concurrent write
				// terminalized it): skip this record and keep
				// sweeping the remaining stale records.
				continue
			}
			return changed, err
		}
		changed++
	}
	return changed, nil
}

func idString(inst store.ManagedInstance) string { return inst.ID }

// reconcileStaleToTerminal is the reconcile-only arbitration write:
// inside one updateStore mutation it re-validates staleness,
// recomputes the target from the current persisted
// termination_intent, and sets recovery_unconfirmed plus the fixed
// diagnostic in the same save. It deliberately bypasses
// arbitrateStatus, which clears the recovery flag on normal writes.
func (m *Manager) reconcileStaleToTerminal(id string) error {
	return m.updateStore(id, func(inst *store.ManagedInstance) error {
		from, perr := ParseStatus(inst.Status)
		if perr != nil || !isStaleOnStartup(from) {
			return ErrLifecycleAlreadyTerminal
		}
		target := StatusStopped
		diagnostic := recoveryUnconfirmedDiagnostic
		if from == StatusStopping {
			if intent, ierr := ParseTerminationIntent(inst.TerminationIntent); ierr == nil {
				if resolved, rerr := ResolveStoppingExit(intent); rerr == nil {
					target = resolved
				}
			} else {
				// Missing/damaged intent: conservative stopped,
				// reason stated — never inferred from LastError.
				diagnostic = recoveryUnconfirmedDiagnostic + "（termination_intent 缺失或损坏，按保守策略收敛为 stopped，未根据 last_error 猜测）"
			}
		}
		inst.Status = target.String()
		inst.StopAttemptFailed = false
		inst.RecoveryUnconfirmed = true
		if strings.TrimSpace(inst.StoppedAt) == "" {
			inst.StoppedAt = time.Now().UTC().Format(time.RFC3339)
		}
		if !strings.Contains(inst.LastError, recoveryUnconfirmedDiagnostic) {
			if inst.LastError != "" {
				inst.LastError = inst.LastError + "; " + diagnostic
			} else {
				inst.LastError = diagnostic
			}
		}
		return nil
	})
}

// StopAllKind stops every in-memory running instance of the given
// kind. Called on server shutdown for kinds whose processes would
// otherwise outlive myworktree (dsh-web serve has no PTY to die
// with; opencode-web is a plain exec.Command with no parent-death
// link). Kinds whose processes die with the server need no call.
//
// Shutdown must not inherit the public Stop wait bound (1s): a
// driver teardown waits out its grace period and post-SIGKILL reap
// bound inside the background stopOperation, so returning after
// ErrStopInProgress would let the daemon exit and kill that owner
// before SIGKILL is ever sent, leaving the child orphaned. Stops
// are therefore issued concurrently (so every instance's teardown
// window overlaps instead of serializing) under one shared
// deadline from shutdownStopBound, and each stop is awaited on its
// stopOperation's attempt — not on polling the store string — with
// one explicit retry if the first attempt fails. Only a stop that
// still has not terminalized by the shared deadline is logged and
// abandoned.
func (m *Manager) StopAllKind(kindName string) {
	m.mu.Lock()
	ids := make([]string, 0, len(m.running))
	for id, ri := range m.running {
		if ri.handle.KindName == kindName {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	deadline := time.Now().Add(m.shutdownStopBound())
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if err := m.stopForShutdown(id, deadline); err != nil {
				m.logf("StopAllKind(%s): Stop(%s): %v", kindName, id, err)
			}
		}(id)
	}
	wg.Wait()
}

// shutdownStopBound bounds the whole StopAllKind sweep (not each
// instance): two driver grace periods plus slack for the
// post-SIGKILL reap and the final persist retry, measured from
// the start of the sweep so a slow first instance cannot hand a
// fresh budget to every later one.
func (m *Manager) shutdownStopBound() time.Duration {
	grace := m.stopGraceSeconds
	if grace <= 0 {
		grace = 5
	}
	return time.Duration(2*grace)*time.Second + 5*time.Second
}

// stopForShutdown stops one instance under the shutdown deadline.
// The first m.Stop walks the full initial gate and claim (and is
// the only place a stopOperation is created). Whatever it returns,
// the instance's stopOperation is then awaited against the
// remaining deadline: waitFirstAttemptBounded only waits for the
// current attempt's done channel and never signals retryCh, so
// the current attempt is waited out exactly once. Only when it
// has settled with a non-ErrStopInProgress error does one
// maxSignals=1 join signal the single retry sequence and wait
// it out too. The current attempt's seq guards the total: when
// a stopOperation already existed, m.Stop's own join may have
// consumed the retry signal already, in which case no further
// join is issued. Strictly at most two Kind.Stop calls, and no
// attempt is abandoned before its done channel closes or the
// deadline passes. A nil op means Stop failed before any signal
// (e.g. the initial stopping persist), so there is nothing to
// join.
func (m *Manager) stopForShutdown(id string, deadline time.Time) error {
	err := m.Stop(id)
	if err == nil {
		return nil
	}
	op := m.lookupStop(id)
	if op == nil {
		return err
	}
	if errors.Is(err, ErrStopInProgress) {
		// Current attempt still in flight: wait it out with
		// the remaining deadline without triggering a retry.
		err = m.waitFirstAttemptBounded(op, time.Until(deadline))
	}
	if err == nil || errors.Is(err, ErrStopInProgress) || time.Now().After(deadline) {
		// Success, current attempt still running at the
		// deadline, or budget spent: never signal another
		// sequence.
		return err
	}
	if op.currentAttemptSeq() >= 2 {
		// A retry sequence already ran (e.g. m.Stop joined a
		// pre-existing failed attempt): do not signal a third.
		return err
	}
	// Current attempt settled with an error: exactly one
	// explicit retry, capped at a single retryCh signal.
	return m.joinStopOperationBounded(op, time.Until(deadline), 1)
}

// cleanupKind releases kind-managed per-instance resources (see
// ResourceCleaner). Best-effort and nil-safe; unknown kinds are
// skipped.
func (m *Manager) cleanupKind(kindName, id string) {
	if kindName == "" {
		return
	}
	k, err := m.Registry.Get(kindName)
	if err != nil {
		return
	}
	rc, ok := k.(ResourceCleaner)
	if !ok {
		return
	}
	if err := rc.Cleanup(id); err != nil {
		m.logf("Cleanup(%s/%s): %v", kindName, id, err)
	}
}

// PurgeOrphanLogFiles removes stray *.log files from DataDir/logs/.
func (m *Manager) PurgeOrphanLogFiles() (int, error) {
	dir := strings.TrimSpace(m.DataDir)
	if dir == "" {
		return 0, nil
	}
	logDir := dir + string(os.PathSeparator) + "logs"
	entries, err := os.ReadDir(logDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	var failed []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		full := logDir + string(os.PathSeparator) + e.Name()
		if err := os.Remove(full); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", full, err))
			continue
		}
		removed++
	}
	if m.Logger != nil {
		if removed > 0 {
			m.Logger.Printf("purge: removed %d orphan log files from %s", removed, logDir)
		}
		for _, f := range failed {
			m.Logger.Printf("purge: %s", f)
		}
	}
	return removed, nil
}

// --- buffer / output ---

// BufferCapBytesFor returns the ring buffer cap for an instance.
func (m *Manager) BufferCapBytesFor(id string) int64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	p, ok := m.buffers[id]
	if !ok || p == nil {
		return 0
	}
	rb := p.Load()
	if rb == nil {
		return 0
	}
	return rb.CapBytes()
}

// BufferUsedBytesFor returns the ring buffer's current used bytes.
func (m *Manager) BufferUsedBytesFor(id string) int64 {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	p, ok := m.buffers[id]
	if !ok || p == nil {
		return 0
	}
	rb := p.Load()
	if rb == nil {
		return 0
	}
	return rb.BytesUsed()
}

// SubscribeOutput returns a channel that receives output chunks
// from the instance. PTY kind broadcasts to this channel; other
// kinds return an error.
//
// The id is passed to the kind so kinds that fan output can scope
// the subscription to one instance. Without it, every PTY tab would
// receive every other PTY tab's output.
func (m *Manager) SubscribeOutput(id string) (<-chan string, func(), error) {
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return nil, nil, fmt.Errorf("instance not running: %s", id)
	}
	type outputSub interface {
		SubscribeOutput(id string) (<-chan string, func(), error)
	}
	k, kerr := m.Registry.Get(ri.handle.KindName)
	if kerr != nil {
		return nil, nil, kerr
	}
	if s, ok := k.(outputSub); ok {
		return s.SubscribeOutput(id)
	}
	return nil, nil, fmt.Errorf("kind %q does not support output subscription", ri.handle.KindName)
}

// SubscribeOutputWith is the callback form of SubscribeOutput (issue
// #114): it performs the SAME liveness gate and kind resolution that
// SubscribeOutput does — m.running is the single source of truth for
// liveness, checked behind the same door, so an id absent from the map
// answers the byte-identical "instance not running: %s" — and then hands
// the kind resolved through Registry.Get(ri.handle.KindName) to fn,
// returning fn's result verbatim.
//
// It exists so callers that need more of the kind than SubscribeOutput's
// fixed surface (e.g. an optional policy-aware subscription interface) can
// reach it WITHOUT re-implementing the liveness gate on a store read: the
// store copy and m.running are two records, and letting a caller gate on
// the store forks liveness into two authorities that may disagree. What fn
// does with the kind — policy subscription, plain-subscription fallback,
// anything — is the caller's contract; this method adds no interpretation
// of fn's result.
func (m *Manager) SubscribeOutputWith(id string, fn func(k Kind) (<-chan string, func(), error)) (<-chan string, func(), error) {
	if fn == nil {
		return nil, nil, errors.New("SubscribeOutputWith requires a non-nil callback")
	}
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return nil, nil, fmt.Errorf("instance not running: %s", id)
	}
	k, kerr := m.Registry.Get(ri.handle.KindName)
	if kerr != nil {
		return nil, nil, kerr
	}
	return fn(k)
}

// --- connection type tracking ---

// SetConnectionType records the active transport for an instance.
func (m *Manager) SetConnectionType(id, connType string) {
	m.connsMu.Lock()
	defer m.connsMu.Unlock()
	if m.conns == nil {
		m.conns = map[string]string{}
	}
	if connType == "" {
		delete(m.conns, id)
		return
	}
	m.conns[id] = connType
}

// ConnectionType returns the active transport for an instance.
func (m *Manager) ConnectionType(id string) string {
	m.connsMu.Lock()
	defer m.connsMu.Unlock()
	return m.conns[id]
}

// AllConnectionTypes returns a snapshot of all active connection types.
func (m *Manager) AllConnectionTypes() map[string]string {
	m.connsMu.Lock()
	defer m.connsMu.Unlock()
	out := make(map[string]string, len(m.conns))
	for k, v := range m.conns {
		out[k] = v
	}
	return out
}

// RegisterSSEConnection marks an instance as having an active SSE
// connection and returns a cleanup function.
func (m *Manager) RegisterSSEConnection(id string) func() {
	m.SetConnectionType(id, "sse")
	return func() {
		m.connsMu.Lock()
		defer m.connsMu.Unlock()
		if m.conns != nil && m.conns[id] == "sse" {
			delete(m.conns, id)
		}
	}
}

// --- buffer bookkeeping ---

// dropBuffer removes the ring buffer for an instance and decrements
// the global cap counter. Caller must hold no locks.
func (m *Manager) dropBuffer(id string) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	p, ok := m.buffers[id]
	if !ok {
		return
	}
	if rb := p.Swap(nil); rb != nil {
		if cap := rb.CapBytes(); cap > 0 {
			m.totalBufBytes.Add(-cap)
		}
		rb.Close()
	}
	delete(m.buffers, id)
}

// AllocateBuffer assigns a new ring buffer to an instance. Kinds
// that capture output (PTY) call this in Spawn.
func (m *Manager) AllocateBuffer(id string, capBytes int64) *RingBuffer {
	buf := NewRingBuffer(capBytes)
	m.stateMu.Lock()
	if m.buffers == nil {
		m.buffers = map[string]*atomic.Pointer[RingBuffer]{}
	}
	p := &atomic.Pointer[RingBuffer]{}
	p.Store(buf)
	m.buffers[id] = p
	m.stateMu.Unlock()
	m.totalBufBytes.Add(capBytes)
	return buf
}

// --- ensure unused imports stay referenced ---
//
// (kept removed: methods.go's `sync` package is genuinely used by the
// mutex types threaded through Manager; the previous `var (_ sync.Mutex)`
// placeholder was vestigial and has been deleted along with it.)
