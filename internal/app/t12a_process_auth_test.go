package app

// t12a_process_auth_test.go — T12a package-wide isolation for the
// per-process token store (PLAN §7.1 测试纪律, AGENTS.md §8):
//
//   - TestMain pins config's process-auth base directory AND legacy global
//     auth.json to throwaway paths for the WHOLE package run, so New() never
//     creates, reads, chmods or removes real user credentials — including the
//     hand-built fixtures and default global-token initialization.
//   - A test that must drive a FAILURE of the store itself (unavailable
//     base dir, read-only root) overrides the seam itself with
//     config.SetProcessAuthConfigDirForTest and restores it before
//     returning; such tests must not run in parallel.
//   - Tokens in this package are synthetic values. Failure reports print
//     lengths only (assertToken), never a token, never the temp path.

import (
	"os"
	"path/filepath"
	"testing"

	"myworktree/internal/config"
)

func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "mw-t12a-auth-")
	if err != nil {
		panic("t12a test isolation: " + err.Error())
	}
	restoreProcess := config.SetProcessAuthConfigDirForTest(func() (string, error) { return root, nil })
	globalPath := filepath.Join(root, "global", "auth.json")
	restoreGlobal := config.SetPathForTest(func() (string, error) { return globalPath, nil })
	code := m.Run()
	restoreGlobal()
	restoreProcess()
	_ = os.RemoveAll(root)
	os.Exit(code)
}

// processAuthPathOfTest resolves the per-process token file path for a
// daemon ID (the path tests rotate or damage; the base dir is the pinned
// temp root, never the real user config dir).
func processAuthPathOfTest(t *testing.T, daemonID string) string {
	t.Helper()
	path, err := config.ProcessAuthPath(daemonID)
	if err != nil {
		t.Fatalf("process auth path for daemon id (len=%d): %v", len(daemonID), err)
	}
	return path
}

// rotateProcessToken points the per-process token of daemonID to token —
// the shape of an external `mw config set-auth` write. It goes through
// config.SaveProcessAuth so the 0600 mode and atomic replace stay the
// production rules; a legitimate empty token still writes a valid file.
func rotateProcessToken(t *testing.T, daemonID, token string) {
	t.Helper()
	if err := config.SaveProcessAuth(daemonID, token); err != nil {
		t.Fatalf("rotate per-process token (len=%d): %v", len(token), err)
	}
}
