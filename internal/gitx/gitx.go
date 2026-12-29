package gitx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// GitRoot failure classes. They are distinct on purpose: under load a
// context deadline must not be reported as a repository problem, and a
// missing git binary must not be confused with a non-repository directory.
var (
	ErrGitNotAvailable  = errors.New("git not available")
	ErrGitTimeout       = errors.New("git command timed out")
	ErrNotGitRepository = errors.New("not a git repository")
)

// 5s (issue #204 decision, 2026-12-28): rev-parse --show-toplevel is a
// local read — n=30 at load ~26/15/11 measured min 24ms / p50 32ms /
// p90 39ms / max 44ms — but the flake came from process-startup tail
// latency under CPU contention (a bare echo script once took 1.2s at
// load ~20), and one live T12b app.New() run at load ~38 exceeded the
// old 2s budget. 5s gives ~100x headroom over the git p90 while still
// failing fast when git is genuinely hung; the WaitDelay cap below
// bounds the worst case at 6s. Caching was rejected: it would hide
// cwd changes and CLI multi-invocation semantics. A timeout still
// fails app.New() — now as ErrGitTimeout, not a repository error.
// This budget only governs the spawn fallback: the common case is
// served by findGitRootFast without spawning git at all, since a
// full-package run was observed to exceed even 5s (second review).
const gitRootTimeout = 5 * time.Second

func GitRoot(dir string) (string, error) {
	return gitRoot(dir, gitRootTimeout)
}

func gitRoot(dir string, timeout time.Duration) (string, error) {
	if root, ok := findGitRootFast(dir); ok {
		return root, nil
	}
	if timeout <= 0 {
		timeout = gitRootTimeout
	}
	cmd := GitCommand(timeout, dir, "rev-parse", "--show-toplevel")
	// Bound the post-kill wait: with WaitDelay==0, Output() blocks until
	// orphaned children (e.g. a forked sleep) close the stdout pipe, so
	// the deadline can take the child's full lifetime. Half the budget,
	// capped at 1s, keeps the worst case at timeout + 1s.
	cmd.WaitDelay = timeout / 2
	if cmd.WaitDelay > time.Second {
		cmd.WaitDelay = time.Second
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	out, err := cmd.Output()
	if err != nil {
		var base error
		switch {
		case errors.Is(err, exec.ErrNotFound):
			base = fmt.Errorf("%w: %w", ErrGitNotAvailable, err)
		case errors.Is(err, exec.ErrWaitDelay):
			// Process exited but I/O pipes were not drained within
			// WaitDelay — a timeout-shaped failure, not a repo one.
			base = fmt.Errorf("%w: %w", ErrGitTimeout, err)
		case isTimeoutKill(cmd):
			base = fmt.Errorf("%w after %s: %w: %w", ErrGitTimeout, timeout, context.DeadlineExceeded, err)
		default:
			base = fmt.Errorf("%w: %w", ErrNotGitRepository, err)
		}
		if detail := firstLine(stderrBuf.String()); detail != "" {
			return "", fmt.Errorf("%w: %s", base, detail)
		}
		return "", base
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		base := fmt.Errorf("%w: empty output", ErrNotGitRepository)
		if detail := firstLine(stderrBuf.String()); detail != "" {
			return "", fmt.Errorf("%w: %s", base, detail)
		}
		return "", base
	}
	return filepath.Clean(root), nil
}

// firstLine returns the first non-empty line of s, truncated to 200
// runes, so git's stderr can be surfaced as a single-line, bounded
// diagnostic without leaking multi-line output or long paths verbatim.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			runes := []rune(line)
			if len(runes) > 200 {
				return string(runes[:200]) + "…"
			}
			return line
		}
	}
	return ""
}

// findGitRootFast walks up from dir looking for a plausible .git entry
// without spawning git, so startup is immune to process-spawn tail
// latency under load. A .git directory counts only with a HEAD file;
// a .git file (worktree) only with a "gitdir:" first line. Anything
// else falls through to git, which produces the authoritative answer
// (including GIT_DIR / GIT_WORK_TREE overrides and bare repos).
//
// The result is physicalized with EvalSymlinks so it matches git's
// getcwd() output when dir (via $PWD) contains symlink components
// (e.g. /var -> /private/var): the returned string feeds the data-dir
// hash, so a logical/physical mismatch would orphan existing state.
// The fast path is deliberately more lenient than git in three cases:
// cwd inside a .git directory, a HEAD file with invalid contents, and
// crossing a mount point (git by default does not). All three only
// make it succeed where git would error, never the reverse.
func findGitRootFast(dir string) (string, bool) {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_WORK_TREE") != "" || os.Getenv("GIT_CEILING_DIRECTORIES") != "" {
		return "", false
	}
	cur, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		// Nonexistent/unresolvable dir: let git report the authoritative
		// error instead of returning an unphysical root from here.
		return "", false
	}
	cur = resolved
	for {
		entry := filepath.Join(cur, ".git")
		if info, err := os.Stat(entry); err == nil {
			if info.IsDir() {
				if head, err := os.Stat(filepath.Join(entry, "HEAD")); err == nil && head.Mode().IsRegular() {
					return filepath.Clean(cur), true
				}
			} else if info.Mode().IsRegular() && info.Size() < 4096 {
				// A gitfile must be exactly "gitdir: <path>" (space
				// after the colon, non-empty path); anything looser is
				// rejected by git, so fall through and let it judge.
				// The regular-file/size guards also keep a FIFO or a
				// huge .git from blocking or flooding ReadFile.
				if raw, err := os.ReadFile(entry); err == nil && strings.HasPrefix(string(raw), "gitdir: ") && strings.TrimSpace(string(raw[len("gitdir: "):])) != "" {
					return filepath.Clean(cur), true
				}
			}
			return "", false // .git exists but is not plausible; let git judge
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

// isTimeoutKill reports whether the deadline fired AND the process was
// killed by CommandContext's SIGKILL. The deadline check alone is racy:
// a git that exits 128 just before the deadline can be misread as a
// timeout if this goroutine is scheduled only after the timer fires.
// Output() returns only "signal: killed" for a timed-out CommandContext,
// so the process state is the reliable discriminator; a deadline with no
// ProcessState (process never started) still counts as a timeout.
func isTimeoutKill(c *Cmd) bool {
	if !errors.Is(c.ctx.Err(), context.DeadlineExceeded) {
		return false
	}
	if runtime.GOOS == "windows" {
		// Windows WaitStatus reports Signaled()==false always, so the
		// signal check below can never fire there; fall back to the
		// deadline alone on that platform.
		return true
	}
	if c.ProcessState == nil {
		return true
	}
	ws, ok := c.ProcessState.Sys().(syscall.WaitStatus)
	if !ok {
		return true
	}
	return ws.Signaled() && ws.Signal() == syscall.SIGKILL
}

func HashPath(p string) string {
	s := sha256.Sum256([]byte(p))
	return hex.EncodeToString(s[:])[:16]
}
