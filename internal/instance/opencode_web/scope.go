package opencode_web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Scope classifies a request's directory relative to the instance
// worktree. Values match the WORKTREE-ISOLATION.md §4.2 table.
type Scope string

const (
	// ScopeInScope means the request targets the instance worktree
	// itself. A request with no directory also resolves here (fallback
	// = server cwd = worktree), but such requests are never recorded so
	// they do not clobber a previous out-of-scope observation.
	ScopeInScope Scope = "in-scope"
	// ScopeOutOfScope means the request targets a different directory:
	// a sibling worktree, an arbitrary path, or a subdirectory of the
	// worktree (sandbox/workspace).
	ScopeOutOfScope Scope = "out-of-scope"
	// ScopeCrossProject marks a scope=project query — the one form that
	// makes opencode ignore directory filtering entirely (defensive).
	ScopeCrossProject Scope = "cross-project"
)

// ScopeState is the last observed scope for one instance. Kept in
// memory only (not persisted): the tracker records the most recent
// directory-bearing request, so the warning stays visible until the
// user navigates back to the worktree.
type ScopeState struct {
	Scope        Scope  `json:"scope"`
	Directory    string `json:"directory,omitempty"`
	CrossProject bool   `json:"cross_project,omitempty"`
	At           int64  `json:"at,omitempty"` // unix seconds, for observability
	// CSPAnchorMissing marks structural drift: the homepage CSP no longer
	// carries the 'wasm-unsafe-eval' anchor after which the injected script's
	// hash is appended, so the injected script may be blocked by CSP. Surfaced
	// to the frontend so hiding/hide-effectiveness never fails silently.
	CSPAnchorMissing bool `json:"csp_anchor_missing,omitempty"`
}

// parseDirectory extracts the directory a request targets. Fixed source
// order (T05-fix1, R2-02 user arbitration): the v2 location middleware
// input ?location[directory]= wins, then the x-opencode-directory header
// (v1/v2 shared contract, encodeURIComponent encoded), then the legacy
// plain ?directory= query. This matches upstream v2.2.7 as measured:
// Yo() = location[directory] || header || cwd, and the real-service
// precedence probe (header=wtA+loc=wtB → wtB; plain ?directory= ignored).
// The earlier "header 优先" order deviated from upstream on dual-source
// requests with different values (false in-scope risk); that historical
// deviation is fixed here per the user ruling. The legacy plain query is
// kept only as a v1-monitoring fallback — v2 upstream ignores it (known
// benign false-positive direction, see R2-05 registration).
// url.Values.Get percent-decodes once; a malformed or empty
// location[directory] falls through to the next source without aborting.
// ok is false when the request carries no directory at all.
func parseDirectory(r *http.Request) (dir string, ok bool) {
	if ls := r.URL.Query().Get("location[directory]"); ls != "" {
		return ls, true // url.Values.Get already percent-decodes
	}
	if h := r.Header.Get("x-opencode-directory"); h != "" {
		if d, err := url.PathUnescape(h); err == nil {
			return d, true
		}
		return h, true
	}
	if q := r.URL.Query().Get("directory"); q != "" {
		return q, true // url.Values.Get already percent-decodes
	}
	return "", false
}

// maxScopeBodyBytes bounds the read-ahead of the batch-2 session.create
// body observation (T06 §8.2 batch 2). A real v2 create envelope is a few
// KiB; anything past the cap is not something we can classify, and the
// bounded read is what keeps a huge or streaming body from being buffered
// (or forwarded short) by the observation.
const maxScopeBodyBytes = 1 << 20 // 1 MiB

// isSessionCreateRequest is the route gate of the batch-2 body observation:
// ONLY v2 session.create (POST /api/session) is body-observed. Per-session
// subroutes, the v1 bare /session spelling and every other endpoint are out
// of scope — the observation never grows into a general body inspector.
func isSessionCreateRequest(method, rest string) bool {
	if method != http.MethodPost {
		return false
	}
	p := strings.TrimRight(rest, "/")
	if p == "" {
		p = "/"
	}
	return p == "/api/session"
}

// parseSessionCreateDirectory extracts location.directory — the directory
// upstream v2 actually creates the session in, which query/header monitoring
// cannot see (T06 §8.1-5). It resolves ONLY that expected JSON shape: any
// other body (absent/null/empty/wrong type/malformed/non-object) yields
// ok=false so the caller keeps the existing query/header observation rather
// than reporting a fabricated in-scope. Struct-targeted decoding means no
// other body field (prompt included) is retained or recorded.
func parseSessionCreateDirectory(body []byte) (dir string, ok bool) {
	if len(body) == 0 {
		return "", false
	}
	var payload struct {
		Location struct {
			Directory string `json:"directory"`
		} `json:"location"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", false
	}
	if payload.Location.Directory == "" {
		return "", false
	}
	return payload.Location.Directory, true
}

// observeCreateSessionDirectory read-only inspects a v2 session.create body
// for its create target and RESTORES the body for forwarding: the caller
// hands the same still-readable, still-closable stream to the reverse proxy,
// byte-for-byte as the client sent it (no injection, no re-chunking, no
// truncation). `rest` is the upstream-facing path (the proxy's own
// /__opencode/<id> prefix is already stripped by the caller — gating on the
// inbound path would never match). A non-create route, an absent body, an
// oversized read or a broken stream all return ok=false — and in the last two
// cases the bytes already pulled off the stream are stitched back onto its
// front, so the upstream still receives everything that was in flight.
// restoredBody re-exposes buffered bytes to the reverse proxy while
// KEEPING the original stream's Closer: one Close on the handed-back body
// closes the client stream (review R1 — io.NopCloser replaced the original
// Closer with a no-op, so the client stream was never closed by the
// forwarding side).
type restoredBody struct {
	io.Reader
	orig io.ReadCloser
}

func (b restoredBody) Close() error { return b.orig.Close() }

func observeCreateSessionDirectory(r *http.Request, rest string) (dir string, ok bool) {
	if r == nil || r.Body == nil {
		return "", false
	}
	if !isSessionCreateRequest(r.Method, rest) {
		return "", false
	}
	if r.ContentLength == 0 {
		return "", false // declared empty: nothing to parse, nothing consumed
	}
	orig := r.Body
	body, err := io.ReadAll(io.LimitReader(orig, maxScopeBodyBytes+1))
	if err != nil {
		r.Body = restoredBody{Reader: io.MultiReader(bytes.NewReader(body), orig), orig: orig}
		return "", false
	}
	if len(body) > maxScopeBodyBytes {
		// Oversized: not a plausible create envelope. Keep the buffered
		// prefix in front of the untouched tail so nothing is lost.
		r.Body = restoredBody{Reader: io.MultiReader(bytes.NewReader(body), orig), orig: orig}
		return "", false
	}
	r.Body = restoredBody{Reader: bytes.NewReader(body), orig: orig}
	return parseSessionCreateDirectory(body)
}

// normalizeDir canonicalizes a directory path for comparison: clean,
// resolve symlinks (best-effort), strip the trailing separator. Both
// sides (instance worktree vs request directory) must use this so
// symlink / .. / case / trailing-slash differences do not false-positive.
func normalizeDir(dir string) string {
	if dir == "" {
		return ""
	}
	dir = filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	dir = strings.TrimRight(dir, string(filepath.Separator))
	if dir == "" {
		return string(filepath.Separator)
	}
	return dir
}

// classify compares a request directory against the instance worktree.
// crossProject reports a scope=project query (the one form that makes
// opencode ignore directory filtering). An empty directory on either
// side resolves to in-scope (fallback = server cwd = worktree).
func classify(worktree, dir string, crossProject bool) Scope {
	if crossProject {
		return ScopeCrossProject
	}
	nw := normalizeDir(worktree)
	nd := normalizeDir(dir)
	if nw == "" || nd == "" {
		return ScopeInScope
	}
	if nd == nw {
		return ScopeInScope
	}
	return ScopeOutOfScope
}

// InstanceProof is the ACCEPTED outcome of one instance's location probe
// (batch 4a fetchLocationProof), kept in the tracker so LATER proxied answers
// of the same instance can be judged against it (batch 4b, T06 §8.1-2). The
// same Git project is ONE project upstream — the main (canonical) checkout and
// this instance's worktree resolve to the same project ID, and v2 takes the
// new-session directory from project.canonical, so a session started from the
// current project lands in the main checkout. The alias below is what answers
// that: it needs the project ID upstream named, the worktree it was proven
// for, and the canonical it differs from.
//
// This is DISPLAY METADATA ONLY. It is never marshalled into ScopeState (the
// frontend scope endpoint sees exactly what it saw before), never persisted,
// never applied to a request body and never applied to a project the instance
// did not prove.
type InstanceProof struct {
	ProjectID string `json:"-"`
	Directory string `json:"-"` // the instance worktree upstream just confirmed
	Canonical string `json:"-"` // same project, main checkout — differs from Directory
	At        int64  `json:"-"`
}

// SameProject reports whether id/directory belong to the proven identity:
// the project ID is the one upstream answered, and the directory is either
// the proven worktree or that project's canonical (the shape a stale draft
// carries). An empty proof (no ProjectID) answers nothing at all — before the
// first accepted probe, nothing may be aliased.
func (p InstanceProof) SameProject(id, directory string) bool {
	if p.ProjectID == "" || id != p.ProjectID {
		return false
	}
	nd := normalizeDir(directory)
	return nd == normalizeDir(p.Directory) || (p.Canonical != "" && nd == normalizeDir(p.Canonical))
}

// ScopeTracker is the in-memory, per-instance scope state store. The
// proxy records every directory-bearing request; the frontend polls the
// query endpoint to render the persistent warning bar.
type ScopeTracker struct {
	mu     sync.RWMutex
	states map[string]ScopeState
	// proofs holds the last ACCEPTED location proof per instance (batch 4b).
	// A separate map, never part of ScopeState: the proof is proxy-internal
	// display-metadata input, not a frontend field.
	proofs map[string]InstanceProof
}

// NewScopeTracker returns an empty tracker.
func NewScopeTracker() *ScopeTracker {
	return &ScopeTracker{states: map[string]ScopeState{}, proofs: map[string]InstanceProof{}}
}

// SaveProof stores (or refreshes) the accepted location proof of an
// instance. Callers pass only an accepted proof: a refused or failed probe
// must go through ClearProof instead, so a stale proof can never alias a
// fresh upstream answer.
func (t *ScopeTracker) SaveProof(id string, p InstanceProof) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.proofs == nil {
		t.proofs = map[string]InstanceProof{}
	}
	p.At = time.Now().Unix()
	t.proofs[id] = p
}

// GetProof returns the stored proof of an instance and whether one exists.
func (t *ScopeTracker) GetProof(id string) (InstanceProof, bool) {
	if t == nil {
		return InstanceProof{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	p, ok := t.proofs[id]
	return p, ok
}

// ClearProof drops an instance's stored proof (a refused probe, or an
// instance whose upstream no longer confirms the directory).
func (t *ScopeTracker) ClearProof(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.proofs, id)
}

// Record stores the latest observed scope for an instance.
func (t *ScopeTracker) Record(id string, st ScopeState) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.states == nil {
		t.states = map[string]ScopeState{}
	}
	st.At = time.Now().Unix()
	t.states[id] = st
}

// Get returns the recorded state and whether it exists.
func (t *ScopeTracker) Get(id string) (ScopeState, bool) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	st, ok := t.states[id]
	return st, ok
}

// SetCSPAnchorMissing updates only the CSP-drift flag for an instance,
// preserving the last observed scope/directory.
func (t *ScopeTracker) SetCSPAnchorMissing(id string, missing bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.states == nil {
		t.states = map[string]ScopeState{}
	}
	st := t.states[id]
	st.CSPAnchorMissing = missing
	if st.Scope == "" {
		st.Scope = ScopeInScope
	}
	t.states[id] = st
}

// Reset clears the state for an instance (used on instance stop). The stored
// location proof belongs to the same session as the scope state, so it goes
// with it: a restarted instance has no proven directory until the next
// navigation proves one.
func (t *ScopeTracker) Reset(id string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.states, id)
	delete(t.proofs, id)
}
