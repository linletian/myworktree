package ui

import (
	"os/exec"
	"testing"
)

// TestButtonBusyUXHandling runs the Node unit tests for non-header busy UX
// slices (testdata/button_busy_ux.test.mjs): Start modal createPending
// aria-busy/lock retention across dsh capability probes and DSH missing
// npx/install busy projection, anti-reentry and error/idle-label recovery.
// Later slices append Worktree and LLM/misc cases to the same Node file.
// Skips only when node is absent (never reports Node skip as pass).
func TestButtonBusyUXHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping button busy UX JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/button_busy_ux.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/button_busy_ux.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
