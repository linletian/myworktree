package ui

import (
	"os/exec"
	"testing"
)

// TestCookieOnlyBootstrap runs the Node unit tests for issue #143 T25
// (testdata/cookie_only_bootstrap.test.mjs): the first HTML navigation already
// got its lease cookie from the server (T16), so the shipped page must drop
// `?token=` from the address bar with history.replaceState — keeping every
// other query parameter in its original order and escaping — and must stop
// putting the master token on any later transport: no Authorization: Bearer on
// same-origin API calls, no `&token=` on the TTY WebSocket handshake or the
// log SSE, and no reading of the legacy `mw_token` cookie back into JS. An
// expired or rotated lease then has exactly one exit, the #137 mask plus its
// token-free /login?next=… link; the page never re-mints a lease itself.
//
// Those are browser JS, so the logic is covered there against stubbed page
// state, with the functions sliced out of the shipped index.html and
// framework.js rather than copied. This wrapper makes `go test` enforce it.
// The file lives in testdata/ instead of static/ because static/* is embedded
// and served to every browser. Skips when node is absent.
func TestCookieOnlyBootstrap(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping cookie-only bootstrap JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/cookie_only_bootstrap.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/cookie_only_bootstrap.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
