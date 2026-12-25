package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type issue167StLegacyState struct {
	Worktrees []ManagedWorktree   `json:"worktrees"`
	Instances []ManagedInstance   `json:"instances"`
	TabOrder  map[string][]string `json:"tab_order"`
	Version   int64               `json:"version"`
}

func issue167StReadRawMap(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any)
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func issue167StWriteRawMap(path string, raw map[string]any) error {
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func issue167StRawReplacements(raw map[string]any) (map[string]string, bool) {
	value, exists := raw["replacements"]
	if !exists || value == nil {
		return nil, false
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, false
	}
	out := make(map[string]string)
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, false
	}
	return out, true
}

func issue167StStateReplacements(st State) (map[string]string, bool) {
	data, err := json.Marshal(st)
	if err != nil {
		return nil, false
	}
	raw := make(map[string]any)
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, false
	}
	return issue167StRawReplacements(raw)
}

func issue167StSeedRaw(version int64, replacements map[string]any) map[string]any {
	raw := map[string]any{
		"version": version,
		"worktrees": []any{map[string]any{
			"id": "wt-1", "name": "wt1", "path": "/synthetic/wt", "created_at": "2026-01-02T03:04:05Z",
		}},
		"instances": []any{map[string]any{
			"id": "cur-1", "worktree_id": "wt-1", "tag_id": "adhoc", "name": "current",
			"command": "synthetic-cmd", "cwd": "/synthetic/wt", "kind": "dsh-web", "status": "stopped",
			"created_at": "2026-01-02T03:04:05Z", "env": map[string]any{"SYNTHETIC": "value"},
			"kind_blob": map[string]any{"host": "127.0.0.1", "port": "18081"},
		}},
		"tab_order": map[string]any{"wt-1": []any{"cur-1"}},
	}
	if replacements != nil {
		raw["replacements"] = replacements
	}
	return raw
}

func TestIssue167FixtureStoreStateHarness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	raw := issue167StSeedRaw(3, nil)
	if err := issue167StWriteRawMap(path, raw); err != nil {
		t.Fatalf("raw seed write failed=%t", err != nil)
	}
	gotRaw, err := issue167StReadRawMap(path)
	if err != nil {
		t.Fatalf("raw seed read failed=%t", err != nil)
	}
	for _, key := range []string{"worktrees", "instances", "tab_order", "version"} {
		if _, ok := gotRaw[key]; !ok {
			t.Errorf("raw key %q missing", key)
		}
	}
	fs := FileStore{Path: path}
	st, err := fs.Load()
	if err != nil {
		t.Fatalf("FileStore.Load failed=%t", err != nil)
	}
	if st.Version != 3 || len(st.Worktrees) != 1 || len(st.Instances) != 1 || st.Instances[0].ID != "cur-1" {
		t.Fatalf("loaded state version=%d worktrees=%d instances=%d", st.Version, len(st.Worktrees), len(st.Instances))
	}
	if err := fs.SaveWithVersion(st, st.Version); err != nil {
		t.Fatalf("matching SaveWithVersion failed=%t", err != nil)
	}
	if err := fs.SaveWithVersion(st, 3); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("stale SaveWithVersion conflict=%t, want true", errors.Is(err, ErrVersionConflict))
	}
	gotRaw, err = issue167StReadRawMap(path)
	if err != nil || gotRaw["version"] != float64(4) {
		t.Fatalf("raw version=%v readable=%t, want 4/true", gotRaw["version"], err == nil)
	}
	legacy := issue167StLegacyState{}
	data, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(data, &legacy) != nil {
		t.Fatalf("legacy JSON round trip failed")
	}
	if legacy.Version != 3 || legacy.TabOrder["wt-1"][0] != "cur-1" {
		t.Fatalf("legacy fields version=%d order=%v", legacy.Version, legacy.TabOrder["wt-1"])
	}
}

// TestIssue167StoreReplacementsRoundTripAndVersionConflict covers PLAN §3.1 and §3.3.
// Contract owner: T16.
func TestIssue167StoreReplacementsRoundTripAndVersionConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	wantAliases := map[string]string{"old-1": "cur-1", "old-2": "cur-1"}
	raw := issue167StSeedRaw(3, map[string]any{"old-1": "cur-1", "old-2": "cur-1"})
	if err := issue167StWriteRawMap(path, raw); err != nil {
		t.Errorf("seed write failed=%t", err != nil)
		return
	}
	fs := FileStore{Path: path}
	st, err := fs.Load()
	if err != nil {
		t.Errorf("Load returned error=%t, want false", err != nil)
	}
	if len(st.Instances) != 1 || st.Instances[0].ID != "cur-1" {
		t.Errorf("aliases generated instance rows: count=%d, want only cur-1", len(st.Instances))
	}
	gotAliases, aliasesOK := issue167StStateReplacements(st)
	if !aliasesOK || !reflect.DeepEqual(gotAliases, wantAliases) {
		t.Errorf("loaded replacements=%v present=%t, want %v as string-only IDs", gotAliases, aliasesOK, wantAliases)
	}
	if err := fs.SaveWithVersion(st, st.Version); err != nil {
		t.Errorf("SaveWithVersion returned error=%t, want false", err != nil)
	}
	gotRaw, readErr := issue167StReadRawMap(path)
	gotAliases, aliasesOK = issue167StRawReplacements(gotRaw)
	if readErr != nil || gotRaw["version"] != float64(4) {
		t.Errorf("saved raw version=%v readable=%t, want 4/true", gotRaw["version"], readErr == nil)
	}
	if !aliasesOK || !reflect.DeepEqual(gotAliases, wantAliases) {
		t.Errorf("SaveWithVersion replacements=%v present=%t, want complete %v", gotAliases, aliasesOK, wantAliases)
	}
	if instances, ok := gotRaw["instances"].([]any); !ok || len(instances) != 1 {
		t.Errorf("saved instance row count type=%T, want one current row", gotRaw["instances"])
	}

	stA, errA := fs.Load()
	stB, errB := fs.Load()
	if errA != nil || errB != nil || len(stA.Instances) != 1 {
		t.Errorf("two snapshot loads errors=(%t,%t) firstRows=%d, want false/false/one", errA != nil, errB != nil, len(stA.Instances))
		return
	}
	stA.Instances[0].Name = "newer-current-name"
	if err := fs.SaveWithVersion(stA, stA.Version); err != nil {
		t.Errorf("first snapshot save returned error=%t, want false", err != nil)
	}
	if err := fs.SaveWithVersion(stB, stB.Version); !errors.Is(err, ErrVersionConflict) {
		t.Errorf("stale snapshot save conflict=%t, want true", errors.Is(err, ErrVersionConflict))
	}
	gotRaw, readErr = issue167StReadRawMap(path)
	gotAliases, aliasesOK = issue167StRawReplacements(gotRaw)
	if readErr != nil || gotRaw["version"] != float64(5) {
		t.Errorf("version after stale save=%v readable=%t, want 5/true", gotRaw["version"], readErr == nil)
	}
	if !aliasesOK || !reflect.DeepEqual(gotAliases, wantAliases) {
		t.Errorf("stale save damaged replacements=%v present=%t, want %v", gotAliases, aliasesOK, wantAliases)
	}

	emptyPath := filepath.Join(t.TempDir(), "state.json")
	if err := issue167StWriteRawMap(emptyPath, issue167StSeedRaw(0, nil)); err != nil {
		t.Errorf("empty-alias seed write failed=%t", err != nil)
		return
	}
	emptyFS := FileStore{Path: emptyPath}
	emptyState, err := emptyFS.Load()
	if err != nil {
		t.Errorf("old JSON Load returned error=%t, want false", err != nil)
	}
	if err := emptyFS.SaveWithVersion(emptyState, emptyState.Version); err != nil {
		t.Errorf("empty-alias save returned error=%t, want false", err != nil)
	}
	emptyRaw, readErr := issue167StReadRawMap(emptyPath)
	if aliases, present := issue167StRawReplacements(emptyRaw); present && len(aliases) != 0 {
		t.Errorf("empty replacements=%v, want omitted or empty object", aliases)
	}
	if instances, ok := emptyRaw["instances"].([]any); readErr != nil || !ok || len(instances) != 1 {
		t.Errorf("empty-alias round trip instance rows type=%T readable=%t, want one", emptyRaw["instances"], readErr == nil)
	}
}

// TestIssue167StoreOldJSONLoadAndOldBinaryDowngrade covers PLAN §3.1 rule 5.
// Contract owner: T16.
func TestIssue167StoreOldJSONLoadAndOldBinaryDowngrade(t *testing.T) {
	oldPath := filepath.Join(t.TempDir(), "state.json")
	if err := issue167StWriteRawMap(oldPath, issue167StSeedRaw(2, nil)); err != nil {
		t.Errorf("old JSON write failed=%t", err != nil)
		return
	}
	oldFS := FileStore{Path: oldPath}
	oldState, err := oldFS.Load()
	if err != nil {
		t.Errorf("old JSON Load returned error=%t, want false", err != nil)
	}
	if len(oldState.Instances) != 1 || oldState.Instances[0].ID != "cur-1" {
		t.Errorf("old JSON instances=%d, want one cur-1", len(oldState.Instances))
	}
	if err := oldFS.SaveWithVersion(oldState, oldState.Version); err != nil {
		t.Errorf("old JSON SaveWithVersion returned error=%t, want false", err != nil)
	}

	newRaw := issue167StSeedRaw(7, map[string]any{"old-a": "cur-1", "old-b": "cur-1"})
	newPath := filepath.Join(t.TempDir(), "state.json")
	if err := issue167StWriteRawMap(newPath, newRaw); err != nil {
		t.Errorf("new JSON write failed=%t", err != nil)
		return
	}
	data, err := os.ReadFile(newPath)
	if err != nil {
		t.Errorf("new JSON read failed=%t", err != nil)
		return
	}
	legacy := issue167StLegacyState{}
	if err := json.Unmarshal(data, &legacy); err != nil {
		t.Errorf("legacy binary decode failed=%t", err != nil)
	}
	if len(legacy.Instances) != 1 || legacy.Instances[0].ID != "cur-1" {
		t.Errorf("old binary sees instance rows=%d, want exactly cur-1 and no aliases", len(legacy.Instances))
	}
	for _, id := range legacy.TabOrder["wt-1"] {
		if id == "old-a" || id == "old-b" {
			t.Errorf("old binary tab_order contains alias %q", id)
		}
	}
	legacyData, err := json.Marshal(legacy)
	if err != nil {
		t.Errorf("legacy binary encode failed=%t", err != nil)
	}
	downgradedPath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(downgradedPath, legacyData, 0o600); err != nil {
		t.Errorf("legacy binary write failed=%t", err != nil)
		return
	}
	downgraded, err := (FileStore{Path: downgradedPath}).Load()
	if err != nil || len(downgraded.Instances) != 1 || downgraded.Instances[0].ID != "cur-1" {
		t.Errorf("downgraded state readable=%t instances=%d, want true/one cur-1", err == nil, len(downgraded.Instances))
	}

	var decoded State
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Errorf("new State decode failed=%t", err != nil)
	}
	persistPath := filepath.Join(t.TempDir(), "state.json")
	if err := (FileStore{Path: persistPath}).Save(decoded); err != nil {
		t.Errorf("new State Save returned error=%t, want false", err != nil)
	}
	persistedRaw, readErr := issue167StReadRawMap(persistPath)
	aliases, aliasesOK := issue167StRawReplacements(persistedRaw)
	wantAliases := map[string]string{"old-a": "cur-1", "old-b": "cur-1"}
	if readErr != nil || !aliasesOK || !reflect.DeepEqual(aliases, wantAliases) {
		t.Errorf("persisted replacements=%v present=%t readable=%t, want %v", aliases, aliasesOK, readErr == nil, wantAliases)
	}
	instances, instancesOK := persistedRaw["instances"].([]any)
	if !instancesOK || len(instances) != 1 {
		t.Errorf("persisted instances type=%T count=%d, want one current row", persistedRaw["instances"], len(instances))
	} else if row, ok := instances[0].(map[string]any); !ok || row["id"] != "cur-1" {
		t.Errorf("persisted instance id=%v, want cur-1 without alias tombstones", row["id"])
	}
}
