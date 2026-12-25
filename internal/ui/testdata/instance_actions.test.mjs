// Behavioral tests for instance action buttons driven by instance status
// (issue #176): Restart / Stop / Delete visibility follows the polled
// status, handlers re-verify the captured id before any request, a per-id
// in-flight lock de-duplicates same-instance clicks, and a hidden focused
// button falls back to the pending state text, then the active tab, then
// blur.
//
// The functions are sliced whole out of the shipped index.html and run
// against a stubbed DOM/api, so assertions run against shipped code rather
// than a copy (same arrangement as web_delete_autoselect.test.mjs).
// Run: node --test testdata/instance_actions.test.mjs (also wired into
// terminal_status_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");
const inlineScript = indexSource.slice(
  indexSource.lastIndexOf("<script>") + "<script>".length,
  indexSource.indexOf("</script>", indexSource.lastIndexOf("<script>")),
);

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

function sliceStatement(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  const end = src.indexOf(";", start);
  assert.notEqual(end, -1, `no statement terminator after ${JSON.stringify(header)}`);
  return src.slice(start, end + 1);
}

// escapeHtml's replacement strings contain ';' (e.g. "&amp;"), so the
// first-semicolon rule above truncates it; slice to the closing '");'.
function sliceEscapeHtml(src) {
  const start = src.indexOf("const escapeHtml");
  assert.notEqual(start, -1, 'source no longer contains "const escapeHtml"');
  const end = src.indexOf('");', src.indexOf("&#39;", start));
  assert.notEqual(end, -1, "no escapeHtml terminator found");
  return src.slice(start, end + 3);
}

// --- harness ------------------------------------------------------------------

function createHarness(options = {}) {
  const document = { activeElement: null, getElementById: (id) => els[id] || null };
  // A fresh .tab.active node, as a browser creates when renderTabs assigns
  // container.innerHTML: a new object each time, never the pre-render node.
  function makeTabStub() {
    const tab = {
      tabIndex: 0, focusCalls: 0, blurCalls: 0, _classes: new Set(["tab", "active"]),
    };
    tab.classList = {
      add: (c) => tab._classes.add(c),
      remove: (c) => tab._classes.delete(c),
      contains: (c) => tab._classes.has(c),
    };
    tab.focus = (opts) => { tab.focusCalls++; tab._focusOpts = opts; document.activeElement = tab; };
    tab.blur = () => { tab.blurCalls++; if (document.activeElement === tab) document.activeElement = null; };
    return tab;
  }
  function makeEl(id) {
    const el = {
      id, hidden: false, disabled: false, style: {}, textContent: "",
      tabIndex: 0, _classes: new Set(), _attrs: {},
      focusCalls: 0, blurCalls: 0, _activeTab: null,
    };
    // Model innerHTML replacement on #tabs-container: assigning new HTML
    // destroys the old tab nodes and parses a fresh .tab.active node.
    let innerHTMLValue = "";
    Object.defineProperty(el, "innerHTML", {
      get: () => innerHTMLValue,
      set: (v) => {
        innerHTMLValue = v;
        if (el.id === "tabs-container") {
          el._activeTab = typeof v === "string" && v.includes('tab active') ? makeTabStub() : null;
        }
      },
    });
    el.classList = {
      add: (c) => el._classes.add(c),
      remove: (c) => el._classes.delete(c),
      contains: (c) => el._classes.has(c),
      toggle: (c, flag) => { if (flag) el._classes.add(c); else el._classes.delete(c); },
    };
    el.setAttribute = (k, v) => { el._attrs[k] = String(v); };
    el.getAttribute = (k) => el._attrs[k] ?? null;
    el.focus = (opts) => { el.focusCalls++; el._focusOpts = opts; document.activeElement = el; };
    el.blur = () => { el.blurCalls++; if (document.activeElement === el) document.activeElement = null; };
    el.querySelector = (sel) => (sel === ".tab.active" ? el._activeTab : null);
    // Fixed els[id] buttons in this harness; unified pending helpers call
    // querySelectorAll during syncPendingButtons.
    el.querySelectorAll = () => [];
    return el;
  }
  const els = {};
  for (const id of ["empty-state", "terminal-container", "instance-actions",
    "terminal-controls", "opencode-panel", "dsh-panel", "tabs-container",
    "restart-btn", "stop-btn", "delete-btn", "instance-state-text",
    "connection-overlay", "workspace"]) {
    els[id] = makeEl(id);
  }
  for (const id of ["restart-btn", "stop-btn", "delete-btn", "instance-state-text"]) els[id].hidden = true;

  const state = {
    activeWT: "wt1", activeInst: null, instances: [], worktrees: [],
    tags: [], branches: {}, renamingInst: null, renamingWT: null,
    authExpired: false, mainRepoInFlight: false, mainRepo: null,
  };
  const apiCalls = [];
  const alerts = [];
  const selected = [];
  let confirmCalls = 0;
  let refreshCalls = 0;

  const api = (path, opts) => {
    apiCalls.push({ path, body: opts?.body ? JSON.parse(opts.body) : undefined });
    return (options.apiImpl || defaultApi)(path, opts);
  };
  function defaultApi(path) {
    if (path === "/api/instances/restart") return Promise.resolve({ id: "new-42" });
    return Promise.resolve({});
  }
  const confirmStub = (msg) => {
    confirmCalls++;
    return options.confirmImpl ? options.confirmImpl(msg, state) : true;
  };
  const refreshImpl = options.refreshImpl || (() => { refreshCalls++; return Promise.resolve(); });
  // renderTerminalSessions is the last call inside renderWorkspace(), so a
  // one-shot throw there faithfully makes that renderWorkspace() call throw.
  let renderTerminalSessionsCalls = 0;
  const renderTerminalSessionsImpl = () => {
    renderTerminalSessionsCalls++;
    if (options.failFirstRenderWorkspace && renderTerminalSessionsCalls === 1) {
      throw new Error("render boom");
    }
  };

  const factory = new Function(
    "state", "document", "window", "api", "alert", "confirm", "refreshImpl",
    "renderSidebar", "renderTabs", "renderModals", "selectInstance",
    "getTerminalSession", "getActiveTerminalSession", "focusTerminalIfPossible",
    "renderTerminalSessions", "syncQuickKeysPanel", "reconcileTerminalSessions",
    "fetchDiverge", "showConnectionFailure", "hideConnectionOverlay",
    "reconnectRunningTerminalSessions", "syncActiveWebStatus",
    `
    ${sliceStatement(inlineScript, "const WEB_UI_KINDS")}
    ${sliceStatement(inlineScript, "const INSTANCE_LIVE_STATUSES")}
    ${sliceStatement(inlineScript, "const INSTANCE_PENDING_STATUSES")}
    ${sliceBlockQuoted(inlineScript, "function isInstanceLiveStatus")}
    ${sliceBlockQuoted(inlineScript, "function isInstancePendingStatus")}
    ${sliceBlockQuoted(inlineScript, "function isInstanceTerminalStatus")}
    ${sliceBlockQuoted(inlineScript, "function instanceStatusLabel")}
    ${sliceStatement(inlineScript, "const INSTANCE_TERMINAL_ACTION_STATUSES")}
    ${sliceStatement(inlineScript, "const instanceActionInFlight")}
    ${sliceStatement(inlineScript, "const PENDING_CONFIRM_TIMEOUT_MS")}
    let pendingAction = null;
    const pendingActionsByKey = new Map();
    let operationGeneration = 0;
    let pendingNotice = null;
    let lastKnownByID = {};
    ${sliceBlockQuoted(inlineScript, "function getInstanceActionModel")}
    ${sliceBlockQuoted(inlineScript, "function instanceActionAllowedForId")}
    ${sliceBlockQuoted(inlineScript, "function hideWebPanels")}
    ${sliceBlockQuoted(inlineScript, "function findPendingFor")}
    ${sliceBlockQuoted(inlineScript, "function pendingByGeneration")}
    ${sliceBlockQuoted(inlineScript, "function syncPendingActionMirror")}
    ${sliceBlockQuoted(inlineScript, "function acquirePending")}
    ${sliceBlockQuoted(inlineScript, "function isCurrentPending")}
    ${sliceBlockQuoted(inlineScript, "function releasePending")}
    ${sliceBlockQuoted(inlineScript, "function syncPendingButtons")}
    ${sliceBlockQuoted(inlineScript, "function projectInstanceActions")}
    ${sliceBlockQuoted(inlineScript, "function renderWorkspace")}
    ${sliceBlockQuoted(inlineScript, "function render() {")}
    ${sliceBlockQuoted(inlineScript, "function pendingReplacementFor")}
    ${sliceBlockQuoted(inlineScript, "function teardownReplacedRenderer")}
    ${sliceBlockQuoted(inlineScript, "async function followReplacedInstance")}
    ${sliceBlockQuoted(inlineScript, "async function stopOperation")}
    ${sliceBlockQuoted(inlineScript, "async function stopInstance")}
    ${sliceBlockQuoted(inlineScript, "async function restartOperation")}
    ${sliceBlockQuoted(inlineScript, "async function restartInstance")}
    ${sliceBlockQuoted(inlineScript, "async function deleteOperation")}
    ${sliceBlockQuoted(inlineScript, "async function deleteInstance")}
    ${options.useRealRenderTabs ? `
    ${sliceEscapeHtml(inlineScript)}
    ${sliceBlockQuoted(inlineScript, "function renderTabs")}` : ""}
    ${options.useRealRefresh ? `
    let refreshInFlight = null;
    let stateVersion = 0;
    let refreshSequence = 0;
    let pendingReplacementCheck = null;
    let replacementRetry = null;
    let replacementCheckFired = null;
    ${sliceBlockQuoted(inlineScript, "function cancelReplacementRetry")}
    ${sliceBlockQuoted(inlineScript, "function scheduleReplacementRetry")}
    ${sliceBlockQuoted(inlineScript, "function fireReplacementRetry")}
    ${sliceBlockQuoted(inlineScript, "function handleReplacementContinuation")}
    ${sliceBlockQuoted(inlineScript, "function checkPendingConfirmed")}
    ${sliceBlockQuoted(inlineScript, "function reconcileTrackedWebFrames")}
    ${sliceBlockQuoted(inlineScript, "function pruneLastKnown")}
    ${sliceBlockQuoted(inlineScript, "async function refresh")}` : `const refresh = refreshImpl;`}
    return { getInstanceActionModel, instanceActionAllowedForId, instanceActionInFlight,
             projectInstanceActions, renderWorkspace, render, refresh, renderTabs,
             stopInstance, restartInstance, deleteInstance };
    `,
  );
  const apiObj = factory(
    state, document, { KindRenderers: {} }, api,
    (e) => alerts.push(String(e)), confirmStub, refreshImpl,
    () => {}, () => {}, () => {},
    (id) => selected.push(id),
    () => null, () => null, () => {}, renderTerminalSessionsImpl, () => {},
    () => {}, () => {}, () => {}, () => {}, () => {}, () => {},
  );
  return {
    api: apiObj, els, state, document, apiCalls, alerts, selected,
    get confirmCalls() { return confirmCalls; },
    get refreshCalls() { return refreshCalls; },
    setActiveTab(el) { els["tabs-container"]._activeTab = el; },
  };
}

const BTN_IDS = { Restart: "restart-btn", Stop: "stop-btn", Delete: "delete-btn" };
function visibleActions(h) {
  return Object.keys(BTN_IDS).filter((name) => !h.els[BTN_IDS[name]].hidden);
}
function setInstance(h, status, extra = {}) {
  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status, ...extra }];
  h.state.activeInst = "A";
}

// --- action model ---------------------------------------------------------------

test("issue #176: action model is fail-closed for missing, unknown and null-status instances", () => {
  const h = createHarness();
  const flight = new Set();
  const empty = { Stop: false, Restart: false, Delete: false, disabled: false, stateText: "" };
  assert.deepEqual(h.api.getInstanceActionModel(null, flight), empty);
  assert.deepEqual(h.api.getInstanceActionModel(undefined, flight), empty);
  assert.deepEqual(h.api.getInstanceActionModel({ id: "x", status: "weird-future" }, flight), empty);
  assert.deepEqual(h.api.getInstanceActionModel({ id: "x", status: null }, flight), empty);
  assert.deepEqual(h.api.getInstanceActionModel({ id: "x" }, flight), empty);
  assert.deepEqual(h.api.getInstanceActionModel({ id: "x", status: "" }, flight), empty);
});

test("issue #176: action model matrix, pending text, and flight disables only via the model", () => {
  const h = createHarness();
  const flight = new Set();
  const m = (status, f = flight) => h.api.getInstanceActionModel({ id: "A", status }, f);
  assert.deepEqual(m("running"), { Stop: true, Restart: false, Delete: false, disabled: false, stateText: "" });
  assert.deepEqual(m("unhealthy"), { Stop: true, Restart: false, Delete: false, disabled: false, stateText: "" });
  assert.deepEqual(m("starting"), { Stop: true, Restart: false, Delete: false, disabled: false, stateText: "Starting\u2026" });
  assert.deepEqual(m("stopping"), { Stop: false, Restart: false, Delete: false, disabled: false, stateText: "Stopping\u2026" });
  for (const s of ["stopped", "failed", "exited"]) {
    assert.deepEqual(m(s), { Stop: false, Restart: true, Delete: true, disabled: false, stateText: "" });
  }
  flight.add("A");
  assert.equal(m("running").disabled, true);
  assert.equal(m("stopped").disabled, true);
  assert.equal(m("weird").disabled, true, "flight flag is independent; visibility stays fail-closed");
});

// --- DOM projection ---------------------------------------------------------------

test("issue #176: renderWorkspace projects the per-status DOM set and pending text", () => {
  const cases = [
    ["running", ["Stop"], ""], ["unhealthy", ["Stop"], ""],
    ["starting", ["Stop"], "Starting\u2026"], ["stopping", [], "Stopping\u2026"],
    ["stopped", ["Restart", "Delete"], ""], ["failed", ["Restart", "Delete"], ""],
    ["exited", ["Restart", "Delete"], ""], ["weird-future", [], ""],
  ];
  for (const [status, visible, text] of cases) {
    const h = createHarness();
    setInstance(h, status);
    h.api.renderWorkspace();
    assert.deepEqual(visibleActions(h).sort(), visible.sort(), status);
    const st = h.els["instance-state-text"];
    assert.equal(st.hidden, text === "", `state text visibility for ${status}`);
    assert.equal(st.textContent, text, `state text for ${status}`);
    assert.ok(h.els["instance-actions"].classList.contains("visible"), `container visible for ${status}`);
  }
});

test("issue #176: null/missing status and unresolvable active id show no buttons but keep the container", () => {
  for (const extra of [{ status: null }, { status: undefined }]) {
    const h = createHarness();
    setInstance(h, undefined, extra);
    h.api.renderWorkspace();
    assert.deepEqual(visibleActions(h), [], JSON.stringify(extra));
    assert.equal(h.els["instance-state-text"].hidden, true);
    assert.ok(h.els["instance-actions"].classList.contains("visible"));
  }
  const h = createHarness();
  h.state.instances = [];
  h.state.activeInst = "ghost";
  h.api.renderWorkspace();
  assert.deepEqual(visibleActions(h), []);
  assert.ok(h.els["instance-actions"].classList.contains("visible"), "truthy activeInst keeps container");
});

test("issue #176: no active instance hides the whole actions container", () => {
  const h = createHarness();
  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "running" }];
  h.state.activeInst = null;
  h.api.renderWorkspace();
  assert.equal(h.els["instance-actions"].classList.contains("visible"), false);
  assert.deepEqual(visibleActions(h), []);
  assert.equal(h.els["instance-state-text"].hidden, true);
});

// --- real refresh() chain -----------------------------------------------------------

test("issue #176: real refresh() replaces state and render() drives running -> stopping -> stopped", async () => {
  const queue = ["running", "stopping", "stopped"];
  const h = createHarness({
    useRealRefresh: true,
    apiImpl(path) {
      if (path === "/api/instances") {
        return Promise.resolve({ instances: [{ id: "A", kind: "pty", worktree_id: "wt1", status: queue.shift() }], version: 1 });
      }
      if (path === "/api/worktrees") return Promise.resolve({ worktrees: [] });
      if (path === "/api/tags") return Promise.resolve({ tags: [] });
      if (path === "/api/branches") return Promise.resolve({ branches: [] });
      if (path === "/api/main") return Promise.resolve({ branch: "main" });
      return Promise.resolve({});
    },
  });
  h.state.activeInst = "A";
  await h.api.refresh();
  assert.equal(h.state.instances[0].status, "running");
  assert.deepEqual(visibleActions(h), ["Stop"]);
  assert.equal(h.els["instance-state-text"].hidden, true);
  await h.api.refresh();
  assert.equal(h.state.instances[0].status, "stopping");
  assert.deepEqual(visibleActions(h), []);
  assert.equal(h.els["instance-state-text"].textContent, "Stopping\u2026");
  await h.api.refresh();
  assert.equal(h.state.instances[0].status, "stopped");
  assert.deepEqual(visibleActions(h).sort(), ["Delete", "Restart"]);
});

test("issue #176: real refresh() drives starting -> running", async () => {
  const queue = ["starting", "running"];
  const h = createHarness({
    useRealRefresh: true,
    apiImpl(path) {
      if (path === "/api/instances") {
        return Promise.resolve({ instances: [{ id: "A", kind: "pty", worktree_id: "wt1", status: queue.shift() }], version: 1 });
      }
      if (path === "/api/worktrees") return Promise.resolve({ worktrees: [] });
      if (path === "/api/tags") return Promise.resolve({ tags: [] });
      if (path === "/api/branches") return Promise.resolve({ branches: [] });
      if (path === "/api/main") return Promise.resolve({ branch: "main" });
      return Promise.resolve({});
    },
  });
  h.state.activeInst = "A";
  await h.api.refresh();
  assert.deepEqual(visibleActions(h), ["Stop"]);
  assert.equal(h.els["instance-state-text"].textContent, "Starting\u2026");
  await h.api.refresh();
  assert.deepEqual(visibleActions(h), ["Stop"]);
  assert.equal(h.els["instance-state-text"].hidden, true, "pending text clears once running");
});

test("issue #176: the 2000ms poll anchor is untouched", () => {
  assert.ok(indexSource.includes("setInterval(refresh, 2000)"));
});

// --- handler guards (second layer) ----------------------------------------------------

test("issue #176: stale direct handler calls make zero API requests", async () => {
  const cases = [
    ["running", "restartInstance"], ["running", "deleteInstance"],
    ["unhealthy", "restartInstance"], ["stopped", "stopInstance"],
    ["starting", "restartInstance"], ["stopping", "stopInstance"],
    ["weird-future", "stopInstance"], ["weird-future", "restartInstance"],
    ["weird-future", "deleteInstance"], [null, "stopInstance"],
  ];
  for (const [status, fn] of cases) {
    const h = createHarness();
    setInstance(h, status);
    h.api.renderWorkspace();
    await h.api[fn]();
    assert.equal(h.apiCalls.length, 0, `${fn} on ${String(status)}`);
    assert.equal(h.confirmCalls, 0, `delete guard precedes confirm on ${String(status)}`);
  }
  const ghost = createHarness();
  ghost.state.instances = [];
  ghost.state.activeInst = "ghost";
  await ghost.api.stopInstance();
  await ghost.api.restartInstance();
  await ghost.api.deleteInstance();
  assert.equal(ghost.apiCalls.length, 0, "unresolvable active id");
  const none = createHarness();
  none.state.activeInst = null;
  await none.api.stopInstance();
  await none.api.restartInstance();
  await none.api.deleteInstance();
  assert.equal(none.apiCalls.length, 0, "no active instance");
});

test("issue #176: hidden buttons stay hidden and handlers independently refuse (double layer)", async () => {
  const h = createHarness();
  setInstance(h, "stopped");
  h.api.renderWorkspace();
  assert.equal(h.els["stop-btn"].hidden, true, "Stop hidden for stopped");
  await h.api.stopInstance();
  assert.equal(h.apiCalls.length, 0);
});

test("issue #176: restart uses the captured id and selects the returned new id", async () => {
  const h = createHarness();
  setInstance(h, "stopped");
  await h.api.restartInstance();
  assert.deepEqual(h.apiCalls, [{ path: "/api/instances/restart", body: { id: "A" } }]);
  assert.deepEqual(h.selected, ["new-42"]);
  assert.equal(h.refreshCalls, 1);
});

// --- in-flight lock ------------------------------------------------------------------

test("issue #176: in-flight stop disables visible buttons and dedupes same-instance clicks", async () => {
  let resolveStop;
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return new Promise((r) => { resolveStop = r; });
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  h.api.renderWorkspace();
  const pending = h.api.stopInstance();
  assert.equal(h.apiCalls.length, 1);
  assert.equal(h.els["stop-btn"].disabled, true, "visible Stop disabled while in flight");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true");
  await h.api.stopInstance();
  await h.api.restartInstance();
  assert.equal(h.apiCalls.length, 1, "duplicate / cross-action clicks deduped by per-id lock");
  resolveStop({});
  await pending;
  assert.equal(h.api.instanceActionInFlight.has("A"), false, "finally releases the lock");
  assert.equal(h.els["stop-btn"].disabled, false, "finally re-enables");
});

test("issue #176: in-flight delete dedupes a cross-action restart, and switching id is not disabled", async () => {
  let resolveDelete;
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/delete") return new Promise((r) => { resolveDelete = r; });
      return Promise.resolve({});
    },
  });
  setInstance(h, "stopped");
  h.api.renderWorkspace();
  const pending = h.api.deleteInstance();
  assert.equal(h.els["delete-btn"].disabled, true);
  assert.equal(h.els["restart-btn"].disabled, true);
  await h.api.restartInstance();
  assert.equal(h.apiCalls.length, 1, "Restart blocked while Delete is in flight for the same id");
  h.state.instances.push({ id: "B", kind: "pty", worktree_id: "wt1", status: "stopped" });
  h.state.activeInst = "B";
  h.api.renderWorkspace();
  assert.equal(h.els["restart-btn"].disabled, false, "a different id is not disabled by A's lock");
  resolveDelete({});
  await pending;
  assert.equal(h.api.instanceActionInFlight.has("A"), false);
});

test("issue #176: first renderWorkspace throw unlocks, makes zero API calls, and retry succeeds (Stop/Restart/Delete)", async () => {
  const cases = [
    ["Stop", "running", "stopInstance", "/api/instances/stop"],
    ["Restart", "stopped", "restartInstance", "/api/instances/restart"],
    ["Delete", "stopped", "deleteInstance", "/api/instances/delete"],
  ];
  for (const [name, status, fn, path] of cases) {
    // No pre-handler renderWorkspace(): the one-shot fault must hit the
    // handler's first render, after which finally's render succeeds.
    const h = createHarness({ failFirstRenderWorkspace: true });
    setInstance(h, status);
    await h.api[fn]();
    assert.equal(h.api.instanceActionInFlight.has("A"), false, `${name}: lock released when first render throws`);
    assert.equal(h.apiCalls.length, 0, `${name}: zero API requests when first render throws`);
    assert.equal(h.alerts.length, 1, `${name}: first render throw caught by try/catch`);
    await h.api[fn]();
    assert.deepEqual(h.apiCalls, [{ path, body: { id: "A" } }], `${name}: retry succeeds`);
    assert.equal(h.api.instanceActionInFlight.has("A"), false, `${name}: retry releases the lock`);
  }
});

test("issue #176: a rejected request still unlocks in finally and alerts", async () => {
  const h = createHarness({ apiImpl: () => Promise.reject(new Error("boom")) });
  setInstance(h, "running");
  await h.api.stopInstance();
  assert.equal(h.alerts.length, 1);
  assert.equal(h.api.instanceActionInFlight.has("A"), false);
  assert.equal(h.els["stop-btn"].disabled, false);
});

// --- delete confirm -------------------------------------------------------------------

test("issue #176: delete cancel takes no lock and makes no request", async () => {
  const h = createHarness({ confirmImpl: () => false });
  setInstance(h, "stopped");
  await h.api.deleteInstance();
  assert.equal(h.confirmCalls, 1);
  assert.equal(h.apiCalls.length, 0);
  assert.equal(h.api.instanceActionInFlight.has("A"), false);
  const h2 = createHarness({ confirmImpl: () => true });
  setInstance(h2, "stopped");
  await h2.api.deleteInstance();
  assert.deepEqual(h2.apiCalls, [{ path: "/api/instances/delete", body: { id: "A" } }]);
});

test("issue #176: delete pre-confirm guard blocks a non-deletable status without calling confirm", async () => {
  const h = createHarness({ confirmImpl: () => true });
  setInstance(h, "running");
  await h.api.deleteInstance();
  assert.equal(h.confirmCalls, 0, "single entry check precedes confirm");
  assert.equal(h.apiCalls.length, 0);
  assert.equal(h.api.instanceActionInFlight.has("A"), false);
});

// --- focus fallback ---------------------------------------------------------------------

test("issue #176: hidden focused Stop falls back to the pending state text, then to the active tab", () => {
  const h = createHarness();
  setInstance(h, "running");
  h.api.renderWorkspace();
  h.document.activeElement = h.els["stop-btn"];
  setInstance(h, "stopping");
  h.api.renderWorkspace();
  assert.equal(h.document.activeElement, h.els["instance-state-text"]);
  assert.equal(h.els["instance-state-text"].tabIndex, -1);

  const h2 = createHarness();
  const activeTab = { tabIndex: 0, focusCalls: 0, blurCalls: 0, focus(o) { this.focusCalls++; this._opts = o; h2.document.activeElement = this; }, blur() {} };
  h2.setActiveTab(activeTab);
  setInstance(h2, "running");
  h2.api.renderWorkspace();
  h2.document.activeElement = h2.els["stop-btn"];
  setInstance(h2, "stopped");
  h2.api.renderWorkspace();
  assert.equal(h2.document.activeElement, activeTab, "no state text: fall back to the active tab");
  assert.equal(activeTab.tabIndex, -1);
});

test("issue #176: hidden focused button with no active tab blurs; ordinary renders do not steal focus", () => {
  const h = createHarness();
  setInstance(h, "running");
  h.api.renderWorkspace();
  h.document.activeElement = h.els["stop-btn"];
  h.state.activeInst = null;
  h.state.instances = [];
  h.api.renderWorkspace();
  assert.equal(h.els["stop-btn"].blurCalls, 1);
  assert.equal(h.document.activeElement, null);

  const h2 = createHarness();
  const other = { tabIndex: 0, focusCalls: 0, blurCalls: 0, focus() {}, blur() {} };
  setInstance(h2, "running");
  h2.api.renderWorkspace();
  h2.document.activeElement = other;
  setInstance(h2, "stopping");
  h2.api.renderWorkspace();
  assert.equal(h2.document.activeElement, other, "focus outside the action buttons is untouched");
  assert.equal(h2.els["instance-state-text"].focusCalls, 0);
});

test("issue #176: real renderTabs restores focus to the fresh .tab.active across innerHTML replacement", () => {
  const h = createHarness({ useRealRenderTabs: true });
  setInstance(h, "running");
  // First render creates the (old) active tab node via the innerHTML model.
  h.api.renderTabs();
  const oldTab = h.els["tabs-container"]._activeTab;
  assert.ok(oldTab, "first render produced an active tab node");
  h.document.activeElement = oldTab;
  // A poll re-render: innerHTML replacement destroys oldTab and parses a
  // distinct new node; focus must land on the new node, not the old stub.
  h.api.renderTabs();
  const newTab = h.els["tabs-container"]._activeTab;
  assert.ok(newTab, "second render produced an active tab node");
  assert.notEqual(newTab, oldTab, "replacement created a distinct tab node");
  assert.equal(h.document.activeElement, newTab, "focus restored to the fresh active tab");
  assert.equal(newTab.tabIndex, -1, "programmatic focus only, no new tab stop");
  assert.equal(newTab.focusCalls, 1);
  assert.deepEqual(newTab._focusOpts, { preventScroll: true });
  assert.equal(oldTab.focusCalls, 0, "destroyed old node is not refocused");

  // Focus elsewhere is not stolen by an ordinary re-render.
  const h2 = createHarness({ useRealRenderTabs: true });
  setInstance(h2, "running");
  h2.api.renderTabs();
  const other = { tabIndex: 0, focusCalls: 0, focus() { this.focusCalls++; }, blur() {} };
  h2.document.activeElement = other;
  h2.api.renderTabs();
  assert.equal(h2.document.activeElement, other, "non-active-tab focus is untouched");
  assert.equal(h2.els["tabs-container"]._activeTab.focusCalls, 0);
});
