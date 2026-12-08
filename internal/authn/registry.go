package authn

// This file adds the connection registry and the atomic revocation fan-out on
// top of the T10 snapshot/generation state machine (PLAN §5.A 第 4–5 条,
// §2.2 第 6–7 条). No poller, no HTTP transport and no expiry timer lives
// here: Refresh (T10/T12) is the only publisher of revocations, and T13/T14
// are the callers that bind a session to a generation and supply the hook.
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
)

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

	// revoked is set while the entry is detached by a revocation publish. It
	// makes Revoked() and the "notify exactly once" property observable.
	revoked bool
}

// ID returns the opaque registry identifier of this registration.
func (rg *Registration) ID() uint64 { return rg.id }

// Gen returns the generation the connection was registered at.
func (rg *Registration) Gen() uint64 { return rg.gen }

// Revoked reports whether this registration has already been revoked and
// notified. It is false for a live connection and for one that was unregistered
// normally before any revocation happened; callers may use it to decide whether
// a later close came from the authority or from their own teardown.
func (rg *Registration) Revoked() bool {
	owner := rg.owner
	if owner == nil {
		return false
	}
	owner.mu.RLock()
	defer owner.mu.RUnlock()
	return rg.revoked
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
}

// registerLocked compares the generation with the live generation and inserts on
// a match. The comparison and the insert are one atomic step with respect to
// revokeBeforeLocked, which is what makes "revoked first, then an old
// generation registers" impossible to mis-order.
func (rc *registry) registerLocked(owner *Revocation, gen, curGen uint64, hook RevokeHook) (*Registration, error) {
	switch {
	case hook == nil:
		return nil, ErrNoCloseHook
	case gen < curGen:
		return nil, fmt.Errorf("%w: connection gen %d, authority gen %d", ErrStaleGeneration, gen, curGen)
	case gen > curGen:
		return nil, fmt.Errorf("%w: connection gen %d, authority gen %d", ErrFutureGeneration, gen, curGen)
	}

	if rc.live == nil {
		rc.live = make(map[uint64]*Registration)
	}
	rc.nextID++
	rg := &Registration{owner: owner, id: rc.nextID, gen: gen, hook: hook}
	rc.live[rg.id] = rg
	rc.registered++
	return rg, nil
}

// revokeBeforeLocked detaches every registration whose generation is older than
// gen and returns them in arbitrary order for the caller to notify outside the
// lock. Calling it twice with the same generation returns nothing the second
// time, which is the structural reason a repeated revocation cannot double
// close a connection.
func (rc *registry) revokeBeforeLocked(gen uint64) []*Registration {
	var detached []*Registration
	for id, rg := range rc.live {
		if rg.gen >= gen {
			continue
		}
		rg.revoked = true
		delete(rc.live, id)
		detached = append(detached, rg)
	}
	return detached
}

// unregisterLocked detaches one registration, reporting whether it was live.
func (rc *registry) unregisterLocked(rg *Registration) bool {
	if rg == nil {
		return false
	}
	if cur, ok := rc.live[rg.id]; !ok || cur != rg {
		return false
	}
	delete(rc.live, rg.id)
	return true
}

// stats returns the current summary. Guarded by the owning mutex.
func (rc *registry) stats() RegistryStats {
	return RegistryStats{
		Live:       uint64(len(rc.live)),
		Registered: rc.registered,
		Published:  rc.published,
		Panics:     rc.panics,
	}
}

// Register binds a connection to the generation it was authenticated at and
// returns the handle for its symmetric Unregister.
//
// Callers pass the generation from Snapshot taken after their authentication
// (PLAN §5.B 第 2 条): an empty-token pass-through binds as well, so a later
// set-auth revokes connections established while authentication was off; the
// loopback early-return path simply does not call Register.
//
// A generation that is already revoked is refused with ErrStaleGeneration
// inside the same critical section that would have inserted the entry, so the
// connection is never registered and then kicked (§2.2 第 7 条). The hook is
// invoked exactly once, outside this call's lock, when that generation is
// revoked; see RevokeHook for its non-blocking requirements.
func (r *Revocation) Register(gen uint64, hook RevokeHook) (*Registration, error) {
	r.mu.Lock()
	rg, err := r.conns.registerLocked(r, gen, r.state.authGen, hook)
	r.mu.Unlock()
	return rg, err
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

	r.mu.Lock()
	r.conns.published += uint64(len(detached))
	r.conns.panics += panics
	r.mu.Unlock()
}
