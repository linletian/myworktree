package ui

import (
	"os/exec"
	"testing"
)

// TestWebRendererAuthLatch runs the Node unit tests for issue #143 T24
// (testdata/web_renderer_auth_latch.test.mjs): both embedded-web renderers
// (kinds/opencode_web.js, kinds/dsh_web.js) run two self-rescheduling loops
// of their own — the ready-wait poll, whose success branch assigns the iframe
// src (the renderer's auto-recovery dial), and the ~1.5s scope poll. Neither
// goes through window.api, so each must read the sticky #137 latch
// `window.state.authExpired` itself: once the credential is proven dead no
// request may leave the renderer (every one would 401 and be charged to the
// per-IP auth limiter) and no iframe may be (re-)navigated. Re-login is the
// only recovery and it is a FULL page load, which rebuilds the renderer, the
// latch and the iframe. The same suite pins that the latch is only ever read
// by these files, never cleared, that no iframe internals are touched across
// the origin boundary, and that the remote warning no longer points a user at
// a `?token=` URL (T25 removed the address-bar token; the dead fallback this
// disposes was registered by the T25 arbitration as F3).
//
// Those are browser JS, so the behaviour is covered there: the shipped
// renderer files are loaded against a stubbed browser and driven, and what is
// counted is the requests and navigations the real code performs — no parallel
// copy of the state machine. This wrapper makes `go test` enforce it. The file
// lives in testdata/ instead of static/ because static/* is embedded and served
// to every browser. Skips when node is absent.
func TestWebRendererAuthLatch(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping web renderer auth-latch JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/web_renderer_auth_latch.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/web_renderer_auth_latch.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
