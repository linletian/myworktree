package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

// All tests below are isolated: the config root is redirected to t.TempDir()
// through the test-only seam, and no token value is ever printed by t.Log or
// asserted as a whole string in a failure message.

// testDaemonID returns a deterministic, valid 64-char lowercase hex ID.
func testDaemonID(n byte) string {
	return strings.Repeat(fmt.Sprintf("%02x", n), 32)
}

// isolateProcessAuth redirects the process-auth config root into a temp dir and
// returns that root (the base, i.e. what os.UserConfigDir() would return).
func isolateProcessAuth(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	restore := SetProcessAuthConfigDirForTest(func() (string, error) {
		return root, nil
	})
	t.Cleanup(restore)
	return root
}

func processAuthDirOf(root string) string {
	return filepath.Join(root, "myworktree", "auth")
}

// assertCleanErr fails if the error text echoes the daemon ID, a token value or
// any part of the resolved local path.
func assertCleanErr(t *testing.T, err error, id string, secrets ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	msg := err.Error()
	if id != "" && strings.Contains(msg, id) {
		t.Fatalf("error text must not echo the daemon id")
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(msg, s) {
			t.Fatalf("error text must not echo a secret value")
		}
	}
}

func mustStatPerm(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat failed: %v", err)
	}
	return info.Mode().Perm()
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir failed: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// --- daemon ID and path shape ---------------------------------------------

func TestValidateDaemonID_Matrix(t *testing.T) {
	valid := []string{
		testDaemonID(0x0a),
		strings.Repeat("0", 64),
		strings.Repeat("f", 64),
	}
	invalid := []string{
		"",
		".",
		"..",
		".hidden",
		"/etc/passwd",
		testDaemonID(0x0a) + "/",
		testDaemonID(0x0a) + "/../../escape",
		".." + string(filepath.Separator) + "..",
		"a/b",
		`a\b`,
		strings.Repeat("0", 63),       // too short
		strings.Repeat("0", 65),       // too long
		strings.Repeat("F", 64),       // uppercase
		strings.Repeat("g", 64),       // non hex
		strings.Repeat("0", 63) + "g", // non hex tail
		strings.Repeat("0", 32) + "-" + strings.Repeat("0", 31),
		" " + strings.Repeat("0", 63),   // leading whitespace
		strings.Repeat("0", 63) + " ",   // trailing whitespace
		strings.Repeat("0", 62) + "\n0", // embedded newline
		strings.Repeat("0", 64) + "\n",  // trailing newline
		"\t" + strings.Repeat("0", 64),
		"\x00" + strings.Repeat("0", 63),
		"0x" + strings.Repeat("0", 62),
		"auth.json",
		"fake-token-value",
	}
	for _, id := range valid {
		if err := ValidateDaemonID(id); err != nil {
			t.Fatalf("expected valid id of length %d, got %v", len(id), err)
		}
	}
	for _, id := range invalid {
		err := ValidateDaemonID(id)
		assertCleanErr(t, err, "", id)
		if !errors.Is(err, ErrProcessAuthDaemonID) {
			t.Fatalf("expected ErrProcessAuthDaemonID for length %d input, got %v", len(id), err)
		}
	}
}

func TestProcessAuthPath_EscapeMatrix(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)

	id := testDaemonID(0x0a)
	path, err := ProcessAuthPath(id)
	if err != nil {
		t.Fatalf("expected a path, got %v", err)
	}
	want := filepath.Join(dir, id+".json")
	if path != want {
		t.Fatal("path does not have the fixed <base>/myworktree/auth/<id>.json shape")
	}
	if filepath.Base(path) != id+".json" {
		t.Fatal("file name must be exactly <daemonID>.json")
	}
	if strings.ContainsRune(strings.TrimPrefix(path, dir+string(os.PathSeparator)), os.PathSeparator) {
		t.Fatal("file name must not contain separators")
	}

	for _, bad := range []string{"", ".", "..", "a/b", id + "/x", id + string(filepath.Separator), strings.Repeat("0", 65), strings.Repeat("A", 64)} {
		p, err := ProcessAuthPath(bad)
		assertCleanErr(t, err, "", bad)
		if p != "" {
			t.Fatal("no path may be returned for an invalid id")
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("ProcessAuthPath must not create any directory")
		}
	}
}

func TestProcessAuthPath_ConfigDirError(t *testing.T) {
	restore := SetProcessAuthConfigDirForTest(func() (string, error) {
		return "", errors.New("synthetic: $XDG_CONFIG_HOME is not absolute: /secret/home/linletian")
	})
	defer restore()
	id := testDaemonID(0x0a)
	if _, err := ProcessAuthPath(id); !errors.Is(err, ErrProcessAuthConfigDir) {
		t.Fatalf("expected ErrProcessAuthConfigDir, got %v", err)
	} else {
		assertCleanErr(t, err, id, "/secret/home/linletian")
	}
	got, err := LoadProcessAuth(id)
	if got != "" || !errors.Is(err, ErrProcessAuthConfigDir) {
		t.Fatalf("expected config dir error from Load, got %q %v", got, err)
	}
	if err := SaveProcessAuth(id, "fake-token-value"); !errors.Is(err, ErrProcessAuthConfigDir) {
		t.Fatalf("expected config dir error from Save, got %v", err)
	}
	if err := DeleteProcessAuth(id); !errors.Is(err, ErrProcessAuthConfigDir) {
		t.Fatalf("expected config dir error from Delete, got %v", err)
	}
}

// --- Load: read-only, never creates or repairs ----------------------------

func TestLoadProcessAuth_MissingDirAndFile(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	id := testDaemonID(0x01)

	got, err := LoadProcessAuth(id)
	assertCleanErr(t, err, id)
	if got != "" || !errors.Is(err, ErrProcessAuthDirMissing) {
		t.Fatalf("expected ErrProcessAuthDirMissing, got %q %v", got, err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Load must not create the auth directory")
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err = LoadProcessAuth(id)
	assertCleanErr(t, err, id)
	if !errors.Is(err, ErrProcessAuthFileMissing) {
		t.Fatalf("expected ErrProcessAuthFileMissing, got %v", err)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("auth dir must still exist: %v", err)
	}
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatal("Load must not create a token file")
	}
}

func TestLoadProcessAuth_CorruptJSON(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	id := testDaemonID(0x02)
	path := filepath.Join(dir, id+".json")

	for _, body := range []string{"", "   ", "not json", "{", "null", "[]", `"plain string"`,
		`{}`, `{"other_key":"fake-token-value"}`, `{"auth_token":null}`, `{"auth_token":42}`,
		`{"auth_token":"fake-token-value"} trailing`, `{"auth_token":`} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadProcessAuth(id)
		if !errors.Is(err, ErrProcessAuthParse) {
			t.Fatalf("expected ErrProcessAuthParse for a damaged body, got %q %v", got, err)
		}
		assertCleanErr(t, err, id, "fake-token-value")
		if got != "" {
			t.Fatal("a damaged file must not yield a token")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != body {
			t.Fatal("Load must not rewrite a damaged file")
		}
	}
}

func TestLoadProcessAuth_ValidEmptyAndRawToken(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	id := testDaemonID(0x03)
	path := filepath.Join(dir, id+".json")

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"auth_token":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProcessAuth(id)
	if err != nil || got != "" {
		t.Fatalf("expected a legitimate empty token, got %q %v", got, err)
	}

	// Original string must survive verbatim, whitespace included.
	for _, token := range []string{
		"  padded fake token\t",
		"\nfake-token-value\n",
		`quote"and\back'`,
		"ключ-中-🙂",
		"a1b2c3d4e5f60718293a4b5c6d7e8f90",
		"{\",}",
	} {
		data, err := json.Marshal(processAuthDoc{AuthToken: token})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadProcessAuth(id)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		if got != token {
			t.Fatalf("token round trip mismatch (len %d vs %d)", len(got), len(token))
		}
	}
}

func TestLoadProcessAuth_DirPermsReportedNotFixed(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x04)
	token := "fake-token-value"
	// The cases below deliberately leave the auth dir non-writable, so restore
	// a writable mode for t.TempDir cleanup.
	t.Cleanup(func() { _ = os.Chmod(processAuthDirOf(root), 0o700) })

	if err := SaveProcessAuth(id, token); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	dir := processAuthDirOf(root)
	for _, mode := range []os.FileMode{0o755, 0o770, 0o707, 0o733} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		got, err := LoadProcessAuth(id)
		assertCleanErr(t, err, id, token)
		if got != "" || !errors.Is(err, ErrProcessAuthDirPerms) {
			t.Fatalf("expected ErrProcessAuthDirPerms, got %q %v", got, err)
		}
		if got := mustStatPerm(t, dir); got != mode {
			t.Fatalf("Load must not chmod the directory: mode changed to %o", got)
		}
	}
	// A compliant 0500 directory (no group/other bits) is accepted.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProcessAuth(id); err != nil {
		t.Fatalf("expected a no-group/other-bits directory to load, got %v", err)
	}
}

func TestLoadProcessAuth_FilePerms(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x05)
	token := "fake-token-value"
	if err := SaveProcessAuth(id, token); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	path := filepath.Join(processAuthDirOf(root), id+".json")
	for _, mode := range []os.FileMode{0o644, 0o640, 0o606, 0o666, 0o400, 0o700, 0o444} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		got, err := LoadProcessAuth(id)
		assertCleanErr(t, err, id, token)
		if got != "" || !errors.Is(err, ErrProcessAuthFilePerms) {
			t.Fatalf("expected ErrProcessAuthFilePerms for mode %o, got %q %v", mode, got, err)
		}
		if got := mustStatPerm(t, path); got != mode {
			t.Fatalf("Load must not chmod the token file: mode changed to %o", got)
		}
	}
}

func TestLoadProcessAuth_SymlinkedDir(t *testing.T) {
	root := isolateProcessAuth(t)
	realDir := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "myworktree"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, processAuthDirOf(root)); err != nil {
		t.Fatal(err)
	}
	id := testDaemonID(0x06)
	got, err := LoadProcessAuth(id)
	assertCleanErr(t, err, id)
	if got != "" || !errors.Is(err, ErrProcessAuthDirInvalid) {
		t.Fatalf("expected ErrProcessAuthDirInvalid, got %q %v", got, err)
	}
	if err := SaveProcessAuth(id, "fake-token-value"); !errors.Is(err, ErrProcessAuthDirInvalid) {
		t.Fatalf("expected Save to reject a symlinked auth dir, got %v", err)
	}
	if err := DeleteProcessAuth(id); !errors.Is(err, ErrProcessAuthDirInvalid) {
		t.Fatalf("expected Delete to reject a symlinked auth dir, got %v", err)
	}
	if names := dirNames(t, realDir); len(names) != 0 {
		t.Fatal("the symlink target directory must stay untouched")
	}
}

func TestLoadSaveDelete_SymlinkedTarget(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x07)
	dir := processAuthDirOf(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.json")
	if err := os.WriteFile(outside, []byte(`{"auth_token":"fake-outside-value"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".json")
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}

	got, err := LoadProcessAuth(id)
	assertCleanErr(t, err, id, "fake-outside-value")
	if got != "" || !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("expected ErrProcessAuthFileType, got %q %v", got, err)
	}
	if err := SaveProcessAuth(id, "fake-token-value"); !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("Save must reject a symlinked target, got %v", err)
	}
	if err := DeleteProcessAuth(id); !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("Delete must reject a symlinked target, got %v", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("the rejected symlink must remain in place")
	}
	data, err := os.ReadFile(outside)
	if err != nil || !strings.Contains(string(data), "fake-outside-value") {
		t.Fatal("the symlink target file must be untouched")
	}
}

func TestLoadSaveDelete_NonRegularTarget(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x08)
	dir := processAuthDirOf(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatalf("fifo setup failed: %v", err)
	}

	got, err := LoadProcessAuth(id)
	assertCleanErr(t, err, id)
	if got != "" || !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("expected ErrProcessAuthFileType, got %q %v", got, err)
	}
	if err := SaveProcessAuth(id, "fake-token-value"); !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("Save must reject a fifo target, got %v", err)
	}
	if err := DeleteProcessAuth(id); !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("Delete must reject a fifo target, got %v", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("the rejected fifo must remain in place")
	}
}

func TestSaveDelete_AuthDirIsRegularFile(t *testing.T) {
	root := isolateProcessAuth(t)
	if err := os.MkdirAll(filepath.Join(root, "myworktree"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(processAuthDirOf(root), []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := testDaemonID(0x09)
	if _, err := LoadProcessAuth(id); !errors.Is(err, ErrProcessAuthDirInvalid) {
		t.Fatalf("expected ErrProcessAuthDirInvalid, got %v", err)
	}
	if err := SaveProcessAuth(id, "fake-token-value"); !errors.Is(err, ErrProcessAuthDirInvalid) {
		t.Fatalf("expected Save to reject a non-directory auth path, got %v", err)
	}
	if err := DeleteProcessAuth(id); !errors.Is(err, ErrProcessAuthDirInvalid) {
		t.Fatalf("expected Delete to reject a non-directory auth path, got %v", err)
	}
}

func TestSave_TargetIsDirectory(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x0a)
	dir := processAuthDirOf(root)
	if err := os.MkdirAll(filepath.Join(dir, id+".json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := SaveProcessAuth(id, "fake-token-value"); !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("Save must reject a directory target, got %v", err)
	}
	if err := DeleteProcessAuth(id); !errors.Is(err, ErrProcessAuthFileType) {
		t.Fatalf("Delete must never remove a directory, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, id+".json")); err != nil {
		t.Fatal("the directory must remain")
	}
}

// --- Save: creation, tightening, atomic write -----------------------------

func TestSaveProcessAuth_CreatesDir0700(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x0b)
	if err := SaveProcessAuth(id, "fake-token-value"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	dir := processAuthDirOf(root)
	if got := mustStatPerm(t, dir); got != 0o700 {
		t.Fatalf("auth dir mode = %o, want 0700", got)
	}
	if got := mustStatPerm(t, filepath.Join(root, "myworktree")); got != 0o700 {
		t.Fatalf("myworktree dir mode = %o, want 0700", got)
	}
	path := filepath.Join(dir, id+".json")
	if got := mustStatPerm(t, path); got != 0o600 {
		t.Fatalf("token file mode = %o, want 0600", got)
	}
	if names := dirNames(t, dir); len(names) != 1 || names[0] != id+".json" {
		t.Fatal("Save must leave only the token file behind")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), `{"auth_token":`) || !strings.HasSuffix(string(data), "}") {
		t.Fatal("token file must contain only the auth_token key as compact JSON")
	}
	got, err := LoadProcessAuth(id)
	if err != nil || got != "fake-token-value" {
		t.Fatal("round trip after Save failed")
	}
}

func TestSaveProcessAuth_TightensPreexistingWideDir(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := testDaemonID(0x0c)
	if err := SaveProcessAuth(id, "fake-token-value"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if got := mustStatPerm(t, dir); got != 0o700 {
		t.Fatalf("Save must tighten a pre-existing 0755 auth dir, got %o", got)
	}
	if _, err := LoadProcessAuth(id); err != nil {
		t.Fatalf("Load after tightening failed: %v", err)
	}
}

func TestSaveProcessAuth_RejectsWhenTighteningFails(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := processAuthChmod
	processAuthChmod = func(string, os.FileMode) error { return errors.New("synthetic chmod failure") }
	defer func() { processAuthChmod = old }()

	id := testDaemonID(0x0d)
	err := SaveProcessAuth(id, "fake-token-value")
	assertCleanErr(t, err, id)
	if !errors.Is(err, ErrProcessAuthIO) {
		t.Fatalf("expected ErrProcessAuthIO on chmod failure, got %v", err)
	}
	if got := mustStatPerm(t, dir); got != 0o755 {
		t.Fatalf("auth dir mode changed to %o", got)
	}
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatal("a rejected Save must leave no token or temp file")
	}
}

func TestSaveProcessAuth_AtomicOverwriteKeepsOneFile(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x0e)
	for _, token := range []string{"fake-token-first", "fake-token-second", "  padded fake token\t", ""} {
		if err := SaveProcessAuth(id, token); err != nil {
			t.Fatalf("Save failed: %v", err)
		}
		got, err := LoadProcessAuth(id)
		if err != nil || got != token {
			t.Fatal("round trip after Save failed")
		}
		dir := processAuthDirOf(root)
		if names := dirNames(t, dir); len(names) != 1 {
			t.Fatalf("expected exactly one entry in the auth dir, got %d", len(names))
		}
		if got := mustStatPerm(t, filepath.Join(dir, id+".json")); got != 0o600 {
			t.Fatalf("token file mode = %o, want 0600", got)
		}
		if got := mustStatPerm(t, dir); got != 0o700 {
			t.Fatalf("auth dir mode = %o, want 0700", got)
		}
	}
}

func TestSaveProcessAuth_EmptyTokenKeepsFile(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x0f)
	if err := SaveProcessAuth(id, "fake-token-value"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if err := SaveProcessAuth(id, ""); err != nil {
		t.Fatalf("Save of an empty token failed: %v", err)
	}
	path := filepath.Join(processAuthDirOf(root), id+".json")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal("a cleared token must keep the file")
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("cleared token file mode = %v", info.Mode())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"auth_token":""}` {
		t.Fatal("a cleared token must be a valid JSON object with an empty auth_token")
	}
	got, err := LoadProcessAuth(id)
	if err != nil || got != "" {
		t.Fatalf("expected a legitimate empty token, got %q %v", got, err)
	}
}

func TestSaveProcessAuth_RenameFailureCleansTemp(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x10)
	if err := SaveProcessAuth(id, "fake-token-first"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	dir := processAuthDirOf(root)
	before := dirNames(t, dir)

	old := processAuthRename
	processAuthRename = func(string, string) error { return errors.New("synthetic rename failure") }
	defer func() { processAuthRename = old }()

	err := SaveProcessAuth(id, "fake-token-second")
	assertCleanErr(t, err, id)
	if !errors.Is(err, ErrProcessAuthIO) {
		t.Fatalf("expected ErrProcessAuthIO on rename failure, got %v", err)
	}
	if after := dirNames(t, dir); len(after) != len(before) {
		t.Fatalf("a failed Save must clean its temp file, dir entries changed to %d", len(after))
	}
	got, err := LoadProcessAuth(id)
	if err != nil || got != "fake-token-first" {
		t.Fatal("a failed Save must leave the previous token intact")
	}
	if got := mustStatPerm(t, filepath.Join(dir, id+".json")); got != 0o600 {
		t.Fatalf("token file mode = %o, want 0600", got)
	}
}

func TestProcessAuthTemp_UniqueAndNonColliding(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id := testDaemonID(0x11)

	seen := map[string]bool{}
	var files []*os.File
	for i := 0; i < 5; i++ {
		name := processAuthTempName(id)
		if seen[name] {
			t.Fatal("temp file names must be unique")
		}
		seen[name] = true
		if strings.HasSuffix(name, processAuthFileExt) {
			t.Fatal("a temp file must never look like a token file")
		}
		if filepath.Base(name) == id+processAuthFileExt {
			t.Fatal("a temp file must not collide with the token file name")
		}
		f, err := createProcessAuthTemp(dir, id)
		if err != nil {
			t.Fatalf("temp creation failed: %v", err)
		}
		files = append(files, f)
	}
	for _, f := range files {
		if got := mustStatPerm(t, f.Name()); got != 0o600 {
			t.Fatalf("temp file mode = %o, want 0600", got)
		}
		if filepath.Dir(f.Name()) != dir {
			t.Fatal("temp file must live in the token directory")
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	// O_CREATE|O_EXCL must refuse to reuse an existing temp name.
	if _, err := os.OpenFile(files[0].Name(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); !errors.Is(err, os.ErrExist) {
		t.Fatal("O_EXCL must reject an existing temp file")
	}
	for _, f := range files {
		if err := os.Remove(f.Name()); err != nil {
			t.Fatal(err)
		}
	}
	if names := dirNames(t, dir); len(names) != 0 {
		t.Fatal("expected the auth dir to be empty again")
	}
}

func TestSaveProcessAuth_InvalidIDCreatesNothing(t *testing.T) {
	root := isolateProcessAuth(t)
	for _, bad := range []string{"", ".", "..", "deadbeef", strings.Repeat("0", 64) + "0"} {
		if err := SaveProcessAuth(bad, "fake-token-value"); !errors.Is(err, ErrProcessAuthDaemonID) {
			t.Fatalf("expected ErrProcessAuthDaemonID, got %v", err)
		}
		if _, err := os.Lstat(processAuthDirOf(root)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("a rejected Save must not create the auth directory")
		}
	}
}

// --- Delete: only its own file --------------------------------------------

func TestDeleteProcessAuth_OnlyOwnFile(t *testing.T) {
	root := isolateProcessAuth(t)
	dir := processAuthDirOf(root)
	a, b := testDaemonID(0x12), testDaemonID(0x13)
	if err := SaveProcessAuth(a, "fake-token-a"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if err := SaveProcessAuth(b, "fake-token-b"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if err := SaveProcessAuth(testDaemonID(0x14), ""); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if err := DeleteProcessAuth(a); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, a+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the deleted token file must be gone")
	}
	if got, err := LoadProcessAuth(b); err != nil || got != "fake-token-b" {
		t.Fatal("another daemon's token must be unaffected")
	}
	if got, err := LoadProcessAuth(testDaemonID(0x14)); err != nil || got != "" {
		t.Fatal("another daemon's cleared token must be unaffected")
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Fatal("Delete must not remove the auth directory")
	}
	if names := dirNames(t, dir); len(names) != 2 {
		t.Fatalf("Delete must remove exactly one file, got %d entries", len(names))
	}
	// Idempotent: deleting twice is not an error, and a missing auth dir is
	// reported as success (nothing of ours to clean up).
	if err := DeleteProcessAuth(a); err != nil {
		t.Fatalf("expected an idempotent second Delete, got %v", err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := DeleteProcessAuth(a); err != nil {
		t.Fatalf("expected Delete with a missing auth dir to be a no-op, got %v", err)
	}
}

// --- error text hygiene ---------------------------------------------------

func TestProcessAuthErrors_NeverEchoIdentityOrPaths(t *testing.T) {
	root := isolateProcessAuth(t)
	id := testDaemonID(0x15)
	token := "fake-token-value-1234567890abcdef"

	var failures []error
	failures = append(failures, ValidateDaemonID(".."))
	if _, err := ProcessAuthPath(id + "/escape"); err != nil {
		failures = append(failures, err)
	}
	if _, err := LoadProcessAuth(id); err != nil {
		failures = append(failures, err)
	}
	if err := SaveProcessAuth(id, token); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	dir := processAuthDirOf(root)
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProcessAuth(id); err != nil {
		failures = append(failures, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".json")
	if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProcessAuth(id); err != nil {
		failures = append(failures, err)
	}

	for _, err := range failures {
		msg := err.Error()
		if strings.Contains(msg, id) || strings.Contains(msg, token) ||
			strings.Contains(msg, root) || strings.Contains(msg, "myworktree") {
			t.Fatal("an error message leaked an id, a token or a path")
		}
	}
}
