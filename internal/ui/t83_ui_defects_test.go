package ui

import (
	"os/exec"
	"testing"
)

// TestT83UIDefects runs the Node unit tests for the issue #143 T83 frontend
// defects (testdata/t83_ui_defects.test.mjs): the revoke teardown repainting
// the transport badge, the deferred handshake fallback standing down once the
// session has been taken over, and the auth overlay closing top-layer dialogs
// with the monitor pollers bailing on the auth latch.
//
// Those are browser JS, so the functions are sliced out of the shipped
// index.html there and driven against stubbed browser state. This wrapper
// makes `go test` enforce that suite too. Skips when node is absent.
func TestT83UIDefects(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping T83 UI defect JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/t83_ui_defects.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/t83_ui_defects.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
