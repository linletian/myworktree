package authn

// This file adds the single background token poller and its Start/Stop
// lifecycle (T12, PLAN §2.2 第 2/4 条, §5.A 第 6–7 条, §6.1 行「轮询有界且可
// 停止」). It is the only component in this package that starts a goroutine,
// and it exists because an external `mw config` process may rotate the master
// token while the daemon serves no API traffic at all: a poller must notice
// that without waiting for the next request (§2.2 第 2 条).
//
// Shape of the design, and why it is the minimal one:
//
//   - Poller is an independent type holding a *Revocation plus a Loader. The
//     lifecycle state (running, tick counters, debounce state) lives here and
//     not on Revocation, so the authority's state machine and its single
//     mutex keep the semantics they had after T10/T11 — Refresh stays the one
//     and only publisher of revocations, and the poller is just its caller on a
//     schedule (§5.A 第 6 条). Revocation contributes exactly one new private
//     field, pollerBound, which is the structural enforcement of "one poller
//     per daemon" instead of a comment asking callers to behave.
//   - There is deliberately no per-connection poller, no second publish path,
//     no file watcher and no new dependency: detection is one Refresh per
//     tick, and T11's Refresh→Bumped→revokeBeforeLocked→publishRevocation path
//     is what actually terminates connections (§2.2 第 4 条, §5.A 第 4 条).
//   - Nothing in this file prints anything. The package keeps no print surface
//     at all (T11 arbitration: the risk of leaking token material sits on the
//     consumer side), so the poller reports through PollStats and an optional
//     token-free event hook that T13/T19 can wire to a logger.
//   - Detection is measured in poll intervals, not claimed as zero latency:
//     the production default is DefaultPollInterval (1 second), and a tick's
//     observation adds scheduling time plus at most one in-flight Refresh
//     (§2.2 第 3 条 detection half; delivery stays with T14/T15).
//
// Token discipline: a Poller never formats, stores or forwards a token. The
// values it observes are handed straight to Refresh by the Loader, the events
// and stats it exposes carry generations and counts only, and panics from the
// Loader or the event hook are recovered and counted without printing the
// panic value, because either closure could have captured credential material.

import (
	"errors"
	"strconv"
	"sync"
	"time"
)

// DefaultPollInterval is the production polling period mandated by PLAN §2.2
// 第 2 条: one second. It is the detection upper bound for a token rotated by
// an external process with no API traffic, plus scheduling time and the
// duration of one in-flight load (§2.2 第 3 条). Tests use a compressed
// interval or the manual ticker seam instead of real sleeps.
const DefaultPollInterval = time.Second

// Errors reported by Poller.Start. Both are safe to log: they name no token,
// no path and no peer.
var (
	// ErrNoRevocation is returned when a poller is built without the authority
	// it is supposed to refresh. There is no sensible default here: a poller
	// that refreshes nothing would silently freeze the authority at generation 0.
	ErrNoRevocation = errors.New("authn: revocation poller requires an authority")

	// ErrPollerAlreadyRunning is returned when Start is called on a poller for
	// an authority that already has a *different* poller holding its single
	// poller slot. One daemon has exactly one revocation publish source, so a
	// second poller is a wiring bug and is refused rather than tolerated
	// (§2.2 第 1/2/4 条). Note that calling Start twice on the same running
	// poller is not an error: it is an idempotent no-op.
	ErrPollerAlreadyRunning = errors.New("authn: another revocation poller is already running on this authority")
)

// tickSource is the narrow time seam of the poller. Production uses
// newSystemTicker; tests inject a factory they drive by hand, which is what
// lets the lifecycle be proven without any real sleeping.
//
// The returned stop function must be idempotent-safe to call exactly once when
// the poller exits, mirroring time.Ticker.Stop.
type tickSource func(interval time.Duration) (<-chan time.Time, func())

// newSystemTicker is the production tickSource. A ticker, not a timer, is the
// right primitive: the interval is periodic and a slow tick must not shift the
// cadence of the whole run.
func newSystemTicker(interval time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(interval)
	return t.C, t.Stop
}

// pollerState is the lifecycle of a Poller. A stopping poller still owns a live
// goroutine — an in-flight Refresh may still be running — so Start does not
// pretend it can be restarted before that goroutine has been joined.
type pollerState int8

const (
	pollerStopped pollerState = iota
	pollerRunning
	pollerStopping
)

// PollEvent is the token-free description of one noteworthy poller tick,
// handed to the optional event hook set by SetEventHook.
//
// The hook is invoked only for noteworthy ticks, which is the debounce policy
// made observable (§5.A 第 7 条, §6.1 行「错误不连续刷敏感日志」):
//
//   - Initialized: the tick that established the very first baseline.
//   - Bumped: the tick that published a revocation; Revoked is the fan-out
//     size of that publish.
//   - Edge into error (OK false, Edge true): the first failed load after a
//     healthy stretch, or after startup. This is the only line a consumer is
//     offered for a run of consecutive failures, so a logging consumer cannot
//     spam the log while the authority keeps its last good state.
//   - Edge back to health (OK true, Edge true): recovery.
//
// An unchanged successful tick is silent. ConsecutiveErrors still grows on
// every failed tick inside the event, so a consumer that wants to escalate
// (log every Nth failure, alarm at 30 seconds) can do so without the poller
// repeating itself.
//
// No field of PollEvent can carry a token: it carries generations, counts and
// a boolean outcome only.
//
// The hook that receives it is bound by the same hard contract PLAN §2.2 第 6
// 条 puts on RevokeHook, because it runs inline on the poller goroutine inside
// a tick:
//
//   - It must NOT call Stop on the same Poller. Stop joins the very goroutine
//     that is invoking the hook, so such a call self-joins and deadlocks, and
//     the authority's single poller slot would leak permanently. (A Stop on a
//     *different* Poller of a *different* authority is unrelated and fine; a
//     Stop on a different Poller of the same authority is refused by the slot
//     while this one holds it.)
//   - It must not wait for the poller, for a client or for the network, and
//     must not call an instance Manager/Stop or hold a global lock while doing
//     I/O. Only non-blocking work: close a buffered channel, cancel a context,
//     an idempotent Close of an in-memory handle, or a non-blocking append to a
//     diagnostics buffer.
//   - It must return promptly. One slow hook stalls every later tick of the
//     daemon's only detector, which turns a §2.2 第 2 条 one-second detection
//     bound into an unbounded one.
//
// A panicking hook is recovered and counted by the poller; its panic value is
// never printed, because the closure could have captured credential material.
type PollEvent struct {
	// Seq is the poller-local sequence number of the tick, counting every
	// refresh attempt including the seed refresh at Start.
	Seq uint64

	// OK mirrors ApplyResult.OK: the load itself succeeded.
	OK bool

	// Bumped reports a generation increment published by this tick.
	Bumped bool

	// Initialized reports the tick that established the first baseline.
	Initialized bool

	// Edge reports a crossing between the healthy and the failing state.
	Edge bool

	// PrevGen and Gen are authGen before and after this tick.
	PrevGen uint64
	Gen     uint64

	// Revoked is the number of connections this tick's fan-out detached.
	Revoked int

	// ConsecutiveErrors is the running count of failed loads, 0 after a
	// success. It is meaningful only when OK is false or right after recovery.
	ConsecutiveErrors uint64
}

// Kind names the event for a log line. A quiet tick has no Kind; a quiet tick
// never reaches the hook in the first place.
func (e PollEvent) Kind() string {
	switch {
	case !e.OK:
		return "load-error"
	case e.Bumped:
		return "revoked"
	case e.Initialized:
		return "initialized"
	case e.Edge:
		return "recovered"
	default:
		return "quiet"
	}
}

// String renders the event without any credential material: generations,
// counts and a kind only. It exists so that a consumer can log an event
// without hand-rolling a format that might reach for a token.
func (e PollEvent) String() string {
	u := strconv.FormatUint
	return "authn poll " + e.Kind() +
		" seq=" + u(e.Seq, 10) +
		" gen=" + u(e.PrevGen, 10) + "->" + u(e.Gen, 10) +
		" revoked=" + u(uint64(e.Revoked), 10) +
		" consecutive_errors=" + u(e.ConsecutiveErrors, 10)
}

// PollStats is the token-free summary of one poller's life so far, for
// diagnostics and for the tests that prove the lifecycle boundaries (§6.1 行
// 「轮询有界且可停止」).
type PollStats struct {
	// Running reports whether the poller is started and not yet stopping. While
	// a Stop is joining an in-flight tick this is already false, because no new
	// tick will be taken.
	Running bool

	// Interval is the effective polling period this poller was built with.
	Interval time.Duration

	// Ticks counts refresh attempts: the seed refresh at Start plus every tick
	// that fired.
	Ticks uint64

	// Completed counts the ticks whose load outcome was applied. A tick is
	// counted here only after Refresh returned, and a recovered panic leaves the
	// attempt uncompleted by construction — deliberately not patched up in the
	// recover path, so Completed stays an honest "outcomes applied" count.
	//
	// It is not the in-flight signal: whether a tick currently occupies the
	// loop is reported by Poller.TickInFlight, which is its own latched state
	// precisely because a panicked attempt never reaches Completed.
	Completed uint64

	// Bumps counts the generation increments this poller observed, i.e. the
	// revocations it published through Refresh.
	Bumps uint64

	// RevokedConns is the summed fan-out size over all bumps.
	RevokedConns uint64

	// Errors counts failed loads.
	Errors uint64

	// ConsecutiveErrors is the number of failed loads in a row, reset to 0 by
	// any success and by Start.
	ConsecutiveErrors uint64

	// InError latches true from the first failure and falls back on the first
	// success. Together with ErrorEdges it is the observable proof that a run
	// of failures reports once.
	//
	// Start resets this latch and ConsecutiveErrors: a restart is a new
	// reporting epoch, so a failure after a Stop→Start is a fresh edge and
	// reaches the consumer instead of being debounced into silence. Every other
	// counter here is cumulative across Start→Stop→Start.
	InError bool

	// ErrorEdges counts the crossings in either direction.
	ErrorEdges uint64

	// Events counts the invocations of the event hook, i.e. the noteworthy
	// ticks. Fewer events than errors is the debounce property itself.
	Events uint64

	// Panics counts panics recovered inside the poller — from the Loader or
	// from the event hook. Panic values are never printed, because either
	// closure could capture credential material (T11 arbitration F5).
	Panics uint64
}

// Poller is the single background poller that discovers an externally rotated
// master token and publishes the resulting revocation through Revocation
// .Refresh (PLAN §2.2 第 2 条, §5.A 第 6 条).
//
// One Poller owns exactly one goroutine while it is running, and one
// Revocation accepts exactly one running Poller: the goroutine is created by
// Start and joined by Stop, and the authority's poller slot is held for that
// whole span, so neither "a poller per connection" nor "two pollers drifting
// against each other" can happen (§2.2 第 1/4 条).
//
// Lifecycle semantics, stated exactly:
//
//   - Start on a stopped poller claims the authority's poller slot, spawns the
//     goroutine and returns nil. It performs no I/O itself and does not block
//     on the first load; the goroutine performs a seed refresh immediately and
//     then waits for the ticker, so the baseline is established without waiting
//     a whole period while the caller keeps serving.
//   - Start on an already running poller is an idempotent no-op returning nil,
//     and never spawns a second goroutine.
//   - Start on an authority whose slot is held by another poller returns
//     ErrPollerAlreadyRunning.
//   - Stop is idempotent, stops the ticker, and joins the goroutine: after it
//     returns there is no tick, no goroutine and no held slot. A Stop that runs
//     while another Stop is joining waits for the same join.
//   - Start after Stop works, with a fresh ticker and a fresh seed refresh. The
//     error latch (InError) and ConsecutiveErrors are reset by Start so a
//     failure in the new run reports as a fresh edge; every other counter keeps
//     accumulating across runs.
//
// The event hook is bound by the non-blocking contract of §2.2 第 6 条 extended
// to it: it must not call Stop on this same Poller (self-join deadlock plus a
// permanently leaked poller slot), must not wait for the poller or for the
// network, and must return promptly — see SetEventHook and PollEvent.
//
// Error handling: a failed load is applied by Refresh, which keeps the last
// successful token and generation untouched (T10), so a poll error never bumps
// the generation. The poller adds no retry, no backoff and no second state
// machine; it only debounces the *reporting* as described on PollEvent.
//
// The configuration fields (rev, load, interval, newTicker) are written once at
// construction and never mutated, so the goroutine reads them without
// synchronisation. The mutable fields below are guarded by mu, except stopc and
// donec which are created and closed under mu but only ever sent to or waited
// on outside it.
type Poller struct {
	rev       *Revocation
	load      Loader
	interval  time.Duration
	newTicker tickSource

	mu      sync.Mutex
	state   pollerState
	hook    func(PollEvent)
	seq     uint64
	stats   PollStats
	tickOn  bool // a tick currently occupies the loop; guards TickInFlight
	stopc   chan struct{}
	donec   chan struct{}
	tickers uint64 // tickSource invocations, for the single-loop assertions
}

// NewPoller builds a poller with the production default period
// DefaultPollInterval (1 second, PLAN §2.2 第 2 条). The Loader is the same
// narrow seam Refresh takes: production passes ProcessConfigLoader, tests pass a fake,
// so no test ever reaches the real user configuration file.
func NewPoller(rev *Revocation, load Loader) *Poller {
	return NewPollerWithInterval(rev, load, DefaultPollInterval)
}

// NewPollerWithInterval builds a poller with an explicit period. A zero or
// negative interval is normalised to DefaultPollInterval rather than accepted:
// a non-positive period would spin the CPU and would silently turn the bounded
// poll into a busy loop, which §2.2 第 4 条 forbids. Tests that want a
// compressed period pass a small positive duration (or the manual ticker).
func NewPollerWithInterval(rev *Revocation, load Loader, interval time.Duration) *Poller {
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	return &Poller{rev: rev, load: load, interval: interval, newTicker: newSystemTicker}
}

// newPollerWithTicker is the test seam: it lets a unit test drive every tick by
// hand and assert the ticker's lifecycle. It is deliberately unexported,
// because callers outside this package must not be able to replace the clock of
// the daemon's only poller.
func newPollerWithTicker(rev *Revocation, load Loader, interval time.Duration, ticks tickSource) *Poller {
	p := NewPollerWithInterval(rev, load, interval)
	if ticks != nil {
		p.newTicker = ticks
	}
	return p
}

// Interval returns the effective polling period.
func (p *Poller) Interval() time.Duration { return p.interval }

// Running reports whether the poller currently holds a running loop.
func (p *Poller) Running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state == pollerRunning
}

// TickInFlight reports that a tick currently occupies the loop: it is set when
// a tick enters the refresh and cleared when that tick returns — including when
// it unwinds through a recovered panic.
//
// It is deliberately its own latched state rather than derived from Ticks >
// Completed: a panicked attempt never reaches Completed (see PollStats.Completed),
// so a derived signal would stay true forever after the first loader panic and
// would report a phantom tick that nothing can ever join.
func (p *Poller) TickInFlight() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tickOn
}

// Stats returns the token-free counters. It never returns a token, a peer or a
// loader error value.
func (p *Poller) Stats() PollStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.stats
	s.Running = p.state == pollerRunning
	s.Interval = p.interval
	return s
}

// SetEventHook installs or clears the optional token-free event sink. It is
// safe at any time, before or after Start; the last setter wins and a nil hook
// makes the poller silent. Events are emitted outside the poller lock, at most
// once per noteworthy tick, in tick order, so re-entering the read-only surface
// from the hook — Stats, Running, TickInFlight, another SetEventHook — is safe
// and must not deadlock.
//
// The hook itself carries the hard contract documented on PollEvent and mirrors
// the one PLAN §2.2 第 6 条 puts on RevokeHook:
//
//   - It must NOT call Stop on the same Poller: Stop joins the goroutine that
//     is invoking the hook, so that call self-joins and deadlocks forever, and
//     the authority's single poller slot is never released. This is a documented
//     prohibition, not something the type can distinguish at run time — a Stop
//     arriving from a *different* goroutine is a legitimate shutdown that must
//     still be allowed to join, and no flag could tell the two apart without
//     letting that concurrent Stop skip the join it is contractually owed.
//   - It must not wait for the poller, for a client or for the network, must
//     not call an instance Manager/Stop and must not hold a global lock across
//     I/O. Only non-blocking work: close a buffered channel, cancel a context,
//     an idempotent Close of an in-memory handle, a non-blocking append.
//   - It must return promptly, because it runs inline on the daemon's only
//     detector: a blocked hook turns the §2.2 第 2 条 one-second detection bound
//     into an unbounded one.
//
// A panicking hook is recovered and counted; its panic value is never printed.
func (p *Poller) SetEventHook(hook func(PollEvent)) {
	p.mu.Lock()
	p.hook = hook
	p.mu.Unlock()
}

// Start spawns the poller's single goroutine. See the type documentation for the
// exact idempotence and refusal semantics.
func (p *Poller) Start() error {
	return p.start(true)
}

func (p *Poller) start(allowJoinWait bool) error {
	if p == nil || p.rev == nil {
		return ErrNoRevocation
	}

	p.mu.Lock()
	switch p.state {
	case pollerRunning:
		// Idempotent: already started, no second goroutine, no second ticker.
		p.mu.Unlock()
		return nil

	case pollerStopping:
		// The previous loop is still joining and still owns the authority slot.
		// Wait for that join, then retry once; a second concurrent Stop landing in
		// between is reported instead of being chased forever.
		donec := p.donec
		p.mu.Unlock()
		if !allowJoinWait || donec == nil {
			return ErrPollerAlreadyRunning
		}
		<-donec
		return p.start(false)

	case pollerStopped:
		if !p.rev.claimPollerSlot() {
			p.mu.Unlock()
			return ErrPollerAlreadyRunning
		}
		p.state = pollerRunning
		// A restart is a new reporting epoch: the error latch and the
		// consecutive-failure run are reset so a failure in the new run is a
		// fresh edge that reaches the consumer instead of being debounced into
		// the silence of the previous run. Every cumulative counter — Ticks,
		// Completed, Errors, ErrorEdges, Bumps, RevokedConns, Events, Panics —
		// keeps accumulating across Start→Stop→Start.
		p.stats.InError = false
		p.stats.ConsecutiveErrors = 0
		p.stopc = make(chan struct{})
		p.donec = make(chan struct{})
		stopc, donec := p.stopc, p.donec
		p.mu.Unlock()

		go p.loop(stopc, donec)
		return nil
	}

	p.mu.Unlock()
	return ErrNoRevocation
}

// Stop stops the ticker, joins the goroutine and releases the authority's
// poller slot, and is idempotent: every caller observes the same quiescence,
// including one that arrives while another Stop is still joining (PLAN §5.A 第
// 6 条 "停止并 join"). After Stop returns there is no tick, no goroutine and no
// slot, so a subsequent Start is a clean restart.
//
// Stop waits for an in-flight tick to finish, so its duration is bounded by the
// Loader it used — for production that is one config.Load, and a Loader that
// blocks forever is a wiring bug this package does not paper over with a
// timeout.
func (p *Poller) Stop() {
	if p == nil {
		return
	}

	p.mu.Lock()
	switch p.state {
	case pollerStopped:
		p.mu.Unlock()
		return
	case pollerStopping:
		donec := p.donec
		p.mu.Unlock()
		if donec != nil {
			<-donec
		}
		return
	case pollerRunning:
		p.state = pollerStopping
		stopc, donec := p.stopc, p.donec
		p.mu.Unlock()
		if stopc != nil {
			close(stopc)
		}
		if donec != nil {
			<-donec
		} else {
			p.rev.releasePollerSlot()
		}
		return
	}
	p.mu.Unlock()
}

// loop is the poller goroutine. Its defer is the only place that turns a
// stopping poller back into a stopped one: it releases the authority slot, marks
// the lifecycle reusable and only then closes donec, so any caller that has been
// joined is guaranteed that a later Start can claim the slot again. A panic that
// escaped tickOnce — a broken tickSource, most of all — is recovered here rather
// than killing the daemon, and is counted without printing its value.
func (p *Poller) loop(stopc, donec chan struct{}) {
	defer func() {
		if recover() != nil {
			p.mu.Lock()
			p.stats.Panics++
			p.mu.Unlock()
		}
		p.rev.releasePollerSlot()
		p.mu.Lock()
		if p.state == pollerStopping {
			p.state = pollerStopped
		}
		p.mu.Unlock()
		close(donec)
	}()

	c, stop := p.newTicker(p.interval)
	if stop == nil {
		stop = func() {}
	}
	// The ticker is stopped by the goroutine that created it, on every exit
	// path, so a stopped poller leaks no runtime timer either.
	defer stop()

	// Seed refresh: establish or refresh the baseline without waiting a whole
	// period, so a restart after a Stop never serves a stale baseline.
	p.tickOnce()

	for {
		if stopped(stopc) {
			return
		}
		// A tick is only acted on when no Stop has been requested: Go selects at
		// random among ready cases, so without this the loop could turn a tick
		// that is already pending into a refresh after Stop (§6.1 行「Stop 后无
		// tick」). A refresh that is already in flight is joined by Stop, so no
		// tick ever runs after Stop returns.
		if !tickTaken(c, stopc) {
			return
		}
		p.tickOnce()
	}
}

// tickTaken takes one pending tick unless the stop channel is closed. The
// pre-check matters: it keeps a tick parked when the loop was already about to
// leave. The post-check inside the select is defence-in-depth for the case where
// the closed stop channel and a tick are ready at the same instant — Go then
// picks at random, and the re-check prefers the stop. That branch cannot be
// driven deterministically from a test, and the arbitration accepted the
// surviving mutants (c / cwc) as documented residual risk rather than asking for
// a wider abstraction here.
func tickTaken(c <-chan time.Time, stopc chan struct{}) bool {
	if stopped(stopc) {
		return false
	}
	select {
	case <-stopc:
		return false
	case <-c:
		// Defence-in-depth, not a reachable-by-construction branch: prefer the
		// stop when both were ready.
		return !stopped(stopc)
	}
}

// stopped is a non-blocking probe of a closed channel, so the poller can prefer
// the stop signal over a tick that is already pending.
func stopped(stopc chan struct{}) bool {
	select {
	case <-stopc:
		return true
	default:
		return false
	}
}

// tickOnce performs one refresh attempt and the debounced reporting around it.
// A panicking Loader or hook is recovered and counted, never printed. The single
// defer clears the in-flight latch on every exit path — normal, panicked or
// otherwise unwound — so a tick that never produced an outcome never keeps
// claiming that it is still running (K2): the latch cannot be stranded by a panic
// the way a Ticks-minus-Completed derivation would be.
func (p *Poller) tickOnce() {
	defer func() {
		p.mu.Lock()
		p.tickOn = false
		if recover() != nil {
			p.stats.Panics++
		}
		p.mu.Unlock()
	}()

	p.mu.Lock()
	p.seq++
	seq := p.seq
	p.stats.Ticks++
	p.tickOn = true
	hook := p.hook
	p.mu.Unlock()

	// Refresh is the single publisher: it applies the load outcome, bumps the
	// generation on a genuine change and runs the T11 fan-out. The poller adds
	// nothing to that path.
	res := p.rev.Refresh(p.load)

	p.mu.Lock()
	p.stats.Bumps += boolToUint64(res.Bumped)
	p.stats.Completed++
	p.stats.RevokedConns += uint64(res.RevokedConns)
	edge := false
	if res.OK {
		p.stats.ConsecutiveErrors = 0
		if p.stats.InError {
			p.stats.InError = false
			p.stats.ErrorEdges++
			edge = true
		}
	} else {
		p.stats.Errors++
		p.stats.ConsecutiveErrors++
		if !p.stats.InError {
			p.stats.InError = true
			p.stats.ErrorEdges++
			edge = true
		}
	}
	ev := PollEvent{
		Seq:               seq,
		OK:                res.OK,
		Bumped:            res.Bumped,
		Initialized:       res.Initialized,
		Edge:              edge,
		PrevGen:           res.PrevGen,
		Gen:               res.Gen,
		Revoked:           res.RevokedConns,
		ConsecutiveErrors: p.stats.ConsecutiveErrors,
	}
	// Debounce: a failure of an authority that is already failing is counted but
	// not reported, and an unchanged success is silent. Only the edges, a bump
	// and the baseline are noteworthy.
	quiet := !res.Bumped && !res.Initialized && !edge
	if hook != nil && !quiet {
		p.stats.Events++
	}
	p.mu.Unlock()

	if hook != nil && !quiet {
		hook(ev)
	}
}

func boolToUint64(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// claimPollerSlot takes the authority's single poller slot, returning false when
// another poller already holds it. This is the enforcement point for "one daemon,
// one poller" (§2.2 第 2/4 条): it is a property of the type, not a convention.
//
// Lock order across the package is Poller.mu → Revocation.mu; nothing in this
// package takes them in the opposite order.
func (r *Revocation) claimPollerSlot() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pollerBound {
		return false
	}
	r.pollerBound = true
	return true
}

// releasePollerSlot frees the slot. It is idempotent, so a defensive double
// release can never wedge the authority into a state where no poller can ever
// start again.
func (r *Revocation) releasePollerSlot() {
	r.mu.Lock()
	r.pollerBound = false
	r.mu.Unlock()
}

// pollerSlotHeld reports the slot state. Unexported: it is a structural
// invariant for tests and diagnostics inside this package, not caller API.
func (r *Revocation) pollerSlotHeld() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.pollerBound
}
