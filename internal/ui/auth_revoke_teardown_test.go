package ui

import (
	"os/exec"
	"testing"
)

// TestAuthRevokeTeardown runs the Node unit tests for the issue #143 T22
// client-side primitive (testdata/auth_revoke_teardown.test.mjs):
// teardownAllTransportsOnAuthRevoke must latch state.authExpired, stop the
// pollers, tear down EVERY terminal session (active and hidden) through the
// existing disconnectTTY plus the session-reachable input/resize/replay
// fields it does not reach, and only then show the existing #137 overlay —
// idempotently, without re-entering onclose, and with no transport rebuilt by
// the closure-local connectTimeout / handshakeTimeout / ttyStateCheckInterval /
// startSSE onerror retries after the latch is set.
//
// Those are browser JS, so the functions are sliced out of the shipped
// index.html and evaluated against stubbed page state rather than copied; the
// suite holds no parallel state machine. This wrapper makes `go test` enforce
// it. The file lives in testdata/ instead of static/ because static/* is
// embedded and served to every browser. Skips when node is absent.
func TestAuthRevokeTeardown(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping auth revoke teardown JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/auth_revoke_teardown.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/auth_revoke_teardown.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
