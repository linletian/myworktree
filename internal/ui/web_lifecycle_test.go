package ui

import (
	"os"
	"os/exec"
	"testing"
)

// TestWebLifecycleHandling runs the issue #167 Phase A0 frontend contract
// suite against the shipped sources. ISSUE167_LIFECYCLE_SELF_CHECK=1 limits
// the same Node file to its harness control tests.
func TestWebLifecycleHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping web lifecycle JS tests")
	}
	cmd := exec.Command(node, "--test", "testdata/web_lifecycle.test.mjs")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/web_lifecycle.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
