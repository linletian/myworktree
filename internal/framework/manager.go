package framework

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"myworktree/internal/store"
	"myworktree/internal/tag"
)

// MainWorktreeID is the sentinel ID for the primary worktree (the
// git repo itself, not a `git worktree add`-created sibling). Kept
// in the framework package because every kind needs to interpret it
// to resolve the absolute worktree path.
const MainWorktreeID = "__main__"

// ErrInstanceNotFound is returned by Get / Stop / Tail / etc. when the supplied id does not match any instance.
var ErrInstanceNotFound = errors.New("unknown instance id")

// InstanceStore is the subset of store.FileStore the Manager needs.
// Defined here so tests can supply a fake store that injects errors.
type InstanceStore interface {
	Load() (store.State, error)
	SaveWithVersion(st store.State, expectedVersion int64) error
}

// Manager is the single instance-lifecycle coordinator. One per
// server. Spawns new instances by delegating to the registered kind,
// watches them via a single goroutine per instance that owns the
// kind's Handle and the ReadySignal.
//
// Lock order (if a function must hold more than one of mu / connsMu /
// stateMu at once, acquire them in this order to avoid deadlock):
//
//	mu → connsMu → stateMu
//
// Single-lock acquisitions may take any of the three; the order only
// matters when nesting (e.g. Manager.Delete at methods.go:55-60).
type Manager struct {
	Registry *Registry

	Store InstanceStore
	// Logger is the structured logger kinds and the proxy use for
	// diagnostic output. NewManager defaults this to io.Discard; operators
	// must wire a real logger here to see per-request proxy lines and
	// per-instance state-transition logs.
	Logger  *log.Logger
	Root    string // git repo root for MainWorktreeID resolution
	DataDir string

	// AuthToken is the opencode UPSTREAM credential only (the resolved
	// --opencode-auth value or its independent in-memory default). It is
	// handed to SpawnParams so opencode-web can set
	// OPENCODE_SERVER_PASSWORD and its Go-side Basic Auth. It is NOT the
	// myworktree client master token and must never be used as a
	// main/dsh/Portal gateway credential. Empty means no upstream
	// credential is injected; kinds that require one will surface that.
	AuthToken string

	// Tags resolves tag.Env / tag.preStart / tag.Command / tag.Cwd at
	// Start time (restored tag semantics shared by every kind). The
	// zero value disables tag resolution: Start with a TagID then
	// errors instead of silently ignoring the tag.
	Tags tag.Manager

	// LogBufferBytes is the per-instance ring buffer cap from config. 0 means use adaptive sizing.
	LogBufferBytes int64

	memSampler MemSampler

	stateMu sync.Mutex
	mu      sync.Mutex
	running map[string]*runningInstance // id -> live instance state
	// generations maps instance id to the current lifecycleGeneration.
	// It is retained after terminal states so late callbacks from an
	// old generation can be rejected; Delete removes the entry.
	// Guarded by mu, which is held only for claim/generation checks
	// and registry changes — never across cancel, signals, Kind calls,
	// Spawn, HTTP, process waits or wg.Wait (PLAN §1.3).
	generations   map[string]uint64
	genCounter    atomic.Uint64
	totalBufBytes atomic.Int64

	// buffers holds the per-instance ring buffer pointers used by kinds that capture output (PTY).
	buffers map[string]*atomic.Pointer[RingBuffer]

	// subscribers holds the active output-subscriber channels per instance.
	subscribers map[string]map[chan string]struct{}

	// conns tracks the active transport per instance ("ws" / "sse" / "").
	conns   map[string]string
	connsMu sync.Mutex

	// stopGraceSeconds is the grace period before SIGKILL during Stop. Defaults to 5s.
	stopGraceSeconds int

	// readyTimeoutOverride and readyTimerAfter are unexported test seams for
	// deterministic ready-timeout tests. Production leaves both zero/nil, so
	// the ready timeout stays 60s and the timer comes from time.After.
	readyTimeoutOverride time.Duration
	readyTimerAfter      func(time.Duration) <-chan time.Time

	// httpHandler is the server-supplied mux onto which kinds register HTTP routes via RegisterHTTP. nil disables HTTP routing.
	httpHandler *http.ServeMux
}

type runningInstance struct {
	handle     Handle
	ready      *ReadySignal
	cancel     context.CancelFunc
	wg         *sync.WaitGroup
	generation uint64
	// done is closed exactly once when a terminal fact is arbitrated
	// for this generation; runLifecycle selects on it so a terminal
	// fact ends the ready wait / watcher without waiting for the
	// ready timeout.
	done     chan struct{}
	doneOnce sync.Once
}

func (ri *runningInstance) closeDone() {
	if ri == nil || ri.done == nil {
		return
	}
	ri.doneOnce.Do(func() { close(ri.done) })
}

// NewManager constructs a Manager. Registry defaults to framework.Default if nil.
func NewManager(reg *Registry, s InstanceStore, logger *log.Logger) *Manager {
	if reg == nil {
		reg = Default
	}
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &Manager{
		Registry:         reg,
		Store:            s,
		Logger:           logger,
		stopGraceSeconds: 5,
	}
}

// SetMemorySampler overrides the production gopsutil sampler. Tests use this.
func (m *Manager) SetMemorySampler(s MemSampler) {
	m.memSampler = s
}

// SetHTTPHandler wires the kind-registration target. Production code passes the server's main mux here.
func (m *Manager) SetHTTPHandler(mux *http.ServeMux) {
	m.httpHandler = mux
}

// StartParams is the user-facing input to Manager.Start. It mirrors the pre-refactor instance.StartInput.
type StartParams struct {
	WorktreeID string
	Root       string // optional override (used for MainWorktreeID)
	TagID      string
	Command    string // ad-hoc initial command (ignored when TagID is set)
	Name       string
	Kind       string // "pty", "opencode-web", ...; must be registered
	ExtraEnv   map[string]string
}

// Start launches a new instance.
func (m *Manager) Start(ctx context.Context, in StartParams) (store.ManagedInstance, error) {
	if strings.TrimSpace(in.WorktreeID) == "" {
		return store.ManagedInstance{}, errors.New("worktree_id is required")
	}
	kindName := strings.TrimSpace(in.Kind)
	if kindName == "" {
		kindName = "pty"
	}

	k, err := m.Registry.Get(kindName)
	if err != nil {
		return store.ManagedInstance{}, fmt.Errorf("kind %q not registered", kindName)
	}

	// Restored tag semantics (pre-kind-refactor parity): a TagID loads
	// the tag and resolves its command / cwd / preStart / env; an empty
	// TagID with a Command is an ad-hoc start; both empty is an idle
	// shell. Tag command-required enforcement is left to the kind (PTY
	// requires one; the web-UI kinds deliberately ignore it).
	tagID := strings.TrimSpace(in.TagID)
	if tagID == "adhoc" || tagID == "idle" {
		// Pre-refactor sentinel values persisted on the record and passed
		// back by Restart; treat them as "no tag".
		tagID = ""
	}
	var (
		command        string
		cwdRel         string
		preStart       string
		extraEnv       map[string]string
		effectiveTagID = tagID
	)
	if tagID != "" {
		if m.Tags.GlobalPath == "" && m.Tags.ProjectPath == "" {
			return store.ManagedInstance{}, errors.New("tag support is not configured")
		}
		tags, err := m.Tags.LoadMerged()
		if err != nil {
			return store.ManagedInstance{}, err
		}
		t, ok := tags[tagID]
		if !ok {
			return store.ManagedInstance{}, fmt.Errorf("unknown tag id: %s", tagID)
		}
		command = t.Command
		cwdRel = t.Cwd
		preStart = t.PreStart
		extraEnv = t.Env
	} else {
		effectiveTagID = "adhoc"
		command = strings.TrimSpace(in.Command)
		if command == "" {
			effectiveTagID = "idle"
		}
	}

	wtPath, wtName, err := m.resolveWorktree(in)
	if err != nil {
		return store.ManagedInstance{}, err
	}
	if strings.TrimSpace(cwdRel) != "" && cwdRel != "." {
		wtPath = filepath.Join(wtPath, cwdRel)
	}

	capBytes, err := ResolveCap(m.LogBufferBytes, m.sampler(), m.totalBufBytes.Load())
	if err != nil {
		return store.ManagedInstance{}, err
	}

	id, err := newID()
	if err != nil {
		return store.ManagedInstance{}, err
	}

	instName := strings.TrimSpace(in.Name)
	if instName == "" {
		instName = effectiveTagID
	}
	if len(extraEnv) == 0 {
		extraEnv = nil
	}

	now := time.Now().UTC().Format(time.RFC3339)
	inst := store.ManagedInstance{
		ID:           id,
		WorktreeID:   in.WorktreeID,
		WorktreeName: wtName,
		TagID:        effectiveTagID,
		Name:         instName,
		Command:      command,
		Cwd:          wtPath,
		Env:          extraEnv,
		Kind:         kindName,
		Status:       StatusStarting.String(),
		CreatedAt:    now,
	}
	if err := m.persistNewInstance(inst); err != nil {
		return store.ManagedInstance{}, err
	}
	// Allocate the lifecycle generation before Spawn so every later
	// write for this start (publisher, ready, wait, timeout) is bound
	// to {id, generation} and stale generations can be rejected.
	generation := m.newGeneration(id)

	// Pre-allocate the per-instance ring buffer so kinds that capture
	// output (PTY) write into the SAME buffer the framework tracks.
	// AllocateBuffer already adds capBytes to totalBufBytes; the
	// explicit m.totalBufBytes.Add below was the old (pre-AllocateBuffer)
	// bookkeeping and would double-count if left in place.
	// Web-UI kinds (opencode-web / dsh-web) never capture
	// output: skip the 16–256 MB pre-allocation for them (BufferConsumer).
	var buf *RingBuffer
	if bc, ok := k.(BufferConsumer); ok && !bc.NeedsOutputBuffer() {
		buf = nil
	} else {
		buf = m.AllocateBuffer(id, capBytes)
	}

	params := SpawnParams{
		WorktreeID:   in.WorktreeID,
		WorktreePath: wtPath,
		WorktreeName: wtName,
		TagID:        tagID,
		Name:         instName,
		AuthToken:    m.AuthToken,
		ExtraEnv:     extraEnv,
		Command:      command,
		PreStart:     preStart,
		InstanceID:   id,
		Buffer:       buf,
	}

	handle, ready, err := k.Spawn(ctx, params)
	if err != nil {
		m.dropBuffer(id)
		_ = m.markFailedGen(id, generation, err)
		return store.ManagedInstance{}, err
	}

	// Kind-specific publisher wiring.
	if binder, ok := k.(PublisherBinder); ok {
		binder.SetPublishers(handle, &kindPublisher{m: m, id: id, generation: generation})
	}

	// Per-instance HTTP routing is opt-in. For opencode-web the proxy is registered globally in app.go.
	if prefix := k.HTTPHint(id); prefix != "" && m.httpHandler != nil {
		kindsMux := http.NewServeMux()
		k.RegisterHTTP(kindsMux, id, handle)
		m.httpHandler.Handle(prefix, http.StripPrefix(prefix, kindsMux))
	}

	runCtx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	wg.Add(1)

	ri := &runningInstance{handle: handle, ready: ready, cancel: cancel, wg: wg, generation: generation, done: make(chan struct{})}

	m.mu.Lock()
	if m.running == nil {
		m.running = map[string]*runningInstance{}
	}
	m.running[id] = ri
	m.mu.Unlock()

	// A terminal fact may already have been arbitrated through the
	// publisher before registration (closeDoneFor found no handle).
	// Re-check the persisted status now and pre-close done so the
	// watcher ends without waiting for ready/timeout.
	m.recheckTerminalDone(id, ri)

	go m.runLifecycle(runCtx, inst, ri)

	return inst, nil
}

// recheckTerminalDone closes ri.done when the persisted record for id
// is already terminal for ri's generation.
func (m *Manager) recheckTerminalDone(id string, ri *runningInstance) {
	inst, err := m.Get(id)
	if err != nil {
		return
	}
	if st, perr := ParseStatus(inst.Status); perr == nil && IsTerminal(st) {
		ri.closeDone()
	}
}

// runLifecycle waits for ReadySignal then polls the kind for terminal status.
func (m *Manager) runLifecycle(ctx context.Context, inst store.ManagedInstance, ri *runningInstance) {
	defer ri.wg.Done()
	// Funnel buffer cleanup through dropBuffer (the same path used by
	// Stop / Delete / Restart per docs/ARCHITECTURE.md §"Buffer
	// lifecycle"): Swap(nil) the ring buffer pointer, decrement
	// totalBufBytes via rb.CapBytes(), and delete the map entry.
	// Previously this deferred only m.totalBufBytes.Add(-capBytes),
	// which left m.buffers[id] holding a stale *RingBuffer for every
	// instance that exited via lifecycle (Stop / ready-timeout / kind
	// reported terminal status). Per-instance PTY buffers are ~4 MiB;
	// long-running daemons accumulated dead buffers proportional to
	// total stop/start cycles.
	defer m.dropBuffer(inst.ID)

	readyCommitted := false
	select {
	case <-ri.ready.Channel():
		if err := m.setStatusGen(inst.ID, ri.generation, StatusRunning, ""); err != nil {
			// Save failures are observable and must not be swallowed:
			// keep the non-running baseline so the poll retries.
			m.logf("lifecycle: ready running write failed id=%s: %v", inst.ID, err)
		} else {
			readyCommitted = true
		}
	case <-ctx.Done():
		return
	case <-ri.done:
		return
	case <-m.readyTimeoutChan():
		// TODO(kinds): surface per-kind timeouts via ReadySignal context or
		// a SpawnParams knob. PTY is ready in <1s, opencode-web in 1-3s; a
		// slow CI box can need 30s+ for opencode-web to compile its plugin
		// chain. The 60s value is empirically safe but is a ceiling, not a
		// target.
		// T10 owns failure teardown: this still arbitrates through the
		// single entry, but does not yet enter stopping+failure_teardown.
		// Use the generation captured when this watcher started, not
		// whatever generation is current when the timer fires.
		_ = m.markFailedGen(inst.ID, ri.generation, errors.New("instance did not become ready within 60s"))
		m.mu.Lock()
		if cur, ok := m.running[inst.ID]; ok && cur == ri {
			delete(m.running, inst.ID)
		}
		m.mu.Unlock()
		return
	}

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	// lastKindStatus is the last kind status successfully persisted.
	// The loop starts from StatusStarting (or StatusRunning only if
	// the ready write committed) and advances it only on a successful
	// write, so a failed save is retried on the next poll instead of
	// being silently dropped.
	lastKindStatus := StatusStarting
	if readyCommitted {
		lastKindStatus = StatusRunning
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-ri.done:
			return
		case <-ticker.C:
			k, kerr := m.Registry.Get(inst.Kind)
			if kerr != nil {
				continue
			}
			st, errStr := k.Status(ri.handle)
			switch st {
			case StatusStopped, StatusFailed, StatusExited:
				// Terminal facts go through the arbitrator, which
				// resolves them by persisted termination_intent when
				// stopping. Only a committed terminal write reclaims
				// the handle; a rejected late write leaves the
				// current generation untouched.
				if err := m.setStatusGen(inst.ID, ri.generation, st, errStr); err == nil {
					m.removeRunning(inst.ID, ri)
					return
				} else {
					m.logf("lifecycle: terminal poll write failed id=%s status=%s: %v", inst.ID, st, err)
				}
			case StatusUnhealthy:
				// Degraded, not terminal: keep ri (and therefore Stop)
				// intact — the same reason the kinds report Unhealthy
				// instead of Failed (issue #136). Only the record moves,
				// so the store / API / UI can show the degradation and
				// the reason behind it (issue #159: the poll previously
				// handled terminal states only and the row kept reading
				// "running" forever).
				if lastKindStatus != StatusUnhealthy {
					if err := m.setStatusGen(inst.ID, ri.generation, StatusUnhealthy, errStr); err != nil {
						m.logf("lifecycle: unhealthy poll write failed id=%s: %v", inst.ID, err)
					} else {
						lastKindStatus = StatusUnhealthy
					}
				}
			case StatusRunning:
				// A healed probe must clear the degraded row exactly once;
				// without this the record would wedge at "unhealthy".
				if lastKindStatus != StatusRunning {
					if err := m.setStatusGen(inst.ID, ri.generation, StatusRunning, errStr); err != nil {
						m.logf("lifecycle: running poll write failed id=%s: %v", inst.ID, err)
					} else {
						lastKindStatus = StatusRunning
					}
				}
			default:
				// StatusStarting / unknown: no write. The record is already
				// past "starting" and the framework advances forward only
				// through its explicit transition helpers (status.go).
			}
		}
	}
}

// Stop terminates the instance. The claim and the stopping+intent
// persist happen under short locks; Kind.Stop, cancel and the
// lifecycle join run outside any lock so Publisher callbacks from
// inside Kind.Stop can re-enter the arbitrator without deadlock.
// A stopping persist failure returns to the caller without sending
// any signal. The final stopped/failed outcome is arbitrated by the
// persisted intent; a terminal write already committed by a callback
// is not duplicated.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	// Pick the intent from the persisted status (starting → cancel,
	// anything else → user stop) without holding any lock.
	intent := TerminationIntentUserStop
	if inst, err := m.Get(id); err == nil && inst.Status == StatusStarting.String() {
		intent = TerminationIntentStartCancel
	}
	if err := m.enterStopping(id, ri.generation, intent); err != nil {
		if errors.Is(err, ErrLifecycleAlreadyTerminal) || errors.Is(err, ErrStaleLifecycleGeneration) {
			return nil
		}
		return err
	}
	k, err := m.Registry.Get(ri.handle.KindName)
	if err == nil {
		if err := k.Stop(ri.handle, m.stopGraceSeconds); err != nil {
			m.logf("Stop(%s): kind returned error: %v", id, err)
		}
	}
	ri.cancel()
	ri.wg.Wait()
	// Finalize only if a callback has not already arbitrated a
	// terminal state; finalizeTerminal is idempotent.
	if err := m.finalizeTerminal(id, ri.generation, StatusStopped, ""); err != nil && !errors.Is(err, ErrStaleLifecycleGeneration) {
		return err
	}
	m.removeRunning(id, ri)
	return nil
}

// Get returns a copy of the instance record from the store.
func (m *Manager) Get(id string) (store.ManagedInstance, error) {
	st, err := m.Store.Load()
	if err != nil {
		return store.ManagedInstance{}, err
	}
	for _, it := range st.Instances {
		if it.ID == id {
			return it, nil
		}
	}
	return store.ManagedInstance{}, fmt.Errorf("%w: %s", ErrInstanceNotFound, id)
}

// List returns all instances from the store.
func (m *Manager) List() ([]store.ManagedInstance, error) {
	st, err := m.Store.Load()
	if err != nil {
		return nil, err
	}
	return st.Instances, nil
}

// TerminalPreamble returns the synthetic terminal-mode preamble a
// cursorless (tail) client should receive before the replay bytes. It is
// empty for kinds that do not implement TerminalPreambleProvider, for
// non-running instances, and when the kind has no state to restore.
func (m *Manager) TerminalPreamble(id string) string {
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return ""
	}
	k, err := m.Registry.Get(ri.handle.KindName)
	if err != nil {
		return ""
	}
	p, ok := k.(TerminalPreambleProvider)
	if !ok {
		return ""
	}
	return p.TerminalPreamble(ri.handle)
}

// Tail returns up to n bytes of the newest captured log and the
// current end offset (usable as a follow-up ReadSince cursor).
func (m *Manager) Tail(id string, n int64) (string, int64, error) {
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return "", 0, nil
	}
	if n <= 0 {
		n = 4096
	}
	k, err := m.Registry.Get(ri.handle.KindName)
	if err != nil {
		return "", 0, err
	}
	body, off, err := k.ReadLogs(ri.handle, -1, n)
	if off < 0 {
		// Kinds without log capture echo the -1 sentinel back.
		off = 0
	}
	if int64(len(body)) > off {
		// Defense in depth: a kind that under-reports its tail cursor
		// would make the follow-up ReadSince(off) re-deliver these
		// bytes. In a zero-based offset space len(body) is the lower
		// bound on the end offset. Clamp rather than fail the read.
		off = int64(len(body))
	}
	return body, off, err
}

// EndOffset returns the current end offset (head) of an instance's
// captured log WITHOUT copying any buffered bytes, for callers that need
// the cursor only (issue #86).
//
// It is `Tail(id, 0)` in every respect that matters: the same running-map
// lookup, the same kind delegation with a negative `since` (tail semantics),
// and the same clamps — a kind without log capture echoes the -1 sentinel
// and gets 0 here exactly as in Tail, and a non-running instance reports
// (0, nil) exactly as Tail returns ("", 0, nil). The difference is the
// zero-length read: RingBuffer.Tail short-circuits n <= 0 to ("", head),
// so a caller that already holds the tail on screen — the "follow from the
// live end" mode of the log stream and of the TTY WS handshake — does not
// pay for a 64KB copy it is about to throw away.
//
// It relies on the Kind.ReadLogs tail contract that the cursor accompanies
// a tail read even when the body is empty (see kind.go); no shipped kind
// breaks it, and the log-stream / handshake callers treat a bogus 0 as
// "nothing buffered", which costs a replay, never a lost byte.
func (m *Manager) EndOffset(id string) (int64, error) {
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return 0, nil
	}
	k, err := m.Registry.Get(ri.handle.KindName)
	if err != nil {
		return 0, err
	}
	_, off, err := k.ReadLogs(ri.handle, -1, 0)
	if off < 0 {
		// Kinds without log capture echo the -1 sentinel back (Tail
		// applies the same clamp).
		off = 0
	}
	return off, err
}

// ReadSince returns log content starting at byte offset since. A
// negative since is clamped to 0; tail reads go through Tail.
func (m *Manager) ReadSince(id string, since int64, maxBytes int64) (string, int64, error) {
	if since < 0 {
		since = 0
	}
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return "", since, nil
	}
	k, err := m.Registry.Get(ri.handle.KindName)
	if err != nil {
		return "", since, err
	}
	return k.ReadLogs(ri.handle, since, maxBytes)
}

// Resize forwards a terminal size update to the kind.
func (m *Manager) Resize(id string, cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return errors.New("invalid terminal size")
	}
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("instance not running: %s", id)
	}
	k, kerr := m.Registry.Get(ri.handle.KindName)
	if kerr != nil {
		return kerr
	}
	type resizer interface {
		Resize(handle Handle, cols, rows int) error
	}
	if r, ok := k.(resizer); ok {
		return r.Resize(ri.handle, cols, rows)
	}
	return errors.New("kind does not support resize")
}

// SendInput forwards a user input string to the kind.
func (m *Manager) SendInput(id string, input string) error {
	m.mu.Lock()
	ri, ok := m.running[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("instance input unavailable: %s", id)
	}
	k, kerr := m.Registry.Get(ri.handle.KindName)
	if kerr != nil {
		return kerr
	}
	type inputter interface {
		SendInput(handle Handle, input string) error
	}
	if s, ok := k.(inputter); ok {
		return s.SendInput(ri.handle, input)
	}
	return errors.New("kind does not support input")
}

// UpdateKindBlob persists a kind's blob for the given instance.
func (m *Manager) UpdateKindBlob(id string, blob json.RawMessage) error {
	return m.updateKindBlobGen(id, m.currentGeneration(id), blob)
}

func (m *Manager) updateKindBlobGen(id string, generation uint64, blob json.RawMessage) error {
	return m.arbitrateAux(id, generation, func(inst *store.ManagedInstance) error {
		inst.KindBlob = blob
		return nil
	})
}

// MarkRunning transitions an instance from StatusStarting to StatusRunning
// for the current generation only.
func (m *Manager) MarkRunning(id string) error {
	return m.markRunningGen(id, m.currentGeneration(id))
}

func (m *Manager) markRunningGen(id string, generation uint64) error {
	return m.arbitrateStatus(id, generation, StatusRunning, "")
}

// MarkFailed transitions an instance to StatusFailed. While stopping,
// the persisted intent arbitrates the final status instead.
func (m *Manager) MarkFailed(id string, reason string) error {
	return m.markFailedGen(id, m.currentGeneration(id), errors.New(reason))
}

func (m *Manager) markFailedGen(id string, generation uint64, reason error) error {
	if reason == nil {
		reason = errors.New("unknown failure")
	}
	return m.arbitrateStatus(id, generation, StatusFailed, reason.Error())
}

// MarkExited transitions an instance to StatusExited with the given exit
// code. While stopping, the persisted intent arbitrates the final
// stopped/failed status instead of exposing exited.
func (m *Manager) MarkExited(id string, exitCode int) error {
	return m.markExitedGen(id, m.currentGeneration(id), exitCode)
}

func (m *Manager) markExitedGen(id string, generation uint64, exitCode int) error {
	return m.arbitrateExit(id, generation, exitCode)
}

// SetInstancePID persists the spawned process id for an instance.
// Kinds call this once after Spawn (via the Publisher) so resource
// stats can sample the right process.
func (m *Manager) SetInstancePID(id string, pid int) error {
	return m.setInstancePIDGen(id, m.currentGeneration(id), pid)
}

func (m *Manager) setInstancePIDGen(id string, generation uint64, pid int) error {
	return m.arbitrateAux(id, generation, func(inst *store.ManagedInstance) error {
		inst.PID = pid
		return nil
	})
}

// registerReattached wires a re-attached handle (see RestartSurvivor)
// into the in-memory running map and starts the lifecycle watcher,
// mirroring the tail of Start.
func (m *Manager) registerReattached(inst store.ManagedInstance, handle Handle, ready *ReadySignal) {
	runCtx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	wg.Add(1)
	ri := &runningInstance{handle: handle, ready: ready, cancel: cancel, wg: wg, generation: m.newGeneration(inst.ID), done: make(chan struct{})}

	m.mu.Lock()
	if m.running == nil {
		m.running = map[string]*runningInstance{}
	}
	m.running[inst.ID] = ri
	m.mu.Unlock()

	m.recheckTerminalDone(inst.ID, ri)

	go m.runLifecycle(runCtx, inst, ri)
}

// KindFromInstance returns the kind registered for the given instance.
func (m *Manager) KindFromInstance(inst store.ManagedInstance) (Kind, error) {
	if inst.Kind == "" {
		inst.Kind = "pty"
	}
	return m.Registry.Get(inst.Kind)
}

// kindPublisher is the per-instance Publisher handed to kinds via PublisherBinder.
// It is bound to {id, generation}; every write is generation-checked
// by the arbitrator, so a stale publisher cannot touch a newer start.
type kindPublisher struct {
	m          *Manager
	id         string
	generation uint64
}

func (p *kindPublisher) InstanceID() string { return p.id }
func (p *kindPublisher) MarkRunning() error {
	return p.m.markRunningGen(p.id, p.generation)
}
func (p *kindPublisher) MarkFailed(r string) error {
	return p.m.markFailedGen(p.id, p.generation, errors.New(r))
}
func (p *kindPublisher) MarkExited(c int) error { return p.m.markExitedGen(p.id, p.generation, c) }
func (p *kindPublisher) SetPID(pid int) error {
	return p.m.setInstancePIDGen(p.id, p.generation, pid)
}
func (p *kindPublisher) UpdateKindBlob(b json.RawMessage) error {
	return p.m.updateKindBlobGen(p.id, p.generation, b)
}

// --- internal helpers ---

func (m *Manager) sampler() MemSampler {
	if m.memSampler != nil {
		return m.memSampler
	}
	return DefaultSampler()
}

func (m *Manager) readyTimeoutDuration() time.Duration {
	if m.readyTimeoutOverride > 0 {
		return m.readyTimeoutOverride
	}
	return 60 * time.Second
}

func (m *Manager) readyTimeoutChan() <-chan time.Time {
	if m.readyTimerAfter != nil {
		return m.readyTimerAfter(m.readyTimeoutDuration())
	}
	return time.After(m.readyTimeoutDuration())
}

func (m *Manager) logf(format string, args ...interface{}) {
	if m.Logger != nil {
		m.Logger.Printf(format, args...)
	}
}

func (m *Manager) resolveWorktree(in StartParams) (path, name string, err error) {
	if in.Root != "" {
		return in.Root, filepath.Base(in.Root), nil
	}
	st, err := m.Store.Load()
	if err != nil {
		return "", "", err
	}
	for _, wt := range st.Worktrees {
		if wt.ID == in.WorktreeID {
			return wt.Path, wt.Name, nil
		}
	}
	return "", "", fmt.Errorf("unknown worktree id: %s", in.WorktreeID)
}

func (m *Manager) persistNewInstance(inst store.ManagedInstance) error {
	// Retry on version conflict: the runLifecycle watcher of a previous
	// Start can flip that instance to "running" concurrently, so a rapid
	// batch of Starts must not lose the append to a stale version.
	const maxRetries = 3
	var lastErr error
	for attempt := 0; attempt < maxRetries; attempt++ {
		st, err := m.Store.Load()
		if err != nil {
			return err
		}
		st.Instances = append(st.Instances, inst)
		if st.TabOrder == nil {
			st.TabOrder = map[string][]string{}
		}
		st.TabOrder[inst.WorktreeID] = append(st.TabOrder[inst.WorktreeID], inst.ID)
		if err := m.Store.SaveWithVersion(st, st.Version); err != nil {
			if errors.Is(err, store.ErrVersionConflict) {
				lastErr = err
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
	return fmt.Errorf("persist instance: %w (after %d retries)", lastErr, maxRetries)
}

// --- lifecycle arbitration (PLAN §1.2 / §1.3) ---

var (
	// ErrStaleLifecycleGeneration: the write's generation is not the
	// current one for the id. Late callbacks are logged as a
	// non-sensitive diagnostic and never change state.
	ErrStaleLifecycleGeneration = errors.New("stale lifecycle generation")
	// ErrInvalidLifecycleTransition: the persisted source status does
	// not allow the requested transition.
	ErrInvalidLifecycleTransition = errors.New("invalid lifecycle transition")
	// ErrLifecycleAlreadyTerminal: the instance is already terminal;
	// the write is an idempotent no-op.
	ErrLifecycleAlreadyTerminal = errors.New("instance already in terminal state")
)

// newGeneration allocates and registers the next lifecycleGeneration
// for id under a short lock only.
func (m *Manager) newGeneration(id string) uint64 {
	gen := m.genCounter.Add(1)
	m.mu.Lock()
	if m.generations == nil {
		m.generations = map[string]uint64{}
	}
	m.generations[id] = gen
	m.mu.Unlock()
	return gen
}

// currentGeneration returns the registered generation for id (0 when
// none was allocated, e.g. direct Manager calls in tests).
func (m *Manager) currentGeneration(id string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.generations[id]
}

// generationMatches reports whether gen is still current for id. The
// lock is held only for the check, never across external calls.
func (m *Manager) generationMatches(id string, gen uint64) bool {
	if gen == 0 {
		return true // unallocated legacy callers; status checks still apply
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.generations[id]
	return ok && cur == gen
}

// removeRunning deletes ri only if it is still the registered handle.
func (m *Manager) removeRunning(id string, ri *runningInstance) {
	m.mu.Lock()
	if cur, ok := m.running[id]; ok && cur == ri {
		delete(m.running, id)
	}
	m.mu.Unlock()
}

// closeDoneFor closes the done channel of the current handle for id
// when gen is current, ending its ready wait / watcher.
func (m *Manager) closeDoneFor(id string, gen uint64) {
	m.mu.Lock()
	ri, ok := m.running[id]
	cur, hasGen := m.generations[id]
	m.mu.Unlock()
	if ok && ri != nil && ri.generation == gen && (!hasGen || hasGen && cur == gen) {
		ri.closeDone()
	}
}

// setStatus is the legacy string entry; it resolves the current
// generation and arbitrates.
func (m *Manager) setStatus(id, status, lastErr string) error {
	st, err := ParseStatus(status)
	if err != nil {
		return err
	}
	return m.setStatusGen(id, m.currentGeneration(id), st, lastErr)
}

func (m *Manager) setStatusGen(id string, generation uint64, to Status, lastErr string) error {
	return m.arbitrateStatus(id, generation, to, lastErr)
}

// arbitrateStatus is the single status-write entry for
// ready/Publisher/health/timeout/Stop/poll writes. It checks the
// generation under a short lock, then re-validates the persisted
// source status inside the store mutation and applies the
// transition rules (including stopping intent resolution).
func (m *Manager) arbitrateStatus(id string, generation uint64, to Status, lastErr string) error {
	if !m.generationMatches(id, generation) {
		m.logf("lifecycle: stale generation write rejected id=%s gen=%d target=%s", id, generation, to)
		return ErrStaleLifecycleGeneration
	}
	err := m.updateStore(id, func(inst *store.ManagedInstance) error {
		from, perr := ParseStatus(inst.Status)
		if perr != nil {
			return ErrInvalidLifecycleTransition
		}
		if IsTerminal(from) {
			return ErrLifecycleAlreadyTerminal
		}
		target := to
		if from == StatusStopping {
			resolved, rerr := ResolveStoppingExit(TerminationIntent(inst.TerminationIntent))
			if rerr != nil {
				return ErrInvalidLifecycleTransition
			}
			// A stopping exit finalizes by intent regardless of the
			// requested terminal flavour; the intent is retained.
			if !IsTerminal(to) {
				return ErrInvalidLifecycleTransition
			}
			target = resolved
		} else if from == to && !IsTerminal(to) {
			// Already in the target state (e.g. a reattached running
			// instance whose watcher still reports running): idempotent
			// success — the status does not change, but the diagnostic
			// field semantics still apply (a carried reason is stored;
			// a reason-less running write clears a stale error). Note
			// the Store round-trip and version bump still happen:
			// updateStore saves unconditionally after fn returns nil.
			if lastErr != "" {
				inst.LastError = lastErr
			} else if to == StatusRunning {
				inst.LastError = ""
			}
			return nil
		} else if !IsTerminal(to) && !CanTransition(from, to) {
			// Non-terminal moves follow the pure table strictly
			// (starting→running, unhealthy⇄running). Terminal facts
			// reported by a kind/poll from a live state are accepted
			// here; stopping sources were resolved by intent above
			// and terminal sources were rejected before this point.
			return ErrInvalidLifecycleTransition
		}
		inst.Status = target.String()
		if lastErr != "" {
			inst.LastError = lastErr
		} else if target == StatusRunning {
			// A Running transition carrying no new reason means no known
			// fault: the last_error written by an earlier Unhealthy /
			// Failed transition is stale and the API/UI would keep
			// displaying it after the probe healed (issue #159 review
			// R1).
			inst.LastError = ""
		}
		if IsTerminal(target) {
			inst.StoppedAt = time.Now().UTC().Format(time.RFC3339)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if IsTerminal(to) {
		m.closeDoneFor(id, generation)
	}
	return nil
}

// arbitrateExit handles process-exit facts: stopping resolves by
// persisted intent (never exposing exited), other live states land
// on exited, terminal states reject late facts.
func (m *Manager) arbitrateExit(id string, generation uint64, exitCode int) error {
	if !m.generationMatches(id, generation) {
		m.logf("lifecycle: stale generation exit rejected id=%s gen=%d", id, generation)
		return ErrStaleLifecycleGeneration
	}
	err := m.updateStore(id, func(inst *store.ManagedInstance) error {
		from, perr := ParseStatus(inst.Status)
		if perr != nil {
			return ErrInvalidLifecycleTransition
		}
		if IsTerminal(from) {
			return ErrLifecycleAlreadyTerminal
		}
		target, rerr := ResolveExitTarget(from, TerminationIntent(inst.TerminationIntent))
		if rerr != nil {
			return ErrInvalidLifecycleTransition
		}
		inst.Status = target.String()
		inst.ExitCode = exitCode
		inst.StoppedAt = time.Now().UTC().Format(time.RFC3339)
		return nil
	})
	if err != nil {
		return err
	}
	m.closeDoneFor(id, generation)
	return nil
}

// arbitrateAux gates non-status writes (PID, kind blob) on the
// generation and on the instance not being terminal.
func (m *Manager) arbitrateAux(id string, generation uint64, fn func(*store.ManagedInstance) error) error {
	if !m.generationMatches(id, generation) {
		m.logf("lifecycle: stale generation aux write rejected id=%s gen=%d", id, generation)
		return ErrStaleLifecycleGeneration
	}
	return m.updateStore(id, func(inst *store.ManagedInstance) error {
		if from, perr := ParseStatus(inst.Status); perr == nil && IsTerminal(from) {
			return ErrLifecycleAlreadyTerminal
		}
		return fn(inst)
	})
}

// enterStopping persists stopping + termination_intent. Re-entering
// stopping with the same intent is idempotent (retry); a different
// intent while already stopping is rejected rather than overwritten.
func (m *Manager) enterStopping(id string, generation uint64, intent TerminationIntent) error {
	if !intent.IsValid() {
		return fmt.Errorf("invalid termination_intent %q", string(intent))
	}
	if !m.generationMatches(id, generation) {
		return ErrStaleLifecycleGeneration
	}
	return m.updateStore(id, func(inst *store.ManagedInstance) error {
		from, perr := ParseStatus(inst.Status)
		if perr != nil {
			return ErrInvalidLifecycleTransition
		}
		if IsTerminal(from) {
			return ErrLifecycleAlreadyTerminal
		}
		if from == StatusStopping {
			if TerminationIntent(inst.TerminationIntent) != intent {
				return ErrInvalidLifecycleTransition
			}
			return nil
		}
		if !CanTransition(from, StatusStopping) {
			return ErrInvalidLifecycleTransition
		}
		inst.Status = StatusStopping.String()
		inst.TerminationIntent = string(intent)
		return nil
	})
}

// finalizeTerminal resolves the final status for a stopping instance
// by its persisted intent. Callers use it after Kind.Stop; an
// already-terminal record is an idempotent no-op.
func (m *Manager) finalizeTerminal(id string, generation uint64, fallback Status, lastErr string) error {
	if !m.generationMatches(id, generation) {
		return ErrStaleLifecycleGeneration
	}
	// Read the persisted intent first; finalize via arbitrateStatus,
	// which resolves stopping by intent. The fallback only matters if
	// the record somehow is not stopping (then it is rejected).
	inst, err := m.Get(id)
	if err != nil {
		return err
	}
	if from, perr := ParseStatus(inst.Status); perr == nil && from == StatusStopping {
		if err := m.arbitrateStatus(id, generation, fallback, lastErr); err != nil && errors.Is(err, ErrLifecycleAlreadyTerminal) {
			return nil
		} else {
			return err
		}
	}
	if from, perr := ParseStatus(inst.Status); perr == nil && IsTerminal(from) {
		return nil
	}
	return ErrInvalidLifecycleTransition
}

func (m *Manager) markFailed(id string, reason error) {
	_ = m.MarkFailed(id, reason.Error())
}

func (m *Manager) updateStore(id string, fn func(*store.ManagedInstance) error) error {
	const maxRetries = 3
	var lastErr error
	for attempt := 0; attempt < maxRetries; attempt++ {
		st, err := m.Store.Load()
		if err != nil {
			return err
		}
		found := false
		for i := range st.Instances {
			if st.Instances[i].ID == id {
				if err := fn(&st.Instances[i]); err != nil {
					return err
				}
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: %s", ErrInstanceNotFound, id)
		}
		if err := m.Store.SaveWithVersion(st, st.Version); err != nil {
			if errors.Is(err, store.ErrVersionConflict) {
				lastErr = err
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
	return fmt.Errorf("update store: %w (after %d retries)", lastErr, maxRetries)
}

func newID() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
