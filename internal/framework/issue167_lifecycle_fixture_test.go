package framework

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	"myworktree/internal/store"
)

type issue167Event struct {
	Seq             int
	Type            string
	ID              string
	Status          string
	Err             string
	Handle          *issue167HandleState
	Instance        store.ManagedInstance
	ExpectedVersion int64
	Version         int64
	At              time.Time
}

type issue167EventLog struct {
	mu     sync.Mutex
	seq    int
	events []issue167Event
	notify chan struct{}
}

func newIssue167EventLog() *issue167EventLog {
	return &issue167EventLog{notify: make(chan struct{})}
}

func (l *issue167EventLog) emit(ev issue167Event) issue167Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	ev.Seq = l.seq
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	l.events = append(l.events, ev)
	if l.notify == nil {
		l.notify = make(chan struct{})
	}
	close(l.notify)
	l.notify = make(chan struct{})
	return ev
}

func (l *issue167EventLog) snapshot() []issue167Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]issue167Event, len(l.events))
	copy(out, l.events)
	return out
}

func (l *issue167EventLog) sequence() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

func (l *issue167EventLog) count(match func(issue167Event) bool) int {
	n := 0
	for _, ev := range l.snapshot() {
		if match(ev) {
			n++
		}
	}
	return n
}

func (l *issue167EventLog) first(match func(issue167Event) bool) (issue167Event, bool) {
	for _, ev := range l.snapshot() {
		if match(ev) {
			return ev, true
		}
	}
	return issue167Event{}, false
}

func (l *issue167EventLog) waitSince(marker int, budget time.Duration, match func(issue167Event) bool) (issue167Event, bool) {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		l.mu.Lock()
		for _, ev := range l.events {
			if ev.Seq > marker && match(ev) {
				l.mu.Unlock()
				return ev, true
			}
		}
		ch := l.notify
		if ch == nil {
			ch = make(chan struct{})
			l.notify = ch
		}
		l.mu.Unlock()
		select {
		case <-ch:
			continue
		case <-timer.C:
			l.mu.Lock()
			defer l.mu.Unlock()
			for _, ev := range l.events {
				if ev.Seq > marker && match(ev) {
					return ev, true
				}
			}
			return issue167Event{}, false
		}
	}
}

type issue167HandleState struct {
	Seq int
	ID  string

	mu        sync.Mutex
	alive     bool
	publisher Publisher
	ready     *ReadySignal
}

func (h *issue167HandleState) setAlive(alive bool) {
	h.mu.Lock()
	h.alive = alive
	h.mu.Unlock()
}

func (h *issue167HandleState) isAlive() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.alive
}

func (h *issue167HandleState) setPublisher(p Publisher) {
	h.mu.Lock()
	h.publisher = p
	h.mu.Unlock()
}

func (h *issue167HandleState) getPublisher() Publisher {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.publisher
}

func (h *issue167HandleState) setReady(ready *ReadySignal) {
	h.mu.Lock()
	h.ready = ready
	h.mu.Unlock()
}

func (h *issue167HandleState) getReady() *ReadySignal {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.ready
}

type issue167SpawnCall struct {
	Ctx            context.Context
	ID             string
	Handle         Handle
	State          *issue167HandleState
	Ready          *ReadySignal
	CtxErrAtReturn error
	// Params is a snapshot of the SpawnParams received by the kind,
	// with ExtraEnv deep-copied, so tests can assert the exact
	// configuration a Restart/Start delivered (F-01).
	Params SpawnParams
	// ReceivedEnv is the original ExtraEnv map reference received
	// by the kind (no copy), so tests can simulate a kind-side
	// mutation and prove it cannot reach committed records.
	ReceivedEnv map[string]string
}

func issue167SnapshotSpawnParams(p SpawnParams) SpawnParams {
	out := p
	if p.ExtraEnv != nil {
		out.ExtraEnv = make(map[string]string, len(p.ExtraEnv))
		for key, value := range p.ExtraEnv {
			out.ExtraEnv[key] = value
		}
	}
	return out
}

type issue167SpawnResult struct {
	Handle Handle
	Ready  *ReadySignal
	Err    error
}

type issue167PublisherCall struct {
	ID        string
	State     *issue167HandleState
	Publisher Publisher
}

type issue167StopCall struct {
	Number int
	ID     string
	State  *issue167HandleState
	Grace  int
}

type issue167FakeKind struct {
	name string
	log  *issue167EventLog

	mu                   sync.Mutex
	nextHandle           int
	handles              []*issue167HandleState
	spawnCalls           []issue167SpawnCall
	needsCalls           int
	publisherCalls       int
	stopCalls            []issue167StopCall
	statusCalls          int
	cleanupIDs           []string
	needsGate            chan struct{}
	spawnGate            chan struct{}
	publisherGate        chan struct{}
	stopGate             chan struct{}
	stopGates            map[int]chan struct{}
	spawnErr             error
	spawnErrKeepAlive    bool
	spawnErrReturnHandle bool
	spawnRespectCtx      bool
	stopErrors           []error
	onStop               func(issue167StopCall)
	status               Status
	statusReason         string
	statusOverride       bool
	needsEntered         chan struct{}
	spawnEntered         chan issue167SpawnCall
	publisherEntered     chan issue167PublisherCall
	stopEntered          chan issue167StopCall
	statusEntered        chan issue167StopCall
	releaseCh            chan struct{}
	releaseOnce          sync.Once
}

func newIssue167FakeKind(log *issue167EventLog) *issue167FakeKind {
	return &issue167FakeKind{
		name:             "issue167-kind",
		log:              log,
		status:           StatusStarting,
		stopGates:        make(map[int]chan struct{}),
		needsEntered:     make(chan struct{}, 16),
		spawnEntered:     make(chan issue167SpawnCall, 16),
		publisherEntered: make(chan issue167PublisherCall, 16),
		stopEntered:      make(chan issue167StopCall, 64),
		statusEntered:    make(chan issue167StopCall, 64),
		releaseCh:        make(chan struct{}),
	}
}

func (k *issue167FakeKind) Manifest() KindInfo {
	return KindInfo{Name: k.name, Label: "Issue 167 fixture"}
}

func (k *issue167FakeKind) waitGate(gate chan struct{}) {
	if gate == nil {
		return
	}
	select {
	case <-gate:
	case <-k.releaseCh:
	}
}

func (k *issue167FakeKind) NeedsOutputBuffer() bool {
	k.mu.Lock()
	k.needsCalls++
	gate := k.needsGate
	k.mu.Unlock()
	k.log.emit(issue167Event{Type: "kind_needs_buffer"})
	select {
	case k.needsEntered <- struct{}{}:
	default:
	}
	k.waitGate(gate)
	return false
}

func (k *issue167FakeKind) Spawn(ctx context.Context, params SpawnParams) (Handle, *ReadySignal, error) {
	k.mu.Lock()
	k.nextHandle++
	state := &issue167HandleState{Seq: k.nextHandle, ID: params.InstanceID, alive: true}
	ready := NewReadySignal()
	state.setReady(ready)
	handle := NewHandle(k.name, state)
	call := issue167SpawnCall{Ctx: ctx, ID: params.InstanceID, Handle: handle, State: state, Ready: ready, Params: issue167SnapshotSpawnParams(params), ReceivedEnv: params.ExtraEnv}
	k.handles = append(k.handles, state)
	callIndex := len(k.spawnCalls)
	k.spawnCalls = append(k.spawnCalls, call)
	gate := k.spawnGate
	spawnErr := k.spawnErr
	keepAlive := k.spawnErrKeepAlive
	returnHandle := k.spawnErrReturnHandle
	respectCtx := k.spawnRespectCtx
	k.mu.Unlock()
	k.log.emit(issue167Event{Type: "kind_spawn_enter", ID: params.InstanceID, Handle: state})
	select {
	case k.spawnEntered <- call:
	default:
	}
	k.waitGate(gate)
	recordReturn := func() {
		k.mu.Lock()
		k.spawnCalls[callIndex].CtxErrAtReturn = ctx.Err()
		k.mu.Unlock()
	}
	if respectCtx && ctx.Err() != nil {
		ctxErr := ctx.Err()
		state.setAlive(false)
		recordReturn()
		k.log.emit(issue167Event{Type: "kind_spawn_return", ID: params.InstanceID, Handle: state, Err: ctxErr.Error()})
		return Handle{}, ready, ctxErr
	}
	if spawnErr != nil {
		state.setAlive(keepAlive)
		recordReturn()
		k.log.emit(issue167Event{Type: "kind_spawn_return", ID: params.InstanceID, Handle: state, Err: spawnErr.Error()})
		if returnHandle {
			return handle, ready, spawnErr
		}
		return Handle{}, ready, spawnErr
	}
	if respectCtx {
		go func() {
			select {
			case <-ctx.Done():
				state.setAlive(false)
				k.log.emit(issue167Event{Type: "kind_proc_killed_by_spawn_ctx", ID: params.InstanceID, Handle: state})
			case <-k.releaseCh:
			}
		}()
	}
	recordReturn()
	k.log.emit(issue167Event{Type: "kind_spawn_return", ID: params.InstanceID, Handle: state})
	return handle, ready, nil
}

func (k *issue167FakeKind) SetPublishers(handle Handle, p Publisher) {
	state, _ := handle.Unwrap().(*issue167HandleState)
	if state != nil {
		state.setPublisher(p)
	}
	k.mu.Lock()
	k.publisherCalls++
	gate := k.publisherGate
	k.mu.Unlock()
	id := ""
	if state != nil {
		id = state.ID
	}
	k.log.emit(issue167Event{Type: "kind_publisher_enter", ID: id, Handle: state})
	select {
	case k.publisherEntered <- issue167PublisherCall{ID: id, State: state, Publisher: p}:
	default:
	}
	k.waitGate(gate)
	k.log.emit(issue167Event{Type: "kind_publisher_return", ID: id, Handle: state})
}

func (k *issue167FakeKind) Stop(handle Handle, grace int) error {
	state, _ := handle.Unwrap().(*issue167HandleState)
	k.mu.Lock()
	call := issue167StopCall{Number: len(k.stopCalls) + 1, State: state, Grace: grace}
	if state != nil {
		call.ID = state.ID
	}
	k.stopCalls = append(k.stopCalls, call)
	gate := k.stopGate
	if perCall := k.stopGates[call.Number]; perCall != nil {
		gate = perCall
	}
	var stopErr error
	if call.Number <= len(k.stopErrors) {
		stopErr = k.stopErrors[call.Number-1]
	}
	onStop := k.onStop
	k.mu.Unlock()
	k.log.emit(issue167Event{Type: "kind_stop_enter", ID: call.ID, Handle: state})
	select {
	case k.stopEntered <- call:
	default:
	}
	k.waitGate(gate)
	if onStop != nil {
		onStop(call)
	}
	if stopErr == nil && state != nil {
		state.setAlive(false)
	}
	errText := ""
	if stopErr != nil {
		errText = stopErr.Error()
	}
	k.log.emit(issue167Event{Type: "kind_stop_return", ID: call.ID, Handle: state, Err: errText})
	return stopErr
}

func (k *issue167FakeKind) Status(handle Handle) (Status, string) {
	state, _ := handle.Unwrap().(*issue167HandleState)
	k.mu.Lock()
	k.statusCalls++
	status, reason, override := k.status, k.statusReason, k.statusOverride
	call := issue167StopCall{Number: k.statusCalls, State: state}
	if state != nil {
		call.ID = state.ID
	}
	k.mu.Unlock()
	if !override && (state == nil || !state.isAlive()) {
		status, reason = StatusExited, ""
	}
	k.log.emit(issue167Event{Type: "kind_status", ID: call.ID, Handle: state, Status: status.String(), Err: reason})
	select {
	case k.statusEntered <- call:
	default:
	}
	return status, reason
}

func (k *issue167FakeKind) ReadLogs(handle Handle, since int64, maxBytes int64) (string, int64, error) {
	return "", since, nil
}

func (k *issue167FakeKind) HTTPHint(string) string { return "" }

func (k *issue167FakeKind) RegisterHTTP(*http.ServeMux, string, Handle) {}

func (k *issue167FakeKind) KindBlob(Handle) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}

func (k *issue167FakeKind) Cleanup(id string) error {
	k.mu.Lock()
	k.cleanupIDs = append(k.cleanupIDs, id)
	k.mu.Unlock()
	k.log.emit(issue167Event{Type: "kind_cleanup", ID: id})
	return nil
}

func (k *issue167FakeKind) release() {
	k.releaseOnce.Do(func() { close(k.releaseCh) })
}

func (k *issue167FakeKind) setNeedsGate(gate chan struct{}) {
	k.mu.Lock()
	k.needsGate = gate
	k.mu.Unlock()
}

func (k *issue167FakeKind) setSpawnGate(gate chan struct{}) {
	k.mu.Lock()
	k.spawnGate = gate
	k.mu.Unlock()
}

func (k *issue167FakeKind) setPublisherGate(gate chan struct{}) {
	k.mu.Lock()
	k.publisherGate = gate
	k.mu.Unlock()
}

func (k *issue167FakeKind) setStopGate(gate chan struct{}) {
	k.mu.Lock()
	k.stopGate = gate
	k.mu.Unlock()
}

func (k *issue167FakeKind) setStopGateForCall(number int, gate chan struct{}) {
	k.mu.Lock()
	k.stopGates[number] = gate
	k.mu.Unlock()
}

func (k *issue167FakeKind) setStopErrors(errs ...error) {
	k.mu.Lock()
	k.stopErrors = append([]error(nil), errs...)
	k.mu.Unlock()
}

func (k *issue167FakeKind) setOnStop(fn func(issue167StopCall)) {
	k.mu.Lock()
	k.onStop = fn
	k.mu.Unlock()
}

func (k *issue167FakeKind) setStatus(status Status, reason string) {
	k.mu.Lock()
	k.status, k.statusReason, k.statusOverride = status, reason, true
	k.mu.Unlock()
}

func (k *issue167FakeKind) setSpawnErrorMode(err error, keepAlive, returnHandle bool) {
	k.mu.Lock()
	k.spawnErr = err
	k.spawnErrKeepAlive = keepAlive
	k.spawnErrReturnHandle = returnHandle
	k.mu.Unlock()
}

func (k *issue167FakeKind) setSpawnRespectCtx(respect bool) {
	k.mu.Lock()
	k.spawnRespectCtx = respect
	k.mu.Unlock()
}

func (k *issue167FakeKind) spawnCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.spawnCalls)
}

func (k *issue167FakeKind) needsCallCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.needsCalls
}

func (k *issue167FakeKind) allHandles() []*issue167HandleState {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]*issue167HandleState(nil), k.handles...)
}

func (k *issue167FakeKind) liveHandleCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	count := 0
	for _, state := range k.handles {
		if state.isAlive() {
			count++
		}
	}
	return count
}

func (k *issue167FakeKind) spawnCall(number int) (issue167SpawnCall, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if number < 1 || number > len(k.spawnCalls) {
		return issue167SpawnCall{}, false
	}
	return k.spawnCalls[number-1], true
}

// spawnParams returns the recorded SpawnParams snapshot for the
// nth Spawn call (1-based).
func (k *issue167FakeKind) spawnParams(number int) (SpawnParams, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if number < 1 || number > len(k.spawnCalls) {
		return SpawnParams{}, false
	}
	return issue167SnapshotSpawnParams(k.spawnCalls[number-1].Params), true
}

func (k *issue167FakeKind) stopCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.stopCalls)
}

func (k *issue167FakeKind) stopCountFor(state *issue167HandleState) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	n := 0
	for _, call := range k.stopCalls {
		if call.State == state {
			n++
		}
	}
	return n
}

func (k *issue167FakeKind) statusCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.statusCalls
}

func (k *issue167FakeKind) cleanups() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.cleanupIDs...)
}

func (k *issue167FakeKind) publisherFor(state *issue167HandleState) Publisher {
	if state == nil {
		return nil
	}
	return state.getPublisher()
}

func (k *issue167FakeKind) markExited(state *issue167HandleState, code int) error {
	if state != nil {
		state.setAlive(false)
	}
	if p := k.publisherFor(state); p != nil {
		return p.MarkExited(code)
	}
	return errors.New("fixture publisher is not bound")
}

type issue167SaveAttempt struct {
	Number          int
	State           store.State
	ExpectedVersion int64
	Terminal        bool
	StartedAt       time.Time
	FinishedAt      time.Time
	Committed       bool
	Err             error
}

type issue167FakeStore struct {
	log *issue167EventLog

	mu                  sync.Mutex
	current             store.State
	loadCalls           int
	onLoad              func(int)
	loadErrors          []error
	persistentLoadErr   error
	saveFailureRule     func(int, store.State, int64) error
	terminalFilter      func(store.State, store.State) bool
	preCommit           func(int, store.State, int64)
	postCommit          func(int, store.State)
	attempts            []issue167SaveAttempt
	commits             []store.State
	terminalFailure     error
	terminalHold        time.Duration
	terminalAttempts    []time.Time
	terminalSaveEvents  chan time.Time
	terminalInFlight    int
	maxTerminalInFlight int
	releaseCh           chan struct{}
	releaseOnce         sync.Once
}

func newIssue167FakeStore(log *issue167EventLog) *issue167FakeStore {
	return &issue167FakeStore{
		log: log,
		current: store.State{
			Worktrees: []store.ManagedWorktree{{ID: "wt-1", Name: "synthetic", Path: "/synthetic/wt"}},
			TabOrder:  make(map[string][]string),
		},
		terminalSaveEvents: make(chan time.Time, 2048),
		releaseCh:          make(chan struct{}),
	}
}

func issue167CloneState(st store.State) store.State {
	out := st
	out.Worktrees = append([]store.ManagedWorktree(nil), st.Worktrees...)
	out.Instances = make([]store.ManagedInstance, len(st.Instances))
	for i, inst := range st.Instances {
		out.Instances[i] = inst
		if inst.Env != nil {
			out.Instances[i].Env = make(map[string]string, len(inst.Env))
			for key, value := range inst.Env {
				out.Instances[i].Env[key] = value
			}
		}
		if inst.Extra != nil {
			out.Instances[i].Extra = make(map[string]string, len(inst.Extra))
			for key, value := range inst.Extra {
				out.Instances[i].Extra[key] = value
			}
		}
		out.Instances[i].KindBlob = append(json.RawMessage(nil), inst.KindBlob...)
	}
	if st.TabOrder != nil {
		out.TabOrder = make(map[string][]string, len(st.TabOrder))
		for key, ids := range st.TabOrder {
			out.TabOrder[key] = append([]string(nil), ids...)
		}
	}
	if st.Replacements != nil {
		out.Replacements = make(map[string]string, len(st.Replacements))
		for key, value := range st.Replacements {
			out.Replacements[key] = value
		}
	}
	return out
}

// TestIssue167FixtureCloneStateReplacementsIsolation is the F-05
// fixture counterexample: a cloned state's Replacements map must not
// alias the input's map in either direction.
func TestIssue167FixtureCloneStateReplacementsIsolation(t *testing.T) {
	in := store.State{
		Instances:    []store.ManagedInstance{{ID: "cur-1", Status: StatusStopped.String()}},
		Replacements: map[string]string{"old-1": "cur-1"},
	}
	out := issue167CloneState(in)
	if out.Replacements["old-1"] != "cur-1" {
		t.Fatalf("clone replacements=%v, want old-1:cur-1", out.Replacements)
	}
	out.Replacements["old-2"] = "cur-1"
	out.Replacements["old-1"] = "mutated"
	if _, present := in.Replacements["old-2"]; present || in.Replacements["old-1"] != "cur-1" {
		t.Fatalf("mutating clone leaked into input: %v", in.Replacements)
	}
	in.Replacements["old-3"] = "cur-1"
	if _, present := out.Replacements["old-3"]; present {
		t.Fatalf("mutating input leaked into clone: %v", out.Replacements)
	}
	var empty store.State
	if got := issue167CloneState(empty); got.Replacements != nil {
		t.Fatalf("nil Replacements cloned as %v, want nil", got.Replacements)
	}
}

func issue167TerminalStatus(status string) bool {
	switch status {
	case StatusStopped.String(), StatusFailed.String(), StatusExited.String():
		return true
	default:
		return false
	}
}

func issue167TerminalTransition(incoming, current store.State) bool {
	previous := make(map[string]string, len(current.Instances))
	for _, inst := range current.Instances {
		previous[inst.ID] = inst.Status
	}
	for _, inst := range incoming.Instances {
		before, exists := previous[inst.ID]
		if issue167TerminalStatus(inst.Status) && (!exists || !issue167TerminalStatus(before)) {
			return true
		}
	}
	return false
}

func (s *issue167FakeStore) Load() (store.State, error) {
	s.mu.Lock()
	s.loadCalls++
	call := s.loadCalls
	hook := s.onLoad
	s.mu.Unlock()
	if hook != nil {
		hook(call)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.loadErrors) > 0 {
		err := s.loadErrors[0]
		s.loadErrors = s.loadErrors[1:]
		return store.State{}, err
	}
	if s.persistentLoadErr != nil {
		return store.State{}, s.persistentLoadErr
	}
	return issue167CloneState(s.current), nil
}

func (s *issue167FakeStore) SaveWithVersion(st store.State, expectedVersion int64) error {
	s.mu.Lock()
	terminal := false
	if s.terminalFilter != nil {
		terminal = s.terminalFilter(issue167CloneState(st), issue167CloneState(s.current))
	} else {
		terminal = issue167TerminalTransition(st, s.current)
	}
	now := time.Now()
	number := len(s.attempts) + 1
	attempt := issue167SaveAttempt{
		Number: number, State: issue167CloneState(st), ExpectedVersion: expectedVersion,
		Terminal: terminal, StartedAt: now,
	}
	s.attempts = append(s.attempts, attempt)
	preCommit := s.preCommit
	postCommit := s.postCommit
	hold := s.terminalHold
	if terminal {
		s.terminalInFlight++
		if s.terminalInFlight > s.maxTerminalInFlight {
			s.maxTerminalInFlight = s.terminalInFlight
		}
		s.terminalAttempts = append(s.terminalAttempts, now)
	}
	s.mu.Unlock()

	if terminal {
		select {
		case s.terminalSaveEvents <- now:
		default:
		}
	}
	if preCommit != nil {
		preCommit(number, issue167CloneState(st), expectedVersion)
	}
	if terminal && hold > 0 {
		timer := time.NewTimer(hold)
		select {
		case <-timer.C:
		case <-s.releaseCh:
			if !timer.Stop() {
				<-timer.C
			}
		}
	}

	s.mu.Lock()
	var err error
	switch {
	case expectedVersion >= 0 && s.current.Version != expectedVersion:
		err = store.ErrVersionConflict
	case s.saveFailureRule != nil:
		err = s.saveFailureRule(number, issue167CloneState(st), expectedVersion)
	}
	if err == nil && terminal && s.terminalFailure != nil {
		err = s.terminalFailure
	}
	if err == nil {
		st.Version = s.current.Version + 1
		committed := issue167CloneState(st)
		s.current = committed
		s.commits = append(s.commits, issue167CloneState(committed))
		for _, inst := range committed.Instances {
			s.log.emit(issue167Event{
				Type: "store_commit", ID: inst.ID, Status: inst.Status, Instance: inst,
				ExpectedVersion: expectedVersion, Version: st.Version,
			})
		}
	}
	s.attempts[number-1].FinishedAt = time.Now()
	s.attempts[number-1].Committed = err == nil
	s.attempts[number-1].Err = err
	if terminal {
		s.terminalInFlight--
	}
	s.mu.Unlock()
	if err == nil && postCommit != nil {
		postCommit(number, issue167CloneState(st))
	}
	return err
}

func (s *issue167FakeStore) release() {
	s.releaseOnce.Do(func() { close(s.releaseCh) })
}

func (s *issue167FakeStore) setLoadErrors(persistent error, queued ...error) {
	s.mu.Lock()
	s.persistentLoadErr = persistent
	s.loadErrors = append([]error(nil), queued...)
	s.mu.Unlock()
}

func (s *issue167FakeStore) setOnLoad(hook func(int)) {
	s.mu.Lock()
	s.onLoad = hook
	s.mu.Unlock()
}

func (s *issue167FakeStore) loadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadCalls
}

func (s *issue167FakeStore) setTerminalFilter(filter func(store.State, store.State) bool) {
	s.mu.Lock()
	s.terminalFilter = filter
	s.mu.Unlock()
}

func (s *issue167FakeStore) setSaveFailureRule(rule func(int, store.State, int64) error) {
	s.mu.Lock()
	s.saveFailureRule = rule
	s.mu.Unlock()
}

func (s *issue167FakeStore) setPreCommit(hook func(int, store.State, int64)) {
	s.mu.Lock()
	s.preCommit = hook
	s.mu.Unlock()
}

func (s *issue167FakeStore) setPostCommit(hook func(int, store.State)) {
	s.mu.Lock()
	s.postCommit = hook
	s.mu.Unlock()
}

func (s *issue167FakeStore) setTerminalFailure(err error, hold time.Duration) {
	s.mu.Lock()
	s.terminalFailure = err
	s.terminalHold = hold
	s.mu.Unlock()
}

func (s *issue167FakeStore) currentInstance(id string) (store.ManagedInstance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, inst := range s.current.Instances {
		if inst.ID == id {
			return inst, true
		}
	}
	return store.ManagedInstance{}, false
}

func (s *issue167FakeStore) currentState() store.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return issue167CloneState(s.current)
}

func (s *issue167FakeStore) saveAttempts() []issue167SaveAttempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]issue167SaveAttempt, len(s.attempts))
	copy(out, s.attempts)
	return out
}

func (s *issue167FakeStore) saveAttemptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.attempts)
}

func (s *issue167FakeStore) committedStates() []store.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]store.State, len(s.commits))
	for i, st := range s.commits {
		out[i] = issue167CloneState(st)
	}
	return out
}

func (s *issue167FakeStore) terminalAttemptTimes() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.terminalAttempts...)
}

func (s *issue167FakeStore) maxTerminalConcurrent() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxTerminalInFlight
}

func (s *issue167FakeStore) waitTerminalAttempts(want int, budget time.Duration) []time.Time {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		times := s.terminalAttemptTimes()
		if len(times) >= want {
			return times
		}
		select {
		case <-s.terminalSaveEvents:
		case <-timer.C:
			return s.terminalAttemptTimes()
		}
	}
}

type issue167Sampler struct{}

func (issue167Sampler) VirtualMemory() (MemStat, error) {
	return MemStat{Total: 64 << 30, Available: 32 << 30}, nil
}

type issue167StartResult struct {
	Instance store.ManagedInstance
	Err      error
}

type issue167Fixture struct {
	t       *testing.T
	mgr     *Manager
	kind    *issue167FakeKind
	store   *issue167FakeStore
	log     *issue167EventLog
	startWG sync.WaitGroup

	cancelMu sync.Mutex
	cancels  []context.CancelFunc
}

func newIssue167Fixture(t *testing.T) *issue167Fixture {
	t.Helper()
	log := newIssue167EventLog()
	kind := newIssue167FakeKind(log)
	st := newIssue167FakeStore(log)
	reg := NewRegistry()
	reg.Register(kind)
	mgr := NewManager(reg, st, nil)
	mgr.SetMemorySampler(issue167Sampler{})
	f := &issue167Fixture{t: t, mgr: mgr, kind: kind, store: st, log: log}
	t.Cleanup(func() {
		f.release()
		f.startWG.Wait()
		mgr.mu.Lock()
		ids := make([]string, 0, len(mgr.running))
		running := make([]*runningInstance, 0, len(mgr.running))
		for id, ri := range mgr.running {
			ids = append(ids, id)
			running = append(running, ri)
		}
		mgr.mu.Unlock()
		for _, id := range ids {
			_ = mgr.Stop(id)
		}
		for _, ri := range running {
			ri.cancel()
		}
		for _, ri := range running {
			ri.wg.Wait()
		}
	})
	return f
}

func (f *issue167Fixture) release() {
	f.kind.release()
	f.store.release()
	f.cancelMu.Lock()
	cancels := append([]context.CancelFunc(nil), f.cancels...)
	f.cancelMu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (f *issue167Fixture) trackCancel(cancel context.CancelFunc) {
	f.cancelMu.Lock()
	f.cancels = append(f.cancels, cancel)
	f.cancelMu.Unlock()
}

func (f *issue167Fixture) startAsync(ctx context.Context) <-chan issue167StartResult {
	result := make(chan issue167StartResult, 1)
	f.startWG.Add(1)
	go func() {
		defer f.startWG.Done()
		inst, err := f.mgr.Start(ctx, StartParams{WorktreeID: "wt-1", Kind: f.kind.name, Name: "synthetic"})
		result <- issue167StartResult{Instance: inst, Err: err}
	}()
	return result
}

func issue167Receive[T any](t *testing.T, ch <-chan T, description string) T {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case value := <-ch:
		return value
	case <-timer.C:
		t.Fatalf("fixture control %s was not observable", description)
		var zero T
		return zero
	}
}

func issue167InstanceFields(inst store.ManagedInstance) map[string]any {
	data, _ := json.Marshal(inst)
	fields := make(map[string]any)
	_ = json.Unmarshal(data, &fields)
	return fields
}

func issue167Intent(inst store.ManagedInstance) string {
	value, _ := issue167InstanceFields(inst)["termination_intent"].(string)
	return value
}

func issue167RunningHandle(mgr *Manager, id string) (*runningInstance, bool) {
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	ri, ok := mgr.running[id]
	return ri, ok
}

func issue167CommitCount(log *issue167EventLog, id, status string) int {
	return log.count(func(ev issue167Event) bool {
		return ev.Type == "store_commit" && ev.ID == id && ev.Status == status
	})
}

func issue167FirstCommit(log *issue167EventLog, id, status string) (issue167Event, bool) {
	return log.first(func(ev issue167Event) bool {
		return ev.Type == "store_commit" && ev.ID == id && ev.Status == status
	})
}

func issue167FirstKindEvent(log *issue167EventLog, eventType, id string, state *issue167HandleState) (issue167Event, bool) {
	return log.first(func(ev issue167Event) bool {
		return ev.Type == eventType && ev.ID == id && (state == nil || ev.Handle == state)
	})
}

func issue167WaitCommit(store *issue167FakeStore, id, status string, marker int, budget time.Duration) (issue167Event, bool) {
	return store.log.waitSince(marker, budget, func(ev issue167Event) bool {
		return ev.Type == "store_commit" && ev.ID == id && ev.Status == status
	})
}

func issue167StartRunning(t *testing.T, f *issue167Fixture) (store.ManagedInstance, *issue167HandleState, Publisher) {
	t.Helper()
	result := issue167Receive(t, f.startAsync(context.Background()), "Start return")
	if result.Err != nil {
		t.Fatalf("fixture Start returned error: %v", result.Err)
	}
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	marker := f.log.sequence()
	spawn.Ready.Close()
	if _, ok := issue167WaitCommit(f.store, result.Instance.ID, StatusRunning.String(), marker, 2*time.Second); !ok {
		inst, _ := f.store.currentInstance(result.Instance.ID)
		t.Fatalf("fixture running commit absent; current status=%q", inst.Status)
	}
	publisher := f.kind.publisherFor(spawn.State)
	if publisher == nil {
		t.Fatal("fixture Publisher was not bound")
	}
	return result.Instance, spawn.State, publisher
}

func TestIssue167FixtureFakeKindControls(t *testing.T) {
	kind := newIssue167FakeKind(newIssue167EventLog())
	t.Cleanup(kind.release)

	needsGate := make(chan struct{})
	kind.setNeedsGate(needsGate)
	needsResult := make(chan bool, 1)
	go func() { needsResult <- kind.NeedsOutputBuffer() }()
	issue167Receive(t, kind.needsEntered, "direct NeedsOutputBuffer entry")
	select {
	case <-needsResult:
		t.Fatal("NeedsOutputBuffer returned while its gate was closed")
	default:
	}
	close(needsGate)
	if got := issue167Receive(t, needsResult, "direct NeedsOutputBuffer return"); got {
		t.Fatal("NeedsOutputBuffer returned true, want false")
	}
	if got := kind.needsCallCount(); got != 1 {
		t.Fatalf("NeedsOutputBuffer calls=%d, want 1", got)
	}

	spawnGate := make(chan struct{})
	kind.setSpawnGate(spawnGate)
	spawnResult := make(chan issue167SpawnResult, 1)
	go func() {
		handle, ready, err := kind.Spawn(context.Background(), SpawnParams{InstanceID: "direct-1"})
		spawnResult <- issue167SpawnResult{Handle: handle, Ready: ready, Err: err}
	}()
	firstCall := issue167Receive(t, kind.spawnEntered, "direct gated Spawn entry")
	select {
	case <-spawnResult:
		t.Fatal("Spawn returned while its gate was closed")
	default:
	}
	close(spawnGate)
	first := issue167Receive(t, spawnResult, "direct gated Spawn return")
	if firstCall.State == nil {
		t.Fatal("gated Spawn returned a nil handle state")
	}
	if first.Err != nil || first.Ready == nil || first.Handle.Unwrap() != firstCall.State || !firstCall.State.isAlive() {
		t.Fatalf("gated Spawn result handle=%p state=%p ready nil=%t alive=%t err=%v", first.Handle.Unwrap(), firstCall.State, first.Ready == nil, firstCall.State.isAlive(), first.Err)
	}
	if status, reason := kind.Status(first.Handle); status != StatusStarting || reason != "" {
		t.Fatalf("default live Status=(%s,%q), want starting/empty", status, reason)
	}
	second, _, secondErr := kind.Spawn(context.Background(), SpawnParams{InstanceID: "direct-2"})
	secondCall := issue167Receive(t, kind.spawnEntered, "direct second Spawn entry")
	if secondErr != nil || second.Unwrap() == first.Handle.Unwrap() || secondCall.State == firstCall.State {
		t.Fatalf("Spawn handles are not unique: first=%p second=%p", firstCall.State, secondCall.State)
	}

	spawnFailure := errors.New("synthetic spawn failure")
	kind.setSpawnErrorMode(spawnFailure, false, false)
	ordinary, ordinaryReady, ordinaryErr := kind.Spawn(context.Background(), SpawnParams{InstanceID: "ordinary-error"})
	ordinaryCall := issue167Receive(t, kind.spawnEntered, "ordinary Spawn error")
	if ordinaryCall.State == nil {
		t.Fatal("ordinary Spawn error returned a nil handle state")
	}
	if !errors.Is(ordinaryErr, spawnFailure) || ordinary.Unwrap() != nil || ordinaryReady == nil || ordinaryCall.State.isAlive() {
		t.Fatalf("ordinary Spawn error handle=%p ready nil=%t alive=%t err=%v", ordinary.Unwrap(), ordinaryReady == nil, ordinaryCall.State.isAlive(), ordinaryErr)
	}
	kind.setSpawnErrorMode(spawnFailure, true, true)
	partial, partialReady, partialErr := kind.Spawn(context.Background(), SpawnParams{InstanceID: "partial-error"})
	partialCall := issue167Receive(t, kind.spawnEntered, "partial Spawn error")
	if partialCall.State == nil {
		t.Fatal("partial Spawn error returned a nil handle state")
	}
	if !errors.Is(partialErr, spawnFailure) || partial.Unwrap() != partialCall.State || partialReady == nil || !partialCall.State.isAlive() {
		t.Fatalf("partial Spawn error handle=%p state=%p ready nil=%t alive=%t err=%v", partial.Unwrap(), partialCall.State, partialReady == nil, partialCall.State.isAlive(), partialErr)
	}
	if got := len(kind.allHandles()); got != 4 {
		t.Fatalf("allHandles length=%d, want 4", got)
	}
	if got := kind.liveHandleCount(); got != 3 {
		t.Fatalf("liveHandleCount=%d, want 3", got)
	}

	ctxGate := make(chan struct{})
	kind.setSpawnGate(ctxGate)
	kind.setSpawnRespectCtx(true)
	cancelledCtx, cancelSpawn := context.WithCancel(context.Background())
	ctxResult := make(chan issue167SpawnResult, 1)
	go func() {
		handle, ready, err := kind.Spawn(cancelledCtx, SpawnParams{InstanceID: "ctx-error"})
		ctxResult <- issue167SpawnResult{Handle: handle, Ready: ready, Err: err}
	}()
	ctxEntered := issue167Receive(t, kind.spawnEntered, "ctx-aware Spawn entry")
	cancelSpawn()
	close(ctxGate)
	ctxSpawn := issue167Receive(t, ctxResult, "ctx-aware Spawn return")
	ctxCall, ok := kind.spawnCall(5)
	if !ok || !errors.Is(ctxSpawn.Err, context.Canceled) || ctxSpawn.Handle.Unwrap() != nil || ctxEntered.State.isAlive() || !errors.Is(ctxCall.CtxErrAtReturn, context.Canceled) {
		t.Fatalf("ctx-aware Spawn handle=%p alive=%t err=%v returnCtxErr=%v", ctxSpawn.Handle.Unwrap(), ctxEntered.State.isAlive(), ctxSpawn.Err, ctxCall.CtxErrAtReturn)
	}
	kind.setSpawnGate(nil)
	kind.setSpawnRespectCtx(false)
	kind.setSpawnErrorMode(nil, false, false)

	kind.setSpawnRespectCtx(true)
	liveCtx, cancelLive := context.WithCancel(context.Background())
	t.Cleanup(cancelLive)
	liveHandle, _, liveErr := kind.Spawn(liveCtx, SpawnParams{InstanceID: "ctx-live"})
	liveEntered := issue167Receive(t, kind.spawnEntered, "ctx-aware live Spawn entry")
	if liveEntered.State == nil {
		t.Fatal("ctx-aware live Spawn returned a nil handle state")
	}
	if liveErr != nil || liveHandle.Unwrap() != liveEntered.State || !liveEntered.State.isAlive() {
		t.Fatalf("ctx-aware live Spawn handle=%p state=%p alive=%t err=%v", liveHandle.Unwrap(), liveEntered.State, liveEntered.State.isAlive(), liveErr)
	}
	liveMarker := kind.log.sequence()
	cancelLive()
	_, killSeen := kind.log.waitSince(liveMarker, time.Second, func(ev issue167Event) bool {
		return ev.Type == "kind_proc_killed_by_spawn_ctx" && ev.Handle == liveEntered.State
	})
	if !killSeen || liveEntered.State.isAlive() {
		t.Fatalf("ctx-driven process kill event=%t alive=%t, want true/false", killSeen, liveEntered.State.isAlive())
	}
	kind.setSpawnRespectCtx(false)

	publisher := &kindPublisher{id: "direct-publisher"}
	publisherGate := make(chan struct{})
	kind.setPublisherGate(publisherGate)
	publisherDone := make(chan struct{}, 1)
	go func() {
		kind.SetPublishers(first.Handle, publisher)
		publisherDone <- struct{}{}
	}()
	bound := issue167Receive(t, kind.publisherEntered, "direct SetPublishers entry")
	if bound.State != firstCall.State || bound.Publisher != publisher {
		t.Fatalf("SetPublishers binding state=%p publisher=%p", bound.State, bound.Publisher)
	}
	select {
	case <-publisherDone:
		t.Fatal("SetPublishers returned while its gate was closed")
	default:
	}
	close(publisherGate)
	issue167Receive(t, publisherDone, "direct SetPublishers return")
	if got := kind.publisherFor(firstCall.State); got != publisher {
		t.Fatalf("stored Publisher=%p, want %p", got, publisher)
	}

	stopFailure := errors.New("synthetic direct stop failure")
	kind.setStopErrors(stopFailure, nil)
	onStopCalls := 0
	observedGrace := 0
	kind.setOnStop(func(call issue167StopCall) {
		onStopCalls++
		observedGrace = call.Grace
	})
	stopGate := make(chan struct{})
	kind.setStopGate(stopGate)
	stopResult := make(chan error, 1)
	go func() { stopResult <- kind.Stop(first.Handle, 9) }()
	stopCall := issue167Receive(t, kind.stopEntered, "direct Kind.Stop entry")
	if stopCall.State != firstCall.State || stopCall.Grace != 9 {
		t.Fatalf("Kind.Stop state=%p grace=%d, want %p/9", stopCall.State, stopCall.Grace, firstCall.State)
	}
	select {
	case <-stopResult:
		t.Fatal("Kind.Stop returned while its gate was closed")
	default:
	}
	close(stopGate)
	if err := issue167Receive(t, stopResult, "direct Kind.Stop error return"); !errors.Is(err, stopFailure) {
		t.Fatalf("first Kind.Stop error=%v, want injected error", err)
	}
	if onStopCalls != 1 || observedGrace != 9 || !firstCall.State.isAlive() {
		t.Fatalf("failed Kind.Stop callback calls=%d grace=%d alive=%t", onStopCalls, observedGrace, firstCall.State.isAlive())
	}
	if status, _ := kind.Status(first.Handle); status != StatusStarting {
		t.Fatalf("Status after failed Kind.Stop=%s, want starting while alive", status)
	}
	if err := kind.Stop(first.Handle, 3); err != nil {
		t.Fatalf("second direct Kind.Stop: %v", err)
	}
	if onStopCalls != 2 || observedGrace != 3 || firstCall.State.isAlive() {
		t.Fatalf("successful Kind.Stop callback calls=%d grace=%d alive=%t", onStopCalls, observedGrace, firstCall.State.isAlive())
	}
	if got := kind.stopCountFor(firstCall.State); got != 2 {
		t.Fatalf("direct Kind.Stop calls=%d, want 2", got)
	}
	if status, reason := kind.Status(first.Handle); status != StatusExited || reason != "" {
		t.Fatalf("default dead Status=(%s,%q), want exited/empty", status, reason)
	}
	if status, _ := kind.Status(Handle{}); status != StatusExited {
		t.Fatalf("default nil-handle Status=%s, want exited", status)
	}
	kind.setStatus(StatusUnhealthy, "synthetic status")
	if status, reason := kind.Status(first.Handle); status != StatusUnhealthy || reason != "synthetic status" {
		t.Fatalf("override Status=(%s,%q), want unhealthy/synthetic status", status, reason)
	}
	if got := kind.statusCount(); got != 5 {
		t.Fatalf("Status calls=%d, want 5", got)
	}
	if err := kind.Cleanup("synthetic-cleanup"); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if got := kind.cleanups(); len(got) != 1 || got[0] != "synthetic-cleanup" {
		t.Fatalf("Cleanup IDs=%v", got)
	}

	f := newIssue167Fixture(t)
	startResult := issue167Receive(t, f.startAsync(context.Background()), "smoke Start return")
	if startResult.Err != nil {
		t.Fatalf("smoke Start: %v", startResult.Err)
	}
	if got := f.kind.spawnCount(); got != 1 {
		t.Fatalf("smoke Spawn calls=%d, want 1", got)
	}
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("smoke Spawn call missing")
	}
	marker := f.log.sequence()
	spawn.Ready.Close()
	if _, ok := issue167WaitCommit(f.store, startResult.Instance.ID, StatusRunning.String(), marker, 2*time.Second); !ok {
		t.Fatal("smoke running commit missing")
	}
	if err := f.mgr.Stop(startResult.Instance.ID); err != nil {
		t.Fatalf("smoke Stop: %v", err)
	}
	if got := f.kind.stopCountFor(spawn.State); got != 1 || spawn.State.isAlive() {
		t.Fatalf("smoke Kind.Stop calls=%d alive=%t, want 1/false", got, spawn.State.isAlive())
	}
	if got := issue167CommitCount(f.log, startResult.Instance.ID, StatusStopped.String()); got != 1 {
		t.Fatalf("smoke stopped commits=%d, want 1", got)
	}
}

func TestIssue167FixtureFakeStoreVersioning(t *testing.T) {
	log := newIssue167EventLog()
	st := newIssue167FakeStore(log)
	st.current.Version = 4
	if err := st.SaveWithVersion(store.State{Version: 99}, 4); err != nil {
		t.Fatalf("matching SaveWithVersion: %v", err)
	}
	if got := st.currentState().Version; got != 5 {
		t.Fatalf("version after commit=%d, want 5", got)
	}
	if err := st.SaveWithVersion(store.State{}, 4); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("stale expectedVersion error=%v, want version conflict", err)
	}
	if got := st.currentState().Version; got != 5 {
		t.Fatalf("version after conflict=%d, want 5", got)
	}
	if err := st.SaveWithVersion(store.State{}, -1); err != nil {
		t.Fatalf("unchecked SaveWithVersion: %v", err)
	}
	if got := st.currentState().Version; got != 6 {
		t.Fatalf("version after unchecked commit=%d, want 6", got)
	}
	loadErr := errors.New("synthetic load failure")
	var loadObservations []int
	st.setOnLoad(func(call int) { loadObservations = append(loadObservations, call) })
	st.setLoadErrors(nil, loadErr, loadErr)
	for i := 0; i < 2; i++ {
		if _, err := st.Load(); !errors.Is(err, loadErr) {
			t.Fatalf("queued Load error %d=%v", i+1, err)
		}
		if got := st.loadCount(); got != i+1 {
			t.Fatalf("Load count after queued error %d=%d, want %d", i+1, got, i+1)
		}
	}
	if _, err := st.Load(); err != nil {
		t.Fatalf("Load after two queued errors: %v", err)
	}
	st.setLoadErrors(loadErr)
	if _, err := st.Load(); !errors.Is(err, loadErr) {
		t.Fatalf("persistent Load error=%v", err)
	}
	st.setLoadErrors(nil)
	if _, err := st.Load(); err != nil {
		t.Fatalf("Load after recovery: %v", err)
	}
	if got := st.loadCount(); got != 5 {
		t.Fatalf("Load count=%d, want 5", got)
	}
	if len(loadObservations) != 5 {
		t.Fatalf("onLoad calls=%v, want five observations", loadObservations)
	}
	for i, call := range loadObservations {
		if call != i+1 {
			t.Fatalf("onLoad calls=%v, want [1 2 3 4 5]", loadObservations)
		}
	}

	saveFailure := errors.New("synthetic repeated save failure")
	remaining := 2
	st.setSaveFailureRule(func(_ int, _ store.State, _ int64) error {
		if remaining > 0 {
			remaining--
			return saveFailure
		}
		return nil
	})
	attemptsBefore := st.saveAttemptCount()
	commitsBefore := len(st.committedStates())
	for i := 0; i < 2; i++ {
		if err := st.SaveWithVersion(store.State{}, 6); !errors.Is(err, saveFailure) {
			t.Fatalf("injected SaveWithVersion failure %d=%v", i+1, err)
		}
		if got := st.currentState().Version; got != 6 {
			t.Fatalf("version after save failure %d=%d, want 6", i+1, got)
		}
		if got := len(st.committedStates()); got != commitsBefore {
			t.Fatalf("commits after save failure %d=%d, want %d", i+1, got, commitsBefore)
		}
		if got := st.saveAttemptCount(); got != attemptsBefore+i+1 {
			t.Fatalf("save attempts after failure %d=%d, want %d", i+1, got, attemptsBefore+i+1)
		}
	}
	if err := st.SaveWithVersion(store.State{}, 6); err != nil {
		t.Fatalf("SaveWithVersion after two injected failures: %v", err)
	}
	if got := st.currentState().Version; got != 7 {
		t.Fatalf("version after third save=%d, want 7", got)
	}
	if got := st.saveAttemptCount(); got != attemptsBefore+3 || len(st.saveAttempts()) != got {
		t.Fatalf("save attempt count=%d recorded=%d, want %d", got, len(st.saveAttempts()), attemptsBefore+3)
	}
	st.setSaveFailureRule(nil)

	terminalStore := newIssue167FakeStore(newIssue167EventLog())
	running := store.State{Instances: []store.ManagedInstance{{ID: "terminal-id", Status: StatusRunning.String()}}}
	if err := terminalStore.SaveWithVersion(running, 0); err != nil {
		t.Fatalf("seed running state: %v", err)
	}
	if err := terminalStore.SaveWithVersion(running, 1); err != nil {
		t.Fatalf("repeat running state: %v", err)
	}
	stopped := issue167CloneState(running)
	stopped.Instances[0].Status = StatusStopped.String()
	if err := terminalStore.SaveWithVersion(stopped, 2); err != nil {
		t.Fatalf("enter stopped state: %v", err)
	}
	if err := terminalStore.SaveWithVersion(stopped, 3); err != nil {
		t.Fatalf("repeat stopped state: %v", err)
	}
	if got := len(terminalStore.terminalAttemptTimes()); got != 1 {
		t.Fatalf("terminal writes after enter/repeat stopped=%d, want 1", got)
	}
	withNewTerminal := issue167CloneState(stopped)
	withNewTerminal.Instances = append(withNewTerminal.Instances, store.ManagedInstance{ID: "new-terminal", Status: StatusFailed.String()})
	if err := terminalStore.SaveWithVersion(withNewTerminal, 4); err != nil {
		t.Fatalf("add terminal state: %v", err)
	}
	if got := len(terminalStore.terminalAttemptTimes()); got != 2 {
		t.Fatalf("terminal writes after adding terminal record=%d, want 2", got)
	}
	filterCalled := false
	terminalStore.setTerminalFilter(func(incoming, current store.State) bool {
		filterCalled = len(incoming.Instances) == 2 && len(current.Instances) == 2
		return true
	})
	if err := terminalStore.SaveWithVersion(withNewTerminal, 5); err != nil {
		t.Fatalf("custom terminal filter save: %v", err)
	}
	if !filterCalled || len(terminalStore.terminalAttemptTimes()) != 3 {
		t.Fatalf("custom terminal filter called=%t attempts=%d, want true/3", filterCalled, len(terminalStore.terminalAttemptTimes()))
	}
}

func TestIssue167FixtureFakeStoreHooksAndSnapshots(t *testing.T) {
	log := newIssue167EventLog()
	st := newIssue167FakeStore(log)
	preEntered := make(chan struct{}, 1)
	preGate := make(chan struct{})
	postEntered := make(chan struct{}, 1)
	st.setPreCommit(func(_ int, _ store.State, _ int64) {
		log.emit(issue167Event{Type: "store_pre"})
		preEntered <- struct{}{}
		st.waitForTestGate(preGate)
	})
	st.setPostCommit(func(_ int, _ store.State) {
		log.emit(issue167Event{Type: "store_post"})
		postEntered <- struct{}{}
	})
	input := store.State{
		Instances: []store.ManagedInstance{{
			ID: "synthetic-id", Status: StatusRunning.String(), Env: map[string]string{"KEY": "before"},
			Extra: map[string]string{"LEGACY": "before"}, KindBlob: json.RawMessage(`{"before":true}`),
		}},
		TabOrder: map[string][]string{"wt-1": {"synthetic-id"}},
	}
	saveResult := make(chan error, 1)
	go func() { saveResult <- st.SaveWithVersion(input, 0) }()
	issue167Receive(t, preEntered, "pre-commit hook")
	select {
	case err := <-saveResult:
		t.Fatalf("SaveWithVersion returned while pre-commit gate was closed: %v", err)
	default:
	}
	close(preGate)
	if err := issue167Receive(t, saveResult, "SaveWithVersion return"); err != nil {
		t.Fatalf("SaveWithVersion: %v", err)
	}
	issue167Receive(t, postEntered, "post-commit hook")
	input.Instances[0].Env["KEY"] = "after"
	input.Instances[0].Extra["LEGACY"] = "after"
	input.Instances[0].KindBlob[2] = 'X'
	input.TabOrder["wt-1"][0] = "changed"
	got := st.currentState()
	if got.Instances[0].Env["KEY"] != "before" || got.Instances[0].Extra["LEGACY"] != "before" {
		t.Fatalf("committed maps were aliased: %+v", got.Instances[0])
	}
	if string(got.Instances[0].KindBlob) != `{"before":true}` || got.TabOrder["wt-1"][0] != "synthetic-id" {
		t.Fatalf("committed slices were aliased: blob=%s order=%v", got.Instances[0].KindBlob, got.TabOrder)
	}
	pre, preOK := log.first(func(ev issue167Event) bool { return ev.Type == "store_pre" })
	commit, commitOK := log.first(func(ev issue167Event) bool { return ev.Type == "store_commit" })
	post, postOK := log.first(func(ev issue167Event) bool { return ev.Type == "store_post" })
	if !preOK || !commitOK || !postOK || !(pre.Seq < commit.Seq && commit.Seq < post.Seq) {
		t.Fatalf("hook event order pre=%d commit=%d post=%d", pre.Seq, commit.Seq, post.Seq)
	}
}

func (s *issue167FakeStore) waitForTestGate(gate chan struct{}) {
	select {
	case <-gate:
	case <-s.releaseCh:
	}
}

func TestIssue167FixtureReadyTimeoutSeam(t *testing.T) {
	f := newIssue167Fixture(t)
	if got := f.mgr.readyTimeoutDuration(); got != 60*time.Second {
		t.Fatalf("default ready timeout=%s, want 60s", got)
	}
	f.mgr.readyTimeoutOverride = time.Second
	timerCh := make(chan time.Time, 1)
	called := make(chan time.Duration, 1)
	f.mgr.readyTimerAfter = func(timeout time.Duration) <-chan time.Time {
		called <- timeout
		return timerCh
	}
	gotCh := f.mgr.readyTimeoutChan()
	if got := issue167Receive(t, called, "ready timer factory"); got != time.Second {
		t.Fatalf("ready timer timeout=%s, want 1s", got)
	}
	select {
	case <-gotCh:
		t.Fatal("controlled ready timer fired before test trigger")
	default:
	}
	now := time.Now()
	timerCh <- now
	if got := issue167Receive(t, gotCh, "controlled ready timer event"); !got.Equal(now) {
		t.Fatalf("ready timer value=%v, want %v", got, now)
	}
}

func TestIssue167FixtureCleanupReleasesBlockedCalls(t *testing.T) {
	spawnFixture := newIssue167Fixture(t)
	spawnFixture.kind.setSpawnGate(make(chan struct{}))
	startResult := spawnFixture.startAsync(context.Background())
	spawn := issue167Receive(t, spawnFixture.kind.spawnEntered, "blocked Spawn entry")
	spawnFixture.release()
	result := issue167Receive(t, startResult, "Start return after fixture release")
	if result.Err != nil {
		t.Fatalf("Start after fixture release: %v", result.Err)
	}
	marker := spawnFixture.log.sequence()
	spawn.Ready.Close()
	if _, ok := issue167WaitCommit(spawnFixture.store, result.Instance.ID, StatusRunning.String(), marker, 2*time.Second); !ok {
		t.Fatal("running commit missing after fixture release")
	}

	storeFixture := newIssue167Fixture(t)
	preEntered := make(chan struct{}, 1)
	storeFixture.store.setPreCommit(func(_ int, _ store.State, _ int64) {
		preEntered <- struct{}{}
		storeFixture.store.waitForTestGate(make(chan struct{}))
	})
	saveResult := make(chan error, 1)
	go func() { saveResult <- storeFixture.store.SaveWithVersion(store.State{}, 0) }()
	issue167Receive(t, preEntered, "blocked pre-commit hook")
	storeFixture.release()
	if err := issue167Receive(t, saveResult, "SaveWithVersion after fixture release"); err != nil {
		t.Fatalf("SaveWithVersion after fixture release: %v", err)
	}

	stopFixture := newIssue167Fixture(t)
	inst, _, _ := issue167StartRunning(t, stopFixture)
	stopFixture.kind.setStopGate(make(chan struct{}))
	stopResult := make(chan error, 1)
	go func() { stopResult <- stopFixture.mgr.Stop(inst.ID) }()
	issue167Receive(t, stopFixture.kind.stopEntered, "blocked Kind.Stop entry")
	stopFixture.release()
	if err := issue167Receive(t, stopResult, "Kind.Stop return after fixture release"); err != nil {
		t.Fatalf("Stop after fixture release: %v", err)
	}
	spawnFixture.release()
	storeFixture.release()
	stopFixture.release()
}
