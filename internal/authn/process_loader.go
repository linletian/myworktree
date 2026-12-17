package authn

import (
	"myworktree/internal/config"
)

// ProcessConfigLoader returns the production Loader for exactly one daemon,
// bound to that daemon's ID at wiring time (PLAN §2.1 第 2/4 条, §6.A 第 3
// 条). The returned closure does nothing but call config.LoadProcessAuth with
// the captured ID:
//
//   - The raw token arrives verbatim: no trimming, no normalisation, no
//     re-encoding. A legitimately empty token is ("", nil); every other
//     outcome — invalid daemon ID, missing directory or file, damaged JSON,
//     wrong type, over-permissive directory or file, I/O failure — is a
//     non-nil error that Refresh treats as "unknown" and freezes the state.
//   - It is read-only: it never creates, repairs, chmods or deletes anything,
//     and never falls back to the legacy global config or to another
//     daemon's file. Only startup initialization and an explicit config
//     write may create the file (config.SaveProcessAuth).
//   - It holds no state of its own: no caching, no memoised error. Two
//     Loader instances — even for the same daemon ID — share nothing and
//     each re-reads the file on every call. Nothing here starts a watcher;
//     re-reading is the poller's job.
//
// Errors are config's static sentinel texts and never echo the daemon ID,
// the token, the resolved path or the account name, so callers may log them
// directly (AGENTS.md §9).
func ProcessConfigLoader(daemonID string) Loader {
	return func() (string, error) {
		return config.LoadProcessAuth(daemonID)
	}
}
