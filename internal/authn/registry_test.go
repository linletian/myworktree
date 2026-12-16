package authn

// T11 tests for the connection registry and the atomic revocation fan-out
// (PLAN §2.2 第 6–7 条, §5.A 第 4–5 条).
//
// Every token literal in this file is a fake in-memory fixture. No test reads a
// real configuration path, and no assertion helper prints a token or a Snapshot:
// failures report generations, IDs and counts only (arbitration F5).
//
// The concurrency section at the bottom is genuine concurrent code, not a
// serial suite dressed up with channels: registrations, unregistrations and
// revocation publishes race on one authority across many rounds so that
// `go test -race` sees real unsynchronised traffic (T10 defer F2). Ordering is
// created only by barriers, WaitGroups and channels — no test sleeps to let a
// race happen — and every goroutine is joined before the test returns.

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeToken builds a fake token literal so no fixture resembles a credential
// from a real install.
func fakeToken(n uint64) string { return fmt.Sprintf("fake-t11-token-%04d", n) }

// trackedConn pairs a registration with its own notification counter, so the
// "notified exactly once" and "never notified after disconnect" invariants can
// be asserted per connection instead of only in aggregate.
//
// selfDetached is written by the goroutine that owns the handle and only read
// after the WaitGroup join, so it needs no extra synchronisation.
type trackedConn struct {
	rg           *Registration
	calls        atomic.Int64
	selfDetached bool
}

// hook is the non-blocking recorder required by §2.2 第 6 条.
func (tc *trackedConn) hook() { tc.calls.Add(1) }

// probe collects the handles created by racing goroutines.
type probe struct {
	mu    sync.Mutex
	items []*trackedConn
}

func (p *probe) add(tc *trackedConn) {
	p.mu.Lock()
	p.items = append(p.items, tc)
	p.mu.Unlock()
}

// converges asserts the post-drain invariant: every handle the authority still
// owns was revoked and therefore notified exactly once; every handle detached by
// its own Unregister was never notified. It also requires an empty ledger, i.e.
// no leaked entries.
func (p *probe) converges(t *testing.T, r *Revocation) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, tc := range p.items {
		if tc == nil || tc.rg == nil {
			t.Error("probe holds an unusable handle")
			continue
		}
		got := tc.calls.Load()
		switch {
		case tc.selfDetached && got != 0:
			t.Errorf("id %d self-detached connection notified %d times, want 0", tc.rg.ID(), got)
		case !tc.selfDetached && got != 1:
			t.Errorf("id %d revoked connection notified %d times, want exactly 1", tc.rg.ID(), got)
		}
		if tc.selfDetached && tc.rg.Revoked() {
			t.Errorf("id %d was unregistered, not revoked", tc.rg.ID())
		}
		if !tc.selfDetached && !tc.rg.Revoked() {
			t.Errorf("id %d must report revoked after the drain", tc.rg.ID())
		}
	}
	if live := r.LiveRegistrations(); live != 0 {
		t.Errorf("ledger did not converge: live = %d, want 0", live)
	}
	if panics := r.RegistryStats().Panics; panics != 0 {
		t.Errorf("unexpected hook panics: %d", panics)
	}
}

// drain bumps the generation once with no racers left and returns how many
// registrations it revoked.
func drain(t *testing.T, r *Revocation) int {
	t.Helper()
	res := r.Refresh(constLoader(fakeToken(9000 + r.Snapshot().AuthGen)))
	if !res.Bumped {
		t.Fatalf("drain must bump the generation: %+v", res)
	}
	return res.RevokedConns
}

// constLoader is a goroutine-safe Loader reporting one fixed raw token, so
// concurrent Refresh calls observe an unchanged value.
func constLoader(token string) Loader {
	return func() (string, error) { return token, nil }
}

// rotatingLoader is a goroutine-safe Loader reporting a fresh fake token on
// every call, so each concurrent Refresh attempts its own bump.
func rotatingLoader(counter *atomic.Uint64) Loader {
	return func() (string, error) { return fakeToken(counter.Add(1)), nil }
}

// countingHook builds a standalone recorder for the serial contract tests.
func countingHook(calls *atomic.Int64) RevokeHook {
	return func() { calls.Add(1) }
}

func requireErrIs(t *testing.T, err, target error, msg string) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("%s: err = %v, want %v", msg, err, target)
	}
}

// --- §5.A 第 4 条 + §2.2 第 7 条: generation check inside the mutex ---------

func TestRegisterBindsGenerationAndRefusesStaleGeneration(t *testing.T) {
	r := New()
	if res := r.Refresh(constLoader(fakeToken(1))); !res.Initialized || res.Bumped {
		t.Fatalf("first load must only initialize: %+v", res)
	}

	var calls atomic.Int64
	rg, err := r.Register(0, countingHook(&calls))
	if err != nil {
		t.Fatalf("Register at the live generation failed: %v", err)
	}
	if rg == nil || rg.ID() == 0 || rg.Gen() != 0 {
		t.Fatalf("registration handle wrong: %+v", rg)
	}
	if rg.Revoked() {
		t.Error("a fresh registration must not report revoked")
	}
	if got := r.LiveRegistrations(); got != 1 {
		t.Errorf("LiveRegistrations = %d, want 1", got)
	}

	// A generation this authority never published is refused, not guessed at.
	if _, err := r.Register(1, countingHook(&calls)); !errors.Is(err, ErrFutureGeneration) {
		t.Errorf("Register(1) with authority at gen 0: err = %v, want ErrFutureGeneration", err)
	}
	if got := r.LiveRegistrations(); got != 1 {
		t.Errorf("a refused register must not enter the ledger: live = %d, want 1", got)
	}

	res := r.Refresh(constLoader(fakeToken(2)))
	if !res.Bumped || res.Gen != 1 {
		t.Fatalf("expected a bump to gen 1: %+v", res)
	}
	if res.RevokedConns != 1 {
		t.Errorf("RevokedConns = %d, want 1", res.RevokedConns)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("revoke hook calls = %d, want 1", got)
	}
	if !rg.Revoked() {
		t.Error("a revoked registration must report Revoked()")
	}
	if got := r.LiveRegistrations(); got != 0 {
		t.Errorf("ledger must drain after revoke: live = %d, want 0", got)
	}

	// §2.2 第 7 条: the old generation registers after the revoke — refused
	// immediately, with no handle, no ledger entry and no notification.
	var lateCalls atomic.Int64
	late, err := r.Register(0, countingHook(&lateCalls))
	requireErrIs(t, err, ErrStaleGeneration, "stale refusal must be classifiable")
	if late != nil {
		t.Error("a refused registration must not hand back a handle")
	}
	if got := lateCalls.Load(); got != 0 {
		t.Errorf("a refused registration must never notify: calls = %d, want 0", got)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("the first hook must still have fired exactly once: calls = %d, want 1", got)
	}
	if got := r.LiveRegistrations(); got != 0 {
		t.Errorf("live = %d, want 0", got)
	}

	// The newly authenticated generation registers normally.
	if _, err := r.Register(1, countingHook(&calls)); err != nil {
		t.Errorf("Register at gen 1 failed: %v", err)
	}
	if got := r.LiveRegistrations(); got != 1 {
		t.Errorf("live = %d, want 1", got)
	}
}

// TestRegisterRejectsNilHookWithoutEnteringLedger also pins the absolute value
// of RegistryStats.Registered: only an accepted registration may increment it,
// so every refusal (nil hook, stale generation, future generation) leaves the
// accepted-total untouched.
func TestRegisterRejectsNilHookWithoutEnteringLedger(t *testing.T) {
	r := New()
	if got := r.RegistryStats(); got.Registered != 0 || got.Live != 0 {
		t.Fatalf("a fresh authority must report %+v", got)
	}
	r.Refresh(constLoader(fakeToken(3)))

	before := r.RegistryStats()
	if _, err := r.Register(0, nil); !errors.Is(err, ErrNoCloseHook) {
		t.Errorf("err = %v, want ErrNoCloseHook", err)
	}
	after := r.RegistryStats()
	if after.Live != before.Live || after.Registered != before.Registered {
		t.Errorf("nil hook must not enter the ledger: %+v -> %+v", before, after)
	}
	if after.Registered != 0 {
		t.Errorf("a refused registration must not increment Registered: got %d, want 0", after.Registered)
	}

	// Exactly one accepted registration takes the total to 1 ...
	accepted, err := r.Register(0, func() {})
	if err != nil {
		t.Fatalf("Register at the live generation: %v", err)
	}
	if got := r.RegistryStats(); got.Registered != 1 || got.Live != 1 {
		t.Errorf("one accepted registration must report Registered = 1, live = 1: %+v", got)
	}

	// ... and every subsequent refusal, of any kind, keeps it at 1.
	if _, err := r.Register(0, func() {}); err != nil {
		t.Fatalf("a second registration at the live generation must be accepted: %v", err)
	}
	if got := r.RegistryStats().Registered; got != 2 {
		t.Errorf("two accepted registrations: Registered = %d, want 2", got)
	}
	r.Refresh(constLoader(fakeToken(4))) // bump: gen 0 is revoked from now on
	if _, err := r.Register(0, func() {}); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("stale registration after the bump: err = %v, want ErrStaleGeneration", err)
	}
	if _, err := r.Register(9, func() {}); !errors.Is(err, ErrFutureGeneration) {
		t.Errorf("future registration: err = %v, want ErrFutureGeneration", err)
	}
	if _, err := r.Register(1, nil); !errors.Is(err, ErrNoCloseHook) {
		t.Errorf("nil hook registration at the live generation: err = %v, want ErrNoCloseHook", err)
	}
	stats := r.RegistryStats()
	if stats.Registered != 2 {
		t.Errorf("refusals must not change the accepted total: Registered = %d, want 2", stats.Registered)
	}
	if stats.Live != 0 || stats.Published != 2 {
		t.Errorf("the bump must have revoked both accepted connections: %+v", stats)
	}
	if !accepted.Revoked() {
		t.Error("the accepted handle must report revoked after the bump")
	}
}

func TestRegisterBeforeBaselineIsAcceptedAndNotFalselyRevoked(t *testing.T) {
	// PLAN §5.A 第 3 条: initialization never revokes what already exists.
	r := New()
	tc := &trackedConn{}
	rg, err := r.Register(0, tc.hook)
	if err != nil {
		t.Fatalf("registering at gen 0 before any baseline: %v", err)
	}
	tc.rg = rg

	res := r.Refresh(constLoader(fakeToken(4)))
	if !res.Initialized || res.Bumped || res.RevokedConns != 0 {
		t.Errorf("initialization must not revoke: %+v", res)
	}
	if got := tc.calls.Load(); got != 0 {
		t.Errorf("initialization must not notify: calls = %d, want 0", got)
	}
	if got := r.LiveRegistrations(); got != 1 {
		t.Errorf("live = %d, want 1", got)
	}
	if rg.Revoked() {
		t.Error("the connection must stay live across initialization")
	}
	if !rg.Unregister() {
		t.Error("cleanup unregister failed")
	}
}

// --- §5.A 第 5 条: symmetric, idempotent unregister ---------------------------

func TestUnregisterIsSymmetricAndIdempotent(t *testing.T) {
	r := New()
	r.Refresh(constLoader(fakeToken(5)))

	a, b := &trackedConn{}, &trackedConn{}
	ra, err := r.Register(0, a.hook)
	if err != nil {
		t.Fatalf("Register a: %v", err)
	}
	a.rg = ra
	rb, err := r.Register(0, b.hook)
	if err != nil {
		t.Fatalf("Register b: %v", err)
	}
	b.rg = rb
	if ra.ID() == rb.ID() {
		t.Error("registration IDs must be distinct")
	}

	if !ra.Unregister() {
		t.Error("the first Unregister must report it detached the entry")
	}
	a.selfDetached = true
	if ra.Unregister() {
		t.Error("repeated Unregister must be a no-op")
	}
	if got := r.LiveRegistrations(); got != 1 {
		t.Errorf("live = %d, want 1 (b still registered)", got)
	}

	res := r.Refresh(constLoader(fakeToken(6)))
	if !res.Bumped || res.RevokedConns != 1 {
		t.Errorf("only b may be revoked: %+v", res)
	}
	if got := a.calls.Load(); got != 0 {
		t.Errorf("an unregistered connection must never be notified: calls = %d, want 0", got)
	}
	if got := b.calls.Load(); got != 1 {
		t.Errorf("a live connection must be notified once: calls = %d, want 1", got)
	}
	if ra.Revoked() {
		t.Error("an unregistered connection was not revoked; Revoked() must stay false")
	}
	if !rb.Revoked() {
		t.Error("b must report revoked")
	}
	if ra.Unregister() || rb.Unregister() {
		t.Error("Unregister after a revoke must be a no-op")
	}
	if got := b.calls.Load(); got != 1 {
		t.Errorf("the hook must still have fired once: calls = %d, want 1", got)
	}
	if got := r.RegistryStats(); got.Published != 1 || got.Live != 0 {
		t.Errorf("stats wrong: %+v", got)
	}
}

// TestUnregisterNilOrDefaultHandleIsNoOp covers the two degenerate handle
// shapes: a nil receiver and a zero-value Registration that was never handed out
// by Register. Both must report false. A genuinely cross-authority handle is
// unreachable by construction — Register stamps rg.owner and Unregister always
// dispatches through it, and registration IDs are monotonic and never reused —
// so this test does not pretend to exercise a second ledger; the pointer
// comparison in unregisterLocked stays as the production guard.
func TestUnregisterNilOrDefaultHandleIsNoOp(t *testing.T) {
	owner := New()
	owner.Refresh(constLoader(fakeToken(7)))

	if got := owner.RegistryStats().Registered; got != 0 {
		t.Errorf("a fresh authority must report Registered = 0, got %d", got)
	}

	var nilHandle *Registration
	if nilHandle.Unregister() {
		t.Error("a nil handle Unregister must report false")
	}
	zero := &Registration{}
	if zero.Unregister() {
		t.Error("a zero-value handle that Register never issued must not detach anything")
	}
	if got := owner.LiveRegistrations(); got != 0 {
		t.Errorf("degenerate handles must leave the ledger empty: live = %d, want 0", got)
	}

	rg, err := owner.Register(0, func() {})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if got := owner.RegistryStats().Registered; got != 1 {
		t.Errorf("one accepted registration: Registered = %d, want 1", got)
	}
	if !rg.Unregister() {
		t.Error("the owner handle must unregister")
	}
	// Unregistering does not change the accepted-total; only acceptance counts.
	if got := owner.RegistryStats(); got.Registered != 1 || got.Live != 0 {
		t.Errorf("Registered stays 1 after a detach, live must drain: %+v", got)
	}
}

// --- empty registry, multi connection, repeated revocation --------------------

func TestRevokeOnEmptyRegistryIsANoOp(t *testing.T) {
	r := New()
	r.Refresh(constLoader(fakeToken(8)))

	res := r.Refresh(constLoader(fakeToken(9)))
	if !res.Bumped || res.RevokedConns != 0 {
		t.Errorf("an empty registry bump must revoke nothing: %+v", res)
	}
	stats := r.RegistryStats()
	if stats.Live != 0 || stats.Published != 0 || stats.Panics != 0 {
		t.Errorf("empty registry stats wrong: %+v", stats)
	}
	// And the now-stale generation cannot sneak back in.
	if _, err := r.Register(0, func() {}); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("Register(0) after the revoke: err = %v, want ErrStaleGeneration", err)
	}
}

func TestMultipleConnectionsAreRevokedIndependentlyAndOnce(t *testing.T) {
	r := New()
	r.Refresh(constLoader(fakeToken(10)))

	const n = 5
	conns := make([]*trackedConn, n)
	for i := 0; i < n; i++ {
		tc := &trackedConn{}
		rg, err := r.Register(0, tc.hook)
		if err != nil {
			t.Fatalf("Register %d: %v", i, err)
		}
		tc.rg = rg
		conns[i] = tc
	}
	// Bump to gen 1 revokes the five baseline connections.
	if res := r.Refresh(constLoader(fakeToken(11))); !res.Bumped || res.Gen != 1 || res.RevokedConns != n {
		t.Errorf("the gen 0 connections must be revoked here: %+v", res)
	}
	for i, tc := range conns {
		if got := tc.calls.Load(); got != 1 {
			t.Errorf("gen 0 connection %d notified %d times, want 1", i, got)
		}
	}

	// Now the next generation takes connections, plus one that disconnects
	// before any revocation reaches it.
	kept := &trackedConn{}
	rgNext, err := r.Register(1, kept.hook)
	if err != nil {
		t.Fatalf("Register at gen 1: %v", err)
	}
	kept.rg = rgNext
	dropped := &trackedConn{}
	rgDrop, err := r.Register(1, dropped.hook)
	if err != nil {
		t.Fatalf("Register short-lived: %v", err)
	}
	dropped.rg = rgDrop
	if !rgDrop.Unregister() {
		t.Error("the early disconnect must detach")
	}
	dropped.selfDetached = true

	// Bump to gen 2 revokes exactly the gen 1 connection that stayed.
	if res := r.Refresh(constLoader(fakeToken(12))); !res.Bumped || res.Gen != 2 || res.RevokedConns != 1 {
		t.Errorf("only the gen 1 connection may be revoked here: %+v", res)
	}
	if got := kept.calls.Load(); got != 1 {
		t.Errorf("the gen 1 connection notified %d times, want 1", got)
	}
	if got := dropped.calls.Load(); got != 0 {
		t.Errorf("the disconnected connection notified %d times, want 0", got)
	}

	// Repeated revocation: an unchanged value publishes nothing, and a further
	// bump finds no older generation left.
	before := r.RegistryStats()
	if res := r.Refresh(constLoader(fakeToken(12))); res.Bumped || res.RevokedConns != 0 {
		t.Errorf("an unchanged value must revoke nothing: %+v", res)
	}
	if res := r.Refresh(constLoader(fakeToken(13))); res.RevokedConns != 0 {
		t.Errorf("nothing is older than gen 3 now: %+v", res)
	}
	for i, tc := range conns {
		if got := tc.calls.Load(); got != 1 {
			t.Errorf("connection %d notified %d times, want exactly 1", i, got)
		}
	}
	if got := r.RegistryStats(); got.Published != before.Published || got.Live != 0 {
		t.Errorf("repeated revocation changed the ledger: %+v (was %+v)", got, before)
	}
}

func TestRevokeDetachedSetIsSingleShotPerGeneration(t *testing.T) {
	// Structural proof of "同一代际重复撤销不重复调用回调": the detach step
	// yields nothing the second time, so the fan-out has nothing left to call.
	r := New()
	r.Refresh(constLoader(fakeToken(14)))
	tc := &trackedConn{}
	rg, err := r.Register(0, tc.hook)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	tc.rg = rg

	r.mu.Lock()
	first := r.conns.revokeBeforeLocked(1)
	second := r.conns.revokeBeforeLocked(1)
	third := r.conns.revokeBeforeLocked(1)
	liveUnderLock := len(r.conns.live)
	r.mu.Unlock()

	if len(first) != 1 || len(second) != 0 || len(third) != 0 {
		t.Fatalf("detach must be single-shot: %d/%d/%d", len(first), len(second), len(third))
	}
	if liveUnderLock != 0 {
		t.Errorf("ledger must be drained under the lock: %d", liveUnderLock)
	}
	r.publishRevocation(first)
	r.publishRevocation(second)
	r.publishRevocation(third)
	if got := tc.calls.Load(); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
	if got := r.RegistryStats(); got.Published != 1 || got.Live != 0 {
		t.Errorf("stats wrong: %+v", got)
	}
	if rg.Unregister() {
		t.Error("Unregister after revoke must be a no-op")
	}
}

// --- §2.2 第 6 条: hooks outside the mutex, panics contained ------------------

func TestRevokeHooksRunOutsideTheAuthorityMutex(t *testing.T) {
	// sync.RWMutex is not reentrant: were the fan-out still inside the write
	// lock, every read below would deadlock and the test would be killed by the
	// test timeout with a stack dump instead of passing.
	r := New()
	r.Refresh(constLoader(fakeToken(15)))

	var seen, ran atomic.Uint64
	rg, err := r.Register(0, func() {
		ran.Add(1)
		snap := r.Snapshot()
		if snap.AuthGen == 0 {
			t.Error("the hook must observe the post-bump generation")
		}
		seen.Store(snap.AuthGen)
		if got := r.LiveRegistrations(); got != 0 {
			t.Errorf("the hook must observe a drained ledger: live = %d, want 0", got)
		}
		_ = r.RegistryStats()
		if _, err := r.Register(snap.AuthGen, func() {}); err != nil {
			t.Errorf("registering at the live generation from a hook: %v", err)
		}
	})
	if err != nil {
		t.Fatalf("Register: %v", err)
	}

	res := r.Refresh(constLoader(fakeToken(16)))
	if !res.Bumped || res.RevokedConns != 1 {
		t.Fatalf("expected one revocation: %+v", res)
	}
	if got := ran.Load(); got != 1 {
		t.Errorf("hook ran %d times, want 1", got)
	}
	if got := seen.Load(); got != res.Gen {
		t.Errorf("hook observed gen %d, want %d", got, res.Gen)
	}
	if !rg.Revoked() {
		t.Error("the handle must report revoked")
	}
}

func TestPanickingHookDoesNotAbortFanOutOrLeakEntries(t *testing.T) {
	r := New()
	r.Refresh(constLoader(fakeToken(17)))

	second := &trackedConn{}
	if _, err := r.Register(0, func() {
		// publishRevocation recovers and never prints the panic value, so a
		// value that looks like a credential cannot leak here.
		panic(errors.New("fake-t11-hook-panic"))
	}); err != nil {
		t.Fatalf("Register panicking hook: %v", err)
	}
	if _, err := r.Register(0, second.hook); err != nil {
		t.Fatalf("Register second: %v", err)
	}

	res := r.Refresh(constLoader(fakeToken(18)))
	if !res.Bumped || res.RevokedConns != 2 {
		t.Fatalf("both registrations must be detached: %+v", res)
	}
	if got := second.calls.Load(); got != 1 {
		t.Errorf("the healthy hook must still be notified once: calls = %d, want 1", got)
	}
	stats := r.RegistryStats()
	if stats.Panics != 1 || stats.Live != 0 || stats.Published != 2 {
		t.Errorf("stats wrong: %+v", stats)
	}
	if res := r.Refresh(constLoader(fakeToken(19))); !res.Bumped || res.RevokedConns != 0 {
		t.Errorf("expected an empty fan-out on the next bump: %+v", res)
	}
	if got := r.RegistryStats().Panics; got != 1 {
		t.Errorf("Panics = %d, want 1", got)
	}
}

// --- F5: the diagnostics and error surface carries no token material ----------

func TestRegistrySurfaceCarriesNoTokenMaterial(t *testing.T) {
	const secret = "fake-t11-secret-token-material"

	r := New()
	r.Refresh(constLoader(secret))

	calls := &atomic.Int64{}
	hook := func() { calls.Add(1) }
	rg, err := r.Register(0, hook)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	res := r.Refresh(constLoader(secret + "-rotated"))

	// Only generations, IDs and counts may ever be formatted. Snapshot is never
	// printed by this package, and neither errors nor stats carry the token.
	fragments := []string{
		fmt.Sprintf("%+v", res),
		fmt.Sprintf("%+v", r.RegistryStats()),
		fmt.Sprintf("%d", rg.ID()),
		fmt.Sprintf("%d", rg.Gen()),
		fmt.Sprintf("%p", rg),
		fmt.Sprintf("%t", rg.Revoked()),
	}
	if _, err := r.Register(res.PrevGen, func() {}); err != nil {
		requireErrIs(t, err, ErrStaleGeneration, "stale refusal after revoke")
		fragments = append(fragments, err.Error())
	}
	if _, err := r.Register(res.Gen+7, func() {}); err != nil {
		requireErrIs(t, err, ErrFutureGeneration, "future generation refusal")
		fragments = append(fragments, err.Error())
	}
	if _, err := r.Register(res.Gen, nil); err != nil {
		requireErrIs(t, err, ErrNoCloseHook, "nil hook refusal")
		fragments = append(fragments, err.Error())
	}

	for i, s := range fragments {
		if strings.Contains(s, secret) || strings.Contains(s, secret[:12]) {
			t.Errorf("diagnostic fragment %d leaks token material", i)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
	if got := r.LiveRegistrations(); got != 0 {
		t.Errorf("live = %d, want 0", got)
	}
}

// ===========================================================================
// Race matrix — real concurrent traffic, T10 defer F2.
// ===========================================================================

// TestRaceRegisterRacesRevokeEveryRound races eight registrars against one
// revocation on the same authority, 20000 times. Every round must end with an
// empty ledger in which each accepted connection was notified exactly once and
// each connection that disconnected on its own was notified never.
func TestRaceRegisterRacesRevokeEveryRound(t *testing.T) {
	// G1: 20000 rounds so that a generation comparison moved out of the mutex
	// (or any other narrowing of the single exclusion domain) is caught
	// deterministically by the race detector rather than by luck in scheduling.
	const rounds = 20000
	const registrars = 8

	for round := 0; round < rounds; round++ {
		r := New()
		if res := r.Refresh(constLoader(fakeToken(0))); !res.Initialized {
			t.Fatalf("round %d: baseline not established: %+v", round, res)
		}

		var p probe
		var accepted, staleRefused, futureRefused atomic.Int64

		var wg sync.WaitGroup
		start := make(chan struct{})

		for i := 0; i < registrars; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				// Two attempts: one pinned at the baseline generation, one at
				// whatever generation this goroutine just observed, so both the
				// accept and the refusal branch race the bump.
				for _, gen := range []uint64{0, r.Snapshot().AuthGen} {
					tc := &trackedConn{}
					rg, err := r.Register(gen, tc.hook)
					if err != nil {
						switch {
						case errors.Is(err, ErrStaleGeneration):
							staleRefused.Add(1)
						case errors.Is(err, ErrFutureGeneration):
							futureRefused.Add(1)
						default:
							t.Errorf("unexpected register error: %v", err)
						}
						continue
					}
					tc.rg = rg
					p.add(tc)
					accepted.Add(1)
				}
			}()
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if res := r.Refresh(constLoader(fakeToken(1))); !res.Bumped || res.Gen != 1 {
				t.Errorf("round %d: revoker must bump to gen 1: %+v", round, res)
			}
		}()

		close(start)
		wg.Wait()

		if got := accepted.Load() + staleRefused.Load() + futureRefused.Load(); got != registrars*2 {
			t.Errorf("round %d: %d accounted attempts, want %d", round, got, registrars*2)
		}
		// Every handle registered at the baseline generation lost the race and
		// must already report revoked at this point.
		p.mu.Lock()
		for _, tc := range p.items {
			if tc.rg.Gen() == 0 && !tc.rg.Revoked() {
				t.Errorf("round %d: gen 0 handle %d survived the revoke", round, tc.rg.ID())
			}
		}
		p.mu.Unlock()

		drain(t, r)
		p.converges(t, r)
	}
}

// TestStaleRegistrationFailsAfterPublishedRevoke gates the registrations behind
// a revocation that is already published: every attempt at the previous
// generation must be refused, notify nothing and leak nothing. The attempts are
// issued from many goroutines to keep the ledger honest under concurrent
// callers, but there is no register-versus-revoke interleave here — the bump is
// joined first, so this is the strict property check of "撤销后旧代际登记立即
// 失败" (§2.2 第 7 条). The genuine interleave lives in
// TestRaceRegisterRacesRevokeEveryRound.
func TestStaleRegistrationFailsAfterPublishedRevoke(t *testing.T) {
	const attempts = 16
	const rounds = 40

	for round := 0; round < rounds; round++ {
		r := New()
		r.Refresh(constLoader(fakeToken(0)))

		var notified atomic.Int64
		revokeDone := make(chan ApplyResult, 1)
		go func() { revokeDone <- r.Refresh(constLoader(fakeToken(1))) }()
		res := <-revokeDone
		if !res.Bumped {
			t.Fatalf("round %d: expected a bump: %+v", round, res)
		}

		var wg sync.WaitGroup
		for i := 0; i < attempts; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				rg, err := r.Register(0, func() { notified.Add(1) })
				if err == nil {
					t.Errorf("post-revoke Register(0) was accepted: id %d", rg.ID())
					return
				}
				if !errors.Is(err, ErrStaleGeneration) {
					t.Errorf("post-revoke Register(0): err = %v, want ErrStaleGeneration", err)
				}
				if rg != nil {
					t.Error("a refused registration must not hand back a handle")
				}
			}()
		}
		wg.Wait()

		if got := notified.Load(); got != 0 {
			t.Errorf("round %d: refused registrations notified %d times, want 0", round, got)
		}
		if got := r.LiveRegistrations(); got != 0 {
			t.Errorf("round %d: refused registrations leaked: live = %d", round, got)
		}
	}
}

// TestRaceRegisterDuringRevokeNeverMissesAConnection is the "登记中撤销"
// case: revocations fire repeatedly while registrations stream in at whatever
// generation each goroutine observed, and half the connections disconnect on
// their own. The two sides simply race; the invariant is checked once all of
// them are joined.
func TestRaceRegisterDuringRevokeNeverMissesAConnection(t *testing.T) {
	const rounds = 50
	const registrars = 6
	const revokers = 3

	for round := 0; round < rounds; round++ {
		r := New()
		var seq atomic.Uint64
		r.Refresh(rotatingLoader(&seq))

		var p probe
		var wg sync.WaitGroup
		start := make(chan struct{})

		for i := 0; i < registrars; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for k := 0; k < 10; k++ {
					tc := &trackedConn{}
					rg, err := r.Register(r.Snapshot().AuthGen, tc.hook)
					if err != nil {
						if !errors.Is(err, ErrStaleGeneration) && !errors.Is(err, ErrFutureGeneration) {
							t.Errorf("unexpected register error: %v", err)
						}
						continue
					}
					tc.rg = rg
					p.add(tc)
					if k%2 == 0 {
						tc.selfDetached = rg.Unregister()
					}
				}
			}()
		}

		for i := 0; i < revokers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for k := 0; k < 6; k++ {
					refreshRes := r.Refresh(rotatingLoader(&seq))
					if !refreshRes.OK {
						t.Errorf("revoker load failed: %v", refreshRes.Err)
					}
				}
			}()
		}

		close(start)
		wg.Wait()
		drain(t, r)
		p.converges(t, r)
	}
}

// TestRaceConcurrentUnregisterDetachesExactlyOnce races Unregister against
// revocation for one handle: either the disconnect won, and the hook never
// runs, or the revoke won, and the hook runs exactly once — never both, never
// twice, and never a panic on the losing path.
func TestRaceConcurrentUnregisterDetachesExactlyOnce(t *testing.T) {
	const rounds = 60
	const unregisters = 8

	for round := 0; round < rounds; round++ {
		r := New()
		r.Refresh(constLoader(fakeToken(0)))

		tc := &trackedConn{}
		rg, err := r.Register(0, tc.hook)
		if err != nil {
			t.Fatalf("round %d: Register: %v", round, err)
		}
		tc.rg = rg

		var detached atomic.Int64
		var wg sync.WaitGroup
		start := make(chan struct{})

		for i := 0; i < unregisters; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if rg.Unregister() {
					detached.Add(1)
				}
			}()
		}
		wg.Add(1)
		var bumped atomic.Int64
		go func() {
			defer wg.Done()
			<-start
			if res := r.Refresh(constLoader(fakeToken(1))); res.Bumped {
				bumped.Add(1)
			}
		}()

		close(start)
		wg.Wait()

		if got := detached.Load(); got > 1 {
			t.Errorf("round %d: %d concurrent Unregister calls reported detaching, want at most 1", round, got)
		}
		if bumped.Load() == 0 {
			// The bump lost the round; force the revocation, then join nothing is
			// racing any more.
			if got := r.Refresh(constLoader(fakeToken(2))); got.RevokedConns+int(detached.Load()) != 1 {
				t.Errorf("round %d: exactly one path may detach the handle: %+v", round, got)
			}
		}
		if detached.Load() == 1 {
			if got := tc.calls.Load(); got != 0 {
				t.Errorf("round %d: a self-detached handle was notified %d times, want 0", round, got)
			}
			if rg.Revoked() {
				t.Errorf("round %d: a self-detached handle must not report revoked", round)
			}
		} else if got := tc.calls.Load(); got != 1 {
			t.Errorf("round %d: the revoked handle was notified %d times, want 1", round, got)
		}
		if got := r.LiveRegistrations(); got != 0 {
			t.Errorf("round %d: ledger did not converge: live = %d", round, got)
		}
	}
}

// TestRaceConcurrentRefreshPublishesNoDuplicateRevocation races several
// refreshers that each produce a distinct token while connections keep
// registering. Since the PR #166 review fix (arbitration VALID) Refresh calls
// are serialised by refreshMu, so application order is load-start order and
// the outcome is no longer last-writer-wins; the test deliberately asserts
// only the quiescent invariant that survives either serialisation: no
// connection is ever notified twice and the ledger drains.
func TestRaceConcurrentRefreshPublishesNoDuplicateRevocation(t *testing.T) {
	const rounds = 40
	const refreshers = 4
	const registrars = 4

	for round := 0; round < rounds; round++ {
		r := New()
		var seq atomic.Uint64
		r.Refresh(rotatingLoader(&seq))

		var p probe
		var wg sync.WaitGroup
		start := make(chan struct{})

		for i := 0; i < registrars; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for k := 0; k < 8; k++ {
					tc := &trackedConn{}
					rg, err := r.Register(r.Snapshot().AuthGen, tc.hook)
					if err != nil {
						if !errors.Is(err, ErrStaleGeneration) && !errors.Is(err, ErrFutureGeneration) {
							t.Errorf("unexpected register error: %v", err)
						}
						continue
					}
					tc.rg = rg
					p.add(tc)
				}
			}()
		}

		for i := 0; i < refreshers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for k := 0; k < 10; k++ {
					res := r.Refresh(rotatingLoader(&seq))
					if !res.OK {
						t.Errorf("refresher load failed: %v", res.Err)
					}
					if !res.Initialized && !res.Bumped {
						t.Error("a distinct token must bump or initialize")
					}
				}
			}()
		}

		close(start)
		wg.Wait()

		p.mu.Lock()
		for _, tc := range p.items {
			if got := tc.calls.Load(); got > 1 {
				t.Errorf("handle %d notified %d times, want at most 1", tc.rg.ID(), got)
			}
		}
		p.mu.Unlock()

		if got := r.RegistryStats().Panics; got != 0 {
			t.Errorf("hook panics: %d", got)
		}
		drain(t, r)
		p.converges(t, r)
	}
}
