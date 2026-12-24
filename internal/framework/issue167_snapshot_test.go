package framework

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"myworktree/internal/store"
)

// TestIssue167SnapshotSingleLoadAndResolve covers T18's framework
// surface: Snapshot returns instances/replacements/version from
// one Load (non-nil replacements even when empty) and propagates
// load errors; Resolve distinguishes alias from unknown.
func TestIssue167SnapshotSingleLoadAndResolve(t *testing.T) {
	fs := store.FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	mgr := NewManager(NewRegistry(), fs, nil)
	if err := os.WriteFile(fs.Path, []byte("{corrupted"), 0o600); err != nil {
		t.Fatalf("seed corrupt state: %v", err)
	}
	if _, err := mgr.Snapshot(); err == nil {
		t.Fatal("Snapshot on corrupted state: err=nil, want propagated load error")
	}
	if err := os.WriteFile(fs.Path, []byte(`{}`), 0o600); err != nil {
		t.Fatalf("reset state: %v", err)
	}
	st := store.State{
		Instances: []store.ManagedInstance{
			{ID: "cur-1", WorktreeID: "wt-1", Status: StatusStopped.String()},
		},
		Replacements: map[string]string{"old-1": "cur-1"},
	}
	if err := fs.SaveWithVersion(st, 0); err != nil {
		t.Fatalf("seed save: %v", err)
	}
	snap, err := mgr.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if snap.Version != 1 || len(snap.Instances) != 1 || snap.Instances[0].ID != "cur-1" ||
		snap.Replacements["old-1"] != "cur-1" {
		t.Fatalf("Snapshot = %+v, want cur-1/version 1/old-1→cur-1", snap)
	}

	if _, err := mgr.Resolve("old-1"); !errors.Is(err, ErrInstanceReplaced) {
		t.Fatalf("Resolve(alias) err=%v, want ErrInstanceReplaced", err)
	}
	if _, err := mgr.Resolve("never-known"); !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("Resolve(unknown) err=%v, want ErrInstanceNotFound", err)
	}
	if got, err := mgr.Resolve("cur-1"); err != nil || got.ID != "cur-1" {
		t.Fatalf("Resolve(current) = %v %v, want cur-1", got, err)
	}
	// Get keeps its legacy contract: alias is unknown, not replaced.
	if _, err := mgr.Get("old-1"); !errors.Is(err, ErrInstanceNotFound) {
		t.Fatalf("Get(alias) err=%v, want ErrInstanceNotFound (stream contract)", err)
	}

	// Empty replacements must be a non-nil empty map ({} on the wire).
	st.Replacements = nil
	if err := fs.SaveWithVersion(st, snap.Version); err != nil {
		t.Fatalf("resave: %v", err)
	}
	snap, err = mgr.Snapshot()
	if err != nil || snap.Replacements == nil || len(snap.Replacements) != 0 {
		t.Fatalf("empty Snapshot replacements=%v err=%v, want non-nil empty", snap.Replacements, err)
	}
}
