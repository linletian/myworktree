package ui

import (
	"os/exec"
	"testing"
)

func TestTemplateButtonsSelection(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping template buttons JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/template_buttons.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/template_buttons.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
