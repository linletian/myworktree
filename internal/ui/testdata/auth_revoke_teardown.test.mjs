// Behavioural tests for issue #143 T22: the client-side primitive that shuts
// EVERY local transport down once the credential is proven dead.
//
// The primitive is `teardownAllTransportsOnAuthRevoke()` in the shipped
// index.html. Its contract, in this exact order:
//
//   1. latch `state.authExpired` (the sticky #137 flag every dial path reads);
//   2. stop the pollers / forbid new dials (the existing stopAuthPolling);
//   3. tear down EVERY terminal session — active tab and hidden tabs — with
//      the existing disconnectTTY, plus the session-reachable timers that
//      disconnectTTY does not reach;
//   4. show the existing #137 overlay (showAuthExpired), no new visuals.
//
// As in the other frontend suites these tests hold NO copy of the logic: the
// functions are SLICED out of the served index.html at runtime and evaluated
// against stubbed browser state, so a drift between these anchors and the page
// fails loudly at slice time instead of passing against a stale duplicate.
//
// Two cases are deliberately NOT "did you clear the variable" checks.
// `connectTimeout`, `handshakeTimeout`, the ttyStateCheckInterval tick and
// startSSE's anonymous `es.onerror` retry are closure-LOCAL to a
// connectTTY/startSSE call, so this card must not restructure connectTTY to
// clear them (PLAN 5.D.2). What is pinned is the claim that survives: those
// callbacks can only RE-DIAL through connectTTY/startSSE, and both entries
// bail at their first line once the latch is set. So the cases run the REAL
// callback bodies after the revoke and count transports actually created — a
// real EventSource for startSSE, a counted dial for connectTTY sliced up to
// its guard — zero after the latch, with a live control before it.
//
// Run: node --test testdata/auth_revoke_teardown.test.mjs
// (also wired into auth_revoke_teardown_test.go for `go test`).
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

// The arrow callback a closure-local timer was handed, brace-matched, so the
// harness can fire it long after the connect that scheduled it.
function sliceArrowAfter(src, anchor) {
  const a = src.indexOf(anchor);
  assert.notEqual(a, -1, `anchor ${JSON.stringify(anchor)} is gone from the served source`);
  const arrow = src.indexOf("() => {", a);
  assert.notEqual(arrow, -1, `${JSON.stringify(anchor)} is no longer followed by an arrow callback`);
  return sliceBlock(src, src.slice(arrow));
}

const script = inlineScript(indexSource);
const AUTH_POLL_TIMERS = { poll: 11, diverge: 22, gitChanges: 33, alerts: 44, monitor: 55 };
const LATCH_GUARD = "if (state.authExpired === true) return;";
assert.ok(script.includes("const CURSOR_FOLLOW_LIVE_END = -2"), "the SSE cursor sentinel moved");

function fakeSocket(id) {
  const s = {
    id,
    readyState: 1,
    closed: 0,
    oncloseFired: 0,
    onopen: null,
    onmessage: null,
    onerror: null,
    onclose: null,
    close() {
      s.closed++;
      s.readyState = 3;
      if (typeof s.onclose === "function") {
        s.oncloseFired++;
        s.onclose({ code: 1006 });
      }
    },
  };
  // Standing callback: if a teardown ever closes a socket without detaching
  // it first, this records the re-entry a real onclose would turn into a
  // backoff reconnect.
  s.onclose = () => { s.armReconnectAttempts = (s.armReconnectAttempts || 0) + 1; };
  return s;
}

function makeSession(id, h) {
  return {
    id,
    ttyState: "READY",
    term: { blur() {}, write() {}, dispose() {} },
    ttySocket: fakeSocket(id),
    logStream: { closed: 0, close() { this.closed++; } },
    ttyStateCheckInterval: h.intervalId(),
    ttyLivenessTimer: h.intervalId(),
    termSendTimer: h.timeoutId(),
    ttyReconnectTimer: h.timeoutId(),
    ttyResizeTrailingTimer: h.timeoutId(),
    pendingTTYResize: { cols: 80, rows: 24 },
    lastSentTTYResize: "80x24",
    termInputBuffer: "queued",
    _inputFlushTimer: h.timeoutId(),
    _inputBuffer: "typed-but-unposted",
    iosImeReconcileTimer: h.timeoutId(),
    iosImeFailsafeTimer: h.timeoutId(),
    loadLogController: { aborted: 0, abort() { this.aborted++; h.order.push("abort:" + id); } },
  };
}

// connectTTY is ~600 lines and everything past its prologue opens a socket,
// so the dial is sliced UP TO the latch guard and only that is executed:
// reaching the injected `dial(session)` means the dial proceeded.
function guardedDialFactory(header) {
  const start = script.indexOf(header);
  assert.notEqual(start, -1, `${JSON.stringify(header)} is gone from the served source`);
  const gi = script.indexOf(LATCH_GUARD, start);
  assert.notEqual(gi, -1, `${header} no longer carries the auth latch guard`);
  assert.ok(gi - start < 700, `${header}'s latch guard must sit in the prologue, found at +${gi - start}`);
  const name = header.split("(")[0].replace("function ", "");
  return new Function("state", "dial", script.slice(start, gi + LATCH_GUARD.length) + "\n  dial(session);\n}\nreturn " + name + ";");
}

function makeHarness({ renderer = null, legacySessions = {}, pathname = "/worktrees/wt-1", search = "?token=stale&tab=term" } = {}) {
  const order = [];
  const eventSources = [];
  const dials = [];
  const pending = [];
  const statuses = [];
  const logs = [];
  let fixtureSeq = 1000;
  let liveSeq = 5000;

  const title = { textContent: "" };
  const sub = { textContent: "" };
  const overlay = {
    style: { display: "none" },
    querySelector: (sel) => (sel === ".conn-title" ? title : sel === ".conn-sub" ? sub : null),
  };
  const action = { style: { display: "none" }, href: "/login" };
  const document = {
    getElementById: (id) => {
      if (id === "connection-overlay") { order.push("overlay"); return overlay; }
      if (id === "conn-login") return action;
      return null;
    },
  };

  const state = { instances: [{ id: "inst-a", status: "running" }, { id: "inst-b", status: "running" }], activeInst: "inst-a" };
  let latched = false;
  Object.defineProperty(state, "authExpired", {
    get: () => latched,
    set: (v) => { if (v === true && !latched) order.push("latch"); latched = v; },
    enumerable: true,
  });

  const h = {
    order, eventSources, dials, pending, statuses, logs, state, overlay, action, title, sub,
    intervalId: () => ++fixtureSeq,
    timeoutId: () => ++fixtureSeq,
    fire: (id) => {
      const i = pending.findIndex((p) => p.id === id);
      assert.notEqual(i, -1, `no pending timer with id ${id}`);
      const item = pending.splice(i, 1)[0];
      item.cb();
      return item.ms;
    },
    fireLast: () => {
      const item = pending.pop();
      assert.ok(item, "no pending timer to fire");
      item.cb();
      return item;
    },
  };

  const factory = new Function("deps", `
  const {
    document, location, state, console, window, pending, liveSeq, connectTTY,
    markPollerStop, resetTTYOutputDecoder, updateStatus,
    writeSanitizedTerminalOutput, EventSource, terminalSessions,
  } = deps;
  let pollTimer = deps.timers.poll;
  let divergeTimer = deps.timers.diverge;
  let gitChangesTimer = deps.timers.gitChanges;
  let monitorAlertsTimer = deps.timers.alerts;
  let monitorTimer = deps.timers.monitor;
  const cleared = [];
  const TTY_RECONNECT_BASE_MS = 1000;
  const TTY_RECONNECT_CAP_MS = 8000;
  const TTY_RECONNECT_CAP_MS_HIDDEN = 30000;
  const CURSOR_UNKNOWN = -1;
  const CURSOR_FOLLOW_LIVE_END = -2;
  const token = null;
  function clearInterval(id) { cleared.push(id); markPollerStop(id); }
  function clearTimeout(id) { cleared.push(id); }
  function setTimeout(cb, ms) { const id = ++liveSeq.value; pending.push({ id, cb, ms }); return id; }
  ${sliceBlock(script, "function loginNextPath(")}
  ${sliceBlock(script, "function stopAuthPolling(")}
  ${sliceBlock(script, "function showAuthExpired(")}
  ${sliceBlock(script, "function bumpTTYGeneration(")}
  ${sliceBlock(script, "function teardownTTYDecompressor(")}
  ${sliceBlock(script, "function disconnectTTY(")}
  ${sliceBlock(script, "function ttyReconnectDelayMs(")}
  ${sliceBlock(script, "function armTTYBackoffReconnect(")}
  ${sliceBlock(script, "function terminalSessionsForAuthTeardown(")}
  ${sliceBlock(script, "function clearAuthTeardownSessionTimers(")}
  ${sliceBlock(script, "function teardownAllTransportsOnAuthRevoke(")}
  ${sliceBlock(script, "function startSSE(")}
  return {
    teardown: teardownAllTransportsOnAuthRevoke,
    startSSE,
    connectTTY,
    armTTYBackoffReconnect,
    clearAuthTeardownSessionTimers,
    clearedHandles: () => cleared.slice(),
    authExpired: () => state.authExpired,
    tornDown: () => state.authTransportsTornDown,
    timers: () => ({ pollTimer, divergeTimer, gitChangesTimer, monitorAlertsTimer, monitorTimer }),
    state,
  };
`);

  const liveSeqRef = { value: liveSeq };
  const buildConnectTTY = guardedDialFactory("function connectTTY(session) {");
  const dialConnectTTY = buildConnectTTY(state, (session) => dials.push("connectTTY:" + session.id));
  const api = factory({
    document,
    location: { pathname, search },
    state,
    console: { error: (e) => logs.push(String(e)), warn: (e) => logs.push(String(e)) },
    window: { state, __ptyRenderer: renderer },
    connectTTY: dialConnectTTY,
    pending,
    liveSeq: liveSeqRef,
    // Poll ids are the 11..55 range below; session timers are >= 1001, so
    // the marker only fires for the pollers stopAuthPolling owns.
    markPollerStop: (id) => { if (Object.values(AUTH_POLL_TIMERS).includes(id) && !order.includes("stopPolling")) order.push("stopPolling"); },
    // First call inside disconnectTTY: the per-session teardown marker.
    resetTTYOutputDecoder: (session) => { order.push("disconnect:" + session.id); session.ttyOutputDecoder = null; },
    updateStatus: (m) => statuses.push(m),
    writeSanitizedTerminalOutput: () => 0,
    EventSource: function FakeEventSource(url) {
      const es = this;
      es.url = url;
      es.closed = 0;
      es.onerror = null;
      es.onmessage = null;
      es.addEventListener = function () {};
      es.close = function () { es.closed++; };
      eventSources.push(es);
    },
    terminalSessions: legacySessions,
    timers: AUTH_POLL_TIMERS,
  });
  h.api = api;
  h.sessions = legacySessions;
  return h;
}

// --- 1. the fixed order, across several sessions --------------------------

test("issue #143 T22: the revoke entry latches, stops dialling, tears every session down, then shows the existing overlay", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  legacy["inst-a"] = makeSession("inst-a", h);
  legacy["inst-b"] = makeSession("inst-b", h);

  const streams = { "inst-a": legacy["inst-a"].logStream, "inst-b": legacy["inst-b"].logStream };
  assert.equal(h.api.teardown(), true);

  // The whole observable sequence. "overlay" is the first
  // getElementById("connection-overlay") after the revoke, so its position
  // pins step 4 last; "stopPolling" sits between the latch and the sessions.
  assert.deepEqual(h.order, ["latch", "stopPolling", "disconnect:inst-a", "abort:inst-a", "disconnect:inst-b", "abort:inst-b", "overlay"],
    "abort is the in-flight log replay, cleared per session right after its disconnectTTY");

  for (const id of ["inst-a", "inst-b"]) {
    const s = legacy[id];
    assert.equal(s.ttySocket, null, `${id}: the WS reference is gone`);
    assert.equal(streams[id].closed, 1, `${id}: the EventSource was closed, not just dropped`);
    assert.equal(s.ttyState, "DISCONNECTING", `${id}: disconnectTTY ran`);
    assert.equal(s.termInputBuffer, "");
  }

  assert.equal(h.overlay.style.display, "flex");
  assert.equal(h.title.textContent, "Session expired", "revoked, not rate-limited");
  assert.equal(h.action.style.display, "");
  assert.equal(h.action.href, "/login?next=" + encodeURIComponent("/worktrees/wt-1?tab=term"), "the existing token-free #137 action");

  assert.deepEqual(h.api.clearedHandles().slice(0, 5), [11, 22, 33, 44, 55], "the five pollers, first and in order");
  assert.deepEqual(
    h.api.timers(),
    { pollTimer: null, divergeTimer: null, gitChangesTimer: null, monitorAlertsTimer: null, monitorTimer: null },
    "handles nulled, so a later tick cannot resurrect a poller",
  );
});

// --- 2. hidden sessions too, whoever owns them ----------------------------

test("issue #143 T22: the renderer's sessions are covered, not just the active tab or the legacy map", () => {
  const owned = [];
  const renderer = { allSessions: () => owned.slice() };
  const legacy = {};
  const h = makeHarness({ renderer, legacySessions: legacy });
  owned.push(makeSession("inst-a", h));
  owned.push(makeSession("inst-b", h));
  owned.push(makeSession("inst-hidden", h));

  h.api.teardown();

  assert.deepEqual(h.order, ["latch", "stopPolling", "disconnect:inst-a", "abort:inst-a", "disconnect:inst-b", "abort:inst-b", "disconnect:inst-hidden", "abort:inst-hidden", "overlay"]);
  assert.ok(owned.every((s) => s.ttySocket === null && s.ttyState === "DISCONNECTING"));
});

// --- 3. idempotence --------------------------------------------------------

test("issue #143 T22: a repeat revoke is a no-op — no second teardown, no second overlay", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  legacy["inst-a"] = makeSession("inst-a", h);

  const ws = legacy["inst-a"].ttySocket;
  assert.equal(h.api.teardown(), true, "the first call does the work");
  const orderAfter = h.order.slice();
  const clearedAfter = h.api.clearedHandles();

  assert.equal(h.api.teardown(), false, "a repeat call reports nothing was done");
  assert.equal(h.api.teardown(), false);

  assert.deepEqual(h.order, orderAfter, "no extra poller stop, session teardown or overlay paint");
  assert.deepEqual(h.api.clearedHandles(), clearedAfter, "no second clear of anything");
  assert.equal(ws.closed, 1, "the socket was closed exactly once");
  assert.equal(legacy["inst-a"].ttyState, "DISCONNECTING");
  assert.equal(h.api.authExpired(), true);
  assert.equal(h.api.tornDown(), true, "the teardown latch is separate from the credential latch");
});

test("issue #143 T22: when the #137 poll latched first, the transports still come down exactly once", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  legacy["inst-a"] = makeSession("inst-a", h);

  // The poll's 401 path latches the credential without touching transports —
  // which is exactly why the teardown needs its own once-only latch.
  h.api.state.authExpired = true;
  const mark = h.order.length;

  assert.equal(h.api.teardown(), true, "authExpired alone cannot mean the transports are closed");
  assert.deepEqual(h.order.slice(mark), ["stopPolling", "disconnect:inst-a", "abort:inst-a", "overlay"]);
  assert.equal(legacy["inst-a"].ttySocket, null);
  assert.equal(h.api.teardown(), false, "and it still runs only once");
});

// --- 4. every session-reachable timer dies -------------------------------

test("issue #143 T22: reconnect, liveness, input and resize timers are all disarmed", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  const s = legacy["inst-a"] = makeSession("inst-a", h);
  const fields = ["ttyStateCheckInterval", "ttyLivenessTimer", "termSendTimer", "ttyReconnectTimer", "ttyResizeTrailingTimer", "_inputFlushTimer", "iosImeReconcileTimer", "iosImeFailsafeTimer"];
  const armed = fields.map((f) => s[f]);
  assert.ok(armed.every((v) => typeof v === "number" && v > 0), "fixture: every timer is armed");

  h.api.teardown();

  for (const f of fields) assert.equal(s[f], null, `${f} was not disarmed`);
  assert.deepEqual(armed.filter((id) => !h.api.clearedHandles().includes(id)), [], "every armed timer was handed to clearTimeout/clearInterval");
  assert.equal(s._inputBuffer, "", "keystrokes buffered for the renderer's input POST are dropped");
  assert.equal(s.pendingTTYResize, null);
  assert.equal(s.lastSentTTYResize, null);
  assert.equal(s.loadLogController, null, "the in-flight log replay was aborted");
});

// --- 5. no recursion through onclose --------------------------------------

test("issue #143 T22: the closed socket never re-enters onclose, so teardown cannot resurrect a transport", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  const s = legacy["inst-a"] = makeSession("inst-a", h);
  const ws = s.ttySocket;
  assert.equal(typeof ws.onclose, "function", "fixture: a live socket always has an onclose");

  h.api.teardown();

  assert.equal(ws.closed, 1, "the socket was closed");
  assert.equal(ws.oncloseFired, 0, "onclose was detached BEFORE close, so nothing re-entered it");
  assert.equal(ws.onclose, null);
  assert.equal(ws.onmessage, null);
  assert.equal(ws.onopen, null);
  assert.equal(ws.onerror, null);
  assert.ok(!ws.armReconnectAttempts, "no backoff reconnect was armed by a teardown-induced close");
  assert.equal(s.ttyReconnectTimer, null);
  assert.equal(h.pending.length, 0, "the revoke scheduled nothing");
});

// --- 6. closure-local timers: intercepted by the latch, not cleared -----

test("issue #143 T22: connectTTY's closure timers cannot rebuild a transport once the latch is set", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  const s = legacy["inst-a"] = makeSession("inst-a", h);

  const tick = new Function("session", "connectTTY", "setTimeout", "clearInterval", "console", "retries", "maxRetries",
    "return " + sliceArrowAfter(script, "session.ttyStateCheckInterval = setInterval(") + ";");
  const handshakeArm = new Function("session", "ws", "state", "id", "updateStatus", "startSSE", "setTimeout", "console",
    "return " + sliceArrowAfter(script, "handshakeTimeout = setTimeout(") + ";");

  // Control, before any revoke: both deferred callbacks do reach a dial.
  const c = makeHarness({ legacySessions: {} });
  const cs = c.sessions["inst-a"] = makeSession("inst-a", c);
  cs.ttyState = "HANDSHAKING";
  const cScheduled = [];
  tick(cs, c.api.connectTTY, (cb) => { cScheduled.push(cb); return 1; }, () => {}, console, 10, 10)();
  cScheduled.forEach((cb) => cb());
  assert.deepEqual(c.dials, ["connectTTY:inst-a"], "control: the state-check tick dials while the credential is alive [sched=" + cScheduled.length + " fn=" + typeof c.api.connectTTY + " ttyState=" + cs.ttyState + "]");
  const cDeferred = [];
  handshakeArm(cs, cs.ttySocket, c.state, "inst-a", (m) => c.statuses.push(m), c.api.startSSE, (cb, ms) => { cDeferred.push({ cb, ms }); return 1; }, console)();
  assert.equal(cs.ttySocket.closed, 1, "control: the handshake arm closes its own dead socket");
  assert.equal(cDeferred.length, 1, "control: and defers an SSE dial by 500ms");
  assert.equal(cDeferred[0].ms, 500);
  cDeferred[0].cb();
  assert.equal(c.eventSources.length, 1, "control: that deferred callback does open SSE");

  // After the revoke the same callbacks fire and build nothing.
  h.api.teardown();
  assert.equal(s.ttySocket, null, "step 3 nulled the socket the timeout identity checks read");

  const after = [];
  tick(s, h.api.connectTTY, (cb) => { after.push(cb); return 2; }, () => {}, console, 10, 10)();
  assert.deepEqual(h.dials, [], "the deferred connectTTY was stopped by the latch guard");

  const ws = fakeSocket("ghost");
  const deferred = [];
  handshakeArm(s, ws, h.state, s.id, (m) => h.statuses.push(m), h.api.startSSE, (cb, ms) => { deferred.push({ cb, ms }); return 3; }, console)();
  deferred.forEach((p) => p.cb());
  assert.equal(ws.closed, 0, "the arm's own session.ttySocket === ws identity check no longer matches");
  assert.equal(h.eventSources.length, 0, "and startSSE opened no stream — it bails at the latch guard");
  assert.deepEqual(h.dials, []);
});

test("issue #143 T22: startSSE and its anonymous onerror retry open no EventSource after the revoke", () => {
  const legacy = {};
  const h = makeHarness({ legacySessions: legacy });
  const s = legacy["inst-a"] = makeSession("inst-a", h);
  h.state.activeInst = "inst-a";

  // Control: alive, the shipped startSSE opens the stream and its onerror
  // retry re-dials — the semantics PLAN 2.4 requires to stay intact.
  const control = makeHarness({ legacySessions: {} });
  const cs = control.sessions["inst-a"] = makeSession("inst-a", control);
  control.state.activeInst = "inst-a";
  control.api.startSSE(cs);
  const ces = cs.logStream;
  assert.ok(ces, "control: a live credential gets a stream");
  assert.equal(ces.url, "/api/instances/log/stream?id=inst-a&preamble=1");
  assert.equal(control.eventSources.length, 1);
  const cQueue = [];
  retryArrowWith(ces, cQueue, control.api.startSSE, cs)();
  assert.equal(ces.closed, 1, "the retry closes the failed stream");
  cQueue.forEach((p) => p.cb());
  assert.equal(control.eventSources.length, 2, "control: the anonymous retry re-dials while the credential is alive");

  // The revoke, then every retry the closures still hold.
  const live = s.logStream;
  h.api.teardown();
  assert.equal(live.closed, 1, "the revoke closed the live stream");
  const queue = [];
  retryArrowWith(live, queue, h.api.startSSE, s)();
  assert.equal(live.closed, 2, "a late onerror still closes its own stream");
  assert.equal(queue.length, 1, "the 2000ms retry is still scheduled");
  assert.equal(queue[0].ms, 2000);
  queue[0].cb();
  assert.equal(h.eventSources.length, 0, "and it opened nothing — startSSE bails at the latch guard");
  assert.equal(s.logStream, null, "the revoke nulled the transport reference");

  // A queued backoff reconnect is intercepted the same way.
  h.api.armTTYBackoffReconnect(s);
  assert.ok(s.ttyReconnectTimer, "the backoff helper itself has no latch — the dial entry carries it");
  assert.equal(h.fireLast().ms > 0, true, "the queued reconnect timer fires");
  assert.deepEqual(h.dials, [], "connectTTY's guard turned it into nothing");
  assert.equal(h.eventSources.length, 0);
});

function retryArrowWith(es, queue, startSSE, session) {
  return new Function("es", "setTimeout", "startSSE", "session",
    "return " + sliceArrowAfter(script, "es.onerror = ") + ";")(es, (cb, ms) => { queue.push({ cb, ms }); return 7; }, startSSE, session);
}

// --- 7. the source-level inventory the card demands ----------------------

test("issue #143 T22: source anchors — the closure-local timer inventory and the reuse of #137", () => {
  const count = (src, needle) => src.split(needle).length - 1;

  const connectBody = sliceBlock(script, "function connectTTY(session) {");
  const sseBody = sliceBlock(script, "function startSSE(session) {");
  assert.match(connectBody, /let connectTimeout = setTimeout\(/, "connectTimeout is still closure-local");
  assert.match(connectBody, /handshakeTimeout = setTimeout\(/, "handshakeTimeout is still closure-local");
  assert.match(connectBody, /setTimeout\(\(\) => startSSE\(session\), 500\)/, "the handshake arm's deferred SSE dial");
  assert.match(connectBody, /session\.ttyStateCheckInterval = setInterval\(/, "the state-check interval");
  assert.match(connectBody, /setTimeout\(\(\) => connectTTY\(session\), 50\)/, "its deferred reconnects");
  assert.match(sseBody, /es\.onerror = \(\) => \{ es\.close\(\); setTimeout\(\(\) => startSSE\(session\), 2000\); \};/, "startSSE's anonymous retry");
  assert.equal(count(sseBody, "new EventSource("), 1, "startSSE remains the only place that constructs the stream");
  assert.equal(count(connectBody, LATCH_GUARD), 1, "connectTTY was not restructured, and its guard stands");
  assert.equal(count(sseBody, LATCH_GUARD), 1);

  // F1: nothing that CREATES a transport may sit above the latch guard. A
  // socket built before the guard would make the guard — and every
  // intercepted-retry case above it — decorative, so the guard's position is
  // pinned against the constructors, per dial, on the sliced body.
  for (const [header, label, primary, constructors] of [
    ["function connectTTY(session) {", "connectTTY", "new WebSocket(", ["new WebSocket(", "new EventSource(", "fetch(", "api("]],
    ["function startSSE(session) {", "startSSE", "new EventSource(", ["new EventSource(", "new WebSocket(", "fetch(", "api("]],
  ]) {
    assert.equal(count(script, header), 1, `${header} must remain a unique anchor`);
    const body = sliceBlock(script, header);
    const guardAt = body.indexOf(LATCH_GUARD);
    assert.notEqual(guardAt, -1, `${label} has no latch guard`);
    const prefix = body.slice(0, guardAt);
    for (const ctor of constructors) {
      assert.equal(prefix.split(ctor).length - 1, 0, `${label}: ${ctor} sits before the latch guard — the guard would arrive too late`);
    }
    assert.ok(body.indexOf(primary, guardAt) > guardAt, `${label}: ${primary} must come after the guard, otherwise this check is vacuous`);
  }

  const entry = sliceBlock(script, "function teardownAllTransportsOnAuthRevoke(");
  assert.match(entry, /state\.authExpired = true;/);
  assert.ok(entry.indexOf("state.authExpired = true;") < entry.indexOf("state.authTransportsTornDown === true"), "the credential latch lands before the once-only guard");
  assert.ok(entry.indexOf("stopAuthPolling();") < entry.indexOf("terminalSessionsForAuthTeardown()"), "pollers stop before sessions are torn down");
  assert.ok(entry.indexOf("disconnectTTY(session);") < entry.indexOf("showAuthExpired(false);"), "sessions go down before the overlay");
  assert.equal(count(script, "function teardownAllTransportsOnAuthRevoke("), 1, "exactly one revoke entry");
  assert.equal(count(script, "function disconnectTTY("), 1, "and exactly one teardown to reuse");

  // No new visual state: the same overlay, title/sub/action nodes as #137.
  assert.equal(count(indexSource, 'id="connection-overlay"'), 1);
  assert.equal(count(indexSource, 'id="conn-login"'), 1);
});
