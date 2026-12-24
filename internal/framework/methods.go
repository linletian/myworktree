package framework

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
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
		return fmt.Errorf("instance is running: %s", id)
	}

	m.dropBuffer(id)

	m.mu.Lock()
	delete(m.subscribers, id)
	m.connsMu.Lock()
	delete(m.conns, id)
	m.connsMu.Unlock()
	m.mu.Unlock()

	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	st, err := m.Store.Load()
	if err != nil {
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
		return nil // already gone; idempotent
	}
	st.Instances = append(st.Instances[:idx], st.Instances[idx+1:]...)
	if err := m.Store.SaveWithVersion(st, st.Version); err != nil {
		return err
	}
	// Only after the deletion is persisted may the generation be
	// dropped; a failed save leaves the record (and its generation)
	// intact.
	m.mu.Lock()
	delete(m.generations, id)
	m.mu.Unlock()
	// Out of the state lock: kind-owned per-instance resources that only
	// Delete should wipe. Best-effort; the id is
	// never reused after teardown.
	m.cleanupKind(kindName, id)
	return nil
}

// Restart creates a new instance from a stopped one's configuration.
func (m *Manager) Restart(id string) (store.ManagedInstance, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return store.ManagedInstance{}, errors.New("id is required")
	}
	st, err := m.Store.Load()
	if err != nil {
		return store.ManagedInstance{}, err
	}
	var old store.ManagedInstance
	idx := -1
	for i, inst := range st.Instances {
		if inst.ID == id {
			old = st.Instances[i]
			idx = i
			break
		}
	}
	if idx == -1 {
		return store.ManagedInstance{}, fmt.Errorf("%w: %s", ErrInstanceNotFound, id)
	}
	if old.Status == StatusRunning.String() || old.Status == StatusStarting.String() ||
		old.Status == StatusUnhealthy.String() || old.Status == StatusStopping.String() {
		// Unhealthy is rejected too: batch 1 persists "unhealthy" while
		// the process and its running handle stay alive, so Restart from
		// here would spawn a second live instance over the old one.
		// stopping (including a parked final-persist failure) is not a
		// Start-able terminal state either.
		return store.ManagedInstance{}, fmt.Errorf("instance is running: %s", id)
	}

	startIn := StartParams{
		WorktreeID: old.WorktreeID,
		TagID:      old.TagID,
		Name:       old.Name,
		Kind:       old.Kind,
	}
	if old.WorktreeID == MainWorktreeID && m.Root != "" {
		startIn.Root = m.Root
	}

	newInst, err := m.Start(context.Background(), startIn)
	if err != nil {
		return store.ManagedInstance{}, err
	}

	// The restart migrates onto a fresh id, so the old kind-managed
	// state dir is dropped rather than left to accumulate under the old
	// id.
	m.cleanupKind(old.Kind, id)

	// Save the RestartedFrom link. The runLifecycle goroutine may
	// concurrently mark the new instance "running", so retry on
	// version conflict.
	const maxRetries = 3
	for attempt := 0; attempt < maxRetries; attempt++ {
		m.stateMu.Lock()
		st2, err := m.Store.Load()
		m.stateMu.Unlock()
		if err != nil {
			return newInst, nil
		}
		oldIdx := -1
		for i, inst := range st2.Instances {
			if inst.ID == id {
				oldIdx = i
				break
			}
		}
		if oldIdx >= 0 {
			st2.Instances = append(st2.Instances[:oldIdx], st2.Instances[oldIdx+1:]...)
		}
		foundNew := false
		for i := range st2.Instances {
			if st2.Instances[i].ID == newInst.ID {
				st2.Instances[i].RestartedFrom = id
				foundNew = true
				break
			}
		}
		if !foundNew {
			return newInst, nil
		}
		if err := m.Store.SaveWithVersion(st2, st2.Version); err != nil {
			if errors.Is(err, store.ErrVersionConflict) && attempt < maxRetries-1 {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return newInst, nil
		}
		break
	}
	return newInst, nil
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
		inst.RecoveryUnconfirmed = true
		inst.StoppedAt = time.Now().UTC().Format(time.RFC3339)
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

// StopAllKind best-effort stops every in-memory running instance of
// the given kind. Called on server shutdown for kinds whose processes
// would otherwise outlive myworktree (dsh-web serve has no PTY to die
// with). Kinds whose processes die with the server need no call.
func (m *Manager) StopAllKind(kindName string) {
	m.mu.Lock()
	ids := make([]string, 0, len(m.running))
	for id, ri := range m.running {
		if ri.handle.KindName == kindName {
			ids = append(ids, id)
		}
	}
	m.mu.Unlock()
	for _, id := range ids {
		if err := m.Stop(id); err != nil {
			m.logf("StopAllKind(%s): Stop(%s): %v", kindName, id, err)
		}
	}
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
