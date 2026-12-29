package app

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"myworktree/internal/gitx"
)

// Issue #204: a git that hangs past GitRoot's budget must surface from
// the real app.New() entry point as ErrGitTimeout, not as the old
// "not a git repository" misreport. Deterministic and load-independent:
// PATH is pointed at a fake git that sleeps 10s, so the only possible
// outcome is the deadline. No machine load is generated or required —
// the test runs as a single, non-parallel test; the load measurements
// behind the budget are recorded on gitRootTimeout in internal/gitx.
func TestIssue204NewReportsGitRootTimeoutAsTimeout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nexec sleep 10\n"), 0o755); err != nil {
		t.Fatalf("write fake git: %v", err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// New() must never touch the real user config root on the failure
	// path, but isolate HOME anyway, mirroring t12bNewServer.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	// gitRoot's .git fast path must not rescue this test: move out of
	// the repository so only the PATH-injected fake git can answer.
	t.Chdir(t.TempDir())
	if base, err := os.UserConfigDir(); err != nil || !strings.HasPrefix(base, home+string(os.PathSeparator)) {
		t.Fatalf("config-root isolation failed: base=%q err=%v home=%q", base, err, home)
	}

	start := time.Now()
	_, err := New(Config{ListenAddr: "127.0.0.1:0"}, log.New(io.Discard, "", 0))
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected New() to fail when git hangs")
	}
	if elapsed > 8*time.Second {
		t.Fatalf("New() took %v, want failure within the GitRoot budget plus its 1s WaitDelay grace (not the script's sleep 10)", elapsed)
	}
	if !errors.Is(err, gitx.ErrGitTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrGitTimeout wrapping DeadlineExceeded", err)
	}
	if errors.Is(err, gitx.ErrNotGitRepository) || errors.Is(err, gitx.ErrGitNotAvailable) {
		t.Fatalf("timeout misreported as repository/availability error: %v", err)
	}
}
