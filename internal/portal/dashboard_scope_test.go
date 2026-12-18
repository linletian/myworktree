package portal

// issue #139 T21 — Portal dashboard self/external rows and the safe Open link.
//
// These tests slice the SERVED dashboard source (same pattern as
// TestPortalOpenLinkCarriesNoCredential and
// TestDashboardSlicesDistinguish503From401): they pin the shipped JS/CSS
// contract for the two row kinds (PLAN §2.4/§2.5, approved design
// ui/portal-process-scope/), without re-implementing the page. The T20
// backend DTO contract these rows consume is:
//
//	self:     scope, repo_name, open_port, instance_id, pid, repo_hash,
//	          started_at, path, alive
//	external: scope, repo_name, open_port — every other field absent.

import (
	"os"
	"strings"
	"testing"
)

func dashboardSource(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("dashboard.html")
	if err != nil {
		t.Fatalf("read dashboard.html: %v", err)
	}
	return string(src)
}

// sliceFunction returns the body of `decl` up to and including its closing
// "\n\t\t}" (top-level functions inside <script> are indented with two tabs).
func sliceFunction(t *testing.T, s, decl string) string {
	t.Helper()
	i := strings.Index(s, decl)
	if i < 0 {
		t.Fatalf("%q not found in served source", decl)
	}
	end := strings.Index(s[i:], "\n\t\t}")
	if end < 0 {
		t.Fatalf("function end for %q not found", decl)
	}
	return s[i : i+end+3]
}

// TestDashboardScopeBranchUsesScopeFieldOnly pins §2.4: `scope` is the only
// self discriminator in the page. A missing or unknown scope must fall into
// the external (details-hidden) branch, never a field-presence guess.
func TestDashboardScopeBranchUsesScopeFieldOnly(t *testing.T) {
	s := dashboardSource(t)
	rl := sliceFunction(t, s, "function renderList(data) {")
	if !strings.Contains(rl, "p.scope === 'self'") {
		t.Fatal("self/external must branch on the server scope field")
	}
	if !strings.Contains(rl, "if (self) {") || !strings.Contains(rl, "renderSelfCells(tr, p)") ||
		!strings.Contains(rl, "renderExternalCells(tr, p)") {
		t.Fatal("renderList must dispatch self rows to renderSelfCells and every other row to renderExternalCells")
	}
	// No field-presence heuristics: the page must not probe "is this self" by
	// comparing identity fields it could not even see for external rows.
	for _, guess := range []string{"p.instance_id !==", "p.pid !==", "p.path !=="} {
		if strings.Contains(rl, guess) {
			t.Fatalf("scope must not be guessed from fields: found %q", guess)
		}
	}
	// Unknown/missing scope => external: the branch is a strict equality test
	// with an else arm, which is what the two calls above express.
}

// TestDashboardExternalCellsHideSelfDetails pins §2.5 第 2 条 on the external
// branch: fixed "Details not shared" placeholder, independent-authentication
// note, and zero references to self-only fields. The server (T20) omits those
// fields; the page must not even name them for external rows.
func TestDashboardExternalCellsHideSelfDetails(t *testing.T) {
	s := dashboardSource(t)
	ex := sliceFunction(t, s, "function renderExternalCells(tr, p) {")
	for _, want := range []string{
		"'Details not shared'",
		"'Independent authentication required at the target.'",
		"'No path, PID, instance ID, hash, start time, or alive state.'",
		"'Separate login'",
		"details-placeholder",
	} {
		if !strings.Contains(ex, want) {
			t.Errorf("external branch missing %q", want)
		}
	}
	// No self-only field is ever read for an external row...
	for _, forbidden := range []string{"p.path", "p.alive", "p.pid", "p.instance_id", "p.repo_hash", "p.started_at"} {
		if strings.Contains(ex, forbidden) {
			t.Errorf("external branch must not reference %q", forbidden)
		}
	}
	// ...and the page never claims a credential verdict it has no evidence for.
	if strings.Contains(ex, "mismatch") {
		t.Error("external branch must not mention token mismatch (§2.5 第 2 条)")
	}
}

// TestDashboardSelfCellsKeepDetails pins §2.5 第 1 条: the holder's own row
// keeps the pre-#139 details and the Alive/Dead badge.
func TestDashboardSelfCellsKeepDetails(t *testing.T) {
	s := dashboardSource(t)
	self := sliceFunction(t, s, "function renderSelfCells(tr, p) {")
	for _, want := range []string{"p.path", "p.alive", "p.instance_id", "p.pid", "p.repo_hash", "p.started_at", "status-badge", "'Alive' : 'Dead'"} {
		if !strings.Contains(self, want) {
			t.Errorf("self branch missing %q", want)
		}
	}
	if !strings.Contains(self, "'SELF'") && !strings.Contains(s, "'SELF'") {
		t.Error("self row must carry a SELF scope badge")
	}
}

// TestDashboardOpenLinkSafety pins §2.5 第 3/4 条 on the served source:
// the URL is built only from the current page's protocol/hostname plus the
// numeric open_port, the path is fixed to "/", and the anchor is isolated
// (noopener noreferrer + no-referrer). Entry availability is open_port > 0
// alone — alive is a separate judgement (§2.4).
func TestDashboardOpenLinkSafety(t *testing.T) {
	s := dashboardSource(t)
	rl := sliceFunction(t, s, "function renderList(data) {")

	i := strings.Index(rl, "a.href =")
	if i < 0 {
		t.Fatal("Open link href not found")
	}
	hrefLine := rl[i : strings.Index(rl[i:], "\n")+i]
	for _, want := range []string{"window.location.protocol", "window.location.hostname", "p.open_port", "+ '/'"} {
		if !strings.Contains(hrefLine, want) {
			t.Errorf("href must be built from %q, got %q", want, hrefLine)
		}
	}
	if strings.Contains(hrefLine, "?") || strings.Contains(hrefLine, "#") {
		t.Errorf("Open URL must carry no query or fragment: %q", hrefLine)
	}
	for _, forbidden := range []string{"token", "mw_", "lease", "handoff", "csrf", "sso"} {
		if strings.Contains(strings.ToLower(hrefLine), forbidden) {
			t.Errorf("Open link must carry no %q credential: %q", forbidden, hrefLine)
		}
	}
	// open_port > 0 gates the anchor; alive must not (an alive process with a
	// closed entry has no clickable Open, and an open entry does not depend on
	// the alive flag in this branch).
	if !strings.Contains(rl, "if (p.open_port > 0)") {
		t.Error("Open anchor must be gated on open_port > 0 alone")
	}
	if strings.Contains(rl, "p.alive && p.open_port") {
		t.Error("Open anchor must not re-gate on alive (entry reachability is open_port)")
	}
	// Anchor isolation.
	for _, want := range []string{"a.target = '_blank'", "a.rel = 'noopener noreferrer'", "a.referrerPolicy = 'no-referrer'"} {
		if !strings.Contains(rl, want) {
			t.Errorf("Open anchor missing %q", want)
		}
	}
	// No navigation helpers that could carry credentials or arbitrary URLs.
	for _, forbidden := range []string{"window.open(", "location.assign", "location.replace", "document.write", "eval("} {
		if strings.Contains(s, forbidden) {
			t.Errorf("dashboard must not use %q", forbidden)
		}
	}
}

// TestDashboardNoCredentialLeakPaths pins §2.5 第 4 条 / §3: the page ships
// no postMessage, no innerHTML at all (every server string goes through
// textContent/createTextNode), and no "token mismatch" copy anywhere.
func TestDashboardNoCredentialLeakPaths(t *testing.T) {
	s := dashboardSource(t)
	if strings.Contains(s, "innerHTML") {
		t.Error("dashboard must render only via textContent/createTextNode — no innerHTML")
	}
	if strings.Contains(s, "postMessage") {
		t.Error("dashboard must not postMessage credentials to Open windows")
	}
	if strings.Contains(strings.ToLower(s), "token mismatch") {
		t.Error("§2.5 第 2 条: the dashboard must never claim 'token mismatch' for external rows")
	}
	// The empty state is unchanged.
	if !strings.Contains(s, "No running instances") {
		t.Error("empty-list copy must stay 'No running instances'")
	}
}

// TestDashboardExternalReadableOnNarrowTier pins the approved narrow design
// (scene-narrow-external, 390px): the issue #118 card tier machinery stays
// intact (one max-width:768px block, grid + data-label labels, full-width
// details slot), and the external placeholder/notes reuse the full-width
// col-path slot while Open spans the card bottom.
func TestDashboardExternalReadableOnNarrowTier(t *testing.T) {
	s := dashboardSource(t)
	styleStart := strings.Index(s, "<style>")
	styleEnd := strings.Index(s, "</style>")
	if styleStart < 0 || styleEnd < 0 {
		t.Fatal("dashboard.html lost its single inline <style> block")
	}
	css := s[styleStart+len("<style>") : styleEnd]
	if strings.Count(css, "@media (max-width: 768px)") != 1 {
		t.Error("there must be exactly one @media (max-width: 768px) block (issue #118 tier)")
	}
	block := css[strings.Index(css, "@media (max-width: 768px)"):]
	for _, want := range []string{"display: grid", "attr(data-label)", "minmax(0, 1fr) auto", "grid-column: 1 / -1"} {
		if !strings.Contains(block, want) {
			t.Errorf("narrow tier lost %q", want)
		}
	}
	// Open spans the card bottom in the card tier (approved narrow scene).
	if !strings.Contains(block, ".instances-table td.col-link") || !strings.Contains(block, "grid-row: 4") {
		t.Error("narrow tier must place the Open slot as a full-width bottom row")
	}
	// The external placeholder/notes are full-width-capable block content of
	// the col-path slot; their base rules exist and use token font sizes only.
	for _, sel := range []string{".details-placeholder {", ".external-note {", ".external-subnote {", ".scope-badge {", ".external-status {", ".self-meta {"} {
		if !strings.Contains(css, sel) {
			t.Errorf("missing scope CSS rule %q", sel)
		}
	}
	// The frozen #118 mechanisms stay present and ordered (viewport-cover was
	// asserted in portal_test.go; the dvh pair and safe-area insets are here).
	for _, want := range []string{"env(safe-area-inset-top", "min-height: 100vh", "@supports (height: 100dvh)", "min-height: 100dvh"} {
		if !strings.Contains(css, want) {
			t.Errorf("issue #118 mechanism %q missing", want)
		}
	}
	if strings.Index(css, "@supports (height: 100dvh)") < strings.Index(css, "min-height: 100vh") {
		t.Error("dvh upgrade must stay after the vh baseline")
	}
}
