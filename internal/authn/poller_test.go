package authn

// Poller tests for T12 (PLAN §2.2 第 2/4 条, §5.A 第 6–7 条, §6.1 行「轮询
// 有界且可停止」). Every token here is a fake literal produced by the helpers of
// the sibling test files; no test reads a real user configuration path and no
// assertion prints a token value.
//
// Timing discipline: the deterministic proofs are driven by manualTicker, which
// hands ticks over by handshake and can freeze one in flight through a gate in
// the Loader, plus scriptedPollLoader, which replays a fixed outcome script. Only
// two tests use a real ticker, and both compress the period to a few
// milliseconds. No claim in this file rests on a long sleep: the sleeps here are
// millisecond-scale settle loops with a generous deadline, used only to let a
// counter reach a value that is then asserted.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// --- harness -------------------------------------------------------------

// settleBudget bounds the settle loops. It is slack for a loaded machine, not a
// statement of the contract.
const settleBudget = 2 * time.Second

func waitForPoll(t *testing.T, budget time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(budget)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", budget, what)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForTicks(t *testing.T, p *Poller, completed uint64) {
	t.Helper()
	waitForPoll(t, settleBudget, fmt.Sprintf("tick %d to be applied", completed), func() bool {
		return p.Stats().Completed >= completed
	})
}

// waitForTickerCreated waits until the poller's goroutine has built its tick
// source. Start only spawns the goroutine, so a count read immediately after
// Start proves nothing; waiting for the winner's ticker first is also what makes
// "the loser created none" a real assertion rather than a race against zero.
func waitForTickerCreated(t *testing.T, mt *manualTicker, want int) {
	t.Helper()
	waitForPoll(t, settleBudget, fmt.Sprintf("tick source number %d to be created", want), func() bool {
		created, _ := mt.counts()
		return created >= want
	})
}

// requirePollerJoined asserts no poller goroutine outlived Stop.
func requirePollerJoined(t *testing.T, baseline int) {
	t.Helper()
	waitForPoll(t, settleBudget, "the poller goroutine to exit after Stop", func() bool {
		return runtime.NumGoroutine() <= baseline
	})
}

// requireSinglePoller asserts that exactly one extra goroutine exists — the
// poller's own loop — so "at most one active goroutine per Revocation" is
// measured, not just claimed. minGoroutines samples repeatedly so a transient
// goroutine elsewhere cannot make the bound look violated.
func requireSinglePoller(t *testing.T, baseline int) {
	t.Helper()
	waitForPoll(t, settleBudget, "the poller goroutine to exist", func() bool {
		return runtime.NumGoroutine() >= baseline+1
	})
	if got := minGoroutines(20); got != baseline+1 {
		t.Errorf("goroutines = %d, want exactly %d (baseline %d plus the single poller loop)", got, baseline+1, baseline)
	}
}

func minGoroutines(samples int) int {
	min := runtime.NumGoroutine()
	for i := 0; i < samples; i++ {
		time.Sleep(time.Millisecond)
		if got := runtime.NumGoroutine(); got < min {
			min = got
		}
	}
	return min
}

func waitDone(t *testing.T, wg *sync.WaitGroup, budget time.Duration, what string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(budget):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// manualTicker is the hand-driven tickSource. With capacity 0 every push is a
// real handshake with the poller's select, so a refused push is direct evidence
// that no loop is listening; with capacity > 0 ticks can be parked in the buffer
// to prove that a requested Stop beats a pending tick.
type manualTicker struct {
	c chan time.Time

	mu       sync.Mutex
	interval time.Duration
	created  int
	stopped  int
}

func newManualTicker(capacity int) *manualTicker {
	if capacity < 0 {
		capacity = 0
	}
	return &manualTicker{c: make(chan time.Time, capacity)}
}

func (m *manualTicker) source() tickSource {
	return func(d time.Duration) (<-chan time.Time, func()) {
		m.mu.Lock()
		m.created++
		m.interval = d
		m.mu.Unlock()
		return m.c, func() {
			m.mu.Lock()
			m.stopped++
			m.mu.Unlock()
		}
	}
}

// push hands n ticks to the poller, reporting how many it actually took.
func (m *manualTicker) push(n int, budget time.Duration) int {
	deadline := time.After(budget)
	var took int
	for i := 0; i < n; i++ {
		select {
		case m.c <- time.Time{}:
			took++
		case <-deadline:
			return took
		}
	}
	return took
}

// park fills the buffer without waiting for a receiver.
func (m *manualTicker) park(n int) int {
	var filled int
	for i := 0; i < n; i++ {
		select {
		case m.c <- time.Time{}:
			filled++
		default:
			return filled
		}
	}
	return filled
}

func (m *manualTicker) pending() int { return len(m.c) }

func (m *manualTicker) counts() (created, stopped int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.created, m.stopped
}

func (m *manualTicker) seenInterval() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.interval
}

// errPollGateStuck only surfaces if a gated test is wedged for ten seconds, i.e.
// the poller ignored a token the test had already released.
var errPollGateStuck = errors.New("authn-test: tick gate timed out")

// scriptedPollLoader replays a fixed outcome script from the poller goroutine.
// Unlike scriptLoader it never calls t.Fatalf off the test goroutine. After the
// script is exhausted it repeats the last outcome, which is generation-neutral
// because repeating one value never bumps.
//
// With a gate, every load consumes one token first; a test that releases the
// tokens one by one can freeze a tick in flight and observe the exact moment the
// poller leaves the ticker behind.
type scriptedPollLoader struct {
	mu    sync.Mutex
	steps []outcome
	idx   int
	loads int
	gate  chan struct{}
}

func newScriptedPollLoader(steps ...outcome) *scriptedPollLoader {
	return &scriptedPollLoader{steps: steps}
}

// gated installs the gate and pre-releases passes loads, so the first passes
// loads (typically the seed refresh) run unobstructed and every later load waits.
func (l *scriptedPollLoader) gated(gate chan struct{}, passes int) *scriptedPollLoader {
	l.gate = gate
	for i := 0; i < passes; i++ {
		select {
		case gate <- struct{}{}:
		default:
		}
	}
	return l
}

func (l *scriptedPollLoader) load() (string, error) {
	l.mu.Lock()
	l.loads++
	i := l.idx
	if i >= len(l.steps) {
		i = len(l.steps) - 1
	} else {
		l.idx++
	}
	step := l.steps[i]
	gate := l.gate
	l.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-time.After(10 * time.Second):
			return "", errPollGateStuck
		}
	}
	return step.token, step.err
}

func (l *scriptedPollLoader) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.loads
}

// pollEventRecorder collects events and renders them, so both the debounce policy
// and the privacy property are inspectable.
type pollEventRecorder struct {
	mu     sync.Mutex
	events []PollEvent
	lines  bytes.Buffer
}

func (r *pollEventRecorder) hook(e PollEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
	fmt.Fprintf(&r.lines, "%s\n", e.String())
}

func (r *pollEventRecorder) taken() []PollEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]PollEvent, len(r.events))
	copy(out, r.events)
	return out
}

func (r *pollEventRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func (r *pollEventRecorder) rendered() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lines.String()
}

func eventKinds(events []PollEvent) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Kind()
	}
	return out
}

// describeSnapshot renders the non-credential fields of a Snapshot only.
func describeSnapshot(s Snapshot) string {
	return fmt.Sprintf("baseline=%v gen=%d lastOK=%v", s.BaselineSet, s.AuthGen, s.LastLoadOK)
}

// --- §5.A 第 6 条: one poller, default period, non-blocking Start ----------

// TestPollerDefaultsToOneSecondPeriodAndStartDoesNotBlock pins the production
// default of §2.2 第 2 条, shows Start performs no I/O itself, that the seed
// refresh establishes the baseline without waiting a whole period, and that the
// poller owns exactly one goroutine which Stop joins.
func TestPollerDefaultsToOneSecondPeriodAndStartDoesNotBlock(t *testing.T) {
	if DefaultPollInterval != time.Second {
		t.Fatalf("DefaultPollInterval = %v, want 1s", DefaultPollInterval)
	}

	rev := New()
	loader := newScriptedPollLoader(okStep("fake-t12-steady"))
	p := NewPoller(rev, loader.load)
	if got := p.Interval(); got != time.Second {
		t.Fatalf("Interval() = %v, want 1s", got)
	}

	baseline := minGoroutines(5)

	started := time.Now()
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Errorf("Start blocked for %v; it must not run the load itself", elapsed)
	}
	if !p.Running() {
		t.Error("Running() false right after Start")
	}
	if !rev.pollerSlotHeld() {
		t.Error("authority poller slot not held while running")
	}
	requireSinglePoller(t, baseline)

	waitForTicks(t, p, 1)
	if got := p.Stats().Ticks; got != 1 {
		t.Errorf("Ticks = %d after Start, want the single seed refresh", got)
	}
	snap := rev.Snapshot()
	if !snap.BaselineSet || snap.AuthGen != 0 || !snap.LastLoadOK {
		t.Errorf("the seed refresh did not establish a generation-0 baseline: %s", describeSnapshot(snap))
	}

	p.Stop()
	if p.Running() {
		t.Error("Running() true after Stop")
	}
	if rev.pollerSlotHeld() {
		t.Error("authority poller slot still held after Stop")
	}
	requirePollerJoined(t, baseline)

	// Start → Stop → Start is a clean restart with its own seed refresh.
	if err := p.Start(); err != nil {
		t.Fatalf("restart after Stop: %v", err)
	}
	waitForTicks(t, p, 2)
	if got := p.Stats().Ticks; got != 2 {
		t.Errorf("Ticks = %d after the restart, want 2 (one seed per run)", got)
	}
	requireSinglePoller(t, baseline)
	p.Stop()
	requirePollerJoined(t, baseline)
}

// TestRepeatedStartIsIdempotentSingleLoop pins the documented idempotence of
// Start: calls two and three are no-ops that spawn neither a goroutine nor a
// second ticker.
func TestRepeatedStartIsIdempotentSingleLoop(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep("fake-t12-steady"))
	p := newPollerWithTicker(rev, loader.load, 5*time.Millisecond, mt.source())

	baseline := minGoroutines(5)
	for i := 0; i < 3; i++ {
		if err := p.Start(); err != nil {
			t.Fatalf("Start call %d: %v", i+1, err)
		}
	}
	requireSinglePoller(t, baseline)

	waitForTicks(t, p, 1)
	if created, _ := mt.counts(); created != 1 {
		t.Errorf("tick sources created = %d, want exactly 1 over three Start calls", created)
	}
	if got := mt.seenInterval(); got != 5*time.Millisecond {
		t.Errorf("tick source saw %v, want the configured 5ms", got)
	}
	if got := loader.count(); got != 1 {
		t.Errorf("loads = %d, want only the seed refresh; no tick was pushed", got)
	}

	p.Stop()
	p.Stop()
	p.Stop()
	if created, stopped := mt.counts(); created != 1 || stopped != 1 {
		t.Errorf("ticker created/stopped = %d/%d, want 1/1: Stop must stop the ticker once", created, stopped)
	}
	requirePollerJoined(t, baseline)
	if p.Stats().Running {
		t.Error("Stats().Running true after Stop")
	}
}

// TestSecondPollerOnSameAuthorityIsRefused proves the structural enforcement of
// "one daemon, one poller" (§2.2 第 1/2/4 条): the second poller is refused
// before it spawns anything, a Stop on the refused poller cannot free the slot it
// never held, and the slot comes back once the owning poller has been joined.
func TestSecondPollerOnSameAuthorityIsRefused(t *testing.T) {
	rev := New()
	mtA, mtB := newManualTicker(0), newManualTicker(0)
	loadA := newScriptedPollLoader(okStep("fake-t12-A"))
	loadB := newScriptedPollLoader(okStep("fake-t12-A"))
	pA := newPollerWithTicker(rev, loadA.load, time.Millisecond, mtA.source())
	pB := newPollerWithTicker(rev, loadB.load, time.Millisecond, mtB.source())

	baseline := minGoroutines(5)
	if err := pA.Start(); err != nil {
		t.Fatalf("Start A: %v", err)
	}
	requireSinglePoller(t, baseline)

	if err := pB.Start(); err == nil {
		t.Fatal("Start B succeeded: two pollers ran against one authority")
	} else {
		requireErrIs(t, err, ErrPollerAlreadyRunning, "second poller on one authority")
	}
	if created, _ := mtB.counts(); created != 0 {
		t.Errorf("refused poller created %d tick sources, want 0", created)
	}
	if got := loadB.count(); got != 0 {
		t.Errorf("refused poller performed %d loads, want 0", got)
	}
	if got := minGoroutines(10); got != baseline+1 {
		t.Errorf("goroutines = %d, want one over baseline %d", got, baseline)
	}

	pB.Stop()
	if !rev.pollerSlotHeld() || !pA.Running() {
		t.Error("Stop on the refused poller disturbed the running one")
	}

	pA.Stop()
	requirePollerJoined(t, baseline)
	if rev.pollerSlotHeld() {
		t.Error("slot still held after the owning poller was joined")
	}
	if err := pB.Start(); err != nil {
		t.Fatalf("Start B after A stopped: %v", err)
	}
	waitForTicks(t, pB, 1)
	if got := loadB.count(); got != 1 {
		t.Errorf("loads = %d, want B's own seed refresh", got)
	}
	pB.Stop()
	requirePollerJoined(t, baseline)
}

// TestStopWithoutStartIsIdempotentNoOp pins the boundary that a poller which
// never ran can be stopped repeatedly without a panic and without ever having
// touched the authority.
func TestStopWithoutStartIsIdempotentNoOp(t *testing.T) {
	rev := New()
	loader := newScriptedPollLoader(okStep("fake-t12-unused"))
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, newManualTicker(0).source())

	baseline := minGoroutines(5)
	for i := 0; i < 3; i++ {
		p.Stop()
	}
	st := p.Stats()
	if st.Running || st.Ticks != 0 || st.Completed != 0 || st.Errors != 0 || st.Bumps != 0 {
		t.Errorf("Stats of an unstarted poller = %+v, want zeroes and not running", st)
	}
	if loader.count() != 0 {
		t.Errorf("unstarted poller performed %d loads", loader.count())
	}
	if rev.pollerSlotHeld() {
		t.Error("unstarted poller claimed the authority slot")
	}
	if got := rev.Snapshot().AuthGen; got != 0 {
		t.Errorf("AuthGen = %d, want an untouched generation 0", got)
	}

	if err := p.Start(); err != nil {
		t.Fatalf("Start after the no-op Stops: %v", err)
	}
	requireSinglePoller(t, baseline)
	p.Stop()
	requirePollerJoined(t, baseline)
}

// TestConcurrentStopsJoinTheSameLoop has five goroutines Stop one poller at
// once: every one must return only after the loop was joined, the ticker must be
// stopped exactly once, and no tick may be taken afterwards.
func TestConcurrentStopsJoinTheSameLoop(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep("fake-t12-steady"))
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the pushed tick was not taken by the poller")
	}
	waitForTicks(t, p, 2)

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.Stop()
		}()
	}
	waitDone(t, &wg, settleBudget, "five concurrent Stops to return")

	if created, stopped := mt.counts(); created != 1 || stopped != 1 {
		t.Errorf("ticker created/stopped = %d/%d, want 1/1", created, stopped)
	}
	requirePollerJoined(t, baseline)
	if got := mt.push(1, 50*time.Millisecond); got != 0 {
		t.Error("a tick was still taken after Stop had returned")
	}
	if got := loader.count(); got != 2 {
		t.Errorf("loads = %d, want the run frozen at 2", got)
	}
	if p.Running() || p.TickInFlight() {
		t.Errorf("Running=%v TickInFlight=%v after the joined Stops", p.Running(), p.TickInFlight())
	}
}

// --- §2.2 第 2 条: an external change is found with no API request ---------

// TestDetectsExternalRotationWithoutAnyAPIRequest is the headline evidence of
// T12: the token value is changed by "someone else" — an atomic the test mutates,
// standing in for the external `mw config` process — while the test performs no
// Refresh at all. The poller still discovers the rotation, publishes the
// revocation through T11's path and terminates the registration.
func TestDetectsExternalRotationWithoutAnyAPIRequest(t *testing.T) {
	const (
		before = "fake-t12-before-rotation"
		after  = "fake-t12-after-rotation"
	)

	rev := New()
	var external atomic.Value
	external.Store(before)
	loads := &atomic.Int64{}
	externalLoader := func() (string, error) {
		loads.Add(1)
		return external.Load().(string), nil
	}

	// Registration bound to the baseline generation, revoked by the poller's own
	// bump through the non-blocking hook contract of §2.2 第 6 条.
	revoked := make(chan struct{}, 1)
	rg, err := rev.Register(0, func() {
		select {
		case revoked <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatalf("Register at generation 0: %v", err)
	}

	rec := &pollEventRecorder{}
	p := NewPollerWithInterval(rev, externalLoader, 5*time.Millisecond)
	p.SetEventHook(rec.hook)

	baseline := minGoroutines(5)
	started := time.Now()
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPoll(t, settleBudget, "the seed refresh to establish the baseline", func() bool {
		return rev.Snapshot().BaselineSet
	})

	// The external modification. No request, no manual refresh, no hook call.
	external.Store(after)

	waitForPoll(t, settleBudget, "the poller to discover the external rotation", func() bool {
		return rev.Snapshot().AuthGen == 1
	})
	elapsed := time.Since(started)

	select {
	case <-revoked:
	case <-time.After(settleBudget):
		t.Fatal("the registration was never revoked by the poller's publish")
	}

	snap := rev.Snapshot()
	if snap.AuthGen != 1 {
		t.Errorf("AuthGen = %d, want 1", snap.AuthGen)
	}
	if snap.Token != after {
		t.Error("the snapshot does not carry the newly observed value")
	}
	if got := rev.LiveRegistrations(); got != 0 {
		t.Errorf("live registrations = %d, want 0", got)
	}
	if got := rev.RegistryStats().Published; got != 1 {
		t.Errorf("published hooks = %d, want exactly 1", got)
	}
	if !rg.Revoked() {
		t.Error("the registration does not report itself revoked")
	}

	// With a 5ms test period the detection bound is one period plus scheduling;
	// the production default of 1s is pinned separately by the constant test.
	if elapsed > 250*time.Millisecond {
		t.Errorf("detection took %v with a 5ms period", elapsed)
	}

	// Every load came from the poller: the test never refreshed, so loads and
	// poller attempts must be the same number.
	if got, want := loads.Load(), int64(p.Stats().Ticks); got != want {
		t.Errorf("loads = %d, poller ticks = %d; they must match because the test never refreshed", got, want)
	}
	// Cadence keeps running on its own: at a 5ms period a further 30ms must add
	// more loads without any request reaching the authority.
	waitForPoll(t, settleBudget, "the poller to keep polling on its own", func() bool {
		return loads.Load() >= 3
	})

	events := rec.taken()
	if len(events) != 2 {
		t.Fatalf("events = %d (%v), want the baseline and one revocation", len(events), eventKinds(events))
	}
	if events[0].Kind() != "initialized" {
		t.Errorf("first event kind = %q, want initialized", events[0].Kind())
	}
	if got := events[1]; got.Kind() != "revoked" || got.Revoked != 1 || got.Gen != 1 || got.PrevGen != 0 {
		t.Errorf("revocation event = %+v, want kind revoked gen 0->1 revoked=1", got)
	}

	p.Stop()
	requirePollerJoined(t, baseline)
	settled := loads.Load()
	time.Sleep(40 * time.Millisecond)
	if got := loads.Load(); got != settled {
		t.Errorf("loads grew from %d to %d after Stop: the poller is still polling", settled, got)
	}
}

// TestNoPollerIsStartedPerConnection proves §2.2 第 4 条 from the other side: a
// hundred registrations and deregistrations create no extra poller, no extra
// goroutine and not even one extra load.
func TestNoPollerIsStartedPerConnection(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep("fake-t12-steady"))
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	requireSinglePoller(t, baseline)

	gen := rev.Snapshot().AuthGen
	for i := 0; i < 100; i++ {
		rg, err := rev.Register(gen, func() {})
		if err != nil {
			t.Fatalf("Register %d: %v", i, err)
		}
		// A caller that wrongly gives each connection its own poller is refused by
		// the authority slot and never reaches a ticker.
		perConn := NewPollerWithInterval(rev, constLoader("fake-t12-steady"), time.Millisecond)
		if err := perConn.Start(); err == nil {
			t.Fatalf("connection %d obtained a second poller", i)
		} else {
			requireErrIs(t, err, ErrPollerAlreadyRunning, "per-connection poller")
		}
		perConn.Stop()
		if i%2 == 0 {
			rg.Unregister()
		}
	}

	requireSinglePoller(t, baseline)
	if created, _ := mt.counts(); created != 1 {
		t.Errorf("tick sources = %d, want 1", created)
	}
	if got := loader.count(); got != 1 {
		t.Errorf("loads = %d, want only the seed refresh: registrations must not poll", got)
	}
	if got := rev.LiveRegistrations(); got != 50 {
		t.Errorf("live registrations = %d, want the 50 that stayed registered", got)
	}

	p.Stop()
	requirePollerJoined(t, baseline)
}

// --- §6.1 行「轮询有界且可停止」-------------------------------------------

// TestManualTicksDriveRefreshAndStopEndsThem drives every tick by hand and
// asserts the exact load, tick and event counts at each step, then proves that
// after Stop nothing is taken any more.
func TestManualTicksDriveRefreshAndStopEndsThem(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(
		okStep("fake-t12-v0"), // seed → baseline gen 0
		okStep("fake-t12-v0"), // unchanged → quiet
		okStep("fake-t12-v1"), // changed → bump to gen 1
		okStep("fake-t12-v1"), // unchanged → quiet
	)
	rec := &pollEventRecorder{}
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())
	p.SetEventHook(rec.hook)

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	if got := mt.seenInterval(); got != time.Millisecond {
		t.Errorf("ticker saw %v, want the configured 1ms", got)
	}

	steps := []struct {
		ticks   uint64
		gen     uint64
		bumps   uint64
		events  int
		kind    string
		persist int
	}{
		{ticks: 2, gen: 0, bumps: 0, events: 1, kind: "initialized", persist: 0},
		{ticks: 3, gen: 1, bumps: 1, events: 2, kind: "revoked", persist: 0},
		{ticks: 4, gen: 1, bumps: 1, events: 2, kind: "revoked", persist: 0},
	}
	for i, s := range steps {
		if took := mt.push(1, settleBudget); took != 1 {
			t.Fatalf("tick %d was not taken", i+1)
		}
		waitForTicks(t, p, s.ticks)
		st := p.Stats()
		if st.Ticks != s.ticks || st.Bumps != s.bumps {
			t.Errorf("after tick %d: ticks=%d bumps=%d, want %d/%d", i+1, st.Ticks, st.Bumps, s.ticks, s.bumps)
		}
		if got := rev.Snapshot().AuthGen; got != s.gen {
			t.Errorf("after tick %d: AuthGen = %d, want %d", i+1, got, s.gen)
		}
		events := rec.taken()
		if len(events) != s.events {
			t.Fatalf("after tick %d: events = %d (%v), want %d", i+1, len(events), eventKinds(events), s.events)
		}
		if got := events[len(events)-1].Kind(); got != s.kind {
			t.Errorf("after tick %d: last event kind = %q, want %q", i+1, got, s.kind)
		}
		if got := rev.RegistryStats().Published; got != uint64(s.persist) {
			t.Errorf("after tick %d: published = %d, want %d", i+1, got, s.persist)
		}
	}

	p.Stop()
	requirePollerJoined(t, baseline)
	if created, stopped := mt.counts(); created != 1 || stopped != 1 {
		t.Errorf("ticker created/stopped = %d/%d, want 1/1", created, stopped)
	}
	if got := mt.push(3, 50*time.Millisecond); got != 0 {
		t.Errorf("%d ticks were still taken after Stop", got)
	}
	if got := loader.count(); got != 4 {
		t.Errorf("loads = %d, want the run frozen at 4", got)
	}
}

// TestStopBeatsATickThatIsAlreadyPending proves the stop signal beats a tick: a
// tick parked in the ticker buffer while a Stop is joining an in-flight load must
// never become a refresh after Stop returned. The gate freezes the in-flight load
// so the ordering is forced rather than sampled.
func TestStopBeatsATickThatIsAlreadyPending(t *testing.T) {
	rev := New()
	mt := newManualTicker(8)
	gate := make(chan struct{}, 8)
	loader := newScriptedPollLoader(okStep("fake-t12-v0"), okStep("fake-t12-v1")).gated(gate, 1)
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	if p.TickInFlight() {
		t.Fatal("the released seed refresh is still reported in flight")
	}

	// Let the loop take one tick and freeze it inside the Loader.
	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the pushed tick was not taken")
	}
	waitForPoll(t, settleBudget, "the second load to enter the gated Loader", func() bool {
		return loader.count() == 2
	})
	if !p.TickInFlight() {
		t.Error("TickInFlight false while a gated load is in flight")
	}

	// Park more ticks behind the in-flight one, then request Stop.
	parked := mt.park(3)
	if parked != 3 {
		t.Fatalf("parked %d ticks, want 3", parked)
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		p.Stop()
	}()
	waitForPoll(t, settleBudget, "Stop to reach the join", func() bool { return !p.Running() })
	gate <- struct{}{}

	select {
	case <-stopped:
	case <-time.After(settleBudget):
		t.Fatal("Stop never returned although the load had been released")
	}

	requirePollerJoined(t, baseline)
	if got := loader.count(); got != 2 {
		t.Errorf("loads = %d, want the run frozen at 2; a parked tick overran Stop", got)
	}
	if got := mt.pending(); got == 0 {
		t.Error("no tick was left parked, so this run did not exercise the pending-tick guard")
	}
	if got := rev.Snapshot().AuthGen; got != 1 {
		t.Errorf("AuthGen = %d, want 1 (the one change that was loaded)", got)
	}
	if p.TickInFlight() || p.Stats().Running {
		t.Error("the poller still reports work in flight after Stop returned")
	}
}

// --- §5.A 第 4/6 条: the poller only publishes through T11's path ----------

// TestPollerPublishesThroughTheExistingRevocationPathOnly shows the poller adds
// no second publish path: one bump detaches the fan-out exactly once and the
// unchanged ticks that follow stay silent.
func TestPollerPublishesThroughTheExistingRevocationPathOnly(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep("fake-t12-old"), okStep("fake-t12-new"))
	rec := &pollEventRecorder{}
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())
	p.SetEventHook(rec.hook)

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)

	var fired [3]atomic.Int64
	var rgs []*Registration
	for i := range fired {
		i := i
		rg, err := rev.Register(rev.Snapshot().AuthGen, func() { fired[i].Add(1) })
		if err != nil {
			t.Fatalf("Register %d: %v", i, err)
		}
		rgs = append(rgs, rg)
	}
	if got := rev.RegistryStats().Published; got != 0 {
		t.Errorf("published = %d for live registrations, want 0", got)
	}

	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the rotation tick was not taken")
	}
	waitForPoll(t, settleBudget, "the fan-out to run", func() bool {
		return rev.RegistryStats().Published == 3
	})

	for i := range fired {
		if got := fired[i].Load(); got != 1 {
			t.Errorf("hook %d fired %d times, want exactly 1", i, got)
		}
		if !rgs[i].Revoked() {
			t.Errorf("registration %d does not report itself revoked", i)
		}
	}
	st := p.Stats()
	if st.Bumps != 1 || st.RevokedConns != 3 {
		t.Errorf("Bumps/RevokedConns = %d/%d, want 1/3", st.Bumps, st.RevokedConns)
	}
	if got := rev.Snapshot().AuthGen; got != 1 {
		t.Errorf("AuthGen = %d, want 1", got)
	}

	// Two further unchanged ticks publish nothing and emit nothing.
	if took := mt.push(2, settleBudget); took != 2 {
		t.Fatalf("pushed only %d quiet ticks", took)
	}
	waitForTicks(t, p, 4)
	if got := rev.RegistryStats().Published; got != 3 {
		t.Errorf("published = %d, want the fan-out to stay at 3", got)
	}
	if got := p.Stats().Bumps; got != 1 {
		t.Errorf("Bumps = %d, want 1", got)
	}
	if got := rec.count(); got != 2 {
		t.Errorf("events = %d, want the baseline and the bump only", got)
	}

	p.Stop()
	requirePollerJoined(t, baseline)
}

// --- §5.A 第 7 条 + §6.1 行「错误不连续刷敏感日志」------------------------

// TestRepeatedLoadErrorsBumpNothingAndReportOnce pins the debounce policy
// documented on PollEvent: across a run of failures the token and generation stay
// frozen, every failure is counted, and only the edges ever reach the consumer.
func TestRepeatedLoadErrorsBumpNothingAndReportOnce(t *testing.T) {
	const steady = "fake-t12-frozen-value"

	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(
		okStep(steady),         // seed → baseline
		errStep(errRead),       // edge into error
		errStep(errRead),       // silent
		errStep(errJSON),       // silent
		okStep(steady),         // recovery edge, no bump
		okStep("fake-t12-new"), // change → bump
	)
	rec := &pollEventRecorder{}
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())
	p.SetEventHook(rec.hook)

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	if got := rev.Snapshot().AuthGen; got != 0 {
		t.Fatalf("AuthGen = %d after the seed, want 0", got)
	}

	type want struct {
		ticks, errors, consec, edges, events uint64
		gen                                  uint64
		inError                              bool
		kind                                 string
	}
	steps := []want{
		{ticks: 2, errors: 1, consec: 1, edges: 1, events: 2, gen: 0, inError: true, kind: "load-error"},
		{ticks: 3, errors: 2, consec: 2, edges: 1, events: 2, gen: 0, inError: true, kind: "load-error"},
		{ticks: 4, errors: 3, consec: 3, edges: 1, events: 2, gen: 0, inError: true, kind: "load-error"},
		{ticks: 5, errors: 3, consec: 0, edges: 2, events: 3, gen: 0, inError: false, kind: "recovered"},
		{ticks: 6, errors: 3, consec: 0, edges: 2, events: 4, gen: 1, inError: false, kind: "revoked"},
	}
	for i, w := range steps {
		if took := mt.push(1, settleBudget); took != 1 {
			t.Fatalf("tick %d was not taken", i+1)
		}
		waitForTicks(t, p, w.ticks)

		st := p.Stats()
		if st.Ticks != w.ticks || st.Errors != w.errors || st.ConsecutiveErrors != w.consec ||
			st.ErrorEdges != w.edges || st.Events != w.events || st.InError != w.inError {
			t.Errorf("after tick %d: stats = %+v, want ticks=%d errors=%d consec=%d edges=%d events=%d inError=%v",
				i+1, st, w.ticks, w.errors, w.consec, w.edges, w.events, w.inError)
		}
		if got := rev.Snapshot().AuthGen; got != w.gen {
			t.Errorf("after tick %d: AuthGen = %d, want %d; a failed load never bumps", i+1, got, w.gen)
		}
		if st.Panics != 0 {
			t.Errorf("after tick %d: unexpected panics %d", i+1, st.Panics)
		}

		events := rec.taken()
		if len(events) != int(w.events) {
			t.Fatalf("after tick %d: events = %d (%v), want %d", i+1, len(events), eventKinds(events), w.events)
		}
		if got := events[len(events)-1].Kind(); got != w.kind {
			t.Errorf("after tick %d: last event kind = %q, want %q", i+1, got, w.kind)
		}
		// While the authority is failing, the last successful value stays frozen.
		if i < 4 && rev.Snapshot().Token != steady {
			t.Errorf("after tick %d: the token was not frozen across load errors", i+1)
		}
	}

	if got := rev.Snapshot().LastLoadErr; got != nil {
		t.Errorf("LastLoadErr = %v after recovery, want nil", got)
	}
	p.Stop()
	requirePollerJoined(t, baseline)
}

// TestPollerSurfaceCarriesNoTokenMaterial feeds a known secret through the whole
// poller path and scans everything the poller can emit.
func TestPollerSurfaceCarriesNoTokenMaterial(t *testing.T) {
	const secret = "fake-t12-secret-token-material"

	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep(secret), errStep(errRead), okStep(secret+"-rotated"))
	rec := &pollEventRecorder{}
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())
	p.SetEventHook(rec.hook)

	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("idempotent Start: %v", err)
	}
	waitForTicks(t, p, 1)
	if took := mt.push(2, settleBudget); took != 2 {
		t.Fatalf("pushed only %d ticks", took)
	}
	waitForTicks(t, p, 3)
	p.Stop()

	fragments := []string{rec.rendered(), fmt.Sprintf("%+v", p.Stats())}
	for _, e := range rec.taken() {
		fragments = append(fragments, fmt.Sprintf("%+v", e), e.String(), e.Kind())
	}
	if err := NewPollerWithInterval(nil, constLoader(secret), time.Millisecond).Start(); err != nil {
		fragments = append(fragments, err.Error())
	} else {
		t.Error("a poller without an authority started")
	}

	head := secret
	if len(head) > 12 {
		head = head[:12]
	}
	for i, s := range fragments {
		if strings.Contains(s, secret) || strings.Contains(s, head) {
			t.Errorf("poller fragment %d leaks token material", i)
		}
	}
	if got := rev.Snapshot().AuthGen; got != 1 {
		t.Errorf("AuthGen = %d, want 1; the privacy run must still have revoked", got)
	}
}

// TestPollerSourceStaysInsideItsOwnBoundary is the structural guard: poller.go
// carries no print surface, no new dependency, no filesystem or network access and
// no real sleep, and neither file names the real user configuration path.
//
// The forbidden fragments are assembled at run time so that this test's own
// source does not contain the strings it is looking for.
func TestPollerSourceStaysInsideItsOwnBoundary(t *testing.T) {
	cat := func(parts ...string) string { return strings.Join(parts, "") }
	quoted := func(s string) string { return `"` + s + `"` }

	userConfig := cat("auth", ".", "json")
	userDir := cat(".", "config", "/")
	banned := map[string][]string{
		"poller.go": {
			quoted("log"), cat("log", ".", "Print"), cat("fmt", ".", "Print"),
			quoted("os"), quoted("syscall"), quoted(cat("net", "/http")), quoted("path/filepath"),
			cat("fs", "notify"), cat("time", ".", "Sleep"),
			cat("http", ".Server"), cat("Manager", ".", "Stop"),
			userConfig, userDir,
		},
		"poller_test.go": {
			userConfig, userDir, cat("fs", "notify"),
			quoted(cat("net", "/http")), cat("http", ".Server"), cat("Manager", ".", "Stop"),
		},
	}
	for _, name := range []string{"poller.go", "poller_test.go"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(raw)
		for _, b := range banned[name] {
			if strings.Contains(src, b) {
				t.Errorf("%s must not contain %q", name, b)
			}
		}
	}

	// The lifecycle really lives here: Start and Stop are defined by the poller,
	// and the authority keeps no lifecycle state beyond its single slot flag.
	src, err := os.ReadFile("poller.go")
	if err != nil {
		t.Fatalf("read poller.go: %v", err)
	}
	text := string(src)
	for _, must := range []string{
		cat("func (p *Poller) ", "Start()"),
		cat("func (p *Poller) ", "Stop()"),
		"DefaultPollInterval",
	} {
		if !strings.Contains(text, must) {
			t.Errorf("poller.go must define %q", must)
		}
	}
	if strings.Contains(text, cat("func (r *Revocation) ", "Start")) {
		t.Error("the poller lifecycle must not be bolted onto Revocation")
	}
}

// --- constructor boundaries ------------------------------------------------

// TestPollerConfigurationBoundaries pins that a missing authority is a wiring bug
// reported by Start, that a nil loader keeps the T10 freeze semantics instead of
// panicking, and that a non-positive interval normalises to the 1s default.
func TestPollerConfigurationBoundaries(t *testing.T) {
	const secret = "fake-t12-boundary-token"

	noAuthority := NewPollerWithInterval(nil, constLoader(secret), time.Millisecond)
	requireErrIs(t, noAuthority.Start(), ErrNoRevocation, "poller without an authority")
	if noAuthority.Running() {
		t.Error("a poller without an authority reports Running")
	}
	noAuthority.Stop()
	noAuthority.Stop()

	rev := New()
	mt := newManualTicker(0)
	nilLoader := newPollerWithTicker(rev, nil, time.Millisecond, mt.source())
	rec := &pollEventRecorder{}
	nilLoader.SetEventHook(rec.hook)
	if err := nilLoader.Start(); err != nil {
		t.Fatalf("Start with a nil loader: %v", err)
	}
	waitForPoll(t, settleBudget, "the nil-loader tick to be counted", func() bool {
		st := nilLoader.Stats()
		return st.Completed == 1 && st.Errors == 1
	})
	if got := rev.Snapshot().AuthGen; got != 0 {
		t.Errorf("AuthGen = %d, want 0; ErrNoLoader freezes the state", got)
	}
	if rev.Snapshot().BaselineSet {
		t.Error("BaselineSet true without any successful load")
	}
	if got := nilLoader.Stats().Panics; got != 0 {
		t.Errorf("Panics = %d, want the nil loader handled without a panic", got)
	}
	if got := rec.count(); got != 1 {
		t.Errorf("events = %d, want one load-error edge", got)
	}
	nilLoader.Stop()

	if got := NewPollerWithInterval(rev, constLoader(secret), 0).Interval(); got != DefaultPollInterval {
		t.Errorf("a zero interval became %v, want the 1s default", got)
	}
	if got := NewPollerWithInterval(rev, constLoader(secret), -time.Second).Interval(); got != DefaultPollInterval {
		t.Errorf("a negative interval became %v, want the 1s default", got)
	}
}

// TestRecoveredPanicsKeepTheLoopAliveAndNeverPrint covers both panic seams: a
// panicking Loader and a panicking event hook are recovered and counted, and the
// poller keeps serving, so one bad closure cannot blind the daemon's only
// detector.
func TestRecoveredPanicsKeepTheLoopAliveAndNeverPrint(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep("fake-t12-steady"), okStep("fake-t12-steady"))
	loaderVisits := 0
	panickingLoader := func() (string, error) {
		loaderVisits++
		if loaderVisits == 1 {
			panic("simulated loader failure")
		}
		return loader.load()
	}

	p := newPollerWithTicker(rev, panickingLoader, time.Millisecond, mt.source())
	hookVisits := 0
	p.SetEventHook(func(PollEvent) {
		hookVisits++
		if hookVisits == 1 {
			panic("simulated hook failure")
		}
	})

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPoll(t, settleBudget, "the panicking seed tick to be counted", func() bool {
		return p.Stats().Panics == 1
	})
	if !p.Running() {
		t.Fatal("the poller died after a recovered loader panic")
	}

	// The next tick succeeds and publishes the baseline; its hook panics.
	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the tick after the panic was not taken")
	}
	waitForPoll(t, settleBudget, "the panicking hook to be counted", func() bool {
		return p.Stats().Panics == 2
	})
	st := p.Stats()
	if st.Ticks != 2 || st.Completed != 1 {
		t.Errorf("Ticks/Completed = %d/%d, want 2/1", st.Ticks, st.Completed)
	}
	if got := rev.Snapshot().AuthGen; got != 0 {
		t.Errorf("AuthGen = %d, want 0; a panicking tick publishes nothing", got)
	}
	if !p.Running() {
		t.Error("the poller died after a recovered hook panic")
	}

	// It still revokes on a real change afterwards.
	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the follow-up tick was not taken")
	}
	// The scripted loader repeats its last unchanged value, so the generation
	// stays 0 and the poller stays quiet: the point is that it is still alive and
	// ticking, not that it publishes. Only two of the three ticks can complete —
	// the seed unwound through the panic and never produced an outcome.
	waitForTicks(t, p, 2)
	st = p.Stats()
	if st.Ticks != 3 || st.Completed != 2 {
		t.Errorf("Ticks/Completed = %d/%d, want 3/2", st.Ticks, st.Completed)
	}

	p.Stop()
	requirePollerJoined(t, baseline)
}

// --- 承接 T10 defer F2: concurrent Refresh against the poller ----------------

// TestRaceConcurrentRefreshAgainstPollerTicks closes T10's deferred F2. The
// semantics are the ones T10 fixed and the T12 card records: several callers may
// refresh concurrently with the poller. Since the PR #166 review fix
// (arbitration VALID) Refresh calls are serialised by refreshMu, so the outcome
// is load-start order rather than last-writer-wins; the test still asserts the
// quiescent invariants instead of any particular order, so it covers both:
//
//   - every successful load published exactly one bump except the baseline, so
//     authGen equals the number of successful loads minus one;
//   - the surviving token is one of the values the Loader actually produced;
//   - the generation-0 registrations were detached and notified exactly once
//     through T11's path, whatever the interleaving;
//   - Stop joins, so after it there is no goroutine and no further load.
func TestRaceConcurrentRefreshAgainstPollerTicks(t *testing.T) {
	const (
		callers    = 6
		iterations = 200
		regs       = 4
	)

	rev := New()
	loads := &atomic.Uint64{}
	load := rotatingLoader(loads)

	if res := rev.Refresh(load); !res.Initialized || res.Gen != 0 {
		t.Fatalf("baseline: %+v", res)
	}

	var fired [regs]atomic.Int64
	for i := 0; i < regs; i++ {
		i := i
		if _, err := rev.Register(0, func() { fired[i].Add(1) }); err != nil {
			t.Fatalf("Register %d at generation 0: %v", i, err)
		}
	}

	p := NewPollerWithInterval(rev, load, 2*time.Millisecond)
	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	var wg sync.WaitGroup
	for c := 0; c < callers; c++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				rev.Refresh(load)
			}
		}()
	}
	waitDone(t, &wg, 30*time.Second, "the concurrent Refresh goroutines")
	p.Stop()
	requirePollerJoined(t, baseline)

	snap := rev.Snapshot()
	total := loads.Load()
	if total < uint64(callers*iterations)+1 {
		t.Errorf("loads = %d, want at least %d", total, uint64(callers*iterations)+1)
	}
	if snap.AuthGen != total-1 {
		t.Errorf("AuthGen = %d, want %d; every successful load after the baseline bumps exactly once",
			snap.AuthGen, total-1)
	}
	if !snap.BaselineSet || !snap.LastLoadOK {
		t.Errorf("the quiescent snapshot is not healthy: %s", describeSnapshot(snap))
	}

	observed := false
	for k := uint64(1); k <= total; k++ {
		if snap.Token == fakeToken(k) {
			observed = true
			break
		}
	}
	if !observed {
		t.Error("the surviving token is not one of the values the Loader produced")
	}

	if got := rev.LiveRegistrations(); got != 0 {
		t.Errorf("live registrations = %d, want 0", got)
	}
	if got := rev.RegistryStats().Published; got != regs {
		t.Errorf("published = %d, want %d exactly once each", got, regs)
	}
	for i := 0; i < regs; i++ {
		if got := fired[i].Load(); got != 1 {
			t.Errorf("hook %d fired %d times, want exactly 1", i, got)
		}
	}
	if got := p.Stats().Panics; got != 0 {
		t.Errorf("Panics = %d, want 0", got)
	}
	if got := p.Stats().Errors; got != 0 {
		t.Errorf("Errors = %d, want 0 with a Loader that never fails", got)
	}
	if p.TickInFlight() {
		t.Error("a tick is still in flight after Stop joined")
	}
}

// --- K1: the event hook's non-blocking contract ----------------------------

// TestEventHookMayReEnterTheReadOnlySurface pins that the hook runs after the
// poller lock was dropped: re-entering Stats, Running, TickInFlight and even
// SetEventHook from inside the hook must return normally and never deadlock, and
// must not swallow the event itself.
//
// Calling Stop on the same poller from the hook is a documented PROHIBITION, not
// a tested behaviour: Stop joins the very goroutine that invokes the hook, so
// such a call self-joins forever and the authority's single poller slot leaks
// permanently. The type cannot separate a hook's self-Stop from a legitimate
// concurrent Stop without letting that concurrent Stop skip the join it is
// contractually owed, so the guard is the documented rule on SetEventHook and
// PollEvent (PLAN §2.2 第 6 条 extended to this hook), backed by the
// recovered-and-counted panic net for anything else the hook does wrong.
func TestEventHookMayReEnterTheReadOnlySurface(t *testing.T) {
	const steady = "fake-t12-hook-steady"

	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep(steady), okStep("fake-t12-hook-new"))
	rec := &pollEventRecorder{}
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())

	var calls, sawRunning, sawInFlight, sawTicks atomic.Int64
	var hook func(PollEvent)
	hook = func(e PollEvent) {
		calls.Add(1)
		// Every one of these takes the poller lock. They are reachable only from
		// the hook goroutine context, so a lock still held by the emitter would
		// deadlock the whole poller here.
		if st := p.Stats(); st.Events > 0 {
			sawTicks.Store(int64(st.Events))
		}
		if p.Running() {
			sawRunning.Add(1)
		}
		if p.TickInFlight() {
			sawInFlight.Add(1)
		}
		// Re-entrant registration of the same hook: last setter wins, no deadlock.
		p.SetEventHook(hook)
		rec.hook(e)
	}
	p.SetEventHook(hook)

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	waitForPoll(t, settleBudget, "the baseline event to reach the hook", func() bool {
		return calls.Load() >= 1
	})

	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the bump tick was not taken")
	}
	waitForTicks(t, p, 2)
	waitForPoll(t, settleBudget, "the bump event to reach the hook", func() bool {
		return calls.Load() == 2
	})

	if got := sawRunning.Load(); got != 2 {
		t.Errorf("hook saw Running %d times, want both of its two invocations", got)
	}
	if got := sawInFlight.Load(); got != 2 {
		t.Errorf("hook saw TickInFlight %d times, want both: the emitter is still inside its tick", got)
	}
	if got := sawTicks.Load(); got == 0 {
		t.Error("hook read a zero Events counter, so Stats was not observable from the hook")
	}
	if got := rec.count(); got != 2 {
		t.Errorf("recorded events = %d, want the baseline and the bump", got)
	}

	p.Stop()
	if p.TickInFlight() || p.Running() {
		t.Errorf("Running/TickInFlight = %v/%v after Stop", p.Running(), p.TickInFlight())
	}
	requirePollerJoined(t, baseline)
}

// --- K2: the in-flight latch cannot be stranded by a panic ------------------

// gatedPanicker blocks until the test releases it, then panics, so a test can
// observe the in-flight latch while a tick is frozen and its fate right after.
func gatedPanicker(gate chan struct{}, entered, panics *atomic.Int64) Loader {
	return func() (string, error) {
		entered.Add(1)
		select {
		case <-gate:
		case <-time.After(10 * time.Second):
			return "", errPollGateStuck
		}
		panics.Add(1)
		panic("simulated loader failure")
	}
}

// TestTickInFlightIsNotStrandedByALoaderPanic is the K2 fix: the latch is its
// own state cleared on every exit path, so a panicking tick reports itself idle
// again instead of claiming forever that a tick is in flight. The counter
// semantics stay as pinned before — a panicked attempt is an attempt, never a
// completed outcome.
func TestTickInFlightIsNotStrandedByALoaderPanic(t *testing.T) {
	rev := New()
	mt := newManualTicker(0)
	gate := make(chan struct{}, 1)
	entered, panicked := &atomic.Int64{}, &atomic.Int64{}
	p := newPollerWithTicker(rev, gatedPanicker(gate, entered, panicked), time.Millisecond, mt.source())

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForPoll(t, settleBudget, "the seed tick to enter the gated Loader", func() bool {
		return entered.Load() == 1
	})
	if !p.TickInFlight() {
		t.Error("TickInFlight false while a gated tick is parked inside the Loader")
	}

	gate <- struct{}{}
	waitForPoll(t, settleBudget, "the loader panic to be recovered", func() bool {
		return p.Stats().Panics == 1
	})
	if p.TickInFlight() {
		t.Error("TickInFlight stayed true after the panicking tick unwound")
	}
	if st := p.Stats(); st.Ticks != 1 || st.Completed != 0 {
		t.Errorf("Ticks/Completed = %d/%d, want 1/0: a panicking tick is never a completed outcome", st.Ticks, st.Completed)
	}
	if got := panicked.Load(); got != 1 {
		t.Errorf("loader panicked %d times, want 1", got)
	}

	// A second panic strands the latch neither, and the loop is still alive.
	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the follow-up tick was not taken")
	}
	waitForPoll(t, settleBudget, "the second tick to enter the gated Loader", func() bool {
		return entered.Load() == 2
	})
	if !p.TickInFlight() {
		t.Error("TickInFlight false while the follow-up tick is in flight")
	}
	gate <- struct{}{}
	waitForPoll(t, settleBudget, "the second panic to be recovered", func() bool {
		return p.Stats().Panics == 2
	})
	if p.TickInFlight() {
		t.Error("TickInFlight stayed true after the second panicking tick")
	}
	if st := p.Stats(); st.Ticks != 2 || st.Completed != 0 || !p.Running() {
		t.Errorf("Ticks/Completed/Running = %d/%d/%v, want 2/0/true", st.Ticks, st.Completed, p.Running())
	}

	p.Stop()
	requirePollerJoined(t, baseline)
	if p.TickInFlight() {
		t.Error("TickInFlight true after Stop joined")
	}
}

// --- K3: Start resets the error latch, counters stay cumulative -------------

// TestStartResetsTheErrorLatchSoANewRunReportsAgain pins the adopted semantics:
// Stop→Start re-arms InError and ConsecutiveErrors, so a failure in the second
// run is a fresh edge that reaches the consumer instead of being debounced into
// the silence of the previous run. Every cumulative counter keeps accumulating.
func TestStartResetsTheErrorLatchSoANewRunReportsAgain(t *testing.T) {
	const steady = "fake-t12-latch-value"

	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep(steady), errStep(errRead))
	rec := &pollEventRecorder{}
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())
	p.SetEventHook(rec.hook)

	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitForTicks(t, p, 1)
	if st := p.Stats(); st.InError || st.ConsecutiveErrors != 0 || st.ErrorEdges != 0 {
		t.Errorf("after a healthy seed: inError=%v consec=%d edges=%d, want false/0/0",
			st.InError, st.ConsecutiveErrors, st.ErrorEdges)
	}

	if took := mt.push(1, settleBudget); took != 1 {
		t.Fatal("the failing tick was not taken")
	}
	waitForPoll(t, settleBudget, "the first error edge", func() bool {
		st := p.Stats()
		return st.InError && st.ErrorEdges == 1 && st.Events == 2
	})

	p.Stop()
	requirePollerJoined(t, baseline)
	if st := p.Stats(); !st.InError || st.ConsecutiveErrors != 1 {
		t.Errorf("Stop must not rewrite the error latch: inError=%v consec=%d, want true/1",
			st.InError, st.ConsecutiveErrors)
	}

	// Second run: the exhausted script repeats the failing outcome, and because
	// Start re-armed the latch this is a NEW edge rather than silence.
	if err := p.Start(); err != nil {
		t.Fatalf("restart: %v", err)
	}
	waitForTicks(t, p, 3)
	st := p.Stats()
	if st.ConsecutiveErrors != 1 || !st.InError {
		t.Errorf("after restart: consec=%d inError=%v, want 1/true; Start must re-arm the latch",
			st.ConsecutiveErrors, st.InError)
	}
	if st.Errors != 2 || st.ErrorEdges != 2 {
		t.Errorf("Errors/ErrorEdges = %d/%d, want 2/2: the run-2 failure is a fresh edge", st.Errors, st.ErrorEdges)
	}
	if st.Ticks != 3 || st.Completed != 3 {
		t.Errorf("Ticks/Completed = %d/%d, want 3/3 cumulative across the restart", st.Ticks, st.Completed)
	}
	if st.Events != 3 {
		t.Errorf("Events = %d, want 3 (initialized, edge, fresh edge after restart)", st.Events)
	}
	if got := eventKinds(rec.taken()); len(got) != 3 || got[0] != "initialized" || got[1] != "load-error" || got[2] != "load-error" {
		t.Errorf("event kinds = %v, want [initialized load-error load-error]", got)
	}

	p.Stop()
	requirePollerJoined(t, baseline)
}

// --- K5: Start is atomic against Start ---------------------------------------

// TestRaceConcurrentStartsOfTwoPollersClaimTheSlotOnce races eight pollers
// against one authority, 300 rounds. Exactly one may win: the losers are refused
// and must not have touched a tick source, a Loader or a goroutine, because any
// of those would be a second live poller (§2.2 第 1/2/4 条). The contenders
// busy-spin on one flag before they call Start, so they are all hot on the slot
// at the same instant instead of trickling in behind a channel handoff — that is
// what puts real pressure on the check-and-set inside claimPollerSlot.
func TestRaceConcurrentStartsOfTwoPollersClaimTheSlotOnce(t *testing.T) {
	const (
		rounds     = 300
		contenders = 8
	)

	baseline := minGoroutines(5)

	for round := 0; round < rounds; round++ {
		rev := New()
		tickers := make([]*manualTicker, contenders)
		loads := make([]*scriptedPollLoader, contenders)
		pollers := make([]*Poller, contenders)
		for i := 0; i < contenders; i++ {
			tickers[i] = newManualTicker(0)
			loads[i] = newScriptedPollLoader(okStep("fake-t12-A"))
			pollers[i] = newPollerWithTicker(rev, loads[i].load, time.Millisecond, tickers[i].source())
		}

		var goFlag atomic.Bool
		var wg sync.WaitGroup
		errs := make([]error, contenders)
		for i := 0; i < contenders; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				for !goFlag.Load() {
					runtime.Gosched()
				}
				errs[i] = pollers[i].Start()
			}(i)
		}
		goFlag.Store(true)
		waitDone(t, &wg, settleBudget, "the racing Starts to return")

		winner, accepted, refused := -1, 0, 0
		for i, err := range errs {
			switch {
			case err == nil:
				accepted++
				winner = i
			case errors.Is(err, ErrPollerAlreadyRunning):
				refused++
			default:
				t.Fatalf("round %d: unexpected Start error %v", round, err)
			}
		}
		if accepted != 1 || refused != contenders-1 {
			t.Fatalf("round %d: accepted=%d refused=%d, want exactly 1 and %d", round, accepted, refused, contenders-1)
		}

		// Once the winner has demonstrably built its ticker *and* run its seed
		// refresh, the losers' zero counts are a statement about the refusal and
		// not about timing.
		waitForTickerCreated(t, tickers[winner], 1)
		waitForPoll(t, settleBudget, "the winner's seed refresh to load", func() bool {
			return loads[winner].count() >= 1
		})
		var createdTotal, loadsTotal int
		for i := 0; i < contenders; i++ {
			created, _ := tickers[i].counts()
			createdTotal += created
			loadsTotal += loads[i].count()
			if i != winner {
				if created != 0 || loads[i].count() != 0 {
					t.Fatalf("round %d: refused contender %d built %d tickers and %d loads", round, i, created, loads[i].count())
				}
				if pollers[i].Running() {
					t.Fatalf("round %d: refused contender %d reports Running", round, i)
				}
			}
		}
		if createdTotal != 1 || loadsTotal != 1 {
			t.Fatalf("round %d: tickers/loads across contenders = %d/%d, want 1/1", round, createdTotal, loadsTotal)
		}

		// A loser's Stop must not disturb the winner.
		for i := 0; i < contenders; i++ {
			if i != winner {
				pollers[i].Stop()
			}
		}
		if !pollers[winner].Running() || !rev.pollerSlotHeld() {
			t.Fatalf("round %d: a loser's Stop disturbed the winner", round)
		}
		waitForTicks(t, pollers[winner], 1)
		pollers[winner].Stop()
		if rev.pollerSlotHeld() {
			t.Fatalf("round %d: slot still held after the winner was joined", round)
		}
		// The winner's Stop joins its loop, so the goroutine floor must be back
		// where it was before this round's race.
		waitForPoll(t, 500*time.Millisecond, "no goroutine left behind by the round", func() bool {
			return runtime.NumGoroutine() <= baseline
		})
	}
}

// TestRaceSlotClaimsAdmitExactlyOnePoller hammers the enforcement primitive of
// "one daemon, one poller" (claimPollerSlot/releasePollerSlot) with a thundering
// herd, and it is the deterministic detector for a split check-and-set.
//
// Why a herd and not a barrier: the unsound version of claimPollerSlot reads the
// slot, drops the lock, and sets it a few instructions later, so the window is a
// handful of nanoseconds wide. Aligning contenders on a barrier does not help —
// goroutine startup staggers the arrivals, and a test that only sleeps hits that
// window a few percent of the time and then reports a false green. What reaches it
// is density: every contender piles up at the entrance of a *held* slot, and each
// release turns that pile-up into a burst of simultaneous claims in which two of
// them are inside the read-then-set window together. The test therefore makes
// every contender retry densely, hold a won slot for a few explicit yields (so
// the others are demonstrably queued at the entrance when it is released), and
// repeat until each contender has won several times — every release is another
// independent shot at the window.
//
// The concession points (runtime.Gosched) live entirely in the test: production
// code is untouched and the poller gets no scheduling hook, no test-only branch
// and no narrower lock.
//
// The invariant is the observable one: at no instant may two contenders believe
// they hold the slot. holders counts the beliefs, so an unsound claim shows up as
// holders > 1 rather than as a missing assertion.
func TestRaceSlotClaimsAdmitExactlyOnePoller(t *testing.T) {
	const (
		waves      = 25
		contenders = 8
		winsEach   = 3
		holdYields = 4
	)

	for wave := 0; wave < waves; wave++ {
		rev := New()
		var (
			holders    atomic.Int64
			holdersMax atomic.Int64
			violations atomic.Int64
			wins       atomic.Int64
			wg         sync.WaitGroup
		)

		for i := 0; i < contenders; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for won := 0; won < winsEach; {
					if !rev.claimPollerSlot() {
						// Dense retry: stay queued at the entrance of the held slot
						// so the next release is answered by a burst.
						runtime.Gosched()
						continue
					}
					won++
					wins.Add(1)
					if n := holders.Add(1); n > holdersMax.Load() {
						holdersMax.Store(n)
					}
					if n := holders.Load(); n != 1 {
						violations.Add(1)
					}
					// Hold the slot for a few yields: this is what piles the other
					// contenders up at the entrance before the release below.
					for y := 0; y < holdYields; y++ {
						runtime.Gosched()
					}
					if n := holders.Add(-1); n != 0 {
						violations.Add(1)
					}
					rev.releasePollerSlot()
				}
			}()
		}
		waitDone(t, &wg, settleBudget, "the slot-claim herd to finish")

		if got := violations.Load(); got != 0 {
			t.Fatalf("wave %d: %d contenders believed they held the single poller slot simultaneously (max concurrent believers %d)",
				wave, got, holdersMax.Load())
		}
		if got := holdersMax.Load(); got != 1 {
			t.Fatalf("wave %d: peak concurrent slot believers = %d, want exactly 1", wave, got)
		}
		if got, want := wins.Load(), int64(contenders*winsEach); got != want {
			t.Fatalf("wave %d: slot wins = %d, want %d: every contender must be admitted once the slot is free", wave, got, want)
		}
		if rev.pollerSlotHeld() {
			t.Fatalf("wave %d: slot still held after every winner released", wave)
		}
		// Releasing is idempotent, and a re-claim after the release must succeed.
		rev.releasePollerSlot()
		if !rev.claimPollerSlot() {
			t.Fatalf("wave %d: the slot could not be reclaimed after release", wave)
		}
		rev.releasePollerSlot()
	}
}

// TestRaceConcurrentStartsOfTheSamePollerSpawnExactlyOneLoop hammers one
// poller with twelve concurrent Starts, 100 rounds: all must return nil, and
// there must be exactly one tick source, one seed load and one goroutine — the
// idempotence of Start has to survive being raced.
func TestRaceConcurrentStartsOfTheSamePollerSpawnExactlyOneLoop(t *testing.T) {
	const rounds = 100
	const callers = 12

	for round := 0; round < rounds; round++ {
		rev := New()
		mt := newManualTicker(0)
		loader := newScriptedPollLoader(okStep("fake-t12-A"))
		p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())

		gate := make(chan struct{})
		var wg sync.WaitGroup
		var failures atomic.Int64
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				if err := p.Start(); err != nil {
					failures.Add(1)
				}
			}()
		}
		close(gate)
		waitDone(t, &wg, settleBudget, "the concurrent Starts of one poller to return")

		if got := failures.Load(); got != 0 {
			t.Fatalf("round %d: %d concurrent Starts of a running poller were refused", round, got)
		}
		waitForTickerCreated(t, mt, 1)
		if created, _ := mt.counts(); created != 1 {
			t.Fatalf("round %d: tick sources = %d, want exactly 1", round, created)
		}
		waitForTicks(t, p, 1)
		if got := loader.count(); got != 1 {
			t.Fatalf("round %d: loads = %d, want exactly one seed refresh", round, got)
		}
		if !rev.pollerSlotHeld() {
			t.Fatalf("round %d: slot not held by the single running poller", round)
		}
		p.Stop()
		if rev.pollerSlotHeld() {
			t.Fatalf("round %d: slot still held after Stop", round)
		}
	}

	// One measured goroutine proof; the per-round ticker and load counts above
	// are the equivalent invariant for every other round.
	rev := New()
	mt := newManualTicker(0)
	loader := newScriptedPollLoader(okStep("fake-t12-A"))
	p := newPollerWithTicker(rev, loader.load, time.Millisecond, mt.source())
	baseline := minGoroutines(5)
	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	requireSinglePoller(t, baseline)
	p.Stop()
	requirePollerJoined(t, baseline)
}

// --- K6: the slot stays occupied until Stop has joined ---------------------

// TestSlotStaysOccupiedUntilStopHasJoined freezes a tick inside the Loader,
// requests a Stop without waiting for it, and asserts that the authority still
// refuses a second poller for the whole join window: releasing the slot before
// the goroutine had actually exited would let the second poller start while the
// first loop was still alive, which is a second live poller (§2.2 第 1/2/4 条).
// Once Stop has returned, the same authority must accept a new poller.
func TestSlotStaysOccupiedUntilStopHasJoined(t *testing.T) {
	rev := New()
	mtA, mtB := newManualTicker(4), newManualTicker(0)
	gate := make(chan struct{}, 1)
	gate <- struct{}{} // let the seed refresh through unobstructed
	loaderA := newScriptedPollLoader(okStep("fake-t12-held"), okStep("fake-t12-held")).gated(gate, 0)
	loaderB := newScriptedPollLoader(okStep("fake-t12-second"))
	pA := newPollerWithTicker(rev, loaderA.load, time.Millisecond, mtA.source())
	pB := newPollerWithTicker(rev, loaderB.load, time.Millisecond, mtB.source())

	baseline := minGoroutines(5)
	if err := pA.Start(); err != nil {
		t.Fatalf("Start A: %v", err)
	}
	waitForTicks(t, pA, 1)

	// Freeze the next tick of A inside the Loader.
	if took := mtA.push(1, settleBudget); took != 1 {
		t.Fatal("the tick was not taken")
	}
	waitForPoll(t, settleBudget, "A's second load to park in the gate", func() bool {
		return loaderA.count() == 2
	})
	if !pA.TickInFlight() {
		t.Fatal("TickInFlight false while A's tick is parked in the gate")
	}

	// Request the Stop without waiting for the join.
	stopping := make(chan struct{})
	go func() {
		defer close(stopping)
		pA.Stop()
	}()
	waitForPoll(t, settleBudget, "Stop to reach the join", func() bool { return !pA.Running() })

	if err := pB.Start(); err == nil {
		pB.Stop()
		t.Fatal("a second poller started while the first loop was still being joined")
	} else {
		requireErrIs(t, err, ErrPollerAlreadyRunning, "second poller during the join window")
	}
	if created, _ := mtB.counts(); created != 0 {
		t.Errorf("refused poller created %d tick sources during the join window", created)
	}
	if got := loaderB.count(); got != 0 {
		t.Errorf("refused poller performed %d loads during the join window", got)
	}
	if !rev.pollerSlotHeld() {
		t.Error("the authority released its slot before the join completed")
	}

	// Let the frozen tick finish: A must exit without taking another tick, and
	// only then may the slot be reused.
	parked := mtA.park(2)
	gate <- struct{}{}
	select {
	case <-stopping:
	case <-time.After(settleBudget):
		t.Fatal("Stop never returned after the load was released")
	}

	requirePollerJoined(t, baseline)
	if got := loaderA.count(); got != 2 {
		t.Errorf("A's loads = %d, want the run frozen at 2", got)
	}
	if got := mtA.pending(); got != parked {
		t.Errorf("pending ticks = %d, want the %d parked ticks untouched", got, parked)
	}

	if err := pB.Start(); err != nil {
		t.Fatalf("Start B after the join: %v", err)
	}
	waitForTickerCreated(t, mtB, 1)
	if created, _ := mtB.counts(); created != 1 {
		t.Errorf("B created %d tick sources, want 1", created)
	}
	waitForTicks(t, pB, 1)
	if got := loaderB.count(); got != 1 {
		t.Errorf("B's loads = %d, want its own seed refresh", got)
	}
	pB.Stop()
	requirePollerJoined(t, baseline)
}
