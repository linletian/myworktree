// Behavioral tests for the instance-status handling in the terminal UI
// (issue #80): a newly created instance is observed as `starting` for a short
// window, and the frontend must neither paint it as stopped nor leave it
// without a transport.
//
// The logic under test lives in the web root (index.html's inline script and
// kinds/pty.js), so this file lives in testdata/ instead of static/ on
// purpose: static/* is embedded and served to every browser, and test code
// does not belong in the web root.
//
// The functions are sliced out of the real sources and evaluated against
// stubbed browser state, so the assertions run against the shipped code
// rather than a copy of it. Run: node --test testdata/terminal_status.test.mjs
// (also wired into terminal_status_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");
const ptySource = readFileSync(join(staticDir, "kinds", "pty.js"), "utf8");

// --- source slicing helpers -------------------------------------------------

function inlineScript(html) {
  const start = html.lastIndexOf("<script>");
  const end = html.indexOf("</script>", start);
  assert.ok(start > 0 && end > start, "could not locate index.html's inline <script> block");
  return html.slice(start + "<script>".length, end);
}

// Slices a `function name(...) { ... }` declaration by brace matching.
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

// Quote/comment-aware variant of sliceBlock. parseTTYControlMessage holds
// the literal string "{" and a literal "}" comparison, which the naive brace
// counter of sliceBlock cannot balance; this variant skips over string
// literals, line comments and block comments while counting. It is used only
// by the issue #87 WS-cursor section so existing slices are untouched.
function sliceBlockQuoted(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  let depth = 0;
  let quote = null;
  for (let i = src.indexOf("{", start); i < src.length; i++) {
    const ch = src[i];
    if (quote) {
      if (ch === "\\") { i++; continue; }
      if (ch === quote) quote = null;
      continue;
    }
    if (ch === '"' || ch === "'" || ch === "`") { quote = ch; continue; }
    if (ch === "/" && src[i + 1] === "/") {
      i = src.indexOf("\n", i);
      if (i < 0) break;
      continue;
    }
    if (ch === "/" && src[i + 1] === "*") {
      i = src.indexOf("*/", i);
      if (i < 0) break;
      i++;
      continue;
    }
    if (ch === "{") depth++;
    else if (ch === "}") {
      depth--;
      if (depth === 0) return src.slice(start, i + 1);
    }
  }
  throw new Error(`unbalanced braces while slicing ${JSON.stringify(header)}`);
}

// Slices a single `const X = ...;` statement up to its terminating semicolon.
function sliceStatement(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  const end = src.indexOf(";", start);
  assert.notEqual(end, -1, `no statement terminator after ${JSON.stringify(header)}`);
  return src.slice(start, end + 1);
}

const terminalFilterFunctions = new Function(`
  ${sliceStatement(inlineScript(indexSource), "const MIN_RESPONSE_LENGTH")}
  ${sliceBlockQuoted(inlineScript(indexSource), "function sanitizeTerminalOutput")}
  ${sliceBlockQuoted(inlineScript(indexSource), "function isTerminalQueryResponse")}
  return { sanitizeTerminalOutput, isTerminalQueryResponse };
`)();

test("issue #163: output sanitizing preserves plain text and filters only complete ESC responses", () => {
  const preserved = [
    "A11R B1R C",
    "run 1;1R now",
    "res 640x480R",
    "DDR3R memory",
    "test 2024;2R x",
    "v1;2c rel",
    "cfg 1;rgb:ff0000 keep",
    "[1;1R] report",
    "]11;rgb:0000/0000/0000 in json",
    "2027;0$y",
    "x11R6 dir",
    "12RPM ok",
  ];
  for (const text of preserved) {
    assert.equal(terminalFilterFunctions.sanitizeTerminalOutput(text), text, JSON.stringify(text));
  }
  assert.equal(
    terminalFilterFunctions.sanitizeTerminalOutput("A11") + terminalFilterFunctions.sanitizeTerminalOutput("R B1R C"),
    "A11R B1R C",
    "plain text must survive arbitrary decoded-chunk boundaries",
  );
  const splitOsc = ["\x1b]11;rgb:0b0b/1010/2020", "\x1b\\"];
  assert.equal(
    splitOsc.map(terminalFilterFunctions.sanitizeTerminalOutput).join(""),
    splitOsc.join(""),
    "OSC split before its terminator is deliberately preserved, not partially stripped",
  );

  const filtered = [
    "\x1b]11;rgb:0b0b/1010/2020\x1b\\",
    "\x1b]4;0;rgb:2e2e/3434/3636\x07",
    "\x1b[?1;2c",
    "\x1b[?2027;0$y",
    "\x1b[35;107R",
    "\x1b[?35;107R",
    "\x1b[?1007h",
  ];
  for (const text of filtered) {
    assert.equal(terminalFilterFunctions.sanitizeTerminalOutput(text), "", JSON.stringify(text));
  }
});

test("issue #163: input filtering requires a complete ESC response", () => {
  const preserved = [
    "11R", "1R", ";1R", "1;1R", "2025R", "11r", "1r",
    "rgb:ff0000", "?1$y", "1;2c", "a11R", "11RR", "hello world",
    "\x1b[1;1r",
    "\x1b[?1;1r",
    "\x1b]0;window title\x07",
    "\x1b]11;?\x07",
    "\x1bP$qm\x1b\\",
    "\x1bP0\x1b\\",
    "\x1b[200~11R\x1b[201~",
  ];
  for (const data of preserved) {
    assert.equal(terminalFilterFunctions.isTerminalQueryResponse(data), false, `PASS ${JSON.stringify(data)}`);
  }

  const filtered = [
    "\x1b[1;1R",
    "\x1b[?1;1R",
    "\x1b[?1;2c",
    "\x1b[?2027;0$y",
    "\x1b]11;rgb:0b0b/1010/2020\x1b\\",
    "\x1b]4;0;rgb:2e2e/3434/3636\x07",
    "\x1bP1$r0m\x1b\\",
    "\x1bP0$r\x1b\\",
  ];
  for (const data of filtered) {
    assert.equal(terminalFilterFunctions.isTerminalQueryResponse(data), true, `DROP ${JSON.stringify(data)}`);
  }
});

// --- index.html harness -----------------------------------------------------

const indexFactory = new Function("deps", `
  const {
    state, terminalSessions, window, WebSocket, EventSource, setTimeout, clearTimeout,
    disconnectTTY, loadLog, connectTTY, hasLiveTTYConnection, destroyTerminalSession,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    "const TTY_LIVENESS_CHECK_MS",
    "const TTY_LIVENESS_STALE_MS",
    // Issue #114 decision 2: the fixed TTY_RECONNECT_DELAY_MS is gone;
    // reconnectStaleTTY's socket arm now schedules through
    // armTTYBackoffReconnect, so the backoff constants must be sliced in.
    "const TTY_RECONNECT_BASE_MS",
    "const TTY_RECONNECT_CAP_MS",
    "const TTY_RECONNECT_CAP_MS_HIDDEN",
    "const TTY_BACKOFF_RESET_ALIVE_MS",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function isInstanceTerminalStatus",
    "function instanceStatusLabel",
    // Sliced with its consumers: hasTerminalTransportInFlight and
    // ensureTerminalLiveTransport consult the heartbeat staleness
    // predicate (issue #83), so the guard under test is the predicate
    // plus the guard, never a stub of either. reconnectStaleTTY is
    // sliced too - the poll's stale arm delegates to it, and a stub
    // would hide the DISCONNECTING wait-loop the helper exists to
    // prevent.
    "function isTTYHeartbeatStale",
    // issue #150: the shared input-availability predicates, sliced with their
    // consumers (pinned here once, consumed through window by kinds/pty.js),
    // so the renderer harness publishes the production rule rather than a copy.
    "function isTTYWsInputReady",
    "function isTTYSSEInputReady",
    "function isTTYInputReady",
    // issue #150 T03: the pending-input cleanup, sliced with the predicates it
    // reads (the renderer's _inputBuffer / _inputFlushTimer are dropped by THIS
    // shipped function, so the drop cases drive the real one).
    "function dropPendingTTYInput",
    "function reconcileTerminalSessions",
    "function syncActiveTerminalStatus",
    "function hasTerminalTransportInFlight",
    // Issue #114 decision 2: reconnectStaleTTY's socket arm schedules
    // through the backoff helper - sliced, never stubbed, so the tests
    // exercise the shipped cadence instead of a stub's.
    "function ttyReconnectDelayMs",
    "function armTTYBackoffReconnect",
    "function reconnectStaleTTY",
    "function ensureTerminalLiveTransport",
    "function maybeDestroyInactiveStoppedSession",
  ].map(h => sliceBlock(inlineScript(indexSource), h)).join("\n\n")}
  return {
    isInstanceLiveStatus,
    isInstancePendingStatus,
    isInstanceTerminalStatus,
    instanceStatusLabel,
    isTTYHeartbeatStale,
    isTTYWsInputReady,
    isTTYInputReady,
    isTTYSSEInputReady,
    dropPendingTTYInput,
    // Exported so a harness can rewind lastDataAt by the SHIPPED threshold
    // instead of hardcoding 30000 and drifting from the constant.
    TTY_LIVENESS_STALE_MS,
    hasTerminalTransportInFlight,
    reconnectStaleTTY,
    reconcileTerminalSessions,
    syncActiveTerminalStatus,
    ensureTerminalLiveTransport,
    maybeDestroyInactiveStoppedSession,
  };
`);

function makeSession(id, extra = {}) {
  return {
    id,
    term: {},
    container: { style: {} },
    ttyState: "IDLE",
    ttySocket: null,
    logStream: null,
    ttyReconnectTimer: null,
    lastKnownStatus: null,
    // Mirrors both shipped session factories (issue #83); the harness and
    // the factories are pinned to agree by
    // TestTerminalStatusLivenessHeartbeatContract on the Go side.
    lastDataAt: 0,
    ttyLivenessTimer: null,
    ...extra,
  };
}

// issue #150: the shipped blocker is a container with a title and a sub-line
// (the #137/#143 overlay's title/sub visual language). The fake mirrors that
// shape, and syncTTYInputBlocker reaches both children through querySelector.
function makeTTYBlocker() {
  const title = { textContent: "" };
  const sub = { textContent: "" };
  return {
    hidden: true,
    title,
    sub,
    querySelector(selector) {
      if (selector === ".tty-blocker-title") return title;
      if (selector === ".tty-blocker-sub") return sub;
      throw new Error("unexpected TTY blocker selector: " + selector);
    },
  };
}

// Fresh page state plus call recorders for every collaborator the sliced
// functions talk to.
function indexHarness({ instances = [], activeInst = null, sessions = [] } = {}) {
  const calls = { connect: [], disconnect: [], loadLog: [], destroy: [] };
  const state = { instances, activeInst };
  const window = { __ptyRenderer: { allSessions: () => sessions } };
  const api = indexFactory({
    state,
    terminalSessions: {},
    window,
    WebSocket: { OPEN: 1 },
    setTimeout: () => 0, // reconnectStaleTTY arms a retry; these tests never fire it
    disconnectTTY: s => calls.disconnect.push(s.id),
    loadLog: (s) => { calls.loadLog.push(s.id); return Promise.resolve(); },
    // Mirrors the real connectTTY's two synchronous writes (index.html sets
    // ttyState before it constructs the socket). Without this the stub left
    // the session pristine and the guard under test was never exercised.
    connectTTY: s => {
      calls.connect.push(s.id);
      s.ttyState = "CONNECTING";
      s.ttySocket = { readyState: 0 };
    },
    hasLiveTTYConnection: id => !!sessions.find(s => s.id === id && s.live),
    destroyTerminalSession: (id) => {
      calls.destroy.push(id);
      const at = sessions.findIndex(s => s.id === id);
      if (at >= 0) sessions.splice(at, 1);
    },
  });
  return { api, calls, state, sessions };
}

// --- status classification --------------------------------------------------

test("the status-bar label follows the buckets for the web-UI kinds", () => {
  const { api } = indexHarness();
  // opencode-web / dsh-web renderers keep their iframes navigating while
  // the instance is `starting`, so "stopped" next to a live page was a lie.
  assert.equal(api.instanceStatusLabel({ status: "running" }, "opencode web ui"), "opencode web ui");
  assert.equal(api.instanceStatusLabel({ status: "unhealthy" }, "opencode web ui"), "opencode web ui");
  assert.equal(api.instanceStatusLabel({ status: "starting" }, "opencode web ui"), "starting...");
  assert.equal(api.instanceStatusLabel({ status: "stopping" }, "dsh web ui"), "stopping...");
  assert.equal(api.instanceStatusLabel({ status: "stopped" }, "dsh web ui"), "stopped");
  assert.equal(api.instanceStatusLabel({ status: "failed" }, "dsh web ui"), "stopped");
  assert.equal(api.instanceStatusLabel(null, "dsh web ui"), "stopped");
});

test("every framework status lands in exactly one bucket", () => {
  const { api } = indexHarness();
  const expected = {
    running: "live",
    unhealthy: "live",
    starting: "pending",
    stopping: "pending",
    stopped: "terminal",
    failed: "terminal",
    exited: "terminal",
  };
  for (const [status, bucket] of Object.entries(expected)) {
    const bucketOf = {
      live: api.isInstanceLiveStatus(status),
      pending: api.isInstancePendingStatus(status),
      terminal: api.isInstanceTerminalStatus(status),
    };
    const matched = Object.keys(bucketOf).filter(k => bucketOf[k]);
    assert.deepEqual(matched, [bucket], `status ${status} must be ${bucket}, got ${matched}`);
  }
  // An unknown or absent status is treated as terminal: the UI must not keep
  // a transport open on a record it cannot classify.
  for (const status of [undefined, null, "", "bogus"]) {
    assert.equal(api.isInstanceTerminalStatus(status), true, `status ${status} should be terminal`);
    assert.equal(api.isInstanceLiveStatus(status), false);
    assert.equal(api.isInstancePendingStatus(status), false);
  }
});

// --- the issue #80 regression: starting instance must not be stranded -------

test("issue #80: a starting instance is neither disconnected nor painted as stopped", () => {
  const session = makeSession("inst1", { lastKnownStatus: "starting" });
  const { api, calls } = indexHarness({
    instances: [{ id: "inst1", kind: "pty", status: "starting" }],
    activeInst: "inst1",
    sessions: [session],
  });

  api.reconcileTerminalSessions();

  assert.deepEqual(calls.disconnect, [], "a pending instance must keep its transport state");
  assert.deepEqual(calls.loadLog, [], "a pending instance must not be replayed as a stopped one");
  assert.deepEqual(calls.connect, [], "a pending instance has nothing to connect to yet");
});

test("issue #80: the next tick promotes the starting instance once it turns live", () => {
  const session = makeSession("inst1", { lastKnownStatus: "starting" });
  const instances = [{ id: "inst1", kind: "pty", status: "starting" }];
  const { api, calls } = indexHarness({ instances, activeInst: "inst1", sessions: [session] });

  // Tick 1: still starting — nothing happens.
  api.reconcileTerminalSessions();
  assert.deepEqual(calls.connect, []);

  // Tick 2: the ready signal landed.
  instances[0].status = "running";
  api.reconcileTerminalSessions();
  assert.deepEqual(calls.connect, ["inst1"], "the live status must promote the session");
  assert.equal(session.lastKnownStatus, "running");
});

test("the promotion does not flap an in-flight connection", () => {
  // hasLiveTTYConnection() is false while the socket is still CONNECTING, so
  // a weaker guard would tear the WebSocket down and re-open it every 2s.
  // Each case is the active session on its own, so every guard in
  // ensureTerminalLiveTransport() is individually load-bearing.
  const cases = [
    ["a CONNECTING socket", { ttyState: "CONNECTING", ttySocket: {} }],
    ["a CONNECTING state with no socket yet", { ttyState: "CONNECTING" }],
    ["a DISCONNECTING state", { ttyState: "DISCONNECTING" }],
    ["a socket assigned before the state moves", { ttySocket: {} }],
    ["a live SSE stream", { logStream: {} }],
    ["a pending reconnect timer", { ttyReconnectTimer: 42 }],
    ["an activation awaiting its log load", { loadLogController: {} }],
    ["an already READY socket", { live: true, ttySocket: {}, ttyState: "READY" }],
  ];
  for (const [label, extra] of cases) {
    const session = makeSession("inst1", extra);
    const { api, calls } = indexHarness({
      instances: [{ id: "inst1", status: "running" }],
      activeInst: "inst1",
      sessions: [session],
    });
    api.ensureTerminalLiveTransport(session);
    assert.deepEqual(calls.connect, [], `must not reconnect a session with ${label}`);
  }
});

test("the promotion connects once and then leaves the session to its own bring-up", () => {
  const idle = makeSession("inst1");
  const live = makeSession("inst2", { live: true, ttySocket: {}, ttyState: "READY" });
  const instances = [{ id: "inst1", status: "running" }, { id: "inst2", status: "running" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [idle, live] });

  api.ensureTerminalLiveTransport(idle);
  api.ensureTerminalLiveTransport(live);
  api.ensureTerminalLiveTransport(idle); // caller asked twice

  assert.deepEqual(calls.connect, ["inst1"], "a second ask must not open a second socket");
  assert.equal(idle.ttyState, "CONNECTING", "the session is handed to the connect that was started");
});

test("the promotion refuses sessions that are not the active tab", () => {
  const session = makeSession("inst1");
  const { api, calls } = indexHarness({
    instances: [{ id: "inst1", status: "running" }],
    activeInst: "other",
    sessions: [session],
  });
  api.ensureTerminalLiveTransport(session);
  assert.deepEqual(calls.connect, []);
});

// --- terminal transitions ---------------------------------------------------

test("entering a terminal status disconnects and replays the log exactly once", () => {
  const session = makeSession("inst1", { lastKnownStatus: "running" });
  const instances = [{ id: "inst1", status: "running" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [session] });

  instances[0].status = "exited"; // crashed on its own
  api.reconcileTerminalSessions();
  assert.deepEqual(calls.disconnect, ["inst1"]);
  assert.deepEqual(calls.loadLog, ["inst1"], "the crash must render the log plus the stopped banner");

  // A second tick while it stays stopped must not refetch / repaint.
  api.reconcileTerminalSessions();
  assert.deepEqual(calls.loadLog, ["inst1"], "the log replay must happen once, not on every poll");
  assert.deepEqual(calls.disconnect, ["inst1", "inst1"], "disconnect is idempotent and cheap");
});

test("a failed terminal replay backs off instead of retrying every tick", () => {
  // loadLog() reports its failures into the terminal, so an unbounded 2s
  // retry would append one error line per tick forever.
  const session = makeSession("inst1", { lastKnownStatus: "running" });
  const instances = [{ id: "inst1", status: "running" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [session] });

  instances[0].status = "stopped";
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 1);

  session.lastLogLoadFailed = true;
  session.lastLogLoadFailures = 3; // next retry is 8s away
  session.lastLogLoadAttemptAt = Date.now();
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 1, "not yet due");

  api.reconcileTerminalSessions();
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 1, "still not due, however many ticks pass");

  session.lastLogLoadAttemptAt = Date.now() - 8001;
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 2, "due once the backoff elapsed");

  session.lastLogLoadFailed = false;
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 2, "a success stops the retry loop for good");
});

test("a start that fails while pending still gets the stopped banner", () => {
  const session = makeSession("inst1", { lastKnownStatus: "starting" });
  const instances = [{ id: "inst1", status: "starting" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [session] });

  api.reconcileTerminalSessions(); // starting
  instances[0].status = "failed";
  api.reconcileTerminalSessions();

  assert.deepEqual(calls.disconnect, ["inst1"]);
  assert.deepEqual(calls.loadLog, ["inst1"]);
});

test("a failed terminal replay keeps being retried until one lands", () => {
  // loadLog swallows its own errors, so the latch needs its own flag: without
  // it the once-per-transition replay never runs again and the tab is left
  // with neither log nor banner until someone hits Refresh by hand.
  const session = makeSession("inst1", { lastKnownStatus: "running" });
  const instances = [{ id: "inst1", status: "running" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [session] });

  instances[0].status = "stopped";
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 1, "first attempt on entry to the terminal bucket");

  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 1, "no retry while the last attempt succeeded");

  session.lastLogLoadFailed = true; // the fetch rejected
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 2, "a failed attempt must be retried");

  session.lastLogLoadFailed = false;
  api.reconcileTerminalSessions();
  assert.equal(calls.loadLog.length, 2, "and the retry stops once one succeeds");
});

test("an unhealthy instance keeps its transport instead of being torn down", () => {
  const session = makeSession("inst1", { lastKnownStatus: "running" });
  const instances = [{ id: "inst1", status: "running" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [session] });

  instances[0].status = "unhealthy";
  api.reconcileTerminalSessions();

  assert.deepEqual(calls.disconnect, [], "unhealthy means the process is still alive");
  assert.deepEqual(calls.loadLog, [], "unhealthy must not repaint the screen as stopped");
  assert.deepEqual(calls.connect, ["inst1"], "unhealthy instances get a transport like running ones");
});

// --- inactive sessions ------------------------------------------------------

test("inactive sessions are destroyed only once the status is terminal", () => {
  const starting = makeSession("a1");
  const stopped = makeSession("a2");
  const live = makeSession("a3");
  const { api, calls } = indexHarness({
    instances: [
      { id: "a1", status: "starting" },
      { id: "a2", status: "stopped" },
      { id: "a3", status: "running" },
    ],
    activeInst: "a0",
    sessions: [starting, stopped, live],
  });

  api.reconcileTerminalSessions();
  assert.deepEqual(calls.destroy, ["a2"], "only terminal-bucket inactive sessions are destroyed");
});

test("a vanished instance destroys its session", () => {
  const session = makeSession("a1");
  const { api, calls } = indexHarness({ instances: [], activeInst: "a0", sessions: [session] });
  api.reconcileTerminalSessions();
  assert.deepEqual(calls.destroy, ["a1"]);
});

test("maybeDestroyInactiveStoppedSession keeps a starting instance alive", () => {
  const starting = makeSession("a1");
  const stopped = makeSession("a2");
  const { api, calls } = indexHarness({
    instances: [{ id: "a1", status: "starting" }, { id: "a2", status: "stopped" }],
    activeInst: "a0",
    sessions: [starting, stopped],
  });
  api.maybeDestroyInactiveStoppedSession("a1");
  api.maybeDestroyInactiveStoppedSession("a2");
  api.maybeDestroyInactiveStoppedSession("a0"); // the active tab is never destroyed
  assert.deepEqual(calls.destroy, ["a2"]);
});

// --- [Process Stopped] banner paths -----------------------------------------

const STOPPED_BANNER = "\r\n\r\n\x1b[41;37m[Process Stopped]\x1b[0m\r\n";

const stopInstanceFactory = new Function("deps", `
  const { state, terminalSessions, window, document, api, refresh, alert,
          renderWorkspace, setTimeout, clearTimeout, selectInstance } = deps;
  // Merged T23 + issue #176 harness: stopInstance delegates to stopOperation
  // through instanceActionAllowedForId / instanceActionInFlight wrappers and
  // the unified pending helper; renderWorkspace is an inert stub here (the
  // DOM projection itself is covered by instance_actions.test.mjs).
  ${sliceStatement(inlineScript(indexSource), "const WEB_UI_KINDS")}
  ${sliceStatement(inlineScript(indexSource), "const PENDING_CONFIRM_TIMEOUT_MS")}
  ${sliceStatement(inlineScript(indexSource), "const INSTANCE_LIVE_STATUSES")}
  ${sliceStatement(inlineScript(indexSource), "const INSTANCE_PENDING_STATUSES")}
  ${sliceBlock(inlineScript(indexSource), "function isInstanceLiveStatus")}
  ${sliceBlock(inlineScript(indexSource), "function isInstancePendingStatus")}
  ${sliceBlock(inlineScript(indexSource), "function isInstanceTerminalStatus")}
  ${sliceStatement(inlineScript(indexSource), "const INSTANCE_TERMINAL_ACTION_STATUSES")}
  ${sliceStatement(inlineScript(indexSource), "const START_STOP_REVEAL_MS")}
  ${sliceStatement(inlineScript(indexSource), "const STOP_RETRY_UNLOCK_MS")}
  ${sliceStatement(inlineScript(indexSource), "const START_INTENT_MAX_MS")}
  ${sliceStatement(inlineScript(indexSource), "const startIntentById")}
  ${sliceBlock(inlineScript(indexSource), "function getInstanceActionModel")}
  ${sliceBlock(inlineScript(indexSource), "function buildInstancePhaseContext")}
  ${sliceBlock(inlineScript(indexSource), "function reconcileInstanceActionPhases")}
  ${sliceBlock(inlineScript(indexSource), "function instanceActionAllowedForId")}
  let pendingAction = null;
  const pendingActionsByKey = new Map();
  let operationGeneration = 0;
  let pendingNotice = null;
  let lastKnownByID = {};
  ${[
    "function pendingIdentityMatches",
    "function pendingByGeneration",
    "function syncPendingActionMirror",
    "function findPendingFor",
    "function acquirePending",
    "function isCurrentPending",
    "function releasePending",
    "function syncPendingButtons",
    "function pendingReplacementFor",
    "function teardownReplacedRenderer",
    "function getTerminalSession",
    "function getActiveTerminalSession",
    "async function followReplacedInstance",
    "async function stopOperation",
    "async function stopInstance",
  ].map(h => sliceBlock(inlineScript(indexSource), h)).join("\n\n")}
  return { stopInstance };
`);

function stopInstanceHarness(kind = "pty") {
  const state = {
    activeInst: "A",
    instances: [
      { id: "A", kind, status: "running" },
      { id: "B", kind: "pty", status: "running" },
    ],
  };
  const writes = { A: [], B: [] };
  const terminalSessions = {
    B: makeSession("B", { term: { write: text => writes.B.push(text) } }),
  };
  if (kind === "pty") {
    terminalSessions.A = makeSession("A", { term: { write: text => writes.A.push(text) } });
  }
  const destroyedFrames = [];
  const window = {
    KindRenderers: {
      "dsh-web": { destroyFrame: id => destroyedFrames.push(id) },
    },
  };
  let releaseStop;
  const stopResponse = new Promise(resolve => { releaseStop = resolve; });
  const calls = { refreshes: 0, alerts: [] };
  const api = stopInstanceFactory({
    state,
    terminalSessions,
    window,
    document: { getElementById: () => null },
    api: () => stopResponse,
    refresh: async () => { calls.refreshes++; },
    alert: e => calls.alerts.push(String(e)),
    setTimeout: () => 0,
    clearTimeout: () => {},
    // Injected only for followReplacedInstance's 410 path, which these
    // banner cases never take (the stop POST resolves {}); its first
    // observable effect is re-pointing state.activeInst.
    selectInstance: (id) => { state.activeInst = id; },
    // stopInstance wrappers re-project actions via renderWorkspace; inert stub here.
    renderWorkspace: () => {},
  });
  return {
    api, state, writes, destroyedFrames, calls,
    releaseStop: () => releaseStop({}),
  };
}

for (const kind of ["pty", "dsh-web"]) {
  test(`stopInstance does not paint the stopped banner after switching away from ${kind}`, async () => {
    const h = stopInstanceHarness(kind);
    const pending = h.api.stopInstance();
    h.state.activeInst = "B";
    h.releaseStop();
    await pending;

    assert.deepEqual(h.writes.A, [], "the inactive stopped instance gets no immediate banner");
    assert.deepEqual(h.writes.B, [], "the newly active live terminal is never painted as stopped");
    assert.deepEqual(h.destroyedFrames, kind === "dsh-web" ? ["A"] : []);
    assert.equal(h.calls.refreshes, 1, "the normal refresh still runs");
    assert.deepEqual(h.calls.alerts, []);
  });
}

test("stopInstance keeps the immediate banner on the stopped active PTY", async () => {
  const h = stopInstanceHarness();
  const pending = h.api.stopInstance();
  h.releaseStop();
  await pending;

  assert.equal(h.writes.A.filter(text => text.includes(STOPPED_BANNER)).length, 1);
  assert.deepEqual(h.writes.B, []);
  assert.equal(h.calls.refreshes, 1);
  assert.deepEqual(h.calls.alerts, []);
});

// loadLog is sliced separately to exercise its status-driven persistent banner
// against a stubbed fetch rather than stubbed out.
const loadLogFactory = new Function("deps", `
  const {
    state, fetch, headers, rememberServerRevision, AbortController,
    reportSessionError, writeSanitizedTerminalOutput,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    // The two cursor states loadLog chooses between (issue #86).
    "const CURSOR_UNKNOWN",
    "const CURSOR_FOLLOW_LIVE_END",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function isInstanceTerminalStatus",
    "async function loadLog",
  ].map(h => sliceBlock(inlineScript(indexSource), h)).join("\n\n")}
  return { loadLog };
`);

function loadLogHarness(status, { offset = "42", fail = false } = {}) {
  const writes = [];
  const resets = { count: 0 };
  const session = makeSession("inst1", {
    term: {
      reset: () => { resets.count++; },
      write: text => writes.push(text),
    },
  });
  const requests = [];
  const errors = [];
  const api = loadLogFactory({
    state: { instances: [{ id: "inst1", status }], activeInst: "inst1" },
    fetch: (url) => {
      requests.push(url);
      if (fail) return Promise.reject(new Error("network down"));
      return Promise.resolve({
        ok: true,
        text: () => Promise.resolve("log bytes"),
        headers: { get: (name) => (name === "X-Log-Offset" ? offset : null) },
      });
    },
    headers: {},
    rememberServerRevision: () => {},
    AbortController,
    reportSessionError: (s, what, err) => errors.push(`${what}: ${err}`),
    // Mirrors the REAL writeSanitizedTerminalOutput contract: sanitizes,
    // writes nothing when the result is empty, and RETURNS the character
    // count (.length, not bytes) the caller uses as a > 0 gate on whether
    // the screen holds anything (issue #86).
    writeSanitizedTerminalOutput: (s, text) => {
      if (!text) return 0;
      writes.push(text);
      return text.length;
    },
  });
  return { api, session, writes, resets, requests, errors };
}

test("loadLog latches its own outcome so a failed replay can be retried", async () => {
  // The reconciler replays the terminal bucket once per transition, and
  // loadLog swallows its own errors — so without this latch a transient fetch
  // failure would leave the tab with neither log nor banner, and nothing would
  // ever ask again.
  const failed = loadLogHarness("stopped", { fail: true });
  await failed.api.loadLog(failed.session);
  assert.equal(failed.session.lastLogLoadFailed, true);
  assert.equal(failed.errors.length, 1, "the failure is still reported to the user");
  assert.deepEqual(failed.writes, [], "and nothing was painted");

  // loadLog owns the backoff inputs; the reconciler only reads them, so the
  // counter and the timestamp have to be set here to mean anything.
  assert.equal(failed.session.lastLogLoadFailures, 1, "one failure counted");
  assert.ok(failed.session.lastLogLoadAttemptAt > 0, "the attempt is timestamped");

  const ok = loadLogHarness("stopped");
  await ok.api.loadLog(ok.session);
  assert.equal(ok.session.lastLogLoadFailed, false);
  assert.equal(ok.session.lastLogLoadFailures, 0, "a success resets the backoff");
  assert.ok(ok.writes.length > 0);
});

test("loadLog paints [Process Stopped] only for a terminal status", async () => {
  const expected = {
    running: { banner: false, reset: false },
    unhealthy: { banner: false, reset: false },
    starting: { banner: false, reset: false },
    stopping: { banner: false, reset: false },
    stopped: { banner: true, reset: true },
    failed: { banner: true, reset: true },
    exited: { banner: true, reset: true },
  };
  for (const [status, want] of Object.entries(expected)) {
    const { api, session, writes, resets } = loadLogHarness(status);
    await api.loadLog(session);
    const bannered = writes.some(w => w.includes("[Process Stopped]"));
    assert.equal(bannered, want.banner, `status ${status}: banner expectation`);
    assert.equal(resets.count, want.reset ? 1 : 0, `status ${status}: terminal reset expectation`);
    // The log itself is always replayed.
    assert.ok(writes.includes("log bytes"), `status ${status}: the log must still be written`);
  }
});

test("loadLog keeps the byte cursor in step with the replay (issue #81 contract)", async () => {
  const { api, session } = loadLogHarness("running", { offset: "4096" });
  await api.loadLog(session);
  assert.equal(session.logCursor, 4096);

  // A stripped X-Log-Offset must not reset the cursor to 0: startSSE would
  // then replay the oldest 64 KB on top of the tail just written. Issue
  // #86 gave that case its own state — the tail IS painted, only its
  // offset is unknown — so the answer is the follow-live-end sentinel, and
  // a stale positive cursor is not retained either: it describes a screen
  // this replay has already overwritten.
  const missing = loadLogHarness("running", { offset: null });
  missing.session.logCursor = 1234;
  await missing.api.loadLog(missing.session);
  assert.equal(missing.session.logCursor, -2);
});

// --- kinds/pty.js activate() ------------------------------------------------

function ptyHarness({ doc } = {}) {
  const calls = { connect: [], disconnect: [], loadLog: [], focus: [], reset: [], status: [] };
  const window = {
    state: { instances: [], activeInst: null },
    registerRenderer(kind, renderer) {
      this.KindRenderers = this.KindRenderers || {};
      this.KindRenderers[kind] = renderer;
    },
    isInstanceLiveStatus: s => s === "running" || s === "unhealthy",
    isInstancePendingStatus: s => s === "starting" || s === "stopping",
    isInstanceTerminalStatus: s => !(s === "running" || s === "unhealthy" || s === "starting" || s === "stopping"),
    hasLiveTTYConnection: () => false,
    resetTerminalForSwitch: s => calls.reset.push(s.id),
    disconnectTTY: s => calls.disconnect.push(s.id),
    loadLog: (s) => { calls.loadLog.push(s.id); return Promise.resolve(); },
    // Mirrors the real connectTTY, which begins by disconnecting and thereby
    // cancelling a queued retry timer.
    connectTTY: s => { calls.connect.push(s.id); s.ttyReconnectTimer = null; },
    focusTerminalIfPossible: () => calls.focus.push(true),
    updateStatus: text => calls.status.push(text),
  };
  const document = doc || { getElementById: () => null };
  const load = new Function("window", "document", "WebSocket", "ResizeObserver", ptySource);
  load(window, document, { OPEN: 1 }, class {
    observe() {}
    disconnect() {}
  });
  // The in-flight guard is shared with index.html (one definition, both paths);
  // these tests drive the sliced copy so the two cannot drift apart.
  const api = indexFactory({
    state: window.state,
    terminalSessions: {},
    window,
    WebSocket: { OPEN: 1 },
    // The browser's EventSource constants, so the sliced SSE half of the
    // shared predicate reads readyState the way the page does.
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
    setTimeout: () => 0, // reconnectStaleTTY arms a retry; these tests never fire it
    // issue #150: dropPendingTTYInput cancels the REAL timer the renderer's
    // onData armed (pty.js runs against the real global timer in this
    // harness), so the cancellation must be the real one too.
    clearTimeout: (id) => clearTimeout(id),
    disconnectTTY: () => {},
    loadLog: () => Promise.resolve(),
    connectTTY: () => {},
    hasLiveTTYConnection: () => false,
    destroyTerminalSession: () => {},
  });
  return { renderer: window.__ptyRenderer, window, calls, api };
}

function activateWith(status, extra = {}, { pendingLoad = false, queueTTYResize = null } = {}) {
  const h = ptyHarness();
  if (pendingLoad) {
    // Hold loadLog open: the window in which the queued retry used to still be
    // armed, because activate() only reaches disconnectTTY after it settles.
    let release;
    h.window.loadLog = (s) => {
      h.calls.loadLog.push(s.id);
      return new Promise((resolve) => { release = resolve; });
    };
    h.window.__releaseLoadLog = () => release();
  }
  // Explicit option, opt-in only: the fake window grows a queueTTYResize
  // witness for callers that pass one. Every existing caller leaves it null,
  // so the shipped activation path those tests run stays byte-for-byte the
  // one they assert against today — no new code path for old callers.
  if (queueTTYResize) h.window.queueTTYResize = queueTTYResize;
  const session = makeSession("inst1", extra);
  h.window.state.instances = [{ id: "inst1", kind: "pty", status }];
  h.window.state.activeInst = "inst1";
  // Both arguments must be forwarded: dropping `options` here would silently
  // disable the ignoreQueuedRetry handover the activation path asks for.
  h.window.hasTerminalTransportInFlight = (s, o) => h.api.hasTerminalTransportInFlight(s, o);
  h.renderer._sessions.set("inst1", session);
  h.renderer.activate(session, null);
  return { ...h, session };
}

test("pty activate(): a starting instance is left pending, not stopped", () => {
  const { calls } = activateWith("starting");
  assert.deepEqual(calls.disconnect, []);
  assert.deepEqual(calls.loadLog, [], "no stopped replay for a transient status");
  assert.deepEqual(calls.connect, [], "connectTTY is refused for pending; reconcile promotes later");
  assert.deepEqual(calls.status, ["starting..."]);
});

test("pty activate(): a stopping instance is left pending too", () => {
  const { calls } = activateWith("stopping");
  assert.deepEqual(calls.loadLog, []);
  assert.deepEqual(calls.status, ["stopping..."]);
});

test("pty activate(): a genuinely stopped instance still gets the replay and banner", () => {
  const { calls, session } = activateWith("stopped");
  assert.deepEqual(calls.disconnect, ["inst1"]);
  assert.deepEqual(calls.loadLog, ["inst1"]);
  assert.deepEqual(calls.status, ["stopped"]);
  assert.equal(session.lastKnownStatus, "stopped", "activate records the status so reconcile does not replay twice");
});

test("pty activate(): an unhealthy instance takes the live path", () => {
  const { calls, session } = activateWith("unhealthy");
  assert.deepEqual(calls.loadLog, ["inst1"]);
  assert.deepEqual(calls.disconnect, [], "an unhealthy process must not be disconnected");
  assert.deepEqual(calls.reset, ["inst1"]);
  assert.equal(session.logCursor, -1, "the cleared screen resets the cursor to unknown");
});

test("pty activate(): a running instance connects and records its status", () => {
  const { calls, session } = activateWith("running");
  assert.deepEqual(calls.reset, ["inst1"]);
  assert.equal(session.lastKnownStatus, "running");
  assert.deepEqual(calls.disconnect, []);
});

test("pty activate(): the in-flight early return says something", () => {
  // deactivate() leaves the status bar on "idle", so a silent return makes
  // re-selecting a tab look inert until the in-flight connect finishes.
  const connecting = activateWith("running", { ttyState: "CONNECTING" });
  assert.equal(connecting.calls.status.at(-1), "connecting...");

  const replaying = activateWith("running", { loadLogController: {} });
  assert.equal(replaying.calls.status.at(-1), "connecting...");

  // An SSE session is live, not connecting: do not overwrite its message.
  const streaming = activateWith("running", { logStream: {} });
  assert.deepEqual(streaming.calls.status, [], "the live SSE message must survive the guard");
});

test("pty activate(): a queued reconnect does not freeze an explicit re-selection", async () => {
  // The user asked for this tab. Waiting out the 5s timer left it on the
  // pre-drop screen, and the handshake replay then painted the last screenful
  // a second time — so activation takes the handover, and connectTTY's own
  // disconnect cancels the pending timer.
  const { calls, session } = activateWith("running", { ttyReconnectTimer: 42 });
  assert.deepEqual(calls.reset, ["inst1"], "the screen is cleared for the reconnect");
  assert.deepEqual(calls.loadLog, ["inst1"]);

  await new Promise(r => setTimeout(r, 0));
  assert.deepEqual(calls.connect, ["inst1"], "and the handover connects");
  assert.equal(session.ttyReconnectTimer, null, "the queued retry is cancelled, not left to fire");
});

test("pty activate(): the handover cancels the retry before loadLog settles", async () => {
  // The window that made the handover racy: connectTTY — and therefore
  // disconnectTTY, the only thing that clears ttyReconnectTimer — does not run
  // until loadLog resolves. A retry firing inside that window opened one
  // socket and replayed the tail, and the connect that followed opened a
  // second and replayed it again.
  const { window, session, calls } = activateWith("running", { ttyReconnectTimer: 42 }, { pendingLoad: true });
  assert.equal(session.ttyReconnectTimer, null, "the retry is cancelled at the takeover, not at connect time");

  window.__releaseLoadLog();
  await new Promise(r => setTimeout(r, 0));
  assert.deepEqual(calls.connect, ["inst1"], "so exactly one connect ever happens");
});

test("pty activate(): the handover still yields to its own loadLog and its socket", () => {
  // ignoreQueuedRetry is scoped to the timer arm alone: an activation already
  // bootstrapping must not be raced by a second one.
  for (const [label, extra] of [
    ["an activation awaiting its log load", { loadLogController: {}, ttyReconnectTimer: 42 }],
    ["a CONNECTING socket", { ttyState: "CONNECTING", ttySocket: {}, ttyReconnectTimer: 42 }],
    ["a live SSE stream", { logStream: {}, ttyReconnectTimer: 42 }],
  ]) {
    const { calls } = activateWith("running", extra);
    assert.deepEqual(calls.reset, [], `must not clear the screen with ${label}`);
    assert.deepEqual(calls.connect, [], `must not connect on top of ${label}`);
  }
});

// issue #116 D4② behaviour witnesses. tty_resize_refit.test.mjs:462-494
// pins the shipped delivery shape of activate at source level; these three
// run that same shipped activate() — loaded verbatim through ptyHarness and
// entered at h.renderer.activate(session, null) — and watch the events land.
// Size numbers (103x58) are arbitrary; only the guard they cross matters.

test("pty activate(): fits the host it re-showed, then delivers the fitted size once", () => {
  // One trace array carries both events AND the delivery args, so the whole
  // contract — fit strictly before queue, each exactly once, the measured
  // numbers, and the session being the very object activate() was given
  // (not a copy, not an id) — is asserted in a single deepEqual.
  const trace = [];
  let delivered = null;
  const { session } = activateWith("running", {
    term: { cols: 103, rows: 58 },
    fitAddon: { fit() { trace.push("fit"); } },
  }, {
    queueTTYResize: (s, cols, rows) => {
      delivered = s;
      trace.push(`queue ${cols}x${rows}`);
    },
  });
  assert.deepEqual(
    trace.map(e => e.startsWith("queue ")
      ? `${e} ${delivered === session ? "(same session)" : "(COPY!)"}` : e),
    ["fit", "queue 103x58 (same session)"],
    "fit, then exactly one delivery of the fitted size for the activated session");
});

test("pty activate(): a window without queueTTYResize activates without throwing", () => {
  // The isolation contract: the ptyHarness window ships no queueTTYResize,
  // like a page whose shell has not published it yet. The shipped `typeof`
  // guard must swallow the delivery, not throw, and the rest of activate()
  // must still run to its end.
  const trace = [];
  let activated;
  assert.doesNotThrow(() => {
    activated = activateWith("running", {
      term: { cols: 103, rows: 58 },
      fitAddon: { fit() { trace.push("fit"); } },
    });
  });
  assert.equal(typeof activated.window.queueTTYResize, "undefined", "witness absent, as shipped");
  assert.deepEqual(trace, ["fit"], "the fit still ran against the sized term");
  assert.equal(activated.session.lastKnownStatus, "running",
    "activate() still ran past the guarded delivery to its end");
});

test("pty activate(): a session whose term carries no size is not reported", () => {
  // The positive-size guard: a bare {} term (the makeSession default shape,
  // written explicitly here) has no cols/rows yet, so even with a published
  // queueTTYResize nothing may be delivered — an unmeasured host must not
  // pin the tty to a phantom size.
  const trace = [];
  activateWith("running", {
    term: {},
    fitAddon: { fit() { trace.push("fit"); } },
  }, {
    queueTTYResize: () => trace.push("queue"),
  });
  assert.deepEqual(trace, ["fit"], "fit ran, the size guard held the delivery back");
});

test("the poll-driven promotion still stands aside for a queued retry", () => {
  // The asymmetry is deliberate: the promotion is a bystander that would flap
  // the connection on every tick, so it passes no options and waits.
  const session = makeSession("inst1", { ttyReconnectTimer: 42 });
  const instances = [{ id: "inst1", status: "running" }];
  const { api, calls } = indexHarness({ activeInst: "inst1", instances, sessions: [session] });

  assert.equal(api.ensureTerminalLiveTransport(session), false, "the timer owns this session");
  assert.deepEqual(calls.connect, []);
  assert.equal(api.hasTerminalTransportInFlight(session, { ignoreQueuedRetry: true }), false,
    "activation is the caller that may take over");
  assert.equal(api.hasTerminalTransportInFlight(session), true);
});

test("pty activate(): classifies without the window helpers published", () => {
  // The inline fallbacks exist for a page that has not exported the bucket
  // helpers. All three must be guarded the same way — an unguarded call here
  // throws and takes the whole activation down.
  for (const status of ["starting", "stopping", "running", "unhealthy", "stopped", "failed", "exited"]) {
    const h = ptyHarness();
    delete h.window.isInstanceLiveStatus;
    delete h.window.isInstancePendingStatus;
    delete h.window.isInstanceTerminalStatus;
    delete h.window.hasTerminalTransportInFlight;
    const session = makeSession("inst1");
    h.window.state.instances = [{ id: "inst1", kind: "pty", status }];
    h.window.state.activeInst = "inst1";
    h.renderer._sessions.set("inst1", session);
    assert.doesNotThrow(() => h.renderer.activate(session, null), `status ${status}`);
  }
});

test("pty activate(): a tab switch during bring-up does not start a second one", () => {
  // A promotion may be mid-connect when the user switches back to the tab.
  // hasLiveTTYConnection() is false while the socket is CONNECTING, so
  // without the in-flight guard activate() would clear the screen and open a
  // competing socket — replaying the tail twice (issue #87).
  for (const [label, extra] of [
    ["a CONNECTING socket", { ttyState: "CONNECTING", ttySocket: {} }],
    ["an activation awaiting its log load", { loadLogController: {} }],
    ["a live SSE stream", { logStream: {} }],
  ]) {
    const { calls, session } = activateWith("running", extra);
    assert.deepEqual(calls.reset, [], `must not clear the screen with ${label}`);
    assert.deepEqual(calls.loadLog, [], `must not replay the log with ${label}`);
    assert.deepEqual(calls.disconnect, [], `must not drop the transport with ${label}`);
    // The status is recorded either way, so the reconciler keeps its say.
    assert.equal(session.lastKnownStatus, "running");
  }
});

// --- kinds/pty.js input path ------------------------------------------------

// The keystroke guard is the other half of issue #80: while the status read
// "starting", onData dropped every keystroke instead of forwarding it.
//
// `transport` (issue #83) additionally attaches a nominally-OPEN socket in
// the given ttyState, with lastDataAt fresh or past TTY_LIVENESS_STALE_MS,
// and records every send() on it - the gate under test is readyState PLUS
// the heartbeat stamp, and the socket has to exist for the stamp to mean
// anything. The predicate is wired in as the SLICED index.html function
// (that is exactly how the shipped page delivers it: the window export in
// index.html's export block), never a stub, so the renderer is judged
// against the same code the browser runs. `publishExport: false` reproduces
// a page where that export never happened, which must fall back to
// readyState-only instead of throwing. No transport at all - every
// pre-existing case here - keeps the plain HTTP path untouched.
// Shared transport shaper for BOTH factory harnesses (issue #150 T03). One
// place so the two factories are driven against byte-identical transport
// shapes: ttyState/stale/readyState build the WS side (readyState defaults to
// OPEN, and socket:false leaves no socket at all), and `sse: <readyState>`
// attaches a fake EventSource whose readyState is what the shared predicate
// reads — close() moves it to CLOSED exactly like the browser does, which is
// how the SSE-onerror transition is driven.
function applyTransport(session, transport, staleMs) {
  if (transport.socket !== false) {
    session.ttySocket = {
      readyState: transport.readyState ?? 1,
      sent: [],
      send(d) { this.sent.push(d); },
      close() { this.readyState = 3; },
    };
  }
  session.ttyState = transport.ttyState || "READY";
  session.lastDataAt = transport.stale ? Date.now() - staleMs - 1000 : Date.now();
  if (transport.sse !== undefined && transport.sse !== null) {
    session.logStream = {
      readyState: transport.sse,
      close() { this.readyState = 2; },
    };
  }
}

function ptySessionHarness(status, transport = null, { publishExport = true } = {}) {
  const posts = [];
  let onDataHandler = null;
  const termContainer = { appendChild() {} };
  const h = ptyHarness({
    doc: {
      getElementById: () => termContainer,
      createElement: () => ({ dataset: {}, style: {}, appendChild() {} }),
    },
  });
  h.window.state.instances = [{ id: "inst1", kind: "pty", status }];
  h.window.state.activeInst = "inst1";
  h.window.api = (url, opts) => { posts.push({ url, opts }); return Promise.resolve(); };
  h.window.Terminal = class {
    constructor() { this.cols = 80; this.rows = 24; }
    loadAddon() {}
    open() {}
    resize() {}
    onData(cb) { onDataHandler = cb; return { dispose() {} }; }
  };
  const session = h.renderer._createSession("inst1", termContainer);
  // The window export the renderer's gate reads (issue #83). Assigned after
  // load() on the same object pty.js closed over, so it arrives exactly as
  // the page's export statement would deliver it.
  if (publishExport) {
    h.window.isTTYHeartbeatStale = h.api.isTTYHeartbeatStale;
    // issue #150 (PLAN §3.1): the renderer's gate consumes THESE two window
    // exports, and a missing one must fail CLOSED — publishExport:false takes
    // both away, which is what the missing-export case drives.
    h.window.isTTYInputReady = h.api.isTTYInputReady;
    h.window.isTTYWsInputReady = h.api.isTTYWsInputReady;
  }
  if (transport) applyTransport(session, transport, h.api.TTY_LIVENESS_STALE_MS);
  // The factory batches keystrokes and flushes them on a short timer.
  const type = async (data) => {
    onDataHandler(data);
    await new Promise(resolve => setTimeout(resolve, 60));
  };
  // issue #150: synchronous entry point — the new input gate must reject a
  // keystroke WITHOUT creating _inputBuffer or arming _inputFlushTimer, and
  // those are only observable before the old 40ms flush has reset them. Pure
  // addition: every pre-existing case keeps driving `type` exactly as before.
  const typeNow = (data) => { onDataHandler(data); };
  // issue #150 review P1: xterm's blur can emit a focus-report sequence
  // through its own onData listener; the regression needs to inject that
  // exact path without going through a key press.
  const emitData = (data) => { if (onDataHandler) onDataHandler(data); };
  // window/api ride out with the harness: the #83 gate cases assert against
  // the very export the renderer reads, not a parallel copy of it.
  return { posts, session, type, typeNow, emitData, window: h.window, api: h.api };
}

test("pty input: a starting instance with no available transport accepts no keystrokes (issue #150)", async () => {
  // #150 CONTRACT UPDATE (decision source: PLAN §0.2 owner 取舍 + §2.1 truth
  // table row 5 and the pending-status constraint): the pre-#150 case pinned
  // "keystrokes POST to /api/instances/input while starting". The断线 HTTP
  // 兜底 is replaced — a session is input-ready only over a live WS or an
  // OPEN SSE, so a starting instance with neither must take NOTHING (the
  // workspace shows the local blocker instead, PLAN §2.2/§2.5). The pre-fix
  // failure of this case is T01 red evidence (POST arrives on the old gate).
  const h = ptySessionHarness("starting"); // no socket, no logStream: no input path exists
  assert.ok(!h.session.ttySocket && !h.session.logStream, "neither input condition exists");
  h.typeNow("ls\r");
  assert.equal(h.session._inputBuffer ?? "", "", "the new contract buffers nothing for an unavailable transport");
  assert.equal(h.session._inputFlushTimer ?? null, null, "and arms no 40ms flush timer");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "zero POST /api/instances/input (replaces the #80-era HTTP forwarding)");
});

test("pty input: a live or unhealthy instance with no available transport is blocked too (issue #150)", async () => {
  // Same #150 decision as the case above: the pre-#150 wording forwarded these
  // keystrokes over HTTP; PLAN §2.1 row 5 makes running/unhealthy with no live
  // WS and no OPEN SSE an unavailable input state — reject, do not queue.
  for (const status of ["running", "unhealthy"]) {
    const h = ptySessionHarness(status);
    h.typeNow("x");
    assert.equal(h.session._inputBuffer ?? "", "", `status ${status}: no app-level input buffer`);
    assert.equal(h.session._inputFlushTimer ?? null, null, `status ${status}: no flush timer`);
    await new Promise(resolve => setTimeout(resolve, 60));
    assert.equal(h.posts.length, 0, `status ${status} without any transport must accept no input`);
  }
});

test("pty input: a stopped instance swallows keystrokes", async () => {
  for (const status of ["stopped", "failed", "exited"]) {
    const h = ptySessionHarness(status);
    await h.type("x");
    assert.equal(h.posts.length, 0, `status ${status} must not accept input`);
  }
});
// --- WS byte cursor (issue #87) ---------------------------------------------

// connectTTY is sliced out of the shipped index.html and driven against a
// fake WebSocket so the URL construction, the `sync` offset echo handling
// and the cursor accounting run against real code. writeSanitizedTerminalOutput
// and decodeTTYOutputChunk are stubbed only to observe the calls; the
// cursor arithmetic itself lives in the sliced onmessage/onclose handlers.
//
// The issue #83 liveness path needs the OTHER half sliced in too, not
// stubbed: hasLiveTTYConnection + isTTYHeartbeatStale + the real
// disconnectTTY are the functions under test (a stub would make the
// "stale => reconnect" assertion assert nothing), and setInterval /
// clearInterval record the watchdog so the test can fire it on demand.
const ttyWsFactory = new Function("deps", `
  const {
    state, updateStatus, token, window, location, WebSocket, terminalSessions,
    resetTTYOutputDecoder, applyTTYSize, sendResize,
    syncTerminalToAppliedSize, focusTerminalIfPossible,
    writeSanitizedTerminalOutput, decodeTTYOutputChunk, startSSE,
    setTimeout, clearTimeout, setInterval, clearInterval, console,
    // Issue #114: the backoff helper is sliced (never stubbed), so the
    // harness injects a deterministic Math - random()=0.5 lands the jitter
    // factor on exactly 1.0 and the first reconnect arms at exactly
    // TTY_RECONNECT_BASE_MS.
    Math,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    "const TTY_LIVENESS_CHECK_MS",
    "const TTY_LIVENESS_STALE_MS",
    // Issue #114 decision 2 replaces the fixed delay with backoff caps.
    "const TTY_RECONNECT_BASE_MS",
    "const TTY_RECONNECT_CAP_MS",
    "const TTY_RECONNECT_CAP_MS_HIDDEN",
    "const TTY_BACKOFF_RESET_ALIVE_MS",
    // Issue #114 Phase B compressed-consumption guard (the inflation-ratio
    // guard was retired by the v8 re-arbitration; the backlog stays).
    "const TTY_CLIENT_BACKLOG_MAX_BYTES",
    // connectTTY's three-state `since` (issue #86) branches on these.
    "const CURSOR_UNKNOWN",
    "const CURSOR_FOLLOW_LIVE_END",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function parseTTYControlMessage",
    "function getTerminalSession",
    "function isTTYHeartbeatStale",
    "function hasLiveTTYConnection",
    // Issue #114 Phase B, sliced with their consumers (a stub would make
    // the notice/fencing/backoff assertions assert nothing): the fence
    // bumps inside disconnectTTY/onclose, the inflate pump and feed, the
    // shared stream reset, the notice handler and the backoff scheduler.
    "function bumpTTYGeneration",
    "function teardownTTYDecompressor",
    "function resetTTYStreamAndReconnect",
    "function sanitizeTerminalOutput",
    "function startTTYCompressedPipe",
    "async function pumpTTYDecompressor",
    "async function feedTTYCompressedFrame",
    "function handleTTYOverflow",
    "function ttyReconnectDelayMs",
    "function armTTYBackoffReconnect",
    "function disconnectTTY",
    "function reconnectStaleTTY",
    "function hasTerminalTransportInFlight",
    "function ensureTerminalLiveTransport",
    "function reconnectRunningTerminalSessions",
    "function connectTTY",
  ].map(h => sliceBlockQuoted(inlineScript(indexSource), h)).join("\n\n")}
  return {
    connectTTY,
    disconnectTTY,
    reconnectStaleTTY,
    ensureTerminalLiveTransport,
    reconnectRunningTerminalSessions,
    parseTTYControlMessage,
    hasLiveTTYConnection,
    isTTYHeartbeatStale,
    hasTerminalTransportInFlight,
    handleTTYOverflow,
    ttyReconnectDelayMs,
    armTTYBackoffReconnect,
    TTY_LIVENESS_STALE_MS,
    TTY_LIVENESS_CHECK_MS,
    TTY_RECONNECT_BASE_MS,
    TTY_RECONNECT_CAP_MS,
    TTY_RECONNECT_CAP_MS_HIDDEN,
    TTY_BACKOFF_RESET_ALIVE_MS,
    TTY_CLIENT_BACKLOG_MAX_BYTES,
  };
`);

// Fake timers: every scheduled callback is recorded and only runs when the
// test fires it, so nothing in the 5s/10s handshake windows can delay or
// nondeterministically drive the assertions.
function ttyWsHarness({ ttyOffset = -1, status = "running", token = "" } = {}) {
  const sockets = [];
  const writes = [];
  const timers = [];
  const intervals = [];
  let nextTimerId = 1;
  class FakeWebSocket {
    constructor(url) {
      this.url = url;
      this.readyState = 0; // CONNECTING
      this.binaryType = "";
      this.sent = [];
      sockets.push(this);
    }
    send(data) { this.sent.push(data); }
    close() {
      if (this.readyState === 3) return; // already CLOSED
      this.readyState = 3;
      if (this.onclose) this.onclose();
    }
  }
  FakeWebSocket.OPEN = 1;
  const session = makeSession("inst1", { ttyOffset });
  const terminalSessions = { inst1: session };
  const fireTimers = (ms) => {
    for (const t of timers.filter(t => t.ms === ms)) {
      const at = timers.indexOf(t);
      if (at >= 0) timers.splice(at, 1); // one-shot semantics
      t.fn();
    }
  };
  const fireIntervals = (ms) => {
    for (const t of intervals.filter(t => t.ms === ms)) {
      t.fn(); // repeating: stays armed, like the real setInterval
    }
  };
  const consoleWarns = [];
  const api = ttyWsFactory({
    state: { instances: [{ id: "inst1", kind: "pty", status }], activeInst: "inst1" },
    updateStatus: () => {},
    token,
    window: { WebSocket: FakeWebSocket },
    location: { protocol: "http:", host: "ws.test" },
    WebSocket: FakeWebSocket,
    terminalSessions,
    resetTTYOutputDecoder: () => {},
    applyTTYSize: () => {},
    sendResize: () => {},
    syncTerminalToAppliedSize: () => {},
    focusTerminalIfPossible: () => {},
    decodeTTYOutputChunk: (s, bytes) => new TextDecoder().decode(bytes),
    writeSanitizedTerminalOutput: (s, text) => { writes.push(text); },
    startSSE: () => { throw new Error("must not fall back to SSE while a WebSocket is available"); },
    setTimeout: (fn, ms) => { const t = { id: nextTimerId++, fn, ms }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const at = timers.findIndex(t => t.id === id); if (at >= 0) timers.splice(at, 1); },
    // Real interval tracking (issue #83): the watchdog's whole contract is
    // "fires on a tick, cleared by disconnectTTY/onclose, never stacked",
    // so the fake must record registrations and removals faithfully.
    setInterval: (fn, ms) => { const t = { id: nextTimerId++, fn, ms }; intervals.push(t); return t.id; },
    clearInterval: (id) => { const at = intervals.findIndex(t => t.id === id); if (at >= 0) intervals.splice(at, 1); },
    console: { warn: (...args) => { consoleWarns.push(args.join(" ")); }, error: () => {}, log: () => {} },
    // Issue #114 decision 2: deterministic jitter for the sliced backoff -
    // random()=0.5 lands the ±25% factor on exactly 1.0, so the first
    // reconnect arms at exactly TTY_RECONNECT_BASE_MS (1000), the second
    // at 2000, and so on up to the visibility cap.
    Math: { min: (...a) => Math.min(...a), pow: Math.pow, random: () => 0.5 },
  });
  const enc = new TextEncoder();
  return { api, session, sockets, writes, timers, intervals, consoleWarns, fireTimers, fireIntervals, enc, connect: () => api.connectTTY(session) };
}

test("issue #87: connectTTY sends `since` only for a known positive cursor", () => {
  for (const [label, offset, want] of [
    ["unknown cursor (-1)", -1, false],
    ["zero cursor (would mean oldest live byte)", 0, false],
    ["real cursor", 4096, true],
  ]) {
    const h = ttyWsHarness({ ttyOffset: offset });
    h.connect();
    const url = h.sockets[0].url;
    assert.ok(url.includes(`/api/instances/tty/ws?id=inst1`), `${label}: base URL`);
    assert.equal(url.includes("since="), want, `${label}: since presence`);
    if (want) assert.ok(url.includes("&since=4096"), `${label}: since value`);
  }
});

test("issue #87: binary frames move the cursor only after the sync latch (FIX-B)", () => {
  const h = ttyWsHarness();
  h.connect();
  const ws = h.sockets[0];
  ws.readyState = 1;
  ws.onopen();
  ws.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.session.ttyState, "READY");

  // A binary frame BEFORE the sync echo belongs to the handshake replay:
  // it renders, but must NOT touch the cursor. The sync frame that
  // follows on the same TCP stream publishes the authoritative end offset
  // of the entire replay in one step; counting replay bytes here would
  // leave a behind-by-one-chunk value if the socket died in the
  // replay→sync gap, duplicating that window on the next reconnect.
  ws.onmessage({ data: h.enc.encode("tail-bytes").buffer });
  assert.equal(h.session.ttyOffset, -1, "pre-sync replay frames leave the sentinel untouched");
  assert.deepEqual(h.writes, ["tail-bytes"], "the bytes still render");

  ws.onmessage({ data: '{"type":"sync","offset":4242}' });
  assert.equal(h.session.ttyOffset, 4242, "the sync echo is the authoritative cursor");
  assert.deepEqual(h.writes, ["tail-bytes"], "the sync frame must not be painted as text");

  // AFTER the latch every binary frame is live ring-buffer output (the
  // server closes the connection instead of writing diagnostics as
  // binary), so the wire length is exactly the ring-buffer advance.
  ws.onmessage({ data: h.enc.encode(" more").buffer });
  assert.equal(h.session.ttyOffset, 4247, "post-sync binary frames advance by byte count");

  // Junk offsets must not move a latched cursor.
  for (const junk of ['{"type":"sync"}', '{"type":"sync","offset":-5}', '{"type":"sync","offset":"12"}']) {
    ws.onmessage({ data: junk });
    assert.equal(h.session.ttyOffset, 4247, `${junk} must not move the cursor`);
  }

  // And the whitelist still rejects unknown control types.
  assert.equal(h.api.parseTTYControlMessage('{"type":"bogus"}'), null);
});

test("issue #94: the start sync lifts the latch at chunk 1, so a mid-replay drop resumes", () => {
  const h = ttyWsHarness({ ttyOffset: 13 });
  h.connect();
  const ws = h.sockets[0];
  assert.ok(ws.url.includes("&since=13"), "the reconnect carries the cursor");
  ws.readyState = 1;
  ws.onopen();
  ws.onmessage({ data: '{"type":"ready"}' });

  // A post-#94 server brackets a streaming replay with TWO sync frames: the
  // start sync ahead of chunk 1 (the replay's real, possibly clamped, start
  // offset — S and chunk 1 come from the same server-side read) and the
  // closing sync after the last chunk. The "start" field is only a marker
  // for consumers that must tell the two apart; the handler treats every
  // sync as an absolute offset to adopt.
  ws.onmessage({ data: '{"type":"sync","offset":13,"start":true}' });
  assert.equal(h.session.ttyOffset, 13, "the start sync adopts the replay's real start offset");

  // Replay chunks after the start sync are safe to count frame-by-frame:
  // the base is truthful (never the raw, maybe-clamped `since`), unlike the
  // pre-sync frames pinned by the FIX-B case above.
  ws.onmessage({ data: h.enc.encode("chunk-1-").buffer }); // 8 bytes
  ws.onmessage({ data: h.enc.encode("chunk-2").buffer }); // 7 bytes
  assert.equal(h.session.ttyOffset, 28, "replay frames advance the cursor once the start offset is known");
  assert.deepEqual(h.writes, ["chunk-1-", "chunk-2"], "the bytes still render in order");

  // Die MID-REPLAY — before the closing sync. The cursor already stands at
  // the rendered byte count, so the reconnect RESUMES from it instead of
  // re-pulling the whole replay from 13 (the pre-#94 death window, up to
  // ttyHandshakeReplayBudget under a degrading link).
  ws.close();
  // Issue #114 decision 2: the retry now rides the backoff - with the
  // harness Math stub the FIRST one lands at exactly base 1000ms.
  h.fireTimers(1000);
  assert.equal(h.sockets.length, 2, "the reconnect opened a new socket");
  assert.ok(h.sockets[1].url.includes("&since=28"),
    `a mid-replay drop must resume from the rendered cursor, got ${h.sockets[1].url}`);

  // The resume's own replay is bracketed the same way, and its closing sync
  // re-pins the absolute end — the same value the frames summed to.
  const ws2 = h.sockets[1];
  ws2.readyState = 1;
  ws2.onopen();
  ws2.onmessage({ data: '{"type":"ready"}' });
  ws2.onmessage({ data: '{"type":"sync","offset":28,"start":true}' });
  ws2.onmessage({ data: h.enc.encode("rest").buffer }); // 4 bytes
  assert.equal(h.session.ttyOffset, 32, "the resume advances from its own start offset");
  ws2.onmessage({ data: '{"type":"sync","offset":32}' });
  assert.equal(h.session.ttyOffset, 32, "the closing sync republishes the value the frames already summed to");
});

test("issue #87: the cursor survives the drop and the reconnect resumes from it", () => {
  const h = ttyWsHarness();
  h.connect();
  const ws = h.sockets[0];
  assert.ok(!ws.url.includes("since="), "first connect has no cursor yet");
  ws.readyState = 1;
  ws.onopen();
  ws.onmessage({ data: '{"type":"ready"}' });
  ws.onmessage({ data: '{"type":"sync","offset":9}' });
  ws.onmessage({ data: h.enc.encode("live").buffer });
  assert.equal(h.session.ttyOffset, 13);

  // Drop the socket — the screen keeps its contents, so the cursor must
  // survive for the queued reconnect to use (the crux of issue #87).
  ws.close();
  assert.equal(h.session.ttyOffset, 13, "onclose must preserve the cursor");
  assert.equal(h.session.ttySocket, null, "the dead socket is dropped");

  // Fire the queued backoff reconnect (first step = base 1000ms with the
  // harness Math stub): it carries the cursor as `since`.
  h.fireTimers(1000);
  assert.equal(h.sockets.length, 2, "the reconnect opened a new socket");
  assert.ok(h.sockets[1].url.includes("&since=13"),
    `reconnect must resume from the cursor, got ${h.sockets[1].url}`);

  // The new connection starts with its own fresh latch: replay bytes
  // arriving before ITS sync frame must not touch the cursor (FIX-B) —
  // counting them would leave the cursor short by one replay chunk if
  // this socket died in the replay→sync gap, duplicating that window on
  // the next reconnect.
  const ws2 = h.sockets[1];
  ws2.readyState = 1;
  ws2.onopen();
  ws2.onmessage({ data: '{"type":"ready"}' });
  ws2.onmessage({ data: h.enc.encode("bytes-since").buffer });
  assert.equal(h.session.ttyOffset, 13, "pre-sync replay bytes on the NEW socket must not move the cursor");
  ws2.onmessage({ data: '{"type":"sync","offset":24}' });
  assert.equal(h.session.ttyOffset, 24, "the new connection's sync republishes the cursor");
});

test("issue #87: both session factories and both screen-clear resets carry ttyOffset", () => {
  // The two session factories have drifted before (see kinds/pty.js's
  // comment) — pin both, plus both reset sites that must invalidate the
  // cursor when the screen is genuinely cleared. Both name the state
  // (issue #86) instead of scattering a bare -1 through the file.
  assert.ok(indexSource.includes("ttyOffset: CURSOR_UNKNOWN,"), "index.html factory initialises the cursor");
  assert.ok(ptySource.includes("ttyOffset: PTY_CURSOR_UNKNOWN,"), "pty.js factory initialises the cursor");
  assert.ok(indexSource.includes("session.ttyOffset = CURSOR_UNKNOWN;"), "index.html clears the cursor with the screen");
  assert.ok(ptySource.includes("s.ttyOffset = PTY_CURSOR_UNKNOWN;"), "pty.js clears the cursor with the screen");

  // refreshCurrentInstance wipes the screen before loadLog (FIX-A): both
  // cursors must go to the unknown sentinel AT the clear, before loadLog
  // runs. A loadLog that then fails would otherwise leave stale pre-refresh
  // cursors behind, and connectTTY would send since=<oldHead> painting only
  // [oldHead, head) onto the blank screen — worse than the pre-#87
  // full-tail replay this button got.
  const refreshBlock = sliceBlockQuoted(inlineScript(indexSource), "async function refreshCurrentInstance");
  assert.ok(refreshBlock.includes("session.ttyOffset = CURSOR_UNKNOWN;"), "refresh resets the WS cursor with the screen");
  assert.ok(refreshBlock.includes("session.logCursor = CURSOR_UNKNOWN;"), "refresh resets the SSE cursor with the screen");
  assert.ok(refreshBlock.indexOf("session.term.clear()") < refreshBlock.indexOf("session.ttyOffset = CURSOR_UNKNOWN;"),
    "the cursor reset sits at the screen clear, not before it");
  assert.ok(refreshBlock.indexOf("session.ttyOffset = CURSOR_UNKNOWN;") < refreshBlock.indexOf("await loadLog(session)"),
    "the cursors are invalidated before loadLog can half-succeed");

  // And behaviourally: the pty factory and the clearing activation both
  // hand the session a fresh unknown cursor.
  assert.equal(ptySessionHarness("running").session.ttyOffset, -1, "pty factory");
  assert.equal(activateWith("running").session.ttyOffset, -1, "clearing activate()");
});

test("issue #87: a successful loadLog pins ttyOffset to logCursor", async () => {
  // One ring-buffer end offset, two consumers: refreshCurrentInstance
  // clears the screen, replays via loadLog and reconnects the WS — if
  // ttyOffset did not follow logCursor there, the reconnect would replay
  // painted bytes back onto the freshly painted screen (review MAJOR-4).
  const ok = loadLogHarness("running", { offset: "4096" });
  await ok.api.loadLog(ok.session);
  assert.equal(ok.session.logCursor, 4096);
  assert.equal(ok.session.ttyOffset, 4096, "the WS cursor equals the new screen end");

  // A failed loadLog must not fabricate a cursor for bytes nobody saw.
  const failed = loadLogHarness("running", { fail: true });
  failed.session.ttyOffset = -1;
  await failed.api.loadLog(failed.session);
  assert.equal(failed.session.ttyOffset, -1, "failed replay leaves the cursor unknown");

  // A stripped X-Log-Offset moves BOTH cursors to the follow-live-end
  // state (issue #86): the tail is on the screen now, so the next transport
  // must not replay anything — but a stale positive cursor would be worse
  // still, claiming an offset this repaint never established.
  const stripped = loadLogHarness("running", { offset: null });
  stripped.session.logCursor = 1234;
  stripped.session.ttyOffset = 1234;
  await stripped.api.loadLog(stripped.session);
  assert.equal(stripped.session.ttyOffset, -2, "missing header means follow the live end");
  assert.equal(stripped.session.logCursor, -2, "and both cursors say the same thing");
});

// startSSE is sliced separately: while the transport is SSE, logCursor
// advances and ttyOffset would stay frozen — a later WS reconnect would
// then replay bytes the SSE path already painted. Both cursors track the
// same ring-buffer end offset, so the SSE handler must move them together
// (review MAJOR-5).
const sseCursorFactory = new Function("deps", `
  // startSSE's sentinel branch (issue #86) names this constant.
  ${sliceStatement(inlineScript(indexSource), "const CURSOR_FOLLOW_LIVE_END")}
  const {
    state, updateStatus, token, EventSource, writeSanitizedTerminalOutput, setTimeout,
  } = deps;
  ${sliceBlockQuoted(inlineScript(indexSource), "function startSSE")}
  return { startSSE };
`);

test("issue #87: the SSE fallback advances ttyOffset together with logCursor", () => {
  const opened = [];
  class FakeEventSource {
    constructor(url) { this.url = url; this.listeners = {}; opened.push(this); }
    addEventListener(name, cb) { this.listeners[name] = cb; }
    close() { this.closed = true; }
    emit(data) { (this.listeners.log || this.onmessage)({ data }); }
  }
  const writes = [];
  const api = sseCursorFactory({
    state: { instances: [], activeInst: "inst1" },
    updateStatus: () => {},
    token: "",
    EventSource: FakeEventSource,
    // Mirrors the REAL writeSanitizedTerminalOutput contract: sanitizes,
    // writes nothing when the result is empty, and RETURNS the character
    // count (.length, not bytes) the caller uses as a > 0 gate on whether
    // the screen holds anything (issue #86).
    writeSanitizedTerminalOutput: (s, text) => {
      if (!text) return 0;
      writes.push(text);
      return text.length;
    },
    setTimeout: () => 0,
  });
  const session = makeSession("inst1", { logCursor: 100, ttyOffset: -1 });
  api.startSSE(session);
  assert.ok(opened[0].url.includes("&since=100"), "SSE resumes from logCursor");

  opened[0].emit(JSON.stringify({ chunk: "a-chunk", next: 123 }));
  assert.equal(session.logCursor, 123);
  assert.equal(session.ttyOffset, 123, "the WS cursor must not lag the SSE cursor");

  // Junk next values move neither cursor.
  opened[0].emit(JSON.stringify({ chunk: "junk", next: -5 }));
  assert.equal(session.logCursor, 123);
  assert.equal(session.ttyOffset, 123);
});

// --- issue #87 review round 2: whose cursor is it, and where does it live --
// Four hardening follow-ups on the same byte cursor, each pinned here:
// (1) ws.onmessage mutates the session-wide cursor, so it must run only for
// the socket that currently owns the session; (2) the two sibling cursors are
// one offset space, so the SSE URL must ask from whichever is ahead; (3) the
// exported screen-clear helper is a cursor-invalidation site, not just a
// screen clear; (4) loadLog pins a cursor only for bytes a screen holds.

test("issue #87 review: a queued frame from a replaced socket never moves the live cursor", () => {
  const h = ttyWsHarness();
  h.connect();
  const stale = h.sockets[0];
  stale.readyState = 1;
  stale.onopen();
  stale.onmessage({ data: '{"type":"ready"}' });
  stale.onmessage({ data: '{"type":"sync","offset":100}' });
  stale.onmessage({ data: h.enc.encode("live").buffer });
  assert.equal(h.session.ttyOffset, 104, "the live socket advances the cursor normally");

  // Drop and reconnect exactly the way the shipped onclose does: the old
  // socket releases the session and the queued backoff retry opens a new one.
  stale.close();
  h.fireTimers(1000);
  assert.equal(h.sockets.length, 2, "the reconnect opened a new socket");
  const live = h.sockets[1];
  assert.equal(h.session.ttySocket, live, "the new socket owns the session now");

  // A frame dispatched off the replaced socket must not move the cursor of
  // the transport that is actually in flight. Today it cannot arrive at all
  // — disconnectTTY nulls onmessage before it closes, the connect-timeout
  // only fires while the socket is not OPEN, and the handshake-timeout
  // requires that no ready frame arrived — so this guard pins the invariant
  // itself rather than an ordering accident.
  const paintedBefore = h.writes.length;
  stale.onmessage({ data: h.enc.encode("QUEUED-STALE").buffer });
  stale.onmessage({ data: '{"type":"sync","offset":999999}' });
  stale.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.session.ttyOffset, 104, "a stale frame must not move the live cursor");
  assert.equal(h.writes.length, paintedBefore, "a stale frame must not paint onto the screen");
  assert.equal(h.session.ttyState, "CONNECTING", "a stale ready must not claim the transport is READY");

  // The live socket is untouched by the guard: session.ttySocket is assigned
  // synchronously at the end of connectTTY, before any frame can dispatch.
  live.readyState = 1;
  live.onopen();
  live.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.session.ttyState, "READY", "the live socket still reaches READY");
  live.onmessage({ data: '{"type":"sync","offset":200}' });
  live.onmessage({ data: h.enc.encode("ok").buffer });
  assert.equal(h.session.ttyOffset, 202, "the live socket still advances the cursor");

  // Source contract: the guard sits at the TOP of the handler, before any
  // frame is parsed, and the deferred callbacks keep their own identity
  // checks — they fire later, so the identity can change under them.
  const block = sliceBlockQuoted(inlineScript(indexSource), "ws.onmessage = (ev) => {");
  const guardAt = block.indexOf("if (session.ttySocket !== ws) return;");
  assert.ok(guardAt >= 0, "the stale-socket guard is in the shipped handler");
  assert.ok(guardAt < block.indexOf("parseTTYControlMessage(ev.data)"),
    "it returns before anything is parsed or painted");
  assert.ok(block.includes("ws === session.ttySocket && ws.readyState === WebSocket.OPEN"),
    "the isFirstData deferred resize keeps its own socket-identity check");
});

// Harness for the SSE `since` choice: the URL is built once, at open, out of
// the pair of sibling cursors carried on the session. A key the caller omits
// stays ABSENT on the session, so the ?? degradation to the -1 sentinel is
// observable rather than hidden by a destructuring default.
function sseCursorHarness(cursors = {}) {
  const opened = [];
  class FakeEventSource {
    constructor(url) { this.url = url; this.listeners = {}; opened.push(this); }
    addEventListener(name, cb) { this.listeners[name] = cb; }
    close() { this.closed = true; }
    emit(data) { (this.listeners.log || this.onmessage)({ data }); }
  }
  const writes = [];
  const api = sseCursorFactory({
    state: { instances: [], activeInst: "inst1" },
    updateStatus: () => {},
    token: "",
    EventSource: FakeEventSource,
    writeSanitizedTerminalOutput: (s, text) => writes.push(text),
    setTimeout: () => 0,
  });
  const session = makeSession("inst1");
  for (const key of ["logCursor", "ttyOffset"]) {
    if (key in cursors) session[key] = cursors[key];
  }
  api.startSSE(session);
  return { api, session, opened, writes };
}

test("issue #87 review: startSSE resumes from the cursor that is actually ahead", () => {
  // logCursor and ttyOffset are siblings over ONE ring-buffer offset space,
  // and ttyOffset is the superset: ensureTerminalLiveTransport promotes with
  // connectTTY alone — no loadLog — so on that path logCursor stays -1 while
  // ttyOffset advances. Asking from logCursor alone would omit `since` and
  // the server would replay its whole tail on top of what the WS painted.
  for (const [label, cursors, want] of [
    ["WS ahead, SSE cursor unknown", { logCursor: -1, ttyOffset: 4096 }, 4096],
    ["WS ahead of a lagging SSE cursor", { logCursor: 10, ttyOffset: 4096 }, 4096],
    ["SSE ahead of the WS cursor", { logCursor: 2048, ttyOffset: 512 }, 2048],
    ["the two agree", { logCursor: 77, ttyOffset: 77 }, 77],
  ]) {
    const h = sseCursorHarness(cursors);
    assert.ok(h.opened[0].url.includes(`&since=${want}`),
      `${label}: expected since=${want}, got ${h.opened[0].url}`);
  }

  // The #81 rule survives the max(): no real positive cursor on EITHER
  // sibling means no since at all — since=0 asks for the OLDEST live byte.
  for (const [label, cursors] of [
    ["both unknown", { logCursor: -1, ttyOffset: -1 }],
    ["zero is not a cursor", { logCursor: 0, ttyOffset: 0 }],
    ["unknown + zero", { logCursor: -1, ttyOffset: 0 }],
    ["zero + unknown", { logCursor: 0, ttyOffset: -1 }],
  ]) {
    const h = sseCursorHarness(cursors);
    assert.ok(!h.opened[0].url.includes("since="),
      `${label}: must omit since, got ${h.opened[0].url}`);
  }

  // A sibling that is ABSENT must not poison the max: each one degrades to
  // the -1 sentinel, so the sibling that IS known still wins. These are the
  // one-sided landmines — read raw they make the max NaN, the > 0 guard
  // drops it, and the server replays its whole tail over a screen that
  // already holds the bytes, which is the duplicate paint issue #87 was
  // filed for. Unreachable while both session factories initialise both
  // cursors, so this pins the rule rather than a live path.
  const neverSet = sseCursorHarness({ ttyOffset: 4096 });
  assert.ok(!("logCursor" in neverSet.session), "the harness really left the sibling absent");
  assert.ok(neverSet.opened[0].url.includes("&since=4096"),
    `an absent logCursor must not discard the known ttyOffset, got ${neverSet.opened[0].url}`);
  const explicitUndefined = sseCursorHarness({ logCursor: undefined, ttyOffset: 4096 });
  assert.ok(explicitUndefined.opened[0].url.includes("&since=4096"),
    "an undefined sibling degrades to -1 exactly like an absent one");
  const mirrorAbsent = sseCursorHarness({ logCursor: 5000 });
  assert.ok(!("ttyOffset" in mirrorAbsent.session), "the harness really left the other sibling absent");
  assert.ok(mirrorAbsent.opened[0].url.includes("&since=5000"),
    `the mirror case: an absent ttyOffset must not discard the known logCursor, got ${mirrorAbsent.opened[0].url}`);

  // Every painted chunk still moves BOTH siblings, under one acceptance rule.
  const live = sseCursorHarness({ logCursor: -1, ttyOffset: 4096 });
  live.opened[0].emit(JSON.stringify({ chunk: "a-chunk", next: 4200 }));
  assert.deepEqual(live.writes, ["a-chunk"], "the chunk is painted");
  assert.equal(live.session.logCursor, 4200);
  assert.equal(live.session.ttyOffset, 4200, "the WS cursor must not lag the SSE cursor");

  // Junk next values move neither cursor.
  for (const junk of [{ next: -5 }, { next: "42" }, { next: null }, {}]) {
    live.opened[0].emit(JSON.stringify({ chunk: "junk", ...junk }));
    assert.equal(live.session.logCursor, 4200, `${JSON.stringify(junk)} must not move logCursor`);
    assert.equal(live.session.ttyOffset, 4200, `${JSON.stringify(junk)} must not move ttyOffset`);
  }
});

test("issue #86 follow: startSSE asks for the sentinel when EITHER sibling holds the live end", () => {
  // startSSE's sentinel fallback reads BOTH siblings, so the shipped
  // comment's "outranks -2 on either side" is true of the code and not
  // just of the prose. Today every site assigns logCursor and ttyOffset
  // as a pair, so the split state below is unreachable and this pins the
  // rule rather than a live path — but if any future site ever assigned
  // ttyOffset = CURSOR_FOLLOW_LIVE_END (-2) alone, the old logCursor-only
  // check would silently omit `since`, the server would answer with its
  // whole tail, and the screen that already holds it would show it twice.
  const split = sseCursorHarness({ logCursor: -1, ttyOffset: -2 });
  assert.ok(split.opened[0].url.includes("&since=-2"),
    `ttyOffset alone must still put the sentinel on the wire, got ${split.opened[0].url}`);

  // The mirror split still asks for the sentinel (the side the branch
  // always read), and the OR must not make -2 unconditional: with neither
  // sibling holding it, `since` stays omitted and the server's tail
  // default applies (issue #81 — since=0 would ask for the oldest byte).
  const mirror = sseCursorHarness({ logCursor: -2, ttyOffset: -1 });
  assert.ok(mirror.opened[0].url.includes("&since=-2"),
    `logCursor alone still asks for the sentinel, got ${mirror.opened[0].url}`);
  const unknown = sseCursorHarness({ logCursor: -1, ttyOffset: -1 });
  assert.ok(!unknown.opened[0].url.includes("since="),
    `two unknowns still omit since, got ${unknown.opened[0].url}`);

  // A real cursor on either sibling still outranks -2 on the other: the
  // positive guard runs first, untouched.
  const ahead = sseCursorHarness({ logCursor: -2, ttyOffset: 4096 });
  assert.ok(ahead.opened[0].url.includes("&since=4096") && !ahead.opened[0].url.includes("=-2"),
    `a real sibling cursor outranks -2, got ${ahead.opened[0].url}`);
});

// resetTerminalForSwitch is exported on window for other kinds to call, so
// the cursor invalidation has to live INSIDE it: a kind that wiped the
// screen through the helper while keeping a stale ttyOffset would make the
// next connectTTY send since=<oldHead> and paint only [oldHead, head) onto a
// blank terminal (issue #87).
const resetSwitchFactory = new Function(`
  ${sliceStatement(inlineScript(indexSource), "const CURSOR_UNKNOWN")}
  ${sliceBlockQuoted(inlineScript(indexSource), "function resetTerminalForSwitch")}
  return { resetTerminalForSwitch };
`);

test("issue #87 review: resetTerminalForSwitch invalidates BOTH cursors itself", () => {
  const api = resetSwitchFactory();

  const screen = { resets: 0, clears: 0, writes: [] };
  const session = makeSession("inst1", {
    logCursor: 4096,
    ttyOffset: 4096,
    term: {
      reset: () => { screen.resets++; },
      clear: () => { screen.clears++; },
      write: text => screen.writes.push(text),
    },
  });
  api.resetTerminalForSwitch(session);
  assert.equal(screen.resets, 1, "the screen is reset");
  assert.equal(screen.clears, 1, "the screen is cleared");
  assert.deepEqual(screen.writes, ["\x1b[2J\x1b[3J\x1b[H"], "and the clears are written");
  assert.equal(session.ttyOffset, -1, "the WS cursor goes to the unknown sentinel with the screen");
  assert.equal(session.logCursor, -1, "and so does the SSE cursor");

  // Screen-content driven: with no terminal nothing was wiped, so nothing is
  // invalidated — resetting here would claim a clear that never happened.
  const blind = makeSession("inst2", { term: null, logCursor: 1234, ttyOffset: 5678 });
  api.resetTerminalForSwitch(blind);
  assert.equal(blind.ttyOffset, 5678, "no term, no wipe, no invalidation");
  assert.equal(blind.logCursor, 1234, "same for the SSE cursor");
  assert.doesNotThrow(() => api.resetTerminalForSwitch(null), "a missing session is a no-op");
  assert.doesNotThrow(() => api.resetTerminalForSwitch(undefined), "same for undefined");

  // The exported entry point is this same function, and both call sites keep
  // their own resets as defensive depth — the pty harness stubs the helper
  // out, so that pair is what keeps the renderer's cursor honest.
  assert.ok(indexSource.includes("window.resetTerminalForSwitch = resetTerminalForSwitch;"),
    "still exported on window for other kinds");
  assert.ok(ptySource.includes("s.ttyOffset = PTY_CURSOR_UNKNOWN;") && ptySource.includes("s.logCursor = PTY_CURSOR_UNKNOWN;"),
    "kinds/pty.js keeps its matching defensive pair (issue #86 named the sentinel)");
  assert.equal(activateWith("running").session.ttyOffset, -1,
    "pty activate() resets the cursor even with the helper stubbed out");
});

test("issue #87 review: loadLog pins its cursors only where the bytes actually land", async () => {
  // The cursors mean "rendered on THIS screen". A session without a terminal
  // paints nothing, so loadLog must leave both siblings exactly as it found
  // them — pinning a cursor for bytes no screen holds is the same bug class
  // as the stale cursor of issue #87, just pointing the other way.
  const blind = loadLogHarness("running", { offset: "4096" });
  blind.session.term = null;
  blind.session.logCursor = 1234;
  blind.session.ttyOffset = 1234;
  await blind.api.loadLog(blind.session);
  assert.deepEqual(blind.writes, [], "nothing was painted");
  assert.equal(blind.session.ttyOffset, 1234, "no term: the WS cursor is untouched");
  assert.equal(blind.session.logCursor, 1234, "no term: the SSE cursor is untouched");

  // Same from the sentinel: a blind load must not manufacture a cursor even
  // when the server sent a perfectly good X-Log-Offset header.
  const sentinel = loadLogHarness("running", { offset: "4096" });
  sentinel.session.term = null;
  sentinel.session.logCursor = -1;
  sentinel.session.ttyOffset = -1;
  await sentinel.api.loadLog(sentinel.session);
  assert.equal(sentinel.session.ttyOffset, -1, "no term: the sentinel stays the sentinel");
  assert.equal(sentinel.session.logCursor, -1);

  // With a terminal the pin still happens, and both siblings land on the
  // screen end the header published.
  const painted = loadLogHarness("running", { offset: "4096" });
  painted.session.logCursor = 10;
  painted.session.ttyOffset = 10;
  await painted.api.loadLog(painted.session);
  assert.ok(painted.writes.includes("log bytes"), "the bytes landed on the screen");
  assert.equal(painted.session.logCursor, 4096);
  assert.equal(painted.session.ttyOffset, 4096, "the WS cursor follows the paint");

  // A stripped X-Log-Offset, on a screen the paint just filled, moves BOTH
  // siblings to the follow-live-end sentinel (issue #86): never 0 (the
  // oldest live byte, #81), and no longer the stale 4321 — that number
  // describes a screen this repaint has already overwritten, and the
  // sentinel is the state #86 gave exactly this case.
  const stripped = loadLogHarness("running", { offset: null });
  stripped.session.logCursor = 4321;
  stripped.session.ttyOffset = 4321;
  await stripped.api.loadLog(stripped.session);
  assert.ok(stripped.writes.includes("log bytes"), "the log is still painted");
  assert.equal(stripped.session.ttyOffset, -2, "painted-but-unoffset: follow the live end");
  assert.equal(stripped.session.logCursor, -2, "and both siblings say the same thing");

  // Source contract: the pin lives inside the if (session.term) scope and
  // after the paint, not above it.
  const block = sliceBlock(inlineScript(indexSource), "async function loadLog");
  const termAt = block.indexOf("if (session.term)");
  const paintAt = block.indexOf("writeSanitizedTerminalOutput(session, text);");
  const pinAt = block.indexOf("session.ttyOffset = next;");
  assert.ok(termAt >= 0 && paintAt >= 0 && pinAt >= 0, "the three anchors are still in loadLog");
  assert.ok(termAt < paintAt && paintAt < pinAt, "the pin follows the paint, inside the term scope");
  assert.ok(block.indexOf("if (Number.isFinite(next) && next >= 0) {") > termAt,
    "the valid-header-only rule moved with the pin");
});
// --- liveness heartbeat (issue #83) -----------------------------------------

// Bring a ttyWsHarness connection to READY and return its socket.
function toReady(h) {
  h.connect();
  const ws = h.sockets[0];
  ws.readyState = 1;
  ws.onopen();
  ws.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.session.ttyState, "READY");
  return ws;
}

test("issue #83: heartbeat traffic decides liveness; ping/pong refresh it and never paint", () => {
  const h = ttyWsHarness({ ttyOffset: 42 });
  const ws = toReady(h);

  // Reaching READY arms exactly one watchdog, and it is the shipped
  // interval, not a stub.
  assert.equal(h.intervals.length, 1, "READY arms one liveness interval");
  assert.equal(h.session.ttyLivenessTimer, h.intervals[0].id);

  // A fresh connection is live, and a tick on it sends the client probe
  // (the client->server half of the round trip that a server-only ping
  // cannot provide).
  assert.equal(h.api.hasLiveTTYConnection("inst1"), true);
  h.fireIntervals(h.api.TTY_LIVENESS_CHECK_MS);
  assert.deepEqual(ws.sent, ['{"type":"ping"}'], "a live tick sends the probe");

  // ping/pong control frames refresh lastDataAt and are NEVER painted.
  // If parseTTYControlMessage failed to whitelist them these would fall
  // through to writeSanitizedTerminalOutput and paint JSON into the shell.
  const stale = Date.now() - h.api.TTY_LIVENESS_STALE_MS - 1000;
  h.session.lastDataAt = stale;
  assert.equal(h.api.hasLiveTTYConnection("inst1"), false, "stale stamp reads dead even while OPEN");
  assert.equal(h.api.isTTYHeartbeatStale(h.session), true);

  ws.onmessage({ data: '{"type":"ping"}' });
  assert.ok(h.session.lastDataAt > stale, "a server ping refreshes lastDataAt");
  assert.equal(h.writes.length, 0, "the ping frame must not be painted");
  assert.equal(h.api.hasLiveTTYConnection("inst1"), true, "the ping revived the connection");

  h.session.lastDataAt = stale;
  ws.onmessage({ data: '{"type":"pong"}' });
  assert.ok(h.session.lastDataAt > stale, "a pong refreshes lastDataAt");
  assert.equal(h.writes.length, 0, "the pong frame must not be painted");

  // A binary output frame also refreshes the stamp (the refresh is every
  // inbound frame, not only heartbeats) and still paints.
  h.session.lastDataAt = stale;
  ws.onmessage({ data: h.enc.encode("real output").buffer });
  assert.ok(h.session.lastDataAt > stale, "binary output refreshes lastDataAt");
  assert.deepEqual(h.writes, ["real output"], "binary output paints");
});

test("issue #83: a stale-but-OPEN socket is reaped and reconnects from the cursor", () => {
  const h = ttyWsHarness({ ttyOffset: 42 });
  const ws = toReady(h);

  // The socket is nominally OPEN but has heard nothing past the threshold:
  // the half-open case that used to read live forever.
  h.session.lastDataAt = Date.now() - h.api.TTY_LIVENESS_STALE_MS - 1000;
  assert.equal(h.api.hasLiveTTYConnection("inst1"), false);

  // The watchdog tick notices, tears the dead socket down, and schedules
  // the reconnect (it mirrors onclose because disconnectTTY detaches the
  // handler before closing).
  h.fireIntervals(h.api.TTY_LIVENESS_CHECK_MS);
  assert.equal(ws.readyState, 3, "the stale socket is closed");
  assert.equal(h.session.ttySocket, null, "the dead socket reference is dropped");
  assert.notEqual(h.session.ttyReconnectTimer, null, "a reconnect is scheduled");
  assert.equal(h.intervals.length, 0, "disconnectTTY (called by the reap) cleared the interval");

  // Firing the reconnect reopens from the surviving byte cursor (issue #87),
  // not the full tail, and arms exactly one fresh watchdog (no stacking).
  // The reconnect timer is the only 1000ms one-shot outstanding (issue
  // #114 backoff first step): the
  // connect/handshake timeouts were already cleared at open/ready.
  h.fireTimers(1000);
  assert.equal(h.sockets.length, 2, "reconnect opened a new socket");
  assert.ok(h.sockets[1].url.includes("&since=42"), "reconnect resumes from the cursor");
  const ws2 = h.sockets[1];
  ws2.readyState = 1;
  ws2.onopen();
  ws2.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.intervals.length, 1, "exactly one watchdog after reconnect");
});

test("issue #83 review FIX-K: the poll's stale arm queues reconnectStaleTTY, never the DISCONNECTING wait-loop", () => {
  const h = ttyWsHarness({ ttyOffset: 42 });
  // The reconnect delay is now exponential backoff (issue #114 decision 2);
  // the reap tests guard it transitively through fireTimers(1000) (the
  // first step), this pins the base + caps + reset anchor directly.
  assert.equal(h.api.TTY_RECONNECT_BASE_MS, 1000);
  assert.equal(h.api.TTY_RECONNECT_CAP_MS, 8000);
  assert.equal(h.api.TTY_RECONNECT_CAP_MS_HIDDEN, 30000);
  assert.equal(h.api.TTY_BACKOFF_RESET_ALIVE_MS, 60000);
  toReady(h);
  h.session.lastDataAt = Date.now() - h.api.TTY_LIVENESS_STALE_MS - 1000;

  // Precondition: the staleness fix says "dead" and the in-flight guard
  // has released the half-open socket, so the poll's stale arm is reached.
  assert.equal(h.api.hasLiveTTYConnection("inst1"), false);
  assert.equal(h.api.hasTerminalTransportInFlight(h.session), false);

  // The 2s poll is the PRIMARY healer for the active session. Its arm
  // must delegate to reconnectStaleTTY, never call connectTTY directly:
  // the dead socket still exists here, so connectTTY's leading
  // disconnectTTY would leave 'DISCONNECTING' and the connect would burn
  // ~1.05s in the 100ms state wait-loop behind a misleading warn.
  const live = h.api.ensureTerminalLiveTransport(h.session);
  assert.equal(live, false, "a queued reconnect is NOT a live transport - ensure... must not lie");
  assert.equal(h.sockets.length, 1, "the arm queues the reconnect; it opens nothing inline");
  assert.equal(h.session.ttyState, "IDLE", "the helper forced IDLE past disconnectTTY's DISCONNECTING");
  assert.equal(h.session.ttySocket, null, "the dead socket was torn down");
  assert.equal(h.intervals.filter(t => t.ms === 100).length, 0,
    "connectTTY's ttyStateCheckInterval wait-loop must never arm");
  assert.ok(!h.consoleWarns.some(w => w.includes("invalid state transition")),
    `no wait-loop warn expected, got: ${JSON.stringify(h.consoleWarns)}`);
  assert.notEqual(h.session.ttyReconnectTimer, null, "the reconnect is scheduled");

  // And the queued reconnect lands on the pinned delay and resumes from
  // the surviving cursor - the helper's whole point.
  h.fireTimers(h.api.TTY_RECONNECT_BASE_MS);
  assert.equal(h.sockets.length, 2, "the delayed reconnect opened exactly one socket");
  assert.ok(h.sockets[1].url.includes("&since=42"), "resumes from the cursor");
});

test("issue #83 FIX-T: no-socket reconnect is immediate, socket-teardown reconnect is backed off", () => {
  // The connection-overlay recovery case: refresh() succeeded, the overlay
  // is being hidden, and the session has NO socket. There is nothing to
  // tear down and nothing to flap against, so the helper must connect NOW
  // - a quiet refactor that routes this through the backoff would make the
  // user stare at "reconnecting..." for 5 extra seconds.
  const h = ttyWsHarness();
  assert.equal(h.session.ttySocket, null);
  h.api.reconnectRunningTerminalSessions();
  assert.equal(h.sockets.length, 1, "no-socket session opens its socket immediately");
  assert.equal(h.timers.filter(t => t.ms === h.api.TTY_RECONNECT_BASE_MS).length, 0,
    "no backoff armed when there was no socket to tear down");
  assert.equal(h.session.ttyReconnectTimer, null, "the connect was inline, not queued");

  // The half-open case through the SAME entry point: staleness implies a
  // socket, so this keeps the delayed teardown shape - close it, force
  // IDLE, arm the pinned delay, open nothing inline.
  const h2 = ttyWsHarness({ ttyOffset: 42 });
  toReady(h2);
  h2.session.lastDataAt = Date.now() - h2.api.TTY_LIVENESS_STALE_MS - 1000;
  h2.api.reconnectRunningTerminalSessions();
  assert.equal(h2.sockets.length, 1, "nothing opens inline on the teardown path");
  assert.equal(h2.session.ttySocket, null, "the stale socket was torn down");
  assert.equal(h2.timers.filter(t => t.ms === 1000).length, 1, "the first backoff step is armed");
  assert.notEqual(h2.session.ttyReconnectTimer, null, "the retry is queued");
  h2.fireTimers(1000);
  assert.equal(h2.sockets.length, 2, "and the queued retry reconnects from the cursor");
  assert.ok(h2.sockets[1].url.includes("&since=42"), "cursor preserved across the backed-off reconnect");

  // FIX-U: a session with a socket that is NOT heartbeat-stale - here
  // mid-CONNECTING - must keep the pre-#83 DIRECT connectTTY: the helper
  // would add 5s of backoff it never needed. connectTTY's no-socket guard
  // (FIX-V) means the direct path no longer spins the DISCONNECTING wait
  // loop either: the replacement socket opens inline.
  const h3 = ttyWsHarness();
  h3.connect(); // CONNECTING socket, not live
  assert.equal(h3.api.hasLiveTTYConnection("inst1"), false);
  assert.equal(h3.api.isTTYHeartbeatStale(h3.session), false, "CONNECTING is never stale");
  h3.api.reconnectRunningTerminalSessions();
  assert.equal(h3.sockets.length, 2, "mid-CONNECTING session reconnected directly, inline");
  assert.equal(h3.timers.filter(t => t.ms === 1000).length, 0, "no backoff for a non-stale socket");
  assert.equal(h3.intervals.filter(t => t.ms === 100).length, 0, "FIX-V guard: connectTTY's wait-loop must not arm");

  // FIX-X: the state that would re-introduce the wait loop if the
  // no-socket branch were ever rewritten - 'DISCONNECTING' with NO
  // socket. Driven straight into the helper: it must STILL connect
  // inline, with zero 100ms wait-loop intervals and zero backoff timers.
  const h4 = ttyWsHarness({ ttyOffset: 7 });
  h4.session.ttyState = "DISCONNECTING";
  assert.equal(h4.session.ttySocket, null);
  h4.api.reconnectStaleTTY(h4.session);
  assert.equal(h4.sockets.length, 1, "DISCONNECTING-with-no-socket still connects inline");
  assert.equal(h4.intervals.filter(t => t.ms === 100).length, 0, "the wait-loop must never arm here");
  assert.equal(h4.timers.filter(t => t.ms === 1000).length, 0, "nothing to tear down, nothing to back off");
  assert.ok(h4.sockets[0].url.includes("&since=7"), "cursor still rides the immediate connect");

  // FIX-W: an ARMED retry survives the overlay pass. During the backoff
  // window the session has no socket; taking any reconnect path here
  // would run disconnectTTY, which CANCELS the armed timer, and connect
  // inline - voiding the documented flap-avoidance. The retry is already
  // coming; the pass must leave it alone.
  const h5 = ttyWsHarness();
  toReady(h5);
  h5.session.lastDataAt = Date.now() - h5.api.TTY_LIVENESS_STALE_MS - 1000;
  h5.fireIntervals(h5.api.TTY_LIVENESS_CHECK_MS); // watchdog reaps, arms retry
  const armedRetry = h5.session.ttyReconnectTimer;
  assert.notEqual(armedRetry, null, "the watchdog armed the retry");
  assert.equal(h5.sockets.length, 1);
  h5.api.reconnectRunningTerminalSessions(); // overlay pass inside the backoff window
  assert.equal(h5.session.ttyReconnectTimer, armedRetry, "the armed retry survives the overlay pass");
  assert.equal(h5.sockets.length, 1, "no inline connect during the backoff window");
});

test("issue #83 review P4: re-delivering ready on the same socket re-arms exactly one watchdog", () => {
  // The stacking contract of the ready handler: clear-then-set. A single
  // ready per socket can never distinguish it (nothing to clear), so drive
  // ready TWICE on the same socket - the second pass must clear the first
  // interval and arm a replacement, never stack a second watchdog on the
  // session.
  const h = ttyWsHarness({ ttyOffset: 42 });
  const ws = toReady(h);
  assert.equal(h.intervals.length, 1, "first ready arms one watchdog");
  const firstHandle = h.session.ttyLivenessTimer;
  ws.onmessage({ data: '{"type":"ready"}' }); // duplicate ready, same socket
  assert.equal(h.intervals.length, 1, "second ready re-arms, never stacks");
  assert.notEqual(h.session.ttyLivenessTimer, firstHandle, "the interval was replaced, not shared");
});

test("issue #83 review P5: activate() over a stale READY socket reconnects inline, never through the wait-loop", async () => {
  // The regression test for the round-1 MAJOR, on the EXACT wiring that
  // carried it: pty.js activate() -> loadLog().finally(connectTTY) with
  // the stale socket STILL attached. ptyHarness normally stubs connectTTY,
  // so this drives the REAL pty.js renderer against the REAL sliced
  // connectTTY/disconnectTTY: FIX-V's guard must turn the attach-into-
  // connectTTY case into an inline reconnect - zero 100ms wait-loop
  // intervals and no misleading 'invalid state transition' warn.
  const h = ttyWsHarness({ ttyOffset: 42 });
  const ws = toReady(h);
  ws.closed = false;
  h.session.lastDataAt = Date.now() - h.api.TTY_LIVENESS_STALE_MS - 1000;
  assert.equal(h.api.hasLiveTTYConnection("inst1"), false, "stale: not live");
  assert.equal(h.api.hasTerminalTransportInFlight(h.session, { ignoreQueuedRetry: true }), false,
    "#83 released this case into the bring-up path");
  h.session.container = { style: { display: "none" } };
  let releaseLoad;
  const win = {
    state: { instances: [{ id: "inst1", kind: "pty", status: "running" }], activeInst: "inst1" },
    registerRenderer(kind, renderer) {
      this.KindRenderers = this.KindRenderers || {};
      this.KindRenderers[kind] = renderer;
    },
    hasLiveTTYConnection: id => h.api.hasLiveTTYConnection(id),
    hasTerminalTransportInFlight: (s, o) => h.api.hasTerminalTransportInFlight(s, o),
    resetTerminalForSwitch: () => {},
    disconnectTTY: s => h.api.disconnectTTY(s),
    loadLog: s => new Promise(resolve => { releaseLoad = () => resolve(); }),
    connectTTY: s => h.api.connectTTY(s),
    focusTerminalIfPossible: () => {},
    updateStatus: () => {},
  };
  new Function("window", "document", "WebSocket", "ResizeObserver", ptySource)(
    win, { getElementById: () => null }, { OPEN: 1 }, class { observe() {} disconnect() {} });
  win.__ptyRenderer._sessions.set("inst1", h.session);
  win.__ptyRenderer.activate(h.session, null);
  assert.equal(h.sockets.length, 1, "nothing opens before loadLog settles");
  releaseLoad();
  await new Promise(resolve => process.nextTick(resolve)); // flush the finally chain
  assert.equal(h.sockets.length, 2, "activate reconnected inline once loadLog settled");
  assert.equal(h.sockets[0], ws, "the stale socket was the one replaced");
  assert.equal(h.intervals.filter(t => t.ms === 100).length, 0,
    "FIX-V guard: the DISCONNECTING wait-loop must never run for this wiring");
  assert.ok(!h.consoleWarns.some(w => String(w).includes("invalid state transition")),
    "no misleading 'invalid state transition' warn on the healthy reconnect path");
});

test("issue #83: disconnectTTY and onclose both clear the watchdog interval", () => {
  // disconnectTTY (explicit teardown) clears the interval even though it
  // detaches onclose first, so the interval cannot outlive the connection.
  const h = ttyWsHarness();
  toReady(h);
  assert.equal(h.intervals.length, 1);
  h.api.disconnectTTY(h.session);
  assert.equal(h.intervals.length, 0, "disconnectTTY cleared the interval");
  assert.equal(h.session.ttyLivenessTimer, null, "the handle was nulled");

  // onclose (a genuine drop) clears it too, so the queued reconnect does
  // not leave a duplicate running against the old socket.
  const h2 = ttyWsHarness();
  const ws = toReady(h2);
  assert.equal(h2.intervals.length, 1);
  ws.close();
  assert.equal(h2.intervals.length, 0, "onclose cleared the interval");
  assert.equal(h2.session.ttyLivenessTimer, null);
});

test("issue #87 x #83: a replaced socket never refreshes the live session's liveness stamp", () => {
  // The socket-identity guard is the FIRST statement of ws.onmessage and the
  // #83 liveness stamp is the first thing AFTER it; that order is the whole
  // of it. session.lastDataAt is session-wide state exactly like ttyOffset,
  // so a frame off a socket the session no longer owns must not move it
  // either. Stamp first and the guard is dead code for liveness: a replaced
  // socket that still dispatches keeps the stamp fresh, so
  // isTTYHeartbeatStale stays false, the watchdog never reaps the half-open
  // session, and the terminal freezes while reading alive — the exact
  // failure #83 exists to fix. Deleting the guard today trips only
  // "issue #87 review: a queued frame from a replaced socket never moves the
  // live cursor" above, which pins the cursor alone, so this case is what
  // protects the ordering itself.
  const h = ttyWsHarness();
  h.connect();
  const stale = h.sockets[0];
  stale.readyState = 1;
  stale.onopen();
  stale.onmessage({ data: '{"type":"ready"}' });
  stale.onmessage({ data: '{"type":"sync","offset":100}' });
  stale.onmessage({ data: h.enc.encode("live").buffer });

  // The socket that owns the session owns the clock, and EVERY frame it
  // receives re-stamps — heartbeats, echoes and output alike.
  const stamped = h.session.lastDataAt;
  assert.ok(stamped > 0, "the live socket stamped the session's liveness clock");

  // Replacement exactly as the shipped onclose drives it: the old socket
  // releases the session, the queued backoff retry opens the successor, and
  // connectTTY hands it session.ttySocket synchronously.
  stale.close();
  h.fireTimers(1000);
  assert.equal(h.sockets.length, 2, "the reconnect opened a new socket");
  const live = h.sockets[1];
  assert.equal(h.session.ttySocket, live, "the new socket owns the session now");

  // The heartbeat that actually carries liveness, off the replaced socket.
  stale.onmessage({ data: '{"type":"ping"}' });
  assert.equal(h.session.lastDataAt, stamped, "a replaced socket never refreshes the stamp");

  // The same rejection where the clock cannot forgive it: rewound past the
  // stale threshold, any re-stamp lands on a current timestamp, so the
  // equalities below have no millisecond-collision escape hatch.
  live.readyState = 1;
  live.onopen();
  live.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.session.ttyState, "READY", "the successor reached READY and armed its watchdog");
  const rewound = Date.now() - h.api.TTY_LIVENESS_STALE_MS - 1000;
  h.session.lastDataAt = rewound;
  assert.equal(h.api.isTTYHeartbeatStale(h.session), true,
    "READY + OPEN + a rewound stamp reads dead, exactly as the watchdog sees it");

  const paintedBefore = h.writes.length;
  stale.onmessage({ data: '{"type":"ping"}' });
  stale.onmessage({ data: '{"type":"pong"}' });
  stale.onmessage({ data: h.enc.encode("QUEUED-STALE").buffer });
  assert.equal(h.session.lastDataAt, rewound, "no frame off a replaced socket touches the stamp");
  assert.equal(h.api.isTTYHeartbeatStale(h.session), true,
    "so the session stays stale to the watchdog instead of looking revived");
  assert.equal(h.writes.length, paintedBefore, "and none of them paint");

  // Non-vacuous: the identical heartbeat off the LIVE socket does revive it,
  // so a harness whose dispatches go nowhere cannot pass this case.
  live.onmessage({ data: '{"type":"ping"}' });
  assert.ok(h.session.lastDataAt > rewound, "the live socket refreshes the stamp");
  assert.equal(h.api.isTTYHeartbeatStale(h.session), false, "and revives the session");

  // Source contract: guard first, stamp second. The order is the fix, and
  // nothing else in this file pins it.
  const block = sliceBlockQuoted(inlineScript(indexSource), "ws.onmessage = (ev) => {");
  const guardAt = block.indexOf("if (session.ttySocket !== ws) return;");
  const stampAt = block.indexOf("session.lastDataAt = Date.now();");
  assert.ok(guardAt >= 0 && stampAt >= 0, "both the guard and the stamp ship in the handler");
  assert.ok(guardAt < stampAt, "the guard precedes the liveness stamp, never the reverse");
});

// --- input gate over a heartbeat-stale socket (issue #83, review round) ----

// The liveness rule has to hold on the INPUT path too, in BOTH session
// factories. `readyState === OPEN` on a half-open socket is exactly the
// lie issue #83 is about, and `send()` does not throw there - it writes
// into a socket nobody reads - so gating on readyState alone swallowed the
// keystroke: the HTTP input fallback, which reaches a live daemon whatever
// the socket looks like, was never taken. What the gate does NOT buy is
// immediate delivery - the watchdog's reap nulls the socket on the same
// tick it first observes staleness - so these cases pin the gate itself
// (stale ⇒ buffered HTTP, fresh ⇒ WS, pre-READY ⇒ untouched), which is
// the only window the fix actually covers.
//
// index.html's legacy (pre-renderer) factory is sliced WHOLE - down through
// createTerminalHost and the real isTerminalQueryResponse - so the gate is
// read out of the shipped createTerminalSession rather than retyped here.
// isInstanceLiveStatus/PendingStatus come along because
// isInstanceTerminalStatus is defined in terms of them.
const legacySessionFactory = new Function("deps", `
  const {
    state, terminalSessions, window, document, WebSocket, EventSource, Terminal,
    api, reportSessionError, sendResize, syncTerminalToAppliedSize,
    setTimeout, setInterval, clearInterval, console, ResizeObserver,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    "const TTY_LIVENESS_STALE_MS",
    "const MIN_RESPONSE_LENGTH",
    // The named cursor states the legacy factory bootstraps (issue #86).
    "const CURSOR_UNKNOWN",
    "const CURSOR_FOLLOW_LIVE_END",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function isInstanceTerminalStatus",
    "function isTTYHeartbeatStale",
    // issue #150 T03: the legacy factory's onData consults the shared
    // predicates, and dropPendingTTYInput is the cleanup duty they pair with —
    // both sliced, never restated here.
    "function isTTYWsInputReady",
    "function isTTYSSEInputReady",
    "function isTTYInputReady",
    "function dropPendingTTYInput",
    "function isTerminalQueryResponse",
    "function createTerminalHost",
    "function createTerminalSession",
  ].map(h => sliceBlockQuoted(inlineScript(indexSource), h)).join("\n\n")}
  return {
    createTerminalSession,
    isTTYHeartbeatStale,
    isTTYWsInputReady,
    isTTYSSEInputReady,
    isTTYInputReady,
    dropPendingTTYInput,
    TTY_LIVENESS_STALE_MS,
  };
`);

// Drives the legacy factory's real onData against a fake terminal: `posts`
// records the buffered HTTP fallback, the socket records every send(). A
// reportSessionError that throws is deliberate - a failed POST would
// otherwise vanish into the flush timer's catch and the case would pass on
// the strength of an input that never reached the daemon.
function legacyInputHarness(status = "running", transport = null) {
  const posts = [];
  let onDataHandler = null;
  const termContainer = { appendChild() {} };
  class FakeTerminal {
    constructor() { this.cols = 80; this.rows = 24; }
    loadAddon() {}
    open() {}
    resize() {}
    onData(cb) { onDataHandler = cb; return { dispose() {} }; }
  }
  const api = legacySessionFactory({
    state: { instances: [{ id: "inst1", kind: "pty", status }], activeInst: "inst1" },
    terminalSessions: {},
    // No __ptyRenderer: this is the pre-renderer fallback the factory keeps
    // alive, and the harness must reach it rather than the renderer's copy.
    window: { Terminal: FakeTerminal },
    document: {
      createElement: () => ({ dataset: {}, style: {}, appendChild() {} }),
      getElementById: () => termContainer,
    },
    WebSocket: { OPEN: 1 },
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
    Terminal: FakeTerminal,
    api: (url, opts) => { posts.push({ url, opts }); return Promise.resolve(); },
    reportSessionError: (s, what, e) => { throw new Error(`input fallback failed: ${what}: ${e}`); },
    sendResize: () => {},
    syncTerminalToAppliedSize: () => {},
    // Real one-shot timers: the factory batches keystrokes and flushes them
    // after 40ms, and the type() helper below waits past that.
    setTimeout,
    setInterval: () => { throw new Error("the input path must not arm a watchdog"); },
    clearInterval: () => {},
    console,
    ResizeObserver: class { observe() {} disconnect() {} },
  });
  const session = api.createTerminalSession("inst1");
  assert.ok(session, "the legacy factory must build a session (window.Terminal stubbed)");
  if (transport) applyTransport(session, transport, api.TTY_LIVENESS_STALE_MS);
  const type = async (data) => {
    onDataHandler(data);
    await new Promise(resolve => setTimeout(resolve, 60));
  };
  // issue #150: synchronous entry point so a case can assert that the new
  // gate arms no termSendTimer and buffers nothing into termInputBuffer
  // (the 40ms flush would have reset both fields past `type`). Additive.
  const typeNow = (data) => { onDataHandler(data); };
  return { api, posts, session, type, typeNow };
}

test("issue #163: both onData factories forward plain paste chunks to a live socket", async () => {
  for (const data of ["11R", "rgb:ff0000", "1;2c", "\x1b]0;window title\x07", "\x1b[1;1r"]) {
    const legacy = legacyInputHarness("running", { ttyState: "READY", stale: false });
    await legacy.type(data);
    assert.deepEqual(legacy.session.ttySocket.sent, [data], `legacy ${JSON.stringify(data)}`);
    assert.equal(legacy.posts.length, 0, "the live socket must not be duplicated into HTTP");

    const renderer = ptySessionHarness("running", { ttyState: "READY", stale: false });
    renderer.window.isTerminalQueryResponse = terminalFilterFunctions.isTerminalQueryResponse;
    await renderer.type(data);
    assert.deepEqual(renderer.session.ttySocket.sent, [data], `renderer ${JSON.stringify(data)}`);
    assert.equal(renderer.posts.length, 0, "the live socket must not be duplicated into HTTP");
  }
});

test("issue #83 FIX-A (index.html factory): a heartbeat-stale socket with no SSE is input-blocked entirely (issue #150)", async () => {
  const h = legacyInputHarness("running", { ttyState: "READY", stale: true });
  // Preconditions, stated so the case cannot pass vacuously: the socket is
  // OPEN (so the pre-fix condition would have taken send()), the session is
  // READY, and the stamp is past the threshold - the exact half-open shape —
  // plus NO SSE stream in this harness (the session has no logStream, i.e.
  // "SSE 非 OPEN（含不存在）", PLAN §2.1 row 5).
  assert.equal(h.session.ttySocket.readyState, 1, "the half-open socket still looks OPEN");
  assert.equal(h.api.isTTYHeartbeatStale(h.session), true, "and IS heartbeat-stale");
  assert.ok(!h.session.logStream, "and there is no EventSource, OPEN or otherwise");

  // #150 CONTRACT UPDATE (decision source: PLAN §0.2 取舍 "断线期间不再进入
  // HTTP 输入兜底" + §2.1 truth table): the pre-#150 case asserted the
  // buffered HTTP fallback here (posts.length === 1). Under the new contract
  // a half-open WS without an OPEN SSE takes NOTHING — no write to the old
  // socket, no POST, no new buffer/timer. The stale healer may later tear
  // the SSE down; until then this is the pinned boundary. The pre-fix
  // failure of these assertions is T01 red evidence (TASK.md:80).
  h.typeNow("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, [],
    "a stale socket must never be handed the keystroke");
  assert.equal(h.session.termInputBuffer, "",
    "and the keystroke must not be re-buffered onto the retired HTTP fallback");
  assert.equal(h.session.termSendTimer, null, "and no 40ms flush timer may be armed");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "zero POST /api/instances/input");
});

test("issue #83 FIX-A (index.html factory): the same keystroke on a fresh socket still goes to send()", async () => {
  // The non-vacuous half: identical harness, stamp fresh. Without this the
  // stale case above could pass on a gate that simply never sends.
  const h = legacyInputHarness("running", { ttyState: "READY", stale: false });
  assert.equal(h.api.isTTYHeartbeatStale(h.session), false, "the stamp is fresh");

  await h.type("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, ["ls\r"], "a live socket keeps the real-time path");
  assert.equal(h.posts.length, 0, "and nothing is duplicated into the HTTP fallback");
});

test("issue #83 FIX-A (index.html factory): a HANDSHAKING socket with no SSE takes no input either (issue #150)", async () => {
  // isTTYHeartbeatStale requires READY, so a socket that has not reached
  // READY has no heartbeat baseline — that #83 fact is unchanged. What
  // changed is the CONSEQUENCE (decision source: PLAN §2.1 row 5 — every
  // non-READY WS state with SSE 非 OPEN is 输入不可用): the pre-#150 case
  // asserted the raw pre-#83 behaviour (the keystroke still rode the socket).
  // wsInputReady requires READY, so HANDSHAKING without an OPEN SSE must be
  // blocked outright: no send, no POST, no buffer/timer.
  const h = legacyInputHarness("running", { ttyState: "HANDSHAKING", stale: true });
  assert.equal(h.api.isTTYHeartbeatStale(h.session), false, "pre-READY is never stale");
  assert.ok(!h.session.logStream, "no SSE either — the blocked half of the truth table");

  h.typeNow("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, [], "HANDSHAKING is not wsInputReady (PLAN §2.1)");
  assert.equal(h.session.termInputBuffer, "", "no buffer for an unavailable transport");
  assert.equal(h.session.termSendTimer, null, "no timer for an unavailable transport");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "and the retired HTTP fallback stays silent");
});

// kinds/pty.js side of the same gate, through the existing ptySessionHarness
// (which now takes the transport and publishes the predicate the renderer's
// gate reads). The renderer cannot see module scope, so it consumes the
// predicate through window - defensively, like every other index.html export
// in that file - which is why a missing export gets its own case below: it
// must degrade to readyState-only, not throw on every keystroke.

test("issue #83 FIX-A (pty.js renderer): a heartbeat-stale socket with no SSE is input-blocked entirely (issue #150)", async () => {
  const h = ptySessionHarness("running", { ttyState: "READY", stale: true });
  assert.equal(h.session.ttySocket.readyState, 1, "the half-open socket still looks OPEN");
  assert.equal(h.window.isTTYHeartbeatStale(h.session), true,
    "and IS stale, per the predicate index.html exports");
  assert.ok(!h.session.logStream, "and no EventSource exists — SSE 非 OPEN (PLAN §2.1 row 5)");

  // #150 CONTRACT UPDATE (PLAN §0.2/§2.1, same 取舍 as the legacy case
  // above): the pre-#150 case buffered this keystroke for an HTTP POST
  // (posts.length === 1). A half-open WS with no OPEN SSE now accepts
  // nothing at all; the pre-fix failure is T01 red evidence.
  h.typeNow("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, [],
    "the renderer must not hand a keystroke to a stale socket");
  assert.equal(h.session._inputBuffer ?? "", "",
    "and must not buffer it for the retired HTTP fallback");
  assert.equal(h.session._inputFlushTimer ?? null, null, "and must arm no 40ms flush timer");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "zero POST /api/instances/input");
});

test("issue #83 FIX-A (pty.js renderer): the same keystroke on a fresh socket still goes to send()", async () => {
  const h = ptySessionHarness("running", { ttyState: "READY", stale: false });
  assert.equal(h.window.isTTYHeartbeatStale(h.session), false, "the stamp is fresh");

  await h.type("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, ["ls\r"], "a live socket keeps the real-time path");
  assert.equal(h.posts.length, 0, "and nothing is duplicated into the HTTP fallback");
});

test("issue #83 FIX-A (pty.js renderer): a HANDSHAKING socket with no SSE takes no input either (issue #150)", async () => {
  // Same #150 decision as the legacy HANDSHAKING case: PLAN §2.1 — a WS that
  // has not reached READY is not wsInputReady, and with no OPEN SSE the
  // session's input is blocked. The pre-#150 case asserted the keystroke
  // still rode the socket; that pre-fix behaviour is exactly what #150
  // retires (mid-handshake bytes were the silent-loss window in issue #150).
  const h = ptySessionHarness("running", { ttyState: "HANDSHAKING", stale: true });
  assert.equal(h.window.isTTYHeartbeatStale(h.session), false, "pre-READY is never stale");
  assert.ok(!h.session.logStream, "no SSE — blocked half of the truth table");

  h.typeNow("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, [], "HANDSHAKING must not be handed the keystroke");
  assert.equal(h.session._inputBuffer ?? "", "", "no buffer for an unavailable transport");
  assert.equal(h.session._inputFlushTimer ?? null, null, "no flush timer either");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "and zero POST");
});

test("issue #83 FIX-A (pty.js renderer): a missing window export fails CLOSED, never a throw (issue #150)", async () => {
  // CONTRACT UPDATE, decision source TASK.md:80 + PLAN §3.1 ("生产导出缺失时按
  // 不可用 fail closed，不得以缺省 true 绕过门禁"). The pre-#150 case pinned the
  // opposite: a missing export degraded the renderer to the readyState-only
  // #83 gate, i.e. the keystroke still rode the socket. Under the #150
  // contract the renderer holds NO local fallback — no predicate, no input.
  // The pre-#150 semantics are recorded here rather than deleted: this case
  // still proves the probe is load-bearing (deleting the export line cannot
  // wave input through) and still proves it never throws on a keystroke.
  const h = ptySessionHarness("running", { ttyState: "READY", stale: true }, { publishExport: false });
  assert.equal(h.window.isTTYHeartbeatStale, undefined,
    "the #83 export is genuinely absent");
  assert.equal(h.window.isTTYInputReady, undefined,
    "and so is the #150 gate — the fail-closed branch is the one running");
  assert.equal(h.api.isTTYHeartbeatStale(h.session), true,
    "the socket WOULD be stale, and its shape alone is not an input path");

  h.typeNow("ls\r");
  assert.deepEqual(h.session.ttySocket.sent, [],
    "no export: the keystroke is NOT handed to the socket (fail closed)");
  assert.equal(h.session._inputBuffer ?? "", "", "no buffer");
  assert.equal(h.session._inputFlushTimer ?? null, null, "no flush timer");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "and zero POST — the gate never threw, either");
});

// --- issue #150: hard input gate when NO input transport is available --------
//
// The #150 contract (PLAN §2.3): before any WS send, any HTTP buffering, or
// any 40ms timer, BOTH onData factories must consult the same read-only
// availability predicate (PLAN §2.1: wsInputReady = READY + OPEN + fresh,
// sseInputReady = a real EventSource in OPEN; either one suffices). With
// neither available the keystroke is dropped at the door — no socket write,
// no POST, no termInputBuffer/_inputBuffer growth, no termSendTimer /
// _inputFlushTimer. These two cases drive the REAL sliced onData of each
// factory against a session with no transport at all, so on the shipped code
// they fail at the zero-POST/zero-buffer/zero-timer assertions: the old
// gate's only "unavailable" notion was "no live socket", which fell through
// to the HTTP fallback — the 断线兜底 the owner retired (PLAN §0.2).

test("issue #150 gate (index.html factory): running with neither a live WS nor an OPEN SSE sends nothing, buffers nothing, arms no timer", async () => {
  const h = legacyInputHarness("running"); // transport = null: no socket, no SSE
  assert.ok(!h.session.ttySocket && !h.session.logStream,
    "precondition: the session has neither input condition (PLAN §2.1 row 5)");
  h.typeNow("ls\r");
  assert.equal(h.session.termInputBuffer, "",
    "the gate must return before touching termInputBuffer");
  assert.equal(h.session.termSendTimer, null,
    "and before arming the 40ms flush timer");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "zero POST /api/instances/input — the old HTTP fallback must not run");
});

test("issue #150 gate (pty.js renderer): running with neither a live WS nor an OPEN SSE sends nothing, buffers nothing, arms no timer", async () => {
  const h = ptySessionHarness("running"); // transport = null: no socket, no SSE
  assert.ok(!h.session.ttySocket && !h.session.logStream,
    "precondition: the session has neither input condition (PLAN §2.1 row 5)");
  h.typeNow("ls\r");
  assert.equal(h.session._inputBuffer ?? "", "",
    "the gate must return before touching _inputBuffer");
  assert.equal(h.session._inputFlushTimer ?? null, null,
    "and before arming the 40ms flush timer");
  await new Promise(resolve => setTimeout(resolve, 60));
  assert.equal(h.posts.length, 0, "zero POST /api/instances/input — the renderer fallback must not run");
});

// --- issue #150 T03a: the send-path total function on BOTH factories -------
//
// PLAN §2.1's table, driven through the two REAL sliced onData handlers. Both
// factories are driven against the same transport shapes (applyTransport), so
// neither can pass on a shape the other never sees. WS-unavailable covers
// IDLE / CONNECTING / HANDSHAKING / CLOSED / heartbeat-stale; SSE-not-OPEN
// covers absent, CONNECTING and CLOSED (the post-onerror state).
const BLOCKED_WS_STATES = [
  ["IDLE, no socket", { socket: false, ttyState: "IDLE" }],
  ["CONNECTING", { readyState: 0, ttyState: "CONNECTING" }],
  ["HANDSHAKING", { readyState: 1, ttyState: "HANDSHAKING" }],
  ["CLOSED socket", { readyState: 3, ttyState: "CLOSED" }],
  ["READY + OPEN + heartbeat-stale", { readyState: 1, ttyState: "READY", stale: true }],
];
const NOT_OPEN_SSE = [
  ["no EventSource", undefined],
  ["EventSource CONNECTING", 0],
  ["EventSource CLOSED (post-onerror)", 2],
];

test("issue #150 gate matrix (both factories): every WS-unavailable state with SSE not OPEN sends nothing, buffers nothing, arms no timer and never POSTs", async () => {
  for (const [wsLabel, transport] of BLOCKED_WS_STATES) {
    for (const [sseLabel, sseState] of NOT_OPEN_SSE) {
      const shape = { ...transport, sse: sseState };
      const legacy = legacyInputHarness("running", shape);
      const renderer = ptySessionHarness("running", shape);
      const label = `${wsLabel} / ${sseLabel}`;
      if (legacy.session.logStream) {
        assert.notEqual(legacy.session.logStream.readyState, 1, `${label}: the SSE really is not OPEN`);
      }
      assert.equal(legacy.api.isTTYInputReady(legacy.session), false, `${label}: the shared predicate reads blocked`);
      assert.equal(renderer.api.isTTYInputReady(renderer.session), false, `${label}: same predicate, renderer session`);
      legacy.typeNow("ls\r");
      renderer.typeNow("ls\r");
      for (const [name, h, bufferField, timerField] of [
        ["legacy", legacy, "termInputBuffer", "termSendTimer"],
        ["renderer", renderer, "_inputBuffer", "_inputFlushTimer"],
      ]) {
        assert.deepEqual(h.session.ttySocket ? h.session.ttySocket.sent : [], [], `${label} (${name}): zero WS send`);
        assert.equal(h.session[bufferField] ?? "", "", `${label} (${name}): zero new app-level buffer`);
        assert.equal(h.session[timerField] ?? null, null, `${label} (${name}): no 40ms timer armed`);
      }
      await new Promise(resolve => setTimeout(resolve, 60));
      assert.equal(legacy.posts.length, 0, `${label} (legacy): zero POST`);
      assert.equal(renderer.posts.length, 0, `${label} (renderer): zero POST`);
    }
  }
});

test("issue #150 send path (both factories): every WS-unavailable state with an OPEN SSE takes HTTP only — zero socket writes, one batched POST, no second queue", async () => {
  for (const [wsLabel, transport] of BLOCKED_WS_STATES) {
    const legacy = legacyInputHarness("running", { ...transport, sse: 1 });
    const renderer = ptySessionHarness("running", { ...transport, sse: 1 });
    const label = `${wsLabel} / SSE OPEN`;
    assert.equal(legacy.api.isTTYInputReady(legacy.session), true, `${label}: an OPEN SSE admits input (PLAN §2.1 rows 2-4)`);
    await legacy.type("ls\r");
    await renderer.type("ls\r");
    for (const [name, h] of [["legacy", legacy], ["renderer", renderer]]) {
      assert.deepEqual(h.session.ttySocket ? h.session.ttySocket.sent : [], [], `${label} (${name}): the dead/handshaking/stale socket is never written`);
      assert.equal(h.posts.length, 1, `${label} (${name}): exactly one HTTP input POST`);
      assert.match(h.posts[0].url, /\/api\/instances\/input$/, `${label} (${name}): the existing input endpoint, unchanged`);
      assert.equal(JSON.parse(h.posts[0].opts.body).input, "ls\r", `${label} (${name}): the batched payload`);
    }
  }
});

test("issue #150 send path (both factories): READY + OPEN + fresh goes over WS only for ANY SSE state, with no duplicate POST", async () => {
  for (const [sseLabel, sseState] of [[ "no SSE", undefined], ["SSE CONNECTING", 0], ["SSE OPEN", 1], ["SSE CLOSED", 2]]) {
    for (const [factoryName, h, bufferField, timerField] of [
      ["legacy", legacyInputHarness("running", { readyState: 1, ttyState: "READY", sse: sseState }), "termInputBuffer", "termSendTimer"],
      ["renderer", ptySessionHarness("running", { readyState: 1, ttyState: "READY", sse: sseState }), "_inputBuffer", "_inputFlushTimer"],
    ]) {
      assert.equal(h.api.isTTYWsInputReady(h.session), true, `${factoryName} / ${sseLabel}: wsInputReady regardless of the SSE state`);
      await h.type("ls\r");
      assert.deepEqual(h.session.ttySocket.sent, ["ls\r"], `${factoryName} / ${sseLabel}: WS-first, the keystroke rides the socket`);
      assert.equal(h.posts.length, 0, `${factoryName} / ${sseLabel}: and never a second path`);
      assert.equal(h.session[bufferField] ?? "", "", `${factoryName} / ${sseLabel}: nothing buffered`);
      assert.equal(h.session[timerField] ?? null, null, `${factoryName} / ${sseLabel}: no timer`);
    }
  }
});

test("issue #150 recovery (both factories): a keystroke refused while unavailable never resurfaces, and input resumes over WS once the socket reads READY + OPEN + fresh", async () => {
  for (const h of [legacyInputHarness("running", { readyState: 1, ttyState: "HANDSHAKING" }), ptySessionHarness("running", { readyState: 1, ttyState: "HANDSHAKING" })]) {
    h.typeNow("blocked\r");
    await new Promise(resolve => setTimeout(resolve, 60));
    assert.equal(h.posts.length, 0, "the refused keystroke left no POST behind");
    // The current socket reaches READY + OPEN with a fresh stamp.
    h.session.ttyState = "READY";
    h.session.lastDataAt = Date.now();
    h.typeNow("recovered\r");
    assert.deepEqual(h.session.ttySocket.sent, ["recovered\r"], "only the post-recovery keystroke is sent — the blocked one is gone (PLAN §0.2)");
    await new Promise(resolve => setTimeout(resolve, 60));
    assert.equal(h.posts.length, 0, "and still zero POST on the WS path");
  }
});

test("issue #150 pending drop: dropPendingTTYInput cancels BOTH factories' armed debouncers, is a no-op while an OPEN SSE owns the path, is idempotent, starts no request and the recovery does not replay", async () => {
  for (const [name, h, bufferField, timerField] of [
    ["legacy", legacyInputHarness("running", { socket: false, ttyState: "IDLE", sse: 1 }), "termInputBuffer", "termSendTimer"],
    ["renderer", ptySessionHarness("running", { socket: false, ttyState: "IDLE", sse: 1 }), "_inputBuffer", "_inputFlushTimer"],
  ]) {
    // Arm the REAL debounce through the real onData: WS unavailable, SSE OPEN
    // is the legal HTTP window, so the batcher must buffer and arm.
    h.typeNow("queued\r");
    assert.equal(h.session[bufferField], "queued\r", `${name}: the legal HTTP window really buffers`);
    assert.notEqual(h.session[timerField] ?? null, null, `${name}: and really arms the 40ms flush`);
    h.session.quickKeysQueue = ["\x1b", "\x03"];
    // While an OPEN SSE owns the input path, a steady-state call must NOT eat
    // the live debounce window.
    h.api.dropPendingTTYInput(h.session);
    assert.equal(h.session[bufferField], "queued\r", `${name}: available session keeps its pending input`);
    // The SSE dies (the shipped startSSE onerror closes it the same way) — the
    // session now has no input path at all, so the pending bytes are cancelled.
    h.session.logStream.readyState = 2;
    h.api.dropPendingTTYInput(h.session);
    h.api.dropPendingTTYInput(h.session); // idempotent: a second pass changes nothing
    assert.equal(h.session[bufferField], "", `${name}: buffer emptied`);
    assert.equal(h.session[timerField], null, `${name}: the armed flush timer is cancelled`);
    assert.deepEqual(h.session.quickKeysQueue, [], `${name}: the quick-keys composition queue is dropped too (PLAN §2.3)`);
    // The whole point: the cancelled flush never fires, so nothing is replayed
    // after the transport comes back.
    await new Promise(resolve => setTimeout(resolve, 60));
    assert.equal(h.posts.length, 0, `${name}: zero POST — the recovery cannot replay dropped input`);
    h.api.dropPendingTTYInput(null); // a null session must not throw
  }
});

test("issue #150 pending drop through the shipped transitions: the CONNECTING dial, the socket onclose and the SSE onerror each cancel both debouncers and the quick-keys queue", () => {
  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = FakeEventSource.CONNECTING; this.listeners = {}; opened.push(this); }
    addEventListener(name, cb) { this.listeners[name] = cb; }
    close() { this.readyState = FakeEventSource.CLOSED; }
    onopen() {}
    onerror() {}
  }
  FakeEventSource.CONNECTING = 0; FakeEventSource.OPEN = 1; FakeEventSource.CLOSED = 2;
  class FakeWebSocket {
    constructor(url) { this.url = url; this.readyState = 0; this.binaryType = ""; this.sent = []; sockets.push(this); }
    send(d) { this.sent.push(d); }
    close() { if (this.readyState === 3) return; this.readyState = 3; if (this.onclose) this.onclose(); }
  }
  FakeWebSocket.OPEN = 1;
  const opened = [];
  const sockets = [];
  const blocker = makeTTYBlocker();
  const session = makeSession("inst1", { ttyState: "IDLE" });
  const api = followLiveEndFactory({
    state: { instances: [{ id: "inst1", kind: "pty", status: "running" }], activeInst: "inst1" },
    fetch: () => Promise.resolve({ ok: true, text: () => Promise.resolve(""), headers: { get: () => null } }),
    headers: {},
    rememberServerRevision: () => {},
    AbortController,
    reportSessionError: () => {},
    writeSanitizedTerminalOutput: () => 0,
    updateStatus: () => {},
    token: "",
    window: { WebSocket: FakeWebSocket },
    location: { protocol: "http:", host: "ws.test" },
    WebSocket: FakeWebSocket,
    EventSource: FakeEventSource,
    terminalSessions: { inst1: session },
    disconnectTTY: (s) => { s.ttyState = s.ttySocket ? "DISCONNECTING" : "IDLE"; s.ttySocket = null; s.ttyReconnectTimer = null; },
    resetTTYOutputDecoder: () => {},
    applyTTYSize: () => {},
    sendResize: () => {},
    syncTerminalToAppliedSize: () => {},
    focusTerminalIfPossible: () => {},
    decodeTTYOutputChunk: (s, bytes) => new TextDecoder().decode(bytes),
    setTimeout: () => 0,
    clearTimeout: () => {},
    setInterval: () => 0,
    clearInterval: () => {},
    console: { warn: () => {}, error: () => {}, log: () => {} },
    document: { getElementById: (id) => (id === "tty-input-blocker" ? blocker : null) },
  });
  const arm = () => {
    session.termInputBuffer = "queued-legacy";
    session.termSendTimer = 777;
    session._inputBuffer = "queued-renderer";
    session._inputFlushTimer = 888;
    session.quickKeysQueue = ["\x1b"];
  };
  const cleared = (stage) => {
    assert.equal(session.termSendTimer, null, `${stage}: legacy flush timer cancelled`);
    assert.equal(session.termInputBuffer, "", `${stage}: legacy buffer emptied`);
    assert.equal(session._inputFlushTimer, null, `${stage}: renderer flush timer cancelled`);
    assert.equal(session._inputBuffer, "", `${stage}: renderer buffer emptied`);
    assert.deepEqual(session.quickKeysQueue, [], `${stage}: quick-keys queue dropped`);
  };
  // 1) the dial: CONNECTING with no SSE at all is an entering-unavailable edge.
  arm();
  api.connectTTY(session);
  assert.equal(session.ttyState, "CONNECTING", "the shipped dial ran");
  cleared("CONNECTING");
  // 2) the socket close: onclose completes the cleanup, then drops.
  const ws = sockets[0];
  ws.readyState = 1;
  arm();
  ws.close();
  assert.equal(session.ttyState, "IDLE", "the shipped onclose ran its own cleanup first");
  cleared("ws.onclose");
  // 3) the SSE half: the reported open keeps the HTTP window legal (a pending
  // batch SURVIVES), and onerror — which closes the stream — drops it.
  api.startSSE(session);
  opened[0].readyState = FakeEventSource.OPEN;
  opened[0].onopen();
  arm();
  api.dropPendingTTYInput(session);
  assert.equal(session.termInputBuffer, "queued-legacy", "an OPEN SSE owns the path: nothing may be eaten");
  assert.notEqual(session.termSendTimer, null, "and the batcher stays armed");
  opened[0].onerror();
  assert.equal(opened[0].readyState, FakeEventSource.CLOSED, "the shipped onerror closes first");
  // The same error event then reaches the "error" listener startSSE registers
  // after onerror — that is where #150's cleanup rides.
  opened[0].listeners.error();
  cleared("es.onerror + error listener");
});

// Behaviour anchor for the local blocker (PLAN §2.2/§2.5: a blocked active
// PTY shows a local blocker over the terminal workspace that disappears on
// the CURRENT socket's ready; Transport stays visible). The shipped page has
// NO product function to observe that behaviour yet, so this case pins the
// PLAN §3.1 vocabulary as an explicit MISSING-CAPABILITY failure instead of
// faking one in the test file. Deliberately NOT a top-level sliceBlock: a
// missing header would assert.fail the whole file at load time and bury
// every other case here — indexOf-inside-the-test keeps the red attributable
// (TASK T01 step: "明确记录为缺失能力"). T02 implements the functions, this
// anchor flips green, and T02/T03 add the DOM behaviour cases behind it.
test("issue #150 anchor: the shipped index.html carries isTTYInputReady / syncTTYInputBlocker (capability present since T02; this anchor guards against silent removal)", () => {
  const src = inlineScript(indexSource);
  const missing = [];
  if (!src.includes("function isTTYInputReady")) missing.push("function isTTYInputReady");
  if (!src.includes("function syncTTYInputBlocker")) missing.push("function syncTTYInputBlocker");
  assert.deepEqual(missing, [],
    "issue #150 anchor (T01 red; capability landed in T02 — the former MISSING CAPABILITY wording was left stale by T03a and is corrected in T03b without changing the assertion): index.html lacks " + missing.join(" / ") +
    " — the blocker contract (blocked active PTY shows the local blocker, the current socket's ready hides it) must stay bound to product code; PLAN §3.1 names them");
});

// --- issue #150 T02: the shared predicate and the local blocker -------------
//
// isTTYInputReady (PLAN §2.1) and syncTTYInputBlocker (§2.2/§3.1) are sliced
// from the shipped page, never retyped here: the truth table below drives the
// production code against fake session objects, and the blocker cases drive it
// against a fake page whose DOM is exactly ONE element — the hidden flag and
// text of that element are the only outputs syncTTYInputBlocker is allowed to
// produce (a stray getElementById for anything else returns null here, and a
// stray focus/dial/request would hit an absent collaborator and throw).
// EventSource is given the browser's static readyState constants: the shipped
// predicate counts ONLY the OPEN state, so a just-dialed stream (CONNECTING)
// and a closed one (the post-onerror state) must both read unavailable.

const ttyInputBlockerFactory = new Function("deps", `
  const {
    state, terminalSessions, window, document, WebSocket, EventSource,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    "const TTY_LIVENESS_STALE_MS",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function isInstanceTerminalStatus",
    "function getActiveInstance",
    "function getTerminalSession",
    "function isTTYHeartbeatStale",
    // isTTYInputReady is the OR of these two (PLAN §2.1), so the halves are
    // sliced with it — never restated here.
    "function isTTYWsInputReady",
    "function isTTYSSEInputReady",
    "function isTTYInputReady",
    "function syncTTYInputBlocker",
  ].map(h => sliceBlockQuoted(inlineScript(indexSource), h)).join("\n\n")}
  return { isTTYInputReady, isTTYWsInputReady, isTTYSSEInputReady, syncTTYInputBlocker, isTTYHeartbeatStale, TTY_LIVENESS_STALE_MS };
`);

function ttyBlockerHarness({ instances = [], activeInst = null, authExpired = false } = {}) {
  const blocker = makeTTYBlocker();
  const terminalSessions = {};
  // The SAME state object the sliced getActiveInstance closes over: a test
  // switches the active tab by writing activeInst here.
  const state = { instances, activeInst, authExpired };
  const api = ttyInputBlockerFactory({
    state,
    terminalSessions,
    // No __ptyRenderer: the legacy terminalSessions map is the session
    // source, exactly like pre-renderer embeds.
    window: {},
    document: { getElementById: (id) => (id === "tty-input-blocker" ? blocker : null) },
    WebSocket: { OPEN: 1 },
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
  });
  return { api, blocker, state, terminalSessions };
}

test("issue #150 predicate (PLAN §2.1): isTTYInputReady is the WS×SSE truth table — fresh WS admits input over ANY SSE state, an OPEN SSE covers every WS failure, and only WS-unavailable AND SSE-not-OPEN is blocked", () => {
  const h = ttyBlockerHarness();
  const staleStamp = Date.now() - h.api.TTY_LIVENESS_STALE_MS - 1000;
  const fresh = Date.now();
  const es = (readyState) => ({ logStream: readyState === null ? null : { readyState } });
  const ready = (extra) => h.api.isTTYInputReady({
    ttySocket: null, ttyState: "IDLE", lastDataAt: fresh, logStream: null, ...extra,
  });

  // Row 1: READY + OPEN + fresh — true whatever the SSE does (WS-first picks
  // the SEND path, it never vetoes input when the SSE half looks bad).
  for (const rs of [null, 0, 1, 2]) {
    assert.equal(ready({ ttyState: "READY", ttySocket: { readyState: 1 }, ...es(rs) }), true,
      `row 1: READY+OPEN+fresh admits input with SSE ${rs === null ? "absent" : "readyState " + rs}`);
  }
  // Rows 2-4: an OPEN SSE covers every non-ready WS shape — CONNECTING,
  // HANDSHAKING, READY+OPEN+stale (issue #83 half-open), CLOSED socket, no
  // socket at all (backoff/IDLE).
  assert.equal(ready({ ttyState: "CONNECTING", ttySocket: { readyState: 0 }, ...es(1) }), true,
    "row 2: dialing WS + OPEN SSE admits input");
  assert.equal(ready({ ttyState: "HANDSHAKING", ttySocket: { readyState: 1 }, ...es(1) }), true,
    "row 2: HANDSHAKING + OPEN SSE admits input");
  assert.equal(ready({ ttyState: "READY", ttySocket: { readyState: 1 }, lastDataAt: staleStamp, ...es(1) }), true,
    "row 3: heartbeat-stale half-open + OPEN SSE admits input");
  assert.equal(ready({ ttyState: "READY", ttySocket: { readyState: 3 }, ...es(1) }), true,
    "row 4: CLOSED socket + OPEN SSE admits input");
  assert.equal(ready({ ...es(1) }), true,
    "row 4: no socket at all (IDLE/backoff) + OPEN SSE admits input");
  // Row 5: the only blocked shape — WS unavailable AND SSE not OPEN.
  for (const [why, extra] of [
    ["stale + no SSE", { ttyState: "READY", ttySocket: { readyState: 1 }, lastDataAt: staleStamp }],
    ["stale + SSE CONNECTING", { ttyState: "READY", ttySocket: { readyState: 1 }, lastDataAt: staleStamp, ...es(0) }],
    ["stale + SSE CLOSED", { ttyState: "READY", ttySocket: { readyState: 1 }, lastDataAt: staleStamp, ...es(2) }],
    ["HANDSHAKING + no SSE", { ttyState: "HANDSHAKING", ttySocket: { readyState: 1 } }],
    ["HANDSHAKING + SSE CONNECTING", { ttyState: "HANDSHAKING", ttySocket: { readyState: 1 }, ...es(0) }],
    ["CONNECTING + no SSE", { ttyState: "CONNECTING", ttySocket: { readyState: 0 } }],
    ["IDLE, no socket, no SSE", {}],
    ["a just-dialed EventSource is CONNECTING, not OPEN (PLAN §2.1)", es(0)],
    ["a closed EventSource is not OPEN", es(2)],
  ]) {
    assert.equal(ready(extra), false, `row 5: ${why} must block input`);
  }
  // PLAN §3.1: the predicate fails CLOSED on a missing session.
  assert.equal(h.api.isTTYInputReady(null), false, "no session at all fails closed");
});

test("issue #150 blocker: the local blocker is the ACTIVE instance's predicate projected onto the overlay title/sub — READY hides it, an instance switch follows each session's own transport, never the last-painted state", () => {
  const staleStamp = Date.now() - 30000 - 1000;
  const h = ttyBlockerHarness({
    instances: [{ id: "A", kind: "pty", status: "running" }, { id: "B", kind: "pty", status: "running" }],
    activeInst: "A",
  });
  h.terminalSessions.A = { ttySocket: null, ttyState: "IDLE", lastDataAt: 0, logStream: null };
  h.terminalSessions.B = {
    ttySocket: { readyState: 1 }, ttyState: "READY", lastDataAt: Date.now(), logStream: null,
  };
  const blockState = h.blocker;

  h.api.syncTTYInputBlocker();
  assert.equal(blockState.hidden, false, "active A with no transport shows the blocker");
  assert.equal(blockState.title.textContent, "Terminal connection unavailable", "English title copy (issue #73)");
  assert.equal(blockState.sub.textContent, "Input is disabled until the connection is restored.", "English sub-line copy (issue #73)");

  // Switching tabs is a write to the SAME state object the sliced
  // getActiveInstance closes over — that is how the shipped page switches.
  h.state.activeInst = "B";
  h.api.syncTTYInputBlocker();
  assert.equal(blockState.hidden, true,
    "activating healthy B hides the blocker — A's broken transport never paints over B (TASK T02 switch case)");

  h.state.activeInst = "A";
  h.api.syncTTYInputBlocker();
  assert.equal(blockState.hidden, false, "switching back to A restores A's own blocked state");

  // The READY release: A's CURRENT socket reaching READY+OPEN+fresh hides it
  // through the same predicate (T04 refines the focus ordering around it).
  h.terminalSessions.A.ttySocket = { readyState: 1 };
  h.terminalSessions.A.ttyState = "READY";
  h.terminalSessions.A.lastDataAt = Date.now();
  h.api.syncTTYInputBlocker();
  assert.equal(blockState.hidden, true, "READY+OPEN+fresh removes the blocker");
  // Half-open again: the same heartbeat-stale reading as isTTYHeartbeatStale.
  h.terminalSessions.A.lastDataAt = staleStamp;
  h.api.syncTTYInputBlocker();
  assert.equal(blockState.hidden, false, "a half-open READY socket is NOT an input path (issue #83 shape)");
});

test("issue #150 blocker boundaries: stopped/failed/exited keep the stopped banner, authExpired yields to the credential layer, web kinds and the empty workspace show no blocker", () => {
  // stopped/failed/exited: the existing stopped UI owns the screen, this
  // "recovering" blocker never lies about a process that is gone (PLAN §2.1).
  for (const status of ["stopped", "failed", "exited"]) {
    const h = ttyBlockerHarness({ instances: [{ id: "A", kind: "pty", status }], activeInst: "A" });
    h.terminalSessions.A = { ttySocket: null, ttyState: "IDLE", lastDataAt: 0, logStream: null };
    h.api.syncTTYInputBlocker();
    assert.equal(h.blocker.hidden, true, `${status}: no reconnect blocker, the stopped banner stays`);
  }
  // authExpired: input is refused, and THIS blocker steps aside for the
  // #137/#143 credential overlay — even though the transport says blocked.
  {
    const h = ttyBlockerHarness({ instances: [{ id: "A", kind: "pty", status: "running" }], activeInst: "A", authExpired: true });
    h.terminalSessions.A = { ttySocket: null, ttyState: "IDLE", lastDataAt: 0, logStream: null };
    h.api.syncTTYInputBlocker();
    assert.equal(h.blocker.hidden, true, "authExpired: the local blocker yields to the auth overlay");
  }
  // Non-PTY kinds (opencode-web / dsh-web) and the empty workspace: the
  // predicate does not apply; the web UIs and tabs stay usable.
  for (const kind of ["opencode-web", "dsh-web"]) {
    const h = ttyBlockerHarness({ instances: [{ id: "A", kind, status: "running" }], activeInst: "A" });
    h.api.syncTTYInputBlocker();
    assert.equal(h.blocker.hidden, true, `${kind}: this blocker never covers the web UI panel`);
  }
  {
    const h = ttyBlockerHarness({ instances: [], activeInst: null });
    h.terminalSessions.A = { ttySocket: null, ttyState: "IDLE", lastDataAt: 0, logStream: null };
    h.api.syncTTYInputBlocker();
    assert.equal(h.blocker.hidden, true, "no active instance: no blocker");
  }
});

test("issue #150 blocker: a pending instance with no transport says Terminal connecting — a blocked truth, never a Process-Stopped facade", () => {
  for (const status of ["starting", "stopping"]) {
    const h = ttyBlockerHarness({ instances: [{ id: "A", kind: "pty", status }], activeInst: "A" });
    h.terminalSessions.A = { ttySocket: null, ttyState: "IDLE", lastDataAt: 0, logStream: null };
    h.api.syncTTYInputBlocker();
    assert.equal(h.blocker.hidden, false, `${status} with no available transport is blocked (PLAN §2.1 pending row)`);
    assert.equal(h.blocker.title.textContent, "Terminal connecting", `${status}: the pending title states the connection fact only`);
    assert.equal(h.blocker.sub.textContent, "Input is unavailable until the connection is ready.", `${status}: the pending sub-line states the connection fact only`);
    assert.ok(!h.blocker.title.textContent.includes("Stopped") && !h.blocker.title.textContent.includes("stopped")
      && !h.blocker.sub.textContent.includes("Stopped") && !h.blocker.sub.textContent.includes("stopped"),
      `${status}: must not read as Process Stopped`);
  }
});

// The shipped connectTTY now calls the projection at CONNECTING, onopen
// (HANDSHAKING), the current socket's ready, and onclose. followLiveEndFactory
// slices those functions WITH the blocker machinery in scope (the product's
// typeof probes resolve here), so this drives the transitions end to end and
// pins that the sync sites are live — deleting one flips this case.
test("issue #150 blocker through the shipped connectTTY: CONNECTING and HANDSHAKING show it, the current ready hides it, onclose shows it again", () => {
  const h = followLiveEndHarness();
  assert.equal(h.blocker.hidden, true, "a fresh page starts with the blocker hidden");
  h.connectTTY();
  assert.equal(h.session.ttyState, "CONNECTING", "the dial reached CONNECTING");
  assert.equal(h.blocker.hidden, false, "CONNECTING with no SSE blocks input (PLAN §2.1 row 5)");
  const ws = h.socket();
  ws.readyState = 1;
  ws.onopen();
  assert.equal(h.session.ttyState, "HANDSHAKING", "open entered HANDSHAKING");
  assert.equal(h.blocker.hidden, false, "HANDSHAKING is not an input path — the blocker survives the socket merely opening");
  ws.onmessage({ data: '{"type":"ready"}' });
  assert.equal(h.session.ttyState, "READY", "the current socket is READY");
  assert.equal(h.blocker.hidden, true, "the ready handler itself removes the blocker (not the next 2s render)");
  ws.close();
  assert.equal(h.session.ttyState, "IDLE", "onclose completed the socket/state cleanup");
  assert.equal(h.blocker.hidden, false, "onclose flips the blocker back at once, alongside the existing retry badge");
  // The harness stub setTimeout returns 0, so "armed" reads as a non-null
  // timer id, not a truthy one.
  assert.notEqual(h.session.ttyReconnectTimer, null,
    "the pre-existing backoff reconnect still armed (untouched behaviour)");
});

// startSSE's SSE half: a created stream is CONNECTING (NOT an input path —
// PLAN §2.1), the browser-reported onopen admits input, and onerror keeps its
// exact existing close + 2s redial while the CLOSED readyState it leaves
// behind reads blocked through the SAME predicate. FakeEventSource mirrors the
// browser: close() lands readyState on CLOSED.
test("issue #150 blocker through the shipped startSSE: dialing is not OPEN, the real onopen hides the blocker, onerror re-blocks and the 2s redial survives", () => {
  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = FakeEventSource.CONNECTING; this.listeners = {}; opened.push(this); }
    addEventListener(name, cb) { this.listeners[name] = cb; }
    close() { this.readyState = FakeEventSource.CLOSED; }
  }
  FakeEventSource.CONNECTING = 0; FakeEventSource.OPEN = 1; FakeEventSource.CLOSED = 2;
  const opened = [];
  const timers = [];
  const blocker = makeTTYBlocker();
  const session = makeSession("inst1", { ttyState: "IDLE" });
  const api = followLiveEndFactory({
    state: { instances: [{ id: "inst1", kind: "pty", status: "running" }], activeInst: "inst1" },
    fetch: () => Promise.resolve({ ok: true, text: () => Promise.resolve(""), headers: { get: () => null } }),
    headers: {},
    rememberServerRevision: () => {},
    AbortController,
    reportSessionError: () => {},
    writeSanitizedTerminalOutput: () => 0,
    updateStatus: () => {},
    token: "",
    window: {},
    location: { protocol: "http:", host: "ws.test" },
    WebSocket: { OPEN: 1 },
    EventSource: FakeEventSource,
    terminalSessions: { inst1: session },
    disconnectTTY: () => {},
    resetTTYOutputDecoder: () => {},
    applyTTYSize: () => {},
    sendResize: () => {},
    syncTerminalToAppliedSize: () => {},
    focusTerminalIfPossible: () => {},
    decodeTTYOutputChunk: (s, bytes) => new TextDecoder().decode(bytes),
    setTimeout: (fn, ms) => { timers.push({ fn, ms }); return timers.length; },
    clearTimeout: () => {},
    setInterval: () => 0,
    clearInterval: () => {},
    console: { warn: () => {}, error: () => {}, log: () => {} },
    document: { getElementById: (id) => (id === "tty-input-blocker" ? blocker : null) },
  });
  api.startSSE(session);
  assert.equal(opened.length, 1, "startSSE dialed");
  assert.equal(session.logStream, opened[0], "the fresh stream owns the session");
  assert.equal(opened[0].readyState, FakeEventSource.CONNECTING, "a just-created EventSource is CONNECTING");
  api.syncTTYInputBlocker();
  assert.equal(blocker.hidden, false, "a created-but-never-opened stream does NOT unblock (PLAN §2.1)");
  opened[0].readyState = FakeEventSource.OPEN;
  opened[0].onopen();
  assert.equal(blocker.hidden, true, "the shipped onopen sync hides the blocker at the browser-reported open");
  assert.equal(api.isTTYInputReady(session), true, "and the shared predicate agrees — SSE OPEN alone covers a session with no WS");
  opened[0].onerror();
  assert.equal(opened[0].readyState, FakeEventSource.CLOSED, "onerror still closes FIRST (existing semantics kept)");
  // Browser semantics: the error event then runs the OTHER "error" listener —
  // the one startSSE registers AFTER assigning onerror, which carries the
  // #150 projection and the pending-input drop. Dispatching it here is the
  // same event, in registration order, never a second one.
  opened[0].listeners.error();
  assert.equal(blocker.hidden, false, "the projection flips the blocker back at once (PLAN §2.4: onerror 后立即转入阻塞)");
  assert.equal(timers.length, 1, "the existing redial timer is armed exactly once");
  assert.equal(timers[0].ms, 2000, "at the unchanged 2000ms cadence");
  timers[0].fn();
  assert.equal(opened.length, 2, "the redial re-dials — no second transport state machine was introduced");
  assert.equal(opened[1].readyState, FakeEventSource.CONNECTING, "the redialed stream is not OPEN yet");
  assert.equal(api.isTTYInputReady(session), false, "so the session reads blocked until it really opens");
});

test("issue #150 layering: DOM order controls -> blocker -> status-bar with all three at z-index 20, the blocker itself intercepts pointers, and no fixed-ancestor filter/transform was added", () => {
  const controlsAt = indexSource.indexOf('<div id="terminal-controls">');
  const blockerAt = indexSource.indexOf('<div id="tty-input-blocker"');
  const barAt = indexSource.indexOf('<div id="status-bar">');
  assert.ok(controlsAt > 0 && blockerAt > controlsAt && barAt > blockerAt,
    "sibling order inside #workspace MUST be #terminal-controls -> #tty-input-blocker -> #status-bar (PLAN §2.2: same-tier paint comes from DOM order)");
  const cssRule = (selector) => {
    const start = indexSource.indexOf(selector + " {");
    assert.notEqual(start, -1, `CSS rule for ${selector} must exist`);
    return indexSource.slice(start, indexSource.indexOf("}", start));
  };
  for (const selector of ["#terminal-controls", "#status-bar", "#tty-input-blocker"]) {
    assert.match(cssRule(selector), /z-index:\s*20/, `${selector} stays on the SAME z-index 20 — never below it and never raised (PLAN §2.2)`);
  }
  const blockerRule = cssRule("#tty-input-blocker");
  assert.match(blockerRule, /position:\s*absolute/, "the blocker resolves against #workspace (position:relative), never the viewport");
  assert.match(blockerRule, /inset:\s*0/, "it covers the terminal AND the quick-key column in one box");
  assert.match(blockerRule, /pointer-events:\s*auto/, "it intercepts pointer/touch itself (controls' own none must not leak through)");
  assert.match(blockerRule, /background:\s*var\(--overlay-bg\)/, "the blocker reuses the #137/#143 overlay backdrop token for contrast");
  assert.match(blockerRule, /color:\s*var\(--overlay-text\)/, "and the overlay text token, never the old pale-on-grey pair");
  assert.match(cssRule("#tty-input-blocker .tty-blocker-title"), /font-size:\s*24px/, "the title matches the connection overlay's 24px heading");
  assert.match(cssRule("#tty-input-blocker .tty-blocker-title"), /font-weight:\s*bold/, "and its bold weight");
  assert.match(cssRule("#tty-input-blocker .tty-blocker-sub"), /color:\s*var\(--overlay-text\)/, "the sub-line uses the overlay text token");
  assert.ok(indexSource.includes('<div class="tty-blocker-title">Terminal connection unavailable</div>'),
    "the shipped blocker starts with the English disconnected title");
  assert.ok(indexSource.includes('<div class="tty-blocker-sub">Input is disabled until the connection is restored.</div>'),
    "and the English sub-line (issue #73 English-only copy)");
  assert.ok(!/\bfilter\b|\btransform\b/.test(blockerRule), "no filter/transform on the blocker itself");
  // The fixed containing block stays the viewport: none of the Transport's
  // positioning ancestors gained a filter/transform through this change.
  for (const selector of ["#app", "#workspace"]) {
    const rule = cssRule(selector);
    assert.ok(!/[^-\w]filter\s*:/.test(rule) && !/[^-\w]transform\s*:/.test(rule),
      `${selector} still carries no filter/transform that could capture #status-bar's fixed box`);
  }
  assert.ok(/#tty-input-blocker\[hidden\]\s*\{\s*display:\s*none\s*!important/.test(indexSource),
    "the hidden attribute really hides the flex box (display:flex alone would override the UA rule)");
});

test("issue #150 export: index.html publishes window.isTTYInputReady for the renderer, and kinds/pty.js carries no second copy of the rule", () => {
  const src = inlineScript(indexSource);
  assert.ok(src.includes("window.isTTYInputReady = isTTYInputReady;"),
    "the production predicate rides the EXISTING window-export block (PLAN §3.1), so deleting it is a test-visible act, not a silent revert");
  // The renderer must consume THIS export (T03 wires the onData gate against
  // it); a re-typed predicate in pty.js is exactly the drift PLAN §3.1 forbids.
  assert.ok(!ptySource.includes("function isTTYInputReady"),
    "kinds/pty.js must not re-declare the predicate");
  assert.ok(!ptySource.includes("wsInputReady") && !ptySource.includes("sseInputReady"),
    "kinds/pty.js must not re-type the condition halves either");
});

const followLiveEndFactory = new Function("deps", `
  const {
    state, fetch, headers, rememberServerRevision, AbortController,
    reportSessionError, writeSanitizedTerminalOutput, updateStatus, token,
    window, location, WebSocket, EventSource, disconnectTTY,
    resetTTYOutputDecoder, applyTTYSize, sendResize, syncTerminalToAppliedSize,
    focusTerminalIfPossible, decodeTTYOutputChunk, terminalSessions,
    setTimeout, clearTimeout, setInterval, clearInterval, console,
    // issue #150: the shipped connectTTY now projects the blocker at every
    // transport transition, and syncTTYInputBlocker reads the "document"
    // collaborator.
    document,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    "const CURSOR_UNKNOWN",
    "const CURSOR_FOLLOW_LIVE_END",
    // The merged connectTTY carries #83's liveness machinery; slicing it
    // without these would ReferenceError the moment the handshake runs.
    "const TTY_LIVENESS_CHECK_MS",
    "const TTY_LIVENESS_STALE_MS",
    // Issue #114: Phase B constants - backoff (decision 2) and the
    // compressed-consumption backlog guard (B-1.6; the v7 inflation-ratio
    // guard was retired by the v8 re-arbitration).
    "const TTY_RECONNECT_BASE_MS",
    "const TTY_RECONNECT_CAP_MS",
    "const TTY_RECONNECT_CAP_MS_HIDDEN",
    "const TTY_BACKOFF_RESET_ALIVE_MS",
    "const TTY_CLIENT_BACKLOG_MAX_BYTES",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function isInstanceTerminalStatus",
    "function parseTTYControlMessage",
    "function getTerminalSession",
    "function isTTYHeartbeatStale",
    "function hasLiveTTYConnection",
    "function hasTerminalTransportInFlight",
    // Issue #114 Phase B: the merged connectTTY/disconnectTTY/
    // reconnectStaleTTY call these - sliced with their consumers.
    "function bumpTTYGeneration",
    "function teardownTTYDecompressor",
    "function resetTTYStreamAndReconnect",
    "function sanitizeTerminalOutput",
    "function startTTYCompressedPipe",
    "async function pumpTTYDecompressor",
    "async function feedTTYCompressedFrame",
    "function handleTTYOverflow",
    "function ttyReconnectDelayMs",
    "function armTTYBackoffReconnect",
    "function reconnectStaleTTY",
    "async function loadLog",
    "function connectTTY",
    "function startSSE",
    // issue #150 (T02): the blocker machinery is sliced in WITH connectTTY —
    // the shipped transport transitions call it through a typeof probe, and
    // the only way to prove those probe sites are live (not decorative) is to
    // run connectTTY in a scope where the probe resolves. The probe was added
    // because other suites slice connectTTY standalone without these; here
    // they are present, so every transition really writes the element.
    "function getActiveInstance",
    // issue #150 T03: the same probe-liveness argument one level down — the
    // shipped transitions also call the predicate halves and the pending-input
    // cleanup, so all of them must be present in this scope for the drop
    // cases below to run the shipped calls rather than skip them.
    "function isTTYWsInputReady",
    "function isTTYSSEInputReady",
    "function isTTYInputReady",
    "function dropPendingTTYInput",
    "function syncTTYInputBlocker",
  ].map(h => sliceBlockQuoted(inlineScript(indexSource), h)).join("\n\n")}
  return { loadLog, connectTTY, startSSE, syncTTYInputBlocker, isTTYInputReady, dropPendingTTYInput };
`);

// offset: null is the proxy that strips X-Log-Offset; fail: true is a fetch
// that never lands (the two unknown states, respectively). noTerm: true is a
// session with no terminal to paint into, so even a successful fetch paints
// nothing.
function followLiveEndHarness({ offset = "4096", fail = false, tail = "TAIL", noTerm = false, term = {}, deferred = null } = {}) {
  const writes = []; // everything painted on the fake screen, in order
  const wsUrls = [];
  const sseUrls = [];
  let socket = null;
  let eventSource = null;
  class FakeWebSocket {
    constructor(url) {
      this.url = url; this.readyState = 0; this.binaryType = ""; this.sent = [];
      wsUrls.push(url); socket = this;
    }
    send(data) { this.sent.push(data); }
    close() {
      if (this.readyState === 3) return;
      this.readyState = 3;
      if (this.onclose) this.onclose();
    }
  }
  FakeWebSocket.OPEN = 1;
  class FakeEventSource {
    constructor(url) { this.url = url; this.listeners = {}; sseUrls.push(url); eventSource = this; }
    addEventListener(name, cb) { this.listeners[name] = cb; }
    close() { this.closed = true; }
    emit(obj) { (this.listeners.log || this.onmessage)({ data: JSON.stringify(obj) }); }
  }
  const session = makeSession("inst1", {
    ttyState: "IDLE", logCursor: -1, ttyOffset: -1, term: noTerm ? null : term,
  });
  // issue #150: the one element the blocker sync is allowed to write.
  const blocker = makeTTYBlocker();
  // issue #150 T03b: the recorded state object (a case drives the
  // background-instance rule by moving activeInst on it) and the focus-call
  // recorder for the EXISTING 0 ms ready focus (pinned, not re-implemented).
  const stateObj = { instances: [{ id: "inst1", kind: "pty", status: "running" }], activeInst: "inst1" };
  const focusCalls = [];
  const api = followLiveEndFactory({
    state: stateObj,
    fetch: () => {
      if (fail) return Promise.reject(new Error("network down"));
      return Promise.resolve({
        ok: true,
        text: () => Promise.resolve(tail),
        headers: { get: (name) => (name === "X-Log-Offset" ? offset : null) },
      });
    },
    headers: {},
    rememberServerRevision: () => {},
    AbortController,
    reportSessionError: () => {},
    // Mirrors the REAL writeSanitizedTerminalOutput contract: sanitizes,
    // writes nothing when the result is empty, and RETURNS the character
    // count (.length, not bytes) the caller uses as a > 0 gate on whether
    // the screen holds anything (issue #86).
    writeSanitizedTerminalOutput: (s, text) => {
      if (!text) return 0;
      writes.push(text);
      return text.length;
    },
    updateStatus: () => {},
    token: "",
    window: { WebSocket: FakeWebSocket },
    location: { protocol: "http:", host: "ws.test" },
    WebSocket: FakeWebSocket,
    EventSource: FakeEventSource,
    terminalSessions: { inst1: session },
    disconnectTTY: (s) => {
      s.ttyState = s.ttySocket ? "DISCONNECTING" : "IDLE";
      s.ttySocket = null;
      s.ttyReconnectTimer = null;
    },
    resetTTYOutputDecoder: () => {},
    applyTTYSize: () => {},
    sendResize: () => {},
    syncTerminalToAppliedSize: () => {},
    focusTerminalIfPossible: () => { focusCalls.push(1); },
    decodeTTYOutputChunk: (s, bytes) => new TextDecoder().decode(bytes),
    // Recorded, never fired: nothing in the handshake windows may drive an
    // assertion on its own schedule. issue #150 T03b: when a case passes a
    // `deferred` array, the 0 ms ready-focus callback becomes runnable —
    // still never auto-fired, the case runs it explicitly.
    setTimeout: deferred ? ((fn, ms) => { deferred.push({ fn, ms }); return deferred.length; }) : (() => 0),
    clearTimeout: () => {},
    setInterval: () => 0,
    clearInterval: () => {},
    console: { warn: () => {}, error: () => {}, log: () => {} },
    // issue #150: syncTTYInputBlocker's only DOM read; every other id is
    // absent, so a sync that reached past #tty-input-blocker would throw.
    document: { getElementById: (id) => (id === "tty-input-blocker" ? blocker : null) },
  });
  return {
    api, session, writes, wsUrls, sseUrls, blocker,
    state: stateObj, focusCalls,
    enc: new TextEncoder(),
    socket: () => socket,
    eventSource: () => eventSource,
    loadLog: () => api.loadLog(session),
    connectTTY: () => api.connectTTY(session),
    startSSE: () => api.startSSE(session),
  };
}

test("issue #86: a stripped X-Log-Offset means painted-but-unoffset, not empty", async () => {
  // The stripped-header case is the bug's trigger: the tail is on the
  // screen, only its end offset is missing, so the cursor must say "do not
  // replay" rather than the plain unknown that asks for the tail again.
  const stripped = followLiveEndHarness({ offset: null });
  await stripped.loadLog();
  assert.deepEqual(stripped.writes, ["TAIL"], "the tail was painted");
  assert.equal(stripped.session.logCursor, -2, "SSE cursor follows the live end");
  assert.equal(stripped.session.ttyOffset, -2, "WS cursor follows the live end");

  // A real header still pins the real offset (unchanged, issue #87).
  const ok = followLiveEndHarness({ offset: "4096" });
  await ok.loadLog();
  assert.equal(ok.session.logCursor, 4096);
  assert.equal(ok.session.ttyOffset, 4096);

  // A FAILED fetch paints nothing, so the screen genuinely wants the tail:
  // the plain-unknown sentinel stays, and the catch path must not have been
  // swept into the follow-live-end state.
  const failed = followLiveEndHarness({ fail: true });
  await failed.loadLog();
  assert.deepEqual(failed.writes, [], "nothing was painted");
  assert.equal(failed.session.logCursor, -1);
  assert.equal(failed.session.ttyOffset, -1);
});

test("issue #86: both transports ask for the sentinel, and never since=0", () => {
  // since=0 is the #81 symptom — the oldest live byte — so the sentinel
  // must be an explicit -2 and plain unknown must stay an OMITTED since.
  const since = (url) => {
    const m = url.match(/[?&]since=(-?\d+)/);
    return m ? m[1] : null;
  };
  for (const [label, cursor, want] of [
    ["follow-live-end", -2, "-2"],
    ["plain unknown (nothing painted)", -1, null],
    ["a real cursor", 4096, "4096"],
  ]) {
    const sse = followLiveEndHarness();
    sse.session.logCursor = cursor;
    sse.startSSE();
    assert.equal(since(sse.sseUrls.at(-1)), want, `SSE with ${label}`);

    const ws = followLiveEndHarness();
    ws.session.ttyOffset = cursor;
    ws.connectTTY();
    assert.equal(since(ws.wsUrls.at(-1)), want, `WS with ${label}`);
  }
});

test("issue #86: off a stripped header the SSE stream paints the tail once", async () => {
  const h = followLiveEndHarness({ offset: null });
  await h.loadLog();
  h.startSSE();
  assert.ok(h.sseUrls.at(-1).includes("&since=-2"), `stream must request the sentinel: ${h.sseUrls.at(-1)}`);

  // The server's answer to the sentinel is an EMPTY first frame carrying the
  // live end offset: nothing to paint, and the cursor the client lacked.
  h.eventSource().emit({ chunk: "", next: 4096 });
  assert.deepEqual(h.writes, ["TAIL"], "the empty first frame paints nothing");
  assert.equal(h.session.logCursor, 4096, "the client now holds a real cursor");
  assert.equal(h.session.ttyOffset, 4096, "both cursors track the same offset");

  h.eventSource().emit({ chunk: "NEW", next: 4099 });
  assert.deepEqual(h.writes, ["TAIL", "NEW"], "only new bytes are added — the tail rendered once");
  assert.equal(h.session.logCursor, 4099);
});

test("issue #86: off a stripped header the WS handshake replays nothing", async () => {
  const h = followLiveEndHarness({ offset: null });
  await h.loadLog();
  h.connectTTY();
  assert.ok(h.wsUrls.at(-1).includes("&since=-2"), `handshake must request the sentinel: ${h.wsUrls.at(-1)}`);

  const ws = h.socket();
  ws.readyState = 1;
  ws.onopen();
  ws.onmessage({ data: '{"type":"ready"}' });
  ws.onmessage({ data: '{"type":"sync","offset":4096}' });
  assert.deepEqual(h.writes, ["TAIL"], "no replay frame — the screen already holds the tail");
  assert.equal(h.session.ttyOffset, 4096, "sync publishes the live end offset");

  ws.onmessage({ data: h.enc.encode("NEW").buffer });
  assert.deepEqual(h.writes, ["TAIL", "NEW"], "live output still flows");
  assert.equal(h.session.ttyOffset, 4099);
});

test("issue #86: index.html and kinds/pty.js agree on the cursor numbers without sharing a global name", () => {
  // The two session factories have drifted before, and -2 is a wire value the
  // server branches on, so the NUMBERS must stay equal. The NAMES must stay
  // DIFFERENT: every <script> in this page is a classic script sharing one
  // global lexical environment, so a second top-level `const CURSOR_UNKNOWN`
  // would throw SyntaxError and kill the whole inline app (that is what the
  // "no two classic scripts declare the same top-level name" test below
  // enforces; pty.js therefore owns a prefixed PTY_CURSOR_UNKNOWN).
  const rhs = (src, name) => {
    const m = src.match(new RegExp(`const ${name} = ([^;]+);`));
    assert.ok(m, `${name} is no longer declared as a named constant`);
    return m[1];
  };
  assert.deepEqual((rhs(indexSource, "CURSOR_UNKNOWN").match(/-?\d+/g) || []).map(Number), [-1], "index.html CURSOR_UNKNOWN");
  assert.deepEqual((rhs(ptySource, "PTY_CURSOR_UNKNOWN").match(/-?\d+/g) || []).map(Number), [-1], "pty.js PTY_CURSOR_UNKNOWN");
  assert.deepEqual((rhs(indexSource, "CURSOR_FOLLOW_LIVE_END").match(/-?\d+/g) || []).map(Number), [-2], "index.html CURSOR_FOLLOW_LIVE_END");

  // pty.js declares the follow-live-end state neither under its own name nor
  // under index.html's: nothing in the pty renderer ever assigns it, and a
  // top-level copy here would be dead weight at best and a collision at worst.
  assert.ok(!/^\s*const (PTY_)?CURSOR_FOLLOW_LIVE_END\b/m.test(ptySource), "pty.js must not declare a follow-live-end constant");
  assert.ok(!/^\s*const CURSOR_UNKNOWN\b/m.test(ptySource), "pty.js must not declare an unprefixed CURSOR_UNKNOWN (global lexical collision with index.html)");

  // Nothing publishes the sentinels on window: pty.js parses before index.html
  // runs, so such a publication could only ever be read as `undefined` there.
  assert.ok(!indexSource.includes("window.CURSOR_UNKNOWN"), "index.html must not publish CURSOR_UNKNOWN on window (dead by load order)");
  assert.ok(!indexSource.includes("window.CURSOR_FOLLOW_LIVE_END"), "index.html must not publish CURSOR_FOLLOW_LIVE_END on window (dead by load order)");

  for (const [src, label] of [[indexSource, "index.html"], [ptySource, "kinds/pty.js"]]) {
    for (const bare of [/logCursor: -1,/, /ttyOffset: -1,/, /logCursor = -1;/, /ttyOffset = -1;/]) {
      assert.ok(!bare.test(src), `${label} still assigns a bare -1 at ${bare}`);
    }
  }
});

// --- classic-script global scope --------------------------------------------

// Every <script> index.html loads is a CLASSIC script — there is no
// type="module" anywhere in the page — so all of them share ONE global
// lexical environment. A top-level `const`/`let`/`class` declared by two of
// them is a SyntaxError thrown when the second one parses, and that kills the
// ENTIRE inline application script: no `state`, no session map, no loadLog /
// connectTTY / startSSE, no terminal — just the static shell. The slicing
// harness above evaluates each function through new Function(...), which puts
// every declaration in its own scope, so the suite is structurally blind to
// this class of bug. This test is the guard.
//
// `var`/`function` pairs are LEGAL across scripts (redeclaration; last one
// wins), so they are collected and reported as notes rather than failures —
// they still shadow each other, and the note keeps that visible.

function stripCode(src) {
  let out = "", i = 0, n = src.length, prevSig = "";
  while (i < n) {
    const c = src[i], d = src[i + 1];
    if (c === "/" && d === "/") { while (i < n && src[i] !== "\n") i++; continue; }
    if (c === "/" && d === "*") { i += 2; while (i < n && !(src[i] === "*" && src[i + 1] === "/")) i++; i += 2; out += " "; continue; }
    if (c === '"' || c === "'") { const q = c; i++; while (i < n && src[i] !== q) { if (src[i] === "\\") i++; i++; } i++; out += "''"; prevSig = "'"; continue; }
    if (c === "`") {
      i++; let o = "``";
      while (i < n && src[i] !== "`") {
        if (src[i] === "\\") { i += 2; continue; }
        if (src[i] === "$" && src[i + 1] === "{") {
          let dep = 1; i += 2; let inner = "";
          while (i < n && dep > 0) { if (src[i] === "{") dep++; else if (src[i] === "}") { dep--; if (dep === 0) break; } inner += src[i]; i++; }
          i++; o += "${" + stripCode(inner) + "}"; continue;
        }
        i++;
      }
      i++; out += o; prevSig = "`"; continue;
    }
    // Division vs regex literal: only treat `/` as a regex when the previous
    // significant character cannot end an expression.
    if (c === "/" && /[=(,:![&|?{};+\-*%<>~^]/.test(prevSig)) {
      let j = i + 1, cls = false, ok = false;
      while (j < n) {
        const e = src[j];
        if (e === "\\") { j += 2; continue; }
        if (e === "\n") break;
        if (e === "[") cls = true; else if (e === "]") cls = false;
        else if (e === "/" && !cls) { ok = true; break; }
        j++;
      }
      if (ok) { i = j + 1; while (i < n && /[a-z]/.test(src[i])) i++; out += "/RX/"; prevSig = "/"; continue; }
    }
    out += c; if (/\S/.test(c)) prevSig = c; i++;
  }
  return out;
}

function depthAt(s, target) {
  let depth = 0;
  for (let i = 0; i < target; i++) {
    const c = s[i];
    if (c === "{" || c === "(" || c === "[") depth++;
    else if (c === "}" || c === ")" || c === "]") depth--;
  }
  return depth;
}

// Names bound by a declarator list: `a`, `a = 1, b = 2`, `{a, b: c}`, `[x, y]`.
function boundNames(pat) {
  const parts = [];
  let depth = 0, cur = "";
  for (const ch of pat) {
    if (ch === "{" || ch === "[" || ch === "(") depth++;
    if (ch === "}" || ch === "]" || ch === ")") depth--;
    if (ch === "," && depth === 0) { parts.push(cur); cur = ""; continue; }
    cur += ch;
  }
  parts.push(cur);
  const names = [];
  for (const raw of parts) {
    const t = raw.trim();
    if (!t) continue;
    if (/^[[{]/.test(t)) {
      const open = t[0], close = open === "{" ? "}" : "]";
      let d = 0, body = "";
      for (let k = 0; k < t.length; k++) {
        if (t[k] === open) { d++; if (d === 1) continue; }
        if (t[k] === close) { d--; if (d === 0) break; }
        if (d >= 1) body += t[k];
      }
      names.push(...boundNames(body));
      continue;
    }
    const head = t.split("=")[0].trim();
    const renamed = head.lastIndexOf(":");
    const id = (renamed > -1 ? head.slice(renamed + 1) : head).trim();
    if (/^[A-Za-z_$][\w$]*$/.test(id)) names.push(id);
  }
  return names;
}

// Top-level declarations of one classic script: brace/paren depth 0 AND the
// keyword actually starting a statement, so `for (const x of ys)` and a named
// function expression (`window.f = function g() {}`, which binds no global)
// are not mistaken for global bindings. Indentation is irrelevant — the inline
// block in index.html is indented by eight spaces and is still top level.
function topLevelDecls(src) {
  const s = stripCode(src);
  const decls = [];
  const kw = /(?:const|let|var|class|function)[ \t\r\n]+/g;
  let m;
  while ((m = kw.exec(s))) {
    const kwAt = m.index;
    let k = kwAt - 1;
    while (k >= 0 && /[ \t]/.test(s[k])) k--;
    if (k >= 0 && !/[;{}():,=\n]/.test(s[k])) continue;
    if (depthAt(s, kwAt) !== 0) continue;
    const kind = s.slice(kwAt, kwAt + m[0].trimEnd().length);
    let p = kwAt + m[0].length;
    while (p < s.length && /\s/.test(s[p])) p++;
    let names;
    if (kind === "function" || kind === "class") {
      const id = s.slice(p).match(/^[A-Za-z_$][\w$]*/);
      names = id && id[0] ? [id[0]] : [];
    } else if (s[p] === "{" || s[p] === "[") {
      const open = s[p], close = open === "{" ? "}" : "]";
      let d = 0, q = p;
      for (; q < s.length; q++) {
        if (s[q] === open) d++;
        else if (s[q] === close) { d--; if (d === 0) { q++; break; } }
      }
      names = boundNames(s.slice(p, q));
    } else {
      let q = p;
      while (q < s.length && s[q] !== ";" && s[q] !== "\n") q++;
      names = boundNames(s.slice(p, q));
    }
    for (const nm of names) if (nm) decls.push({ kind, name: nm });
  }
  return decls;
}

// The classic, non-vendor scripts in the order index.html loads them.
function classicScripts(html, htmlLabel) {
  const out = [];
  const tag = /<script\b([^>]*)>([\s\S]*?)<\/script>/gi;
  let m;
  while ((m = tag.exec(html))) {
    const srcMatch = (m[1] || "").match(/\bsrc\s*=\s*["']([^"']+)["']/i);
    if (srcMatch) {
      const src = srcMatch[1];
      if (src.includes("/vendor/")) continue;
      const rel = src.replace(/^\/static\//, "").split("?")[0];
      const body = readFileSync(join(staticDir, rel), "utf8");
      out.push({ label: `static/${rel}`, body });
    } else if ((m[2] || "").trim()) {
      out.push({ label: `${htmlLabel} (inline)`, body: m[2] });
    }
  }
  return out;
}

test("no two classic scripts declare the same top-level name", () => {
  const scripts = classicScripts(indexSource, "index.html");
  // Sanity: the page really is classic scripts, and the guard really sees
  // the files. Without this a selector typo would silently scan nothing.
  assert.ok(!/type\s*=\s*["']module["']/i.test(indexSource), "index.html now loads a module; the shared-global-scope assumption needs revisiting");
  const labels = scripts.map(s => s.label);
  for (const want of ["static/framework.js", "static/kinds/renderer.js", "static/kinds/pty.js", "static/kinds/opencode_web.js", "static/kinds/dsh_web.js", "index.html (inline)"]) {
    assert.ok(labels.includes(want), `guard did not scan ${want}; loaded scripts: ${labels.join(", ")}`);
  }

  const lexical = new Map(); // name -> label of the script that declared it
  const varLike = new Map();
  const fatal = [], notes = [];
  let total = 0;
  for (const sc of scripts) {
    for (const d of topLevelDecls(sc.body)) {
      total++;
      const isLex = d.kind !== "var" && d.kind !== "function";
      const byLex = lexical.get(d.name), byVar = varLike.get(d.name);
      if (isLex) {
        if (byLex) fatal.push(`'${d.name}' is declared at top level by BOTH ${byLex} and ${sc.label} — the second <script> throws SyntaxError and the whole inline app dies`);
        else if (byVar) fatal.push(`'${d.name}' (${sc.label}) is a lexical declaration of a name already declared var/function by ${byVar} — throws SyntaxError`);
        lexical.set(d.name, sc.label);
      } else {
        if (byLex) fatal.push(`'${d.name}' (${sc.label}) is var/function but already declared lexically by ${byLex} — throws SyntaxError`);
        else if (byVar) notes.push(`'${d.name}': var/function in both ${byVar} and ${sc.label} (legal, last one wins — but one shadows the other)`);
        varLike.set(d.name, byVar || sc.label);
      }
    }
  }
  assert.ok(total > 100, `guard only found ${total} top-level declarations across ${scripts.length} scripts; it is not really scanning`);
  for (const n of notes) console.log("note:", n);
  assert.deepEqual(fatal, [], "duplicate top-level names across classic scripts");
});

test("issue #86: an unpainted session never claims the live end it lacks", () => {
  // The sentinel is a claim about SCREEN CONTENT. With no terminal to paint
  // into, loadLog succeeded but nothing reached the user, so the cursor must
  // stay CURSOR_UNKNOWN and both transports must still ask for the tail —
  // sending -2 here would mean the tail is never shown at all. That is the
  // gate a cursor assigned before the paint block could not honour.
  const since = (url) => {
    const m = url.match(/[?&]since=(-?\d+)/);
    return m ? m[1] : null;
  };
  const h = followLiveEndHarness({ offset: null, noTerm: true });
  return h.loadLog().then(() => {
    assert.deepEqual(h.writes, [], "with no terminal, nothing was painted");
    assert.equal(h.session.logCursor, -1, "an unpainted session keeps the unknown cursor, not -2");
    assert.equal(h.session.ttyOffset, -1, "and the same for the WS cursor");

    h.startSSE();
    assert.equal(since(h.sseUrls.at(-1)), null, `an unpainted session must request the tail, got ${h.sseUrls.at(-1)}`);
    h.connectTTY();
    assert.equal(since(h.wsUrls.at(-1)), null, `an unpainted WS connect must request the tail, got ${h.wsUrls.at(-1)}`);
  });
});

test("issue #86: an EMPTY painted tail does not claim the live end", () => {
  // The sentinel's premise is "the screen IS painted with the tail". A tail
  // of zero bytes paints nothing, so the premise is false, there is no
  // duplicate to prevent, and claiming the live end would SUPPRESS the first
  // line the process prints right after this load — a regression against HEAD
  // and issue #80's "new instance shows nothing" symptom. So an empty tail
  // keeps CURSOR_UNKNOWN and both transports keep asking for the tail, which
  // is byte-for-byte the pre-#86 behaviour for that state and costs nothing,
  // because an empty tail has nothing to duplicate.
  //
  // Note the gate this pins is the character count (.length, not bytes)
  // writeSanitizedTerminalOutput returns, NOT the raw text.length:
  // sanitizeTerminalOutput can empty a non-empty input (a tail of only
  // stripped escape sequences), and the harness fake above mirrors that
  // contract.
  const since = (url) => {
    const m = url.match(/[?&]since=(-?\d+)/);
    return m ? m[1] : null;
  };
  const h = followLiveEndHarness({ offset: null, tail: "" });
  return h.loadLog().then(() => {
    assert.deepEqual(h.writes, [], "an empty tail reached no screen");
    assert.equal(h.session.logCursor, -1, "empty tail keeps the unknown cursor, not -2");
    assert.equal(h.session.ttyOffset, -1, "same for the WS cursor");

    h.startSSE();
    assert.equal(since(h.sseUrls.at(-1)), null, `SSE must still ask for the tail, got ${h.sseUrls.at(-1)}`);
    h.connectTTY();
    assert.equal(since(h.wsUrls.at(-1)), null, `WS must still ask for the tail, got ${h.wsUrls.at(-1)}`);

    // And the output that arrived in the meantime is not lost: the stream
    // that follows paints it and puts a REAL cursor on the session.
    h.eventSource().emit({ chunk: "FIRST-LINE", next: 10 });
    assert.deepEqual(h.writes, ["FIRST-LINE"], "the first real line still arrives");
    assert.equal(h.session.logCursor, 10, "and the cursor becomes a real offset, not the sentinel");
    assert.equal(h.session.ttyOffset, 10, "startSSE advances both cursors together, per the #87 contract");
  });
});

// --- issue #150 T03b: the entering-unavailable DOM sequence, the recovery
// order, and the #80 positive half ------------------------------------------

// A fake helper textarea whose `disabled` writes land in `ops` only when the
// value CHANGES — mirroring the production side-effect discipline: writing
// disabled=true over an already-disabled helper is DOM-legal but inert, and
// the idempotency claim under test is about side effects, not raw stores.
// label (issue #150 T04): an optional owner prefix so a multi-surface case can
// tell whose helper a write belongs to. Default "" keeps every earlier case's
// op strings byte-identical.
function recordingTextarea(ops, label = "") {
  const ta = { value: "" };
  let stored = false;
  Object.defineProperty(ta, "disabled", {
    get: () => stored,
    set: (v) => { if (v !== stored) { stored = v; ops.push(label + "disabled:" + v); } },
  });
  return ta;
}

// A fake term.blur() that fires (and records) only while the helper is
// focused, like xterm: term.blur() on an already-blurred terminal dispatches
// NO blur event — that is exactly what makes the repeated 2s passes inert.
function focusTrackingBlur(term, ops) {
  let focused = true;
  term.blur = () => {
    if (focused) { focused = false; ops.push("blur"); }
  };
}

test("issue #150 entering unavailable (active PTY): hard gate -> term.blur() -> helper disabled -> pending/IME reset, mask last, and the whole pass idempotent", () => {
  const ops = [];
  const textarea = recordingTextarea(ops);
  const h = followLiveEndHarness({ term: { textarea } });
  const session = h.session;
  focusTrackingBlur(session.term, ops);
  let gateAtBlur = null;
  const realBlur = session.term.blur;
  session.term.blur = () => { gateAtBlur = h.api.isTTYInputReady(session); realBlur(); };
  // Record the blocker writes too: syncTTYInputBlocker only touches this
  // element's hidden flag, so re-defining it captures the mask transition
  // (change-only, same side-effect discipline as the helper).
  let hidden = true;
  Object.defineProperty(h.blocker, "hidden", {
    get: () => hidden,
    set: (v) => { if (v !== hidden) { hidden = v; ops.push(v ? "mask-hidden" : "mask-visible"); } },
  });
  // Available precondition: every pending field armed, and dropPendingTTYInput
  // must be a strict no-op (the gate, not the DOM, gates the duty).
  session.ttyState = "READY";
  session.ttySocket = { readyState: 1, sent: [], send(d) { this.sent.push(d); } };
  session.lastDataAt = Date.now();
  session.termInputBuffer = "queued";
  session.termSendTimer = 101;
  session._inputBuffer = "queued-r";
  session._inputFlushTimer = 102;
  session.quickKeysQueue = ["\x1b"];
  session.iosImePending = { baseline: "a" };
  session.iosImeFailsafeTimer = 103;
  session.iosImeReconcileTimer = 104;
  session.iosImeEmissions = ["z"];
  session.iosImeFailsafeArmed = true;
  session.iosImeCompositionPrefix = "p";
  session.iosImeCompositionBase = "b";
  session.iosImeComposing = true;
  session.iosImeLineKeySeen = true;
  session.iosImeTermText = "ab";
  h.api.dropPendingTTYInput(session);
  assert.equal(ops.length, 0, "available: no blur, no disabled, no mask write");
  assert.equal(session.termInputBuffer, "queued", "available: the legal debounce window survives");
  assert.equal(session.iosImeTermText, "ab", "available: the IME model survives");
  // Enter unavailable: the predicate flips to false FIRST (hard gate live).
  session.ttyState = "IDLE";
  session.ttySocket = null;
  assert.equal(h.api.isTTYInputReady(session), false, "the hard gate is already false when the sites run");
  h.api.dropPendingTTYInput(session);
  h.api.syncTTYInputBlocker(); // the shipped sites now run cleanup BEFORE the projection
  assert.deepEqual(ops, ["blur", "disabled:true", "mask-visible"],
    "fixed order gate -> blur -> disabled -> reset -> mask (PLAN §3.3)");
  assert.equal(gateAtBlur, false, "existing blur cleanup runs with the send gate already refusing");
  assert.equal(textarea.disabled, true, "the helper textarea is disabled for the blocked window");
  assert.equal(session.termInputBuffer, "");
  assert.equal(session.termSendTimer, null);
  assert.equal(session._inputBuffer, "");
  assert.equal(session._inputFlushTimer, null);
  assert.deepEqual(session.quickKeysQueue, []);
  // The IME pending/composition/timer state died with the transport.
  assert.equal(session.iosImePending, null);
  assert.equal(session.iosImeFailsafeTimer, null);
  assert.equal(session.iosImeReconcileTimer, null);
  assert.deepEqual(session.iosImeEmissions, []);
  assert.equal(session.iosImeFailsafeArmed, false);
  assert.equal(session.iosImeCompositionPrefix, null);
  assert.equal(session.iosImeCompositionBase, null);
  assert.equal(session.iosImeComposing, false);
  assert.equal(session.iosImeLineKeySeen, false);
  assert.equal(session.iosImeTermText, null, "the terminal-line model is UNKNOWN, not a stale lie");
  // Idempotent: a repeat pass (every 2s poll lands on it) adds no ops and
  // starts no request.
  ops.length = 0;
  h.api.dropPendingTTYInput(session);
  h.api.syncTTYInputBlocker();
  assert.deepEqual(ops, [], "repeated entering-unavailable sync points stay side-effect-free");
});

test("issue #150 entering unavailable (background PTY): no blur, no DOM focus work, no mask — the buffers and IME state still reset", () => {
  const ops = [];
  const textarea = recordingTextarea(ops);
  const h = followLiveEndHarness({ term: { textarea } });
  h.session.term.blur = () => { ops.push("blur"); };
  h.state.activeInst = "other-instance"; // the dying session is NOT the active one
  h.session.ttyState = "IDLE";
  h.session.ttySocket = null;
  h.session.termInputBuffer = "queued";
  h.session.iosImePending = { baseline: "a" };
  h.session.iosImeTermText = "ab";
  h.api.dropPendingTTYInput(h.session);
  h.api.syncTTYInputBlocker();
  assert.deepEqual(ops, [], "a background instance gets zero DOM focus work (PLAN §2.5 item 1)");
  assert.equal(h.blocker.hidden, true, "the blocker projects the ACTIVE instance only");
  assert.equal(h.session.termInputBuffer, "", "but its pending input and IME model still reset (no replay later)");
  assert.equal(h.session.iosImePending, null);
  assert.equal(h.session.iosImeTermText, null);
});

test("issue #150 recovery order: the current socket's ready re-enables the helper textarea BEFORE the blocker hides and still lands on the EXISTING 0ms focus; a late ready from a replaced socket unlocks nothing", () => {
  const ops = [];
  const deferred = [];
  const textarea = recordingTextarea(ops);
  const h = followLiveEndHarness({ term: { textarea }, deferred });
  focusTrackingBlur(h.session.term, ops);
  let hidden = true;
  Object.defineProperty(h.blocker, "hidden", {
    get: () => hidden,
    set: (v) => { if (v !== hidden) { hidden = v; ops.push(v ? "mask-hidden" : "mask-visible"); } },
  });
  h.connectTTY(); // shipped CONNECTING site: cleanup then projection -> disabled + mask
  h.socket().readyState = 1; // the browser marks a socket OPEN before firing onopen
  h.socket().onopen(); // shipped HANDSHAKING site: same shape, idempotently
  assert.ok(textarea.disabled, "HANDSHAKING really leaves the helper disabled (entering-unavailable ran at the shipped sites)");
  ops.length = 0;
  h.socket().onmessage({ data: JSON.stringify({ type: "ready" }) });
  const enableAt = ops.indexOf("disabled:false");
  const maskAt = ops.indexOf("mask-hidden");
  assert.ok(enableAt !== -1 && maskAt !== -1 && enableAt < maskAt,
    "READY -> re-enable helper -> THEN hide the blocker (PLAN §3.3 WS-recovery order), got " + ops.join(","));
  const zero = deferred.filter((t) => t.ms === 0 && t.fn);
  assert.ok(zero.length >= 1, "the existing 0ms focus callback is still scheduled on ready");
  zero[0].fn();
  assert.equal(h.focusCalls.length, 1, "WS READY still rides the existing focusTerminalIfPossible() (T04 owns its guards)");
  // Late ready from a REPLACED socket: the identity guard refuses the frame
  // before READY — it must not re-enable, un-block or restore input.
  h.session.ttySocket = { readyState: 1, sent: [], send() {} };
  h.session.ttyState = "HANDSHAKING";
  textarea.disabled = true;
  ops.length = 0;
  h.socket().onmessage({ data: JSON.stringify({ type: "ready" }) });
  assert.equal(h.session.ttyState, "HANDSHAKING", "the stale frame never flips READY");
  assert.equal(textarea.disabled, true, "and never re-enables the helper");
  assert.ok(!ops.includes("disabled:false"), "no enable write at all from a replaced socket");
});

test("issue #150 positive control (both factories): a starting/pending instance WITH an available WS keeps forwarding input (#80 half pinned, T03a nit)", async () => {
  for (const [name, h, bufferField, timerField] of [
    ["legacy", legacyInputHarness("starting", { readyState: 1, ttyState: "READY", stale: false }), "termInputBuffer", "termSendTimer"],
    ["renderer", ptySessionHarness("starting", { readyState: 1, ttyState: "READY", stale: false }), "_inputBuffer", "_inputFlushTimer"],
  ]) {
    assert.equal(h.api.isTTYInputReady(h.session), true, name + ": the transport half of the gate reads available");
    await h.type("ls\r");
    assert.deepEqual(h.session.ttySocket.sent, ["ls\r"], name + ": a pending STATUS never blocks an available transport (issue #80)");
    assert.equal(h.posts.length, 0, name + ": WS-first, no HTTP duplicate");
    assert.equal(h.session[bufferField] ?? "", "", name + ": nothing buffered");
    assert.equal(h.session[timerField] ?? null, null, name + ": no debounce timer");
  }
});

// --- issue #150 T04: the READY-unlock ORDER, the late / background / instance
// boundaries, and the focus matrix ------------------------------------------
//
// T03b landed the production wiring (the WS ready and the SSE onopen re-enable
// the helper textarea before the blocker projection; every entering path runs
// cleanup before projecting). The cases below prove the boundary claims that
// wiring exists to keep, against the shipped slices and with nothing copied:
//   * the order inside one READY: state -> enable helper -> blocker sync ->
//     the EXISTING watchdog / resize tail -> the EXISTING single 0 ms focus;
//   * a late READY from a replaced socket unlocks nothing and schedules none;
//   * a background instance's READY / SSE onopen touches only its own surface;
//   * switching to an already-ready session finds its helper enabled;
//   * the surfaces the blocker does not own (stopped / failed / exited, the
//     auth-expired page, a web kind) get no blur, no disable and no mask;
//   * and inside a blocked window the shipped focus poll - the window-focus
//     path it rides included - cannot re-enable input: the helper stays
//     disabled and the real onData gate keeps refusing the keystroke.

// One page, two PTY instances, each with its OWN helper textarea. Every DOM
// write the #150 surface owns is labelled with its owner, so an assertion about
// "the active instance" can never accidentally read the other one.
function t04SurfaceHarness() {
  const ops = [];
  const sockets = [];
  const streams = [];
  const deferred = [];
  const focusCalls = [];
  class FakeWebSocket {
    constructor(url) { this.url = url; this.readyState = 0; this.binaryType = ""; this.sent = []; sockets.push(this); }
    send(d) { this.sent.push(d); }
    close() { if (this.readyState === 3) return; this.readyState = 3; if (this.onclose) this.onclose(); }
  }
  FakeWebSocket.OPEN = 1;
  class FakeEventSource {
    constructor(url) { this.url = url; this.readyState = FakeEventSource.CONNECTING; this.listeners = {}; streams.push(this); }
    addEventListener(name, cb) { this.listeners[name] = cb; }
    close() { this.readyState = FakeEventSource.CLOSED; }
  }
  FakeEventSource.CONNECTING = 0; FakeEventSource.OPEN = 1; FakeEventSource.CLOSED = 2;

  // The one element syncTTYInputBlocker is allowed to write (change-only, the
  // same side-effect discipline as the helper).
  const blocker = makeTTYBlocker();
  let hidden = true;
  Object.defineProperty(blocker, "hidden", {
    get: () => hidden,
    set: (v) => { if (v !== hidden) { hidden = v; ops.push("mask:" + (v ? "hidden" : "visible")); } },
  });
  const mkTerm = (id) => {
    let focused = true; // xterm: blur() on an already-blurred terminal fires nothing
    return {
      cols: 80, rows: 24,
      textarea: recordingTextarea(ops, id + ":"),
      focusCount: 0,
      write() {},
      blur() { if (focused) { focused = false; ops.push(id + ":blur"); } },
      // xterm's own focus bookkeeping: a re-focused surface blurs again.
      focus() { this.focusCount += 1; focused = true; },
    };
  };
  const sessions = {
    inst1: makeSession("inst1", { ttyState: "IDLE", logCursor: -1, ttyOffset: -1, term: mkTerm("inst1") }),
    inst2: makeSession("inst2", { ttyState: "IDLE", logCursor: -1, ttyOffset: -1, term: mkTerm("inst2") }),
  };
  const state = {
    instances: [
      { id: "inst1", kind: "pty", status: "running" },
      { id: "inst2", kind: "pty", status: "running" },
    ],
    activeInst: "inst1",
  };
  const api = followLiveEndFactory({
    state,
    fetch: () => Promise.resolve({ ok: true, text: () => Promise.resolve(""), headers: { get: () => null } }),
    headers: {},
    rememberServerRevision: () => {},
    AbortController,
    reportSessionError: () => {},
    writeSanitizedTerminalOutput: () => 0,
    updateStatus: () => {},
    token: "",
    window: { WebSocket: FakeWebSocket },
    location: { protocol: "http:", host: "ws.test" },
    WebSocket: FakeWebSocket,
    EventSource: FakeEventSource,
    terminalSessions: sessions,
    disconnectTTY: (s) => { s.ttyState = s.ttySocket ? "DISCONNECTING" : "IDLE"; s.ttySocket = null; s.ttyReconnectTimer = null; },
    resetTTYOutputDecoder: () => {},
    applyTTYSize: () => {},
    sendResize: (s) => ops.push("resize:" + s.id),
    syncTerminalToAppliedSize: () => {},
    focusTerminalIfPossible: () => focusCalls.push(1),
    decodeTTYOutputChunk: (s, bytes) => new TextDecoder().decode(bytes),
    // Recorded, never auto-fired: the ONLY 0 ms entries are the shipped ready
    // focus callbacks, and a case runs them explicitly.
    setTimeout: (fn, ms) => { deferred.push({ fn, ms }); return deferred.length; },
    clearTimeout: () => {},
    // The only setInterval in this path is the #83 liveness watchdog the
    // shipped ready arms, so its slot in the ordering is observable.
    setInterval: () => { ops.push("watchdog"); return 1; },
    clearInterval: () => {},
    console: { warn: () => {}, error: () => {}, log: () => {} },
    document: { getElementById: (id) => (id === "tty-input-blocker" ? blocker : null) },
  });
  const lastWith = (list, id) => list.filter((x) => x.url.includes("id=" + id)).at(-1);
  return {
    api, ops, sessions, state, blocker, focusCalls, deferred,
    terms: { inst1: sessions.inst1.term, inst2: sessions.inst2.term },
    socket: (id) => lastWith(sockets, id),
    stream: (id) => lastWith(streams, id),
    connect: (id) => api.connectTTY(sessions[id]),
    startSSE: (id) => api.startSSE(sessions[id]),
    // The shipped steady-state pair of the renderTerminalSessions call site:
    // dropPendingTTYInput(activeSession) FIRST, then syncTTYInputBlocker().
    renderPair: () => { api.dropPendingTTYInput(sessions[state.activeInst]); api.syncTTYInputBlocker(); },
    zeroTimers: () => deferred.filter((t) => t.ms === 0),
  };
}

test("issue #150 T04 READY order (shipped handler): enable helper -> blocker sync -> the EXISTING watchdog/resize tail -> the EXISTING single 0 ms focus, and only those two sites ever enable (issue #150)", () => {
  const h = t04SurfaceHarness();
  h.connect("inst1");
  h.socket("inst1").readyState = 1; // the browser marks a socket OPEN before onopen
  h.socket("inst1").onopen();
  assert.equal(h.terms.inst1.textarea.disabled, true, "precondition: HANDSHAKING really is the blocked window (blur + disabled helper)");
  assert.equal(h.blocker.hidden, false, "and the active instance is masked");
  h.ops.length = 0;
  const zeroBefore = h.zeroTimers().length;
  h.socket("inst1").onmessage({ data: JSON.stringify({ type: "ready" }) });
  assert.deepEqual(h.ops, ["inst1:disabled:false", "mask:hidden", "watchdog", "resize:inst1"],
    "READY enables the helper BEFORE the blocker hides, and both land before the existing liveness watchdog and the existing resize tail - the shipped order of PLAN §3.3, with nothing reordered");
  const zero = h.zeroTimers();
  assert.equal(zero.length, zeroBefore + 1, "the ready arms exactly ONE 0 ms callback: the existing focus, no new focus timer");
  assert.equal(h.focusCalls.length, 0, "nothing focused synchronously during ready");
  zero.at(-1).fn();
  assert.equal(h.focusCalls.length, 1, "the existing 0 ms callback remains the WS recovery's only focus entry point");
  assert.equal(h.terms.inst1.textarea.disabled, false, "and it fires on an ALREADY enabled helper (enable strictly before focus)");
  assert.equal(h.blocker.hidden, true, "on an ALREADY hidden blocker (mask sync strictly before focus)");
  assert.equal(h.api.isTTYInputReady(h.sessions.inst1), true, "input is available again for the send paths that read this predicate");
  // Nobody else may flip the flag: the shipped source has exactly two enable
  // writes (the WS ready and the SSE onopen) and exactly one disable write
  // (dropPendingTTYInput) - no focus path, no poll, no window-focus handler.
  const src = inlineScript(indexSource);
  assert.equal((src.match(/textarea\.disabled = false/g) || []).length, 2, "helper enable writes: WS ready + SSE onopen, nothing else");
  assert.equal((src.match(/textarea\.disabled = true/g) || []).length, 1, "the single disable write lives in dropPendingTTYInput");
});

test("issue #150 T04 late READY from a REPLACED socket unlocks nothing for the current surface - no enable, no un-mask, no watchdog/resize, no focus callback - while the current socket's ready does (issue #150)", () => {
  const h = t04SurfaceHarness();
  h.connect("inst1");
  const stale = h.socket("inst1");
  stale.readyState = 1;
  stale.onopen();
  h.connect("inst1"); // the shipped redial shape: disconnectTTY first, then a NEW socket
  const current = h.socket("inst1");
  assert.notEqual(current, stale, "precondition: the surface now belongs to a different socket");
  current.readyState = 1;
  current.onopen();
  assert.equal(h.terms.inst1.textarea.disabled, true, "the new handshake is still the blocked window");
  assert.equal(h.blocker.hidden, false, "still masked");
  h.ops.length = 0;
  const zeroBefore = h.zeroTimers().length;
  // This harness deliberately keeps the old handler attached (production
  // detaches it in disconnectTTY even earlier), so the case drives the
  // onmessage identity guard itself rather than passing on the detach.
  stale.onmessage({ data: JSON.stringify({ type: "ready" }) });
  assert.deepEqual(h.ops, [], "a replaced socket's ready writes NOTHING on the current surface - no enable, no mask, no watchdog, no resize");
  assert.equal(h.sessions.inst1.ttyState, "HANDSHAKING", "and it never flips the READY state the rest of the recovery rides");
  assert.equal(h.terms.inst1.textarea.disabled, true, "the current helper stays disabled");
  assert.equal(h.blocker.hidden, false, "the current instance stays masked");
  assert.equal(h.zeroTimers().length, zeroBefore, "and it schedules no focus callback");
  assert.equal(h.focusCalls.length, 0, "and takes no focus");
  current.onmessage({ data: JSON.stringify({ type: "ready" }) });
  assert.equal(h.terms.inst1.textarea.disabled, false, "positive control: the CURRENT socket's ready unlocks this same surface, so the refusal above is the identity guard and not a dead handler");
  assert.equal(h.blocker.hidden, true, "and un-masks it");
});

test("issue #150 T04 background instance recovery: its READY and its SSE onopen re-enable ONLY their own surface - the active instance keeps its blocked helper, its mask and its focus (issue #150)", () => {
  const h = t04SurfaceHarness();
  h.connect("inst1"); // active instance dialed, never READY -> blocked
  assert.equal(h.terms.inst1.textarea.disabled, true, "precondition: the active instance is blocked");
  assert.equal(h.blocker.hidden, false, "and masked");
  h.ops.length = 0;
  h.connect("inst2"); // a BACKGROUND dial
  assert.deepEqual(h.ops, [], "a background dial does no focus work at all, not even on its own surface (PLAN §2.5 item 1)");
  assert.equal(h.terms.inst2.textarea.disabled, false, "and it does not disable the background helper either");
  const bg = h.socket("inst2");
  bg.readyState = 1;
  bg.onopen();
  h.ops.length = 0;
  bg.onmessage({ data: JSON.stringify({ type: "ready" }) });
  assert.ok(h.ops.includes("resize:inst2"), "the shipped ready really ran for the background session (its own resize tail): " + h.ops.join(","));
  assert.ok(!h.ops.some((o) => o.startsWith("inst1:")), "it writes NOTHING on the active instance's surface: " + h.ops.join(","));
  assert.ok(!h.ops.some((o) => o.startsWith("inst2:disabled")), "and its own helper write is change-inert, because a background session was never disabled - no DOM churn on the recovery either");
  assert.equal(h.terms.inst2.textarea.disabled, false, "the background surface ends enabled (never blocked, and its ready leaves it enabled)");
  assert.equal(h.api.isTTYInputReady(h.sessions.inst2), true, "and its input really became available");
  assert.equal(h.terms.inst1.textarea.disabled, true, "the active instance's helper stays disabled");
  assert.equal(h.blocker.hidden, false, "syncTTYInputBlocker projects the ACTIVE instance only, so its mask survives the background ready");
  const zero = h.zeroTimers();
  assert.ok(zero.length >= 1, "the background ready still armed the existing 0 ms callback (its own guard, not a new one)");
  zero.forEach((t) => t.fn());
  assert.equal(h.focusCalls.length, 0, "and that callback refuses for a non-active instance - no focus is stolen (state.activeInst guard, unchanged)");
  // The SSE half: the background stream's onopen is the same shape, and it
  // carries NO focus policy at all.
  h.terms.inst2.textarea.disabled = true; // re-block the background surface by hand
  h.ops.length = 0;
  h.startSSE("inst2");
  const es = h.stream("inst2");
  es.readyState = 1; // FakeEventSource.OPEN: the browser-OBSERVED open
  es.onopen();
  assert.ok(h.ops.includes("inst2:disabled:false"), "the SSE onopen re-enables the background surface it belongs to");
  assert.ok(!h.ops.some((o) => o.startsWith("inst1:")), "and again writes nothing on the active instance: " + h.ops.join(","));
  assert.equal(h.terms.inst1.textarea.disabled, true, "the active instance's helper is still disabled");
  assert.equal(h.blocker.hidden, false, "the active instance is still masked");
  assert.equal(h.focusCalls.length, 0, "and the SSE path adds no focus policy whatsoever - only WS READY owns the existing focus callback");
});

test("issue #150 T05 F1 render call site (the SHIPPED renderTerminalSessions is sliced and run, not re-implemented): dropPendingTTYInput(activeSession) strictly before syncTTYInputBlocker(), and a switch touches only the newly active instance (issue #150)", () => {
  const h = t04SurfaceHarness();
  // The shipped call site, sliced whole out of index.html (issue #150 wires it
  // at the tail of the container-visibility loop). Its two #150 calls arrive
  // as ORDER-RECORDING spies that delegate to the shipped implementations the
  // same page already exposes, so a deleted call site is a missing entry in
  // `order` - not a test that quietly re-does the work itself.
  const order = [];
  const page = t05RenderCallFactory({
    state: h.state,
    terminalSessions: h.sessions,
    window: {},                       // no __ptyRenderer: the shipped legacy-map fallback
    dropPendingTTYInput: (s) => { order.push("drop"); return h.api.dropPendingTTYInput(s); },
    syncTTYInputBlocker: () => { order.push("sync"); return h.api.syncTTYInputBlocker(); },
    ensureIosImeDirectInputBridge: () => {},
    setTimeout: () => 0,              // the fit/resize tail is recorded, never fired here
    console: { warn: () => {}, error: () => {}, log: () => {} },
  });
  h.connect("inst1");                 // active, dialing -> blocked
  h.connect("inst2");                 // background dial, no DOM work
  const bg = h.socket("inst2");
  bg.readyState = 1;
  bg.onopen();
  bg.onmessage({ data: JSON.stringify({ type: "ready" }) }); // its own ready enables it
  assert.equal(h.terms.inst2.textarea.disabled, false, "precondition: inst2 reached READY while background, so its helper is enabled");
  assert.equal(h.blocker.hidden, false, "and the still-active inst1 keeps the mask");
  // Switch to the already-ready session THROUGH THE SHIPPED RENDER. A ready
  // session must not be pushed back to disabled, and the mask must follow it.
  h.state.activeInst = "inst2";
  order.length = 0; h.ops.length = 0;
  page.renderTerminalSessions();
  assert.deepEqual(order, ["drop", "sync"], "the shipped call site really runs drop first, projection second (mutation M15/M28/M38 discriminator)");
  assert.deepEqual(h.ops, ["mask:hidden"], "inert on the ready session's own surface - no blur, no disable - and only the mask follows the switch");
  assert.equal(h.terms.inst2.textarea.disabled, false, "the already-ready session's helper is enabled, never permanently disabled");
  assert.equal(h.blocker.hidden, true, "and its blocker is gone");
  // Switch back to the dialed-but-not-ready instance. inst1 has been blocked
  // since its own first dial (never un-blocked), so the shipped pair is
  // INERT on its DOM surface - the same idempotency the 2 s poll depends on -
  // while the mask still follows the newly active session.
  h.state.activeInst = "inst1";
  order.length = 0; h.ops.length = 0;
  page.renderTerminalSessions();
  assert.deepEqual(order, ["drop", "sync"], "drop first, projection second, again");
  assert.deepEqual(h.ops, ["mask:visible"], "only the mask moves on an already blocked surface; no repeated blur/disable write");
  assert.equal(h.terms.inst1.textarea.disabled, true, "the newly active session really is blocked");
  assert.equal(h.blocker.hidden, false, "and masked");
  assert.equal(h.terms.inst2.textarea.disabled, false, "the now-background instance keeps its enabled helper (no DOM work for it)");
  // The steady-state reason the drop call site exists at all: the active
  // session was up, lost its transport between two renders, and NO transport
  // event ran, so the poll itself has to complete the entering order.
  h.connect("inst1");                       // the shipped redial shape
  const ws1 = h.socket("inst1");
  ws1.readyState = 1;
  ws1.onopen();
  ws1.onmessage({ data: JSON.stringify({ type: "ready" }) });
  h.terms.inst1.focus();                    // the ready path's existing focus put the surface back under the user
  assert.equal(h.terms.inst1.textarea.disabled, false, "precondition: inst1 is up - helper enabled by its own ready");
  assert.equal(h.blocker.hidden, true, "and no mask on the active ready instance");
  h.sessions.inst1.ttySocket = null;        // the poll sees: no WS
  h.sessions.inst1.ttyState = "IDLE";       // and no handshake in flight
  h.sessions.inst1.termInputBuffer = "queued";
  h.sessions.inst1.termSendTimer = 777;
  order.length = 0; h.ops.length = 0;
  page.renderTerminalSessions();
  assert.deepEqual(order, ["drop", "sync"], "the shipped order holds on the entering edge too");
  assert.deepEqual(h.ops, ["inst1:blur", "inst1:disabled:true", "mask:visible"],
    "the shipped pair completes gate -> blur -> helper disabled -> mask on the ACTIVE instance, in that order, with the mask last");
  assert.equal(h.sessions.inst1.termInputBuffer, "", "and the pending batch died with it");
  assert.equal(h.sessions.inst1.termSendTimer, null, "with its debounce timer cancelled");
  assert.equal(h.terms.inst2.textarea.disabled, false, "the background instance still gets no DOM work");
  // The vocabulary pin: this is the blocker's own copy, not a stopped banner.
  assert.equal(h.blocker.title.textContent, "Terminal connection unavailable", "the projection came from the shipped syncTTYInputBlocker");
  assert.equal(h.blocker.sub.textContent, "Input is disabled until the connection is restored.", "with the shipped English sub-line");
});

test("issue #150 T04 surfaces this blocker does not own: stopped / failed / exited, an auth-expired page and a web-kind active instance get no blur, no disabled helper and no mask - the live-PTY control still gets all three (issue #150)", () => {
  for (const [label, mutate] of [
    ["stopped", (h) => { h.state.instances[0].status = "stopped"; }],
    ["failed", (h) => { h.state.instances[0].status = "failed"; }],
    ["exited", (h) => { h.state.instances[0].status = "exited"; }],
    ["auth-expired page", (h) => { h.state.authExpired = true; }],
    ["web kind (opencode-web)", (h) => { h.state.instances[0].kind = "opencode-web"; }],
  ]) {
    const h = t04SurfaceHarness();
    mutate(h);
    // No transport at all, so the predicate really says unavailable: the only
    // thing that can stop the DOM work is the applicability guard.
    h.renderPair();
    assert.equal(h.api.isTTYInputReady(h.sessions.inst1), false, `${label}: precondition, the session IS input-unavailable`);
    assert.deepEqual(h.ops, [], `${label}: no blur, no helper disable, no mask write`);
    assert.equal(h.terms.inst1.textarea.disabled, false, `${label}: its own surface keeps its helper`);
    assert.equal(h.blocker.hidden, true, `${label}: the #150 blocker never covers it (the stopped banner / credential layer owns it)`);
  }
  const h = t04SurfaceHarness(); // control: a live PTY, the exact same pair
  h.renderPair();
  assert.deepEqual(h.ops, ["inst1:blur", "inst1:disabled:true", "mask:visible"],
    "control: the same pair on a live PTY does blur + disable + mask, so the matrix above is the applicability guard refusing, not an inert pair");
});

// The focus half, against the SHIPPED poll (the same slice
// focus_terminal_guard.test.mjs pins for its own guard), composed with the
// shipped drop and the shipped onData gate of the legacy session factory.
const t04FocusPollFactory = new Function("deps", `
  const { document, state, getActiveTerminalSession, ensureIosImeDirectInputBridge } = deps;
  let windowHasFocus = true;
  const openDialogs = new Set();
  ${sliceStatement(inlineScript(indexSource), "const INSTANCE_LIVE_STATUSES")}
  ${sliceBlock(inlineScript(indexSource), "function isInstanceLiveStatus")}
  ${sliceBlock(inlineScript(indexSource), "function focusTerminalIfPossible")}
  return { focusTerminalIfPossible };
`);

test("issue #150 T04 focus matrix: inside a blocked window the shipped focus poll (the window-focus path it rides included) never re-enables input - the helper stays disabled and the real onData gate keeps refusing (issue #150)", () => {
  // The composition is deliberately non-vacuous: a heartbeat-STALE READY
  // socket passes the poll's OWN guards (ttyState READY + a live instance) and
  // really reaches term.focus(), while #150's predicate says unavailable -
  // exactly the window where a stray focus must not unlock the input.
  const h = legacyInputHarness("running", { ttyState: "READY", stale: true });
  const ops = [];
  const textarea = recordingTextarea(ops, "helper:");
  h.session.term.textarea = textarea;
  h.session.term.focusCount = 0;
  h.session.term.focus = function () { this.focusCount += 1; };
  h.session.term.blur = () => ops.push("blur");
  h.api.dropPendingTTYInput(h.session); // the shipped cleanup, active PTY
  assert.deepEqual(ops, ["blur", "helper:disabled:true"], "precondition: the blocked window really starts with blur + a disabled helper");
  assert.equal(h.api.isTTYInputReady(h.session), false, "and the session really is input-unavailable");
  const poll = t04FocusPollFactory({
    document: { activeElement: null },
    state: { instances: [{ id: "inst1", kind: "pty", status: "running" }], activeInst: "inst1", renamingInst: false, renamingWT: false },
    getActiveTerminalSession: () => h.session,
    ensureIosImeDirectInputBridge: () => {},
  });
  poll.focusTerminalIfPossible();   // the 2 s poll AND the window-focus handler both land here
  assert.equal(h.session.term.focusCount, 1, "the poll really ran and reached session.term.focus() - the case is not passing on an early return");
  assert.equal(textarea.disabled, true, "and focus() did NOT re-enable the helper: nothing but the current WS ready / OPEN SSE enables it");
  assert.deepEqual(ops, ["blur", "helper:disabled:true"], "the focus path writes nothing on the blocked surface");
  const blocked = h.session.ttySocket.sent.length;
  h.typeNow("ls\r");                // the shipped onData gate, in the same blocked window
  assert.deepEqual(h.session.ttySocket.sent, [], "no socket write while blocked (focus never restored the gate)");
  assert.equal(h.session.termInputBuffer, "", "no buffer");
  assert.equal(h.session.termSendTimer, null, "no timer");
  assert.equal(blocked, 0, "and the socket was never touched at all");
  // Non-vacuous control: the same keystroke on a fresh stamp does ride the
  // socket, so the refusal above is #150's gate and not a dead handler.
  const ok = legacyInputHarness("running", { ttyState: "READY", stale: false });
  ok.typeNow("ls\r");
  assert.deepEqual(ok.session.ttySocket.sent, ["ls\r"], "control: a READY + OPEN + fresh socket takes the keystroke");
  // And the window-focus handler itself carries no input policy: it only flips
  // the stamp and calls the same poll.
  const src = inlineScript(indexSource);
  const handler = src.match(/window\.addEventListener\('focus', \(\) => \{[\s\S]*?\}\);/);
  assert.ok(handler, "the shipped window focus handler is still there");
  assert.match(handler[0], /windowHasFocus = true;/, "it sets the focus stamp");
  assert.match(handler[0], /focusTerminalIfPossible\(\);/, "and calls the existing poll");
  assert.doesNotMatch(handler[0], /disabled/, "it never touches the helper's disabled flag");
  assert.doesNotMatch(src.slice(src.indexOf("function focusTerminalIfPossible()"), src.indexOf("function isTerminalQueryResponse")), /disabled/,
    "focusTerminalIfPossible itself never touches the disabled flag either");
});

// --- issue #150 T05 review fixes: the call sites the earlier cases drove
// through harness-built pairs instead of the shipped code -------------------
//
// Two review rounds independently found the same class of evidence gap: the
// cases asserted the CONTRACT of the #150 call sites while calling a
// harness-built pair, so deleting the shipped call (mutations M15/M28/M38 in
// renderTerminalSessions, M18b/M18c in disconnectTTY, M33 in showAuthExpired)
// left the suite green. The factories below slice those shipped call sites
// whole and run them, with the shared #150 predicate/mask bundle sliced in as
// well so every `typeof` probe resolves to the shipped implementation.

const t05SliceSrc = inlineScript(indexSource);

// The #150 predicate + mask bundle, sliced once and reused below. A shipped
// call that reaches for isTTYInputReady / dropPendingTTYInput /
// syncTTYInputBlocker must find the SHIPPED ones in the slice scope - a stub
// would make the probe-liveness claim vacuous.
const t05PredicateSlices = [
  "const INSTANCE_LIVE_STATUSES",
  "const INSTANCE_PENDING_STATUSES",
  "const TTY_LIVENESS_STALE_MS",
].map(h => sliceStatement(t05SliceSrc, h)).join("\n") + "\n\n" + [
  "function isInstanceLiveStatus",
  "function isInstancePendingStatus",
  "function isInstanceTerminalStatus",
  "function getActiveInstance",
  "function getTerminalSession",
  "function isTTYHeartbeatStale",
  "function isTTYWsInputReady",
  "function isTTYSSEInputReady",
  "function isTTYInputReady",
  "function syncTTYInputBlocker",
  "function dropPendingTTYInput",
].map(h => sliceBlockQuoted(t05SliceSrc, h)).join("\n\n");

// F1: the shipped render call site. getTerminalSession / getActiveTerminalSession
// are sliced so `activeSession` is resolved by the shipped accessor, and the
// two #150 calls are injected as order-recording spies that delegate onward.
const t05RenderCallFactory = new Function("deps", `
  const {
    state, terminalSessions, window, dropPendingTTYInput, syncTTYInputBlocker,
    ensureIosImeDirectInputBridge, setTimeout, console,
  } = deps;
  ${["function getTerminalSession", "function getActiveTerminalSession"]
    .map(h => sliceBlockQuoted(t05SliceSrc, h)).join("\n\n")}
  ${sliceBlockQuoted(t05SliceSrc, "function renderTerminalSessions")}
  return { renderTerminalSessions, getActiveTerminalSession };
`);

// F2: the shipped teardown. disconnectTTY carries the #150 drop at its tail;
// the predicate bundle is sliced IN this scope (the #83 factory above does
// not slice it, which is exactly why an earlier probe there stayed untested).
const t05TeardownFactory = new Function("deps", `
  const {
    state, terminalSessions, window, WebSocket, EventSource, document,
    clearTimeout, clearInterval, console,
  } = deps;
  ${t05PredicateSlices}
  ${["function resetTTYOutputDecoder", "function bumpTTYGeneration",
     "function teardownTTYDecompressor", "function disconnectTTY"]
    .map(h => sliceBlockQuoted(t05SliceSrc, h)).join("\n\n")}
  return { disconnectTTY, dropPendingTTYInput, syncTTYInputBlocker, isTTYInputReady };
`);

// F3: the shipped credential entry. showAuthExpired is the only place the
// blocker is hidden once the refresh() auth guard has stopped the 2 s render
// loop, so its syncTTYInputBlocker() call is behaviour, not decoration.
const t05AuthExpiredFactory = new Function("deps", `
  const {
    state, terminalSessions, window, WebSocket, EventSource, document,
    location, loginNextPath, stopAuthPolling,
  } = deps;
  ${t05PredicateSlices}
  ${sliceBlockQuoted(t05SliceSrc, "function showAuthExpired")}
  return { showAuthExpired, syncTTYInputBlocker };
`);

test("issue #150 T05 F2 teardown (the SHIPPED disconnectTTY is sliced and run): a renderer batch already armed in _inputBuffer/_inputFlushTimer dies with the transport - the real 40 ms flush is cancelled and zero POSTs follow - and so does the legacy pair; the same armed batch POSTs when nothing tears it down (issue #150)", async () => {
  const td = t05TeardownFactory({
    state: { instances: [{ id: "inst1", kind: "pty", status: "running" }], activeInst: "inst1" },
    terminalSessions: {},
    window: {},
    WebSocket: { OPEN: 1 },
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
    document: { getElementById: () => null },
    // The renderer arms its flush timer on the real global timer (pty.js is
    // loaded against it), so the cancellation has to be the real one too.
    clearTimeout: (id) => clearTimeout(id),
    clearInterval: (id) => clearInterval(id),
    console: { warn: () => {}, error: () => {}, log: () => {} },
  });
  // An OPEN SSE is the state in which the shipped gate LEGALLY batches to
  // HTTP, so the batch under test really exists.
  const h = ptySessionHarness("running", { socket: false, ttyState: "IDLE", sse: 1 });
  h.typeNow("ls\r");
  assert.equal(h.session._inputBuffer, "ls\r", "precondition: the shipped renderer armed a pending batch");
  assert.notEqual(h.session._inputFlushTimer, null, "and its 40 ms flush timer");
  const armed = h.session._inputFlushTimer;
  const legacy = legacyInputHarness("running", { socket: false, ttyState: "IDLE", sse: 1 });
  legacy.typeNow("pwd\r");
  assert.equal(legacy.session.termInputBuffer, "pwd\r", "the legacy pair armed too (its own field names, still not merged)");
  assert.notEqual(legacy.session.termSendTimer, null, "with its own debounce timer");
  // The shipped teardown, driven on both sessions. Its #150 tail is what kills
  // the renderer pair; the legacy pair is also cleared by disconnectTTY's own
  // pre-#150 lines, which is why the renderer half is the discriminating half.
  td.disconnectTTY(h.session);
  td.disconnectTTY(legacy.session);
  assert.equal(h.session._inputBuffer, "", "the renderer batch was emptied by the shipped teardown's drop");
  assert.equal(h.session._inputFlushTimer, null, "and its flush handle unlinked");
  assert.equal(typeof armed, "object", "the armed handle is kept only so the elapsed window below can be read as a cancellation, not a field reset");
  assert.equal(legacy.session.termInputBuffer, "", "legacy buffer emptied");
  assert.equal(legacy.session.termSendTimer, null, "legacy timer unlinked");
  assert.equal(td.isTTYInputReady(h.session), false, "the session is input-unavailable after the teardown (the SSE was closed too)");
  // Past the renderer's 40 ms window: a timer that was only unlinked from the
  // field would still have fired here. This wait IS the cancellation proof.
  await new Promise(resolve => setTimeout(resolve, 90));
  assert.equal(h.posts.length, 0, "zero POST /api/instances/input once the cancelled window elapses - the armed 40 ms flush really was cancelled");
  assert.equal(legacy.posts.length, 0, "zero POST on the legacy side too");
  // Non-vacuous control: the identical armed batch, left alone, DOES post.
  const c = ptySessionHarness("running", { socket: false, ttyState: "IDLE", sse: 1 });
  c.typeNow("ls\r");
  await new Promise(resolve => setTimeout(resolve, 90));
  assert.equal(c.posts.length, 1, "control: nothing cancelled it, so the flush fired");
  assert.equal(JSON.parse(c.posts[0].opts.body).input, "ls\r", "and the batch is exactly the buffered keystroke");
  const cl = legacyInputHarness("running", { socket: false, ttyState: "IDLE", sse: 1 });
  cl.typeNow("pwd\r");
  await new Promise(resolve => setTimeout(resolve, 90));
  assert.equal(cl.posts.length, 1, "control: same for the legacy debounce");
});

test("issue #150 T05 F3 credential-layer wiring (the SHIPPED showAuthExpired is sliced and run): the auth-expiry entry hides the local blocker itself, so a stopped 2 s render loop cannot leave it up (issue #150)", () => {
  const h = t04SurfaceHarness();
  h.connect("inst1");                        // active PTY, dialing -> blocker up
  assert.equal(h.blocker.hidden, false, "precondition: the local blocker is up");
  const overlay = { style: {}, querySelector: () => null };
  const auth = t05AuthExpiredFactory({
    state: h.state,
    terminalSessions: h.sessions,
    window: {},
    WebSocket: { OPEN: 1 },
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
    document: {
      getElementById: (id) => (id === "connection-overlay" ? overlay : id === "tty-input-blocker" ? h.blocker : null),
      querySelectorAll: () => [],           // no open <dialog> in this page
    },
    location: { pathname: "/t/inst1", search: "" },
    loginNextPath: () => "/t/inst1",
    stopAuthPolling: () => {},
  });
  auth.showAuthExpired(false);
  assert.equal(h.state.authExpired, true, "the one-way credential latch latched");
  assert.equal(overlay.style.display, "flex", "the #137 overlay took the screen");
  assert.equal(h.blocker.hidden, true, "and the shipped showAuthExpired hid the local blocker by itself");
  assert.deepEqual(h.ops.slice(-1), ["mask:hidden"], "the sync ran INSIDE the auth entry - the last DOM write of the revoke path is the mask, not the helper (M33 discriminator)");
  assert.ok(!h.ops.slice(1).some(o => o.startsWith("inst1:disabled:false")), "hiding the blocker never re-enabled the helper: the credential layer owns the screen, input stays blocked");
  // Source anchor for the same wiring: the probe and its call, in the shipped
  // body (a deleted call makes the behavioural assertions above fail too; this
  // one keeps the reason attributable).
  const authBody = sliceBlockQuoted(t05SliceSrc, "function showAuthExpired");
  assert.match(authBody, /if \(typeof syncTTYInputBlocker === "function"\) syncTTYInputBlocker\(\);/,
    "showAuthExpired still carries the guarded blocker sync as its last act");
  assert.ok(authBody.indexOf("stopAuthPolling()") < authBody.indexOf("syncTTYInputBlocker()"),
    "and it runs after the polling stop, i.e. after the render loop is known dead");
});

test("issue #150 review P1: auth expiry closes the shared gate before any blur-emitted focus report; teardown still blurs but sends nothing", () => {
  // xterm's _handleTextAreaBlur() emits a focus-report sequence when DECSET
  // 1004 is enabled. This control proves that the blur path really can reach
  // the socket while the shared gate is open.
  const open = ptySessionHarness("running", { ttyState: "READY" });
  const openSocket = open.session.ttySocket;
  open.session.term.blur = () => open.emitData("\x1b[O");
  open.session.term.blur();
  assert.deepEqual(openSocket.sent, ["\x1b[O"],
    "control: the blur-emitted focus report reaches a READY/OPEN/fresh socket while input is allowed");

  const h = ptySessionHarness("running", { ttyState: "READY" });
  const socket = h.session.ttySocket;
  let blurCalls = 0;
  h.session.term.blur = () => { blurCalls += 1; h.emitData("\x1b[O"); };
  h.window.state.authExpired = true;
  assert.equal(h.api.isTTYInputReady(h.session), false,
    "authExpired closes the shared predicate even with a READY/OPEN/fresh socket");
  h.emitData("\x1b[O");
  assert.deepEqual(socket.sent, [], "the focus report is rejected before the teardown even starts");

  const td = t05TeardownFactory({
    state: h.window.state,
    terminalSessions: {},
    window: h.window,
    WebSocket: { OPEN: 1 },
    EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
    document: { getElementById: (id) => (id === "tty-input-blocker" ? makeTTYBlocker() : null) },
    clearTimeout: (id) => clearTimeout(id),
    clearInterval: (id) => clearInterval(id),
    console: { warn: () => {}, error: () => {}, log: () => {} },
  });
  td.disconnectTTY(h.session);
  assert.equal(blurCalls, 1, "the active terminal still receives the existing blur during auth teardown");
  assert.deepEqual(socket.sent, [], "and the blur-triggered focus report never reaches the old socket");
});

test("issue #150 review P2: first PTY activation immediately runs drop + blocker sync on the newly created session (pending and live)", () => {
  const makeFirstActivation = (status) => {
    const termContainer = { appendChild() {}, style: {}, dataset: {} };
    const host = { appendChild() {}, style: {}, dataset: {} };
    const blocker = makeTTYBlocker();
    const document = {
      getElementById: (id) => id === "terminal-container" ? termContainer
        : id === "tty-input-blocker" ? blocker : null,
      createElement: () => host,
    };
    const h = ptyHarness({ doc: document });
    h.window.Terminal = class {
      constructor() { this.cols = 80; this.rows = 24; this.options = {}; this.textarea = { disabled: false }; }
      loadAddon() {}
      open() {}
      resize() {}
      onData() { return { dispose() {} }; }
      blur() {}
      focus() {}
      write() {}
      dispose() {}
    };
    h.window.state.instances = [{ id: "A", kind: "pty", status }];
    h.window.state.activeInst = "A";
    const sync = new Function("deps", `
      const { state, terminalSessions, window, document, WebSocket, EventSource } = deps;
      ${t05PredicateSlices}
      return { dropPendingTTYInput, syncTTYInputBlocker, isTTYInputReady };
    `)({
      state: h.window.state,
      terminalSessions: {},
      window: h.window,
      document,
      WebSocket: { OPEN: 1 },
      EventSource: { CONNECTING: 0, OPEN: 1, CLOSED: 2 },
    });
    h.window.dropPendingTTYInput = sync.dropPendingTTYInput;
    h.window.syncTTYInputBlocker = sync.syncTTYInputBlocker;
    // The render projection that ran before the renderer created the session:
    // a missing session reads as not input-ready, so the blocker is already up.
    sync.syncTTYInputBlocker();
    assert.equal(blocker.hidden, false, `${status}: the pre-session render projection already shows the blocker`);
    blocker.hidden = true; // reset so activate must project it again itself
    h.renderer.activate({ id: "A" }, termContainer);
    return { h, blocker, sync };
  };

  for (const [status, expectedTitle, expectedSub, expectLoadLog] of [
    ["starting", "Terminal connecting", "Input is unavailable until the connection is ready.", false],
    ["running", "Terminal connection unavailable", "Input is disabled until the connection is restored.", true],
  ]) {
    const { h, blocker } = makeFirstActivation(status);
    const session = h.renderer.getSession("A");
    assert.ok(session, `${status}: activate created the session`);
    assert.equal(blocker.hidden, false, `${status}: activate re-projects the blocker immediately`);
    assert.equal(blocker.title.textContent, expectedTitle, `${status}: the copy follows the pending/live status`);
    assert.equal(blocker.sub.textContent, expectedSub, `${status}: and the sub-line follows the same status`);
    assert.equal(session.term.textarea.disabled, true, `${status}: the new helper textarea is disabled immediately`);
    assert.equal(h.calls.loadLog.length, expectLoadLog ? 1 : 0,
      `${status}: pending still returns without a replay; live schedules its existing loadLog path`);
  }

  // Parity for the legacy/no-renderer activation branch: the same drop + sync
  // sits after its ensureTerminalSession work.
  const selectSrc = sliceBlockQuoted(t05SliceSrc, "function selectInstance");
  assert.match(selectSrc, /dropPendingTTYInput\(getActiveTerminalSession\(\)\)[\s\S]*syncTTYInputBlocker\(\)/,
    "the selectInstance fallback carries the matching drop + blocker sync");
});
