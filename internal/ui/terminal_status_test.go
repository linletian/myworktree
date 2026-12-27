package ui

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestTerminalStatusHandling runs the Node unit tests for the instance-status
// bucketing and the reconcile/promotion loop (testdata/terminal_status.test.mjs).
//
// Those are browser JS, so their logic — a `starting` instance must neither be
// painted as stopped nor be stranded without a transport (issue #80) — is
// covered there against stubbed page state, with the functions sliced out of
// the shipped index.html / kinds/pty.js rather than copied. This wrapper makes
// `go test` enforce it. The file lives in testdata/ instead of static/ because
// static/* is embedded and served to every browser. Skips when node is absent.
func TestTerminalStatusHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping terminal status JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/terminal_status.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/terminal_status.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestWebStatusSyncHandling runs the Node unit tests for the issue #120
// cross-browser status self-heal of the embedded web-UI renderers
// (testdata/web_status_sync.test.mjs): the SAME instance open in two browsers
// — browser A clicks Stop, browser B only ever sees the polled status change,
// and activate() never re-runs (selectInstance early-returns on the same id),
// so without the poll-driven syncStatus the live iframe in browser B would
// stay alive and interactive forever. The cases drive the shipped
// kinds/dsh_web.js and kinds/opencode_web.js whole in a sandboxed harness and
// assert teardown happens exactly once on entry into the terminal bucket, never
// for pending/live, that the scope poll self-stops, that activate() re-baselines
// the gate, and that a restart rebuilds the frame. Same arrangement as
// TestTerminalStatusHandling: the file lives in testdata/ because static/* is
// embedded and served to every browser. Skips when node is absent.
func TestWebStatusSyncHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping web status sync JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/web_status_sync.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/web_status_sync.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestWebDeleteAutoSelectHandling runs the Node unit tests for the issue
// #120 follow-up black screen (testdata/web_delete_autoselect.test.mjs):
// deleting the ACTIVE instance runs selectInstance(null) → render() →
// renderTabs' auto-select → selectInstance(B) → activate(B) shows B's panel,
// and selectInstance's formerly unconditional hideWebPanels() after render()
// erased that panel: a black web foreground with no self-heal — the 2s poll
// never refills panel visibility (activate() is the sole panel-show entry
// point, and renderWorkspace deliberately does not touch web-panel
// visibility for web kinds) and re-clicking the same tab dies on the
// same-id early-return; only another instance's tab, or a reload, brings it
// back. The
// cases drive the shipped selectInstance/renderTabs/renderWorkspace slices
// and pin that the auto-selected panel survives, mutual exclusion between
// web kinds still holds, and the terminal / empty-state backstops keep
// hiding. Same arrangement as TestWebStatusSyncHandling. Skips when node is
// absent.
func TestWebDeleteAutoSelectHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping web delete auto-select JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/web_delete_autoselect.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/web_delete_autoselect.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestWebGhostSelectHandling runs the Node unit tests for the issue #127
// unknown-id ghost selection (testdata/web_ghost_select.test.mjs):
// selectInstance(id) with an id state.instances cannot resolve runs
// render() first, and renderTabs' invalid-selection fix nests
// selectInstance(null) → auto-select → selectInstance(B) → activate(B),
// which shows B's panel; the outer frame then kept running with stale
// locals — prevRenderer.deactivate() re-hid that panel, hideWebPanels()
// erased every web panel, and renderer.activate({id, instance: undefined})
// opened an EMPTY terminal for the nonexistent id while the tab highlight
// stayed on B, with no self-heal (the same-id early-return and the 2s
// poll that never re-runs activate()). The fix is the takeover guard right
// after render() (`if (state.activeInst !== id) return;`). The cases drive
// the shipped selectInstance/renderTabs/renderWorkspace slices, pin the
// issue's measured GHOST probe, the untouched normal switch and
// #120/#126 delete-path survivors, the create-flow missing-id semantics,
// and — statically and at runtime in one vm global — that index.html's
// inline function selectInstance shadows framework.js's dead window
// copy (which therefore stays un-guarded by evidence, not by assumption).
// Same arrangement as TestWebDeleteAutoSelectHandling. Skips when node is
// absent.
func TestWebGhostSelectHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping web ghost select JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/web_ghost_select.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/web_ghost_select.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestSidebarCollapseHandling runs the Node unit tests for the issue #99
// desktop sidebar collapse semantics (testdata/sidebar_collapse.test.mjs):
// localStorage round-trip and degradation defaults (R3), the class-only
// collapse toggle with its two-state chevron button (R1/R2), the first
// document-level Ctrl/Cmd+B keydown and its input/repeat/case guards (R4),
// and the xterm refit scheduled after the class flip (R12).
//
// Same arrangement as TestTerminalStatusHandling: the cases slice the
// shipped index.html and run against stubbed browser state, this wrapper
// makes `go test` enforce them, and the file lives in testdata/ because
// static/* is embedded and served to every browser. Skips when node is
// absent.
func TestSidebarCollapseHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping sidebar collapse JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/sidebar_collapse.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/sidebar_collapse.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestSidebarWTRenameJS runs the Node unit tests for the issue #122 sidebar
// worktree-row rename state machine (testdata/sidebar_wt_rename.test.mjs):
// double-click enters the editing state and focuses + selects the input,
// Enter / non-empty blur commit a trimmed PATCH /api/worktrees whose response
// replaces the row (followed by a refresh() so the branch badge keeps List()'s
// live value), Escape / empty / whitespace-only input rolls back without ever
// touching the wire, markup-heavy names reach the server verbatim because
// escaping is render-side only, the 2s poll and the 60s diverge timer stay off
// the sidebar while a row is being renamed (so the input and its IME
// composition survive a poll tick), the terminal does not steal focus from that
// input, and the two rename state machines stay mutually exclusive in both
// directions (at most one input in the page).
//
// The file holds seventeen cases in total. The last eight are the ones the
// reviews and the browser verification forced: B-F1 — fetchDivergeSingle's
// late /api/worktree/diverged response, fired by selectWorktree on the FIRST
// click of a double-click while the rename input does not exist yet, merges
// state.diverged without rebuilding #wt-list; B-F2 — commitWTRename's PATCH
// response leaves a NEW editing-state input (opened by a second double-click
// during the round trip) intact, with its state.worktrees splice and its
// refresh() resync still unconditional; two blur re-entrancy cases — removing
// the focused input inside an innerHTML write makes Chrome dispatch blur on
// that node while getElementById still resolves it, so onblur re-enters the
// commit handler with the editing state already cleared, which the
// `state.renamingWT !== id` / `state.renamingInst !== id` guards stop on the
// self path and on the mutual-exclusion cross path alike; two A-F1 cases — a
// THIRD party rebuilding the list while a row is mid-rename, where those
// state guards are blind because the row's state is still set, so the repaint
// itself is guarded (commitRename's success render() on both rename states,
// openTerminal / openFinder's finally blocks on the row state); V4 — Enter /
// Escape during IME composition are the input method's keys, so neither half
// of the keydown handlers (sidebar and tab, driven alike) commits, cancels or
// PATCHes on a composing keystroke; and V5 — a double-click whose target is
// inside the row's own .wt-row-actions controls (delete ✕, terminal, finder)
// never enters the editing state, while a name-cell double-click still does.
//
// Same arrangement as TestSidebarCollapseHandling: the cases slice the
// shipped index.html (and window.state from framework.js) and run against
// stubbed browser state, this wrapper makes `go test` enforce them, and the
// file lives in testdata/ because static/* is embedded and served to every
// browser. Skips when node is absent.
func TestSidebarWTRenameJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping sidebar worktree rename JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/sidebar_wt_rename.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/sidebar_wt_rename.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestSidebarDefaultWorktreeJS runs the Node unit tests for issue #172's
// initial sidebar worktree selection (testdata/sidebar_default_worktree.test.mjs):
// a cold load with no activeWT selects the pinned main workspace once
// /api/main settles, falls back to the first child worktree only when main
// is absent or its fetch fails, never overrides an existing selection or an
// early user click, never overlaps /api/main polls across refresh() calls so
// stale A failures/nulls cannot race a newer pending B, and persists nothing.
// Same sliced-source arrangement as TestSidebarWTRenameJS; skips when node is absent.
func TestSidebarDefaultWorktreeJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping sidebar default worktree JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/sidebar_default_worktree.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/sidebar_default_worktree.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestViewportHeightHandling runs the Node unit tests for the issue #100 L1
// viewport & height layer (testdata/viewport_height.test.mjs): the iOS soft
// keyboard is compensated by pinning #app's inline height to
// window.visualViewport's visible bottom edge (sentinel:
// documentElement.clientHeight), pinch / double-tap zoom opts out of
// pinning, the scroll listener only re-pins an existing pin, the inline
// height is cleared again when nothing is covered, environments without
// visualViewport degrade to a no-op, and the collapse class (PR1) plus
// keyboard narrowing (PR2) coexist without touching each other's state
// (R12).
//
// Same arrangement as TestSidebarCollapseHandling: the cases slice the
// shipped index.html and run against stubbed browser state, this wrapper
// makes `go test` enforce them, and the file lives in testdata/ because
// static/* is embedded and served to every browser. Skips when node is
// absent.
func TestViewportHeightHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping viewport height JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/viewport_height.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/viewport_height.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestZoomScaleAvoidance runs the Node unit tests for the issue #116 D2
// signed scale-asymmetric soft-keyboard avoidance (testdata/zoom_scale.test.mjs)
// under the Phase 2 implementation verdicts of the arbitration commit 6e8a006:
// scale > 1 keeps the frozen conservative opt-out unchanged (its exit keeps
// its latch); scale ≈ 1 in-band jitter is the frozen regression red line; a
// scale < 1 frame enters the untouched §5 session machine only after the D-C
// COUNTED settle — two consecutive 500ms "scaleSettleTick" self-check ticks
// inside ε=0.001 of the candidate baseline with layout / vv.width / raw
// unchanged (resizes and scrolls never count, hidden never accumulates, the
// count saturates, raw open/close after the settle never resets it); a
// scale<1 step and the trip BACK into the band exit through the frozen edge
// paying 0 and book NO new recovery latch (D-B / D-D scaleStepNoLatchExit),
// so post-settle re-entry rides the unlocked 25% line identically for
// single- and multi-step arrivals; the raw > 1 entry floor, the same-geometry
// decrease exit and the 25% / 50% lines stay frozen; and the ownership caliber is
// the Phase 3 foreground-host admission (AUTH-20261105-P3-OWNERSHIP: the editable
// test PLUS the in-pass walk to the SHOWN foreground host — the former D-A plan B
// generic predicate and its registered R2 known-deviation Web-input frames are
// superseded, bare Web inputs no longer admit; testdata D2-7 / D2-7b).
// Same slicing harness as TestViewportHeightHandling; skips when node is
// absent.
func TestZoomScaleAvoidance(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping D2 zoom scale JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/zoom_scale.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/zoom_scale.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestViewportDebugHandling runs the issue #116 diagnostic client tests
// (testdata/viewport_debug.test.mjs): geometry-only snapshots, two-frame and
// settled captures, bounded/coalesced uploads, retry, pause and stop. The Go
// wrapper makes `go test` enforce the same shipped static asset; Node absence
// skips here, while CI runs the file directly.
func TestViewportDebugHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping viewport diagnostics JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/viewport_debug.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/viewport_debug.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestTtyResizeRefit runs the issue #116 PTY resize-timing client tests
// (testdata/tty_resize_refit.test.mjs): a local fit stays on screen and is never
// repainted at the previous applied ack, the throttle's trailing edge delivers the
// newest size, a refusal is not remembered as sent, and every teardown disarms the
// pending send. The Go wrapper makes `go test` enforce the same shipped static
// asset; Node absence skips here.
func TestTtyResizeRefit(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping PTY resize refit JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/tty_resize_refit.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/tty_resize_refit.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestNarrowDrawerHandling runs the Node unit tests for the issue #100 L2
// breakpoint / drawer layer (testdata/narrow_drawer.test.mjs): the R14
// viewport-dispatched default for a missing / unparseable persisted value
// (narrow first-load defaults to the closed drawer, an explicit persisted
// value always wins — the §5.3-5 desktop-collapsed-user case needs no
// special case), the availability guards around matchMedia, and the R7
// mask's close path running through the same single .collapsed class and
// shared mw.ui.sidebarCollapsed key as the toggle button and Ctrl/Cmd+B
// (no second state variable, plan §3.1).
//
// Same arrangement as TestViewportHeightHandling: the cases slice the
// shipped index.html and run against stubbed browser state, this wrapper
// makes `go test` enforce them, and the file lives in testdata/ because
// static/* is embedded and served to every browser. Skips when node is
// absent.
func TestNarrowDrawerHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping narrow drawer JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/narrow_drawer.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/narrow_drawer.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestTouchInteractionHandling runs the Node unit tests for the issue #100
// L3 touch-interaction layer (testdata/touch_interaction.test.mjs): the
// sidebar split-panel drag on Pointer Events — pointerdown captures the
// pointer (setPointerCapture), move/up/cancel listeners register and clean
// up, pointercancel ends the drag like pointerup, touch/pen/mouse share one
// path, the clamp math (minTop 120 / minBottom 100) is unchanged, and a
// throwing setPointerCapture degrades to the listener-based drag.
//
// Same arrangement as TestNarrowDrawerHandling: the cases slice the shipped
// index.html and run against stubbed browser state, this wrapper makes
// `go test` enforce them, and the file lives in testdata/ because static/*
// is embedded and served to every browser. Skips when node is absent.
func TestTouchInteractionHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping touch interaction JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/touch_interaction.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/touch_interaction.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestTerminalTouchScrollHandling runs the Node unit tests for the issue
// #100 R17 terminal touch-scroll mapping (testdata/terminal_touch_scroll.test.mjs):
// the natural-direction scrollLines mapping (negative count toward old
// content), the signed remainder accumulator across events, multi-finger
// abort, the unconditional non-passive preventDefault page lock that holds
// even with no active session, and the touchend/touchcancel full reset.
//
// Same arrangement as TestTouchInteractionHandling: the cases slice the
// shipped index.html and run against stubbed browser state, this wrapper
// makes `go test` enforce them, and the file lives in testdata/ because
// static/* is embedded and served to every browser. Skips when node is
// absent.
func TestTerminalTouchScrollHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping terminal touch scroll JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/terminal_touch_scroll.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/terminal_touch_scroll.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestQuickKeysHandling runs the Node unit tests for the terminal quick-keys
// panel (testdata/quick_keys.test.mjs) — the full R18–R22 surface: the byte
// table with its application-cursor-keys branch, the derived panel
// visibility with the hide-path content reset, the instance-binding round
// trip, the pointerdown toggle/send handlers, the IME composition queue
// flushing to the composing session (the delivery path tolerating a disposed
// term), the
// paste pipeline with its cap-before-wrap order and session attribution,
// the two clipboard paths with the on-screen fallback state, the viewport
// extractor, and the selection-first / viewport-fallback copy matrix.
//
// Same arrangement as TestTerminalTouchScrollHandling: the cases slice the
// shipped index.html and run against stubbed browser state, this wrapper
// makes `go test` enforce them. Skips when node is absent.
func TestQuickKeysHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping quick keys JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/quick_keys.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/quick_keys.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestMonitorAlertsHandling runs the Node unit tests for the issue #111 P2
// Resource Monitor enhancement (testdata/monitor_alerts.test.mjs): the
// status-bar alert badge (worst-severity class + count text, Transport text
// untouched), the modal alerts strip rendered verbatim from the server's
// display triple with escaping, the expandable subtree detail (top-N +
// "and M more" arithmetic + the walk-capped note), the measured footnote
// that replaced the "children not counted" disclaimer (its boundary
// sentence is the visibility contract), and the ~10s alert-poll lifecycle.
//
// Same arrangement as TestQuickKeysHandling: the cases slice the shipped
// index.html and run against stubbed browser state, this wrapper makes
// `go test` enforce them. Skips when node is absent.
func TestMonitorAlertsHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping monitor alerts JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/monitor_alerts.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/monitor_alerts.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestResponsiveLayerChangelogCounts extends the issue #95 guard
// (TestTerminalStatusChangelogCount) to the four behavioral files behind
// the v0.6.0 responsive plan: each CHANGELOG entry quotes its file's
// scenario count in English number words ("seventeen #99 scenarios",
// "seven new issue #100 L1 scenarios", ...), and a hand-maintained word in
// prose drifts silently. Derive each count from `grep -c '^test('` and
// require every occurrence of that entry's phrase to say the same number.
// Unlike the terminal-status phrase (whose fixed "Pinned by N" wording the
// #95 guard owns), these entries use distinct per-layer phrasing, so the
// guard is per-file: a wrong or missing word fails here.
func TestResponsiveLayerChangelogCounts(t *testing.T) {
	// English number words the scenario counts can currently spell (extend
	// as files grow).
	words := map[string]int{
		"one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
		"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
		"eleven": 11, "twelve": 12, "thirteen": 13, "fourteen": 14,
		"fifteen": 15, "sixteen": 16, "seventeen": 17, "eighteen": 18,
		"nineteen": 19, "twenty": 20,
	}
	changelog, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	for _, tc := range []struct {
		file string
		// one capture group: the English number word preceding the phrase
		phrase string
		// optional case filter. The default counts the file's TOTAL; the R17
		// entry claims only its own named scenarios because issue #117 added
		// sibling cases to the same file without rewriting published history.
		casePattern string
	}{
		{"testdata/sidebar_collapse.test.mjs", `#99 scenarios`, ""},
		{"testdata/viewport_height.test.mjs", `new issue #100 L1 scenarios`, ""},
		{"testdata/narrow_drawer.test.mjs", `new issue #100 L2 scenarios`, ""},
		{"testdata/touch_interaction.test.mjs", `new issue #100 L3 scenarios`, ""},
		{"testdata/terminal_touch_scroll.test.mjs", `new issue #100 R17 scenarios`, `(?m)^test\("issue #100 R17:`},
		{"testdata/quick_keys.test.mjs", `issue #100 quick-keys scenarios`, ""},            // the file's TOTAL (PR1 subset uses unguarded wording per the house rule)
		{"testdata/monitor_alerts.test.mjs", `cases — that file's total`, ""},              // #111 P2 entry's total claim (issue #95: a count in prose must be pinned). DIGITS on purpose: 23 has no single English word, and the hyphenated "twenty-three" would make `(\w+)` capture only "three" — which is why the digits branch below exists.
		{"testdata/ios_ime_direct_input.test.mjs", `new issue #115 ios-ime scenarios`, ""}, // #115 bridge rescue matrix; the phrase is distinct from the seven above, and the entry's count word ("twenty") must equal the file's `^test(` total (issue #95).
	} {
		src, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatalf("read %s: %v", tc.file, err)
		}
		casePattern := tc.casePattern
		if casePattern == "" {
			casePattern = `(?m)^test\(`
		}
		cases := len(regexp.MustCompile(casePattern).FindAll(src, -1))
		if cases == 0 {
			t.Fatalf("no node --test cases found in %s — the slice anchors probably moved", tc.file)
		}
		re := regexp.MustCompile(`(\w+) ` + regexp.QuoteMeta(tc.phrase))
		matches := re.FindAllSubmatch(changelog, -1)
		if len(matches) == 0 {
			t.Fatalf("CHANGELOG.md no longer quotes a count for %q — add the phrase or update this guard", tc.phrase)
		}
		for _, m := range matches {
			word := strings.ToLower(string(m[1]))
			got, ok := words[word]
			if !ok {
				// Digits are allowed too — compound totals past twenty have
				// no single English word (and hyphenated forms would make
				// (\w+) capture only the last segment).
				if n, err := strconv.Atoi(word); err == nil {
					got, ok = n, true
				}
			}
			if !ok {
				t.Fatalf("CHANGELOG.md spells the %q count as %q — extend the word map in this guard", tc.phrase, word)
			}
			if got != cases {
				t.Errorf("CHANGELOG.md says %s %q but %s has %d cases — keep the wording and the guard in sync (issue #95)", word, tc.phrase, tc.file, cases)
			}
		}
	}
}

// TestTerminalStatusChangelogCount keeps the CHANGELOG's coverage claim honest.
// The entry quotes the number of `node --test` cases, and that number drifted
// wrong twice while the cases were still being added (17, then 22, then 26 for
// a file holding 27) — a hand-maintained count in prose is a claim nobody
// checks. Derive it here instead: count the cases, then require the entry to
// say the same thing.
//
// Issue #95: EVERY occurrence of the claim phrase must equal the derived
// count, not just the first match. The previous first-match lookup silently
// re-anchored the guard to whichever entry happened to sit highest in the
// file (entries are prepended in reverse chronological order), so a new
// entry quoting the phrase with a stale number would both hijack the
// constraint and leave the real claim unchecked. Requiring every occurrence
// to match makes the phrase position-independent — it now means "the file's
// total case count" wherever it appears (subset counts use different
// phrasing, e.g. #83's "fourteen new #83 cases"). Of the issue's two
// proposals this was chosen over per-entry anchoring as the simpler
// invariant to keep unambiguous as entries accumulate.
func TestTerminalStatusChangelogCount(t *testing.T) {
	src, err := os.ReadFile("testdata/terminal_status.test.mjs")
	if err != nil {
		t.Fatalf("read testdata/terminal_status.test.mjs: %v", err)
	}
	cases := len(regexp.MustCompile(`(?m)^test\(`).FindAll(src, -1))
	if cases == 0 {
		t.Fatal("no node --test cases found; the slice anchors probably moved")
	}

	changelog, err := os.ReadFile("../../CHANGELOG.md")
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	claims := regexp.MustCompile(`Pinned by (\d+) `+"`"+`node --test`+"`"+` cases`).FindAllSubmatchIndex(changelog, -1)
	if len(claims) == 0 {
		t.Fatal("CHANGELOG.md no longer says \"Pinned by N `node --test` cases\"")
	}
	for _, loc := range claims {
		num := changelog[loc[2]:loc[3]]
		// Report the line so a multi-occurrence violation needs no grep.
		line := 1 + strings.Count(string(changelog[:loc[0]]), "\n")
		if got, err := strconv.Atoi(string(num)); err != nil || got != cases {
			t.Errorf("CHANGELOG.md:%d claims %s `node --test` cases but testdata/terminal_status.test.mjs has %d — EVERY occurrence of the phrase must state the file's total (issue #95)",
				line, num, cases)
		}
	}
}

// TestTerminalStatusLivenessHeartbeatContract pins the client half of the
// issue #83 wire contract to its server counterpart, as a source-anchor test
// (the behavioural half lives in the node cases). The pieces are individually
// easy to "fix" in a way that silently unfixes the whole: whitelisting
// "ping" but not "pong" paints pong JSON into the terminal; stamping only
// the control branch (not the top of onmessage) leaves binary-only traffic
// looking stale; initializing the fields in one factory but not the other
// is the drift this repo has already been bitten by twice. And the three
// numbers only form a safe margin together (server ping 10s × 3 = client
// threshold 30s < server read deadline 45s), so all three are pinned here in
// one place against the server's const block.
func TestTerminalStatusLivenessHeartbeatContract(t *testing.T) {
	index := fetchIndexHTML(t)
	pty, err := os.ReadFile("static/kinds/pty.js")
	if err != nil {
		t.Fatalf("read kinds/pty.js: %v", err)
	}
	appSrc, err := os.ReadFile("../app/app.go")
	if err != nil {
		t.Fatalf("read internal/app/app.go: %v", err)
	}

	// The whitelist guard must enumerate ping AND pong: parseTTYControlMessage
	// returning null for either means that frame paints as literal text.
	if !strings.Contains(index, `msg.type !== "ping" && msg.type !== "pong"`) {
		t.Fatal(`parseTTYControlMessage must whitelist both "ping" and "pong" (issue #83)`)
	}
	// Issue #98: the TEXT ping heartbeat and the sync offset echo are
	// opt-in on both halves of the wire — the client must DECLARE the
	// capabilities and the server must GATE on them (a client without the
	// whitelist would paint the ping frame every 10s and the sync frame
	// once per connect).
	if !strings.Contains(index, "&caps=ping,sync") {
		t.Fatal(`connectTTY must declare caps=ping,sync so the server sends the TEXT ping heartbeat and the sync offset echo (issue #98)`)
	}
	if !strings.Contains(string(appSrc), `ttyClientHasCap(caps, "ping")`) {
		t.Fatal("the server must gate the TEXT ping heartbeat on the client's caps opt-in (issue #98)")
	}
	if !strings.Contains(string(appSrc), `ttyClientHasCap(caps, "sync")`) {
		t.Fatal("the server must gate the sync offset echo on the client's caps opt-in (issue #98)")
	}
	if !strings.Contains(string(appSrc), `r.URL.Query()["since"]`) {
		t.Fatal("the sync echo must also flow to a client presenting an explicit since cursor — the inferred #87-era opt-in (issue #98 review round 2)")
	}
	if !strings.Contains(string(appSrc), `r.URL.Query()["caps"]`) {
		t.Fatal(`caps must be scanned across ALL repeated parameter values (Query()["caps"]), not Get's first value only`)
	}
	// The stamp must be the FIRST thing ws.onmessage does - before any
	// branch - so EVERY frame (control or binary) refreshes it. Anchoring on
	// the following line proves nothing was reordered between them.
	if !strings.Contains(index, "session.lastDataAt = Date.now();\n                    const controlMsg = parseTTYControlMessage(ev.data);") {
		t.Fatal("ws.onmessage must stamp lastDataAt at its very top, before parseTTYControlMessage (issue #83)")
	}
	// Both session factories initialize the two new fields identically.
	for name, src := range map[string]string{"index.html": index, "kinds/pty.js": string(pty)} {
		for _, field := range []string{"lastDataAt: 0,", "ttyLivenessTimer: null,"} {
			if !strings.Contains(src, field) {
				t.Fatalf("%s must initialize the liveness field %q (factories must not drift, issue #83)", name, field)
			}
		}
	}
	// The interval is cleared on every teardown path: clear-before-arm in
	// the ready handler, onclose, disconnectTTY (which detaches onclose
	// before closing, so it is the ONLY clear on that path), and startSSE
	// (the transport it replaces dies with the socket). The watchdog's
	// supersede guard clears its OWN captured handle, so it is not one of
	// these four. Four clears minimum or a reconnect stacks a duplicate
	// watchdog.
	if n := strings.Count(index, "clearInterval(session.ttyLivenessTimer)"); n < 4 {
		t.Fatalf("index.html has %d clearInterval(session.ttyLivenessTimer) sites, want >= 4 (arm/onclose/disconnectTTY/startSSE, issue #83)", n)
	}
	// Two shapes, split on socket existence (FIX-T). The SOCKET branch must
	// keep the three-step teardown CONTIGUOUS and in order: disconnectTTY,
	// then force IDLE - disconnectTTY leaves 'DISCONNECTING' (staleness
	// requires a socket), and connectTTY on that would stall ~1.05s in its
	// 100ms state wait-loop - then arm the retry AFTER disconnectTTY
	// cleared any previous one. The NO-socket branch is the connection-
	// overlay recovery, where the user is waiting: it must connect
	// IMMEDIATELY with no backoff, because there is no socket to flap
	// against - a refactor that quietly re-adds the 5000ms delay there is
	// exactly what the null-branch anchor forbids.
	hStart := strings.Index(index, "function reconnectStaleTTY(session) {")
	if hStart < 0 {
		t.Fatal("reconnectStaleTTY helper missing - the stale reconnects must share one teardown shape (issue #83)")
	}
	helper := index[hStart:]
	if end := strings.Index(helper, "\n        }"); end >= 0 {
		helper = helper[:end]
	}
	if !strings.Contains(helper, "disconnectTTY(session);\n            session.ttyState = 'IDLE';\n            armTTYBackoffReconnect(session);") {
		t.Fatal("the socket branch must stay disconnect -> force IDLE -> arm retry, contiguously in that order (issue #83; #114 arms it through armTTYBackoffReconnect)")
	}
	nullAt := strings.Index(helper, "if (!session.ttySocket) {")
	immediateAt := strings.Index(helper, "session.ttyState = 'IDLE';\n                connectTTY(session);\n                return;")
	if nullAt < 0 || immediateAt < 0 || nullAt > immediateAt {
		t.Fatal("the no-socket branch must connect immediately, no backoff on overlay recovery (issue #83 FIX-T)")
	}
	if n := strings.Count(index, "reconnectStaleTTY(session);"); n < 3 {
		t.Fatalf("index.html has %d reconnectStaleTTY call sites, want >= 3 (watchdog / poll / reconnectRunning, issue #83)", n)
	}
	// The numbers, paired with the server's const block, and the margin
	// COMPUTED rather than eyeballed: the client threshold is exactly 3x
	// the server ping and strictly under the server read deadline, and the
	// watchdog ticks well inside the threshold.
	num := func(re, src, what string) int {
		m := regexp.MustCompile(re).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("%s not found - constant moved its shape (issue #83)", what)
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		return v
	}
	pingSec := num(`ttyPingInterval = (\d+) \* time\.Second`, string(appSrc), "server ttyPingInterval")
	readSec := num(`ttyReadDeadline = (\d+) \* time\.Second`, string(appSrc), "server ttyReadDeadline")
	checkMs := num(`const TTY_LIVENESS_CHECK_MS = (\d+);`, index, "client TTY_LIVENESS_CHECK_MS")
	staleMs := num(`const TTY_LIVENESS_STALE_MS = (\d+);`, index, "client TTY_LIVENESS_STALE_MS")
	// Issue #114 decision 2 replaced the fixed 5000ms reconnect delay with
	// exponential backoff: base 1s, cap 8s visible / 30s hidden, reset anchor
	// 60s after a closing sync. The node FIX-K/FIX-T cases arm exactly the
	// base (first step) via fireTimers(1000), so the base must stay 1000.
	delayMs := num(`const TTY_RECONNECT_BASE_MS = (\d+);`, index, "client TTY_RECONNECT_BASE_MS")
	if delayMs != 1000 {
		t.Fatalf("client TTY_RECONNECT_BASE_MS = %d, want 1000 - the node FIX-K/FIX-T cases arm exactly the first backoff step", delayMs)
	}
	capMs := num(`const TTY_RECONNECT_CAP_MS = (\d+);`, index, "client TTY_RECONNECT_CAP_MS")
	if capMs != 8000 {
		t.Fatalf("client TTY_RECONNECT_CAP_MS = %d, want 8000 (decision 2 R10: visible cap, no 30s black screen)", capMs)
	}
	capHiddenMs := num(`const TTY_RECONNECT_CAP_MS_HIDDEN = (\d+);`, index, "client TTY_RECONNECT_CAP_MS_HIDDEN")
	if capHiddenMs != 30000 {
		t.Fatalf("client TTY_RECONNECT_CAP_MS_HIDDEN = %d, want 30000 (decision 2: hidden cap)", capHiddenMs)
	}
	resetAliveMs := num(`const TTY_BACKOFF_RESET_ALIVE_MS = (\d+);`, index, "client TTY_BACKOFF_RESET_ALIVE_MS")
	if resetAliveMs != 60000 {
		t.Fatalf("client TTY_BACKOFF_RESET_ALIVE_MS = %d, want 60000 (decision 2 MED-1: 60s survival after closing sync)", resetAliveMs)
	}
	if capMs >= capHiddenMs {
		t.Fatalf("visible cap %dms must be under the hidden cap %dms (decision 2 R10)", capMs, capHiddenMs)
	}
	if staleMs != 3*pingSec*1000 {
		t.Fatalf("client threshold %dms is not 3x the %ds server ping - re-derive the margin (issue #83)", staleMs, pingSec)
	}
	if staleMs >= readSec*1000 {
		t.Fatalf("client threshold %dms is not under the %ds server read deadline - the browser must reap first and keep its cursor (issue #83)", staleMs, readSec)
	}
	if checkMs >= staleMs {
		t.Fatalf("watchdog tick %dms is not inside the threshold %dms", checkMs, staleMs)
	}
	// The watchdog sends the client probe (the round trip a server-only ping
	// cannot provide).
	if !strings.Contains(index, `ws.send(JSON.stringify({ type: "ping" }));`) {
		t.Fatal(`the watchdog must send the {"type":"ping"} probe (issue #83)`)
	}
	// The input gate lives in BOTH session factories, and the renderer's copy
	// can only reach the predicate through this export - the node FIX-A cases
	// drive the renderer against a harness that publishes the sliced function
	// itself, so without this anchor deleting the export line would quietly
	// revert kinds/pty.js to the readyState-only gate it shipped before #83
	// while every node case stayed green.
	if !strings.Contains(index, "window.isTTYHeartbeatStale = isTTYHeartbeatStale;") {
		t.Fatal("index.html must export isTTYHeartbeatStale for kinds/pty.js (issue #83 input gate)")
	}
	for name, src := range map[string]string{"index.html": index, "kinds/pty.js": string(pty)} {
		if !strings.Contains(src, "&& !isTTYHeartbeatStale(session);") &&
			!strings.Contains(src, "&& !(window.isTTYHeartbeatStale ? window.isTTYHeartbeatStale(session) : false);") {
			t.Fatalf("%s must gate its onData socket arm on the heartbeat stamp (issue #83)", name)
		}
	}
}

// TestTerminalStatusPollReconnectsStaleSocket pins the two guards that make
// the hasLiveTTYConnection staleness fix actually DO something. Stamping
// lastDataAt and then letting hasLiveTTYConnection return false is worthless
// if hasTerminalTransportInFlight still counts the dead-but-OPEN socket as
// "in flight" - every caller (poll promote, both activate() paths) would
// silently no-op and the frozen screen would survive the fix, which is the
// exact re-affirmation loop issue #83 is about.
func TestTerminalStatusPollReconnectsStaleSocket(t *testing.T) {
	index := fetchIndexHTML(t)
	for _, anchor := range []string{
		// The single-source predicate the fix consults, READY+OPEN-only so
		// CONNECTING sockets keep blocking exactly as before.
		"if (session.ttySocket && !stale) return true;",
		"if (session.ttyState && session.ttyState !== 'IDLE' && !stale) return true;",
		"return !isTTYHeartbeatStale(session);",
	} {
		if !strings.Contains(index, anchor) {
			t.Fatalf("GET / should include the staleness-aware guard %q (issue #83)", anchor)
		}
	}
	// ensureTerminalLiveTransport must have a reconnect arm for the stale
	// case, and it must sit between the (unchanged) in-flight guard and the
	// status check, so the poll is the PRIMARY detector that heals a
	// half-open socket within its 2s tick instead of silently returning
	// false forever. The arm must delegate to reconnectStaleTTY (the
	// teardown plus the documented backoff cadence live in one place) and
	// must return FALSE - the reconnect is queued, not live (FIX-K).
	start := strings.Index(index, "function ensureTerminalLiveTransport(session)")
	if start < 0 {
		t.Fatal("ensureTerminalLiveTransport no longer found")
	}
	body := index[start:]
	if end := strings.Index(body, "\n        }"); end >= 0 {
		body = body[:end]
	}
	staleAt := strings.Index(body, "if (isTTYHeartbeatStale(session)) {")
	guardAt := strings.Index(body, "if (hasTerminalTransportInFlight(session)) return false;")
	if guardAt < 0 {
		t.Fatal("the in-flight guard anchor must stay in ensureTerminalLiveTransport")
	}
	if staleAt < 0 {
		t.Fatal("ensureTerminalLiveTransport must gain the stale-socket reconnect arm (issue #83)")
	}
	if staleAt < guardAt {
		t.Fatal("the stale reconnect arm must run AFTER the in-flight guard, never before it")
	}
	if !strings.Contains(body[staleAt:], "reconnectStaleTTY(session);\n                return false;") {
		t.Fatal(`the stale arm must call reconnectStaleTTY(session) and return false - a queued reconnect is not a live transport (issue #83)`)
	}
	// The pre-existing non-stale connectTTY below the stale arm must stay
	// a bare connectTTY (that path has no socket to tear down; routing it
	// through the helper would needlessly delay a fresh first connect).
	after := body[staleAt:]
	if first, rest := strings.Index(after, "reconnectStaleTTY(session);"), strings.Index(after, "connectTTY(session);"); first < 0 || rest < 0 || first > rest {
		t.Fatal("the non-stale promotion path must keep its immediate bare connectTTY after the stale arm")
	}

	// FIX-V (the ROOT guard): connectTTY's leading disconnectTTY closes
	// and nulls the socket unconditionally, so any 'DISCONNECTING' left
	// behind describes a socket that no longer exists - normalising it to
	// IDLE before the wait-loop check is what keeps the #83-released
	// activation paths (loadLog().finally(connectTTY) with a stale socket
	// attached) out of the ~1.05s spin. Anchor order: guard, then check.
	cStart := strings.Index(index, "function connectTTY(session) {")
	if cStart < 0 {
		t.Fatal("connectTTY no longer found")
	}
	cBody := index[cStart:]
	if end := strings.Index(cBody, "\n        }"); end >= 0 {
		cBody = cBody[:end]
	}
	vAt := strings.Index(cBody, "if (!session.ttySocket) session.ttyState = 'IDLE';")
	wAt := strings.Index(cBody, "if (session.ttyState !== 'IDLE') {")
	if vAt < 0 {
		t.Fatal("connectTTY must carry the FIX-V stale-state guard (issue #83)")
	}
	if wAt < 0 || vAt > wAt {
		t.Fatal("the FIX-V guard must sit BEFORE the 'ttyState !== IDLE' wait-loop check, or the spin survives")
	}

	// FIX-U/FIX-W: reconnectRunningTerminalSessions must (a) leave an
	// armed retry alone and (b) route ONLY heartbeat-stale sessions
	// through the helper - non-stale (mid-CONNECTING, READY+CLOSED)
	// sessions keep the pre-#83 direct connectTTY at their old latency.
	rStart := strings.Index(index, "function reconnectRunningTerminalSessions() {")
	if rStart < 0 {
		t.Fatal("reconnectRunningTerminalSessions no longer found")
	}
	rBody := index[rStart:]
	if end := strings.Index(rBody, "\n        }"); end >= 0 {
		rBody = rBody[:end]
	}
	if !strings.Contains(rBody, "if (session.ttyReconnectTimer) continue;") {
		t.Fatal("reconnectRunningTerminalSessions must not cancel an armed retry (FIX-W, issue #83)")
	}
	if !strings.Contains(rBody, "if (isTTYHeartbeatStale(session)) {\n                        reconnectStaleTTY(session);\n                    } else {\n                        connectTTY(session);\n                    }") {
		t.Fatal("reconnectRunningTerminalSessions must route only stale sessions through the helper; the else-branch keeps the direct connectTTY (FIX-U, issue #83)")
	}
}

// TestIosImeDirectInputHandling runs the Node unit tests for the issue #115
// iOS/iPadOS Chinese-IME direct-commit rescue (testdata/ios_ime_direct_input.test.mjs):
// the bridge rescue matrix, sliced out of the shipped index.html banner block
// and driven against a stubbed textarea + xterm — the pure delta helpers (pure
// append, replace via DEL×removed + insert, pure shrink as a single DEL), the
// residual A/B/C/D watermark that suppresses a double send, the earliest-
// baseline rule across repeated 229 taps, the two-window no-swallow invariant,
// the bounded second chance and the unconditional failsafe close, blur flush-
// then-clear, the lastSeen guard against xterm's external textarea clears, per-
// code-point term.input so a whole multi-tap delta can never match
// isTerminalQueryResponse, the reentrancy flag excluding the bridge's own echo,
// term-scoped binding idempotency and re-bind after a term rebuild, the
// composing taps staying entirely out of the state machine, and the follow-up
// terminal-line model that reconciles windowless IME deletions (B-2/B-6) and
// mid-line compositions (B-1) with exact code-point DELs.
//
// Same arrangement as the seven wrappers above: the cases slice the shipped
// index.html and run against stubbed browser state, this wrapper makes `go test`
// enforce them, and the file lives in testdata/ instead of static/ because
// static/* is embedded and served to every browser. Skips when node is absent.
func TestIosImeDirectInputHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping ios-ime direct input JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/ios_ime_direct_input.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/ios_ime_direct_input.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

// TestIosImeBridgeMatchesVendoredBundle pins the removable ios-ime bridge
// (issue #115) to the state of the vendored xterm bundle it compensates for.
// It branches on a bundle FINGERPRINT, not a version number: `_pending229Baseline`
// is the CompositionHelper field upstream PR #5836 adds to repair the keyCode-
// 229 direct-commit path, and private field names survive unmangled in this
// build (the control `_dataAlreadySent` counts four), so a fingerprint hit means
// the vendored bundle genuinely carries the upstream fix while a miss means it
// does not — a predicate no routine upstream bump can spoof in either direction
// (plan §8.3, review N1/F2). Absent, the patch must be fully intact; present,
// every trace of the patch must already be gone. Every failure points at the
// §8.4 removal checklist — that red build is exactly what the guard is for.
func TestIosImeBridgeMatchesVendoredBundle(t *testing.T) {
	bundle, err := os.ReadFile("static/vendor/xterm/xterm.js")
	if err != nil {
		t.Fatalf("read vendored xterm bundle (CWD-relative — the Go test runs in internal/ui/, a repo-root path would fail on first run): %v", err)
	}
	upstreamFixed := strings.Count(string(bundle), "_pending229Baseline") >= 1

	const beginBanner = "// ==== ios-ime bridge (issue #115) BEGIN - removable block ===="
	const endBanner = "// ==== ios-ime bridge (issue #115) END - removable block ===="
	const bindingPoint = "ensureIosImeDirectInputBridge(session); // ios-ime-115 binding point"
	const changelogPhrase = "new issue #115 ios-ime scenarios"
	const checklist = "docs/plans/fix-issue115/plan.md §8.4"

	// CONTROL fingerprint (M3a), BEFORE the branch: the private-name fingerprint
	// METHOD is only trustworthy if a known-present private name actually hits
	// this unmangled build. _dataAlreadySent is that control (today it counts
	// 4); a zero hit means the minifier renamed private fields, which would
	// make the _pending229Baseline comparison below meaningless -- fail loudly.
	if n := strings.Count(string(bundle), "_dataAlreadySent"); n < 1 {
		t.Fatalf("control fingerprint _dataAlreadySent hits %d times (want >= 1) — the private-name fingerprint method is unreliable in this bundle (control hit 0), so the _pending229Baseline comparison is meaningless per %s", n, checklist)
	}
	// Signpost guard (M3b, plan §8.4 step 2): scripts/download-xterm.sh carries
	// the ios-ime-115 marker while the patch is live and sheds it when the patch
	// is removed, so the marker and the block can never drift apart. CWD is
	// internal/ui/, so the repo-root scripts dir is ../../scripts/.
	signpost, err := os.ReadFile("../../scripts/download-xterm.sh")
	if err != nil {
		t.Fatalf("read scripts/download-xterm.sh (CWD-relative ../../scripts/ — the Go test runs in internal/ui/): %v", err)
	}

	if upstreamFixed {
		// The vendored bundle carries the upstream fix: every trace of the
		// compensating patch must already be gone.
		index := fetchIndexHTML(t)
		for _, gone := range []string{beginBanner, endBanner, "function iosImeDeltaBytes", "function ensureIosImeDirectInputBridge", "iosImeSending"} {
			if strings.Contains(index, gone) {
				t.Fatalf("vendored bundle carries the upstream fix (_pending229Baseline) but index.html still ships %q — remove it per %s", gone, checklist)
			}
		}
		// §8.4 step 2: the binding-point call sites must go WITH the block.
		// The symbol loop above only pins the function definition — a partial
		// removal that leaves the marked call behind is a runtime
		// ReferenceError this guard would otherwise watch go green, so the
		// marker itself must count zero.
		if n := strings.Count(index, bindingPoint); n != 0 {
			t.Fatalf("vendored bundle carries the upstream fix but index.html still calls %q %d times — a dangling bridge call is a runtime ReferenceError with CI green; remove the binding points per %s", bindingPoint, n, checklist)
		}
		if _, err := os.Stat("testdata/ios_ime_direct_input.test.mjs"); err == nil {
			t.Fatalf("vendored bundle carries the upstream fix but testdata/ios_ime_direct_input.test.mjs still exists — remove it per %s", checklist)
		}
		goTest, err := os.ReadFile("terminal_status_test.go")
		if err != nil {
			t.Fatalf("read terminal_status_test.go: %v", err)
		}
		if strings.Contains(string(goTest), "TestIosImeDirectInputHandling") {
			t.Fatalf("vendored bundle carries the upstream fix but terminal_status_test.go still declares TestIosImeDirectInputHandling — remove it per %s", checklist)
		}
		// The guard-TABLE row is the §8.3 'guard 表行' item, so the phrase's
		// absence is asserted against THIS file — not CHANGELOG.md, whose
		// historical entry is retained per §8.4 step 7 (asserting its absence
		// there contradicted the retention step).
		if strings.Contains(string(goTest), changelogPhrase) {
			t.Fatalf("vendored bundle carries the upstream fix but terminal_status_test.go still carries the guard-table row quoting %q — the row must go per plan §8.3 (the historical CHANGELOG entry stays per §8.4 step 7)", changelogPhrase)
		}
		// §8.4 step 2: the signpost comment rides the removal -- with the
		// upstream fix present the ios-ime-115 marker must already be gone from
		// the download script too, else a future upgrade re-strands the removal.
		if strings.Contains(string(signpost), "ios-ime-115") {
			t.Fatalf("vendored bundle carries the upstream fix but scripts/download-xterm.sh still carries the ios-ime-115 signpost — remove it per %s", checklist)
		}
		return
	}

	// Fingerprint absent (today's state): the compensating patch must be intact.
	index := fetchIndexHTML(t)
	if n := strings.Count(index, beginBanner); n != 1 {
		t.Fatalf("index.html BEGIN banner occurs %d times, want exactly 1 — the removable block must stay contiguous and single per %s", n, checklist)
	}
	if n := strings.Count(index, endBanner); n != 1 {
		t.Fatalf("index.html END banner occurs %d times, want exactly 1 — the removable block must stay contiguous and single per %s", n, checklist)
	}
	for _, present := range []string{"function iosImeDeltaBytes", "function ensureIosImeDirectInputBridge", "iosImeSending"} {
		if !strings.Contains(index, present) {
			t.Fatalf("index.html lost the bridge symbol %q while the vendored bundle lacks the upstream fix — the patch must be intact per %s", present, checklist)
		}
	}
	if n := strings.Count(index, bindingPoint); n != 2 {
		t.Fatalf("index.html binding point %q occurs %d times, want exactly 2 (both session factories) per %s", bindingPoint, n, checklist)
	}

	// Zero-spill contract: the bridge must not touch the factories (review m14
	// + PR round) — asserted across EVERY touch-point spelling (camel, Pascal,
	// snake, kebab), never by line number.
	pty, err := os.ReadFile("static/kinds/pty.js")
	if err != nil {
		t.Fatalf("read kinds/pty.js: %v", err)
	}
	for _, pat := range []string{"iosIme", "IosIme", "ios_ime", "ios-ime"} {
		if n := strings.Count(string(pty), pat); n != 0 {
			t.Fatalf("kinds/pty.js has %d %q occurrences, want zero — the bridge must not spill into the factories (review m14) per %s", n, pat, checklist)
		}
	}
	// PRESENT branch: the patch is live, so the download-script signpost must
	// still carry the ios-ime-115 marker (it is shed only in §8.4 step 2, when
	// the fingerprint flips and this branch stops running).
	if !strings.Contains(string(signpost), "ios-ime-115") {
		t.Fatalf("vendored bundle lacks the upstream fix but scripts/download-xterm.sh lost the ios-ime-115 signpost — the compensation would be stranded on the next upgrade per %s", checklist)
	}

	// The legacy factory's onData gates stay put: the bridge's watermark sits
	// BEFORE them by design (accepted, MEDIUM-4), so the gates themselves must
	// never move or vanish. Slice by symbol, like the existing helper tests.
	cStart := strings.Index(index, "function createTerminalSession(id) {")
	if cStart < 0 {
		t.Fatalf("createTerminalSession no longer found — the legacy onData gate anchor moved per %s", checklist)
	}
	cBody := index[cStart:]
	end := strings.Index(cBody, "\n        }")
	if end < 0 {
		t.Fatalf("createTerminalSession's body terminator %q not found — the truncation idiom broke and the slice ran to EOF, so the gate assertions below could be satisfied by unrelated later text per %s", "\n        }", checklist)
	}
	cBody = cBody[:end]
	// The truncated slice must actually REACH the gate region: the onData
	// assignment anchor proves it, else an over-early truncation would make the
	// two gate assertions below vacuously pass on a slice that never got there.
	if !strings.Contains(cBody, "termDataDisposable") {
		t.Fatalf("the truncated createTerminalSession slice lost the onData anchor %q — the slice truncated too early and never reached the gate region, so the gate assertions below would be vacuous per %s", "termDataDisposable", checklist)
	}
	for _, gate := range []string{"isInstanceTerminalStatus(inst.status)", "isTerminalQueryResponse(data)"} {
		if !strings.Contains(cBody, gate) {
			t.Fatalf("createTerminalSession's onData body lost the gate %q — the bridge watermark sits before these gates by design and they must stay per %s", gate, checklist)
		}
	}

	// The bridge block's ONLY send port is term.input( — the app layer never
	// calls xterm internals (review M6). Slice by the banner delimiters.
	bStart := strings.Index(index, beginBanner)
	bEnd := strings.Index(index, endBanner)
	if bStart < 0 || bEnd < 0 || bStart > bEnd {
		t.Fatalf("the ios-ime bridge block is not delimited by its BEGIN/END banners in order per %s", checklist)
	}
	block := index[bStart:bEnd]
	if n := strings.Count(block, "term.input("); n < 1 {
		t.Fatalf("the bridge block has %d term.input( occurrences, want >= 1 — term.input is the only sanctioned send port per %s", n, checklist)
	}
	if n := strings.Count(block, ".triggerDataEvent("); n != 0 {
		t.Fatalf("the bridge block calls .triggerDataEvent( %d times, want zero — the app layer never calls xterm internals (review M6) per %s", n, checklist)
	}

	if _, err := os.Stat("testdata/ios_ime_direct_input.test.mjs"); err != nil {
		t.Fatalf("testdata/ios_ime_direct_input.test.mjs is missing while the vendored bundle lacks the upstream fix — the rescue matrix must exist per %s", checklist)
	}
	goTest, err := os.ReadFile("terminal_status_test.go")
	if err != nil {
		t.Fatalf("read terminal_status_test.go: %v", err)
	}
	if !strings.Contains(string(goTest), "TestIosImeDirectInputHandling") {
		t.Fatalf("terminal_status_test.go lost TestIosImeDirectInputHandling while the vendored bundle lacks the upstream fix per %s", checklist)
	}
}

// TestInstanceActionStateHandling runs the Node unit tests for the header
// instance-action pure button state machine (testdata/instance_actions.test.mjs):
// Start / Stop / Retry Stop / Delete project hidden, disabled and aria-busy from
// getInstanceActionModel (Start two-stage progress/2s reveal to Stop, Stop S1 2s
// then S2a or S2b Retry Stop), handlers re-verify ids via the same model before
// any request, acquirePending deduplicates HTTP submits, and hidden focused
// buttons fall back to the active tab then blur. Same arrangement as
// TestTerminalStatusHandling: the file lives in testdata/ because static/* is
// embedded and served to every browser. Skips when node is absent.
func TestInstanceActionStateHandling(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not on PATH; skipping instance action JS tests")
	}
	out, err := exec.Command(node, "--test", "testdata/instance_actions.test.mjs").CombinedOutput()
	if err != nil {
		t.Fatalf("node --test testdata/instance_actions.test.mjs: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
