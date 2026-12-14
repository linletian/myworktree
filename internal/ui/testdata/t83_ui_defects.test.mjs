// Behavioural tests for issue #143 T83 — the three owner-observed frontend
// defects in the shipped UI. As in the other frontend suites, the functions
// are SLICED out of the served index.html at runtime and evaluated against
// stubbed browser state — no copy of the logic lives here, so a drift between
// the slice anchors and the served source fails loudly at slice time.
//
//   OBS-T83-1  After the auth-revoke teardown the status bar still says
//              "websocket live". disconnectTTY detaches ws.onclose BEFORE
//              closing, so the "ws closed, retrying..." repaint never runs and
//              nothing touched the transport badge. Fix: the revoke entry
//              repaints the badge "disconnected" once the overlay is up.
//   OBS-T83-2  NOT FIXED — MECHANISM OPEN. The owner's report (the first TTY
//              instance after re-login+reload cannot connect until you switch
//              to another instance and back) is NOT explained by anything this
//              suite pins, and nothing here claims to resolve it. What the
//              T83 card did was a DEFENSIVE change: the 500ms deferred SSE
//              fallback in connectTTY's handshake-timeout arm used to dial
//              unconditionally, so it could stack a second transport over a
//              session another path had already taken over. The callback now
//              stands down when the session is READY, has a live TTY
//              connection, or already holds a logStream. That is all the case
//              below proves. Why the owner's defect happens is unproven: the
//              500ms window sits BELOW the backoff's 750ms lower bound
//              (TTY_RECONNECT_BASE_MS 1000 x (0.75 + rand*0.5)), so on the
//              normal path the deferred fallback fires before any reconnect
//              exists and the takeover condition is unreachable there; the
//              owner's scenario is suspected to live on the 5s handshake path
//              instead, which this batch does not chase. Registered, not
//              closed.
//   OBS-T83-3  The Resource Monitor dialog sits above the z-index:9999 auth
//              mask (an open <dialog> lives in the browser's top layer) and
//              its STATUS column keeps the last "running". Its 2s poll is
//              stopped with the other pollers, but the dialog itself is not
//              closed and the pollers did not read the auth latch. Fix:
//              showAuthExpired closes every open dialog, and all three
//              monitor poll entries (full stats, light badge poll, and the
//              open entry) bail on state.authExpired — the light poll is the
//              one that would otherwise re-run from the close handler's
//              repaint and put the dead credential back on the wire (F1).
//
// Run: node --test testdata/t83_ui_defects.test.mjs
// (also wired into t83_ui_defects_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const indexSource = readFileSync(join(here, "..", "static", "index.html"), "utf8");

function inlineScript(html) {
  const start = html.lastIndexOf("<script>");
  const end = html.indexOf("</script>", start);
  assert.ok(start > 0 && end > start, "could not locate index.html's inline <script> block");
  return html.slice(start + "<script>".length, end);
}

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

function sliceArrowAfter(src, anchor) {
  const a = src.indexOf(anchor);
  assert.notEqual(a, -1, `anchor ${JSON.stringify(anchor)} is gone from the served source`);
  const arrow = src.indexOf("() => {", a);
  assert.notEqual(arrow, -1, `${JSON.stringify(anchor)} is no longer followed by an arrow callback`);
  return sliceBlock(src, src.slice(arrow));
}

const script = inlineScript(indexSource);
const LATCH_GUARD = "if (state.authExpired === true) return;";

// --- OBS-T83-1: the revoke teardown repaints the transport badge -----------

const teardownFactory = new Function("deps", `
  const {
    document, location, state, console, window, disconnectTTY, updateStatus,
    clearAuthTeardownSessionTimers, terminalSessions,
  } = deps;
  let pollTimer = null, divergeTimer = null, gitChangesTimer = null;
  let monitorAlertsTimer = null, monitorTimer = null;
  function clearInterval() {}
  ${sliceBlock(script, "function loginNextPath(")}
  ${sliceBlock(script, "function stopAuthPolling(")}
  ${sliceBlock(script, "function showAuthExpired(")}
  ${sliceBlock(script, "function terminalSessionsForAuthTeardown(")}
  ${sliceBlock(script, "function teardownAllTransportsOnAuthRevoke(")}
  return { teardown: teardownAllTransportsOnAuthRevoke, showAuthExpired, state };
`);

function teardownHarness({ activeInst = "inst-a", openDialogs = [] } = {}) {
  const title = { textContent: "" };
  const sub = { textContent: "" };
  const overlay = {
    style: { display: "none" },
    querySelector: (sel) => (sel === ".conn-title" ? title : sel === ".conn-sub" ? sub : null),
  };
  const action = { style: { display: "none" }, href: "/login" };
  const dialogs = openDialogs.map((d) => ({
    open: true, closes: 0, close() { this.open = false; this.closes++; },
  }));
  const document = {
    getElementById: (id) => (id === "connection-overlay" ? overlay : id === "conn-login" ? action : null),
    querySelectorAll: (sel) => (sel === "dialog[open]" ? dialogs.filter((d) => d.open) : []),
  };
  const state = {
    instances: [{ id: "inst-a", status: "running" }],
    activeInst,
    authExpired: false,
  };
  const statuses = [];
  const h = {
    state, statuses, dialogs,
    h: teardownFactory({
      document,
      location: { pathname: "/", search: "" },
      state,
      console: { error() {}, warn() {} },
      window: {},
      disconnectTTY: () => {},
      updateStatus: (m) => statuses.push(m),
      clearAuthTeardownSessionTimers: () => {},
      terminalSessions: {},
    }),
  };
  return h;
}

test("OBS-T83-1: the revoke teardown flips the transport badge to dead", () => {
  const h = teardownHarness();
  // The state the owner saw: the socket reached READY, the ready handler
  // painted "websocket live", and the credential is then revoked.
  h.statuses.push("websocket live");
  assert.equal(h.h.teardown(), true, "the teardown ran");
  assert.equal(h.state.authExpired, true, "the credential is latched");
  assert.equal(h.statuses[h.statuses.length - 1], "disconnected",
    "the transport badge no longer reads 'websocket live' after the teardown");
  assert.ok(!h.statuses.slice(1).includes("websocket live"),
    "no repaint re-asserts the old live badge");
});

test("OBS-T83-1: the teardown repaint is tied to the active instance, not a global", () => {
  const none = teardownHarness({ activeInst: null });
  none.h.teardown();
  assert.deepEqual(none.statuses, [], "no active instance means no transport badge to repaint");
});

// --- defensive: the 500ms fallback does not double-dial a taken-over session
//
// NARROW CLAIM (arbitration F2): this case proves only that the 500ms
// handshake-timeout fallback stays quiet once the session has been taken over
// from OUTSIDE (READY, a live TTY connection, or an already-open logStream). It
// does NOT reproduce, explain or fix the owner's OBS-T83-2 observation (first
// TTY instance after reload cannot connect until tab-switching) — see the file
// header: that defect is NOT FIXED and its mechanism is open. The takeover
// conditions below are injected directly because the real 500ms window is
// narrower than the backoff's 750ms lower bound, so the page's own reconnect
// cannot normally win that race; the guard is defence against a future window
// change, and the case is written to prove exactly that much.

test("defensive guard: the 500ms handshake fallback avoids a duplicate transport once an outsider owns the session", () => {
  const handshakeArm = new Function("session", "ws", "state", "id", "updateStatus", "startSSE", "setTimeout", "console", "hasLiveTTYConnection",
    "return " + sliceArrowAfter(script, "handshakeTimeout = setTimeout(") + ";");
  const calls = [];
  const base = () => ({
    id: "inst-a",
    ttyState: "HANDSHAKING",
    ttySocket: { close() {}, readyState: 0 },
    logStream: null,
  });
  const run = (session, live = false, takenOverReady = false) => {
    let deferred = null;
    const ws = { closed: 0, close() { this.closed++; } };
    session.ttySocket = ws;
    // A new connection whose ready frame never arrived: HANDSHAKING when the
    // 5s timeout fires. The arm closes its own dead socket and defers the
    // 500ms fallback; `takenOverReady` simulates the reconnect's own socket
    // reaching READY before that fallback lands.
    session.ttyState = "HANDSHAKING";
    handshakeArm(session, ws, { activeInst: "inst-a", authExpired: false }, "inst-a",
      () => {}, () => calls.push("startSSE:" + session.id),
      (cb, ms) => { deferred = { cb, ms }; return 1; }, console, () => live)();
    if (takenOverReady) session.ttyState = "READY";
    assert.ok(deferred, "the timeout arm deferred a fallback");
    deferred.cb();
  };

  // Control: an untouched session (still not READY, no live transport, no
  // stream) does get the fallback — the behaviour the arm has today.
  run(base());
  assert.deepEqual(calls, ["startSSE:inst-a"], "control: the deferred fallback still dials a session nobody took over");

  calls.length = 0;
  // Taken over by a reconnect: the new socket reached READY.
  run(base(), false, true);
  assert.deepEqual(calls, [], "a READY socket means the reconnect won — the stale fallback must not open a stream");

  calls.length = 0;
  // Taken over by a live connection (hasLiveTTYConnection true).
  run(base(), true);
  assert.deepEqual(calls, [], "a live connection owns the session — no second transport");

  calls.length = 0;
  // Taken over by an open log stream.
  const streamed = base();
  streamed.logStream = { close() {} };
  run(streamed);
  assert.deepEqual(calls, [], "an open logStream is already the transport — the fallback must stand down");
});

// --- OBS-T83-3: the monitor modal vs the auth mask -------------------------

test("OBS-T83-3: showing the auth overlay closes any open top-layer dialog", () => {
  const h = teardownHarness({ openDialogs: ["modal-monitor", "modal-create-wt"] });
  h.h.showAuthExpired(false);
  assert.equal(h.dialogs[0].closes, 1, "the Resource Monitor dialog is closed by showAuthExpired");
  assert.equal(h.dialogs[1].closes, 1, "every open top-layer dialog is closed, not just the monitor");
  assert.equal(h.dialogs[0].open, false);
});

test("OBS-T83-3: the monitor pollers and open entry bail on the auth latch", () => {
  const monitorFactory = new Function("deps", `
    const { api, console, document, setInterval, clearInterval, renderMonitorStats, state } = deps;
    let monitorTimer = null;
    const monitorExpandedTrees = new Set();
    ${[
      "function escapeHTML",
      "function formatBytes(bytes)",
      "function alertWorstSeverity",
      "function alertBadgeText",
      "function monitorAlertsHTML",
      "function applyMonitorAlerts",
      "async function fetchMonitorStats",
      "function openModalMonitor",
      "function closeMonitorModal",
      "function handleMonitorDialogClose",
    ].map((h) => sliceBlock(script, h)).join("\n\n")}
    return {
      fetchMonitorStats,
      openModalMonitor,
      monitorTimerActive: () => monitorTimer !== null,
    };
  `);

  const opened = [];
  let shown = 0;
  const dlg = { open: false, showModal() { shown++; this.open = true; }, close() { this.open = false; } };
  const document = {
    getElementById: (id) => (id === "modal-monitor" ? dlg : null),
    querySelectorAll: () => [],
  };
  const state = { authExpired: true };
  const apiCalls = [];
  const m = monitorFactory({
    api: (path) => { apiCalls.push(path); return Promise.resolve({}); },
    console: { error() {}, log() {} },
    document,
    state,
    setInterval: (fn, ms) => { opened.push({ fn, ms }); return 1; },
    clearInterval: () => {},
    renderMonitorStats: () => {},
  });

  // A dead credential refuses to open a new monitor dialog and starts no poll.
  m.openModalMonitor();
  assert.equal(shown, 0, "openModalMonitor refuses under the auth latch");
  assert.equal(m.monitorTimerActive(), false, "and arms no 2s poll");

  // A directly invoked tick (a stray/leaked timer) performs no request.
  dlg.open = true; // pretend the dialog is open to prove the latch is what blocks it, not dialog.open
  m.fetchMonitorStats();
  assert.deepEqual(apiCalls, [], "fetchMonitorStats does not put the dead credential on the wire");
});

// --- F1 (arbitration): closing the dialog must not re-dial a dead credential
//
// The F1 shape, driven exactly as the browser drives it: the Resource Monitor
// is OPEN across the revoke, showAuthExpired closes it, the real <dialog>
// fires its 'close' event, and the shipped handleMonitorDialogClose repaints
// the status-bar badge. The badge repaint goes through fetchMonitorAlerts,
// the ONE monitor request that runs with the dialog closed — without the
// F1 latch guard it lands on /api/monitor/alerts with the revoked cookie and
// charges the per-IP auth limiter. Probe shape (dual-review form): the
// request list must be [] after the fix, and is ["/api/monitor/alerts"]
// before it.
test("F1: the dialog close repaint issues ZERO requests once the credential is dead", () => {
  const monitorFactory = new Function("deps", `
    const { api, console, document, setInterval, clearInterval, renderMonitorStats, state } = deps;
    let monitorTimer = null;
    let monitorAlertsTimer = null;
    const monitorExpandedTrees = new Set();
    ${[
      "function escapeHTML",
      "function formatBytes(bytes)",
      "function alertWorstSeverity",
      "function alertBadgeText",
      "function monitorAlertsHTML",
      "function applyMonitorAlerts",
      "async function fetchMonitorAlerts",
      "function startMonitorAlertsPolling",
      "function stopMonitorAlertsPolling",
      "function handleMonitorDialogClose",
    ].map((h) => sliceBlock(script, h)).join("\n\n")}
    return { fetchMonitorAlerts, handleMonitorDialogClose };
  `);

  // A <dialog> stub with the real event contract: close() flips `open` and
  // dispatches 'close' ONCE per actual close, which is what runs the shipped
  // handleMonitorDialogClose (the repaint path under test).
  const listeners = {};
  const dlg = {
    open: true,
    addEventListener(type, fn) { (listeners[type] ??= []).push(fn); },
    dispatch(type) { for (const fn of listeners[type] || []) fn(); },
    showModal() { this.open = true; },
    close() { if (this.open) { this.open = false; this.dispatch("close"); } },
  };
  const badge = { textContent: "", hidden: false, classList: { add() {}, remove() {}, contains() { return false; } } };
  const bar = { classList: { add() {}, remove() {}, contains() { return false; } } };
  const document = {
    getElementById: (id) => (id === "modal-monitor" ? dlg
      : id === "status-bar" ? bar
        : id === "status-bar-alerts" ? badge : null),
    querySelectorAll: () => [],
  };

  const requests = [];
  const m = monitorFactory({
    api: (path) => { requests.push(path); return Promise.resolve({ alerts: [], sampled_at_ms: 1 }); },
    console: { error() {}, log() {} },
    document,
    // The page state AFTER the revoke: showAuthExpired latched it, closed the
    // dialog, and this is the close event that follows (see the harness case
    // above for the close itself).
    state: { authExpired: true },
    setInterval: () => 1,
    clearInterval: () => {},
    renderMonitorStats: () => {},
  });

  dlg.addEventListener("close", m.handleMonitorDialogClose);
  dlg.close();

  assert.deepEqual(requests, [],
    "a dead credential's dialog-close repaint must not reach /api/monitor/alerts (F1)");
});
