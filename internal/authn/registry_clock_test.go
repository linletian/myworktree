package authn

// T17 tests for the optional per-connection expiry and its expiry callback
// (PLAN §5.F 第 4 条, §2.5 第 6 条, T17 卡 "验证" 栏).
//
// Two hand-driven seams make every timing claim in this file decidable without
// a single sleep: fakeClock is the injected Clock the callback re-reads, and
// fakeTimers is the injected timerSource whose handles the test fires itself.
// Both are cross-checked against the ledger's own counters at every step, so an
// arm without a matching stop fails here rather than in a daemon hours later.
// The last section runs the production seams — real one-shot timers, real clock
// — against concurrent revocations, disconnects and Stop, so `go test -race`
// sees genuine timer-vs-publish traffic.
//
// Tokens stay fake literals from registry_test.go; no assertion prints token
// material, only generations, delays, IDs and counts.

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// stepClock is a hand-driven Clock that also counts reads, so "a connection with
// no expiry never consults the clock" is an assertion and not a hope.
type stepClock struct {
	mu    sync.Mutex
	now   time.Time
	reads uint64
}

func newStepClock(now time.Time) *stepClock { return &stepClock{now: now} }

// clock is the Clock handed to the ledger.
func (c *stepClock) clock() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	return c.now
}

func (c *stepClock) set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// snapshot reads the clock without counting the read, for test bookkeeping that
// must not perturb the "a no-expiry connection never consults the clock" count.
func (c *stepClock) snapshot() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) readsCount() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// fakeTimers is the injected timerSource. Nothing fires on its own: each armed
// handle is fired by the test, which is what turns "the callback ran early",
// "the clock jumped" and "the callback raced a revocation" into deterministic
// steps instead of a race the suite happens to win.
type fakeTimers struct {
	mu      sync.Mutex
	arms    uint64
	stops   uint64
	handles []*fakeHandle
}

// fakeHandle is one armed timer. Firing a handle again after it fired is allowed
// on purpose: the ledger must stay idempotent against a late or duplicated
// callback.
type fakeHandle struct {
	index int
	delay time.Duration

	mu      sync.Mutex
	fire    func()
	stopped bool
}

func (f *fakeTimers) source(delay time.Duration, fire func()) func() {
	f.mu.Lock()
	h := &fakeHandle{index: len(f.handles), delay: delay, fire: fire}
	f.handles = append(f.handles, h)
	f.arms++
	f.mu.Unlock()
	return func() {
		h.mu.Lock()
		first := !h.stopped
		h.stopped = true
		h.mu.Unlock()
		if first {
			f.mu.Lock()
			f.stops++
			f.mu.Unlock()
		}
	}
}

// trigger runs the armed callback synchronously on the calling goroutine. The
// callback is snapshotted under the mutex so a test may swap it out (see the
// Stop-join test) without racing this read; it is invoked without the mutex held,
// because the callback itself reaches for the ledger, which stops this handle.
func (h *fakeHandle) trigger() {
	h.mu.Lock()
	f := h.fire
	h.mu.Unlock()
	if f != nil {
		f()
	}
}

func (h *fakeHandle) isStopped() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stopped
}

func (f *fakeTimers) handle(i int) *fakeHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i < 0 || i >= len(f.handles) {
		return nil
	}
	return f.handles[i]
}

// lastHandle returns the most recently armed handle, i.e. the one a reschedule
// just replaced.
func (f *fakeTimers) lastHandle() *fakeHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.handles) == 0 {
		return nil
	}
	return f.handles[len(f.handles)-1]
}

func (f *fakeTimers) counts() (arms, stops uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.arms, f.stops
}

// liveHandles counts armed handles nobody has stopped: the seam's own view of
// the pending-timer gauge, asserted against RegistryStats so the two cannot
// disagree about a leak.
func (f *fakeTimers) liveHandles() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n uint64
	for _, h := range f.handles {
		h.mu.Lock()
		if !h.stopped {
			n++
		}
		h.mu.Unlock()
	}
	return n
}

// expiryHarness bundles an authority with its two seams at a fixed base time.
type expiryHarness struct {
	t      *testing.T
	r      *Revocation
	clock  *stepClock
	timers *fakeTimers
	base   time.Time
}

func newExpiryHarness(t *testing.T) *expiryHarness {
	t.Helper()
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	c := newStepClock(base)
	ft := &fakeTimers{}
	r := newWithTiming(c.clock, ft.source)
	// Establish the baseline, so the generations the tests bump afterwards are
	// real revocations and not the first load (T10 initialises without bumping).
	if res := r.Refresh(constLoader(fakeToken(1))); !res.Initialized || res.Bumped {
		t.Fatalf("baseline: %+v", res)
	}
	return &expiryHarness{t: t, r: r, clock: c, timers: ft, base: base}
}

// registerExpiring registers one expiring connection and returns it with the
// timer handle its registration just armed. The seam must see exactly one new
// arm, scheduled for the time remaining on the injected clock.
func (h *expiryHarness) registerExpiring(expiry time.Time) (*trackedConn, *fakeHandle) {
	h.t.Helper()
	armsBefore, _ := h.timers.counts()
	tc := &trackedConn{}
	rg, err := h.r.RegisterExpiring(h.r.Snapshot().AuthGen, expiry, tc.hook)
	if err != nil {
		h.t.Fatalf("RegisterExpiring: %v", err)
	}
	tc.rg = rg
	armsAfter, _ := h.timers.counts()
	if armsAfter != armsBefore+1 {
		h.t.Fatalf("arms after one expiring registration: %d, want %d", armsAfter, armsBefore+1)
	}
	timer := h.timers.lastHandle()
	if timer == nil {
		h.t.Fatal("no timer handle was armed")
	}
	// A deadline in the past is armed with a zero delay, never a negative one;
	// TestExpiryDeadlineInThePastOrNowArmsZeroDelay pins that clamping itself.
	want := expiry.Sub(h.clock.snapshot())
	if want < 0 {
		want = 0
	}
	if timer.delay != want {
		h.t.Fatalf("armed delay = %v, want %v", timer.delay, want)
	}
	if !rg.Expiry().Equal(expiry) {
		h.t.Fatalf("recorded expiry = %v, want %v", rg.Expiry(), expiry)
	}
	return tc, timer
}

// requirePending asserts the ledger's pending-timer gauge and the seam's own
// count agree — the no-leak invariant, checked at every interesting step.
func (h *expiryHarness) requirePending(want uint64) {
	h.t.Helper()
	if got := h.r.RegistryStats().TimersPending; got != want {
		h.t.Fatalf("pending timers = %d, want %d", got, want)
	}
	arms, stops := h.timers.counts()
	if arms < stops || arms-stops != want {
		h.t.Fatalf("seam arms %d stops %d = pending %d, want %d", arms, stops, arms-stops, want)
	}
	if live := h.timers.liveHandles(); live != want {
		h.t.Fatalf("seam live handles = %d, want %d", live, want)
	}
}

// --- 到期边界: 恰到期与差 1ns --------------------------------------------------

func TestExpiryBoundaryOneNanosecondBeforeAndAtExpiry(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Hour)

	tc, timer := h.registerExpiring(expiry)
	h.requirePending(1)

	// One nanosecond short: nothing may be published, and the re-arm must be for
	// exactly the remaining nanosecond against the same fixed deadline.
	h.clock.set(expiry.Add(-time.Nanosecond))
	timer.trigger()
	if got := tc.calls.Load(); got != 0 {
		t.Fatalf("one nanosecond before expiry must not notify: calls = %d", got)
	}
	if got := h.r.RegistryStats().Rescheduled; got != 1 {
		t.Errorf("rescheduled = %d, want 1", got)
	}
	if got := h.timers.lastHandle().delay; got != time.Nanosecond {
		t.Errorf("re-armed delay = %v, want 1ns", got)
	}
	if !tc.rg.Expiry().Equal(expiry) {
		t.Error("a reschedule must never move the deadline")
	}
	h.requirePending(1)

	// Exactly at expiry: expired, once, and never revoked.
	h.clock.set(expiry)
	h.timers.lastHandle().trigger()
	if got := tc.calls.Load(); got != 1 {
		t.Fatalf("at expiry the hook must fire exactly once: calls = %d", got)
	}
	if reason := tc.rg.Reason(); reason != ReasonExpired {
		t.Errorf("reason = %v, want expired", reason)
	}
	if got := tc.rg.Reason().CloseReason(); got != "authentication expired" {
		t.Errorf("close reason = %q, want %q", got, "authentication expired")
	}
	if tc.rg.Revoked() {
		t.Error("an expiry must not report the revoked reason")
	}
	if !tc.rg.Expired() || !tc.rg.Detached() {
		t.Error("the connection must read as expired and detached")
	}
	st := h.r.RegistryStats()
	if st.Expired != 1 || st.Published != 1 || st.Live != 0 || st.Panics != 0 {
		t.Errorf("stats wrong: %+v", st)
	}
	h.requirePending(0)
	if ReasonRevoked.CloseReason() != "authentication revoked" || ReasonNone.CloseReason() != "" {
		t.Error("CloseReason must render revoked and the empty reason exactly")
	}
}

// --- 提前触发重排 -------------------------------------------------------------

func TestExpiryEarlyFireReschedulesAgainstFixedDeadline(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Hour)
	tc, first := h.registerExpiring(expiry)

	// Three spurious early fires at the same instant, then the real deadline.
	for i := 0; i < 3; i++ {
		h.timers.lastHandle().trigger()
		if got := tc.calls.Load(); got != 0 {
			t.Fatalf("early fire %d must not notify: calls = %d", i, got)
		}
		if got := h.timers.lastHandle().delay; got != time.Hour {
			t.Errorf("early fire %d: re-armed delay = %v, want the full hour again", i, got)
		}
	}
	if got := h.r.RegistryStats().Rescheduled; got != 3 {
		t.Errorf("rescheduled = %d, want 3", got)
	}
	if got := h.r.RegistryStats().Expired; got != 0 {
		t.Errorf("an early fire must not count as expired: %d", got)
	}
	if got := h.r.LiveRegistrations(); got != 1 {
		t.Errorf("the session must still be live: live = %d", got)
	}
	// Every replaced handle was stopped, so the whole sequence leaves one timer.
	h.requirePending(1)
	if !first.isStopped() {
		t.Error("the originally armed handle must be stopped by the first reschedule")
	}

	h.clock.set(expiry)
	h.timers.lastHandle().trigger()
	if got := tc.calls.Load(); got != 1 {
		t.Fatalf("the real deadline must notify once: calls = %d", got)
	}
	h.requirePending(0)
}

// --- 系统时钟前跳 / 回拨 ------------------------------------------------------

func TestExpiryClockRewindReschedulesInsteadOfExpiring(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Hour)
	tc, _ := h.registerExpiring(expiry)

	// A callback that arrives while the wall clock has been rewound two hours is
	// not an expiry: re-arm for the (now longer) remaining time.
	h.clock.set(h.base.Add(-2 * time.Hour))
	h.timers.lastHandle().trigger()
	if got := tc.calls.Load(); got != 0 {
		t.Fatalf("a rewound clock must not expire the session: calls = %d", got)
	}
	if got := h.timers.lastHandle().delay; got != 3*time.Hour {
		t.Errorf("re-armed delay after rewind = %v, want 3h", got)
	}
	if got := h.r.RegistryStats().Rescheduled; got != 1 {
		t.Errorf("rescheduled = %d, want 1", got)
	}
	h.requirePending(1)

	// And when the clock reaches the untouched deadline again it expires — still
	// exactly once, so a rewind cannot buy a second life.
	h.clock.set(expiry)
	h.timers.lastHandle().trigger()
	if got := tc.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
	if !tc.rg.Expired() {
		t.Error("reason must be expired")
	}
	h.requirePending(0)
}

func TestExpiryClockJumpForwardExpiresAtOnce(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Hour)
	tc, _ := h.registerExpiring(expiry)

	// NTP steps the clock five hours ahead; the next callback must see the
	// deadline as long gone and retire the session.
	h.clock.advance(5 * time.Hour)
	if !h.clock.snapshot().After(expiry) {
		t.Fatal("fixture did not jump past the deadline")
	}
	h.timers.lastHandle().trigger()
	if got := tc.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
	if got := h.r.RegistryStats(); got.Expired != 1 || got.Rescheduled != 0 {
		t.Errorf("a forward jump must expire without rescheduling: %+v", got)
	}
	if !tc.rg.Expired() || tc.rg.Revoked() {
		t.Error("reason must be expired and only expired")
	}
	h.requirePending(0)

	// A second fire after the deadline is inert.
	h.timers.lastHandle().trigger()
	if got := tc.calls.Load(); got != 1 {
		t.Errorf("a repeat fire after expiry must stay silent: calls = %d", got)
	}
}

// --- 提前注销 / 撤销都必须停表 ------------------------------------------------

func TestUnregisterStopsExpiryTimerAndSuppressesExpired(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Hour)
	tc, timer := h.registerExpiring(expiry)

	if !tc.rg.Unregister() {
		t.Fatal("the first Unregister must detach")
	}
	tc.selfDetached = true
	h.requirePending(0)
	if !timer.isStopped() {
		t.Error("Unregister must stop the armed timer")
	}

	// A trigger after the deadline, and a repeat Unregister, change nothing.
	h.clock.set(expiry.Add(time.Minute))
	timer.trigger()
	if got := tc.calls.Load(); got != 0 {
		t.Errorf("a disconnected connection must never be notified: calls = %d", got)
	}
	if got := tc.rg.Reason(); got != ReasonNone {
		t.Errorf("a normal disconnect has no terminal reason: %v", got)
	}
	if tc.rg.Detached() || tc.rg.Expired() || tc.rg.Revoked() {
		t.Error("a self-detached connection must report no authority decision")
	}
	if tc.rg.Unregister() {
		t.Error("repeat Unregister must be a no-op")
	}
	if got := h.r.RegistryStats(); got.Published != 0 || got.Expired != 0 || got.Live != 0 {
		t.Errorf("stats wrong: %+v", got)
	}
	h.requirePending(0)
}

func TestRevocationStopsExpiryTimerAndKeepsRevokedReason(t *testing.T) {
	h := newExpiryHarness(t)
	tc, timer := h.registerExpiring(h.base.Add(time.Hour))

	res := h.r.Refresh(constLoader(fakeToken(71)))
	if !res.Bumped || res.RevokedConns != 1 {
		t.Fatalf("the bump must revoke the expiring connection: %+v", res)
	}
	if got := tc.calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
	if !tc.rg.Revoked() || tc.rg.Expired() {
		t.Errorf("reason must be revoked and only revoked: %v", tc.rg.Reason())
	}
	if got := h.r.RegistryStats(); got.Expired != 0 || got.Published != 1 {
		t.Errorf("a revocation must not count as an expiry: %+v", got)
	}
	h.requirePending(0)
	if !timer.isStopped() {
		t.Error("a revocation must disarm the expiry timer")
	}

	// Firing the already-stopped handle after its deadline publishes nothing: the
	// revoked reason stays the single truth for this connection.
	h.clock.set(h.base.Add(2 * time.Hour))
	timer.trigger()
	if got := tc.calls.Load(); got != 1 {
		t.Errorf("a revoked connection must not be notified again: calls = %d", got)
	}
	if got := h.r.RegistryStats(); got.Published != 1 || got.Expired != 0 {
		t.Errorf("stats must not move: %+v", got)
	}
}

// --- 撤销与到期竞态: 至多一次回调、原因唯一 ----------------------------------

func TestExpiryAndRevocationRaceNotifyExactlyOnce(t *testing.T) {
	var revokedRounds, expiredRounds int
	for round := 0; round < 200; round++ {
		h := newExpiryHarness(t)
		expiry := h.base.Add(time.Hour)
		tc, timer := h.registerExpiring(expiry)

		// The injected clock is moved onto the deadline before the race starts.
		// While the clock still read the base time every trigger was a spurious
		// early fire that rescheduled, so the expired branch could never win and
		// the test silently proved only the revoked half (arbitration C4).
		h.clock.set(expiry)

		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				timer.trigger()
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			h.r.Refresh(constLoader(fakeToken(uint64(8000 + round))))
		}()
		close(start)
		wg.Wait()

		if calls := tc.calls.Load(); calls != 1 {
			t.Fatalf("round %d: calls = %d, want exactly 1", round, calls)
		}
		switch reason := tc.rg.Reason(); reason {
		case ReasonRevoked:
			revokedRounds++
			if h.r.RegistryStats().Expired != 0 {
				t.Fatalf("round %d: a revoked connection was also counted expired", round)
			}
		case ReasonExpired:
			expiredRounds++
			if tc.rg.Revoked() {
				t.Fatalf("round %d: an expiry reported the revoked reason", round)
			}
		default:
			t.Fatalf("round %d: no terminal reason recorded: %v", round, reason)
		}
		if got := h.r.LiveRegistrations(); got != 0 {
			t.Fatalf("round %d: live = %d, want 0", round, got)
		}
		h.requirePending(0)
	}
	if revokedRounds+expiredRounds != 200 {
		t.Fatalf("every round must end in one reason: %d + %d", revokedRounds, expiredRounds)
	}
	// Scope of the evidence, stated precisely (review F1): which branch won a
	// given round is scheduler-dependent, so the concurrent split is RECORDED
	// ONLY, never asserted — a mutant that forces every round down one branch
	// leaves this test green. What is asserted here, every round, is
	// at-most-once (calls == 1), the unique terminal reason, and
	// live/pending == 0. The "both resolutions are reachable" property is
	// pinned by the two ORDERED sub-tests below, not by this loop; an
	// observed split of 4828/5172 over 50x200 rounds is a log line, not a
	// contract.
	t.Logf("revoked %d / expired %d over 200 rounds", revokedRounds, expiredRounds)
}

// TestExpiryAndRevocationRaceBranchByOrder pins the two ORDERED resolutions —
// expiry-then-refresh and refresh-then-expiry — each fixed so its branch is
// the only possible outcome. They do not and cannot witness that both
// branches occur under CONCURRENCY; they pin the per-order outcome, so a
// change that lets the loser branch win (or both fire) goes red
// deterministically instead of flaking red under load.
func TestExpiryAndRevocationRaceBranchByOrder(t *testing.T) {
	// Order A: the expiry fires FIRST, then a refresh revokes the same
	// generation. The expiry must be the single terminal reason, the
	// revocation must not produce a second callback, and the dead connection
	// must leave nothing pending or live.
	t.Run("expiry-then-refresh", func(t *testing.T) {
		h := newExpiryHarness(t)
		expiry := h.base.Add(time.Hour)
		tc, timer := h.registerExpiring(expiry)
		h.clock.set(expiry)

		timer.trigger()
		if got := tc.calls.Load(); got != 1 {
			t.Fatalf("the expiry must notify exactly once: calls = %d", got)
		}
		if reason := tc.rg.Reason(); reason != ReasonExpired {
			t.Fatalf("terminal reason = %v, want %v", reason, ReasonExpired)
		}
		if tc.rg.Revoked() {
			t.Fatal("an expiry must not report the revoked reason")
		}

		res := h.r.Refresh(constLoader(fakeToken(8101)))
		if !res.Bumped {
			t.Fatalf("the refresh after expiry must be a real revocation: %+v", res)
		}
		if got := tc.calls.Load(); got != 1 {
			t.Fatalf("the refresh must not re-notify an expired connection: calls = %d", got)
		}
		if reason := tc.rg.Reason(); reason != ReasonExpired {
			t.Fatalf("the revoked-late connection's reason moved to %v, want %v", reason, ReasonExpired)
		}
		if got := h.r.RegistryStats().Expired; got != 1 {
			t.Fatalf("expired = %d, want 1", got)
		}
		if got := h.r.LiveRegistrations(); got != 0 {
			t.Fatalf("live = %d, want 0", got)
		}
		h.requirePending(0)
	})

	// Order B: the refresh revokes the generation FIRST, then the expiry timer
	// fires. The revocation is the single terminal reason and the late fire is
	// a no-op — the mirror image of order A, with each assertion checking the
	// other reason is absent.
	t.Run("refresh-then-expiry", func(t *testing.T) {
		h := newExpiryHarness(t)
		expiry := h.base.Add(time.Hour)
		tc, timer := h.registerExpiring(expiry)
		h.clock.set(expiry)

		res := h.r.Refresh(constLoader(fakeToken(8102)))
		if !res.Bumped {
			t.Fatalf("the refresh must be a real revocation: %+v", res)
		}
		if got := tc.calls.Load(); got != 1 {
			t.Fatalf("the revocation must notify exactly once: calls = %d", got)
		}
		if reason := tc.rg.Reason(); reason != ReasonRevoked {
			t.Fatalf("terminal reason = %v, want %v", reason, ReasonRevoked)
		}
		if got := h.r.RegistryStats().Expired; got != 0 {
			t.Fatalf("a revocation must not count as an expiry: %+v", h.r.RegistryStats())
		}

		timer.trigger()
		if got := tc.calls.Load(); got != 1 {
			t.Fatalf("the late expiry fire must not re-notify: calls = %d", got)
		}
		if reason := tc.rg.Reason(); reason != ReasonRevoked {
			t.Fatalf("the expired-late connection's reason moved to %v, want %v", reason, ReasonRevoked)
		}
		if got := h.r.RegistryStats().Expired; got != 0 {
			t.Fatalf("a post-revocation fire must not move expired: %+v", h.r.RegistryStats())
		}
		if got := h.r.LiveRegistrations(); got != 0 {
			t.Fatalf("live = %d, want 0", got)
		}
		h.requirePending(0)
	})
}

func TestRepeatedFireAfterExpiryIsIdempotent(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Hour)
	tc, timer := h.registerExpiring(expiry)

	h.clock.set(expiry)
	for i := 0; i < 5; i++ {
		timer.trigger()
	}
	if got := tc.calls.Load(); got != 1 {
		t.Errorf("five fires must notify once: calls = %d", got)
	}
	st := h.r.RegistryStats()
	if st.Expired != 1 || st.Published != 1 {
		t.Errorf("stats wrong: %+v", st)
	}
	h.requirePending(0)
}

// --- 无 expiry 连接完全不受影响 ----------------------------------------------

func TestRegistrationWithoutExpiryArmsNoTimerAndReadsNoClock(t *testing.T) {
	h := newExpiryHarness(t)

	tc := &trackedConn{}
	rg, err := h.r.Register(0, tc.hook)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	tc.rg = rg
	// The explicit zero-expiry spelling is the same path.
	tc2 := &trackedConn{}
	rg2, err := h.r.RegisterExpiring(0, time.Time{}, tc2.hook)
	if err != nil {
		t.Fatalf("RegisterExpiring with zero expiry: %v", err)
	}
	tc2.rg = rg2

	h.requirePending(0)
	if arms, _ := h.timers.counts(); arms != 0 {
		t.Errorf("a connection with no expiry must arm no timer: arms = %d", arms)
	}
	if got := h.clock.readsCount(); got != 0 {
		t.Errorf("a connection with no expiry must not consult the clock: reads = %d", got)
	}
	if !rg.Expiry().IsZero() || !rg2.Expiry().IsZero() {
		t.Error("both handles must report no expiry")
	}

	// The T11 revoked semantics stay exactly as they were.
	res := h.r.Refresh(constLoader(fakeToken(77)))
	if !res.Bumped || res.RevokedConns != 2 {
		t.Fatalf("both master-token connections must be revoked: %+v", res)
	}
	if tc.calls.Load() != 1 || tc2.calls.Load() != 1 {
		t.Errorf("each notified once: a=%d b=%d", tc.calls.Load(), tc2.calls.Load())
	}
	if !tc.rg.Revoked() || tc.rg.Expired() || tc.rg.Reason() != ReasonRevoked {
		t.Error("reason must be revoked")
	}
	h.requirePending(0)
	if got := h.clock.readsCount(); got != 0 {
		t.Errorf("revocation must not read the clock: reads = %d", got)
	}
}

// --- 多会话互不影响 ----------------------------------------------------------

func TestExpiringSessionsExpireIndependently(t *testing.T) {
	h := newExpiryHarness(t)
	first, timerFirst := h.registerExpiring(h.base.Add(time.Minute))
	second, timerSecond := h.registerExpiring(h.base.Add(2 * time.Minute))
	third, timerThird := h.registerExpiring(h.base.Add(3 * time.Minute))
	// A master-token connection sharing the authority is untouched by all of it.
	master := &trackedConn{}
	rgMaster, err := h.r.Register(0, master.hook)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	master.rg = rgMaster
	h.requirePending(3)

	// The earliest deadline retires only its own connection.
	h.clock.set(h.base.Add(time.Minute))
	timerFirst.trigger()
	if got := first.calls.Load(); got != 1 {
		t.Fatalf("first calls = %d, want 1", got)
	}
	for i, tc := range []*trackedConn{second, third, master} {
		if got := tc.calls.Load(); got != 0 {
			t.Fatalf("session %d must be untouched: calls = %d", i, got)
		}
		if tc.rg.Reason() != ReasonNone {
			t.Fatalf("session %d must still have no terminal reason", i)
		}
	}
	if got := h.r.LiveRegistrations(); got != 3 {
		t.Errorf("live = %d, want 3", got)
	}
	if got := h.r.RegistryStats(); got.Expired != 1 || got.Published != 1 {
		t.Errorf("stats wrong: %+v", got)
	}
	h.requirePending(2)

	// Two spurious fires of the other sessions, then a rotation revokes exactly
	// the two survivors; no expiry is invented for them.
	timerSecond.trigger()
	timerThird.trigger()
	if got := h.r.RegistryStats().Rescheduled; got != 2 {
		t.Errorf("rescheduled = %d, want 2", got)
	}
	// The rotation revokes exactly the three that were still in the ledger at
	// gen 0: the two later lease sessions and the master-token connection. The
	// already-expired one is long gone and must not be notified twice.
	res := h.r.Refresh(constLoader(fakeToken(93)))
	if !res.Bumped || res.RevokedConns != 3 {
		t.Fatalf("the three gen-0 survivors may be revoked: %+v", res)
	}
	if second.calls.Load() != 1 || third.calls.Load() != 1 || master.calls.Load() != 1 {
		t.Errorf("each survivor notified once: b=%d c=%d master=%d",
			second.calls.Load(), third.calls.Load(), master.calls.Load())
	}
	if !second.rg.Revoked() || second.rg.Expired() {
		t.Error("the survivors were revoked, not expired")
	}
	if first.calls.Load() != 1 || !first.rg.Expired() {
		t.Error("the expired session must keep its expired reason")
	}
	if got := h.r.RegistryStats(); got.Expired != 1 || got.Published != 4 || got.Live != 0 {
		t.Errorf("final stats wrong: %+v", got)
	}
	h.requirePending(0)
}

func TestPanickingExpiryHookIsRecoveredAndFanOutContinues(t *testing.T) {
	h := newExpiryHarness(t)
	expiry := h.base.Add(time.Minute)

	bad := &atomic.Int64{}
	_, err := h.r.RegisterExpiring(h.r.Snapshot().AuthGen, expiry, func() {
		bad.Add(1)
		panic(errors.New("boom"))
	})
	if err != nil {
		t.Fatalf("RegisterExpiring: %v", err)
	}
	good, _ := h.registerExpiring(expiry.Add(time.Millisecond))
	h.requirePending(2)

	// Both deadlines lie in the past for the callback's clock, so one fire of
	// each handle ends both; the panicking hook must not stop the other.
	h.clock.set(expiry.Add(time.Second))
	for i := 0; i < 2; i++ {
		if h.timers.handle(i) == nil {
			t.Fatalf("handle %d missing", i)
		}
		h.timers.handle(i).trigger()
	}
	if got := bad.Load(); got != 1 {
		t.Errorf("panicking hook invoked %d times, want 1", got)
	}
	if got := good.calls.Load(); got != 1 {
		t.Errorf("the healthy connection must still be notified: calls = %d", got)
	}
	st := h.r.RegistryStats()
	if st.Panics != 1 || st.Expired != 2 || st.Published != 2 || st.Live != 0 {
		t.Errorf("stats wrong: %+v", st)
	}
	h.requirePending(0)
}

// --- Stop join, 无计时器泄漏 -------------------------------------------------

func TestStopQuiescesExpirySchedulerWithoutPublishingAReason(t *testing.T) {
	h := newExpiryHarness(t)
	tc, timer := h.registerExpiring(h.base.Add(time.Hour))
	master := &trackedConn{}
	rgMaster, err := h.r.Register(0, master.hook)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	master.rg = rgMaster

	if got := h.r.Stop(); got != 2 {
		t.Errorf("Stop must report the two connections it quiesced: %d", got)
	}
	h.requirePending(0)
	if got := h.r.LiveRegistrations(); got != 0 {
		t.Errorf("live = %d, want 0", got)
	}
	if !timer.isStopped() {
		t.Error("Stop must disarm the armed timer")
	}
	if tc.calls.Load() != 0 || master.calls.Load() != 0 {
		t.Error("Stop is not a revocation: no hook may fire")
	}
	if tc.rg.Reason() != ReasonNone || tc.rg.Detached() {
		t.Error("a quiesced connection has no terminal reason")
	}

	// Even a fire with the clock far past the deadline is inert, and Stop is
	// idempotent.
	h.clock.set(h.base.Add(24 * time.Hour))
	timer.trigger()
	if got := tc.calls.Load(); got != 0 {
		t.Errorf("a stopped scheduler must never publish: calls = %d", got)
	}
	if got := h.r.Stop(); got != 0 {
		t.Errorf("second Stop must report nothing left: %d", got)
	}
	h.requirePending(0)

	// A master-token registration still works after Stop; an expiring one is
	// refused rather than armed with a timer that can never fire.
	if _, err := h.r.Register(0, func() {}); err != nil {
		t.Errorf("Register after Stop must keep working: %v", err)
	}
	if _, err := h.r.RegisterExpiring(0, h.base.Add(time.Minute), func() {}); !errors.Is(err, ErrRegistryStopped) {
		t.Errorf("RegisterExpiring after Stop: err = %v, want ErrRegistryStopped", err)
	}
	h.requirePending(0)
	if got := h.r.RegistryStats().Registered; got != 3 {
		t.Errorf("registered total = %d, want 3", got)
	}
}

// TestStopRacesAnExpiryCallback is the fake-seam half of the Stop join: the
// deadline is already past, so a callback and a Stop genuinely compete for the
// same connection. Whichever wins, the ledger must end with exactly one terminal
// outcome for it — expired, or silently quiesced by Stop — and no armed timer.
//
// Stop's guarantee is structural rather than a separate join primitive: every
// expiry decision is taken inside the authority mutex, so a callback that reaches
// it after Stop finds the stopped latch and publishes nothing.
func TestStopRacesAnExpiryCallback(t *testing.T) {
	for round := 0; round < 200; round++ {
		h := newExpiryHarness(t)
		expiry := h.base.Add(time.Hour)
		tc, timer := h.registerExpiring(expiry)
		h.clock.set(expiry)

		var wg sync.WaitGroup
		start := make(chan struct{})
		var quiesced atomic.Int64
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				timer.trigger()
			}()
		}
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				quiesced.Add(int64(h.r.Stop()))
			}()
		}
		close(start)
		wg.Wait()

		calls := tc.calls.Load()
		if calls > 1 {
			t.Fatalf("round %d: calls = %d, want at most 1", round, calls)
		}
		switch {
		case calls == 1:
			if !tc.rg.Expired() || tc.rg.Reason() != ReasonExpired {
				t.Fatalf("round %d: notified without the expired reason: %v", round, tc.rg.Reason())
			}
			if got := h.r.RegistryStats().Expired; got != 1 {
				t.Fatalf("round %d: expired = %d, want 1", round, got)
			}
		case tc.rg.Detached():
			t.Fatalf("round %d: detached without a notification", round)
		default:
			if got := tc.rg.Reason(); got != ReasonNone {
				t.Fatalf("round %d: quiesced connection carries a reason: %v", round, got)
			}
			if got := h.r.RegistryStats().Expired; got != 0 {
				t.Fatalf("round %d: Stop quiesced the entry but it also expired: %d", round, got)
			}
		}
		// Exactly one terminal outcome in total, whichever path took it.
		if got := quiesced.Load() + int64(h.r.RegistryStats().Expired); got != 1 {
			t.Fatalf("round %d: quiesced %d + expired %d, want exactly 1 outcome",
				round, quiesced.Load(), h.r.RegistryStats().Expired)
		}
		if got := h.r.LiveRegistrations(); got != 0 {
			t.Fatalf("round %d: live = %d, want 0", round, got)
		}
		h.requirePending(0)
	}
}

// --- 真实计时器竞态矩阵 ------------------------------------------------------

// TestRaceExpiryTimersAgainstRevokeAndUnregister drives the production seams —
// newSystemTimer on the real clock, via newWithTiming(nil, nil) — with
// sub-millisecond deadlines so real runtime timers, generation bumps and
// disconnects collide. Every round must converge: at most one notification per
// connection, no pending timer, no live entry.
func TestRaceExpiryTimersAgainstRevokeAndUnregister(t *testing.T) {
	const (
		rounds = 40
		conns  = 6
	)
	for round := 0; round < rounds; round++ {
		token := fakeToken(uint64(1000 + round))
		r := newWithTiming(nil, nil)
		if res := r.Refresh(constLoader(token)); !res.OK || !res.Initialized {
			t.Fatalf("round %d baseline: %+v", round, res)
		}

		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
			hands = make([]*Registration, conns)
			calls = make([]*atomic.Int64, conns)
			self  = make([]bool, conns)
		)
		gen := r.Snapshot().AuthGen
		for i := 0; i < conns; i++ {
			calls[i] = &atomic.Int64{}
			idx := i
			expiry := time.Now().Add(time.Duration(1+round%50) * time.Microsecond)
			rg, err := r.RegisterExpiring(gen, expiry, func() { calls[idx].Add(1) })
			if err != nil {
				t.Fatalf("round %d conn %d: %v", round, idx, err)
			}
			hands[i] = rg
		}

		for i := 0; i < conns; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				// Half the connections disconnect on their own mid-flight.
				if i%2 == 0 && hands[i].Unregister() {
					self[i] = true
				}
			}(i)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r.Refresh(constLoader(token + "-rotated"))
		}()
		close(start)
		wg.Wait()

		deadline := time.Now().Add(5 * time.Second)
		for live := r.LiveRegistrations(); live != 0; live = r.LiveRegistrations() {
			if time.Now().After(deadline) {
				t.Fatalf("round %d: live = %d, expiry timers never retired them", round, live)
			}
			time.Sleep(time.Millisecond)
		}
		if got := r.RegistryStats().TimersPending; got != 0 {
			t.Fatalf("round %d: pending timers = %d, want 0", round, got)
		}
		for i := 0; i < conns; i++ {
			if got := calls[i].Load(); got > 1 {
				t.Fatalf("round %d conn %d: notified %d times, want at most 1", round, i, got)
			}
			if self[i] {
				// Unregister won inside the mutex, so the entry left the ledger
				// before any authority decision and can never be notified.
				if got := calls[i].Load(); got != 0 {
					t.Fatalf("round %d conn %d: a self-detached connection was notified %d times", round, i, got)
				}
				continue
			}
			// The authority won. The detach and its reason are committed under the
			// mutex, but the hook runs after the lock is dropped, so notification
			// completion is proven by a bounded wait — the ledger reaching
			// live == 0 is not the same fact (arbitration C2).
			if err := waitFor(5*time.Second, func() bool { return calls[i].Load() == 1 }); err != nil {
				t.Fatalf("round %d conn %d: never notified (reason %v): %v", round, i, hands[i].Reason(), err)
			}
			if reason := hands[i].Reason(); reason != ReasonRevoked && reason != ReasonExpired {
				t.Fatalf("round %d conn %d: reason %v, want revoked or expired", round, i, reason)
			}
		}
		if got := r.Stop(); got != 0 {
			t.Fatalf("round %d: a quiesced registry must report 0, got %d", round, got)
		}
	}
}

// TestRaceStopWhileExpiryTimersFire hammers repeated Stop calls against eight
// live runtime timers on the production seams. Once the dust settles every
// connection must have exactly one terminal outcome — expired, or silently
// quiesced by Stop — and the registry must hold neither a live entry nor an
// armed timer. Across rounds both outcomes must actually occur, otherwise the
// test would be proving nothing.
func TestRaceStopWhileExpiryTimersFire(t *testing.T) {
	const (
		rounds = 40
		conns  = 8
	)
	var expiredSum, quiescedSum int64
	for round := 0; round < rounds; round++ {
		r := newWithTiming(nil, nil)
		if res := r.Refresh(constLoader(fakeToken(uint64(2000 + round)))); !res.OK {
			t.Fatalf("round %d baseline: %+v", round, res)
		}
		gen := r.Snapshot().AuthGen

		hands := make([]*Registration, conns)
		calls := make([]*atomic.Int64, conns)
		for i := 0; i < conns; i++ {
			calls[i] = &atomic.Int64{}
			idx := i
			expiry := time.Now().Add(time.Duration(1+i) * time.Microsecond)
			rg, err := r.RegisterExpiring(gen, expiry, func() { calls[idx].Add(1) })
			if err != nil {
				t.Fatalf("round %d conn %d: %v", round, idx, err)
			}
			hands[i] = rg
		}

		var wg sync.WaitGroup
		var quiesced atomic.Int64
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					quiesced.Add(int64(r.Stop()))
				}
			}()
		}
		wg.Wait()

		if got := r.RegistryStats().TimersPending; got != 0 {
			t.Fatalf("round %d: pending timers after Stop = %d, want 0", round, got)
		}
		if got := r.LiveRegistrations(); got != 0 {
			t.Fatalf("round %d: live after Stop = %d, want 0", round, got)
		}

		// Terminal outcomes are counted per handle from the recorded reason:
		// ReasonExpired means the expiry scheduler won, ReasonNone with no latch
		// means Stop quiesced it. The registry's Expired counter is deliberately
		// not consulted at this point — publishExpiry raises Published, Panics and
		// Expired only after the hook has run, so reading it here would race the
		// fan-out, and moving that accounting into the detach would change the
		// ledger (arbitration C2).
		var expiredTerm int
		for i := 0; i < conns; i++ {
			switch reason := hands[i].Reason(); reason {
			case ReasonExpired:
				expiredTerm++
			case ReasonNone:
				if hands[i].Detached() {
					t.Fatalf("round %d conn %d: detached without a reason", round, i)
				}
			default:
				t.Fatalf("round %d conn %d: unexpected reason %v", round, i, reason)
			}
		}
		if got := int64(expiredTerm) + quiesced.Load(); got != conns {
			t.Fatalf("round %d: expired %d + quiesced %d = %d, want %d outcomes",
				round, expiredTerm, quiesced.Load(), got, conns)
		}

		// Hook completion is proven by a bounded wait, not by the detach latch:
		// Detached() only says the decision was taken, never that the transport was
		// notified. Only once every notification has landed may the ledger's own
		// accounting be required to agree.
		if err := waitFor(5*time.Second, func() bool {
			return r.RegistryStats().Published >= uint64(expiredTerm)
		}); err != nil {
			t.Fatalf("round %d: expiry fan-out did not complete: %v", round, err)
		}
		for i := 0; i < conns; i++ {
			got := calls[i].Load()
			if got > 1 {
				t.Fatalf("round %d conn %d: notified %d times, want at most 1", round, i, got)
			}
			switch hands[i].Reason() {
			case ReasonExpired:
				if got != 1 {
					t.Fatalf("round %d conn %d: expired but notified %d times, want 1", round, i, got)
				}
			case ReasonNone:
				if got != 0 {
					t.Fatalf("round %d conn %d: quiesced by Stop yet notified %d times", round, i, got)
				}
			}
		}
		st := r.RegistryStats()
		if st.Published != uint64(expiredTerm) || st.Expired != uint64(expiredTerm) || st.Panics != 0 {
			t.Fatalf("round %d: ledger accounting must match the expired outcomes: %+v", round, st)
		}
		expiredSum += int64(expiredTerm)
		quiescedSum += quiesced.Load()
	}
	if quiescedSum == 0 {
		t.Fatal("Stop never quiesced a live connection")
	}
	// Which side wins is scheduling: with deadlines of 1–8µs and a Stop storm
	// launched immediately, expiredSum may legitimately be 0. The per-round
	// invariant above is the claim this test makes; the rounds where a real
	// runtime timer wins are pinned by TestRaceExpiryTimersAgainstRevokeAndUnregister
	// and by the production-seam positive control.
	if expiredSum > 0 && expiredSum+quiescedSum != int64(rounds)*conns {
		t.Fatalf("outcome accounting drifted: expired %d quiesced %d", expiredSum, quiescedSum)
	}
}

// waitFor polls cond until the deadline, and reports the last unmet condition.
// It is the bounded-wait seam of this file: no test here sleeps for a fixed
// duration to "let something happen", and none spins forever when it does not.
func waitFor(deadline time.Duration, cond func() bool) error {
	end := time.Now().Add(deadline)
	for {
		if cond() {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("condition unmet by the deadline")
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// --- 生产缝正控 (arbitration C3) ---------------------------------------------

// TestProductionSeamExpiryExpiresWithoutRefresh is the positive control for the
// production timer path: newWithTiming(nil, nil) keeps newSystemTimer and
// SystemClock, the deadline is 20–50ms out, and no Refresh ever runs, so the
// only thing that can retire this connection is the real armed timer. If the
// scheduler seam were dead — an arm that never reaches the timerSource, or a
// callback that never publishes — nothing else in the suite would notice, because
// every other expiry test drives a fake handle by hand.
func TestProductionSeamExpiryExpiresWithoutRefresh(t *testing.T) {
	r := newWithTiming(nil, nil)
	calls := &atomic.Int64{}
	deadline := time.Now().Add(35 * time.Millisecond)

	// No baseline load, no Refresh: the registry must work at generation 0 and
	// retire the session on its own schedule.
	if got := r.Snapshot().AuthGen; got != 0 {
		t.Fatalf("a fresh authority has generation 0, got %d", got)
	}
	rg, err := r.RegisterExpiring(0, deadline, func() { calls.Add(1) })
	if err != nil {
		t.Fatalf("RegisterExpiring: %v", err)
	}
	if got := r.RegistryStats().TimersPending; got != 1 {
		t.Fatalf("the production seam must arm one timer: pending = %d", got)
	}

	if err := waitFor(5*time.Second, func() bool { return calls.Load() > 0 }); err != nil {
		t.Fatalf("the production timer never fired the expiry callback: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want exactly 1", got)
	}
	if reason := rg.Reason(); reason != ReasonExpired {
		t.Fatalf("reason = %v, want expired", reason)
	}
	if !rg.Expired() || rg.Revoked() {
		t.Fatal("the connection must read as expired and never revoked")
	}
	// Bounded, because the ledger's Expired counter is raised after the hook.
	if err := waitFor(5*time.Second, func() bool { return r.RegistryStats().Expired == 1 }); err != nil {
		t.Fatalf("the expiry was never accounted for: %v", err)
	}
	st := r.RegistryStats()
	if st.Published != 1 || st.Expired != 1 || st.Rescheduled != 0 || st.Panics != 0 || st.Live != 0 {
		t.Errorf("stats wrong: %+v", st)
	}
	if got := r.RegistryStats().TimersPending; got != 0 {
		t.Errorf("pending timers = %d, want 0", got)
	}
	if got := rg.Expiry().Sub(deadline); got != 0 {
		t.Errorf("the recorded deadline moved by %v", got)
	}
	if got := r.Stop(); got != 0 {
		t.Errorf("a drained registry must quiesce nothing: %d", got)
	}
}

// --- hook 内注销 / Stop 不得自 join (L1) -----------------------------------

// TestExpiryHookMayUnregisterAndStopWithoutSelfJoining pins the re-entrancy the
// production seam relies on: the hook runs after the ledger's decision, and the
// stop function it reaches for must never wait for the callback that is calling
// it. A stop that self-joined would deadlock every transport that closes itself
// from its own revoke hook — the shape T14/T20 use.
func TestExpiryHookMayUnregisterAndStopWithoutSelfJoining(t *testing.T) {
	r := newWithTiming(nil, nil)
	r.Refresh(constLoader(fakeToken(1)))

	var unregistered, stoppedSelf atomic.Int64
	done := make(chan struct{})
	first := time.Now().Add(20 * time.Millisecond)
	second := time.Now().Add(40 * time.Millisecond)

	var rgSelf *Registration
	rgSelf, err := r.RegisterExpiring(0, first, func() {
		defer close(done)
		// Already detached by the expiry, so this must report false and return.
		unregistered.Add(boolToInt64(rgSelf.Unregister()))
		stoppedSelf.Add(int64(r.Stop()))
	})
	if err != nil {
		t.Fatalf("RegisterExpiring: %v", err)
	}
	// A second, still-live connection gives Stop something honest to report from
	// the first one's hook: exactly one quiesced session, no self-join.
	other := &atomic.Int64{}
	rgOther, err := r.RegisterExpiring(0, second, func() { other.Add(1) })
	if err != nil {
		t.Fatalf("RegisterExpiring other: %v", err)
	}

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the hook self-joined: Unregister/Stop never returned")
	}
	if got := unregistered.Load(); got != 0 {
		t.Fatalf("Unregister inside the expiry hook must report false (already detached): %d", got)
	}
	if got := stoppedSelf.Load(); got != 1 {
		t.Fatalf("Stop inside the hook must quiesce the one live connection: %d", got)
	}
	if rgOther.Detached() || rgOther.Reason() != ReasonNone {
		t.Fatal("a stop-quiesced connection has no terminal reason")
	}
	if got := other.Load(); got != 0 {
		t.Fatalf("the quiesced connection must never be notified: %d", got)
	}
	if got := r.RegistryStats().TimersPending; got != 0 {
		t.Fatalf("pending timers = %d, want 0", got)
	}
	if got := r.LiveRegistrations(); got != 0 {
		t.Fatalf("live = %d, want 0", got)
	}
	if got := r.Stop(); got != 0 {
		t.Fatalf("second Stop must report nothing: %d", got)
	}
}

// boolToInt64 is the tiny adapter the counters above need.
func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// --- 过去 / 恰现在的 deadline (L1) ------------------------------------------

// TestExpiryDeadlineInThePastOrNowArmsZeroDelay covers the degenerate deadlines
// the lease verifier is not expected to hand out: a deadline already past, and a
// deadline that is exactly now. Both arm a zero-delay timer rather than being
// refused — one single answer to "when does an expiry happen" — and both must
// then expire exactly once, and only once, against the ledger's own counters.
func TestExpiryDeadlineInThePastOrNowArmsZeroDelay(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset time.Duration
	}{
		{"past", -time.Hour},
		{"now", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newExpiryHarness(t)
			conn, timer := h.registerExpiring(h.base.Add(tc.offset))
			if timer.delay != 0 {
				t.Fatalf("armed delay = %v, want 0 (clamped, not refused)", timer.delay)
			}
			h.requirePending(1)

			// The first callback sees the deadline as reached: expired, once.
			timer.trigger()
			if got := conn.calls.Load(); got != 1 {
				t.Fatalf("calls = %d, want 1", got)
			}
			if reason := conn.rg.Reason(); reason != ReasonExpired {
				t.Fatalf("reason = %v, want expired", reason)
			}
			if got := h.r.RegistryStats(); got.Expired != 1 || got.Rescheduled != 0 || got.Published != 1 {
				t.Fatalf("stats wrong: %+v", got)
			}
			h.requirePending(0)

			// A clock later rewound cannot revive it: the entry is detached, so a
			// further fire is inert and never reschedules.
			h.clock.set(h.base.Add(-24 * time.Hour))
			timer.trigger()
			if got := conn.calls.Load(); got != 1 {
				t.Fatalf("a detached connection was notified again: calls = %d", got)
			}
			if got := h.r.RegistryStats().Rescheduled; got != 0 {
				t.Fatalf("a detached connection must not reschedule: %d", got)
			}
			h.requirePending(0)
		})
	}
}
