package framework

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"myworktree/internal/store"
)

// ErrStopInProgress is returned by Stop when the operation it joined has
// not reached a terminal state within the bounded wait (startOperation
// phase). The record stays stopping and the background owner keeps
// working; callers (HTTP/MCP) surface this as a structured 409 rather
// than asserting completion.
var ErrStopInProgress = errors.New("stop still in progress")

// startOperation owns one ordinary Start from before the starting
// record is visible until the handle is registered (or the start is
// aborted / reclaimed). It is registered by id before
// persistNewInstance so a Stop issued against a visible starting
// record always finds an owner, and it carries an operation-owned
// context that is independent of any HTTP request context (PLAN §2.1).
type startOperation struct {
	id         string
	generation uint64
	ctx        context.Context
	cancel     context.CancelFunc
	done       chan struct{}
	doneOnce   sync.Once

	mu        sync.Mutex
	committed bool
	cancelled bool
}

func (op *startOperation) setCommitted() {
	op.mu.Lock()
	op.committed = true
	op.mu.Unlock()
}

func (op *startOperation) isCommitted() bool {
	op.mu.Lock()
	defer op.mu.Unlock()
	return op.committed
}

func (op *startOperation) cancelOp() {
	op.mu.Lock()
	op.cancelled = true
	op.mu.Unlock()
	op.cancel()
}

func (op *startOperation) isCancelled() bool {
	op.mu.Lock()
	defer op.mu.Unlock()
	return op.cancelled || op.ctx.Err() != nil
}

// complete closes done (waking Stop waiters) and removes the
// operation from the manager's start registry. Idempotent.
func (op *startOperation) complete(m *Manager) {
	op.doneOnce.Do(func() { close(op.done) })
	m.mu.Lock()
	if cur, ok := m.starts[op.id]; ok && cur == op {
		delete(m.starts, op.id)
	}
	m.mu.Unlock()
}

// abortBeforeCommit is the unique pre-commit exit: the starting
// record was never persisted, so cancel the context, wake waiters
// and drop the registration. No handle can exist yet (PLAN §2.1
// step 6).
func (op *startOperation) abortBeforeCommit(m *Manager) {
	op.cancelOp()
	op.complete(m)
}

func (m *Manager) lookupStart(id string) *startOperation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.starts[id]
}

func (m *Manager) lookupStop(id string) *stopOperation {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stops[id]
}

// stopStartOperation cancels a start in flight and waits (bounded)
// for the original Start owner to finish reclaiming or completing.
// It never creates a second reclaim owner.
func (m *Manager) stopStartOperation(op *startOperation) error {
	bound := m.stopWaitBound
	if bound <= 0 {
		bound = time.Second
	}
	// Visibility is decided by the Store, not by the committed
	// flag: a record visible between commit and setCommitted must
	// still persist stopping BEFORE any cancel.
	if _, gerr := m.Get(op.id); gerr != nil {
		if !errors.Is(gerr, ErrInstanceNotFound) {
			return gerr
		}
		// Pre-commit: no record yet. Cancel and wait bounded for
		// the Start owner to abort.
		op.cancelOp()
		select {
		case <-op.done:
			return nil
		case <-time.After(bound):
			return ErrStopInProgress
		}
	}
	parkedIntent := false
	if inst, gerr := m.Get(op.id); gerr == nil && inst.Status == StatusStopping.String() &&
		!TerminationIntent(inst.TerminationIntent).IsValid() {
		// Exit-persist park committed while startOperation is still
		// registered: NEVER write terminal directly here. Spawn may still
		// return a live late handle; the Start owner keeps handover
		// responsibility (PLAN §2.2). Cancel and bound-wait <-op.done below.
		parkedIntent = true
	}
	if !parkedIntent {
		if intent, ierr := m.intentForStop(op.id); ierr == nil {
			if err := m.enterStoppingOnce(op.id, op.generation, intent, ""); err != nil &&
				!errors.Is(err, ErrLifecycleAlreadyTerminal) &&
				!errors.Is(err, ErrStaleLifecycleGeneration) {
				if !errors.Is(err, ErrInvalidLifecycleTransition) {
					return err
				}
				// A concurrent teardown / Stop may have committed stopping
				// with a different intent (valid or empty park) while this
				// Start cancel was in flight. Persisted intent wins: fall
				// through to cancel and bounded handover below (never retry
				// its failed attempt from this join). Non-stopping states
				// and unreadable records surface structured 409.
				inst, gerr := m.Get(op.id)
				if gerr != nil {
					return err
				}
				if st, perr := ParseStatus(inst.Status); perr != nil || st != StatusStopping {
					return &InvalidInstanceStateError{ID: op.id, Status: inst.Status}
				}
			}
		}
	}
	op.cancelOp()
	select {
	case <-op.done:
		// done means Start handover ended (the Start owner already waited
		// on the first reclaim attempt for any late handle). Report THAT
		// attempt's outcome — never send retryCh here, which would
		// turn a first Kind.Stop failure into an unrequested second
		// signal (PLAN §2.3: only an explicit Stop retry after a
		// failed attempt starts the next sequence).
		if sop := m.lookupStop(op.id); sop != nil {
			return m.waitFirstAttemptBounded(sop, m.stopWaitBound)
		}
		if inst, gerr := m.Get(op.id); gerr == nil {
			if st, perr := ParseStatus(inst.Status); perr == nil && st == StatusStopping {
				intent := TerminationIntent(inst.TerminationIntent)
				m.mu.Lock()
				ri, ok := m.running[op.id]
				m.mu.Unlock()
				if ok && ri != nil && ri.generation == op.generation {
					// Handle registered and handover ended: run through
					// stopOperation (k.Status-gated) for both valid intent
					// and empty-intent exit park.
					sop, serr := m.ensureReclaimOnCurrentRecord(op.id, op.generation, ri.handle, ri, intent, "")
					if serr != nil {
						return serr
					}
					return m.waitFirstAttemptBounded(sop, m.stopWaitBound)
				}
				if !intent.IsValid() {
					// op.done closed (no late handle can still come from
					// startOperation) and no handle registered: pure
					// exit-persist convergence is safe now.
					return m.convergeParkedStoppingExit(op.id)
				}
			}
		}
		return nil
	case <-time.After(bound):
		return ErrStopInProgress
	}
}

// intentForStop derives the persisted intent for a Stop claim from
// the current record: starting → start_cancel, stopping → the
// persisted intent, anything else → user_stop.
func (m *Manager) intentForStop(id string) (TerminationIntent, error) {
	inst, err := m.Get(id)
	if err != nil {
		return TerminationIntentUserStop, nil
	}
	switch st, perr := ParseStatus(inst.Status); {
	case perr == nil && st == StatusStarting:
		return TerminationIntentStartCancel, nil
	case perr == nil && st == StatusStopping:
		if intent := TerminationIntent(inst.TerminationIntent); intent.IsValid() {
			return intent, nil
		}
		return TerminationIntentUserStop, nil
	default:
		return TerminationIntentUserStop, nil
	}
}

// stopAttempt is one sequenced teardown attempt inside a
// stopOperation. done closes when the attempt finishes; err carries
// the Kind.Stop / finalize outcome (nil on success).
type stopAttempt struct {
	seq  int
	done chan struct{}
	err  error
}

func (a *stopAttempt) isDone() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// stopOperation is the single background teardown owner for one
// generation. Its overall done closes only at a trusted terminal
// state; attempts are sequenced and only an explicit Stop/retry
// signal starts the next one after a failure.
type stopOperation struct {
	id         string
	generation uint64
	handle     Handle
	intent     TerminationIntent
	reason     string
	ri         *runningInstance
	// needsPersist: the stopping persist has not landed yet; the
	// first attempt must retry it before any signal (R6).
	needsPersist bool
	// finishOnce makes closing done, registry removal, cancel and
	// resource cleanup exactly-once across the attempt-success
	// path and the finalize-persistence retry path (D-R8).
	finishOnce sync.Once
	// ownerExited is closed when runStopOperation returns.
	ownerExited chan struct{}

	mu      sync.Mutex
	current *stopAttempt
	waiters []chan struct{}
	// inFlightWaiters counts joiners blocked on the current attempt
	// (test rendezvous only).
	inFlightWaiters int

	retryCh chan struct{} // buffered 1: one pending retry signal
	done    chan struct{} // overall, closed at terminal
}

func (op *stopOperation) doneClosed() bool {
	select {
	case <-op.done:
		return true
	default:
		return false
	}
}

// ensureStopOperation returns the unique stopOperation for
// {id, generation}, spawning its owner goroutine on first claim.
func (m *Manager) ensureStopOperation(id string, generation uint64, handle Handle, intent TerminationIntent, reason string, ri *runningInstance, needsPersist bool) (*stopOperation, bool, error) {
	m.mu.Lock()
	if existing, ok := m.stops[id]; ok {
		m.mu.Unlock()
		return existing, false, nil
	}
	if m.stops == nil {
		m.stops = map[string]*stopOperation{}
	}
	op := &stopOperation{
		id: id, generation: generation, handle: handle,
		intent: intent, reason: reason, ri: ri, needsPersist: needsPersist,
		retryCh: make(chan struct{}, 1), done: make(chan struct{}),
		ownerExited: make(chan struct{}),
	}
	m.stops[id] = op
	m.mu.Unlock()
	go m.runStopOperation(op)
	return op, true, nil
}

// joinStopOperation waits on the current attempt and returns its
// result, bounded by stopWaitBound: a public caller that times out
// gets ErrStopInProgress while the background owner continues.
// Only a caller that arrives after an attempt has already failed
// signals the owner for the next attempt; concurrent callers
// arriving during an attempt all wait on that same attempt and
// never trigger a retry by themselves.
func (m *Manager) joinStopOperation(op *stopOperation) error {
	return m.joinStopOperationBounded(op, m.stopWaitBound)
}

func (m *Manager) joinStopOperationBounded(op *stopOperation, bound time.Duration) error {
	if bound <= 0 {
		bound = time.Second
	}
	timer := time.NewTimer(bound)
	defer timer.Stop()
	waitDone := func(done <-chan struct{}) (bool, error) {
		select {
		case <-done:
			return true, nil
		case <-timer.C:
			return false, ErrStopInProgress
		}
	}
	for {
		op.mu.Lock()
		if op.doneClosed() {
			op.mu.Unlock()
			return nil
		}
		cur := op.current
		if cur == nil {
			w := make(chan struct{})
			op.waiters = append(op.waiters, w)
			op.mu.Unlock()
			if ok, err := waitDone(w); !ok {
				return err
			}
			continue
		}
		if !cur.isDone() {
			op.inFlightWaiters++
			op.mu.Unlock()
			_, werr := waitDone(cur.done)
			op.mu.Lock()
			op.inFlightWaiters--
			op.mu.Unlock()
			if werr != nil {
				return werr
			}
			return cur.err
		}
		if cur.err == nil {
			op.mu.Unlock()
			if ok, err := waitDone(op.done); !ok {
				return err
			}
			return nil
		}
		w := make(chan struct{})
		op.waiters = append(op.waiters, w)
		op.mu.Unlock()
		select {
		case op.retryCh <- struct{}{}:
		default:
		}
		if ok, err := waitDone(w); !ok {
			return err
		}
	}
}

// joinStopOperationSingleRetry waits for the current attempt to
// settle, then — only if it failed — signals op.retryCh exactly
// once and waits for that single retry attempt to settle, all
// under one bound. Unlike joinStopOperationBounded it never
// loops: a second failure is returned as-is instead of spawning
// a third sequence, so a shutdown sweep issues at most one
// retry per instance regardless of how small the bound is
// relative to the driver's teardown time. (att.err is written
// before close(att.done), so reading it after done closes is
// safe without a lock.)
func (m *Manager) joinStopOperationSingleRetry(op *stopOperation, bound time.Duration) error {
	if bound <= 0 {
		bound = time.Second
	}
	deadline := time.Now().Add(bound)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	waitDone := func(done <-chan struct{}) (bool, error) {
		select {
		case <-done:
			return true, nil
		case <-timer.C:
			return false, ErrStopInProgress
		}
	}
	// Settle the current attempt without signalling a retry.
	var firstErr error
	for {
		op.mu.Lock()
		if op.doneClosed() {
			op.mu.Unlock()
			return nil
		}
		cur := op.current
		if cur == nil {
			w := make(chan struct{})
			op.waiters = append(op.waiters, w)
			op.mu.Unlock()
			if ok, err := waitDone(w); !ok {
				return err
			}
			continue
		}
		if !cur.isDone() {
			op.mu.Unlock()
			if ok, err := waitDone(cur.done); !ok {
				return err
			}
			firstErr = cur.err
		} else {
			firstErr = cur.err
			op.mu.Unlock()
		}
		break
	}
	if firstErr == nil {
		if ok, err := waitDone(op.done); !ok {
			return err
		}
		return nil
	}
	// Signal exactly one retry, then wait for that attempt only.
	// The owner sets op.current before waking waiters, so once
	// the waiter fires the retry attempt is the current one.
	op.mu.Lock()
	w := make(chan struct{})
	op.waiters = append(op.waiters, w)
	op.mu.Unlock()
	select {
	case op.retryCh <- struct{}{}:
	default:
	}
	if ok, err := waitDone(w); !ok {
		return err
	}
	for {
		op.mu.Lock()
		cur := op.current
		if cur == nil {
			op.mu.Unlock()
			if time.Now().After(deadline) {
				return ErrStopInProgress
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		op.mu.Unlock()
		if ok, err := waitDone(cur.done); !ok {
			return err
		}
		return cur.err
	}
}

// waitFirstAttempt blocks until the first attempt of a freshly
// claimed stopOperation finishes and returns its error. Used by the
// Start owner reclaiming a late handle: it must not wait for a
// retry that only an explicit Stop can trigger.
func (m *Manager) waitFirstAttempt(op *stopOperation) error {
	for {
		op.mu.Lock()
		if cur := op.current; cur != nil {
			op.mu.Unlock()
			<-cur.done
			return cur.err
		}
		w := make(chan struct{})
		op.waiters = append(op.waiters, w)
		op.mu.Unlock()
		<-w
	}
}

// waitFirstAttemptBounded is the public-call wait on the first
// attempt: timeout returns ErrStopInProgress, the owner continues.
// The bound is a parameter (public paths pass m.stopWaitBound;
// shutdown passes the remaining shared deadline) so the wait
// machinery stays single-sourced.
func (m *Manager) waitFirstAttemptBounded(op *stopOperation, bound time.Duration) error {
	if bound <= 0 {
		bound = time.Second
	}
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		op.mu.Lock()
		if cur := op.current; cur != nil {
			op.mu.Unlock()
			select {
			case <-cur.done:
				return cur.err
			case <-timer.C:
				return ErrStopInProgress
			}
		}
		w := make(chan struct{})
		op.waiters = append(op.waiters, w)
		op.mu.Unlock()
		select {
		case <-w:
		case <-timer.C:
			return ErrStopInProgress
		}
	}
}

func (m *Manager) runStopOperation(op *stopOperation) {
	defer close(op.ownerExited)
	for seq := 1; ; seq++ {
		att := &stopAttempt{seq: seq, done: make(chan struct{})}
		op.mu.Lock()
		op.current = att
		waiters := op.waiters
		op.waiters = nil
		op.mu.Unlock()
		for _, w := range waiters {
			close(w)
		}
		err := m.runStopAttempt(op, att)
		if err == nil && op.ri != nil {
			// Join the lifecycle watcher BEFORE closing the
			// attempt: Stop must not return while the watcher
			// is still alive and writing to the store (F1).
			op.ri.cancel()
			op.ri.wg.Wait()
		}
		att.err = err
		close(att.done)
		if err == nil {
			m.finishStopOperation(op)
			return
		}
		// Failed attempt: retain the operation and handle; only an
		// explicit retry signal starts the next sequence (or the
		// finalize-persistence retry owner finishes us, R8).
		select {
		case <-op.retryCh:
		case <-op.done:
			return
		}
	}
}

// runStopAttempt performs one attempt outside every lock: first
// check the exit fact (an already-dead process needs only cleanup
// and final persistence, never another signal), then Kind.Stop,
// then finalize by the persisted intent.
func (m *Manager) runStopAttempt(op *stopOperation, att *stopAttempt) error {
	if op.needsPersist {
		if err := m.enterStoppingOnce(op.id, op.generation, op.intent, op.reason); err != nil {
			m.recordStopFailure(op, err)
			return err
		}
		op.needsPersist = false
	}
	k, err := m.Registry.Get(op.handle.KindName)
	if err != nil {
		// No kind is registered for this handle: nothing can be
		// signalled, so finalize by intent (the old Stop behaviour
		// for unregistered kinds) rather than wedging in stopping.
		return m.finalizeStopAttempt(op)
	}
	if st, _ := k.Status(op.handle); st == StatusExited || st == StatusStopped {
		return m.finalizeStopAttempt(op)
	}
	// Every attempt that is about to signal must first persist-clear
	// StopAttemptFailed: a retry joining an existing stopOperation
	// does not re-enter stopping, so without this the flag set by
	// the failed attempt would stay visible for the whole retry.
	// A clear failure ends the attempt with no signal and leaves
	// the persisted flag untouched for the next attempt.
	if err := m.clearStopAttemptFailed(op); err != nil {
		return err
	}
	if err := k.Stop(op.handle, m.stopGraceSeconds); err != nil {
		m.recordStopFailure(op, err)
		return err
	}
	return m.finalizeStopAttempt(op)
}

func (m *Manager) finalizeStopAttempt(op *stopOperation) error {
	// Exit-persist park: a stopping record with empty/invalid persisted
	// intent cannot be resolved by arbitrateStatus (ResolveStoppingExit("")
	// returns an error and ensureFinalizeRetry would retry it forever).
	// Persist via writeExitDirect instead — it lands exited for an empty
	// intent park, or resolves by intent if a valid one was committed
	// meanwhile, and clears StopAttemptFailed on success.
	if inst, gerr := m.Get(op.id); gerr == nil {
		if st, perr := ParseStatus(inst.Status); perr == nil && st == StatusStopping && !TerminationIntent(inst.TerminationIntent).IsValid() {
			return m.finalizeParkedExitPersist(op, inst.ExitCode)
		}
	}
	fallback := StatusStopped
	if op.intent == TerminationIntentFailureTeardown {
		fallback = StatusFailed
	}
	if err := m.finalizeTerminal(op.id, op.generation, fallback, ""); err != nil {
		if errors.Is(err, ErrLifecycleAlreadyTerminal) || errors.Is(err, ErrStaleLifecycleGeneration) {
			return nil
		}
		// Process already reclaimed (or exit fact already seen):
		// only the final persist failed. Hand it to the unique
		// persistence-retry owner; it must not signal again.
		m.ensureFinalizeRetry(op, fallback)
		m.recordStopFailure(op, err)
		return err
	}
	return nil
}

// ensureFinalizeRetry retries only the final terminal persist for
// a stopOperation whose signal phase already completed.
func (m *Manager) ensureFinalizeRetry(op *stopOperation, fallback Status) {
	m.ensurePersistRetry(op.id, op.generation, func() error {
		if !m.generationMatches(op.id, op.generation) {
			return nil
		}
		if err := m.finalizeTerminal(op.id, op.generation, fallback, ""); err != nil {
			if errors.Is(err, ErrLifecycleAlreadyTerminal) || errors.Is(err, ErrStaleLifecycleGeneration) {
				m.finishStopOperation(op)
				return nil
			}
			return err
		}
		m.finishStopOperation(op)
		return nil
	})
}

// finalizeParkedExitPersist persists the terminal exit row for a
// stopping record that carries the empty-intent park placeholder.
// A failed persist leaves StopAttemptFailed untouched (false on exit
// parks — it is not a failed stop-attempt signal) and merges into the
// single persistence-retry owner, which calls finishStopOperation once
// the write lands. Success returns nil so runStopOperation joins the
// watcher (if any) and runs finishStopOperation itself.
func (m *Manager) finalizeParkedExitPersist(op *stopOperation, exitCode int) error {
	writeExit := func() error {
		err := m.writeExitDirect(op.id, op.generation, exitCode)
		if errors.Is(err, ErrLifecycleAlreadyTerminal) || errors.Is(err, ErrStaleLifecycleGeneration) ||
			errors.Is(err, ErrInstanceNotFound) {
			return nil // already terminal / dropped by another path
		}
		return err
	}
	err := writeExit()
	if err == nil {
		m.closeDoneFor(op.id, op.generation)
		return nil
	}
	if errors.Is(err, ErrInvalidLifecycleTransition) {
		return err // non-retryable source state; never loop on it
	}
	m.logf("lifecycle: exit-park finalize persist failed id=%s: %v", op.id, err)
	m.ensurePersistRetry(op.id, op.generation, func() error {
		if !m.generationMatches(op.id, op.generation) {
			return nil
		}
		if err := writeExit(); err != nil {
			if errors.Is(err, ErrInvalidLifecycleTransition) {
				return nil
			}
			return err
		}
		m.finishStopOperation(op)
		return nil
	})
	return err
}

// clearStopAttemptFailed persist-clears StopAttemptFailed before an
// attempt signals, gated on the record still being stopping with
// this operation's termination_intent. A no-op when the flag is
// already clear (the common first-attempt path, where
// enterStoppingOnce already cleared it). A gated-out record or a
// persist failure returns an error so the attempt ends without a
// signal and the persisted flag is preserved.
func (m *Manager) clearStopAttemptFailed(op *stopOperation) error {
	inst, err := m.Get(op.id)
	if err != nil {
		return err
	}
	if !inst.StopAttemptFailed {
		return nil
	}
	return m.updateStore(op.id, func(inst *store.ManagedInstance) error {
		from, perr := ParseStatus(inst.Status)
		if perr != nil || from != StatusStopping || TerminationIntent(inst.TerminationIntent) != op.intent {
			return fmt.Errorf("stop attempt flag clear: not stopping with matching intent")
		}
		inst.StopAttemptFailed = false
		return nil
	})
}

// recordStopFailure keeps the record stopping with a visible
// last_error after a failed attempt. Best-effort: a persist error
// here must not mask the attempt error itself.
func (m *Manager) recordStopFailure(op *stopOperation, cause error) {
	_ = m.updateStore(op.id, func(inst *store.ManagedInstance) error {
		from, perr := ParseStatus(inst.Status)
		if perr != nil || from != StatusStopping || TerminationIntent(inst.TerminationIntent) != op.intent {
			return fmt.Errorf("not stopping with matching intent")
		}
		inst.LastError = cause.Error()
		inst.StopAttemptFailed = true
		return nil
	})
}

func (m *Manager) finishStopOperation(op *stopOperation) {
	op.finishOnce.Do(func() {
		close(op.done)
		m.mu.Lock()
		if cur, ok := m.stops[op.id]; ok && cur == op {
			delete(m.stops, op.id)
		}
		var ri *runningInstance
		if op.ri != nil {
			if cur, ok := m.running[op.id]; ok && cur == op.ri {
				delete(m.running, op.id)
			}
			ri = op.ri
		}
		m.mu.Unlock()
		if ri != nil {
			ri.cancel()
		}
		m.dropBuffer(op.id)
	})
}

// beginFailureTeardown enters stopping+failure_teardown (persisted
// before any signal) and claims the unique teardown owner. Used by
// ready timeout, poll failure facts and Publisher MarkFailed.
func (m *Manager) beginFailureTeardown(id string, generation uint64, handle Handle, reason string) (*stopOperation, error) {
	if err := m.enterStoppingOnce(id, generation, TerminationIntentFailureTeardown, reason); err != nil {
		return nil, err
	}
	var ri *runningInstance
	m.mu.Lock()
	if cur, ok := m.running[id]; ok && cur.generation == generation {
		ri = cur
	}
	m.mu.Unlock()
	op, _, err := m.ensureStopOperation(id, generation, handle, TerminationIntentFailureTeardown, reason, ri, false)
	return op, err
}

// reclaimLateHandle recovers a handle that Spawn returned after
// cancellation (or with an error while possibly alive): it is never
// published as running and never registered as a navigable proxy.
// The Start owner waits only for the first teardown attempt; a
// failed attempt leaves the stopOperation for explicit retry.
// ensureReclaimOnCurrentRecord hands a non-zero handle to the unique
// stopOperation for id, choosing intent/needsPersist from the CURRENT
// persisted record so the handle is never dropped and persist never
// collides with an already-written stopping intent:
//   - stopping (valid intent): that persisted intent, needsPersist=false
//   - stopping (empty/invalid intent, exit-persist park): intent="", needsPersist=false
//     (runStopAttempt checks k.Status(handle) first — already-exited handle
//     skips Kind.Stop and lands via writeExitDirect; live handle is stopped)
//   - already terminal: needsPersist=false with persisted intent — a live
//     handle still gets Kind.Stop, an exited handle finishes with no signal
//     and finalizeTerminal is a no-op on terminal records
//   - any other non-terminal state: fallbackIntent with needsPersist=true
//     (initial stopping persist must land before any signal).
func (m *Manager) ensureReclaimOnCurrentRecord(id string, generation uint64, handle Handle, ri *runningInstance, fallbackIntent TerminationIntent, reason string) (*stopOperation, error) {
	intent := fallbackIntent
	needsPersist := true
	if cur, gerr := m.Get(id); gerr == nil {
		if st, perr := ParseStatus(cur.Status); perr == nil {
			if st == StatusStopping || IsTerminal(st) {
				intent = TerminationIntent(cur.TerminationIntent)
				needsPersist = false
			}
		}
	}
	sop, _, err := m.ensureStopOperation(id, generation, handle, intent, reason, ri, needsPersist)
	return sop, err
}

func (m *Manager) reclaimLateHandle(inst store.ManagedInstance, op *startOperation, handle Handle, returnErr error) (store.ManagedInstance, error) {
	intent := TerminationIntentFailureTeardown
	reason := ""
	if returnErr != nil {
		reason = returnErr.Error()
	}
	if op.isCancelled() {
		intent = TerminationIntentStartCancel
		if reason == "" {
			reason = "startup cancelled"
		}
	}
	if err := m.enterStoppingOnce(inst.ID, op.generation, intent, reason); err != nil {
		if errors.Is(err, ErrLifecycleAlreadyTerminal) {
			// The store row is already terminal, but we are holding a
			// non-zero handle: never drop a possibly-live process here.
			// stopOperation checks k.Status(handle) — skips Kind.Stop if
			// the process really exited, signals and reclaims if it is
			// still alive — and leaves the terminal status untouched.
			if handle.Unwrap() != nil {
				if sop, serr := m.ensureReclaimOnCurrentRecord(inst.ID, op.generation, handle, nil, intent, reason); serr == nil {
					_ = m.waitFirstAttempt(sop)
				}
			}
			op.complete(m)
			return inst, returnErr
		}
		if errors.Is(err, ErrStaleLifecycleGeneration) {
			op.complete(m)
			return inst, returnErr
		}
		// Record is already stopping with a different intent — either a
		// different valid intent (failure_teardown vs start_cancel) or the
		// empty-intent exit-park placeholder. Persisted intent wins and
		// stopping is already durable: adopt via stopOperation with
		// needsPersist=false (never retry a mismatched persist loop, never
		// map an empty park intent to a fresh enterStoppingOnce signal).
		if errors.Is(err, ErrInvalidLifecycleTransition) {
			if cur, gerr := m.Get(inst.ID); gerr == nil {
				if st, perr := ParseStatus(cur.Status); perr == nil && st == StatusStopping {
					sop, serr := m.ensureReclaimOnCurrentRecord(inst.ID, op.generation, handle, nil, intent, reason)
					if serr == nil {
						_ = m.waitFirstAttempt(sop)
					}
					op.complete(m)
					return inst, returnErr
				}
			}
		}
		// Persist failed: retain the handle in a stopOperation
		// that retries the persist before any signal, so a later
		// Stop can persist first and reclaim second. No direct
		// signal fallback, no starting record left ownerless.
		sop, _, serr := m.ensureStopOperation(inst.ID, op.generation, handle, intent, reason, nil, true)
		if serr == nil {
			_ = m.waitFirstAttempt(sop)
		}
		op.complete(m)
		return inst, returnErr
	}
	sop, _, err := m.ensureStopOperation(inst.ID, op.generation, handle, intent, reason, nil, false)
	if err != nil {
		op.complete(m)
		return inst, returnErr
	}
	_ = m.waitFirstAttempt(sop)
	op.complete(m)
	return inst, returnErr
}

// persistRetryOwner is the single per-generation owner that retries
// a final-state persist that failed after the process fact was
// known. Other callbacks supplement facts only; they never spawn a
// second retry loop. Backoff is bounded (100ms → 2s).
type persistRetryOwner struct {
	id         string
	generation uint64
	done       chan struct{}

	mu        sync.Mutex
	jobs      []*persistRetryJob
	finishing bool
}

type persistRetryJob struct {
	attempt func() error
}

func (m *Manager) ensurePersistRetry(id string, generation uint64, attempt func() error) {
	job := &persistRetryJob{attempt: attempt}
	m.mu.Lock()
	if owner, ok := m.persistOwners[id]; ok {
		owner.mu.Lock()
		if !owner.finishing {
			// Merge: append the new final-state target to the
			// single owner instead of discarding it.
			owner.jobs = append(owner.jobs, job)
			owner.mu.Unlock()
			m.mu.Unlock()
			return
		}
		owner.mu.Unlock()
		// Owner is exiting: fall through and create a fresh owner.
	}
	if m.persistOwners == nil {
		m.persistOwners = map[string]*persistRetryOwner{}
	}
	owner := &persistRetryOwner{id: id, generation: generation, done: make(chan struct{})}
	owner.jobs = []*persistRetryJob{job}
	m.persistOwners[id] = owner
	m.mu.Unlock()
	go m.runPersistRetry(owner)
}

func (m *Manager) runPersistRetry(owner *persistRetryOwner) {
	defer func() {
		close(owner.done)
		m.mu.Lock()
		if cur, ok := m.persistOwners[owner.id]; ok && cur == owner {
			delete(m.persistOwners, owner.id)
		}
		m.mu.Unlock()
	}()
	sleep := time.Sleep
	if m.persistRetrySleep != nil {
		sleep = m.persistRetrySleep
	}
	backoff := 100 * time.Millisecond
	for {
		sleep(backoff)
		if backoff < 2*time.Second {
			backoff *= 2
			if backoff > 2*time.Second {
				backoff = 2 * time.Second
			}
		}
		owner.mu.Lock()
		jobs := owner.jobs
		owner.jobs = nil
		owner.mu.Unlock()
		// Newest first: a later exit target supersedes an older
		// finalize target for the same record (P3-A). True swap
		// reversal — in-place assignment would duplicate/lose jobs.
		for i, j := 0, len(jobs)-1; i < j; i, j = i+1, j-1 {
			jobs[i], jobs[j] = jobs[j], jobs[i]
		}
		var failed []*persistRetryJob
		for _, job := range jobs {
			if err := job.attempt(); err != nil {
				failed = append(failed, job)
			}
		}
		owner.mu.Lock()
		owner.jobs = append(failed, owner.jobs...)
		if len(owner.jobs) == 0 {
			// Exit only under the lock, re-checking jobs:
			// appends and exiting are one protocol (P3-B).
			owner.finishing = true
			owner.mu.Unlock()
			return
		}
		owner.mu.Unlock()
	}
}
