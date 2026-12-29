package gitx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeFakeGit installs a script named "git" in dir and prepends dir to
// PATH, so the next gitRoot call runs the script instead of real git.
func writeFakeGit(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(body), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestGitRootErrorClassification(t *testing.T) {
	t.Run("timeout is not a repository error", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeGit(t, dir, "#!/bin/sh\nexec sleep 5\n")
		start := time.Now()
		_, err := gitRoot(dir, 100*time.Millisecond)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		// 4s, not 2s: still below the script's sleep 5, but leaves room
		// for scheduler delay under load (issue #204: process startup
		// itself can take ~1s when the host is oversubscribed).
		if time.Since(start) > 4*time.Second {
			t.Fatalf("gitRoot exceeded timeout window: %v", time.Since(start))
		}
		if !errors.Is(err, ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want ErrGitTimeout wrapping DeadlineExceeded", err)
		}
		if errors.Is(err, ErrNotGitRepository) || errors.Is(err, ErrGitNotAvailable) || strings.Contains(err.Error(), "not a git repository") {
			t.Fatalf("timeout misreported as repository/availability error: %v", err)
		}
	})

	t.Run("self SIGKILL is not a timeout", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeGit(t, dir, "#!/bin/sh\nkill -9 $$\n")
		_, err := gitRoot(dir, 10*time.Second)
		if !errors.Is(err, ErrNotGitRepository) {
			t.Fatalf("err = %v, want ErrNotGitRepository", err)
		}
		if errors.Is(err, ErrGitTimeout) || errors.Is(err, ErrGitNotAvailable) {
			t.Fatalf("self-kill misreported as timeout/availability: %v", err)
		}
	})

	t.Run("missing git", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := gitRoot(t.TempDir(), 2*time.Second)
		if !errors.Is(err, ErrGitNotAvailable) || !errors.Is(err, exec.ErrNotFound) {
			t.Fatalf("err = %v, want ErrGitNotAvailable wrapping ErrNotFound", err)
		}
		if errors.Is(err, ErrNotGitRepository) || errors.Is(err, ErrGitTimeout) {
			t.Fatalf("missing git misreported: %v", err)
		}
	})

	t.Run("not a repository", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeGit(t, dir, "#!/bin/sh\necho 'fatal: detected dubious ownership' >&2\necho 'second line must not leak' >&2\nexit 128\n")
		_, err := gitRoot(dir, 10*time.Second)
		if !errors.Is(err, ErrNotGitRepository) {
			t.Fatalf("err = %v, want ErrNotGitRepository", err)
		}
		if errors.Is(err, ErrGitTimeout) || errors.Is(err, ErrGitNotAvailable) {
			t.Fatalf("non-repo misreported: %v", err)
		}
		if !strings.Contains(err.Error(), "fatal: detected dubious ownership") {
			t.Fatalf("err = %v, want git stderr preserved", err)
		}
		if strings.Contains(err.Error(), "second line must not leak") {
			t.Fatalf("err = %v, want only the first stderr line", err)
		}
	})

	t.Run("WaitDelay expiry is a timeout, not a repo error", func(t *testing.T) {
		dir := t.TempDir()
		// Double-fork: the script exits 0, but an orphaned sleep keeps
		// stdout open, so Output() must be cut by WaitDelay.
		writeFakeGit(t, dir, "#!/bin/sh\n( sleep 3 & )\nprintf '/x\\n'\n")
		// 5s budget: under load the script's own spawn can take seconds,
		// so a short budget would let the deadline fire before WaitDelay.
		_, err := gitRoot(dir, 5*time.Second)
		if !errors.Is(err, ErrGitTimeout) || !errors.Is(err, exec.ErrWaitDelay) {
			t.Fatalf("err = %v, want ErrGitTimeout wrapping ErrWaitDelay", err)
		}
		if errors.Is(err, ErrNotGitRepository) {
			t.Fatalf("WaitDelay misreported as repo error: %v", err)
		}
	})

	t.Run("fast path: repo subdir without spawning git", func(t *testing.T) {
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		sub := filepath.Join(repo, "a", "b")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", t.TempDir()) // no git reachable: fast path must not spawn
		root, err := gitRoot(sub, 10*time.Second)
		want, _ := filepath.EvalSymlinks(repo) // physical form, as git reports it
		if err != nil || root != filepath.Clean(want) {
			t.Fatalf("gitRoot(subdir) = %q, %v; want physical %q", root, err, want)
		}
	})

	t.Run("fast path: worktree .git file", func(t *testing.T) {
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		if err := os.WriteFile(filepath.Join(repo, "seed"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, repo, "add", ".")
		runGit(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-qm", "seed")
		wt := filepath.Join(t.TempDir(), "wt")
		runGit(t, repo, "worktree", "add", "-q", wt)
		t.Setenv("PATH", t.TempDir()) // no git reachable: fast path must not spawn
		root, err := gitRoot(wt, 10*time.Second)
		want, _ := filepath.EvalSymlinks(wt) // physical form, as git reports it
		if err != nil || root != filepath.Clean(want) {
			t.Fatalf("gitRoot(worktree) = %q, %v; want physical %q", root, err, want)
		}
	})

	t.Run("fast path: invalid .git falls back to git", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("garbage"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeFakeGit(t, dir, "#!/bin/sh\nprintf '/from/fallback\\n'\n")
		root, err := gitRoot(dir, 10*time.Second)
		if err != nil || root != "/from/fallback" {
			t.Fatalf("gitRoot(invalid .git) = %q, %v; want fallback", root, err)
		}
	})

	t.Run("fast path: GIT_DIR override bypasses it", func(t *testing.T) {
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		writeFakeGit(t, repo, "#!/bin/sh\nprintf '/from/git/dir\\n'\n")
		t.Setenv("GIT_DIR", t.TempDir())
		root, err := gitRoot(repo, 10*time.Second)
		if err != nil || root != "/from/git/dir" {
			t.Fatalf("gitRoot(GIT_DIR) = %q, %v; want git answer", root, err)
		}
	})

	t.Run("fast path: explicit symlink into repo", func(t *testing.T) {
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		sub := filepath.Join(repo, "sub")
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(repo, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", t.TempDir()) // no git reachable: fast path must not spawn
		root, err := gitRoot(filepath.Join(link, "sub"), 10*time.Second)
		want, _ := filepath.EvalSymlinks(repo)
		if err != nil || root != filepath.Clean(want) {
			t.Fatalf("gitRoot(via symlink) = %q, %v; want physical %q", root, err, want)
		}
	})

	t.Run("fast path: gitfile without space falls back to git", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir:/some/path\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		writeFakeGit(t, dir, "#!/bin/sh\nprintf '/from/fallback\\n'\n")
		root, err := gitRoot(dir, 10*time.Second)
		if err != nil || root != "/from/fallback" {
			t.Fatalf("gitRoot(bad gitfile) = %q, %v; want fallback", root, err)
		}
	})

	t.Run("fast path: nonexistent subdir falls back to git", func(t *testing.T) {
		repo := t.TempDir()
		runGit(t, repo, "init", "-q")
		writeFakeGit(t, repo, "#!/bin/sh\necho 'fatal: chdir' >&2\nexit 128\n")
		if _, err := gitRoot(filepath.Join(repo, "no-such-subdir"), 10*time.Second); !errors.Is(err, ErrNotGitRepository) {
			t.Fatalf("err = %v, want ErrNotGitRepository from git fallback", err)
		}
	})

	t.Run("success", func(t *testing.T) {
		dir := t.TempDir()
		writeFakeGit(t, dir, "#!/bin/sh\nprintf '/some/fake/root\\n'\n")
		root, err := gitRoot(dir, 10*time.Second)
		if err != nil {
			t.Fatalf("gitRoot: %v", err)
		}
		if root != "/some/fake/root" {
			t.Fatalf("root = %q, want /some/fake/root", root)
		}
	})
}
