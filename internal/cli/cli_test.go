package cli

import (
	"bytes"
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

// TestStartupAuthTokenBanner_NamesInstanceCarriesNoToken pins T12a/PLAN §2.3
// 第 1 条 on the daemon startup banner: it names the per-process daemonID (an
// opaque random audience, never a credential) and the LOCAL query command,
// while the banner must never contain a client or opencode token value —
// checked as exhaustive contiguous windows of a synthetic secret, so a
// partial echo (first/last chars, separator-broken copy) also fails. The
// AST guard below additionally proves no fmt print in cli.go can receive the
// auth value at all.
func TestStartupAuthTokenBanner_NamesInstanceCarriesNoToken(t *testing.T) {
	// Synthetic secret standing in for ANY token value. Every 4-char window
	// contains a letter outside [a-f0-9], so it can never accidentally
	// collide with the hex daemonID printed by the banner.
	token := "Zk9qT7wP2xL5nB8mR3vC6yH1jF4sD0gU"
	daemonID := "0b1a3d5f9f3c1e7b2a4d6c8e0f1e2d3c4b5a69780706050403020100ffeeddcc"
	line := startupAuthTokenBanner(daemonID)
	if line == "" {
		t.Fatal("expected a banner line for a non-empty daemonID, got empty")
	}
	if !strings.Contains(line, daemonID) || !strings.Contains(line, "--instance") {
		t.Fatalf("banner lost the instance locator, got %q", line)
	}
	// PR #170 review P2: get-auth masks by default, so a banner command without
	// --reveal yields a masked value that cannot be used for first login. The
	// banner must name the directly usable full-token query (still without
	// printing any token value itself).
	if want := "mw config get-auth --instance " + daemonID + " --reveal"; !strings.Contains(line, want) {
		t.Fatalf("banner query is not directly usable (want %q), got %q", want, line)
	}

	windows := 0
	for l := 4; l <= len(token); l++ {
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

// TestStartupAuthTokenBanner_EmptyDaemonIDOmitsLine: a Server without a
// minted audience (never New()) prints no auth banner line at all.
func TestStartupAuthTokenBanner_EmptyDaemonIDOmitsLine(t *testing.T) {
	if line := startupAuthTokenBanner(""); line != "" {
		t.Fatalf("expected no banner line for empty daemonID, got %q", line)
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
