package cli

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"myworktree/internal/config"
	"myworktree/internal/store"
	"myworktree/internal/version"
)

func TestRunVersionSubcommand(t *testing.T) {
	oldVersion, oldCommit, oldBuildDate := version.Version, version.Commit, version.BuildDate
	version.Version = "v0.1.0"
	version.Commit = "1234567890abcdef"
	version.BuildDate = "2026-03-11T10:00:00Z"
	t.Cleanup(func() {
		version.Version = oldVersion
		version.Commit = oldCommit
		version.BuildDate = oldBuildDate
	})

	stdout := captureStdout(t)
	if code := Run([]string{"myworktree", "version"}, log.New(io.Discard, "", 0)); code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
	if got := stdout(); got != "myworktree v0.1.0 (1234567890ab) built 2026-03-11T10:00:00Z\n" {
		t.Fatalf("unexpected stdout: %q", got)
	}
}

func TestRunVersionFlag(t *testing.T) {
	oldVersion, oldCommit, oldBuildDate := version.Version, version.Commit, version.BuildDate
	version.Version = "v0.1.0"
	version.Commit = "1234567890abcdef"
	version.BuildDate = "2026-03-11T10:00:00Z"
	t.Cleanup(func() {
		version.Version = oldVersion
		version.Commit = oldCommit
		version.BuildDate = oldBuildDate
	})

	stdout := captureStdout(t)
	if code := Run([]string{"mw", "--version"}, log.New(io.Discard, "", 0)); code != 0 {
		t.Fatalf("expected exit code 0, got %d", code)
	}
	if got := stdout(); got != "mw v0.1.0 (1234567890ab) built 2026-03-11T10:00:00Z\n" {
		t.Fatalf("unexpected stdout: %q", got)
	}
}

func captureStdout(t *testing.T) func() string {
	t.Helper()

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	os.Stdout = w

	return func() string {
		_ = w.Close()
		os.Stdout = oldStdout

		var buf bytes.Buffer
		if _, err := io.Copy(&buf, r); err != nil {
			t.Fatalf("copy stdout failed: %v", err)
		}
		_ = r.Close()
		return buf.String()
	}
}

func testConfigPath(tmpDir string) func() (string, error) {
	return func() (string, error) {
		return filepath.Join(tmpDir, "myworktree", "auth.json"), nil
	}
}

func TestResolveGlobalAuthToken_NormalFileInheritsToken(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	token := "test-token-inherit"
	path := filepath.Join(tmpDir, "myworktree", "auth.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	cfg := config.GlobalConfig{AuthToken: token}
	data, _ := json.Marshal(cfg)
	os.WriteFile(path, data, 0o600)

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)

	result := resolveGlobalAuthToken("", logger)
	if result != token {
		t.Fatalf("expected token %q, got %q", token, result)
	}
	if buf.Len() > 0 {
		t.Fatalf("expected no warning, got: %s", buf.String())
	}
}

func TestResolveGlobalAuthToken_FileNotExistsAutoGeneratesToken(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)

	result := resolveGlobalAuthToken("", logger)
	if result == "" {
		t.Fatal("expected auto-generated auth token, got empty string")
	}
	if len(result) != 32 {
		t.Fatalf("expected 32-char hex token, got %d chars: %q", len(result), result)
	}
	if buf.Len() > 0 {
		t.Fatalf("expected no warning, got: %s", buf.String())
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("failed to load config after auto-generation: %v", err)
	}
	if cfg.AuthToken != result {
		t.Fatalf("saved token %q does not match returned token %q", cfg.AuthToken, result)
	}
}

func TestResolveGlobalAuthToken_CorruptedFileWarnsAndAutoGenerates(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	path := filepath.Join(tmpDir, "myworktree", "auth.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte("{invalid-json"), 0o600)

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)

	result := resolveGlobalAuthToken("", logger)
	if result == "" {
		t.Fatal("expected auto-generated token for corrupted config, got empty")
	}
	if !bytes.Contains(buf.Bytes(), []byte("[config] failed to load auth config:")) {
		t.Fatalf("expected Warn log containing '[config] failed to load auth config:', got: %s", buf.String())
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("failed to load fixed config: %v", err)
	}
	if cfg.AuthToken != result {
		t.Fatalf("saved token %q does not match returned token %q", cfg.AuthToken, result)
	}
}

func TestResolveGlobalAuthToken_AuthAlreadySet(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	var buf bytes.Buffer
	logger := log.New(&buf, "", 0)

	result := resolveGlobalAuthToken("explicit-token", logger)
	if result != "explicit-token" {
		t.Fatalf("expected auth to remain %q, got %q", "explicit-token", result)
	}
	if buf.Len() > 0 {
		t.Fatalf("expected no warning/log when --auth is explicitly set, got: %s", buf.String())
	}
}

func TestConfigRegenAuth_EmptyConfigGeneratesNewToken(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	path := filepath.Join(tmpDir, "myworktree", "auth.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{}`), 0o600)

	err := configRegenAuth(nil)
	if err != nil {
		t.Fatalf("configRegenAuth failed: %v", err)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load after regen failed: %v", err)
	}
	if cfg.AuthToken == "" {
		t.Fatal("expected non-empty token after regen")
	}
	if len(cfg.AuthToken) != 32 {
		t.Fatalf("expected 32-char hex token, got %d chars: %q", len(cfg.AuthToken), cfg.AuthToken)
	}
}

func TestConfigRegenAuth_NoExistingTokenSkipsConfirmation(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	path := filepath.Join(tmpDir, "myworktree", "auth.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{}`), 0o600)

	restore := captureStdin(t, "y\n")
	err := configRegenAuth(nil)
	restore()
	if err != nil {
		t.Fatalf("configRegenAuth failed: %v", err)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load after regen failed: %v", err)
	}
	if cfg.AuthToken == "" {
		t.Fatal("expected non-empty token after regen")
	}
}

func TestConfigRegenAuth_ExistingTokenRequiresConfirmation(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	path := filepath.Join(tmpDir, "myworktree", "auth.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{"auth_token":"old-token-value"}`), 0o600)

	restore := captureStdin(t, "n\n")
	err := configRegenAuth(nil)
	restore()
	if err != nil {
		t.Fatalf("configRegenAuth failed: %v", err)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load after aborted regen failed: %v", err)
	}
	if cfg.AuthToken != "old-token-value" {
		t.Fatalf("expected old token to remain unchanged after abort, got %q", cfg.AuthToken)
	}
}

func TestConfigRegenAuth_YesConfirmationProceeds(t *testing.T) {
	tmpDir := t.TempDir()
	reset := config.SetPathForTest(testConfigPath(tmpDir))
	defer reset()

	path := filepath.Join(tmpDir, "myworktree", "auth.json")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{"auth_token":"old-token-value"}`), 0o600)

	restore := captureStdin(t, "y\n")
	err := configRegenAuth(nil)
	restore()
	if err != nil {
		t.Fatalf("configRegenAuth failed: %v", err)
	}

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load after regen failed: %v", err)
	}
	if cfg.AuthToken == "old-token-value" {
		t.Fatal("expected token to be regenerated, but old token remains")
	}
	if len(cfg.AuthToken) != 32 {
		t.Fatalf("expected 32-char hex token, got %d chars: %q", len(cfg.AuthToken), cfg.AuthToken)
	}
}

// TestStartupAuthTokenBanner_RedactsToken pins T82/arb item 3: the daemon
// startup banner must announce that a remote-access token is in effect
// without printing the token value or any recognizable fragment of it.
// Fragments are checked exhaustively: every contiguous window of length
// 4..len(token), plus a delimiter-stripped copy of the whole token, so a
// partial echo (e.g. first/last 4, or broken by inserted separators) fails.
func TestStartupAuthTokenBanner_RedactsToken(t *testing.T) {
	token := "authjson9f3c1e7b2a4d6c8e0b1a3d5f"
	// Guard the counterexample-domain: a token fragment that happens to equal
	// the placeholder would be unavoidable, so the synthetic token must not
	// share any 4-char window with "<redacted>".
	for _, marker := range []string{"<redacted>", "redacted"} {
		for i := 0; i+4 <= len(marker); i++ {
			if w := marker[i : i+4]; strings.Contains(token, w) {
				t.Fatalf("test token collides with marker window %q; pick another token", w)
			}
		}
	}
	const minFrag = 4
	line := startupAuthTokenBanner(token)
	if line == "" {
		t.Fatal("expected a banner line for a non-empty token, got empty")
	}
	if !strings.Contains(line, "<redacted>") {
		t.Fatalf("expected <redacted> marker in banner, got %q", line)
	}
	if !strings.Contains(line, "Remote access token") {
		t.Fatalf("expected banner to keep its prompt semantics, got %q", line)
	}

	windows := 0
	for l := minFrag; l <= len(token); l++ {
		for i := 0; i+l <= len(token); i++ {
			windows++
			if frag := token[i : i+l]; strings.Contains(line, frag) {
				t.Fatalf("banner leaks token window len=%d %q: %q", l, frag, line)
			}
		}
	}
	if windows == 0 {
		t.Fatal("no windows checked; assertion is vacuous")
	}

	stripped := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r', '-', ':', '/', '.', '(', ')', '<', '>':
			return -1
		}
		return r
	}, line)
	compactToken := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r', '-', ':', '/', '.', '(', ')', '<', '>':
			return -1
		}
		return r
	}, token)
	if strings.Contains(stripped, compactToken) {
		t.Fatalf("banner leaks delimiter-stripped token: %q", line)
	}
}

// printFuncs are the fmt output calls checked by the file-wide guard.
var printFuncs = map[string]bool{
	"Print": true, "Printf": true, "Println": true,
	"Fprint": true, "Fprintf": true, "Fprintln": true,
}

// TestNoFmtPrintTakesAuthToken is a source-level guard (go/ast) for the T82
// arb item 3 fix: no fmt.Print*/Fprint* call anywhere in cli.go may take the
// `auth` identifier as an argument (directly or inside a composite
// expression), so the daemon token cannot reach stdout/stderr through
// printing. A plain text grep would hit unrelated help text; the scan is
// AST-based over the whole file, and additionally requires startCmd to call
// startupAuthTokenBanner so the token is still announced, not printed.
func TestNoFmtPrintTakesAuthToken(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "cli.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse cli.go: %v", err)
	}

	var startCmd *ast.FuncDecl
	printCalls := 0
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !printFuncs[sel.Sel.Name] {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "fmt" {
			return true
		}
		printCalls++
		for _, arg := range call.Args {
			ast.Inspect(arg, func(a ast.Node) bool {
				if id, ok := a.(*ast.Ident); ok && id.Name == "auth" {
					t.Fatalf("cli.go line %d: fmt.%s must not receive the auth token (arg %q)",
						fset.Position(call.Pos()).Line, sel.Sel.Name, exprString(arg))
				}
				return true
			})
		}
		return true
	})
	if printCalls == 0 {
		t.Fatal("no fmt.Print*/Fprint* call found in cli.go; guard is vacuous")
	}

	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if ok && fd.Name.Name == "startCmd" && fd.Body != nil {
			startCmd = fd
			break
		}
	}
	if startCmd == nil {
		t.Fatal("startCmd declaration not found in cli.go")
	}
	calledBanner := false
	ast.Inspect(startCmd.Body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "startupAuthTokenBanner" {
				calledBanner = true
			}
		}
		return true
	})
	if !calledBanner {
		t.Fatal("startCmd must call startupAuthTokenBanner so the token is announced, not printed")
	}
}

func exprString(n ast.Node) string {
	var b bytes.Buffer
	if err := format.Node(&b, token.NewFileSet(), n); err != nil {
		return "<expr>"
	}
	return b.String()
}

func TestStartupAuthTokenBanner_EmptyTokenOmitsLine(t *testing.T) {
	if line := startupAuthTokenBanner(""); line != "" {
		t.Fatalf("expected no banner line for empty token, got %q", line)
	}
}

func captureStdin(t *testing.T, input string) (restore func()) {
	t.Helper()
	oldStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	go func() {
		w.WriteString(input)
		w.Close()
	}()
	os.Stdin = r
	return func() {
		os.Stdin = oldStdin
		r.Close()
	}
}

// setupWorktreeDeleteCLI builds a real git repo with one registered managed
// worktree and points the CLI at it (cwd + XDG_CONFIG_HOME), returning the
// worktree path. The delete subcommand shells out to git, so only a real
// repo exercises it honestly.
func setupWorktreeDeleteCLI(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	repo := t.TempDir()
	// macOS: t.TempDir() lives under /var, a symlink to /private/var, while
	// the CLI resolves the repo through `git rev-parse --show-toplevel`
	// (which returns the REAL path) and keys the state dir off it — so the
	// test must write state.json under the resolved path too, or the CLI
	// looks up a different HashPath and never finds the worktree.
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		repo = resolved
	}
	runGitCLI := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
	}
	runGitCLI("init")
	runGitCLI("config", "user.name", "Test User")
	runGitCLI("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("init\n"), 0o600); err != nil {
		t.Fatalf("write seed: %v", err)
	}
	runGitCLI("add", "README.md")
	runGitCLI("commit", "-m", "init")
	wtDir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(wtDir); err == nil {
		wtDir = resolved
	}
	wtPath := filepath.Join(wtDir, "wt")
	runGitCLI("worktree", "add", wtPath, "-b", "wt-branch")

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dataDir, err := projectDataDir(repo)
	if err != nil {
		t.Fatalf("projectDataDir: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	fs := store.FileStore{Path: filepath.Join(dataDir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wtPath, Branch: "wt-branch"}},
	}); err != nil {
		t.Fatalf("save state: %v", err)
	}

	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	return wtPath
}

// TestRunWorktreeDeleteTrailingForceFlag pins the issue #102 review fix:
// `myworktree worktree delete <id> --force` must actually force — Go's flag
// package stops parsing at the first positional arg, so the previous
// FlagSet-based parsing silently dropped a trailing --force and the user hit
// the very refusal the message told them to retry past.
func TestRunWorktreeDeleteTrailingForceFlag(t *testing.T) {
	wtPath := setupWorktreeDeleteCLI(t)
	// Dirty the worktree so only a forced delete can remove it.
	if err := os.WriteFile(filepath.Join(wtPath, "scratch.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatalf("write scratch: %v", err)
	}

	if code := Run([]string{"myworktree", "worktree", "delete", "wt1", "--force"}, log.New(io.Discard, "", 0)); code != 0 {
		t.Fatalf("trailing --force delete should succeed, exit code %d", code)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("trailing --force should delete the worktree, stat err=%v", err)
	}
}

// TestRunWorktreeDeleteExtraPositionalFails pins the usage guard: anything
// beyond the single id is a usage error, not a silently ignored argument.
func TestRunWorktreeDeleteExtraPositionalFails(t *testing.T) {
	setupWorktreeDeleteCLI(t)
	if code := Run([]string{"myworktree", "worktree", "delete", "wt1", "wt2"}, log.New(io.Discard, "", 0)); code == 0 {
		t.Fatal("extra positional args must fail with a usage error")
	}
}

// TestRunWorktreeDeleteForceEqualsForms pins the second-review-round parsing
// consistency: the hand-rolled scan must honor the --force=<bool> spelling
// the flag-based subcommands accept, in any position.
func TestRunWorktreeDeleteForceEqualsForms(t *testing.T) {
	wtPath := setupWorktreeDeleteCLI(t)
	if err := os.WriteFile(filepath.Join(wtPath, "scratch.txt"), []byte("x\n"), 0o600); err != nil {
		t.Fatalf("write scratch: %v", err)
	}

	// --force=false must NOT force: the dirty delete is refused.
	if code := Run([]string{"myworktree", "worktree", "delete", "wt1", "--force=false"}, log.New(io.Discard, "", 0)); code == 0 {
		t.Fatal("--force=false should not force the delete of a dirty worktree")
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("refused delete must keep the path: %v", err)
	}

	// --force=true must force, trailing the id.
	if code := Run([]string{"myworktree", "worktree", "delete", "wt1", "--force=true"}, log.New(io.Discard, "", 0)); code != 0 {
		t.Fatalf("--force=true delete should succeed, exit code %d", code)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("--force=true should delete the worktree, stat err=%v", err)
	}
}

// TestRunWorktreeDeleteInvalidForceValueFails pins that a garbage
// --force=<value> is a loud error, never a silent default.
func TestRunWorktreeDeleteInvalidForceValueFails(t *testing.T) {
	setupWorktreeDeleteCLI(t)
	if code := Run([]string{"myworktree", "worktree", "delete", "wt1", "--force=maybe"}, log.New(io.Discard, "", 0)); code == 0 {
		t.Fatal("--force=maybe must fail loudly")
	}
}

// TestRunWorktreeDeleteDashDashTerminator pins that `--` ends flag
// handling: everything after it is positional.
func TestRunWorktreeDeleteDashDashTerminator(t *testing.T) {
	wtPath := setupWorktreeDeleteCLI(t)
	if code := Run([]string{"myworktree", "worktree", "delete", "--", "wt1"}, log.New(io.Discard, "", 0)); code != 0 {
		t.Fatalf("delete -- wt1 should succeed on a clean worktree, exit code %d", code)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("delete -- wt1 should remove the worktree, stat err=%v", err)
	}
}
