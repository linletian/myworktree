// Behavioral tests for the terminal quick-keys panel (issue #100 input
// gap; docs/plans/feature-v0.6.0-terminal-quick-keys/) — the FULL R18–R22
// surface: the byte table with its application-cursor-keys branch and the
// pointerdown send/toggle handlers (R20), the derived panel visibility +
// content-state reset and the instance-binding round trip (R19), the IME
// composition queue with its flush ownership (R20/§3.3), and — since PR2 —
// the paste pipeline with its cap-before-wrap order, the two clipboard
// paths with session attribution, the on-screen fallback state, and the
// selection-first / viewport-fallback copy (R21/R22). Everything is
// sliced from the shipped index.html (functions AND the module-level
// clipboard state) and driven against stubbed browser state — no copies
// (§6 discipline), so a drift between the slice anchors and the served
// source fails loudly at slice time. Run:
// node --test testdata/quick_keys.test.mjs
// (also wired into terminal_status_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");

// --- source slicing helpers (same approach as terminal_touch_scroll.test.mjs) ---

function inlineScript(html) {
  const start = html.lastIndexOf("<script>");
  const end = html.indexOf("</script>", start);
  assert.ok(start > 0 && end > start, "could not locate index.html's inline <script> block");
  return html.slice(start + "<script>".length, end);
}

// Input assumptions (§6 helper discipline): brace matching does NOT skip
// braces inside comments or strings — a sliced block whose comments/strings
// are not brace-balanced truncates and fails loudly at evaluation time.
function sliceBlock(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  let depth = 0;
  for (let i = src.indexOf("{", start); i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") {
      depth--;
      if (depth === 0) return src.slice(start, i + 1);
    }
  }
  throw new Error(`unbalanced braces while slicing ${JSON.stringify(header)}`);
}

// Slices a single `const X = ...;` statement up to its terminator.
function sliceStatement(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  const end = src.indexOf(";", start);
  assert.notEqual(end, -1, `no statement terminator after ${JSON.stringify(header)}`);
  return src.slice(start, end + 1);
}

// --- index.html harness -----------------------------------------------------

const factory = new Function("deps", `
  "use strict";
  const { state, document, navigator, updateStatus, getActiveTerminalSession, WebSocket, EventSource } = deps;
  ${sliceStatement(inlineScript(indexSource), "const QUICK_KEYS_PASTE_MAX_CHARS")}
  ${sliceStatement(inlineScript(indexSource), "let quickKeysPasteSession = null;")}
  ${sliceStatement(inlineScript(indexSource), "let quickKeysHintTimer = null;")}
  ${[
    // issue #150 T03: sendQuickKeyBytes consults the SHARED availability
    // predicate before the composition queue (PLAN §2.3), so the predicate and
    // its own dependencies are sliced in from the shipped page rather than
    // stubbed — the queue gate is driven against the production rule.
    "const TTY_LIVENESS_STALE_MS",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isTTYHeartbeatStale",
    "function isTTYWsInputReady",
    "function isTTYSSEInputReady",
    "function isTTYInputReady",
  ].map(h => sliceBlock(inlineScript(indexSource), h)).join("\n\n")}
  ${[
    "function quickKeyBytes",
    "function deriveQuickKeysVisibility",
    "function resetQuickKeysPanelContent",
    "function syncQuickKeysPanel",
    "function ensureQuickKeysImeBinding",
    "function flushQuickKeysQueue",
    "function sendQuickKeyBytes",
    "function sendQuickKey(key, event)",
    "function toggleQuickKeysPanel(event)",
    "function normalizePasteNewlines",
    "function stripBracketedPasteMarkers",
    "function maybeWrapBracketedPaste",
    "function extractViewportText",
    "function deliverQuickKeysPaste",
    "function quickKeyPaste(event)",
    "function enterQuickKeysPasteFallback(session)",
    "function quickKeysPasteCaptured(event)",
    "function cancelQuickKeysPaste(event)",
    "function showQuickKeysHint(msg)",
    "function quickKeyCopy(event)",
    "function writeQuickKeysClipboard",
    "function fallbackExecCommandCopy",
  ].map(h => sliceBlock(inlineScript(indexSource), h)).join("\n\n")}
  return {
    quickKeyBytes,
    deriveQuickKeysVisibility,
    resetQuickKeysPanelContent,
    syncQuickKeysPanel,
    ensureQuickKeysImeBinding,
    flushQuickKeysQueue,
    sendQuickKeyBytes,
    sendQuickKey,
    toggleQuickKeysPanel,
    normalizePasteNewlines,
    stripBracketedPasteMarkers,
    maybeWrapBracketedPaste,
    extractViewportText,
    deliverQuickKeysPaste,
    quickKeyPaste,
    enterQuickKeysPasteFallback,
    quickKeysPasteCaptured,
    cancelQuickKeysPaste,
    showQuickKeysHint,
    quickKeyCopy,
    writeQuickKeysClipboard,
    fallbackExecCommandCopy,
    pasteOwner: () => quickKeysPasteSession,
  };
`);

function makePanel() {
  const classes = new Set();
  return {
    classes,
    classList: {
      add: (c) => classes.add(c),
      toggle: (c, on) => { if (on) classes.add(c); else classes.delete(c); },
      remove: (c) => classes.delete(c),
      contains: (c) => classes.has(c),
    },
  };
}

function makeSession(id) {
  const inputCalls = [];
  const imeListeners = new Map();
  return {
    id,
    inputCalls,
    composing: false,
    quickKeysOpen: false,
    // issue #150 (decision source: TASK.md:80 — the pre-#150 quick-keys cases
    // never consulted transport state, so they carry no transport shape at
    // all). sendQuickKeyBytes now reads the shared PLAN §2.1 predicate, so
    // every pre-existing queue/flush/paste case needs a session the predicate
    // really reads as AVAILABLE: READY + OPEN + a fresh heartbeat stamp, no
    // SSE. The availability CONTRACT cases set these fields explicitly to the
    // blocked shape, which is what keeps those cases honest.
    ttyState: "READY",
    ttySocket: { readyState: 1, send() {} },
    lastDataAt: Date.now(),
    logStream: null,
    term: {
      rows: 24,
      input(bytes) { inputCalls.push(bytes); },
      modes: { applicationCursorKeysMode: false },
      textarea: {
        addEventListener(type, fn) { imeListeners.set(type, fn); },
      },
    },
    fireIme: (type) => { if (imeListeners.has(type)) imeListeners.get(type)(); },
    imeBound: () => imeListeners.size,
  };
}

function quickKeysHarness({ navigatorStub = {} } = {}) {
  const panel = makePanel();
  const pasteTextarea = { value: "stale", focused: 0, focus() { this.focused++; } };
  // issue #177 T7: the independent Copy hint element — captured so the R22
  // cases assert hint state instead of updateStatus (Transport) calls.
  const hintEl = { textContent: "", hidden: true };
  const statusCalls = [];
  const execCalls = [];
  const created = [];
  let execOk = true;
  let active = null;
  const documentStub = {
    getElementById: (id) => {
      if (id === "quick-keys-panel") return panel;
      if (id === "quick-keys-paste-textarea") return pasteTextarea;
      if (id === "status-bar-hint") return hintEl;
      return null;
    },
    createElement: () => {
      const ta = {
        value: "", style: {}, attrs: {}, selected: false, focusedTa: false,
        setAttribute(k, v) { this.attrs[k] = v; },
        focus() { this.focusedTa = true; },
        select() { this.selected = true; },
      };
      created.push(ta);
      return ta;
    },
    body: {
      appendChild(ta) { return ta; },
      removeChild(ta) { return ta; },
    },
    execCommand: (cmd) => { execCalls.push(cmd); return execOk; },
  };
  const api = factory({
    state: { authExpired: false },
    document: documentStub,
    navigator: navigatorStub,
    updateStatus: (msg) => statusCalls.push(msg),
    getActiveTerminalSession: () => active,
    WebSocket: { OPEN: 1 },
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
  });
  return {
    api, panel, pasteTextarea, hintEl, statusCalls, execCalls, created,
    setExecOk: (v) => { execOk = v; },
    setActive: (s) => { active = s; }, getActive: () => active,
  };
}

// issue #177 T7: capture showQuickKeysHint's auto-hide timers without
// waiting 2500ms — the sliced function resolves bare setTimeout /
// clearTimeout, so patching the globals around a call records the timer
// and proves a newer hint clears the previous one. Callers MUST restore()
// before any real setTimeout await.
function fakeHintTimers() {
  const realSetTimeout = globalThis.setTimeout;
  const realClearTimeout = globalThis.clearTimeout;
  const timers = [];
  const cleared = [];
  let nextId = 1;
  globalThis.setTimeout = (cb, ms) => { const id = nextId++; timers.push({ id, cb, ms }); return id; };
  globalThis.clearTimeout = (id) => { cleared.push(id); };
  return {
    timers, cleared,
    restore() { globalThis.setTimeout = realSetTimeout; globalThis.clearTimeout = realClearTimeout; },
  };
}

async function flushMicrotasks() {
  for (let i = 0; i < 5; i++) await Promise.resolve();
}

// --- R20: byte table ----------------------------------------------------------

test("quick keys R20: the byte table sends every built-in key, with the arrow SS3/CSI branch on applicationCursorKeysMode", () => {
  const h = quickKeysHarness();
  const fixed = {
    esc: "\x1b", tab: "\t", "shift-tab": "\x1b[Z",
    "ctrl-c": "\x03", "ctrl-d": "\x04", "ctrl-s": "\x13",
  };
  for (const [key, bytes] of Object.entries(fixed)) {
    assert.equal(h.api.quickKeyBytes(key, false), bytes, `${key} (mode off)`);
    assert.equal(h.api.quickKeyBytes(key, true), bytes, `${key} (mode on)`);
  }
  const csi = { up: "\x1b[A", down: "\x1b[B", right: "\x1b[C", left: "\x1b[D" };
  const ss3 = { up: "\x1bOA", down: "\x1bOB", right: "\x1bOC", left: "\x1bOD" };
  for (const key of Object.keys(csi)) {
    assert.equal(h.api.quickKeyBytes(key, false), csi[key], `${key} sends CSI when applicationCursorKeysMode is off`);
    assert.equal(h.api.quickKeyBytes(key, true), ss3[key], `${key} sends SS3 when applicationCursorKeysMode is on`);
  }
  assert.equal(h.api.quickKeyBytes("nonsense", false), null, "unknown keys send nothing");
});

test("quick keys R20: sendQuickKeyBytes goes through term.input — the shared onData gate, direct when not composing", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  h.api.sendQuickKeyBytes(s, "\x1b");
  assert.deepEqual(s.inputCalls, ["\x1b"], "direct term.input when no composition is active");

  // sendQuickKey: reads term.modes.applicationCursorKeysMode LIVE at send
  // time (never cached) and preventDefaults the pointer event (§3.3).
  s.term.modes.applicationCursorKeysMode = true;
  let ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.sendQuickKey("up", ev);
  assert.equal(ev.prevented, true, "sendQuickKey preventDefaults the pointerdown");
  assert.deepEqual(s.inputCalls.slice(-1), ["\x1bOA"], "mode on at send time -> SS3");
  s.term.modes.applicationCursorKeysMode = false;
  ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.sendQuickKey("up", ev);
  assert.equal(ev.prevented, true, "preventDefault on the second tap too");
  assert.deepEqual(s.inputCalls.slice(-1), ["\x1b[A"], "mode off at send time -> CSI");

  // Ctrl+S (^S) is mode-independent and rides the same shared send path.
  for (const mode of [false, true]) {
    s.term.modes.applicationCursorKeysMode = mode;
    ev = { prevented: false, preventDefault() { this.prevented = true; } };
    h.api.sendQuickKey("ctrl-s", ev);
    assert.equal(ev.prevented, true, "ctrl-s preventDefaults");
    assert.deepEqual(s.inputCalls.slice(-1), ["\x13"], `ctrl-s sends \\x13 with applicationCursorKeysMode=${mode}`);
  }
});

// --- R19: derived visibility + content reset ----------------------------------

test("quick keys R19: visibility derives from the active session's flag — no session hides, flag off hides, flag on shows", () => {
  const h = quickKeysHarness();
  h.setActive(null);
  assert.equal(h.api.deriveQuickKeysVisibility(null), false, "no session -> hidden");
  const s = makeSession("a");
  h.setActive(s);
  assert.equal(h.api.deriveQuickKeysVisibility(s), false, "flag unset -> hidden");
  s.quickKeysOpen = true;
  assert.equal(h.api.deriveQuickKeysVisibility(s), true, "flag set -> visible");

  // toggleQuickKeysPanel (the entry button's pointerdown handler): flips
  // the flag and runs the SAME sync — open -> close -> open — and is a
  // no-op without a session. The event is preventDefaulted (§3.3).
  s.quickKeysOpen = false;
  let ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.toggleQuickKeysPanel(ev);
  assert.equal(ev.prevented, true, "toggle preventDefaults the pointerdown");
  assert.equal(s.quickKeysOpen, true, "first tap opens");
  assert.ok(h.panel.classes.has("open"), "the sync after the toggle opens the panel");
  ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.toggleQuickKeysPanel(ev);
  assert.equal(s.quickKeysOpen, false, "second tap is the ONLY manual collapse (§3.2)");
  assert.ok(!h.panel.classes.has("open"), "the sync after the toggle closes the panel");
  ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.toggleQuickKeysPanel(ev);
  assert.equal(s.quickKeysOpen, true, "third tap reopens");

  // No active session: nothing to toggle, no exception.
  h.setActive(null);
  s.quickKeysOpen = false;
  ev = { prevented: false, preventDefault() { this.prevented = true; } };
  assert.doesNotThrow(() => h.api.toggleQuickKeysPanel(ev), "no session must not throw");
  assert.equal(s.quickKeysOpen, false, "a toggle with no active session touches no flag");
});

test("quick keys R19: sync flips the panel class and resets the paste-fallback content state on EVERY hide path", () => {
  const h = quickKeysHarness();
  const a = makeSession("a");
  h.setActive(a);
  a.quickKeysOpen = true;
  h.api.syncQuickKeysPanel();
  assert.ok(h.panel.classes.has("open"), "flag on -> panel open");
  assert.equal(a.imeBound(), 3, "an open panel binds the IME composition listeners + the blur failsafe on its session");

  // The paste fallback state is transient: a hide must reset it, and the
  // hide paths are many (instance switch / delete / worktree / web kind) —
  // so the reset lives on the sync path, not the toggle.
  h.panel.classes.add("paste-mode");
  a.quickKeysOpen = false;
  h.api.syncQuickKeysPanel();
  assert.ok(!h.panel.classes.has("open"), "flag off -> panel closed");
  assert.ok(!h.panel.classes.has("paste-mode"), "every hide resets the content state to the key grid");

  // No active session at all: hidden AND reset (covers delete/switch/web-kind).
  h.panel.classes.add("paste-mode");
  h.setActive(null);
  h.api.syncQuickKeysPanel();
  assert.ok(!h.panel.classes.has("open"), "no session -> panel closed");
  assert.ok(!h.panel.classes.has("paste-mode"), "no session -> content state still reset");
});

test("quick keys R19: switching instances hides A's panel but keeps A's flag — the binding survives the round trip", () => {
  const h = quickKeysHarness();
  const a = makeSession("a");
  const b = makeSession("b");
  h.setActive(a);
  a.quickKeysOpen = true;
  h.api.syncQuickKeysPanel();
  assert.ok(h.panel.classes.has("open"), "A open");

  h.setActive(b); // instance switch: A hides, flag untouched
  h.api.syncQuickKeysPanel();
  assert.ok(!h.panel.classes.has("open"), "B has no flag -> hidden (A's panel does not linger)");

  h.setActive(a); // switching back restores
  h.api.syncQuickKeysPanel();
  assert.ok(h.panel.classes.has("open"), "back on A -> the expanded state is restored");
});

// --- R20: IME queue + flush ownership -----------------------------------------

test("quick keys R20: bytes queued during composition flush to the session that composed — never re-fetching the active one", () => {
  const h = quickKeysHarness();
  const a = makeSession("a");
  // issue #150 forward pin: the queue path stays legal only while the shared
  // PLAN §2.1 availability predicate reads the session as input-ready. Give
  // the session the READY + OPEN + fresh shape it consults (the current
  // sendQuickKeyBytes ignores these fields, so this is inert for the shipped
  // code and pre-arms the case against the T03 gate).
  a.ttyState = "READY";
  a.ttySocket = { readyState: 1, send() {} };
  a.lastDataAt = Date.now();
  h.setActive(a);
  h.api.ensureQuickKeysImeBinding(a);

  // Mid-composition: bytes queue instead of sending.
  a.composing = true;
  h.api.sendQuickKeyBytes(a, "\x1b");
  h.api.sendQuickKeyBytes(a, "\x03");
  assert.deepEqual(a.inputCalls, [], "nothing sends while composing");
  assert.deepEqual(a.quickKeysQueue, ["\x1b", "\x03"], "bytes wait in the session's queue");

  // An instance switch inside the queue window must NOT redirect the bytes.
  const b = makeSession("b");
  h.setActive(b);

  // Composition ends on A: flush targets A (the composer), even though B is active.
  a.fireIme("compositionend");
  assert.deepEqual(a.inputCalls, ["\x1b", "\x03"], "flush lands on the composing session");
  assert.deepEqual(b.inputCalls, [], "the active session receives nothing");
  assert.equal(a.quickKeysQueue.length, 0, "the queue drains");
  assert.equal(a.composing, false, "the composition flag clears before the flush");
});

test("quick keys #150: an unavailable transport blocks the composition queue — bytes never enter quickKeysQueue and compositionend cannot replay them", () => {
  // PLAN §2.3: "快捷按键在加入 quickKeysQueue 之前也检查可用性" — the
  // availability check runs BEFORE the composition queue, not only at the
  // final term.input/onData exit (PLAN §5.1 item 3: the old path relied on
  // the final exit alone, so during a blocked window composition bytes kept
  // accumulating in a second queue). PLAN §0.2: no offline queue and no
  // replay after recovery.
  const h = quickKeysHarness();
  const a = makeSession("a");
  h.setActive(a);
  h.api.ensureQuickKeysImeBinding(a);
  // The session shape the shared PLAN §2.1 predicate reads: no live WS
  // (CLOSED, no socket) and no OPEN EventSource — the blocked row of the
  // truth table. Today's sendQuickKeyBytes consults none of these fields,
  // which is exactly why this case is RED on the shipped code: the bytes
  // queue anyway and compositionend replays them through term.input.
  a.ttyState = "CLOSED";
  a.ttySocket = null;
  a.logStream = null;
  a.composing = true;
  h.api.sendQuickKeyBytes(a, "\x1b");
  assert.ok(!a.quickKeysQueue || a.quickKeysQueue.length === 0,
    "an unavailable session must not accumulate queued bytes (PLAN §2.3)");
  // compositionend (the recovery-side flush point): with nothing queued,
  // nothing may be replayed — the blocked keystroke is gone for good.
  a.fireIme("compositionend");
  assert.deepEqual(a.inputCalls, [], "no replay of input the gate refused (PLAN §0.2)");
});

test("quick keys R20: IME binding is per-session lazy and guards a missing textarea", () => {
  const h = quickKeysHarness();
  const a = makeSession("a");
  const b = makeSession("b");
  h.api.ensureQuickKeysImeBinding(a);
  assert.equal(a.imeBound(), 3, "first bind installs compositionstart + compositionend + blur");
  h.api.ensureQuickKeysImeBinding(a);
  assert.equal(a.imeBound(), 3, "re-binding is a no-op");
  h.api.ensureQuickKeysImeBinding(b);
  assert.equal(b.imeBound(), 3, "each session gets its own listeners");
  assert.doesNotThrow(() => h.api.ensureQuickKeysImeBinding({ term: {} }), "a session without a textarea binds nothing, not an exception");
});

// --- R21: paste pipeline (pure stages) ---------------------------------------

test("quick keys R21: normalizePasteNewlines folds CRLF and LF to CR, leaving lone CR alone", () => {
  const h = quickKeysHarness();
  assert.equal(h.api.normalizePasteNewlines("a\r\nb"), "a\rb", "CRLF folds to CR");
  assert.equal(h.api.normalizePasteNewlines("a\nb"), "a\rb", "bare LF folds to CR");
  assert.equal(h.api.normalizePasteNewlines("a\r\nb\nc\rd"), "a\rb\rc\rd", "mixed input, lone CR untouched");
  assert.equal(h.api.normalizePasteNewlines(""), "", "empty stays empty");
});

test("quick keys R21: stripBracketedPasteMarkers removes embedded 200~/201~ markers (injection hardening)", () => {
  const h = quickKeysHarness();
  assert.equal(h.api.stripBracketedPasteMarkers("a\x1b[200~b\x1b[201~c"), "abc", "one embedded pair stripped");
  assert.equal(h.api.stripBracketedPasteMarkers("\x1b[200~\x1b[200~x\x1b[201~\x1b[201~"), "x", "repeated markers all stripped");
  assert.equal(h.api.stripBracketedPasteMarkers("plain"), "plain", "plain text untouched");
});

test("quick keys R21: maybeWrapBracketedPaste wraps iff the mode is on — no alt-screen exclusion", () => {
  const h = quickKeysHarness();
  assert.equal(h.api.maybeWrapBracketedPaste("x", true), "\x1b[200~x\x1b[201~", "bracketed mode wraps");
  assert.equal(h.api.maybeWrapBracketedPaste("x", false), "x", "mode off sends bare");
  assert.equal(h.api.maybeWrapBracketedPaste("x", undefined), "x", "absent mode reads as off");
});

test("quick keys R21: deliverQuickKeysPaste runs the pipeline through the input gate — empty is a fed-back no-op, overflow truncates with feedback", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);

  s.term.modes.bracketedPasteMode = true;
  h.api.deliverQuickKeysPaste("one\r\ntwo\x1b[200~injected", s);
  assert.deepEqual(s.inputCalls, ["\x1b[200~one\rtwoinjected\x1b[201~"], "normalize -> strip -> wrap -> term.input in one payload");

  s.term.modes.bracketedPasteMode = false;
  const before = s.inputCalls.length;
  h.api.deliverQuickKeysPaste("", s);
  assert.equal(s.inputCalls.length, before, "empty clipboard sends nothing");
  assert.deepEqual(h.statusCalls, ["Paste skipped: clipboard empty"], "empty clipboard reports itself");

  const big = "y".repeat(256 * 1024 + 10);
  h.api.deliverQuickKeysPaste(big, s);
  assert.equal(s.inputCalls[before].length, 256 * 1024, "overflow truncates to exactly the character cap (pre-wrap)");
  assert.ok(h.statusCalls.some((m) => m.includes("truncated")), "overflow says so");
});

// --- R21: the two clipboard paths ---------------------------------------------

test("quick keys R21: path A — navigator.clipboard.readText present means the async read delivers through the pipeline", async () => {
  const reads = [];
  const navigatorStub = { clipboard: { readText: () => { reads.push(1); return Promise.resolve("hi\nthere"); } } };
  const h = quickKeysHarness({ navigatorStub });
  const s = makeSession("a");
  h.setActive(s);
  const ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.quickKeyPaste(ev);
  assert.equal(ev.prevented, true, "paste entry preventDefaults the pointerdown");
  assert.equal(reads.length, 1, "readText called inside the transient activation");
  assert.ok(!h.panel.classes.has("paste-mode"), "path A never touches the fallback state");
  await new Promise((r) => setTimeout(r, 0)); // let the thenable settle
  assert.deepEqual(s.inputCalls, ["hi\rthere"], "the resolved text goes through the pipeline");
});

test("quick keys R21: path A rejection feeds back and drops to the fallback; path B absence flips the fallback state", async () => {
  const rejecting = quickKeysHarness({ navigatorStub: { clipboard: { readText: () => Promise.reject(new Error("denied")) } } });
  const s = makeSession("a");
  s.quickKeysOpen = true; // the Paste key is only reachable with the panel open
  rejecting.setActive(s);
  rejecting.api.quickKeyPaste({ preventDefault() {} });
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(s.inputCalls, [], "a rejected read sends nothing");
  assert.ok(rejecting.statusCalls.some((m) => m.startsWith("Paste failed")), "a rejected read feeds back");
  assert.ok(rejecting.panel.classes.has("paste-mode"), "a rejected read DROPS TO the fallback state (§7 risk-table mitigation)");
  assert.equal(rejecting.api.pasteOwner(), s, "the fallback belongs to the session that asked");

  const insecure = quickKeysHarness({ navigatorStub: {} }); // no clipboard at all — LAN http main scenario
  const s2 = makeSession("b");
  s2.quickKeysOpen = true; // panel open, as the reachable Paste key implies
  insecure.setActive(s2);
  const ev = { prevented: false, preventDefault() { this.prevented = true; } };
  insecure.api.quickKeyPaste(ev);
  assert.equal(ev.prevented, true, "path B entry also preventDefaults");
  assert.ok(insecure.panel.classes.has("paste-mode"), "no readText -> the panel flips to the paste fallback state");
  assert.equal(insecure.pasteTextarea.value, "", "the textarea is cleared on entry");
  assert.equal(insecure.pasteTextarea.focused, 1, "the textarea is focused so the long-press callout can anchor");
});

test("quick keys R21: the fallback state — capture sends and flips back automatically; cancel flips back without closing the panel", () => {
  const h = quickKeysHarness({ navigatorStub: {} });
  const s = makeSession("a");
  h.setActive(s);
  s.quickKeysOpen = true;
  h.api.syncQuickKeysPanel();
  h.panel.classes.add("paste-mode");

  h.api.quickKeysPasteCaptured({ preventDefault() {}, clipboardData: { getData: () => "pasted\r\ntext" } });
  assert.deepEqual(s.inputCalls, ["pasted\rtext"], "the paste event text is delivered");
  assert.ok(!h.panel.classes.has("paste-mode"), "capture flips back to the key grid automatically");
  assert.ok(h.panel.classes.has("open"), "the panel stays open after capture (sending never collapses)");

  h.panel.classes.add("paste-mode");
  const ev = { prevented: false, preventDefault() { this.prevented = true; } };
  h.api.cancelQuickKeysPaste(ev);
  assert.equal(ev.prevented, true, "cancel preventDefaults (focus contract)");
  assert.ok(!h.panel.classes.has("paste-mode"), "cancel flips back");
  assert.ok(h.panel.classes.has("open"), "cancel does NOT close the panel");
  assert.deepEqual(s.inputCalls, ["pasted\rtext"], "cancel delivers nothing");
});

// --- R22: copy -----------------------------------------------------------------

test("quick keys R22: extractViewportText copies the visible rows, trims tails, drops trailing blanks — one code path for both buffers", () => {
  const h = quickKeysHarness();
  const makeTerm = (lines, viewportY, rows) => ({
    rows,
    buffer: {
      active: {
        viewportY,
        length: lines.length,
        getLine: (i) => ({ translateToString: (trim) => (trim ? lines[i].replace(/\s+$/, "") : lines[i]) }),
      },
    },
  });
  // buffer.active identity IS the pty/TUI split — the function reads it
  // as-is, so an alt-screen-shaped buffer (the "TUI frame") works the same.
  const shellView = makeTerm(["$ ls   ", "a.txt", "", ""], 0, 4);
  assert.equal(h.api.extractViewportText(shellView), "$ ls\na.txt", "pty normal buffer: visible rows, trailing blanks dropped");
  const tuiView = makeTerm(["┌─errors─┐", "│ boom  │", "", ""], 0, 4);
  assert.equal(h.api.extractViewportText(tuiView), "┌─errors─┐\n│ boom  │", "TUI alt-screen frame copies identically");
  const scrolled = makeTerm(["old", "mid", "$ current", ""], 1, 2);
  assert.equal(h.api.extractViewportText(scrolled), "mid\n$ current", "the [viewportY, viewportY+rows) window is respected");
});

test("quick keys R22: quickKeyCopy prefers a live selection, falls back to the viewport, and writes via writeText or the execCommand fallback", async () => {
  const h = quickKeysHarness({ navigatorStub: { clipboard: { writeText: (t) => { h.writeCalls.push(t); return Promise.resolve(); } } } });
  h.writeCalls = [];
  const s = makeSession("a");
  h.setActive(s);

  // Selection present and non-empty -> selection wins. Issue #177 T7: the
  // success feedback goes to the independent hint, never updateStatus.
  s.term.hasSelection = () => true;
  s.term.getSelection = () => "sel\ntext";
  const fakeSel = fakeHintTimers();
  h.api.quickKeyCopy({ preventDefault() {} });
  await flushMicrotasks();
  fakeSel.restore();
  assert.deepEqual(h.writeCalls, ["sel\ntext"], "writeText receives the selection");
  assert.equal(h.hintEl.textContent, "Copied selection", "selection writeText success reports the selection source in the hint");
  assert.equal(h.hintEl.hidden, false, "the hint is shown");
  assert.equal(fakeSel.timers.length, 1, "the hint schedules an auto-hide");
  assert.equal(fakeSel.timers[0].ms, 2500, "the hint auto-hides after 2500ms");
  assert.deepEqual(h.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // Empty selection string counts as NO selection -> viewport fallback.
  s.term.getSelection = () => "";
  s.term.buffer = { active: { viewportY: 0, length: 1, getLine: () => ({ translateToString: () => "viewport line" }) } };
  const fakeVp = fakeHintTimers();
  h.api.quickKeyCopy({ preventDefault() {} });
  await flushMicrotasks();
  fakeVp.restore();
  assert.deepEqual(h.writeCalls.slice(-1), ["viewport line"], "an empty selection falls back to the viewport text");
  assert.equal(h.hintEl.textContent, "Copied viewport", "empty-selection viewport writeText success reports the viewport source in the hint");
  assert.equal(h.hintEl.hidden, false, "the hint is shown");
  assert.deepEqual(h.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // No clipboard at all -> execCommand('copy') with a selected temp textarea.
  const insecure = quickKeysHarness({ navigatorStub: {} });
  const s2 = makeSession("b");
  insecure.setActive(s2);
  s2.term.hasSelection = () => true;
  s2.term.getSelection = () => "exec text";
  const fakeExec = fakeHintTimers();
  insecure.api.quickKeyCopy({ preventDefault() {} });
  fakeExec.restore();
  assert.deepEqual(insecure.execCalls, ["copy"], "execCommand('copy') is the insecure-context path");
  assert.equal(insecure.created.length, 1, "a temporary textarea is created");
  assert.equal(insecure.created[0].value, "exec text", "the temp textarea carries the text");
  assert.equal(insecure.created[0].selected, true, "the temp textarea is selected");
  assert.ok(insecure.created[0].attrs.readonly !== undefined, "the temp textarea is readonly-guarded");
  assert.equal(insecure.hintEl.textContent, "Copied selection", "the fallback reports the selection source in the hint");
  assert.deepEqual(insecure.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // Viewport via execCommand (no selection, no Clipboard API).
  s2.term.hasSelection = () => false;
  s2.term.buffer = { active: { viewportY: 0, length: 1, getLine: () => ({ translateToString: () => "exec viewport" }) } };
  const fakeExecVp = fakeHintTimers();
  insecure.api.quickKeyCopy({ preventDefault() {} });
  fakeExecVp.restore();
  assert.deepEqual(insecure.execCalls.slice(-1), ["copy"], "viewport copy also uses execCommand without a Clipboard API");
  assert.equal(insecure.hintEl.textContent, "Copied viewport", "viewport execCommand success reports the viewport source in the hint");
  assert.deepEqual(insecure.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // Synchronous writeText throw -> execCommand rescue keeps the source.
  const syncThrow = quickKeysHarness({ navigatorStub: { clipboard: { writeText: () => { throw new Error("sync denied"); } } } });
  const s3 = makeSession("c");
  syncThrow.setActive(s3);
  s3.term.hasSelection = () => true;
  s3.term.getSelection = () => "sync-throw text";
  const fakeSync = fakeHintTimers();
  syncThrow.api.quickKeyCopy({ preventDefault() {} });
  fakeSync.restore();
  assert.deepEqual(syncThrow.execCalls, ["copy"], "a synchronous writeText throw falls through to execCommand");
  assert.equal(syncThrow.hintEl.textContent, "Copied selection", "sync-throw rescue keeps the selection source in the hint");
  assert.deepEqual(syncThrow.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // execCommand refusing -> fed-back failure.
  insecure.setExecOk(false);
  const fakeRefused = fakeHintTimers();
  insecure.api.quickKeyCopy({ preventDefault() {} });
  fakeRefused.restore();
  assert.equal(insecure.hintEl.textContent, "Copy failed", "a refused execCommand feeds back in the hint");
  assert.deepEqual(insecure.statusCalls, [], "Copy failure must not reach updateStatus (Transport)");

  // No active terminal -> fed-back failure; empty final text -> skipped.
  const noTerm = quickKeysHarness({ navigatorStub: {} });
  noTerm.setActive(null);
  const fakeNoTerm = fakeHintTimers();
  noTerm.api.quickKeyCopy({ preventDefault() {} });
  fakeNoTerm.restore();
  assert.equal(noTerm.hintEl.textContent, "Copy failed: no active terminal", "no active terminal feeds back in the hint");
  assert.equal(noTerm.hintEl.hidden, false, "the hint is shown");
  assert.deepEqual(noTerm.statusCalls, [], "Copy failure must not reach updateStatus (Transport)");

  const empty = quickKeysHarness({ navigatorStub: {} });
  const s4 = makeSession("d");
  empty.setActive(s4);
  s4.term.hasSelection = () => false;
  s4.term.buffer = { active: { viewportY: 0, length: 1, getLine: () => ({ translateToString: () => "" }) } };
  const fakeEmpty = fakeHintTimers();
  empty.api.quickKeyCopy({ preventDefault() {} });
  fakeEmpty.restore();
  assert.equal(empty.hintEl.textContent, "Copy skipped: nothing to copy", "empty final text is skipped in the hint");
  assert.deepEqual(empty.statusCalls, [], "Copy skip must not reach updateStatus (Transport)");

  // Issue #177 T7 (b): the auto-hide callback hides the hint and clears it.
  const timeoutHarness = quickKeysHarness({ navigatorStub: {} });
  const ts = makeSession("t");
  timeoutHarness.setActive(ts);
  ts.term.hasSelection = () => true;
  ts.term.getSelection = () => "timeout text";
  const fakeTimeout = fakeHintTimers();
  timeoutHarness.api.quickKeyCopy({ preventDefault() {} });
  fakeTimeout.restore();
  assert.equal(timeoutHarness.hintEl.textContent, "Copied selection", "the hint shows before the timeout");
  assert.equal(timeoutHarness.hintEl.hidden, false, "the hint is visible before the timeout");
  assert.equal(fakeTimeout.timers.length, 1, "one auto-hide timer is pending");
  fakeTimeout.timers[0].cb();
  assert.equal(timeoutHarness.hintEl.hidden, true, "the timeout callback hides the hint");
  assert.equal(timeoutHarness.hintEl.textContent, "", "the timeout callback clears the hint text");
  assert.deepEqual(timeoutHarness.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // Issue #177 T7 (c): a newer hint replaces the previous timer.
  const replaceHarness = quickKeysHarness({ navigatorStub: {} });
  const rs = makeSession("r");
  replaceHarness.setActive(rs);
  rs.term.hasSelection = () => true;
  rs.term.getSelection = () => "first";
  const fakeReplace = fakeHintTimers();
  replaceHarness.api.quickKeyCopy({ preventDefault() {} });
  rs.term.getSelection = () => "second";
  replaceHarness.api.quickKeyCopy({ preventDefault() {} });
  fakeReplace.restore();
  assert.equal(fakeReplace.timers.length, 2, "each hint schedules its own auto-hide");
  assert.deepEqual(fakeReplace.cleared, [fakeReplace.timers[0].id], "the new hint clears the previous timer");
  assert.equal(replaceHarness.hintEl.textContent, "Copied selection", "the newer hint is the visible one");
  assert.equal(replaceHarness.hintEl.hidden, false, "the newer hint is not hidden by the replaced timer");
  assert.deepEqual(replaceHarness.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");
});

test("quick keys R21: the readText promise delivers to the session captured at pointerdown — an instance switch inside the window cannot misdeliver", async () => {
  let resolveRead = null;
  const navigatorStub = { clipboard: { readText: () => new Promise((r) => { resolveRead = r; }) } };
  const h = quickKeysHarness({ navigatorStub });
  const a = makeSession("a");
  const b = makeSession("b");
  h.setActive(a);
  h.api.quickKeyPaste({ preventDefault() {} });
  h.setActive(b); // instance switch inside the promise window
  resolveRead("hello\r\nworld");
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(a.inputCalls, ["hello\rworld"], "the payload lands on the session that was active at pointerdown");
  assert.deepEqual(b.inputCalls, [], "the newly active session receives nothing");
});

test("quick keys R21: the cap runs BEFORE the wrap — an overflowing bracketed payload still ends with the closing marker", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  s.term.modes.bracketedPasteMode = true;
  h.api.deliverQuickKeysPaste("x".repeat(256 * 1024 + 5), s);
  const payload = s.inputCalls[0];
  assert.ok(payload.endsWith("\x1b[201~"), "the closing marker is never cut off");
  assert.equal(payload.length, 256 * 1024 + 12, "cap chars + the 6+6 marker bytes, nothing more");
  assert.ok(payload.startsWith("\x1b[200~"), "the opening marker is intact");
});

test("quick keys R19/R21: an instance switch inside the paste fallback resets the content state to the key grid (binding follows the active session)", () => {
  const h = quickKeysHarness({ navigatorStub: {} });
  const a = makeSession("a");
  const b = makeSession("b");
  h.setActive(a);
  a.quickKeysOpen = true;
  h.api.syncQuickKeysPanel();
  h.api.quickKeyPaste({ preventDefault() {} });
  assert.ok(h.panel.classes.has("paste-mode"), "A is in the fallback state");
  assert.equal(h.api.pasteOwner(), a, "the fallback belongs to A");

  h.setActive(b);
  b.quickKeysOpen = true;
  h.api.syncQuickKeysPanel(); // B is open — the panel stays visible…
  assert.ok(h.panel.classes.has("open"), "B's panel is visible");
  assert.ok(!h.panel.classes.has("paste-mode"), "…but the content state resets to the key grid (A's fallback does not linger)");
  assert.equal(h.api.pasteOwner(), null, "the ownership clears with the reset");
});

test("quick keys R21: an empty resolve is a fed-back no-op and does NOT enter the fallback", async () => {
  const navigatorStub = { clipboard: { readText: () => Promise.resolve("") } };
  const h = quickKeysHarness({ navigatorStub });
  const s = makeSession("a");
  h.setActive(s);
  h.api.quickKeyPaste({ preventDefault() {} });
  await new Promise((r) => setTimeout(r, 0));
  assert.deepEqual(s.inputCalls, [], "an empty clipboard sends nothing");
  assert.deepEqual(h.statusCalls, ["Paste skipped: clipboard empty"], "the empty resolve reports itself");
  assert.ok(!h.panel.classes.has("paste-mode"), "an empty resolve does not drop to the fallback");
});

test("quick keys R21: a paste into a disposed session is caught and fed back — nothing escapes", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  // pty.js _destroySession disposes the term WITHOUT nulling it — input()
  // on the dead emitter throws before the onData gate can refuse.
  s.term.input = () => { throw new TypeError("Cannot fire on a disposed emitter"); };
  assert.doesNotThrow(() => h.api.deliverQuickKeysPaste("hello", s), "the throw is contained");
  assert.deepEqual(h.statusCalls, ["Paste failed: session closed"], "the closed session feeds back");
});

test("quick keys R21: a clipboard holding nothing but bracketed markers is a fed-back no-op — no empty frame is sent", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  s.term.modes.bracketedPasteMode = true;
  h.api.deliverQuickKeysPaste("\x1b[200~\x1b[201~", s);
  assert.deepEqual(s.inputCalls, [], "no empty frame reaches term.input");
  assert.deepEqual(h.statusCalls, ["Paste skipped: clipboard empty"], "the marker-only clipboard reports itself");
});

test("quick keys R21: a cap cut never leaves a lone high surrogate at the payload tail", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  // cap-1 fillers, then an emoji (two code units): the cap cut lands
  // EXACTLY between the pair's halves.
  const text = "x".repeat(256 * 1024 - 1) + "\u{1F600}" + "tail";
  h.api.deliverQuickKeysPaste(text, s);
  const payload = s.inputCalls[0];
  const last = payload.charCodeAt(payload.length - 1);
  assert.ok(!(last >= 0xD800 && last <= 0xDBFF), "the payload never ends on an isolated high surrogate");
  assert.equal(payload.length, 256 * 1024 - 1, "the dangling high surrogate is dropped");
  assert.ok(h.statusCalls.some((m) => m.includes("truncated")), "the truncation still reports itself");
});

test("quick keys R20/R21: a paste payload arriving mid-composition queues and flushes on compositionend — the shared gate for bytes and pastes", () => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  h.api.ensureQuickKeysImeBinding(s);

  s.fireIme("compositionstart");
  h.api.deliverQuickKeysPaste("pasted\r\ntext", s);
  assert.deepEqual(s.inputCalls, [], "mid-composition the payload queues instead of sending");
  assert.deepEqual(s.quickKeysQueue, ["pasted\rtext"], "the paste rides the same per-session queue as byte keys");

  s.fireIme("compositionend");
  assert.deepEqual(s.inputCalls, ["pasted\rtext"], "compositionend flushes the queued paste");
  assert.equal(s.quickKeysQueue.length, 0, "the queue drains");
});

test("quick keys R22: a writeText rejection still attempts the execCommand fallback — the rescue path runs", async () => {
  const h = quickKeysHarness({
    navigatorStub: { clipboard: { writeText: () => Promise.reject(new Error("denied")) } },
  });
  const s = makeSession("a");
  s.quickKeysOpen = true;
  h.setActive(s);
  s.term.hasSelection = () => true;
  s.term.getSelection = () => "rescued text";
  const fakeRescue = fakeHintTimers();
  h.api.quickKeyCopy({ preventDefault() {} });
  await flushMicrotasks(); // rejection callback → fallback
  fakeRescue.restore();
  assert.deepEqual(h.execCalls, ["copy"], "execCommand('copy') is attempted after the writeText rejection");
  assert.equal(h.created.length, 1, "the temporary textarea is created for the fallback");
  assert.equal(h.created[0].value, "rescued text", "the fallback carries the same text");
  assert.equal(h.hintEl.textContent, "Copied selection", "writeText-rejection rescue keeps the selection source in the hint");
  assert.deepEqual(h.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");

  // Same rejection rescue from a viewport source keeps the viewport source.
  s.term.hasSelection = () => false;
  s.term.buffer = { active: { viewportY: 0, length: 1, getLine: () => ({ translateToString: () => "rescued viewport" }) } };
  const fakeRescueVp = fakeHintTimers();
  h.api.quickKeyCopy({ preventDefault() {} });
  await flushMicrotasks(); // rejection callback -> fallback
  fakeRescueVp.restore();
  assert.equal(h.created.length, 2, "the viewport rescue creates its own temporary textarea");
  assert.equal(h.created[1].value, "rescued viewport", "the viewport rescue carries the viewport text");
  assert.equal(h.hintEl.textContent, "Copied viewport", "writeText-rejection rescue keeps the viewport source in the hint");
  assert.deepEqual(h.statusCalls, [], "Copy feedback must not reach updateStatus (Transport)");
});

test("quick keys R21: capture WITHOUT clipboardData lets the default insert happen and harvests it on the next task tick", async () => {
  const h = quickKeysHarness({ navigatorStub: {} });
  const s = makeSession("a");
  s.quickKeysOpen = true;
  h.setActive(s);
  h.api.quickKeyPaste({ preventDefault() {} }); // enters the fallback, owner = s
  h.pasteTextarea.value = "default-inserted\ntext";
  const ev = { prevented: false, preventDefault() { this.prevented = true; }, target: h.pasteTextarea };
  h.api.quickKeysPasteCaptured(ev);
  assert.equal(ev.prevented, false, "no clipboardData -> the default insert is NOT prevented");
  assert.deepEqual(s.inputCalls, [], "nothing is delivered synchronously");
  await new Promise((r) => setTimeout(r, 0)); // the harvest tick
  assert.deepEqual(s.inputCalls, ["default-inserted\rtext"], "the harvested textarea value is delivered to the owner session");
  assert.equal(h.pasteTextarea.value, "", "the harvested value is cleared");
});

// --- issue #177 T8: mouse drag selection ------------------------------------
// initTerminalMouseSelect is sliced from the shipped index.html and driven
// against stub containers (capturing handlers + capture flag), a stub
// .xterm-screen rect offset from the .xterm frame rect by the 10px/8px
// padding, and recording term.select / focus / clearSelection /
// element.dispatchEvent stubs.

class FakeMouseEvent {
  constructor(type, init = {}) {
    this.type = type;
    Object.assign(this, init);
  }
}

const mouseSelectFactory = new Function("deps", `
  "use strict";
  const { document, getActiveTerminalSession, MouseEvent } = deps;
  ${sliceBlock(inlineScript(indexSource), "function initTerminalMouseSelect")}
  return { initTerminalMouseSelect };
`);

function mouseContainer() {
  const listeners = new Map();
  const captureCalls = [];
  return {
    listeners, captureCalls,
    addEventListener(type, fn, opts) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push({ fn, opts });
    },
    setPointerCapture(id) { captureCalls.push(id); },
  };
}

function pointerEvent({ pointerType = "mouse", button = 0, buttons = 1, pointerId = 1, clientX = 0, clientY = 0, shiftKey = false, ctrlKey = false, altKey = false, metaKey = false } = {}) {
  return {
    pointerType, button, buttons, pointerId, clientX, clientY, shiftKey, ctrlKey, altKey, metaKey,
    prevented: false, stopped: false,
    preventDefault() { this.prevented = true; },
    stopPropagation() { this.stopped = true; },
  };
}

// Default geometry: frame rect (100,50,1020x516) vs .xterm-screen rect
// (110,58,1000x500) — the 10px/8px padding — so one screen cell is 100px
// and client (350,200) maps to col 2, row 1 (absolute row viewportY+1).
function buildMouseTerm({ mouseTrackingMode = "vt200", viewportY = 20, withScreen = true, screenRect, elementRect } = {}) {
  const selectCalls = [];
  const focusCalls = [];
  const clearCalls = [];
  const dispatched = [];
  const screen = { getBoundingClientRect: () => (screenRect || { left: 110, top: 58, width: 1000, height: 500 }) };
  const term = {
    cols: 10, rows: 5,
    modes: { mouseTrackingMode },
    buffer: { active: { viewportY } },
    element: {
      getBoundingClientRect: () => (elementRect || { left: 100, top: 50, width: 1020, height: 516 }),
      querySelector: (sel) => (withScreen && sel === ".xterm-screen" ? screen : null),
      dispatchEvent(ev) { dispatched.push(ev); return true; },
    },
    select(x, y, length) { selectCalls.push([x, y, length]); },
    focus() { focusCalls.push(1); },
    clearSelection() { clearCalls.push(1); },
  };
  return { term, selectCalls, focusCalls, clearCalls, dispatched };
}

function mouseSelectHarness(opts = {}) {
  const container = mouseContainer();
  const docListeners = new Map();
  const built = buildMouseTerm(opts);
  let session = { term: built.term };
  const api = mouseSelectFactory({
    document: {
      getElementById: (id) => (id === "terminal-container" ? container : null),
      addEventListener(type, fn, o) {
        if (!docListeners.has(type)) docListeners.set(type, []);
        docListeners.get(type).push({ fn, opts: o });
      },
    },
    getActiveTerminalSession: () => session,
    MouseEvent: FakeMouseEvent,
  });
  api.initTerminalMouseSelect();
  const fire = (type, ev) => container.listeners.get(type)[0].fn(ev);
  const fireDoc = (type, ev) => docListeners.get(type)[0].fn(ev);
  return {
    api, container, docListeners,
    term: built.term, selectCalls: built.selectCalls, focusCalls: built.focusCalls, clearCalls: built.clearCalls, dispatched: built.dispatched,
    fire, fireDoc, makeTerm: buildMouseTerm,
    setSession: (s) => { session = s; },
    registration: (type) => container.listeners.get(type).map((l) => l.opts),
    docRegistration: (type) => docListeners.get(type).map((l) => l.opts),
  };
}

test("quick keys R20: blur is the third failsafe — a composition abandoned without compositionend clears the flag and flushes", async (t) => {
  const h = quickKeysHarness();
  const s = makeSession("a");
  h.setActive(s);
  h.api.ensureQuickKeysImeBinding(s);
  s.fireIme("compositionstart");
  h.api.sendQuickKeyBytes(s, "\x1b");
  assert.equal(s.composing, true, "composition started");
  assert.deepEqual(s.inputCalls, [], "the byte queued");
  s.fireIme("blur"); // engine never sent compositionend (focus migration)
  assert.equal(s.composing, false, "blur clears the flag");
  assert.deepEqual(s.inputCalls, ["\x1b"], "blur flushes the queue to the owner session");
  assert.equal(s.quickKeysQueue.length, 0, "the queue drains");
await t.test("issue #177 T8: none/x10 are not latched — no focus, no select, capture-phase registration", () => {
  for (const mode of ["none", "x10"]) {
    const h = mouseSelectHarness({ mouseTrackingMode: mode });
    const ev = pointerEvent({ clientX: 350, clientY: 200 });
    h.fire("pointerdown", ev);
    assert.deepEqual(h.selectCalls, [], `${mode}: no select on pointerdown`);
    assert.deepEqual(h.focusCalls, [], `${mode}: no focus on pointerdown`);
    assert.deepEqual(h.container.captureCalls, [], `${mode}: no pointer capture`);
    assert.equal(ev.prevented, false, `${mode}: pointerdown is not prevented`);
    assert.equal(ev.stopped, false, `${mode}: pointerdown is not stopped`);
    h.fire("pointermove", pointerEvent({ clientX: 550, clientY: 400 }));
    assert.deepEqual(h.selectCalls, [], `${mode}: pointermove after a non-latched down selects nothing`);
  }
  const h = mouseSelectHarness();
  for (const type of ["pointerdown", "pointermove", "pointerup", "pointercancel"]) {
    assert.equal(h.registration(type).length, 1, `${type}: exactly one container listener`);
    assert.equal(h.registration(type)[0], true, `${type}: registered in capture phase`);
  }
  for (const type of ["pointerup", "pointercancel"]) {
    assert.equal(h.docRegistration(type).length, 1, `document ${type}: safety-net listener`);
    assert.equal(h.docRegistration(type)[0], true, `document ${type}: capture phase`);
  }
});

await t.test("issue #177 T8: pointerdown intercepts but selects nothing — records the start, focuses, captures", () => {
  for (const mode of ["vt200", "drag", "any"]) {
    const h = mouseSelectHarness({ mouseTrackingMode: mode });
    const ev = pointerEvent({ pointerId: 7, clientX: 350, clientY: 200 });
    h.fire("pointerdown", ev);
    assert.deepEqual(h.selectCalls, [], `${mode}: pointerdown alone selects nothing (no phantom selection)`);
    assert.equal(ev.prevented, true, `${mode}: pointerdown is prevented`);
    assert.equal(ev.stopped, true, `${mode}: pointerdown is stopped`);
    assert.equal(h.focusCalls.length, 1, `${mode}: accepted pointerdown focuses the term once`);
    assert.deepEqual(h.container.captureCalls, [7], `${mode}: pointer capture requested for the pointerId`);
  }
  const pen = mouseSelectHarness();
  const penEv = pointerEvent({ pointerType: "pen", clientX: 350, clientY: 200 });
  pen.fire("pointerdown", penEv);
  assert.equal(penEv.prevented, false, "pen pointerdown is not intercepted");
  assert.deepEqual(pen.focusCalls, [], "pen pointerdown does not focus");
  assert.deepEqual(pen.selectCalls, [], "pen pointerdown selects nothing");
  const right = mouseSelectHarness();
  const rightEv = pointerEvent({ button: 2, clientX: 350, clientY: 200 });
  right.fire("pointerdown", rightEv);
  assert.equal(rightEv.prevented, false, "button 2 pointerdown is not intercepted");
  assert.deepEqual(right.focusCalls, [], "button 2 pointerdown does not focus");
  assert.deepEqual(right.selectCalls, [], "button 2 pointerdown selects nothing");
});

await t.test("issue #177 T8: same-cell move is intercepted but selects nothing; a different-cell move selects (down and up normalized)", () => {
  const h = mouseSelectHarness({ mouseTrackingMode: "vt200", viewportY: 20 });
  h.fire("pointerdown", pointerEvent({ clientX: 350, clientY: 200 })); // (2, abs 21)
  const jiggle = pointerEvent({ clientX: 360, clientY: 210 }); // still (2, abs 21)
  h.fire("pointermove", jiggle);
  assert.deepEqual(h.selectCalls, [], "same-cell move selects nothing");
  assert.equal(jiggle.prevented, true, "same-cell move is intercepted (the down was already taken)");
  assert.equal(jiggle.stopped, true, "same-cell move is stopped");
  const move = pointerEvent({ clientX: 550, clientY: 400 }); // (4, abs 23)
  h.fire("pointermove", move);
  assert.equal(move.prevented, true, "different-cell move is prevented");
  assert.equal(move.stopped, true, "different-cell move is stopped");
  assert.deepEqual(h.selectCalls, [[2, 21, 23]], "length = (23-21)*10 + (4-2) + 1, startY = viewportY + row");

  const up = mouseSelectHarness({ viewportY: 20 });
  up.fire("pointerdown", pointerEvent({ clientX: 550, clientY: 400 })); // (4, abs 23)
  up.fire("pointermove", pointerEvent({ clientX: 250, clientY: 200 })); // (1, abs 21)
  assert.deepEqual(up.selectCalls, [[1, 21, 24]], "upward drag normalizes the start to (1,21), length = (23-21)*10 + (4-1) + 1");
});

await t.test("issue #177 T8: plain click replays exactly one mousedown/mouseup pair on pointerup; a selected drag's up consumes silently", () => {
  const h = mouseSelectHarness();
  // Shift on the press, Ctrl on the release: each replay must carry the
  // modifiers of its own source event.
  h.fire("pointerdown", pointerEvent({ clientX: 350, clientY: 200, shiftKey: true }));
  const up = pointerEvent({ buttons: 0, clientX: 360, clientY: 210, ctrlKey: true });
  h.fire("pointerup", up);
  assert.equal(up.prevented, true, "the real pointerup is prevented");
  assert.equal(up.stopped, true, "the real pointerup is stopped");
  assert.deepEqual(h.selectCalls, [], "a plain click selects nothing");
  assert.deepEqual(h.clearCalls, [], "pointerup must not clearSelection");
  assert.equal(h.dispatched.length, 2, "exactly one synthetic pair is dispatched");
  assert.equal(h.dispatched[0].type, "mousedown", "first replay is mousedown");
  assert.equal(h.dispatched[0].clientX, 350, "mousedown replays the down coordinates");
  assert.equal(h.dispatched[0].clientY, 200, "mousedown replays the down coordinates");
  assert.equal(h.dispatched[0].bubbles, true, "replayed mousedown bubbles");
  assert.equal(h.dispatched[0].cancelable, true, "replayed mousedown is cancelable");
  assert.equal(h.dispatched[0].button, 0, "replayed mousedown is the primary button");
  assert.equal(h.dispatched[0].buttons, 1, "replayed mousedown has the primary button held");
  assert.equal(h.dispatched[0].shiftKey, true, "replayed mousedown carries the pointerdown modifiers");
  assert.equal(h.dispatched[0].ctrlKey, false, "replayed mousedown does not borrow the pointerup modifiers");
  assert.equal(h.dispatched[1].type, "mouseup", "second replay is mouseup");
  assert.equal(h.dispatched[1].clientX, 360, "mouseup uses the release coordinates");
  assert.equal(h.dispatched[1].clientY, 210, "mouseup uses the release coordinates");
  assert.equal(h.dispatched[1].button, 0, "replayed mouseup is the primary button");
  assert.equal(h.dispatched[1].buttons, 0, "replayed mouseup has no buttons held");
  assert.equal(h.dispatched[1].ctrlKey, true, "replayed mouseup carries the pointerup modifiers");
  assert.equal(h.dispatched[1].shiftKey, false, "replayed mouseup does not borrow the pointerdown modifiers");
  h.fire("pointermove", pointerEvent({ clientX: 550, clientY: 400 }));
  assert.deepEqual(h.selectCalls, [], "the drag is over after the replayed click");

  const moved = mouseSelectHarness();
  moved.fire("pointerdown", pointerEvent({ clientX: 350, clientY: 200 }));
  moved.fire("pointermove", pointerEvent({ clientX: 550, clientY: 400 }));
  const movedUp = pointerEvent({ buttons: 0, clientX: 550, clientY: 400 });
  moved.fire("pointerup", movedUp);
  assert.equal(movedUp.prevented, true, "a selected drag's pointerup is prevented");
  assert.equal(movedUp.stopped, true, "a selected drag's pointerup is stopped");
  assert.deepEqual(moved.selectCalls, [[2, 21, 23]], "the dragged selection is retained");
  assert.deepEqual(moved.dispatched, [], "a selected drag's up replays nothing");
  assert.deepEqual(moved.clearCalls, [], "pointerup must not clearSelection after a move");
  moved.fire("pointermove", pointerEvent({ clientX: 950, clientY: 450 }));
  assert.equal(moved.selectCalls.length, 1, "pointermove after pointerup selects nothing more");
});

await t.test("issue #177 T8: pointerId, buttons and pointerType gate moves; pointercancel ends the drag", () => {
  const h = mouseSelectHarness();
  h.fire("pointerdown", pointerEvent({ pointerId: 1, clientX: 350, clientY: 200 }));
  h.fire("pointermove", pointerEvent({ pointerId: 2, clientX: 550, clientY: 400 })); // wrong pointerId
  h.fire("pointermove", pointerEvent({ pointerId: 1, buttons: 0, clientX: 550, clientY: 400 })); // button released
  h.fire("pointermove", pointerEvent({ pointerId: 1, pointerType: "touch", clientX: 550, clientY: 400 }));
  assert.deepEqual(h.selectCalls, [], "mismatched pointerId / buttons=0 / touch moves never select");
  const wrongUp = pointerEvent({ pointerId: 2, buttons: 0, clientX: 550, clientY: 400 });
  h.fire("pointerup", wrongUp);
  assert.deepEqual(h.dispatched, [], "a pointerup with a different pointerId replays nothing");
  assert.equal(wrongUp.prevented, false, "a pointerup with a different pointerId is not consumed");
  h.fire("pointermove", pointerEvent({ pointerId: 1, clientX: 550, clientY: 400 }));
  assert.deepEqual(h.selectCalls, [[2, 21, 23]], "the drag survives the foreign pointerup and the matching primary move still selects");
  h.fire("pointercancel", pointerEvent({ pointerId: 1, buttons: 0 }));
  h.fire("pointermove", pointerEvent({ pointerId: 1, clientX: 950, clientY: 450 }));
  assert.equal(h.selectCalls.length, 1, "pointercancel ends the drag");
  assert.deepEqual(h.dispatched, [], "pointercancel replays nothing");
});

await t.test("issue #177 T8: pointercancel on a plain press ends the drag without replay or select", () => {
  const h = mouseSelectHarness();
  h.fire("pointerdown", pointerEvent({ clientX: 350, clientY: 200 }));
  h.fire("pointercancel", pointerEvent({ buttons: 0, clientX: 350, clientY: 200 }));
  assert.deepEqual(h.selectCalls, [], "pointercancel selects nothing");
  assert.deepEqual(h.dispatched, [], "pointercancel on a plain press replays nothing");
  h.fire("pointerup", pointerEvent({ buttons: 0, clientX: 350, clientY: 200 }));
  assert.deepEqual(h.dispatched, [], "a pointerup after pointercancel replays nothing");
});

await t.test("issue #177 T8: a session switch mid-drag abandons the drag on the old term", () => {
  const h = mouseSelectHarness();
  h.fire("pointerdown", pointerEvent({ clientX: 350, clientY: 200 }));
  const other = h.makeTerm({ mouseTrackingMode: "vt200" });
  h.setSession({ term: other.term });
  h.fire("pointermove", pointerEvent({ clientX: 550, clientY: 400 }));
  assert.deepEqual(h.selectCalls, [], "the move after a switch selects nothing on the old term");
  assert.deepEqual(other.selectCalls, [], "the move after a switch selects nothing on the new term");
  h.fire("pointerup", pointerEvent({ buttons: 0, clientX: 550, clientY: 400 }));
  assert.deepEqual(h.dispatched, [], "the abandoned drag replays nothing on pointerup");
});

await t.test("issue #177 T8: touch pointer events do not enter the mouse selection path", () => {
  const h = mouseSelectHarness({ mouseTrackingMode: "vt200" });
  const ev = pointerEvent({ pointerType: "touch", button: 0, clientX: 350, clientY: 200 });
  h.fire("pointerdown", ev);
  assert.deepEqual(h.selectCalls, [], "touch pointerdown selects nothing here");
  assert.deepEqual(h.focusCalls, [], "touch pointerdown does not focus");
  assert.equal(ev.prevented, false, "touch pointerdown is not prevented");
  assert.equal(ev.stopped, false, "touch pointerdown is not stopped");
  h.fire("pointermove", pointerEvent({ pointerType: "touch", clientX: 550, clientY: 400 }));
  assert.deepEqual(h.selectCalls, [], "touch pointermove selects nothing");
});

await t.test("issue #177 T8: coordinates use the .xterm-screen rect, not the padded .xterm frame", () => {
  const h = mouseSelectHarness({ viewportY: 20 });
  // (205,155) is inside the first screen cell (110..210 x 58..158) but the
  // frame rect would misclassify it as col 1, row 1.
  h.fire("pointerdown", pointerEvent({ clientX: 205, clientY: 155 })); // screen cell (0, abs 20)
  h.fire("pointermove", pointerEvent({ clientX: 550, clientY: 400 })); // (4, abs 23)
  assert.deepEqual(h.selectCalls, [[0, 20, 35]], "start maps via the screen rect: (23-20)*10 + (4-0) + 1");
  // Defensive fallback: no .xterm-screen -> frame rect is used.
  const fb = mouseSelectHarness({ withScreen: false, elementRect: { left: 100, top: 50, width: 1000, height: 500 } });
  fb.fire("pointerdown", pointerEvent({ clientX: 350, clientY: 200 }));
  fb.fire("pointermove", pointerEvent({ clientX: 550, clientY: 400 }));
  assert.deepEqual(fb.selectCalls, [[2, 21, 23]], "without .xterm-screen the frame rect still maps cells");
});

await t.test("issue #177 T8: a document pointerup (capture failed) still ends the drag and replays a plain click", () => {
  const h = mouseSelectHarness();
  h.fire("pointerdown", pointerEvent({ pointerId: 3, clientX: 350, clientY: 200 }));
  h.fire("pointermove", pointerEvent({ pointerId: 3, clientX: 550, clientY: 400 }));
  assert.equal(h.selectCalls.length, 1, "the drag selected before the document pointerup");
  const up = pointerEvent({ pointerId: 3, buttons: 0, clientX: 550, clientY: 400 });
  h.fireDoc("pointerup", up);
  assert.equal(up.prevented, true, "the document pointerup is prevented");
  assert.deepEqual(h.dispatched, [], "a selected drag's document pointerup replays nothing");
  h.fire("pointermove", pointerEvent({ pointerId: 3, clientX: 950, clientY: 450 }));
  assert.equal(h.selectCalls.length, 1, "document pointerup ended the drag");

  const click = mouseSelectHarness();
  click.fire("pointerdown", pointerEvent({ pointerId: 4, clientX: 350, clientY: 200 }));
  click.fireDoc("pointerup", pointerEvent({ pointerId: 4, buttons: 0, clientX: 350, clientY: 200 }));
  assert.equal(click.dispatched.length, 2, "a plain click ended via document pointerup still replays the pair");
  assert.deepEqual(click.dispatched.map((ev) => ev.type), ["mousedown", "mouseup"], "replayed pair order via the document handler");
});
});
