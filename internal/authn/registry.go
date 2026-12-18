package authn

// This file adds the connection registry and the atomic revocation fan-out on
// top of the T10 snapshot/generation state machine (PLAN §5.A 第 4–5 条,
// §2.2 第 6–7 条). No poller and no HTTP transport lives here: Refresh
// (T10/T12) is the only publisher of revocations, and T13/T14 are the callers
// that bind a session to a generation and supply the hook.
//
// T17 adds the optional per-connection expiry and its expiry timer to this
// same ledger (PLAN §5.F 第 4 条, §2.5 第 6 条). That choice is deliberate:
// the expiry deadline, the generation, the hook and the detach latch all live
// under the one mutex, so "revoked at the same instant it expires" is decided
// by the same single exclusion domain that already decides "revoke then
// register" — there is no second ledger to reconcile and no second goroutine
// polling for it. Expiry scheduling is one armed timer per expiring connection
// plus one recheck against the injected Clock at fire time; it is not a
// poller, reads no file, and never touches a connection registered without an
// expiry (§2.2 第 4 条, §2.5 第 6 条).
//
// The design keeps exactly one mutex — Revocation.mu — as the single exclusion
// domain for three decisions that must never be observed half-applied:
//
//   - Register: compare the caller's generation against the live generation and
//     insert, or reject. Both happen inside the lock, so a registration of an
//     already revoked generation can never slip into the ledger and then wait
//     for a "catch-up kick" that may already have run (§2.2 第 7 条 不漏断).
//   - Revoke publish: on a generation bump the ledger entries of every older
//     generation are detached inside the lock, so each connection is selected
//     exactly once no matter how registrations, unregistrations and further
//     bumps interleave.
//   - Unregister: detach a live entry, idempotently, so a normal disconnect,
//     a revocation and a later Shutdown can race freely without a second close.
//
// The collected hooks are then invoked outside the lock (§2.2 第 6 条), which
// is why RevokeHook is documented as non-blocking: nothing in this package may
// hold the daemon-wide authority lock while running caller code. Fan-out order
// is deliberately unspecified — no test and no caller may depend on it.
//
// Nothing here stores, returns or prints a token: the ledger keys are opaque
// registration IDs and the diagnostics type carries generations and counters
// only (arbitration F5). Registration therefore has no String()/GoString().

import (
	"errors"
	"fmt"
	"time"
)

// Registration errors returned by Register. They are safe to log: they name
// generations and nothing else.
var (
	// ErrNoCloseHook is returned when Register is called with a nil hook. An
	// unrevocable registration would be a silent leak, so it is rejected rather
	// than silently tolerated.
	ErrNoCloseHook = errors.New("authn: connection registration requires a revoke hook")

	// ErrStaleGeneration is returned when the generation a connection wants to
	// register at has already been revoked. The registration is refused before
	// it enters the ledger, so the caller must fail the handshake (401) or
	// re-authenticate instead of relying on a later kick.
	ErrStaleGeneration = errors.New("authn: connection generation is already revoked")

	// ErrFutureGeneration is returned when the supplied generation is ahead of
	// the authority generation, i.e. the caller read a state this authority
	// never published. It indicates a caller bug (a token source that is not
	// this Revocation) and is refused rather than guessed at.
	ErrFutureGeneration = errors.New("authn: connection generation is ahead of the authority generation")

	// ErrRegistryStopped is returned by RegisterExpiring after Stop has quiesced
	// this authority's expiry scheduler. Arming a timer that can never fire would
	// hand the caller a session that is silently immortal, so the registration is
	// refused instead of tolerated. Plain Register is never refused this way: a
	// master-token connection carries no expiry and no timer, so the T11
	// revocation semantics it depends on stay exactly as they were (T17 卡).
	ErrRegistryStopped = errors.New("authn: expiry scheduler is stopped, expiring registrations are refused")
)

// DisconnectReason is the token-free cause recorded when a registration is
// detached and notified (PLAN §5.F 第 4 条, §2.5 第 6 条).
//
// The two terminal reasons are deliberately distinct: a token rotation must be
// reported as revoked and a cookie/lease deadline as expired, because the TTY
// close reason and the log line differ (§2.2 第 5 条). An expiry never reuses
// the revoked reason, and a revocation never reuses the expired one; whichever
// path detaches the entry first owns the reason, which is why a connection that
// races both reports exactly one of them.
type DisconnectReason uint8

const (
	// ReasonNone means the registration is still live, or was detached by its own
	// Unregister — a normal disconnect, which is not an authority decision and
	// therefore has no reason to report.
	ReasonNone DisconnectReason = iota

	// ReasonRevoked is the T11 reason: the generation was bumped by a successful
	// Refresh, i.e. the master token changed.
	ReasonRevoked

	// ReasonExpired is the T17 reason: the injected clock reached the
	// registration's absolute expiry.
	ReasonExpired
)

// String names the reason for a log line. It can never carry a token, an
// audience or a peer.
func (d DisconnectReason) String() string {
	switch d {
	case ReasonRevoked:
		return "revoked"
	case ReasonExpired:
		return "expired"
	default:
		return "none"
	}
}

// CloseReason is the authoritative wording of the TTY close reason for this
// DisconnectReason: "authentication revoked" / "authentication expired" (PLAN
// §2.2 第 5 条, §2.5 第 6 条), and the empty string for ReasonNone so a
// normal disconnect cannot be mistaken for an authority decision. T20 uses this
// instead of hand-rolling the phrase.
func (d DisconnectReason) CloseReason() string {
	if d == ReasonNone {
		return ""
	}
	return "authentication " + d.String()
}

// timerSource is the timer seam of the expiry scheduler, the sibling of the
// poller's tickSource and of the Clock seam in lease.go.
//
// A factory, and not just a Clock, is required: a Clock alone cannot schedule
// anything, and the only way to turn a Clock into a schedule is a goroutine
// that polls it — exactly the second poller §2.2 第 4 条 and the T17 card
// forbid. So each expiring registration arms exactly one timer through this
// seam, and the fired callback re-reads the *same* injected Clock to decide
// whether the deadline really has been reached (§5.F 第 4 条). A fake factory
// plus a fake clock lets a test drive an early fire, a boundary fire and a
// clock jump by hand, and count every arm and stop, which is what makes the
// no-leak and Stop/join claims observable rather than aspirational.
//
// The returned stop function must be safe to call exactly once per arm and must
// not wait for a callback that is already running, mirroring time.Timer.Stop.
// That is what lets a revoke hook call Registration.Unregister or Revocation.Stop
// from inside itself: the detach it performs reaches for this same stop function,
// and waiting for the running callback would self-join (pinned by
// TestExpiryHookMayUnregisterAndStopWithoutSelfJoining).
type timerSource func(delay time.Duration, fire func()) (stop func())

// newSystemTimer is the production timerSource: a func-based one-shot timer.
//
// AfterFunc, not NewTimer, is the correct primitive for a callback seam (T17
// arbitration C1). A chan-based NewTimer would leave the armed channel unread,
// because nothing in this package may block waiting on it, and the only way to
// consume it is a goroutine parked on t.C per connection — a resident goroutine
// per session, which is exactly the footprint §2.2 第 4 条 and the T17 card
// forbid. AfterFunc creates its goroutine only when the deadline arrives and
// that goroutine exits when the callback returns, so an armed registry owns no
// goroutine at all, and its Stop stays callable from inside the callback (see
// timerSource): on Go 1.23+ stopping a func-based timer neither waits for the
// running f nor requires the caller to drain anything.
func newSystemTimer(delay time.Duration, fire func()) func() {
	if fire == nil {
		return func() {}
	}
	t := time.AfterFunc(delay, fire)
	// The bool is deliberately dropped: a timer that already fired has nothing
	// left to cancel, and this ledger accounts arms and stops, not outcomes.
	return func() { t.Stop() }
}

// RevokeHook terminates one connection whose generation was revoked.
//
// The contract is a hard requirement of PLAN §2.2 第 6 条 and §5.A 第 4 条,
// because hooks run outside the authority mutex but inside the revocation
// publish of a 1-second poller tick:
//
//   - Non-blocking: closing a channel, cancelling a context or an idempotent
//     Close of an in-memory handle. Never a blocking network write, never a
//     wait for the client, never an instance Manager/Stop call. The daemon
//     must keep answering requests while a peer is slow or dead.
//   - Idempotent: invoked at most once per registration and never again after
//     Unregister, so the underlying close must itself tolerate being called
//     once here and once more from a normal disconnect path.
//   - Token-free: the hook closes over whatever transport handle it needs, but
//     must not log or embed the master token; a panicking hook is recovered and
//     counted, and its panic value is deliberately never printed (T11 F5).
//
// Fan-out order across connections is unspecified.
type RevokeHook func()

// Registration is the handle returned by Revocation.Register and the token
// required to unregister the same connection again.
//
// The mutable field (revoked) is guarded by the owning Revocation's mutex. The
// immutable fields are written once before the handle becomes visible through
// the ledger, so reading them without the lock is safe only for a handle the
// caller obtained from Register.
type Registration struct {
	owner *Revocation
	id    uint64
	gen   uint64
	hook  RevokeHook

	// expiry is the absolute deadline of this connection, or the zero value when
	// it has none. It is immutable — written once before the handle becomes
	// visible, and never mutated afterwards — so a connection's deadline cannot
	// be extended by anything on the server: an ordinary request, a heartbeat or
	// a reschedule never moves it (§2.5 第 2/6 条). A reschedule only re-arms
	// the timer against this same fixed instant.
	expiry time.Time

	// notified is the single detach latch: it is set inside the mutex by
	// whichever authority decision detaches the entry, a generation revocation or
	// an expiry, and it is the structural reason a connection is notified at most
	// once even when both paths race (§5.F 第 4 条).
	//
	// reason records which of the two it was, so the terminal cause stays
	// distinguishable after the fact instead of being flattened into one
	// "revoked" bucket.
	notified bool
	reason   DisconnectReason

	// stopTimer stops the single armed timer of this registration, and is nil
	// while none is armed. Guarded by the owner's mutex; every arm is matched by
	// exactly one stop, which is what RegistryStats.TimersPending proves.
	stopTimer    func()
	timerPending bool
}

// ID returns the opaque registry identifier of this registration.
func (rg *Registration) ID() uint64 { return rg.id }

// Gen returns the generation the connection was registered at.
func (rg *Registration) Gen() uint64 { return rg.gen }

// Expiry returns the absolute deadline the connection was registered with, or
// the zero value for a connection that has none (a master-token connection,
// which is retired only by a generation bump). The value never moves.
func (rg *Registration) Expiry() time.Time {
	if rg == nil {
		return time.Time{}
	}
	return rg.expiry
}

// Revoked reports whether this registration has been revoked and notified by a
// generation bump. It stays false for one that expired instead, and for one that
// was unregistered normally before any authority decision happened, so callers
// can tell the three endings apart (T11 semantics unchanged; §5.F 第 4 条).
func (rg *Registration) Revoked() bool {
	owner := rg.owner
	if owner == nil {
		return false
	}
	owner.mu.RLock()
	defer owner.mu.RUnlock()
	return rg.notified && rg.reason == ReasonRevoked
}

// Expired reports whether this registration was retired by its own expiry
// deadline rather than by a revocation. It is the observable proof that an
// expiry never borrows the revoked reason.
func (rg *Registration) Expired() bool {
	owner := rg.owner
	if owner == nil {
		return false
	}
	owner.mu.RLock()
	defer owner.mu.RUnlock()
	return rg.notified && rg.reason == ReasonExpired
}

// Detached reports that the authority has already ended this connection for
// some reason — revoked or expired — and therefore notified its hook exactly
// once. A normal Unregister does not set it: a self-initiated disconnect was
// never an authority decision.
func (rg *Registration) Detached() bool {
	owner := rg.owner
	if owner == nil {
		return false
	}
	owner.mu.RLock()
	defer owner.mu.RUnlock()
	return rg.notified
}

// Reason returns the terminal DisconnectReason, or ReasonNone while the
// registration is still live or was disconnected by its own Unregister. It is
// the value a transport turns into its close reason; see CloseReason.
func (rg *Registration) Reason() DisconnectReason {
	owner := rg.owner
	if owner == nil {
		return ReasonNone
	}
	owner.mu.RLock()
	defer owner.mu.RUnlock()
	return rg.reason
}

// Unregister removes the registration, and is the symmetric counterpart of
// Register (PLAN §5.A 第 5 条). It is idempotent: it returns true for the call
// that detached a live entry and false if the entry was already gone, because
// of an earlier Unregister or of a revocation that already notified it. It
// never invokes the revoke hook and never panics on a double call, so every
// teardown path — normal disconnect, revocation, daemon Shutdown — may call it.
//
// A nil handle is a no-op returning false; entries are matched by pointer, so a
// stale or foreign handle never detaches a local entry.
func (rg *Registration) Unregister() bool {
	if rg == nil || rg.owner == nil {
		return false
	}
	owner := rg.owner
	owner.mu.Lock()
	defer owner.mu.Unlock()
	return owner.conns.unregisterLocked(rg)
}

// RegistryStats is the token-free summary of the ledger, meant for log lines
// and diagnostics (arbitration F5: never log a Snapshot, log counts and
// generations instead).
type RegistryStats struct {
	// Live is the number of currently registered, not yet revoked connections.
	Live uint64

	// Registered is the total number of registrations ever accepted, so
	// Registered - Live - ... accounting stays auditable across a run.
	Registered uint64

	// Published is the total number of revoke hooks invoked so far. Repeating a
	// revocation leaves it unchanged, which is the observable proof of
	// idempotence.
	Published uint64

	// Panics is the number of revoke hooks that panicked and were recovered.
	// The panic values are never printed, because a hook closure could capture
	// credential material.
	Panics uint64

	// TimersPending is the number of armed expiry timers, i.e. expiry arms that
	// no stop has yet matched. It is 0 for a registry whose connections all have
	// no expiry, 0 once every expiring connection has been unregistered, revoked,
	// expired or stopped, and it is the leak counter T17 is judged by: arms and
	// stops are counted separately so a missing stop cannot hide.
	TimersPending uint64

	// Expired is the number of registrations retired by their expiry deadline.
	// It is a subset of Published, and it stays separate so that "N revoked"
	// never absorbs an expiry (§2.5 第 6 条).
	Expired uint64

	// Rescheduled is the number of timer callbacks that re-checked the injected
	// clock, found the deadline not yet reached, and re-armed the timer for the
	// remaining time. It counts the early-fire and clock-rewind handling of
	// §5.F 第 4 条; a reschedule never notifies, so Rescheduled can grow while
	// Expired stays 0.
	Rescheduled uint64
}

// registry is the connection ledger. Every method assumes the caller already
// holds the owning Revocation's mutex — that is the whole point of keeping one
// exclusion domain for registration, generation comparison and revocation.
type registry struct {
	// nextID is the allocation counter for opaque registration IDs.
	nextID uint64

	// live holds the not-yet-detached registrations by ID. It is created lazily
	// so a zero-value Revocation stays usable without a constructor change.
	live map[uint64]*Registration

	registered uint64
	published  uint64
	panics     uint64

	// --- T17 expiry scheduling (PLAN §5.F 第 4 条) -------------------------
	//
	// clock and newTimer are the two injected seams. Both default to production
	// values (SystemClock, newSystemTimer) and are replaced only by the test
	// constructor newWithTiming, so no caller outside this package can move the
	// daemon's expiry clock. They are read exclusively under the owning mutex,
	// which is also the domain every expiry decision is made in.
	clock    Clock
	newTimer timerSource

	// armed and timerStops count timer arms and their matching stops. Their
	// difference is the pending-timer gauge: it must return to 0 whenever no
	// expiring connection is live, which is the no-leak invariant.
	armed      uint64
	timerStops uint64

	expired     uint64
	rescheduled uint64

	// stopped latches true when Stop quiesces the scheduler: no further arm, no
	// further expiry publish.
	//
	// There is deliberately no separate join primitive here. Every expiry
	// decision — read the clock, check the ledger, take the latch — is taken
	// inside the owning mutex, so Stop is serialised against a callback that is
	// already running: whichever gets the lock first wins, and a callback that
	// gets it after Stop sees the stopped latch and publishes nothing. The only
	// work left outside the mutex is the hook, which is exactly the work Stop
	// does not own — the same boundary publishRevocation draws for Refresh.
	stopped bool
}

// armLocked arms (or re-arms) the single expiry timer of one registration for
// the time remaining until its fixed deadline, read from the injected clock.
//
// It stops any previously armed timer first, so a connection never has two
// timers outstanding: arm and stop are emitted as a matched pair. A deadline
// that is already in the past is armed with a zero delay rather than refused —
// the fired callback then re-reads the clock and publishes expired, which keeps
// one single path for "when does an expiry happen" instead of a second
// admission rule that could disagree with the first. Validating the deadline is
// the lease verifier's job (T15), not the ledger's.
//
// Returns false when there is nothing to schedule: no deadline, no scheduler
// seam, or a stopped registry.
func (rc *registry) armLocked(rg *Registration, now time.Time) bool {
	if rg == nil || rg.expiry.IsZero() || rc.stopped {
		return false
	}
	rc.stopTimerLocked(rg)

	delay := rg.expiry.Sub(now)
	if delay < 0 {
		delay = 0
	}
	owner := rg.owner
	fire := func() {
		if owner != nil {
			owner.expiryFired(rg)
		}
	}
	// A nil seam is the production default, so a zero-value registry — and every
	// authority built by New — arms real one-shot timers without any wiring.
	src := rc.newTimer
	if src == nil {
		src = newSystemTimer
	}
	stop := src(delay, fire)
	if stop == nil {
		stop = func() {}
	}
	rg.stopTimer = stop
	rg.timerPending = true
	rc.armed++
	return true
}

// stopTimerLocked stops the armed timer of one registration, at most once per
// arm. Every detach path funnels through it, so a revoked, unregistered,
// expired or stopped connection cannot leave a timer that would later wake up
// and find nothing to do (§5.F 第 4 条 "注销连接必须停止计时器"). The runtime
// stop runs inside the mutex on purpose: time.Timer.Stop never waits for a
// callback that already started, so it cannot invert the lock order with a
// callback that is trying to take this same mutex.
func (rc *registry) stopTimerLocked(rg *Registration) {
	if rg == nil || rg.stopTimer == nil {
		return
	}
	stop := rg.stopTimer
	rg.stopTimer = nil
	rg.timerPending = false
	rc.timerStops++
	stop()
}

// detachLocked ends one live registration with the given terminal reason: it
// sets the single notify latch, drops the ledger entry and stops the timer.
// It reports false when the entry was already gone or already notified, which
// is the reason a revocation and an expiry racing on one connection produce
// exactly one notification and exactly one reason — the loser sees false and
// publishes nothing.
func (rc *registry) detachLocked(rg *Registration, reason DisconnectReason) bool {
	if rg == nil || rg.notified {
		return false
	}
	if cur, ok := rc.live[rg.id]; !ok || cur != rg {
		return false
	}
	rg.notified = true
	rg.reason = reason
	delete(rc.live, rg.id)
	rc.stopTimerLocked(rg)
	return true
}

// entryLive reports whether this exact handle is still in the ledger. Guarded by
// the owning mutex; the pointer comparison makes a stale handle from an earlier
// generation of the same ID inert.
func (rc *registry) entryLive(rg *Registration) bool {
	if rg == nil {
		return false
	}
	cur, ok := rc.live[rg.id]
	return ok && cur == rg
}

// registerLocked compares the generation with the live generation and inserts on
// a match. The comparison and the insert are one atomic step with respect to
// revokeBeforeLocked, which is what makes "revoked first, then an old
// generation registers" impossible to mis-order.
//
// A zero expiry means "no expiry" and is the master-token path: no clock is
// read, no timer is armed, and a stopped scheduler does not refuse it, so the
// T11 behaviour of such a connection is bit-for-bit what it was before T17.
// A non-zero expiry is recorded immutably on the handle; arming its timer is
// the caller's next step inside the same critical section (registerAt).
func (rc *registry) registerLocked(owner *Revocation, gen, curGen uint64, hook RevokeHook, expiry time.Time) (*Registration, error) {
	switch {
	case hook == nil:
		return nil, ErrNoCloseHook
	case gen < curGen:
		return nil, fmt.Errorf("%w: connection gen %d, authority gen %d", ErrStaleGeneration, gen, curGen)
	case gen > curGen:
		return nil, fmt.Errorf("%w: connection gen %d, authority gen %d", ErrFutureGeneration, gen, curGen)
	case !expiry.IsZero() && rc.stopped:
		return nil, ErrRegistryStopped
	}

	if rc.live == nil {
		rc.live = make(map[uint64]*Registration)
	}
	rc.nextID++
	rg := &Registration{owner: owner, id: rc.nextID, gen: gen, hook: hook, expiry: expiry}
	rc.live[rg.id] = rg
	rc.registered++
	return rg, nil
}

// revokeBeforeLocked detaches every registration whose generation is older than
// gen and returns them in arbitrary order for the caller to notify outside the
// lock. Calling it twice with the same generation returns nothing the second
// time, which is the structural reason a repeated revocation cannot double
// close a connection.
//
// Expiry timers of detached entries are stopped by the same loop: a revoked
// connection must not leave a timer that would wake up later and publish an
// expired reason for a connection whose terminal cause was a revocation.
func (rc *registry) revokeBeforeLocked(gen uint64) []*Registration {
	var detached []*Registration
	for _, rg := range rc.live {
		if rg.gen >= gen {
			continue
		}
		if rc.detachLocked(rg, ReasonRevoked) {
			detached = append(detached, rg)
		}
	}
	return detached
}

// unregisterLocked detaches one registration, reporting whether it was live. It
// stops the registration's expiry timer, so a normal disconnect can never be
// followed by an expiry notification (§2.5 第 6 条): the entry is gone from the
// ledger and its timer is disarmed before this call returns.
func (rc *registry) unregisterLocked(rg *Registration) bool {
	if rg == nil {
		return false
	}
	if cur, ok := rc.live[rg.id]; !ok || cur != rg {
		return false
	}
	delete(rc.live, rg.id)
	rc.stopTimerLocked(rg)
	return true
}

// stats returns the current summary. Guarded by the owning mutex.
func (rc *registry) stats() RegistryStats {
	pending := rc.armed - rc.timerStops
	return RegistryStats{
		Live:          uint64(len(rc.live)),
		Registered:    rc.registered,
		Published:     rc.published,
		Panics:        rc.panics,
		TimersPending: pending,
		Expired:       rc.expired,
		Rescheduled:   rc.rescheduled,
	}
}

// Register binds a connection to the generation it was authenticated at and
// returns the handle for its symmetric Unregister.
//
// Callers pass the generation from Snapshot taken after their authentication
// (PLAN §5.B 第 2 条): since T13 (#139 §2.2) every path that passes a gate
// carries a real credential — the old empty-token pass-through is gone — so
// only authenticated connections bind here, and a later set-auth revokes
// exactly those; the loopback early-return path simply does not call
// Register.
//
// A generation that is already revoked is refused with ErrStaleGeneration
// inside the same critical section that would have inserted the entry, so the
// connection is never registered and then kicked (§2.2 第 7 条). The hook is
// invoked exactly once, outside this call's lock, when that generation is
// revoked; see RevokeHook for its non-blocking requirements.
func (r *Revocation) Register(gen uint64, hook RevokeHook) (*Registration, error) {
	return r.registerAt(gen, time.Time{}, hook)
}

// RegisterExpiring is the expiring variant of Register, and the seam T19 wires
// a cookie-session connection to (PLAN §5.F 第 4 条, §2.5 第 6 条): the caller
// passes the absolute expiry it verified in the lease, and the registry keeps a
// server-side timer for it so that a session ends at its deadline even while
// the daemon serves no traffic at all and the master token never changes.
//
// The generation contract is identical to Register — the same critical section
// compares generations, so a stale registration is still refused, never accepted
// and then kicked. On acceptance exactly one timer is armed for the remaining
// time read from the injected clock; nothing is read from the lease or the file
// system again, and the deadline itself never moves.
//
// A zero expiry is accepted and means "no expiry": it takes the plain Register
// path with no timer and no clock read. A deadline already in the past is not
// refused — the fired callback re-reads the clock and publishes expired
// promptly; refusing it here would put a second, possibly disagreeing answer
// to "is this expired" in the daemon. After Stop, an expiring registration is
// refused with ErrRegistryStopped, because a timer that can never fire would
// hand back an immortal session.
func (r *Revocation) RegisterExpiring(gen uint64, expiry time.Time, hook RevokeHook) (*Registration, error) {
	return r.registerAt(gen, expiry, hook)
}

// registerAt is the shared body of both registration entry points, so the two
// can never drift apart in their generation semantics.
func (r *Revocation) registerAt(gen uint64, expiry time.Time, hook RevokeHook) (*Registration, error) {
	r.mu.Lock()
	rg, err := r.conns.registerLocked(r, gen, r.state.authGen, hook, expiry)
	if err == nil && !expiry.IsZero() {
		// Arming happens in the same critical section as the insert, so there is
		// no window in which a live expiring registration has no timer to ever
		// fire it, and none in which a refused registration leaves a timer behind.
		r.conns.armLocked(rg, clockNow(r.conns.clock))
	}
	r.mu.Unlock()
	return rg, err
}

// expiryFired is the body behind every armed timer. It is the recheck of
// §5.F 第 4 条 made concrete: the timer is only a hint about when to look, and
// the injected Clock decides, so a system clock that jumped forwards or snapped
// backwards is answered by the same authority the lease verifier uses rather
// than by the runtime's monotonic notion of "the deadline passed".
//
// Three outcomes, all inside the mutex, then one publish outside it:
//
//   - Not live any more (unregistered, revoked, expired, or scheduler stopped):
//     publish nothing. This is why an early Unregister after a fire is already
//     safe and why a Stop leaves nothing to trigger.
//   - Clock before the deadline: re-arm for the remaining time and notify
//     nothing. This covers a spurious early fire and a clock that was rewound;
//     the deadline itself is untouched, so the re-arm is bounded by the same
//     fixed instant.
//   - Clock at or after the deadline: detach with ReasonExpired and publish.
//     detachLocked is the same latch the revocation path uses, so a revocation
//     that won the race detaches first and this path publishes nothing.
//
// The whole decision is taken inside the mutex, so it is serialised against
// Stop: a callback that gets the lock after Stop sees the stopped latch and
// publishes nothing, and one that got it before Stop has already committed to
// its own reason. Only the hook runs outside the lock, which is the same
// boundary T11 drew for publishRevocation.
func (r *Revocation) expiryFired(rg *Registration) {
	r.mu.Lock()

	var (
		detached []*Registration
		rearm    bool
	)
	switch {
	case r.conns.stopped:
	case !r.conns.entryLive(rg):
	default:
		now := clockNow(r.conns.clock)
		if now.Before(rg.expiry) {
			rearm = r.conns.armLocked(rg, now)
			if rearm {
				r.conns.rescheduled++
			}
		} else if r.conns.detachLocked(rg, ReasonExpired) {
			detached = append(detached, rg)
		}
	}
	r.mu.Unlock()

	if rearm {
		return
	}
	if len(detached) > 0 {
		r.publishExpiry(detached)
	}
}

// LiveRegistrations reports how many connections are currently registered. It
// is the token-free gauge for log lines such as "revoked N connections"
// (arbitration F5) and the convergence assertion target of the race matrix.
func (r *Revocation) LiveRegistrations() uint64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return uint64(len(r.conns.live))
}

// RegistryStats returns the token-free ledger summary.
func (r *Revocation) RegistryStats() RegistryStats {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.conns.stats()
}

// publishRevocation runs the detached hooks outside the authority mutex, once
// per registration, in unspecified order. A panicking hook is recovered so one
// misbehaving transport cannot abort the fan-out for the remaining connections,
// and its panic value is never printed.
//
// Delivery is at-most-once by construction: the registrations were removed from
// the ledger under the lock before this call, so there is nothing left to retry
// and no path that can invoke the same hook twice.
func (r *Revocation) publishRevocation(detached []*Registration) {
	if len(detached) == 0 {
		return
	}
	panics := runHooks(detached)

	r.mu.Lock()
	r.conns.published += uint64(len(detached))
	r.conns.panics += panics
	r.mu.Unlock()
}

// publishExpiry is the expiry twin of publishRevocation and deliberately shares
// its at-most-once machinery: the entries were detached through the same latch
// under the same mutex, so the only difference is which reason was recorded and
// which counter accounts for the fan-out (§5.F 第 4 条 "到期与撤销共用幂等断开").
// Expired is counted separately from Published's total precisely so that a
// consumer reporting "revoked N connections" cannot absorb an expiry into it.
func (r *Revocation) publishExpiry(detached []*Registration) {
	if len(detached) == 0 {
		return
	}
	panics := runHooks(detached)

	r.mu.Lock()
	r.conns.published += uint64(len(detached))
	r.conns.panics += panics
	r.conns.expired += uint64(len(detached))
	r.mu.Unlock()
}

// runHooks invokes one hook per registration, outside any lock, swallowing and
// counting panics without printing their values. Both publish paths use it, so
// the non-blocking/idempotent contract of RevokeHook is enforced in exactly one
// place for revoked and expired fan-out alike.
func runHooks(detached []*Registration) uint64 {
	var panics uint64
	for _, rg := range detached {
		if rg == nil || rg.hook == nil {
			continue
		}
		func() {
			defer func() {
				if recover() != nil {
					panics++
				}
			}()
			rg.hook()
		}()
	}
	return panics
}

// Stop quiesces this authority's expiry scheduling and returns the number of
// connections it was still holding (PLAN §5.F 第 4 条 "注销连接必须停止计时器",
// T17 卡 "正常断开和 Stop 必须停止计时器").
//
// It is the shutdown primitive of the ledger, and it is terminal for expiry
// scheduling:
//
//   - Every armed timer is disarmed through the same stop path Unregister uses,
//     so after Stop the registry holds no pending timer and no future expiry can
//     be published.
//   - Every live registration is detached, and the caller is told how many. Stop
//     deliberately does not invoke hooks: a shutdown is neither a revocation nor
//     an expiry, so publishing either reason would be a lie, and each transport
//     already owns the teardown of its own connection. A quiesced registry
//     never expires anything again; a later RegisterExpiring is refused with
//     ErrRegistryStopped rather than armed with a dead timer. Plain Register
//     keeps working, because a master-token connection has no timer to leak.
//   - Stop is serialised with the expiry scheduler by the same mutex every
//     expiry decision is taken under, so after Stop returns no expiry decision
//     can still be made: a callback that arrives later finds the stopped latch,
//     and one that got the mutex first already committed to its own reason and
//     may still be running its hook — the same boundary Refresh's fan-out draws,
//     and why a hook is allowed to call Stop without self-joining.
//
// It is idempotent: a second Stop reports 0 and does nothing.
func (r *Revocation) Stop() int {
	if r == nil {
		return 0
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.conns.stopped = true
	quiesced := 0
	for _, rg := range r.conns.live {
		// Stopped entries keep no reason and stay un-notified: Stop is not an
		// authority decision, so Revoked() and Expired() both stay false.
		// unregisterLocked is the same detach Unregister uses, timer included.
		if r.conns.unregisterLocked(rg) {
			quiesced++
		}
	}
	return quiesced
}

// newWithTiming is the expiry seam of this package, the sibling of the
// poller's newPollerWithTicker: a nil argument keeps the production behaviour
// (SystemClock, newSystemTimer), so a test can hand the ledger a fake clock, a
// hand-driven timer factory, or both. It is deliberately unexported — no caller
// outside this package may move the clock that decides when a daemon's sessions
// end.
func newWithTiming(clock Clock, newTimer timerSource) *Revocation {
	r := New()
	if clock != nil {
		r.conns.clock = clock
	}
	if newTimer != nil {
		r.conns.newTimer = newTimer
	}
	return r
}
