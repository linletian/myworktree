package ui

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestWebLifecycleHandling runs the issue #167 Phase A0 frontend contract
// suite against the shipped sources. The Node file's
// ISSUE167_LIFECYCLE_SELF_CHECK=1 mode limits it to its harness control
// tests only, so this wrapper must never let an inherited value select
// that mode: the variable is explicitly filtered out of cmd.Env (not
// shadowed by a duplicate entry), and the Node output is then required
// to carry contract-execution evidence — a self-check-only run (6
// tests, no contracts) cannot pass.
func TestWebLifecycleHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping web lifecycle JS tests")
	}
	// Node 22 defaults to TAP when non-TTY; pin spec for the exact markers below.
	cmd := exec.Command(node, "--test", "--test-reporter=spec", "testdata/web_lifecycle.test.mjs")
	env := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "ISSUE167_LIFECYCLE_SELF_CHECK=") {
			continue
		}
		env = append(env, entry)
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test --test-reporter=spec testdata/web_lifecycle.test.mjs: %v\n%s", err, out)
	}
	// Exact pins, not lower bounds: a self-check-only run (6 tests,
	// no contracts) or a silently dropped contract must not pass.
	// 新增/删除合同后同步更新此常量。
	const wantContractRuns = 38
	const wantTotal = 44
	contractRuns := strings.Count(string(out), "✔ contract:")
	if contractRuns != wantContractRuns {
		t.Fatalf("node output lacks contract-execution evidence (found %d contract runs, want exactly %d); self-check-only runs must not pass:\n%s", contractRuns, wantContractRuns, out)
	}
	testsMatch := regexp.MustCompile(`(?m)^ℹ tests (\d+)`).FindSubmatch(out)
	if testsMatch == nil {
		t.Fatalf("node output lacks a tests summary; cannot prove the full suite ran:\n%s", out)
	}
	total, convErr := strconv.Atoi(string(testsMatch[1]))
	if convErr != nil || total != wantTotal {
		t.Fatalf("node ran %q tests (want exactly %d, i.e. contracts beyond the self-checks):\n%s", string(testsMatch[1]), wantTotal, out)
	}
	t.Logf("%s", out)
}
