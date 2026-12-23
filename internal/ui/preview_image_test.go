package ui

import (
	"os/exec"
	"testing"
)

// TestPreviewImageHandling runs the issue #178 front-end tests: raster
// classification, single-tab initial load, blob rendering for raster and
// SVG, blob URL lifecycle, and text/Markdown regression. The tests slice
// helpers from static/preview.html and execute the real inline script in
// a vm with stub document/fetch/URL, so they run against the served bytes.
// Skips when node is absent; CI runs the .mjs directly as well.
func TestPreviewImageHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping preview image JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/preview_image.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/preview_image.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
