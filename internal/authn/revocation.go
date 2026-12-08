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
// This file currently covers the snapshot / generation state machine only:
// no goroutines, no timers, no HTTP and no connection registration. The
// registry and revocation notification live in the same type once T11 adds
// them; the 1-second poller arrives in T12 as a caller of Refresh.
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

// Revocation is the daemon-level token snapshot and authGen holder.
//
// It is safe for concurrent use: the loader runs outside the mutex so no
// file I/O happens under the lock, while the transition and the snapshot read
// are serialised inside it. That is also the exclusion domain T11 uses to
// make "register and re-check generation" atomic. It starts no goroutines.
type Revocation struct {
	mu    sync.RWMutex
	state state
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
func (r *Revocation) Refresh(load Loader) ApplyResult {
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
	defer r.mu.Unlock()
	next, res := applyLoadResult(r.state, raw, loadErr)
	r.state = next
	return res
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
