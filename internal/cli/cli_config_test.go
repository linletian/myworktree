package cli

// T14 tests for the instance-addressed config auth commands (PLAN §2.3
// 第 2/3 条, §6.B/C, §7.1 "CLI 寻址"). Everything runs against a redirected
// base config dir (config.SetProcessAuthConfigDirForTest) and a redirected
// legacy global auth.json (config.SetPathForTest), both under t.TempDir():
// no real ~/.config is ever read or written. All tokens are fixed fake
// values; only the sanctioned complete-token outputs (get-auth --reveal and
// regen) may assert a full value in output.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"myworktree/internal/config"
)

// cfgIDA/cfgIDB are valid 64-lowercase-hex stand-in daemon IDs.
var (
	cfgIDAA = strings.Repeat("a1", 32)
	cfgIDBB = strings.Repeat("b2", 32)
)

// setupConfigSandbox redirects BOTH the per-process auth store base and the
// legacy global auth.json into one fresh temp root, so tests can prove that
// per-instance operations never touch the legacy file.
func setupConfigSandbox(t *testing.T) (root, legacyPath string) {
	t.Helper()
	root = t.TempDir()
	restoreProc := config.SetProcessAuthConfigDirForTest(func() (string, error) {
		return root, nil
	})
	t.Cleanup(restoreProc)
	legacyPath = filepath.Join(root, "myworktree", "auth.json")
	restoreLegacy := config.SetPathForTest(func() (string, error) {
		return legacyPath, nil
	})
	t.Cleanup(restoreLegacy)
	return root, legacyPath
}

// seedLegacy writes a sentinel legacy auth.json and returns its bytes and
// mtime so a later step can prove the file was not touched.
func seedLegacy(t *testing.T, path string) ([]byte, time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir legacy dir: %v", err)
	}
	data := []byte(`{"auth_token":"legacy-global-token-value","log_buffer_bytes":200}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat legacy: %v", err)
	}
	return data, st.ModTime()
}

func assertUnchangedFile(t *testing.T, path string, want []byte, wantMod time.Time, label string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", label, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s content changed: got %q", label, got)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", label, err)
	}
	if !st.ModTime().Equal(wantMod) {
		t.Fatalf("%s mtime changed: was %v now %v", label, wantMod, st.ModTime())
	}
}

func mustProcessPath(t *testing.T, id string) string {
	t.Helper()
	p, err := config.ProcessAuthPath(id)
	if err != nil {
		t.Fatalf("ProcessAuthPath: %v", err)
	}
	return p
}

// injectSecrets swaps the unexported hidden-input seam (readSecretInput) so
// set-auth can be driven without a TTY. Production wiring (term.ReadPassword)
// is untouched.
func injectSecrets(t *testing.T, values ...string) {
	t.Helper()
	old := readSecretInput
	queue := append([]string(nil), values...)
	i := 0
	readSecretInput = func() (string, error) {
		if i >= len(queue) {
			return "", errors.New("test: no more queued secrets")
		}
		v := queue[i]
		i++
		fmt.Println()
		return v, nil
	}
	t.Cleanup(func() { readSecretInput = old })
}

// fileMode returns the permission bits of path, failing the test if absent.
func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return st.Mode().Perm()
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	return strings.TrimLeft(s, "0123456789abcdef") == ""
}

// TestConfigAuthFlagMatrix is the table-driven usage gate for ALL four
// subcommands: missing, repeated, empty, malformed and path-like
// --instance values, unknown flags, stray positionals and --reveal outside
// get-auth are every one a returned error. No usage error may echo the
// offending value (it could be a local path with an account name), and none
// of the attempts may create or modify any file.
func TestConfigAuthFlagMatrix(t *testing.T) {
	root, legacyPath := setupConfigSandbox(t)
	seedLegacy(t, legacyPath)
	if err := config.SaveProcessAuth(cfgIDBB, "other-daemon-token"); err != nil {
		t.Fatalf("seed B: %v", err)
	}

	bad := []struct {
		name  string
		args  []string // arguments after the subcommand
		value string   // an instance-shaped value that must never be echoed
	}{
		{"missing", nil, ""},
		{"missing value", []string{"--instance"}, cfgIDAA},
		{"empty separated", []string{"--instance", ""}, ""},
		{"empty equals", []string{"--instance="}, ""},
		{"short id", []string{"--instance", "abc123"}, "abc123"},
		{"uppercase id", []string{"--instance", strings.ToUpper(cfgIDAA)}, strings.ToUpper(cfgIDAA)},
		{"dotdot", []string{"--instance", ".."}, ".."},
		{"relative path id", []string{"--instance", "../" + cfgIDAA}, "../" + cfgIDAA},
		{"absolute path id", []string{"--instance", filepath.Join(root, cfgIDAA)}, filepath.Join(root, cfgIDAA)},
		{"duplicate separated", []string{"--instance", cfgIDAA, "--instance", cfgIDBB}, cfgIDBB},
		{"duplicate mixed", []string{"--instance=" + cfgIDAA, "-instance", cfgIDBB}, cfgIDBB},
		{"duplicate equals", []string{"--instance=" + cfgIDAA, "--instance=" + cfgIDBB}, cfgIDBB},
		{"unknown flag", []string{"--bogus", cfgIDAA}, cfgIDAA},
		{"positional only", []string{cfgIDAA}, cfgIDAA},
		{"extra positional", []string{"--instance", cfgIDAA, cfgIDAA}, cfgIDAA},
		{"reveal alone", []string{"--reveal"}, ""},
	}
	for _, sub := range []string{"get-auth", "set-auth", "clear-auth", "regen"} {
		for _, c := range bad {
			err := configCmd(nil, append([]string{sub}, c.args...))
			if err == nil {
				t.Fatalf("%s %v: must be a usage error, got nil", sub, c.name)
			}
			if c.value != "" && strings.Contains(err.Error(), c.value) {
				t.Fatalf("%s %s: usage error echoes the rejected value: %v", sub, c.name, err)
			}
		}
		// --reveal is only accepted by get-auth; elsewhere it is an unknown
		// flag error, in either flag order.
		for _, args := range [][]string{
			{"--instance", cfgIDAA, "--reveal"},
			{"--reveal", "--instance", cfgIDAA},
		} {
			if err := configCmd(nil, append([]string{sub}, args...)); err == nil {
				t.Fatalf("%s must reject --reveal, got nil for %v", sub, args)
			}
		}
	}

	// Nothing above may create or modify a file for the addressed targets:
	// the pre-seeded B file is the ONLY entry in the auth dir (the dir
	// itself predates the matrix because the seed created it) and A has no
	// file at all.
	entries, err := os.ReadDir(filepath.Join(root, "myworktree", "auth"))
	if err != nil {
		t.Fatalf("auth dir should exist from the B seed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != cfgIDBB+".json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("usage errors created files, auth dir holds %v", names)
	}
	if _, err := os.Stat(filepath.Join(root, "myworktree", "auth", cfgIDAA+".json")); !os.IsNotExist(err) {
		t.Fatalf("addressed target A must have no file, stat err=%v", err)
	}
	gotB, err := config.LoadProcessAuth(cfgIDBB)
	if err != nil || gotB != "other-daemon-token" {
		t.Fatalf("other daemon file changed during matrix: token=%q err=%v", gotB, err)
	}
}

// TestConfigMissingInstanceExitCode pins the Run-level consequence of the
// usage gate: `mw config get-auth` without --instance exits non-zero.
func TestConfigMissingInstanceExitCode(t *testing.T) {
	setupConfigSandbox(t)
	out := captureStdout(t)
	code := Run([]string{"mw", "config", "get-auth"}, log.New(io.Discard, "", 0))
	out()
	if code == 0 {
		t.Fatal("missing --instance must exit non-zero")
	}
}

// TestConfigUnknownSubcommandIsStaticError pins review P2-A3/F-02: an
// unknown config subcommand is a returned error whose text is fully static —
// the subcommand itself may be a path or contain an account name, so neither
// the returned error, stdout, nor the Run logger may echo it — and it
// touches no file or directory.
func TestConfigUnknownSubcommandIsStaticError(t *testing.T) {
	root, _ := setupConfigSandbox(t)
	sentinel := "SECRET-SUBCOMMAND/with/some/path-style/value"

	err := configCmd(nil, []string{sentinel})
	if err == nil {
		t.Fatal("unknown config subcommand must return an error")
	}
	if strings.Contains(err.Error(), sentinel) || strings.Contains(err.Error(), "SECRET-SUBCOMMAND") {
		t.Fatalf("error echoes the unknown subcommand: %v", err)
	}

	var logBuf bytes.Buffer
	out := captureStdout(t)
	code := Run([]string{"mw", "config", sentinel}, log.New(&logBuf, "", 0))
	stdout := out()
	if code == 0 {
		t.Fatal("unknown config subcommand must exit non-zero")
	}
	if strings.Contains(stdout, "SECRET") || strings.Contains(logBuf.String(), "SECRET") {
		t.Fatalf("unknown subcommand echoed somewhere: stdout=%q log=%q", stdout, logBuf.String())
	}

	// Zero filesystem effect: the redirected config root gained no auth
	// directory and no legacy auth.json.
	if _, err := os.Stat(filepath.Join(root, "myworktree", "auth")); !os.IsNotExist(err) {
		t.Fatalf("unknown subcommand created the auth dir, stat err=%v", err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "myworktree"))
	if err == nil && len(entries) != 0 {
		t.Fatalf("unknown subcommand created entries under myworktree/: %v", entries)
	}
}

// TestConfigGetAuthMaskRevealShortEmpty pins §2.3 第 3 条: masked by default
// (prefix4****suffix4, **** under 12 chars), full output only with an
// explicit --reveal, and a legitimately empty token stated as unconfigured
// even under --reveal (nothing fabricated).
func TestConfigGetAuthMaskRevealShortEmpty(t *testing.T) {
	setupConfigSandbox(t)
	const token = "abcdef1234567890deadbeef" // fixed fake, 24 chars
	if err := config.SaveProcessAuth(cfgIDAA, token); err != nil {
		t.Fatalf("seed A: %v", err)
	}

	out := captureStdout(t)
	if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDAA}); err != nil {
		t.Fatalf("masked get failed: %v", err)
	}
	got := out()
	if want := "Auth token: abcd****beef\n"; got != want {
		t.Fatalf("masked output = %q, want %q", got, want)
	}
	if strings.Contains(got, token) {
		t.Fatalf("masked output leaks the full token: %q", got)
	}

	// --reveal in either flag order prints the value verbatim.
	for _, args := range [][]string{
		{"--instance", cfgIDAA, "--reveal"},
		{"--reveal", "--instance", cfgIDAA},
	} {
		out = captureStdout(t)
		if err := configCmd(nil, append([]string{"get-auth"}, args...)); err != nil {
			t.Fatalf("reveal get failed: %v", err)
		}
		if got = out(); got != "Auth token: "+token+"\n" {
			t.Fatalf("reveal output = %q", got)
		}
	}

	// Masking boundary (review P1-A1): below 12 chars the token is masked
	// completely — exact output equality proves no fragment of the token
	// reaches stdout. At 12+ the prefix/suffix mask hides at least the
	// middle 4 characters. --reveal still prints every boundary value
	// verbatim.
	for _, tok := range []string{
		"short",                    // 5
		"seven77",                  // 7
		"eight888",                 // 8 (old mask showed ALL 8 chars)
		"nine99999",                // 9
		"eleven11111",              // 11
		"1234567890ab",             // 12: hides the middle "5678"
		"abcdef1234567890deadbeef", // 24 (same value as the section above)
	} {
		if err := config.SaveProcessAuth(cfgIDBB, tok); err != nil {
			t.Fatalf("seed B(%d): %v", len(tok), err)
		}
		out = captureStdout(t)
		if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDBB}); err != nil {
			t.Fatalf("masked get(%d) failed: %v", len(tok), err)
		}
		got = out()
		want := "Auth token: ****\n"
		if len(tok) >= 12 {
			want = "Auth token: " + tok[:4] + "****" + tok[len(tok)-4:] + "\n"
		}
		if got != want {
			t.Fatalf("masked output for len=%d = %q, want %q", len(tok), got, want)
		}
		if strings.Contains(got, tok) {
			t.Fatalf("masked output for len=%d leaks the full token: %q", len(tok), got)
		}
		if len(tok) == 12 && strings.Contains(got, "5678") {
			t.Fatalf("len=12 mask must hide the middle 4: %q", got)
		}
		// --reveal prints the boundary value verbatim.
		out = captureStdout(t)
		if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDBB, "--reveal"}); err != nil {
			t.Fatalf("reveal get(%d) failed: %v", len(tok), err)
		}
		if got = out(); got != "Auth token: "+tok+"\n" {
			t.Fatalf("reveal output for len=%d = %q", len(tok), got)
		}
	}

	// Empty token: "No auth token configured." with AND without --reveal;
	// the file must still hold the empty token afterwards (no fabrication).
	if err := config.SaveProcessAuth(cfgIDBB, ""); err != nil {
		t.Fatalf("clear B seed: %v", err)
	}
	for _, args := range [][]string{
		{"--instance", cfgIDBB},
		{"--instance", cfgIDBB, "--reveal"},
	} {
		out = captureStdout(t)
		if err := configCmd(nil, append([]string{"get-auth"}, args...)); err != nil {
			t.Fatalf("empty get failed: %v", err)
		}
		if got = out(); got != "No auth token configured.\n" {
			t.Fatalf("empty get output = %q", got)
		}
		if tok, err := config.LoadProcessAuth(cfgIDBB); err != nil || tok != "" {
			t.Fatalf("empty get fabricated a token: %q err=%v", tok, err)
		}
	}
}

// TestConfigGetAuthMissingAndCorruptAreReadOnlyErrors pins §2.1 第 4 条 and
// §6.C 2: get-auth only reads. A missing, damaged or over-permissive target
// file is an error and is never created, rewritten or repaired.
func TestConfigGetAuthMissingAndCorruptAreReadOnlyErrors(t *testing.T) {
	root, _ := setupConfigSandbox(t)

	if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDAA}); err == nil {
		t.Fatal("missing target must be an error")
	}
	if _, err := os.Stat(filepath.Join(root, "myworktree", "auth")); !os.IsNotExist(err) {
		t.Fatal("missing-target get must not create anything")
	}

	if err := config.SaveProcessAuth(cfgIDAA, "existing-token-value"); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	p := mustProcessPath(t, cfgIDAA)

	corrupt := []byte("{not json")
	if err := os.WriteFile(p, corrupt, 0o600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDAA}); err == nil {
		t.Fatal("corrupt target must be an error")
	}
	if data, err := os.ReadFile(p); err != nil || !bytes.Equal(data, corrupt) {
		t.Fatalf("get repaired a corrupt file: %q err=%v", data, err)
	}

	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDAA}); err == nil {
		t.Fatal("over-permissive target must be an error")
	}
	if mode := fileMode(t, p); mode != 0o644 {
		t.Fatalf("read-only get must not chmod, mode now %o", mode)
	}
}

// TestConfigSetAuthWritesOnlyTarget pins §6.C 2/4: hidden input plus
// confirmation (driven through the unexported seam), one atomic write of the
// exact value into ONLY the target file with mode 0600, no token echoed to
// stdout, and byte-for-byte plus mtime stability of the legacy auth.json and
// the other daemon's file.
func TestConfigSetAuthWritesOnlyTarget(t *testing.T) {
	_, legacyPath := setupConfigSandbox(t)
	legacyData, legacyMod := seedLegacy(t, legacyPath)
	if err := config.SaveProcessAuth(cfgIDBB, "other-daemon-token"); err != nil {
		t.Fatalf("seed B: %v", err)
	}
	bPath := mustProcessPath(t, cfgIDBB)
	bMod := fileModeTime(t, bPath)

	const fresh = "fresh-target-token-99"
	injectSecrets(t, fresh, fresh)
	out := captureStdout(t)
	if err := configCmd(nil, []string{"set-auth", "--instance", cfgIDAA}); err != nil {
		t.Fatalf("set-auth failed: %v", err)
	}
	got := out()

	p := mustProcessPath(t, cfgIDAA)
	if data, err := os.ReadFile(p); err != nil || string(data) != `{"auth_token":"fresh-target-token-99"}` {
		t.Fatalf("target file = %q err=%v", data, err)
	}
	if mode := fileMode(t, p); mode != 0o600 {
		t.Fatalf("target file mode = %o, want 600", mode)
	}
	if strings.Contains(got, fresh) {
		t.Fatalf("set-auth echoed the token: %q", got)
	}
	if !strings.Contains(got, "Auth token saved successfully.") {
		t.Fatalf("missing success line: %q", got)
	}
	assertUnchangedFile(t, legacyPath, legacyData, legacyMod, "legacy auth.json")
	if tok, err := config.LoadProcessAuth(cfgIDBB); err != nil || tok != "other-daemon-token" {
		t.Fatalf("other daemon token changed: %q err=%v", tok, err)
	}
	if !bMod.Equal(fileModeTime(t, bPath)) {
		t.Fatal("other daemon file mtime changed")
	}
}

// TestConfigSetAuthMismatchWritesNothing pins §2.3 第 3 条: a confirmation
// mismatch is loud (returned error for automation) and writes NOTHING —
// neither an update of an existing target nor a creation of a missing one.
func TestConfigSetAuthMismatchWritesNothing(t *testing.T) {
	root, legacyPath := setupConfigSandbox(t)
	legacyData, legacyMod := seedLegacy(t, legacyPath)
	if err := config.SaveProcessAuth(cfgIDAA, "existing-original-token"); err != nil {
		t.Fatalf("seed A: %v", err)
	}

	injectSecrets(t, "tok-alpha", "tok-beta", "tok-gamma", "tok-delta")

	out := captureStdout(t)
	err := configCmd(nil, []string{"set-auth", "--instance", cfgIDAA})
	got := out()
	if err == nil {
		t.Fatal("mismatch must return an error so automation sees it")
	}
	if !strings.Contains(got, "Tokens do not match") {
		t.Fatalf("missing mismatch prompt: %q", got)
	}
	if data, err := os.ReadFile(mustProcessPath(t, cfgIDAA)); err != nil || string(data) != `{"auth_token":"existing-original-token"}` {
		t.Fatalf("mismatch modified the target: %q err=%v", data, err)
	}

	out = captureStdout(t)
	if err := configCmd(nil, []string{"set-auth", "--instance", cfgIDBB}); err == nil {
		t.Fatal("mismatch on a missing target must also error")
	}
	out()
	if _, err := os.Stat(filepath.Join(root, "myworktree", "auth", cfgIDBB+".json")); !os.IsNotExist(err) {
		t.Fatal("mismatch must not create a missing target")
	}
	assertUnchangedFile(t, legacyPath, legacyData, legacyMod, "legacy auth.json")
}

// TestConfigClearAuthKeepsEmptyTokenFile pins §2.3 第 4 条: clear is an
// atomic save of {"auth_token":""} into the SAME file — never a delete — so
// a later get reports unconfigured and set can restore; the other daemon and
// the legacy file are byte- and mtime-stable.
func TestConfigClearAuthKeepsEmptyTokenFile(t *testing.T) {
	_, legacyPath := setupConfigSandbox(t)
	legacyData, legacyMod := seedLegacy(t, legacyPath)
	if err := config.SaveProcessAuth(cfgIDBB, "other-daemon-token"); err != nil {
		t.Fatalf("seed B: %v", err)
	}
	bPath := mustProcessPath(t, cfgIDBB)
	bMod := fileModeTime(t, bPath)
	if err := config.SaveProcessAuth(cfgIDAA, "old-target-token"); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	p := mustProcessPath(t, cfgIDAA)

	out := captureStdout(t)
	if err := configCmd(nil, []string{"clear-auth", "--instance", cfgIDAA}); err != nil {
		t.Fatalf("clear-auth failed: %v", err)
	}
	if got := out(); got != "Auth token cleared.\n" {
		t.Fatalf("clear output = %q", got)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("clear deleted the target file: %v", err)
	}
	if string(data) != `{"auth_token":""}` {
		t.Fatalf("cleared file = %q, want valid empty-token JSON", data)
	}
	if mode := fileMode(t, p); mode != 0o600 {
		t.Fatalf("cleared file mode = %o, want 600", mode)
	}

	out = captureStdout(t)
	if err := configCmd(nil, []string{"get-auth", "--instance", cfgIDAA}); err != nil {
		t.Fatalf("get after clear failed: %v", err)
	}
	if got := out(); got != "No auth token configured.\n" {
		t.Fatalf("get after clear = %q", got)
	}

	const restored = "restored-target-token"
	injectSecrets(t, restored, restored)
	out = captureStdout(t)
	if err := configCmd(nil, []string{"set-auth", "--instance", cfgIDAA}); err != nil {
		t.Fatalf("set after clear failed: %v", err)
	}
	out()
	if tok, err := config.LoadProcessAuth(cfgIDAA); err != nil || tok != restored {
		t.Fatalf("token not restorable after clear: %q err=%v", tok, err)
	}

	assertUnchangedFile(t, legacyPath, legacyData, legacyMod, "legacy auth.json")
	if tok, err := config.LoadProcessAuth(cfgIDBB); err != nil || tok != "other-daemon-token" {
		t.Fatalf("other daemon changed: %q err=%v", tok, err)
	}
	if !bMod.Equal(fileModeTime(t, bPath)) {
		t.Fatal("other daemon file mtime changed")
	}
}

// TestConfigClearAuthMissingTargetCreatesValidEmptyFile documents the chosen
// missing-target semantics (mirrored in this file's contract comments and
// consistent with docs/API.md's "clear produces empty-token behavior, not a
// missing-file 503"): clear performs the same authorized atomic write and
// lets Save create the 0600 file; it never deletes or empties anything else.
func TestConfigClearAuthMissingTargetCreatesValidEmptyFile(t *testing.T) {
	setupConfigSandbox(t)
	out := captureStdout(t)
	if err := configCmd(nil, []string{"clear-auth", "--instance", cfgIDAA}); err != nil {
		t.Fatalf("clear on missing target: %v", err)
	}
	out()
	p := mustProcessPath(t, cfgIDAA)
	if data, err := os.ReadFile(p); err != nil || string(data) != `{"auth_token":""}` {
		t.Fatalf("created file = %q err=%v", data, err)
	}
	if mode := fileMode(t, p); mode != 0o600 {
		t.Fatalf("created file mode = %o, want 600", mode)
	}
}

// TestConfigRegenAuthConfirmWritesAndPrints pins §2.3 第 3/4 条: a non-empty
// target requires y-confirmation, the replacement is a fresh 32-char hex
// written ONLY to the target, the printed value matches the file exactly,
// the old value is gone, and B plus legacy auth.json are untouched.
func TestConfigRegenAuthConfirmWritesAndPrints(t *testing.T) {
	_, legacyPath := setupConfigSandbox(t)
	legacyData, legacyMod := seedLegacy(t, legacyPath)
	if err := config.SaveProcessAuth(cfgIDBB, "other-daemon-token"); err != nil {
		t.Fatalf("seed B: %v", err)
	}
	bPath := mustProcessPath(t, cfgIDBB)
	bMod := fileModeTime(t, bPath)
	if err := config.SaveProcessAuth(cfgIDAA, "old-target-token"); err != nil {
		t.Fatalf("seed A: %v", err)
	}

	stdinRestore := captureStdin(t, "y\n")
	out := captureStdout(t)
	err := configCmd(nil, []string{"regen", "--instance", cfgIDAA})
	got := out()
	stdinRestore()
	if err != nil {
		t.Fatalf("regen failed: %v", err)
	}

	marker := "New auth token: "
	idx := strings.Index(got, marker)
	if idx < 0 {
		t.Fatalf("missing explicit new-token line: %q", got)
	}
	newToken := got[idx+len(marker):]
	if nl := strings.IndexByte(newToken, '\n'); nl >= 0 {
		newToken = newToken[:nl]
	}
	if !isHex32(newToken) {
		t.Fatalf("new token is not 32-char hex: %d chars", len(newToken))
	}
	p := mustProcessPath(t, cfgIDAA)
	if data, err := os.ReadFile(p); err != nil || string(data) != `{"auth_token":"`+newToken+`"}` {
		t.Fatalf("file does not hold the printed value: %q err=%v", data, err)
	}
	if strings.Contains(string(mustRead(t, p)), "old-target-token") || strings.Contains(got, "old-target-token") {
		t.Fatal("old token survived regen in file or output")
	}
	if mode := fileMode(t, p); mode != 0o600 {
		t.Fatalf("regenerated file mode = %o, want 600", mode)
	}
	assertUnchangedFile(t, legacyPath, legacyData, legacyMod, "legacy auth.json")
	if tok, err := config.LoadProcessAuth(cfgIDBB); err != nil || tok != "other-daemon-token" {
		t.Fatalf("other daemon changed: %q err=%v", tok, err)
	}
	if !bMod.Equal(fileModeTime(t, bPath)) {
		t.Fatal("other daemon file mtime changed")
	}
}

// TestConfigRegenAuthAbortKeepsTarget: any non-y answer (n, empty line)
// aborts without writing anything.
func TestConfigRegenAuthAbortKeepsTarget(t *testing.T) {
	setupConfigSandbox(t)
	if err := config.SaveProcessAuth(cfgIDAA, "old-target-token"); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	p := mustProcessPath(t, cfgIDAA)

	for _, answer := range []string{"n\n", "\n", "maybe\n"} {
		stdinRestore := captureStdin(t, answer)
		out := captureStdout(t)
		if err := configCmd(nil, []string{"regen", "--instance", cfgIDAA}); err != nil {
			stdinRestore()
			out()
			t.Fatalf("aborting regen (%q) must not error: %v", answer, err)
		}
		got := out()
		stdinRestore()
		if !strings.Contains(got, "Aborted.") {
			t.Fatalf("answer %q: missing Aborted line: %q", answer, got)
		}
		if data, err := os.ReadFile(p); err != nil || string(data) != `{"auth_token":"old-target-token"}` {
			t.Fatalf("answer %q modified the target: %q err=%v", answer, data, err)
		}
	}
}

// TestConfigRegenAuthEmptyTargetNeedsNoConfirmation: an empty target file
// regenerates WITHOUT a prompt. An empty captured stdin would turn any
// attempted confirmation read into an error, so success proves the prompt
// was skipped.
func TestConfigRegenAuthEmptyTargetNeedsNoConfirmation(t *testing.T) {
	setupConfigSandbox(t)
	if err := config.SaveProcessAuth(cfgIDAA, ""); err != nil {
		t.Fatalf("seed empty A: %v", err)
	}
	stdinRestore := captureStdin(t, "")
	out := captureStdout(t)
	err := configCmd(nil, []string{"regen", "--instance", cfgIDAA})
	got := out()
	stdinRestore()
	if err != nil {
		t.Fatalf("empty-target regen failed (confirmation was asked?): %v", err)
	}
	if !strings.Contains(got, "New auth token: ") {
		t.Fatalf("missing explicit new-token line: %q", got)
	}
}

// TestConfigRegenAuthMissingOrCorruptTargetRefuses pins the conservative
// runtime rule (PLAN §2.1 第 4 条 / §6.C): regen rotates an EXISTING target
// only. A missing or damaged file errors, creates and repairs nothing, even
// with a confirmatory answer queued on stdin.
func TestConfigRegenAuthMissingOrCorruptTargetRefuses(t *testing.T) {
	root, _ := setupConfigSandbox(t)

	stdinRestore := captureStdin(t, "y\n")
	if err := configCmd(nil, []string{"regen", "--instance", cfgIDAA}); err == nil {
		stdinRestore()
		t.Fatal("regen on a missing target must error")
	}
	stdinRestore()
	if _, err := os.Stat(filepath.Join(root, "myworktree", "auth")); !os.IsNotExist(err) {
		t.Fatal("regen created files for a missing target")
	}

	if err := config.SaveProcessAuth(cfgIDAA, "existing-token-value"); err != nil {
		t.Fatalf("seed A: %v", err)
	}
	p := mustProcessPath(t, cfgIDAA)
	corrupt := []byte("nope")
	if err := os.WriteFile(p, corrupt, 0o600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if err := configCmd(nil, []string{"regen", "--instance", cfgIDAA}); err == nil {
		t.Fatal("regen on a corrupt target must error")
	}
	if data, err := os.ReadFile(p); err != nil || !bytes.Equal(data, corrupt) {
		t.Fatalf("regen repaired the corrupt target: %q err=%v", data, err)
	}
}

// TestConfigInteractiveBlankOrInvalidAborts pins §2.3 第 2 条 for the
// interactive form: no target is guessed, and a blank or invalid daemon ID
// aborts with zero filesystem effect.
func TestConfigInteractiveBlankOrInvalidAborts(t *testing.T) {
	root, _ := setupConfigSandbox(t)
	discard := log.New(io.Discard, "", 0)

	stdinRestore := captureStdin(t, "\n")
	out := captureStdout(t)
	code := Run([]string{"mw", "config"}, discard)
	got := out()
	stdinRestore()
	if code != 0 {
		t.Fatalf("clean interactive abort should exit 0, got %d", code)
	}
	if !strings.Contains(got, "No target daemon ID given") {
		t.Fatalf("blank abort message missing: %q", got)
	}

	stdinRestore = captureStdin(t, "not-a-valid-daemon-id\n1\n")
	out = captureStdout(t)
	code = Run([]string{"mw", "config"}, discard)
	got = out()
	stdinRestore()
	if code != 0 {
		t.Fatalf("invalid-target abort should stop cleanly, got %d", code)
	}
	if !strings.Contains(got, "Invalid daemon ID") {
		t.Fatalf("invalid abort message missing: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "myworktree", "auth")); !os.IsNotExist(err) {
		t.Fatal("interactive aborts must not create any file")
	}
}

// TestConfigInteractiveExplicitTargetOptions: after an explicit valid
// daemonID, the menu reaches the per-instance operations (masked get,
// hidden-input set), and q quits without changes. The menu never offers a
// "current/sole process" default.
func TestConfigInteractiveExplicitTargetOptions(t *testing.T) {
	setupConfigSandbox(t)
	discard := log.New(io.Discard, "", 0)
	const seeded = "interactive-target-token"
	if err := config.SaveProcessAuth(cfgIDAA, seeded); err != nil {
		t.Fatalf("seed A: %v", err)
	}

	stdinRestore := captureStdin(t, cfgIDAA+"\n2\n")
	out := captureStdout(t)
	code := Run([]string{"mw", "config"}, discard)
	got := out()
	stdinRestore()
	if code != 0 {
		t.Fatalf("interactive get exited %d", code)
	}
	if !strings.Contains(got, "Auth token: inte****oken\n") {
		t.Fatalf("interactive masked get wrong: %q", got)
	}
	if strings.Contains(got, seeded) {
		t.Fatalf("interactive get leaked the full token: %q", got)
	}

	const fresh = "interactive-new-token"
	injectSecrets(t, fresh, fresh)
	stdinRestore = captureStdin(t, cfgIDBB+"\n1\n")
	out = captureStdout(t)
	code = Run([]string{"mw", "config"}, discard)
	out()
	stdinRestore()
	if code != 0 {
		t.Fatalf("interactive set exited %d", code)
	}
	if tok, err := config.LoadProcessAuth(cfgIDBB); err != nil || tok != fresh {
		t.Fatalf("interactive set did not write the explicit target: %q err=%v", tok, err)
	}

	stdinRestore = captureStdin(t, cfgIDAA+"\nq\n")
	out = captureStdout(t)
	code = Run([]string{"mw", "config"}, discard)
	out()
	stdinRestore()
	if code != 0 {
		t.Fatalf("interactive quit exited %d", code)
	}
	if tok, err := config.LoadProcessAuth(cfgIDAA); err != nil || tok != seeded {
		t.Fatalf("quit changed the target: %q err=%v", tok, err)
	}
}

func fileModeTime(t *testing.T, path string) time.Time {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return st.ModTime()
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
