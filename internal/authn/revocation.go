// Package authn holds the daemon-wide authentication authority for the
// master token: the in-memory token snapshot, the authGen generation stamped
// onto every remote session, and (added by later tasks) the connection
// registry, revocation fan-out and signing lease.
//
// Two security constraints bind every type in this package:
//
//   - Token values — full values, prefixes and suffixes alike — never appear
//     in logs, error strings, close reasons, SSE payloads or test output.
//     The types here deliberately expose no String()/Format() helper that
//     could dump a snapshot's token into a log line.
//   - "Not known" is never treated as "revoked". A failed load keeps the
//     last successfully loaded token and the current generation untouched and
//     only records that the most recent load failed, so callers can answer
//     503 instead of 401 (PLAN §2.1 "读取或解析失败" row).
//
// This file covers the snapshot / generation state machine and the generation
// bump that publishes a revocation: no goroutines, no HTTP. The connection
// ledger, the non-blocking revoke fan-out and the optional per-connection expiry
// timer with its injected clock/timer seams sit in registry.go on this same
// type; the 1-second poller lives in poller.go (T12) and is only ever a caller
// of Refresh, never a second publisher of revocations.
package authn

import (
	"errors"
	"strings"
	"sync"

	"myworktree/internal/config"
)

// ErrNoLoader is applied when Refresh is called without a Loader. A missing
// loader means "unknown", never "empty token", so it freezes the state just
// like a read or parse error.
var ErrNoLoader = errors.New("authn: no token loader supplied")

// Loader is the narrow seam used to obtain the current raw token.
//
// Production code supplies ConfigLoader; unit tests inject a closure so that
// no test ever touches a real user configuration file. A Loader reports the
// raw token exactly as stored: an empty string with a nil error means
// "successfully loaded an empty token" (authentication switched off), while a
// non-nil error means "unknown" and must freeze the state.
type Loader func() (string, error)

// ConfigLoader returns the production Loader backed by config.Load.
//
// The adapter adds no file I/O of its own and reuses config.Load semantics
// verbatim, including "the file does not exist" being a successful load of an
// empty token rather than an error.
func ConfigLoader() Loader {
	return func() (string, error) {
		return authTokenFromConfig(config.Load())
	}
}

// authTokenFromConfig is the pure projection of a config.Load outcome onto
// the raw token, kept separate from ConfigLoader so the branch behaviour can
// be tested without any filesystem access.
func authTokenFromConfig(cfg *config.GlobalConfig, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if cfg == nil {
		return "", nil
	}
	return cfg.AuthToken, nil
}

// IsTokenEmpty is the emptiness predicate shared with the main-site gate
// (internal/app/app.go uses strings.TrimSpace(cfg.AuthToken) == ""). It is
// used to decide whether the remote token gate is switched on; it is never
// used to decide whether a value changed.
func IsTokenEmpty(token string) bool {
	return strings.TrimSpace(token) == ""
}

// Snapshot is an immutable point-in-time view of the authority state, handed
// out by Revocation.Snapshot. Callers must not rely on being able to print
// it: Token is a master credential.
type Snapshot struct {
	// Token is the raw value of the most recent successful load. It is the
	// empty string until the first successful load establishes a baseline, and
	// it is retained unchanged across load errors.
	Token string

	// AuthGen is the authentication generation. It starts at 0 and increases by
	// exactly one whenever a successful load yields a raw token that differs
	// from the last successful raw token by exact string comparison.
	AuthGen uint64

	// BaselineSet reports whether at least one successful load has happened.
	// Until then Token and AuthGen carry no authentication meaning.
	BaselineSet bool

	// LastLoadOK reports the outcome of the most recent load attempt. It is
	// false while no load has ever run, and false after any read or parse
	// error, even though the generation and token stay frozen.
	LastLoadOK bool

	// LastLoadErr is the error of the most recent failed load, or nil when
	// the most recent load succeeded. It is kept so that dsh/Portal entry
	// points can answer 503 instead of minting new sessions.
	LastLoadErr error
}

// ApplyResult describes the outcome of one apply step, and is the shape the
// later revocation/poller logging is expected to consume. It intentionally
// carries no token value.
type ApplyResult struct {
	// OK is true when the load itself succeeded.
	OK bool

	// Err is the loader error when OK is false, otherwise nil.
	Err error

	// Bumped is true only when a successful load incremented authGen.
	Bumped bool

	// Initialized is true only for the apply that established the very first
	// baseline. It never coincides with Bumped, so initialization cannot be
	// mistaken for a revocation trigger.
	Initialized bool

	// PrevGen and Gen are authGen before and after this apply. When OK is
	// false both equal the frozen generation.
	PrevGen uint64
	Gen     uint64

	// Empty is the TrimSpace emptiness of the newly loaded token. It is only
	// meaningful when OK is true, and is false on a failed load because no
	// value was observed.
	Empty bool

	// RevokedConns is the number of registrations detached and notified by this
	// apply, i.e. the size of the revocation fan-out. It is 0 unless Bumped is
	// true, and it is a count only — never a token, a peer address or a
	// connection payload (arbitration F5).
	RevokedConns int
}

// state is the mutable core, kept as a plain value so the transition itself
// is a pure function that unit tests can drive without any wrapper.
type state struct {
	token       string
	authGen     uint64
	baselineSet bool
	lastLoadOK  bool
	lastLoadErr error
}

// applyLoadResult is the whole state machine, as a pure function:
//
//   - load error: keep prev.token and prev.authGen, record the failure.
//   - first success: establish the baseline at the current generation (0),
//     reporting Initialized and never a change.
//   - later success: bump authGen by one iff raw != prev.token under exact
//     string comparison — no TrimSpace, no case folding, no equivalence
//     normalisation. That covers non-empty↔different-non-empty,
//     non-empty→empty, empty→non-empty, and the two whitespace corner cases
//     ("" vs "  ", " abc" vs "abc"), all of which bump.
func applyLoadResult(prev state, raw string, loadErr error) (state, ApplyResult) {
	if loadErr != nil {
		next := prev
		next.lastLoadOK = false
		next.lastLoadErr = loadErr
		return next, ApplyResult{
			OK:      false,
			Err:     loadErr,
			PrevGen: prev.authGen,
			Gen:     prev.authGen,
		}
	}

	next := prev
	next.lastLoadOK = true
	next.lastLoadErr = nil

	res := ApplyResult{OK: true, Empty: IsTokenEmpty(raw), PrevGen: prev.authGen}

	if !prev.baselineSet {
		next.baselineSet = true
		next.token = raw
		res.Initialized = true
		res.Gen = next.authGen
		return next, res
	}

	if raw == prev.token {
		res.Gen = prev.authGen
		return next, res
	}

	next.token = raw
	next.authGen = prev.authGen + 1
	res.Bumped = true
	res.Gen = next.authGen
	return next, res
}

// Revocation is the daemon-level token snapshot, authGen holder and connection
// registry.
//
// It is safe for concurrent use: the loader runs outside the mutex so no
// file I/O happens under the lock, while the transition, the snapshot read, the
// generation comparison performed by Register and the revocation detach/selection
// are serialised inside it — one exclusion domain, so "revoke then register an
// old generation" can only ever be answered as a refusal (§2.2 第 7 条). Only
// the detach/selection happens inside the lock; the fan-out, i.e. invoking the
// revoke hooks, runs after the lock is dropped. It starts no goroutines; the
// 1-second poller that calls Refresh arrives in T12.
//
// Refresh calls are serialised by refreshMu (PR #166 review fix, arbitration
// VALID): the previous behaviour let two in-flight loads apply in load-finish
// order rather than load-start order, so a read that observed an older token
// could be applied after a newer one and lift that older credential onto a
// fresh generation. refreshMu orders the whole load+apply section per call,
// so application order equals load-start order and a superseded earlier read
// can no longer overwrite a newer state. refreshMu guards nothing but Refresh
// calls: Snapshot and Register/RegisterExpiring never acquire it, so a load
// blocked inside the loader does not block snapshot reads or registration of
// the current generation.
type Revocation struct {
	mu    sync.RWMutex
	state state

	// refreshMu serialises Refresh's load+apply section (PR #166). It is
	// acquired before the loader runs and released after the state transition,
	// and is never held across publishRevocation. Guarded order: refreshMu,
	// then mu — nothing takes refreshMu while holding mu.
	refreshMu sync.Mutex

	// conns is the connection ledger guarded by mu. It is usable at its zero
	// value; see registry in registry.go.
	conns registry

	// pollerBound reports whether exactly one Poller currently owns this
	// authority's single background-polling slot. Guarded by mu, so the "one
	// daemon, one poller" bound of §2.2 第 2/4 条 is enforced inside the same
	// exclusion domain the generations live in rather than by caller discipline.
	// It is set and cleared only by claimPollerSlot/releasePollerSlot in
	// poller.go (T12) and adds no behaviour to the snapshot or registry
	// semantics above.
	pollerBound bool
}

// New returns an authority with no baseline yet, i.e. the zero state: no
// successful load has been observed, so the generation is 0 and carries no
// authentication meaning.
func New() *Revocation {
	return &Revocation{}
}

// Refresh runs load and applies its outcome, returning what happened.
//
// The returned ApplyResult is exactly what applyLoadResult computed for the
// state that was current when the transition was applied.
//
// Refresh calls are serialised by refreshMu (PR #166 review fix): the load
// and the apply happen as one section, so calls are applied in the order they
// took their load, and a read that started earlier can no longer apply after
// a later one (an apply whose raw token equals the current state's token
// changes nothing and bumps nothing). Snapshot and Register do not take
// refreshMu, so a load blocked in the loader leaves them free.
//
// When the apply bumps the generation, Refresh is also the single atomic
// revocation publisher (T11, PLAN §5.A 第 4 条): the registrations of every
// older generation are detached inside the same critical section that wrote the
// new generation, so no connection of a revoked generation can register in
// between, and the collected hooks are invoked only after the lock is dropped
// (§2.2 第 6 条). An initialization or an unchanged value publishes nothing.
func (r *Revocation) Refresh(load Loader) ApplyResult {
	// refreshMu.Lock/defer ensures the ordering lock is released even if the
	// loader panics, so a panicking load cannot wedge every later Refresh,
	// and publishRevocation still runs only after the section returned
	// normally — outside every mutex.
	var (
		res     ApplyResult
		revoked []*Registration
	)
	func() {
		r.refreshMu.Lock()
		defer r.refreshMu.Unlock()
		res, revoked = r.loadAndApplyLocked(load)
	}()

	// Outside both mutexes: hooks may close channels or cancel contexts, and
	// must not block (see RevokeHook).
	r.publishRevocation(revoked)
	return res
}

// loadAndApplyLocked is the load+apply section of Refresh, run while the
// caller holds refreshMu. It returns the ApplyResult and the detached
// registrations whose hooks the caller must publish after both refreshMu and
// mu are released.
//
// The state transition and the detach of older-generation registrations are
// still one critical section under r.mu, so "revoke then register an old
// generation" can only ever be answered as a refusal; refreshMu only orders
// the sections of concurrent Refresh calls against each other. The state
// transition reads r.state under its write lock, so Snapshot always observes a
// complete transition.
func (r *Revocation) loadAndApplyLocked(load Loader) (ApplyResult, []*Registration) {
	var (
		raw     string
		loadErr error
	)
	if load == nil {
		loadErr = ErrNoLoader
	} else {
		raw, loadErr = load()
	}

	r.mu.Lock()
	next, res := applyLoadResult(r.state, raw, loadErr)
	r.state = next
	var revoked []*Registration
	if res.Bumped {
		revoked = r.conns.revokeBeforeLocked(res.Gen)
		res.RevokedConns = len(revoked)
	}
	r.mu.Unlock()

	return res, revoked
}

// Snapshot returns the current state as an immutable value.
func (r *Revocation) Snapshot() Snapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return Snapshot{
		Token:       r.state.token,
		AuthGen:     r.state.authGen,
		BaselineSet: r.state.baselineSet,
		LastLoadOK:  r.state.lastLoadOK,
		LastLoadErr: r.state.lastLoadErr,
	}
}
