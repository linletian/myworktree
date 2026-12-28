package store

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

var ErrVersionConflict = errors.New("version conflict")

type State struct {
	Worktrees []ManagedWorktree   `json:"worktrees"`
	Instances []ManagedInstance   `json:"instances"`
	TabOrder  map[string][]string `json:"tab_order"` // key=worktree_id, value=ordered instance IDs
	// Replacements maps historical instance IDs to the current visible
	// instance ID after a Restart (PLAN §3.1). It is the sole source of
	// truth for old-ID continuation: Instances only ever holds current,
	// manageable records, so an alias never generates an instance row,
	// status, stats or a tab. Values always point directly at a current
	// ID (one hop); replacing a current ID rewrites every alias that
	// pointed at it, so chains never form. Entries grow linearly with
	// the number of historical IDs for a long-lived current instance
	// and are reclaimed wholesale when the current instance is deleted.
	// Older binaries ignore this unknown field and still see only the
	// current instances.
	Replacements map[string]string `json:"replacements,omitempty"`
	Version      int64             `json:"version"`
}

// LookupReplacement resolves id through Replacements in a single hop.
// It never follows a chain: values are maintained by ApplyReplacement
// to point directly at a current visible ID.
func (st *State) LookupReplacement(id string) (string, bool) {
	if st.Replacements == nil {
		return "", false
	}
	target, ok := st.Replacements[id]
	return target, ok
}

// ApplyReplacement records that oldID was replaced by newID: every
// existing alias that pointed at oldID, and oldID itself, is rewritten
// directly to newID. The map is copied before mutation so a Load
// result sharing the underlying map with the store is never modified
// before the replacement is committed. A no-op when oldID is empty or
// equals newID.
func (st *State) ApplyReplacement(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
	copied := make(map[string]string, len(st.Replacements)+1)
	for key, value := range st.Replacements {
		if value == oldID {
			value = newID
		}
		copied[key] = value
	}
	copied[oldID] = newID
	st.Replacements = copied
}

// RemoveReplacementsFor reclaims every replacement entry related to
// id: entries whose key is id and entries pointing at id. After this,
// id and all of its aliases resolve as not-found. The map is copied
// before mutation, as in ApplyReplacement.
func (st *State) RemoveReplacementsFor(id string) {
	if id == "" || len(st.Replacements) == 0 {
		return
	}
	copied := make(map[string]string, len(st.Replacements))
	for key, value := range st.Replacements {
		if key == id || value == id {
			continue
		}
		copied[key] = value
	}
	st.Replacements = copied
}

// ReplaceTabOrderID replaces oldID with newID at the same position in
// the worktree's tab order. It never appends: when oldID is absent the
// order is left unchanged, and a pre-existing duplicate of newID is
// dropped so the new ID appears exactly once. Returns whether oldID
// was present.
func (st *State) ReplaceTabOrderID(worktreeID, oldID, newID string) bool {
	if worktreeID == "" || oldID == "" || newID == "" || oldID == newID {
		return false
	}
	order, ok := st.TabOrder[worktreeID]
	if !ok {
		return false
	}
	found := false
	replaced := make([]string, 0, len(order))
	seenNew := false
	for _, entry := range order {
		if entry == oldID {
			found = true
			if !seenNew {
				replaced = append(replaced, newID)
				seenNew = true
			}
			continue
		}
		if entry == newID {
			if seenNew {
				continue
			}
			seenNew = true
		}
		replaced = append(replaced, entry)
	}
	if !found {
		return false
	}
	if st.TabOrder == nil {
		st.TabOrder = map[string][]string{}
	}
	st.TabOrder[worktreeID] = replaced
	return true
}

type ManagedWorktree struct {
	ID        string `json:"id"`
	Name      string `json:"name"` // human-facing slug
	Path      string `json:"path"`
	Branch    string `json:"branch"`
	BaseRef   string `json:"base_ref"`
	CreatedAt string `json:"created_at"` // RFC3339
}

// Instance kinds. An empty Kind in persisted state (pre-refactor and
// pre-reasonix state files) means the PTY kind ("pty"), so old stores
// need no migration. The framework kind registry is the source of
// truth for kind names; these constants cover the kinds the app layer
// needs to match on.
const (
	KindPTY      = "pty"
	KindReasonix = "reasonix"
	KindDsh      = "dsh-web"
	KindOpencode = "opencode-web"
)

// ManagedInstance is the persisted record for one running (or
// recently-exited) instance. Fields tagged omitempty are written only
// when non-empty so pre-refactor state.json files round-trip without
// adding noise.
//
// Schema evolution:
//   - Status is now framework.Status (string wire format unchanged:
//     "starting" / "running" / "stopped" / "failed" / "exited" plus the
//     new "unhealthy" / "stopping").
//   - LastError / ExitCode are new; populated when Status is Failed /
//     Exited respectively. Both are diagnostic, never used for control
//     flow.
//   - KindBlob replaces Extra as the per-kind opaque storage. Pre-
//     refactor state.json files with `extra` keys are still loaded
//     (Extra field remains for backward compat) but new code should
//     write/read KindBlob only.
type ManagedInstance struct {
	ID           string            `json:"id"`
	WorktreeID   string            `json:"worktree_id"`
	WorktreeName string            `json:"worktree_name,omitempty"`
	TagID        string            `json:"tag_id"`
	Name         string            `json:"name"`
	Command      string            `json:"command"`
	Cwd          string            `json:"cwd"`
	Env          map[string]string `json:"env,omitempty"`
	Kind         string            `json:"kind,omitempty"`      // "" (legacy) means "pty"; see KindPTY/KindReasonix
	Extra        map[string]string `json:"extra,omitempty"`     // legacy: pre-refactor per-kind blob (read-only after refactor)
	KindBlob     json.RawMessage   `json:"kind_blob,omitempty"` // opaque per-kind blob owned by the kind's driver
	PID          int               `json:"pid"`
	Status       string            `json:"status"`
	LastError    string            `json:"last_error,omitempty"`
	ExitCode     int               `json:"exit_code,omitempty"`
	// TerminationIntent records the final intent of an in-flight
	// stopping transition ("user_stop" / "start_cancel" /
	// "failure_teardown"); empty when no stopping intent is pending.
	// It is persisted before any process signal so retries, late exit
	// events and daemon reconcile all arbitrate to the same final
	// status. Never inferred from LastError.
	TerminationIntent string `json:"termination_intent,omitempty"`
	// StopAttemptFailed marks only that the most recent stop attempt
	// during the current stopping period failed explicitly (retryable).
	// A new attempt entering stopping clears it; terminal writes and
	// recovery convergence clear it. It must never be derived from
	// LastError, which may carry a historical reason.
	StopAttemptFailed bool `json:"stop_attempt_failed,omitempty"`
	// RecoveryUnconfirmed marks a record converged by daemon startup
	// reconcile whose pre-restart final result was not confirmed. It
	// is a diagnostic flag only, not proof that a process was reaped.
	RecoveryUnconfirmed bool   `json:"recovery_unconfirmed,omitempty"`
	RestartedFrom       string `json:"restarted_from,omitempty"`
	RestartedTo         string `json:"restarted_to,omitempty"`
	CreatedAt           string `json:"created_at"`
	StoppedAt           string `json:"stopped_at,omitempty"`
}

type FileStore struct {
	Path string
}

func (fs FileStore) Load() (State, error) {
	st := State{}
	if fs.Path == "" {
		return st, errors.New("store path is required")
	}
	if err := os.MkdirAll(filepath.Dir(fs.Path), 0o755); err != nil {
		return st, err
	}
	f, err := os.OpenFile(fs.Path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return st, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH); err != nil {
		return st, err
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()

	b, err := io.ReadAll(f)
	if err != nil {
		return st, err
	}
	if len(b) == 0 {
		return st, nil
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, err
	}
	return st, nil
}

func (fs FileStore) Save(st State) error {
	if fs.Path == "" {
		return errors.New("store path is required")
	}
	if err := os.MkdirAll(filepath.Dir(fs.Path), 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(fs.Path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()

	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}

	tmp := fs.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, fs.Path)
}

// SaveWithVersion saves only if the current version matches expectedVersion.
// Semantics of expectedVersion: >= 0 means "must equal the persisted version"
// (strict optimistic-lock check — callers that persist a versioned state MUST
// pass the version they loaded, e.g. from GET /api/instances); < 0 means
// "skip the check". 0 is NOT "skip": it is a strict check against a fresh
// state whose version is 0, so passing 0 for an already-incremented state
// always conflicts.
func (fs FileStore) SaveWithVersion(st State, expectedVersion int64) error {
	if fs.Path == "" {
		return errors.New("store path is required")
	}
	if err := os.MkdirAll(filepath.Dir(fs.Path), 0o755); err != nil {
		return err
	}
	lock, err := os.OpenFile(fs.Path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN) }()

	// Re-load under exclusive lock to check version.
	current, err := fs.Load()
	if err != nil {
		return err
	}
	if expectedVersion >= 0 && current.Version != expectedVersion {
		return ErrVersionConflict
	}

	st.Version = current.Version + 1
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := fs.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, fs.Path)
}
