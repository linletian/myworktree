// Behavioral tests for the header instance action pure button state machine
// (v2 button-busy-ux): four fixed buttons (Start / Stop / Retry Stop / Delete)
// project hidden, disabled and aria-busy from getInstanceActionModel only;
// Start has P4 / Stage 1 / Stage 2 with progress-first plus 2s reveal and stops
// at backend ready; Stop uses S1 (2s, survives 1s 409 release) -> S2a enabled
// Stop -> S1 on re-click, or immediate S2b Retry Stop on stop_attempt_failed.
// Entry handlers re-verify ids via instanceActionAllowedForId, acquirePending
// merges HTTP calls, and a hidden focused button falls back to .tab.active or
// blur. Tests run whole real source slices from index.html with injected
// fake Date and setTimeout/clearTimeout (zero real sleeping).
// Run: node --test testdata/instance_actions.test.mjs (also wired into
// terminal_status_test.go via TestInstanceActionStateHandling).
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
const styleBlock = indexSource.slice(indexSource.indexOf("<style>"), indexSource.indexOf("</style>"));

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

function sliceEscapeHtml(src) {
  const start = src.indexOf("const escapeHtml");
  assert.notEqual(start, -1, 'source no longer contains "const escapeHtml"');
  const end = src.indexOf('");', src.indexOf("&#39;", start));
  assert.notEqual(end, -1, "no escapeHtml terminator found");
  return src.slice(start, end + 3);
}

function makeFakeDate(getNow) {
  const RealDate = Date;
  function FakeDate(...args) {
    if (!(this instanceof FakeDate)) return RealDate(...args);
    return args.length ? new RealDate(...args) : new RealDate(getNow());
  }
  FakeDate.now = () => getNow();
  FakeDate.parse = RealDate.parse;
  FakeDate.UTC = RealDate.UTC;
  FakeDate.prototype = RealDate.prototype;
  return FakeDate;
}

const BASE_NOW = 1700000000000;
const MODEL_KEYS = ["restart", "stop", "retry", "delete"];

function createHarness(options = {}) {
  let nowMs = options.startNowMs || BASE_NOW;
  let nextTimerID = 1;
  const timers = new Map();
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = nextTimerID++;
    const delay = Math.max(0, Number(ms) || 0);
    timers.set(id, { id, fn, ms: delay, at: nowMs + delay });
    return id;
  };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  const FakeDate = makeFakeDate(() => nowMs);
  function advanceClock(ms) {
    const target = nowMs + Math.max(0, Number(ms) || 0);
    let guard = 0;
    while (guard++ < 5000) {
      const due = [...timers.values()]
        .filter((t) => t.at <= target)
        .sort((a, b) => a.at - b.at || a.id - b.id)[0];
      if (!due) break;
      timers.delete(due.id);
      nowMs = due.at;
      due.fn();
    }
    if (guard >= 5000) throw new Error("fake timer guard reached in advanceClock");
    nowMs = target;
  }

  const document = { activeElement: null, getElementById: (id) => els[id] || null };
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
      id, hidden: false, disabled: false, style: {}, textContent: "", title: "",
      tabIndex: 0, _classes: new Set(), _attrs: {},
      focusCalls: 0, blurCalls: 0, _activeTab: null,
    };
    let innerHTMLValue = "";
    Object.defineProperty(el, "innerHTML", {
      get: () => innerHTMLValue,
      set: (v) => {
        innerHTMLValue = v;
        if (el.id === "tabs-container") {
          el._activeTab = typeof v === "string" && v.includes("tab active") ? makeTabStub() : null;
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
    el.querySelectorAll = (sel) => {
      if (el.id === "modal-start-instance" && sel === "button") return el._modalButtons || [];
      return [];
    };
    return el;
  }
  const els = {};
  for (const id of ["empty-state", "terminal-container", "instance-actions",
    "terminal-controls", "opencode-panel", "dsh-panel", "tabs-container",
    "restart-btn", "stop-btn", "delete-btn", "retry-stop-btn",
    "instance-pending-notice", "connection-overlay", "workspace",
    "modal-start-instance"]) {
    els[id] = makeEl(id);
  }
  els["restart-btn"].textContent = "Start";
  els["stop-btn"].textContent = "Stop";
  els["retry-stop-btn"].textContent = "Retry Stop";
  els["delete-btn"].textContent = "Delete";
  for (const id of ["restart-btn", "stop-btn", "delete-btn", "retry-stop-btn", "instance-pending-notice"]) {
    els[id].hidden = true;
  }

  const state = {
    activeWT: "wt1", activeInst: null, instances: [], worktrees: [],
    tags: [], branches: {}, replacements: {}, renamingInst: null, renamingWT: null,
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
  let refreshImpl = options.refreshImpl || (() => Promise.resolve());
  const trackedRefreshImpl = () => { refreshCalls++; return refreshImpl(); };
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
    "Date", "setTimeout", "clearTimeout",
    `
    ${sliceStatement(inlineScript, "const WEB_UI_KINDS")}
    ${sliceStatement(inlineScript, "const INSTANCE_LIVE_STATUSES")}
    ${sliceStatement(inlineScript, "const INSTANCE_PENDING_STATUSES")}
    ${sliceBlockQuoted(inlineScript, "function isInstanceLiveStatus")}
    ${sliceBlockQuoted(inlineScript, "function isInstancePendingStatus")}
    ${sliceBlockQuoted(inlineScript, "function isInstanceTerminalStatus")}
    ${sliceBlockQuoted(inlineScript, "function instanceStatusLabel")}
    ${sliceStatement(inlineScript, "const INSTANCE_TERMINAL_ACTION_STATUSES")}
    ${sliceStatement(inlineScript, "const PENDING_CONFIRM_TIMEOUT_MS")}
    ${sliceStatement(inlineScript, "const START_STOP_REVEAL_MS")}
    ${sliceStatement(inlineScript, "const STOP_RETRY_UNLOCK_MS")}
    ${sliceStatement(inlineScript, "const START_INTENT_MAX_MS")}
    ${sliceStatement(inlineScript, "const startIntentById")}
    let pendingAction = null;
    const pendingActionsByKey = new Map();
    let operationGeneration = 0;
    let pendingNotice = null;
    let lastKnownByID = {};
    ${sliceBlockQuoted(inlineScript, "function getInstanceActionModel")}
    ${sliceBlockQuoted(inlineScript, "function buildInstancePhaseContext")}
    ${sliceBlockQuoted(inlineScript, "function reconcileInstanceActionPhases")}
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
    ${sliceBlockQuoted(inlineScript, "function renderInstanceActions")}
    ${sliceBlockQuoted(inlineScript, "function renderWorkspace")}
    ${sliceBlockQuoted(inlineScript, "function render() {")}
    ${sliceBlockQuoted(inlineScript, "function pendingReplacementFor")}
    ${sliceBlockQuoted(inlineScript, "function teardownReplacedRenderer")}
    ${sliceBlockQuoted(inlineScript, "async function followReplacedInstance")}
    ${sliceBlockQuoted(inlineScript, "function markStartSpawnDone")}
    ${sliceBlockQuoted(inlineScript, "function clearStartIntentIfSettled")}
    ${sliceBlockQuoted(inlineScript, "async function stopOperation")}
    ${sliceBlockQuoted(inlineScript, "async function stopInstance")}
    ${sliceBlockQuoted(inlineScript, "async function restartOperation")}
    ${sliceBlockQuoted(inlineScript, "async function restartInstance")}
    ${sliceBlockQuoted(inlineScript, "async function refreshBoundedSnapshot(")}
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
    return {
      getInstanceActionModel, buildInstancePhaseContext, reconcileInstanceActionPhases,
      instanceActionAllowedForId, projectInstanceActions, renderInstanceActions,
      renderWorkspace, render, renderTabs, refresh, syncPendingButtons,
      stopInstance, restartInstance, deleteInstance,
      stopOperation, restartOperation, deleteOperation,
      acquirePending, releasePending, findPendingFor,
      markStartSpawnDone, clearStartIntentIfSettled,
      startIntentById, stopIntentById, deleteBusyIds,
      observedStartingSince, observedStoppingSince,
      _setPendingNotice(v) { pendingNotice = v; },
      _getPendingNotice() { return pendingNotice; },
      _pendingCount() { return pendingActionsByKey.size; },
    };
    `,
  );
  const apiObj = factory(
    state, document, { KindRenderers: {} }, api,
    (e) => alerts.push(String(e && e.message ? e.message : e)), confirmStub, trackedRefreshImpl,
    () => {}, () => {}, () => {},
    (id) => selected.push(id),
    () => null, () => null, () => {}, renderTerminalSessionsImpl, () => {},
    () => {}, () => {}, () => {}, () => {}, () => {}, () => {},
    FakeDate, fakeSetTimeout, fakeClearTimeout,
  );
  return {
    api: apiObj, els, state, document, apiCalls, alerts, selected, timers,
    get confirmCalls() { return confirmCalls; },
    get refreshCalls() { return refreshCalls; },
    get nowMs() { return nowMs; },
    advanceClock,
    setRefreshImpl(fn) { refreshImpl = fn; },
    setActiveTab(el) { els["tabs-container"]._activeTab = el; },
  };
}

const BTN_IDS = { start: "restart-btn", stop: "stop-btn", retry: "retry-stop-btn", del: "delete-btn" };
function visibleActions(h) {
  return Object.keys(BTN_IDS).filter((k) => !h.els[BTN_IDS[k]].hidden).sort();
}
function headerSnapshot(h) {
  const snap = {};
  for (const [k, id] of Object.entries(BTN_IDS)) {
    const b = h.els[id];
    snap[k] = { hidden: b.hidden, disabled: b.disabled, busy: b.getAttribute("aria-busy"), text: b.textContent };
  }
  snap.visible = visibleActions(h);
  snap.busyIds = Object.values(BTN_IDS).filter((id) => h.els[id].getAttribute("aria-busy") === "true");
  return snap;
}
function assertHeaderInvariants(h, label = "header") {
  const s = headerSnapshot(h);
  assert.ok(s.busyIds.length <= 1, `${label}: at most one busy button, got ${s.busyIds.join(",")}`);
  for (const k of Object.keys(BTN_IDS)) {
    const b = s[k];
    if (b.hidden) {
      assert.equal(b.disabled, false, `${label}: hidden ${k} not disabled`);
      assert.equal(b.busy, "false", `${label}: hidden ${k} aria-busy false`);
    } else {
      assert.equal(b.disabled, b.busy === "true", `${label}: visible ${k} disabled iff busy`);
    }
  }
  assert.equal(h.els["restart-btn"].textContent, "Start", `${label}: Start label fixed`);
  assert.equal(h.els["stop-btn"].textContent, "Stop", `${label}: Stop label fixed`);
  assert.equal(h.els["retry-stop-btn"].textContent, "Retry Stop", `${label}: Retry Stop label fixed`);
  assert.equal(h.els["delete-btn"].textContent, "Delete", `${label}: Delete label fixed`);
  assert.equal(h.els["instance-state-text"], undefined, "harness has no instance-state-text node");
}
function setInstance(h, status, extra = {}) {
  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status, ...extra }];
  h.state.activeInst = "A";
  h.state.replacements = extra.replacements || {};
}
function syncAndRender(h) {
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
}
function modelOf(h, inst, ctx = {}) {
  return h.api.getInstanceActionModel(inst, { now: BASE_NOW, ...ctx });
}
function ctxWith(patch = {}) {
  return {
    now: BASE_NOW,
    startIntent: null,
    stopIntent: null,
    localSpawnDone: false,
    deleteBusy: false,
    stopPending: false,
    startPending: false,
    observedStartElapsedMs: 0,
    observedStoppingElapsedMs: 0,
    ...patch,
  };
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}
const settle = async (rounds = 8) => {
  for (let i = 0; i < rounds; i++) await Promise.resolve();
};

// --- 1. Static DOM / CSS / source guards ----------------------------------------

test("v2 static guards: no stateText DOM/CSS/JS, hover guard, whitelisted spinner, reduced-motion and notice ellipsis", () => {
  assert.ok(!indexSource.includes('id="instance-state-text"'), "served HTML has no instance-state-text element");
  assert.ok(!indexSource.includes("instance-state-text"), "index.html has zero instance-state-text occurrences");
  assert.ok(!indexSource.includes("instanceActionInFlight"), "index.html has zero instanceActionInFlight occurrences");
  assert.ok(!styleBlock.includes("#instance-state-text"), "stylesheet has no #instance-state-text rule");
  assert.ok(styleBlock.includes("button:hover:not(:disabled)"), "global button hover excludes disabled");
  assert.equal(styleBlock.replace(/\/\*[\s\S]*?\*\//g, "").split(":hover").length - 1, 26, ":hover selector count outside CSS comments stays 26");

  const spinSel = '#instance-actions button[aria-busy="true"]::before';
  const ALLOWED_SPIN_SELECTORS = new Set([
    '#instance-actions button[aria-busy="true"]::before',
    '.form-actions button[aria-busy="true"]::before',
    '#btnAIGenerate[aria-busy="true"]::before',
    '#btnLLMSettings[aria-busy="true"]::before',
    '#instance-status-panel button[aria-busy="true"]::before',
  ]);
  const disabledBusyAt = styleBlock.indexOf('#instance-actions button:disabled[aria-busy="true"] {');
  const spinAt = styleBlock.indexOf(spinSel, disabledBusyAt);
  assert.ok(disabledBusyAt >= 0 && spinAt > disabledBusyAt, "base whitelisted header ::before spinner rule exists after disabled rules");
  const spinRuleEnd = styleBlock.indexOf("}", spinAt);
  const spinSelectorHeader = styleBlock.slice(spinAt, styleBlock.indexOf("{", spinAt));
  for (const selPart of spinSelectorHeader.split(",")) {
    const cleaned = selPart.trim();
    if (cleaned) assert.ok(ALLOWED_SPIN_SELECTORS.has(cleaned), `base spinner selector ${cleaned} in plan whitelist`);
  }
  const spinRule = styleBlock.slice(spinAt, spinRuleEnd + 1);
  for (const decl of ["content: \"\"", "width: 12px", "height: 12px", "margin-right: 6px", "border: 2px solid currentColor", "border-right-color: transparent", "animation: spin 0.8s linear infinite"]) {
    assert.ok(spinRule.includes(decl), `spinner rule has ${decl}`);
  }
  const busyPseudoLines = styleBlock.split("\n").filter((l) => l.includes('button[aria-busy="true"]::before'));
  assert.ok(busyPseudoLines.length >= 2, "base and reduced-motion ::before selectors both present");
  for (const line of busyPseudoLines) {
    const cleaned = line.trim().replace(/[,{\s]+$/, "");
    assert.ok(ALLOWED_SPIN_SELECTORS.has(cleaned), `every ::before selector in plan whitelist: ${cleaned}`);
  }

  const rmAt = styleBlock.indexOf("@media (prefers-reduced-motion: reduce)");
  const rmBlock = styleBlock.slice(rmAt, styleBlock.indexOf("}", styleBlock.indexOf("animation: none", rmAt)) + 2);
  assert.ok(rmBlock.includes(spinSel), "reduced-motion covers header busy ::before");
  assert.ok(rmBlock.includes("animation: none"), "reduced-motion sets animation none");

  const noticeAt = styleBlock.indexOf("#instance-actions #instance-pending-notice {");
  assert.ok(noticeAt >= 0, "scoped pending notice rule exists");
  const noticeRule = styleBlock.slice(noticeAt, styleBlock.indexOf("}", noticeAt) + 1);
  for (const decl of ["max-width: min(360px, 26vw)", "overflow: hidden", "text-overflow: ellipsis", "white-space: nowrap"]) {
    assert.ok(noticeRule.includes(decl), `notice rule has ${decl}`);
  }

  const projSrc = sliceBlockQuoted(inlineScript, "function projectInstanceActions");
  assert.ok(!projSrc.includes("lifecyclePresentation"), "projection does not read lifecyclePresentation");
  assert.ok(!projSrc.includes("stateText"), "projection has no stateText");
  const modelSrc = sliceBlockQuoted(inlineScript, "function getInstanceActionModel");
  for (const bad of ["Date.now(", "setTimeout", "setInterval", "startIntentById", "stopIntentById", "deleteBusyIds"]) {
    assert.ok(!modelSrc.includes(bad), `pure model does not reference ${bad}`);
  }
  const reconSrc = sliceBlockQuoted(inlineScript, "function reconcileInstanceActionPhases");
  assert.ok(reconSrc.includes("setTimeout"), "reconcile schedules setTimeout");
  assert.ok(!reconSrc.includes("setInterval"), "reconcile never uses setInterval");
  const allowedSrc = sliceBlockQuoted(inlineScript, "function instanceActionAllowedForId");
  assert.ok(!allowedSrc.includes("lifecyclePresentation"), "entry guard does not read lifecyclePresentation");

  assert.ok(indexSource.includes('id="restart-btn" class="instance-action-start" onclick="restartInstance()" title="Start" hidden>Start</button>'));
  assert.ok(indexSource.includes('id="stop-btn" onclick="stopInstance()" title="Stop" hidden>Stop</button>'));
  assert.ok(indexSource.includes('id="retry-stop-btn" onclick="stopInstance()" title="Retry Stop" hidden disabled>Retry Stop</button>'));
  assert.ok(indexSource.includes('id="delete-btn" class="danger" onclick="deleteInstance()" title="Delete" hidden>Delete</button>'));
});

// --- 2. Pure model priority table ----------------------------------------------

const ALL_OFF = { restart: false, stop: false, retry: false, delete: false };
const noneModel = { show: ALL_OFF, busy: ALL_OFF };

test("pure model P0 fail-closed for missing, null, unknown and non-seven-state instances", () => {
  const h = createHarness();
  for (const inst of [null, undefined, { id: "x" }, { id: "x", status: null }, { id: "x", status: "" }, { id: "x", status: "weird-future" }, { id: "x", status: "unknown" }]) {
    for (const ctx of [ctxWith(), ctxWith({ deleteBusy: true, startIntent: { startedAt: BASE_NOW } })]) {
      assert.deepEqual(h.api.getInstanceActionModel(inst, ctx), noneModel);
    }
  }
});

test("pure model P5 and P6 steady states", () => {
  const h = createHarness();
  for (const st of ["running", "unhealthy"]) {
    assert.deepEqual(modelOf(h, { id: "A", status: st }), {
      show: { restart: false, stop: true, retry: false, delete: false },
      busy: { ...ALL_OFF },
    });
  }
  for (const st of ["stopped", "failed", "exited"]) {
    assert.deepEqual(modelOf(h, { id: "A", status: st }), {
      show: { restart: true, stop: false, retry: false, delete: true },
      busy: { ...ALL_OFF },
    });
  }
});

test("pure model invariants hold across exhaustive ctx and status combinations", () => {
  const h = createHarness();
  const statuses = ["starting", "running", "unhealthy", "stopping", "stopped", "failed", "exited", "unknown", null];
  const startIntents = [null, { startedAt: BASE_NOW - 1999 }, { startedAt: BASE_NOW - 2000 }, { startedAt: BASE_NOW - 3000 }];
  const stopIntents = [
    null,
    { phase: "active", priorFailureCleared: true },
    { phase: "ready", priorFailureCleared: true },
    { phase: "active", priorFailureCleared: false },
  ];
  let combos = 0;
  for (const status of statuses) {
    for (const startIntent of startIntents) {
      for (const stopIntent of stopIntents) {
        for (const stop_attempt_failed of [false, true]) {
          for (const localSpawnDone of [false, true]) {
            for (const deleteBusy of [false, true]) {
              for (const stopPending of [false, true]) {
                for (const startPending of [false, true]) {
                  for (const observedStoppingElapsedMs of [0, 1999, 2000]) {
                    for (const pid of [0, 321]) {
                      const inst = { id: "A", status, stop_attempt_failed, pid };
                      const ctx = ctxWith({ startIntent, stopIntent, localSpawnDone, deleteBusy, stopPending, startPending, observedStoppingElapsedMs, observedStartElapsedMs: observedStoppingElapsedMs });
                      const m = h.api.getInstanceActionModel(inst, ctx);
                      for (const k of MODEL_KEYS) {
                        assert.equal(typeof m.show[k], "boolean");
                        assert.equal(typeof m.busy[k], "boolean");
                        if (m.busy[k]) assert.equal(m.show[k], true, `busy[${k}] implies show[${k}]`);
                      }
                      assert.equal(m.busy.retry, false, "retry busy is always false");
                      const busyCount = MODEL_KEYS.filter((k) => m.busy[k]).length;
                      assert.ok(busyCount <= 1, `at most one busy button (got ${busyCount})`);
                      combos++;
                    }
                  }
                }
              }
            }
          }
        }
      }
    }
  }
  assert.ok(combos > 25000, `exercised ${combos} combinations`);
});

test("pure model P1 Delete busy only on terminal, P2a S2b failure beats active window, P2b/P2c S2 rules", () => {
  const h = createHarness();
  assert.deepEqual(modelOf(h, { id: "A", status: "stopped" }, ctxWith({ deleteBusy: true })), {
    show: { restart: false, stop: false, retry: false, delete: true },
    busy: { restart: false, stop: false, retry: false, delete: true },
  });
  assert.equal(modelOf(h, { id: "A", status: "running" }, ctxWith({ deleteBusy: true })).show.stop, true, "P1 requires terminal status");

  const s2b = modelOf(h, { id: "A", status: "stopping", stop_attempt_failed: true }, ctxWith({ stopIntent: { phase: "active", startedAt: BASE_NOW, priorFailureCleared: true } }));
  assert.deepEqual(s2b.show, { restart: false, stop: false, retry: true, delete: false });
  assert.deepEqual(s2b.busy, ALL_OFF);

  const masked = modelOf(h, { id: "A", status: "stopping", stop_attempt_failed: true }, ctxWith({ stopIntent: { phase: "active", startedAt: BASE_NOW, priorFailureCleared: false } }));
  assert.deepEqual(masked.show, { restart: false, stop: true, retry: false, delete: false });
  assert.equal(masked.busy.stop, true, "stale prior failure flag masked for fresh retry S1");

  const s2a = modelOf(h, { id: "A", status: "stopping", stop_attempt_failed: false }, ctxWith({ stopIntent: { phase: "ready", startedAt: BASE_NOW - 2100, priorFailureCleared: true } }));
  assert.deepEqual(s2a.show, { restart: false, stop: true, retry: false, delete: false });
  assert.deepEqual(s2a.busy, ALL_OFF);

  const stage2Cancel = modelOf(h, { id: "A", status: "starting", pid: 42 }, ctxWith({
    stopIntent: { phase: "active", startedAt: BASE_NOW, priorFailureCleared: true },
    startIntent: { startedAt: BASE_NOW - 5000 },
    localSpawnDone: true,
  }));
  assert.deepEqual(stage2Cancel.show, { restart: false, stop: true, retry: false, delete: false });
  assert.equal(stage2Cancel.busy.stop, true, "P2 beats P3: only Stop spins on Start cancel");
});

test("pure model P3 Stage 1 / Stage 2 exact 1999/2000 boundaries and progress signals, external elapsed", () => {
  const h = createHarness();
  const baseIntent = { startedAt: BASE_NOW };
  const at = (deltaMs, extraCtx = {}, extraInst = {}) => modelOf(
    h,
    { id: "A", status: "starting", pid: 0, ...extraInst },
    ctxWith({ now: BASE_NOW + deltaMs, startIntent: baseIntent, ...extraCtx }),
  );
  assert.deepEqual(at(1999).show, { restart: true, stop: false, retry: false, delete: false });
  assert.equal(at(1999).busy.restart, true);
  assert.deepEqual(at(2000).show, { restart: true, stop: true, retry: false, delete: false });
  assert.deepEqual(at(2000).busy, { restart: true, stop: false, retry: false, delete: false });
  assert.deepEqual(at(2001).show, { restart: true, stop: true, retry: false, delete: false });
  assert.equal(at(50, {}, { pid: 777 }).show.stop, true, "pid>0 reveals Stop early");
  assert.equal(at(300, { localSpawnDone: true }).show.stop, true, "localSpawnDone reveals Stop early");
  assert.equal(at(1999, { startIntent: null, observedStartElapsedMs: 1999 }).show.stop, false, "external 1999ms stays Stage 1");
  assert.equal(at(2000, { startIntent: null, observedStartElapsedMs: 2000 }).show.stop, true, "external 2000ms reaches Stage 2");
});

test("pure model P4 never reveals Stop on old terminal card and startPending/stopPending direct-call legs spin", () => {
  const h = createHarness();
  for (const st of ["stopped", "failed", "exited"]) {
    const m = modelOf(h, { id: "A", status: st }, ctxWith({ startIntent: { startedAt: BASE_NOW - 3000 }, localSpawnDone: true }));
    assert.deepEqual(m.show, { restart: true, stop: false, retry: false, delete: false });
    assert.equal(m.busy.restart, true);
  }
  const directStart = modelOf(h, { id: "A", status: "failed" }, ctxWith({ startPending: true }));
  assert.equal(directStart.show.restart, true);
  assert.equal(directStart.busy.restart, true, "direct restartOperation pending spins Start on old card");
  const directStop = modelOf(h, { id: "A", status: "running" }, ctxWith({ stopPending: true }));
  assert.equal(directStop.show.stop, true);
  assert.equal(directStop.busy.stop, true, "direct stopOperation pending spins Stop before status flip");
});

// --- DOM projection and syncPendingButtons -------------------------------------

test("projectInstanceActions single-writer projection: presetModel, attributes, fixed text and title", () => {
  const h = createHarness();
  const preset = {
    show: { restart: true, stop: true, retry: false, delete: false },
    busy: { restart: true, stop: false, retry: false, delete: false },
  };
  h.api.projectInstanceActions({ id: "A", status: "starting" }, preset);
  const s = headerSnapshot(h);
  assert.deepEqual(s.visible, ["start", "stop"]);
  assert.equal(s.start.disabled, true);
  assert.equal(s.start.busy, "true");
  assert.equal(s.stop.disabled, false);
  assert.equal(s.stop.busy, "false");
  assertHeaderInvariants(h, "preset projection");

  h.els["stop-btn"].textContent = "Stop";
  h.els["retry-stop-btn"].textContent = "Retry Stop";
  h.els["delete-btn"].textContent = "Delete";
  h.api.projectInstanceActions(null, { show: { restart: false, stop: false, retry: true, delete: false }, busy: { ...ALL_OFF } });
  assert.deepEqual(visibleActions(h), ["retry"]);
  assert.equal(h.els["retry-stop-btn"].disabled, false);
  assert.equal(h.els["retry-stop-btn"].getAttribute("title"), "Retry Stop");
  assert.equal(h.els["stop-btn"].getAttribute("title"), "Stop");
  assert.equal(h.els["delete-btn"].getAttribute("title"), "Delete");
});

test("projectInstanceActions pendingReplacement hides all buttons and notice before model; notice title sync", () => {
  const h = createHarness();
  setInstance(h, "running");
  h.api.renderInstanceActions();
  h.api._setPendingNotice({ id: "A", text: "Result unconfirmed: test full message" });
  h.api.renderInstanceActions();
  assert.equal(h.els["instance-pending-notice"].hidden, false);
  assert.equal(h.els["instance-pending-notice"].textContent, "Result unconfirmed: test full message");
  assert.equal(h.els["instance-pending-notice"].title, "Result unconfirmed: test full message");

  h.state.replacements = { A: "target-missing" };
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), [], "pendingReplacement hides all four buttons");
  assert.equal(h.els["instance-pending-notice"].hidden, true);
  assert.equal(h.els["instance-pending-notice"].textContent, "");
  assert.equal(h.els["instance-pending-notice"].title, "");

  h.state.replacements = {};
  h.api._setPendingNotice({ id: "other-id", text: "other" });
  h.api.renderInstanceActions();
  assert.equal(h.els["instance-pending-notice"].hidden, true, "notice for another id not shown on A");
});

test("syncPendingButtons updates modal Start via real createPending and delegates header via real renderInstanceActions", () => {
  const h = createHarness();
  setInstance(h, "running");
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].disabled, false);

  const modalBtn = makeElLikeButton();
  h.els["modal-start-instance"]._modalButtons = [modalBtn];

  const acqCreate = h.api.acquirePending({ createPending: true, worktreeID: "wt1", action: "create" });
  assert.equal(modalBtn.disabled, true, "modal Start disabled synchronously by createPending");
  assert.equal(h.els["stop-btn"].disabled, false, "modal createPending does not disable header Stop");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false");

  // Also verify header is driven by model (stop HTTP pending spins Stop on running) and clears on release.
  const acqStop = h.api.acquirePending({ id: "A", action: "stop" });
  assert.equal(h.els["stop-btn"].disabled, true, "header Stop busy via delegated renderInstanceActions");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true");
  h.api.releasePending(acqStop.pending.generation);
  assert.equal(h.els["stop-btn"].disabled, false, "header Stop back to enabled after stop pending release");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false");

  // Missing #instance-actions container does not block modal Start updates.
  delete h.els["instance-actions"];
  h.api.releasePending(acqCreate.pending.generation);
  assert.equal(modalBtn.disabled, false, "modal Start re-enabled even when instance-actions container absent");

  const srcSync = sliceBlockQuoted(inlineScript, "function syncPendingButtons");
  assert.ok(srcSync.includes('typeof renderInstanceActions === "function"'), "syncPendingButtons guards delegation for legacy slice harnesses");
  assert.ok(srcSync.indexOf('document.getElementById("modal-start-instance")') < srcSync.indexOf("renderInstanceActions"), "modal handled before header delegation");
  assert.equal(h.api._pendingCount(), 0, "both pendings released cleanly");
});

function makeElLikeButton() {
  const attrs = { onclick: "doStartInstance()" };
  return {
    disabled: false,
    getAttribute: (k) => attrs[k] ?? null,
    setAttribute: (k, v) => { attrs[k] = String(v); },
  };
}

// --- Start sequences -----------------------------------------------------------

test("Start click first frame is P4 Start-only spinning (Delete hidden), double click sends one restart POST", async () => {
  const d = deferred();
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/restart") return d.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "stopped");
  const p1 = h.api.restartInstance();
  const s = headerSnapshot(h);
  assert.deepEqual(s.visible, ["start"], "only Start visible in first frame");
  assert.equal(s.start.disabled, true);
  assert.equal(s.start.busy, "true");
  assert.equal(h.api.startIntentById.size, 1, "startIntent created synchronously");
  assert.equal(h.api.instanceActionAllowedForId("Restart", "A"), false, "entry guard blocks S1/P4 restart");
  assert.equal(h.api.instanceActionAllowedForId("Delete", "A"), false, "entry guard blocks Delete in P4");

  await h.api.restartInstance();
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/instances/restart").length, 1, "one restart POST only");

  setInstance(h, "stopped");
  d.resolve({ id: "new-42" });
  await p1;
});

test("Start full sequence via real timers: P4 -> P3 Stage 1 (1999ms) -> Stage 2 (2000ms timer render) -> ready P5 and failure P6", async () => {
  const d = deferred();
  let h;
  h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/restart") return d.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "stopped");
  const startP = h.api.restartInstance();
  assert.deepEqual(visibleActions(h), ["start"], "P4 shows only Start");

  // Snapshot switches to replacement starting target; progress not yet reached.
  const t0 = h.nowMs;
  h.state.instances = [
    { id: "A", kind: "pty", worktree_id: "wt1", status: "stopped" },
    { id: "N", kind: "pty", worktree_id: "wt1", status: "starting", pid: 0, created_at: new Date(t0).toISOString() },
  ];
  h.state.activeInst = "N";
  h.state.replacements = { A: "N" };
  syncAndRender(h);
  assert.deepEqual(visibleActions(h), ["start"], "Stage 1 on starting target before progress/2s");
  assert.equal(h.els["restart-btn"].disabled, true);
  assert.equal(h.els["restart-btn"].getAttribute("aria-busy"), "true");

  const refreshCallsBeforeTimer = h.refreshCalls;
  h.advanceClock(1999);
  assert.deepEqual(visibleActions(h), ["start"], "at 1999ms still Stage 1 without any manual render");
  h.advanceClock(1);
  assert.deepEqual(visibleActions(h), ["start", "stop"], "2s one-shot timer switches to Stage 2 and renders header");
  assert.equal(h.els["stop-btn"].disabled, false, "Stage 2 Stop is enabled");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false");
  assert.equal(h.els["restart-btn"].disabled, true, "Stage 2 Start still busy disabled");
  assert.equal(h.els["restart-btn"].getAttribute("aria-busy"), "true");
  assert.equal(h.refreshCalls, refreshCallsBeforeTimer, "2s reveal timer never issues refresh or polling");
  assertHeaderInvariants(h, "Start Stage 2");

  // Backend ready: status leaves starting at elapsed >2s -> Start stops immediately, Stop only.
  h.state.instances = h.state.instances.map((i) => i.id === "N" ? { ...i, status: "running" } : i);
  syncAndRender(h);
  assert.deepEqual(visibleActions(h), ["stop"], "ready leaves only Stop");
  assert.equal(h.els["stop-btn"].disabled, false);
  assert.equal(h.api.startIntentById.size, 0, "reconcile drops startIntent once target leaves starting");

  // Fresh failure to terminal: immediately [Start][Delete].
  h.state.instances = [{ id: "N", kind: "pty", worktree_id: "wt1", status: "failed" }];
  syncAndRender(h);
  assert.deepEqual(visibleActions(h), ["del", "start"], "terminal failure gives Start+Delete");
  assertHeaderInvariants(h, "after Start failure");

  setInstance(h, "stopped");
  d.resolve({ id: "N" });
  await startP;
});

test("Start Stage 2 can also be triggered early by pid>0 or localSpawnDone; markStartSpawnDone never fabricates intent", async () => {
  const h = createHarness();
  // markStartSpawnDone without intent does nothing and creates nothing.
  h.api.markStartSpawnDone("no-such-intent");
  assert.equal(h.api.startIntentById.size, 0, "no intent fabricated for unknown id");

  setInstance(h, "starting", { pid: 0, created_at: new Date(h.nowMs).toISOString() });
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["start"], "external starting pid=0 starts in Stage 1");
  h.api.markStartSpawnDone("A"); // still no local intent -> no-op; localSpawnDone comes from intent only
  h.state.instances[0].pid = 4321;
  syncAndRender(h);
  assert.deepEqual(visibleActions(h), ["start", "stop"], "pid>0 in snapshot reveals Stop immediately");

  // localSpawnDone path via real restartOperation success inside restartInstance.
  const post = deferred();
  let localSpawnAtRefresh = null;
  const h2 = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/restart") return post.promise;
      return Promise.resolve({});
    },
  });
  h2.setRefreshImpl(() => {
    const entry = [...h2.api.startIntentById.values()][0];
    localSpawnAtRefresh = entry ? entry.localSpawnDone : "deleted";
    return Promise.resolve();
  });
  setInstance(h2, "stopped");
  const p = h2.api.restartInstance();
  assert.equal([...h2.api.startIntentById.values()][0].localSpawnDone, false, "localSpawnDone starts false");
  post.resolve({ id: "new-42" });
  await p;
  assert.equal(localSpawnAtRefresh, true, "restartOperation sets localSpawnDone=true before refresh()");
});

test("Start pre-commit failure clears startIntent immediately; 30s stuck window expires with unconfirmed notice", async () => {
  const err400 = Object.assign(new Error("pre-commit rejected"), { status: 400 });
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/restart") return Promise.reject(err400);
      return Promise.resolve({});
    },
  });
  setInstance(h, "stopped");
  await h.api.restartInstance();
  assert.equal(h.alerts.length, 1, "pre-commit error alerted once");
  assert.equal(h.api.startIntentById.size, 0, "failed startIntent removed immediately");
  assert.deepEqual(visibleActions(h), ["del", "start"]);
  assertHeaderInvariants(h, "after pre-commit failure");

  const hold = deferred();
  const h2 = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/restart") return hold.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h2, "stopped");
  const p = h2.api.restartInstance();
  assert.deepEqual(visibleActions(h2), ["start"]);
  h2.advanceClock(30000);
  assert.equal(h2.api.startIntentById.size, 0, "startIntent expires at 30s even without snapshot change");
  assert.equal(h2.api._getPendingNotice() !== null, true, "acquirePending 30s unconfirmed notice set");
  const notice = h2.els["instance-pending-notice"];
  assert.equal(notice.hidden, false);
  assert.match(notice.textContent, /Result unconfirmed/);
  assert.equal(notice.title, notice.textContent, "notice title carries full text");
  assertHeaderInvariants(h2, "after 30s expiry");
  setInstance(h2, "stopped");
  hold.resolve({ id: "late" });
  await p;
});

test("Start replacement association via replacements alias or restarted_from; real restartInstance selects returned new id", async () => {
  const h = createHarness();
  h.state.instances = [{ id: "N", status: "starting", restarted_from: "A", pid: 0, created_at: new Date(h.nowMs).toISOString() }];
  h.state.activeInst = "N";
  h.state.replacements = { A: "N" };
  h.api.startIntentById.set("A", { originID: "A", startedAt: h.nowMs - 3000, localSpawnDone: false, timerID: null, revealTimerDone: false });
  h.api.reconcileInstanceActionPhases();
  const ctx = h.api.buildInstancePhaseContext(h.state.instances[0]);
  assert.ok(ctx.startIntent && ctx.startIntent.originID === "A", "ctx associates startIntent via restarted_from/replacements");
  assert.equal(h.api.getInstanceActionModel(h.state.instances[0], ctx).show.stop, true, "associated startedAt 3s ago gives Stage 2 immediately");

  const h3 = createHarness();
  setInstance(h3, "stopped");
  await h3.api.restartInstance();
  assert.deepEqual(h3.apiCalls, [{ path: "/api/instances/restart", body: { id: "A" } }]);
  assert.deepEqual(h3.selected, ["new-42"]);
  assert.equal(h3.refreshCalls, 1);
});

// --- Stop sequences (Option C) --------------------------------------------------

test("Stop click on running immediately renders S1 Stop-only spinning and double click sends one POST", async () => {
  const d = deferred();
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return d.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  const p1 = h.api.stopInstance();
  const s = headerSnapshot(h);
  assert.deepEqual(s.visible, ["stop"]);
  assert.equal(s.stop.disabled, true);
  assert.equal(s.stop.busy, "true");
  assert.equal(s.stop.text, "Stop");
  assertHeaderInvariants(h, "Stop S1");
  assert.equal(h.api.instanceActionAllowedForId("Stop", "A"), false, "S1 busy blocks Stop re-entry");
  assert.equal(h.api.instanceActionAllowedForId("Restart", "A"), false);
  assert.equal(h.api.instanceActionAllowedForId("Delete", "A"), false);

  await h.api.stopInstance();
  await h.api.restartInstance();
  assert.equal(h.apiCalls.length, 1, "duplicate and cross-action clicks in S1 issue zero extra requests");
  assert.equal(h.apiCalls[0].path, "/api/instances/stop");
  setInstance(h, "stopped");
  d.resolve({});
  await p1;
});

test("Stop S1 survives 1s 409 stop_in_progress pending release and enters S2a at 2s via timer", async () => {
  const err409 = Object.assign(new Error("stop_in_progress"), { status: 409, body: { error: "stop_in_progress" } });
  let rejectStop;
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return new Promise((_, rej) => { rejectStop = rej; });
      return Promise.resolve({});
    },
  });
  h.setRefreshImpl(() => {
    h.state.instances = h.state.instances.map((i) => i.id === "A" ? { ...i, status: "stopping", stop_attempt_failed: false } : i);
    return Promise.resolve();
  });
  setInstance(h, "running");
  const p = h.api.stopInstance();
  h.advanceClock(1000);
  rejectStop(err409);
  await settle(20);
  await p;

  assert.equal(h.api.findPendingFor("A", ["stop"]), null, "409 released HTTP pending");
  assert.equal(h.api.instanceActionAllowedForId("Stop", "A"), false, "S1 guard still rejects right after 409");
  const after409 = headerSnapshot(h);
  assert.deepEqual(after409.visible, ["stop"]);
  assert.equal(after409.stop.busy, "true");
  assert.equal(after409.stop.disabled, true);
  assert.equal(h.api.stopIntentById.get("A").phase, "active", "409 settle did not set phase ready");

  h.advanceClock(4000); // t=5000ms -> S1 timer fires
  const s2a = headerSnapshot(h);
  assert.deepEqual(s2a.visible, ["stop"]);
  assert.equal(s2a.stop.busy, "false");
  assert.equal(s2a.stop.disabled, false);
  assert.equal(s2a.stop.text, "Stop");
  assert.equal(h.els["retry-stop-btn"].hidden, true, "S2a uses stop-btn, retry hidden");
  assertHeaderInvariants(h, "S2a at 5s");
});

test("S2a re-click while old HTTP still hung merges via acquirePending (no concurrent second POST) and old settle never unlocks new S1", async () => {
  const firstPost = deferred();
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return firstPost.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  const p1 = h.api.stopInstance();
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/instances/stop").length, 1);

  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopping", stop_attempt_failed: false }];
  syncAndRender(h);
  h.advanceClock(5000); // S1 timer -> S2a while old HTTP still hung
  assert.equal(h.els["stop-btn"].disabled, false, "S2a reached with old HTTP hung");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false");
  assert.equal(h.api.instanceActionAllowedForId("Stop", "A"), true, "S2a guard allows Stop even with hung old HTTP");

  const p2 = h.api.stopInstance();
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/instances/stop").length, 1, "re-click merges into hung HTTP: no concurrent double POST");
  assert.equal(h.api.stopIntentById.get("A").phase, "active");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true", "re-click immediately returns to S1 spinning");

  // Old request resolves late: its finally and old outer finally must NOT unlock the new S1.
  firstPost.resolve({});
  await settle(20);
  await p1;
  await p2;
  assert.equal(h.api.stopIntentById.get("A").phase, "active", "old settle left new stopIntent phase untouched");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true", "new S1 still spinning after old settle");
  assert.equal(h.els["stop-btn"].disabled, true);

  h.advanceClock(4999);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true", "new S1 own clock not reset by old timer");
  h.advanceClock(1);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false", "new S1 own 5s timer transitions to S2a");
  assert.equal(h.els["stop-btn"].disabled, false);
});

test("S2a re-click after old HTTP released sends one new POST and blocks immediate further clicks", async () => {
  const err409 = Object.assign(new Error("stop_in_progress"), { status: 409 });
  const d2 = deferred();
  let callNum = 0;
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") {
        callNum++;
        return callNum === 1 ? Promise.reject(err409) : d2.promise;
      }
      return Promise.resolve({});
    },
  });
  h.setRefreshImpl(() => {
    h.state.instances = h.state.instances.map((i) => i.id === "A" ? { ...i, status: "stopping", stop_attempt_failed: false } : i);
    return Promise.resolve();
  });
  setInstance(h, "running");
  await h.api.stopInstance();
  assert.equal(callNum, 1);
  h.advanceClock(5000); // S2a

  const pSecond = h.api.stopInstance();
  assert.equal(callNum, 2, "after old HTTP released, S2a click issues one fresh stop POST");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true");
  await h.api.stopInstance();
  assert.equal(callNum, 2, "new S1 blocks immediate third click");

  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopped" }];
  d2.resolve({});
  await pSecond;
});

test("S2b stop_attempt_failed beats timer immediately; Retry Stop click returns to S1 despite stale flag then reacts to fresh failure", async () => {
  const retryPost = deferred();
  let callNum = 0;
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") {
        callNum++;
        return callNum === 1 ? Promise.resolve({}) : retryPost.promise;
      }
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  // Start first stop without awaiting so first HTTP settles immediately, keeping status running->stopping via refresh.
  h.setRefreshImpl(() => Promise.resolve());
  const firstP = h.api.stopInstance();
  await firstP; // first HTTP resolved; on running with pendingHttp=false entry cleared
  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopping", stop_attempt_failed: false }];
  syncAndRender(h);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true", "back in S1 after observing stopping");

  // Simulate a fresh local active stopIntent for early-failure priority test:
  h.state.instances[0].stop_attempt_failed = true;
  h.state.instances[0].status = "stopping";
  syncAndRender(h);
  const externalEntry = h.api.stopIntentById.get("A");
  assert.ok(!externalEntry || externalEntry.phase === "ready", "external S2b needs no active local entry");
  const s2b = headerSnapshot(h);
  assert.deepEqual(s2b.visible, ["retry"]);
  assert.equal(s2b.retry.disabled, false);
  assert.equal(s2b.retry.busy, "false");
  assertHeaderInvariants(h, "S2b early failure");

  // Click Retry Stop while snapshot still has stale stop_attempt_failed=true and prior stop HTTP already settled.
  const retryP = h.api.stopInstance();
  assert.equal(callNum, 2, "Retry Stop issues a new stop POST");
  assert.deepEqual(visibleActions(h), ["stop"], "Retry Stop click immediately switches to Stop S1, not lingering Retry");
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true");
  assert.equal(h.els["stop-btn"].disabled, true);
  assert.equal(h.els["retry-stop-btn"].hidden, true);

  // Backend clears flag -> priorFailureCleared becomes true -> a later NEW failure flips to S2b without waiting 2s.
  h.state.instances[0].stop_attempt_failed = false;
  syncAndRender(h);
  assert.equal(h.api.stopIntentById.get("A").priorFailureCleared, true);
  h.advanceClock(100); // still well inside 5s
  h.state.instances[0].stop_attempt_failed = true;
  syncAndRender(h);
  assert.deepEqual(visibleActions(h), ["retry"], "fresh failure of current attempt immediately shows Retry Stop");

  h.state.instances[0].status = "stopped";
  retryPost.resolve({});
  await retryP;
});

test("Stop terminal priority at 300ms ignores timer and stale timer callback cannot resurrect S1; missing instance cleans intent", async () => {
  const d = deferred();
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return d.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  const p = h.api.stopInstance();
  const entry = h.api.stopIntentById.get("A");
  const oldTimerId = entry.timerID;
  const staleFn = h.timers.get(oldTimerId).fn;

  h.advanceClock(300);
  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopped" }];
  syncAndRender(h);
  assert.deepEqual(visibleActions(h), ["del", "start"], "terminal before 5s shows Start+Delete immediately");
  assert.equal(h.api.stopIntentById.size, 0, "terminal priority deletes stopIntent");
  assert.equal(h.timers.has(oldTimerId), false, "old timer cleared");

  staleFn(); // force-invoke stale callback even though timer was cleared
  assert.equal(h.api.stopIntentById.size, 0, "stale timer callback did not recreate stopIntent");
  assert.deepEqual(visibleActions(h), ["del", "start"], "header unchanged by stale timer callback");
  assertHeaderInvariants(h, "after stale timer invocation");

  // Instance disappears entirely from snapshot during stop intent.
  h.state.instances = [];
  syncAndRender(h);
  assert.equal(h.api.stopIntentById.size, 0);
  assert.deepEqual(visibleActions(h), []);

  setInstance(h, "stopped");
  d.resolve({});
  await p;
});

test("Start Stage 2 Stop cancel on starting shows only Stop spinning (never two spinners) and returns to P5 if cancel fails", async () => {
  const d = deferred();
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return d.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "starting", { pid: 88, created_at: new Date(h.nowMs).toISOString() });
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["start", "stop"], "precondition Stage 2");

  const p = h.api.stopInstance();
  const s = headerSnapshot(h);
  assert.deepEqual(s.visible, ["stop"]);
  assert.equal(s.stop.busy, "true");
  assert.equal(s.start.hidden, true, "Start hidden during stop intent on starting");
  assert.equal(s.busyIds.length, 1);

  // Cancel did not take effect: stop HTTP finishes and instance is back to running -> clear intent -> P5 Stop idle.
  h.state.instances[0].status = "running";
  d.resolve({});
  await p;
  assert.equal(h.api.stopIntentById.size, 0, "return to running clears stopIntent");
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].disabled, false);
});

test("External cross-tab starting and stopping use same machine via created_at, first-observed timers and failure flag", () => {
  const h = createHarness();
  // External starting with created_at 1s ago -> Stage 1; 2.5s ago -> Stage 2.
  setInstance(h, "starting", { pid: 0, created_at: new Date(h.nowMs - 1000).toISOString() });
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["start"], "external starting 1s Stage 1");

  setInstance(h, "starting", { pid: 0, created_at: new Date(h.nowMs - 2500).toISOString() });
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["start", "stop"], "external starting 2.5s Stage 2");
  assert.equal(h.els["stop-btn"].disabled, false);

  // Invalid created_at falls back to local first-observed clock and timer.
  setInstance(h, "starting", { pid: 0, created_at: "not-a-date" });
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["start"]);
  h.advanceClock(2000);
  assert.deepEqual(visibleActions(h), ["start", "stop"], "fallback observedStart timer reaches Stage 2 without poll");

  // External stopping observed at 0ms: S1; at 4999ms: S1; at 5000ms timer: S2a; terminal: clean.
  setInstance(h, "stopping", { stop_attempt_failed: false });
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true", "external stopping first window is S1 spinning");
  h.advanceClock(4999);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true");
  h.advanceClock(1);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false", "external stopping observed timer reaches S2a");
  assert.equal(h.els["stop-btn"].disabled, false);
  assert.ok(h.api.observedStoppingSince.has("A"));

  h.state.instances[0].status = "stopped";
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["del", "start"]);
  assert.equal(h.api.observedStoppingSince.has("A"), false, "observedStoppingSince cleaned on leaving stopping");

  setInstance(h, "stopping", { stop_attempt_failed: true });
  h.api.reconcileInstanceActionPhases();
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["retry"], "external stopping with failed attempt immediately shows Retry Stop");
});

test("Reconcile is idempotent and schedules no duplicate timers or intervals", () => {
  const h = createHarness();
  setInstance(h, "stopping", { stop_attempt_failed: false });
  h.api.stopIntentById.set("A", { id: "A", phase: "active", startedAt: h.nowMs, timerID: null, pendingHttp: true, priorFailureCleared: true });
  h.api.reconcileInstanceActionPhases();
  const entry = h.api.stopIntentById.get("A");
  const timerCountAfterFirst = h.timers.size;
  assert.ok(entry.timerID !== null && entry.timerID !== undefined, "local S1 entry got a timer");
  const tid = entry.timerID;
  for (let i = 0; i < 10; i++) h.api.reconcileInstanceActionPhases();
  assert.equal(entry.timerID, tid, "same timer handle kept across repeated reconciles");
  assert.equal(h.timers.size, timerCountAfterFirst, "no duplicate timers accumulated");

  // External observation Maps also stay idempotent.
  const h2 = createHarness();
  setInstance(h2, "stopping", { stop_attempt_failed: false });
  h2.api.reconcileInstanceActionPhases();
  const obsSince = h2.api.observedStoppingSince.get("A");
  const h2TimerCount = h2.timers.size;
  for (let i = 0; i < 10; i++) h2.api.reconcileInstanceActionPhases();
  assert.equal(h2.api.observedStoppingSince.get("A"), obsSince, "observedStoppingSince timestamp not reset");
  assert.equal(h2.timers.size, h2TimerCount, "no duplicate observation timers");
});

// --- Guards, Delete, focus, real refresh and renderTabs ------------------------

test("stale direct handler calls on disallowed states and pendingReplacement make zero API calls and skip confirm", async () => {
  const cases = [
    ["running", "restartInstance"], ["running", "deleteInstance"],
    ["unhealthy", "restartInstance"], ["stopped", "stopInstance"],
    ["starting", "restartInstance"], ["weird-future", "stopInstance"],
    ["weird-future", "restartInstance"], ["weird-future", "deleteInstance"], [null, "stopInstance"],
  ];
  for (const [status, fn] of cases) {
    const h = createHarness();
    setInstance(h, status);
    h.api.renderInstanceActions();
    await h.api[fn]();
    assert.equal(h.apiCalls.length, 0, `${fn} on ${String(status)}`);
    assert.equal(h.confirmCalls, 0, `delete guard precedes confirm on ${String(status)}`);
  }
  // stopping S1 (freshly observed) rejects Stop; S2a and S2b allow Stop.
  const s1 = createHarness();
  setInstance(s1, "stopping", { stop_attempt_failed: false });
  await s1.api.stopInstance();
  assert.equal(s1.apiCalls.length, 0, "S1 external stopping Stop click rejected");

  const ghost = createHarness();
  ghost.state.instances = [];
  ghost.state.activeInst = "ghost";
  await ghost.api.stopInstance();
  await ghost.api.restartInstance();
  await ghost.api.deleteInstance();
  assert.equal(ghost.apiCalls.length, 0);

  const repl = createHarness();
  setInstance(repl, "stopped");
  repl.state.replacements = { A: "missing-target" };
  repl.api.renderInstanceActions();
  assert.deepEqual(visibleActions(repl), []);
  assert.equal(repl.api.instanceActionAllowedForId("Restart", "A"), false);
  assert.equal(repl.api.instanceActionAllowedForId("Stop", "A"), false);
  assert.equal(repl.api.instanceActionAllowedForId("Delete", "A"), false);
  await repl.api.restartInstance();
  await repl.api.deleteInstance();
  assert.equal(repl.apiCalls.length, 0);
});

test("Delete confirm cancel has zero lock; OK spins only Delete (Start hidden), isolates other instances, blocks cross-action restart", async () => {
  const delD = deferred();
  let h;
  h = createHarness({
    confirmImpl: () => h.confirmImplResult,
    apiImpl(path) {
      if (path === "/api/instances/delete") return delD.promise;
      return Promise.resolve({});
    },
  });
  h.confirmImplResult = false;
  setInstance(h, "stopped");
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["del", "start"], "initial steady terminal header rendered");
  await h.api.deleteInstance();
  assert.equal(h.confirmCalls, 1);
  assert.equal(h.apiCalls.length, 0, "confirm cancel sends zero requests");
  assert.equal(h.api.deleteBusyIds.size, 0, "confirm cancel takes zero lock");
  assert.deepEqual(visibleActions(h), ["del", "start"]);

  h.confirmImplResult = true;
  const p = h.api.deleteInstance();
  assert.equal(h.api.deleteBusyIds.has("A"), true);
  const s = headerSnapshot(h);
  assert.deepEqual(s.visible, ["del"], "P1 shows only Delete while deleting");
  assert.equal(s.del.busy, "true");
  assert.equal(s.del.disabled, true);
  assertHeaderInvariants(h, "Delete busy P1");

  await h.api.restartInstance();
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/instances/restart").length, 0, "Restart blocked while Delete in flight on same id");

  // Other instance B not locked by A's delete.
  h.state.instances.push({ id: "B", kind: "pty", worktree_id: "wt1", status: "running" });
  h.state.activeInst = "B";
  h.api.renderInstanceActions();
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].disabled, false, "B Stop unaffected by A delete lock");
  assertHeaderInvariants(h, "B unaffected");

  setInstance(h, "stopped");
  h.state.activeInst = "B";
  h.state.instances = [{ id: "B", kind: "pty", worktree_id: "wt1", status: "running" }];
  delD.resolve({});
  await p;
  assert.equal(h.api.deleteBusyIds.size, 0, "delete lock released in finally");
});

test("Delete busy releases at 30s pending timeout even when delete POST stays hung", async () => {
  const delD = deferred();
  const h = createHarness({
    confirmImpl: () => true,
    apiImpl(path) {
      if (path === "/api/instances/delete") return delD.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "stopped");
  h.api.renderInstanceActions();

  const p = h.api.deleteInstance();
  assert.equal(h.api.deleteBusyIds.has("A"), true);
  assert.equal(h.els["delete-btn"].getAttribute("aria-busy"), "true");
  assert.equal(h.els["delete-btn"].disabled, true);

  h.advanceClock(30000);
  assert.equal(h.api.deleteBusyIds.has("A"), false, "30s timer also releases deleteBusyIds");
  assert.equal(h.api._pendingCount(), 0, "pending map entry removed at 30s");
  assert.ok(h.api._getPendingNotice() && h.api._getPendingNotice().text.includes("Result unconfirmed"), "30s unconfirmed notice preserved");
  assert.equal(h.els["delete-btn"].getAttribute("aria-busy"), "false", "Delete stops spinning at 30s bound");
  assert.equal(h.els["delete-btn"].disabled, false, "Delete enabled again after 30s timeout");
  assert.deepEqual(visibleActions(h), ["del", "start"], "steady terminal actions restored after 30s timeout");

  delD.resolve({ status: "ok" });
  await p;
  assert.equal(h.api.deleteBusyIds.size, 0);
});

test("Delete busy waits at most 5s for post-delete refresh when refresh hangs", async () => {
  const refreshD = deferred();
  const h = createHarness({
    confirmImpl: () => true,
    apiImpl(path) {
      if (path === "/api/instances/delete") return Promise.resolve({ status: "ok" });
      return Promise.resolve({});
    },
  });
  h.setRefreshImpl(() => refreshD.promise);
  setInstance(h, "stopped");

  const p = h.api.deleteInstance();
  await settle();
  assert.equal(h.api.deleteBusyIds.has("A"), true, "Delete busy held briefly while post-delete refresh is pending");
  assert.equal(h.els["delete-btn"].getAttribute("aria-busy"), "true");

  h.advanceClock(4999);
  await settle(2);
  assert.equal(h.els["delete-btn"].getAttribute("aria-busy"), "true", "still bounded below 5s");

  h.advanceClock(1);
  await settle();
  await p;
  assert.equal(h.api.deleteBusyIds.size, 0, "deleteBusyIds released after 5s refresh bound");
  assert.equal(h.api._pendingCount(), 0, "pending released after 5s refresh bound");
  assert.equal(h.els["delete-btn"].getAttribute("aria-busy"), "false", "Delete stops busy after 5s refresh bound");
  assert.equal(h.alerts.length, 0, "slow refresh on successful delete never alerts");
  assert.equal(h.api._getPendingNotice(), null, "5s refresh bound does not produce 30s unconfirmed notice");
  refreshD.resolve();
});

test("Delete non-409/404/410 error reconciles via bounded refresh before alerting", async () => {
  let h;
  let alertsAtRefresh = -1;
  h = createHarness({
    confirmImpl: () => true,
    apiImpl(path) {
      if (path === "/api/instances/delete") return Promise.reject(Object.assign(new Error("bad state"), { status: 400 }));
      return Promise.resolve({});
    },
    refreshImpl: () => {
      alertsAtRefresh = h.alerts.length;
      h.state.instances = [];
      return Promise.resolve();
    },
  });
  setInstance(h, "stopped");

  await h.api.deleteInstance();
  assert.equal(h.refreshCalls, 1, "error path runs one reconciliation refresh");
  assert.equal(alertsAtRefresh, 0, "refresh ran before alert");
  assert.equal(h.alerts.length, 1);
  assert.ok(String(h.alerts[0]).includes("bad state"), "original error still surfaced once");
  assert.equal(h.api.deleteBusyIds.size, 0);
  assert.equal(h.els["delete-btn"].getAttribute("aria-busy"), "false");
});

test("Stop S1 holds busy until 5000ms (aligns with 5s stop grace) and triggers one background refresh on timeout unlock", async () => {
  const d = deferred();
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return d.promise;
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  h.api.renderInstanceActions();
  const refreshBefore = h.refreshCalls;

  const p = h.api.stopInstance();
  h.advanceClock(4999);
  await settle(2);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true", "still S1 busy at 4999ms");
  assert.equal(h.els["stop-btn"].disabled, true);
  assert.equal(h.refreshCalls, refreshBefore, "no timeout sync refresh before 5s timer fires");

  h.advanceClock(1);
  await settle(20);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false", "S2a Stop enabled at 5s timeout");
  assert.equal(h.els["stop-btn"].disabled, false);
  assert.ok(h.refreshCalls > refreshBefore, "5s timeout triggers background refresh to sync status");
  const afterFirstSync = h.refreshCalls;
  h.advanceClock(3000);
  await settle(5);
  assert.equal(h.refreshCalls, afterFirstSync, "one-shot timer does not repeat sync refresh");

  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "running" }];
  d.resolve({});
  await p;
});

test("Terminal greys on Stop click frame and throughout stopping, restores on running return, starting-only never greys", async () => {
  const d = deferred();
  const h = createHarness({
    confirmImpl: () => true,
    apiImpl(path) {
      if (path === "/api/instances/stop") return d.promise;
      return Promise.resolve({});
    },
  });
  const term = h.document.getElementById("terminal-container");
  setInstance(h, "starting", { pid: 1, created_at: new Date(h.nowMs).toISOString() });
  h.api.renderWorkspace();
  assert.equal(term.style.opacity, "1", "starting-only instance is never greyed (issue #80)");
  assert.equal(term.style.filter, "none");

  setInstance(h, "running");
  h.api.renderWorkspace();
  const p = h.api.stopInstance();
  assert.equal(term.style.opacity, "0.6", "terminal greys immediately on Stop click frame before status flips");
  assert.equal(term.style.filter, "grayscale(100%)");

  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopping" }];
  h.api.renderWorkspace();
  assert.equal(term.style.opacity, "0.6", "terminal stays grey throughout stopping wait");
  assert.equal(term.style.filter, "grayscale(100%)");

  h.state.instances = [{ id: "A", kind: "pty", worktree_id: "wt1", status: "running" }];
  d.resolve({});
  await p;
  assert.equal(term.style.opacity, "1", "cancel failure back to running restores terminal brightness");
  assert.equal(term.style.filter, "none");
  setInstance(h, "stopped");
  h.api.renderWorkspace();
  assert.equal(term.style.opacity, "0.6", "terminal status keeps original grey style");
});

test("Header self-heal drops stale non-busy spin pseudo animation via reflow and restores focus; never touches busy or clean buttons", () => {
  const h = createHarness();
  setInstance(h, "stopped");
  const del = h.els["delete-btn"];
  let anims = [{ animationName: "spin" }];
  let lastOpts = null;
  let reflows = 0;
  let focusCalls = 0;
  del.getAnimations = (opts) => { lastOpts = opts; return anims; };
  Object.defineProperty(del, "offsetHeight", { configurable: true, get() { reflows++; return 27; } });
  del.focus = (o) => { focusCalls++; del._focusOpts = o; h.document.activeElement = del; };
  h.document.activeElement = del;

  h.api.renderInstanceActions();
  assert.deepEqual(lastOpts, { subtree: true }, "checks subtree animations to include ::before pseudo animation");
  assert.ok(reflows >= 2, "stale non-busy spin animation triggers display reflow cycle");
  assert.equal(del.hidden, false, "button visibility restored after reflow");
  assert.equal(del.getAttribute("aria-busy"), "false", "aria-busy unchanged");
  assert.equal(focusCalls, 1, "focused button regains focus after reflow");
  assert.deepEqual(del._focusOpts, { preventScroll: true });
  assert.equal(h.document.activeElement, del);

  // Simulate reflow cleared pseudo animation -> subsequent renders do nothing.
  del.getAnimations = (opts) => { lastOpts = opts; return []; };
  const reflowsAfterHeal = reflows;
  h.api.renderInstanceActions();
  assert.equal(reflows, reflowsAfterHeal, "no reflow when no stale spin animation present");
  assert.equal(focusCalls, 1, "focus untouched when no heal needed");

  // Busy button with spin animation must NEVER be touched by self-heal.
  anims = [{ animationName: "spin" }];
  del.getAnimations = (opts) => { lastOpts = opts; return anims; };
  h.api.deleteBusyIds.add("A");
  h.api.renderInstanceActions();
  assert.equal(reflows, reflowsAfterHeal, "busy spinner animation is never cleared by self-heal");
  assert.equal(del.getAttribute("aria-busy"), "true", "busy button stays aria-busy true");
});

test("first renderWorkspace throw still releases delete/start intent cleanup and alerts once", async () => {
  // Stop/restart/delete try/finally structure releases local intent state even when first render throws.
  const h = createHarness({ failFirstRenderWorkspace: true, confirmImpl: () => true });
  setInstance(h, "stopped");
  await h.api.restartInstance();
  assert.equal(h.alerts.length, 1, "first render throw caught and alerted");
  assert.equal(h.apiCalls.length, 0, "render throw before stopOperation/restartOperation makes zero API calls");
  assert.equal(h.api.startIntentById.size, 0, "startIntent cleaned in finally after render throw");

  const h2 = createHarness({ failFirstRenderWorkspace: true, confirmImpl: () => true });
  setInstance(h2, "running");
  await h2.api.stopInstance();
  assert.equal(h2.alerts.length, 1);
  assert.equal(h2.apiCalls.length, 0);
  assert.equal(h2.api.stopIntentById.size, 0, "stopIntent cleaned in finally after render throw");
});

test("rejected non-409 request alerts once and releases header busy state via reconcile", async () => {
  const h = createHarness({
    apiImpl(path) {
      if (path === "/api/instances/stop") return Promise.reject(new Error("network boom"));
      return Promise.resolve({});
    },
  });
  setInstance(h, "running");
  await h.api.stopInstance();
  assert.equal(h.alerts.length, 1, "network error alerted");
  // Instance still running and HTTP finished -> pre-transition entry cleared -> P5 idle Stop.
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].disabled, false);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false");
  assertHeaderInvariants(h, "after rejected stop");
});

test("focus fallback only when focused button becomes hidden: active tab then blur, never on busy-only changes", () => {
  const h = createHarness();
  const activeTab = { tabIndex: 0, focusCalls: 0, blurCalls: 0, focus(o) { this.focusCalls++; this._opts = o; h.document.activeElement = this; }, blur() {} };
  h.setActiveTab(activeTab);
  setInstance(h, "stopped");
  h.api.renderInstanceActions();

  // Focus Delete; transition to Delete busy (visible but disabled): must NOT move focus.
  h.document.activeElement = h.els["delete-btn"];
  h.api.deleteBusyIds.add("A");
  syncAndRender(h);
  assert.equal(h.document.activeElement, h.els["delete-btn"], "busy/disabled-only change does not steal focus");
  assert.equal(activeTab.focusCalls, 0);
  h.api.deleteBusyIds.delete("A");

  // Hide the focused button (running Stop -> terminal, or stopped Start -> P4): falls back to active tab.
  setInstance(h, "running");
  h.api.renderInstanceActions();
  activeTab.focusCalls = 0;
  h.document.activeElement = h.els["stop-btn"];
  h.state.instances = [{ id: "A", kind: "pty", status: "stopped" }];
  h.api.renderInstanceActions();
  assert.equal(h.document.activeElement, activeTab, "hidden Stop falls back to active tab");
  assert.equal(activeTab.tabIndex, -1);
  assert.equal(activeTab.focusCalls, 1);
  assert.deepEqual(activeTab._opts, { preventScroll: true });

  // No active tab -> blur focused button.
  const h2 = createHarness();
  h2.setActiveTab(null);
  setInstance(h2, "running");
  h2.api.renderInstanceActions();
  h2.document.activeElement = h2.els["stop-btn"];
  h2.state.activeInst = null;
  h2.state.instances = [];
  h2.api.renderInstanceActions();
  assert.equal(h2.els["stop-btn"].blurCalls, 1);
  assert.equal(h2.document.activeElement, null);

  // Focus elsewhere untouched.
  const h3 = createHarness();
  const other = { tabIndex: 0, focusCalls: 0, blurCalls: 0, focus() {}, blur() { this.blurCalls++; } };
  setInstance(h3, "running");
  h3.api.renderInstanceActions();
  h3.document.activeElement = other;
  setInstance(h3, "stopping");
  h3.api.renderInstanceActions();
  assert.equal(h3.document.activeElement, other);
  assert.equal(other.blurCalls, 0);
});

test("real renderTabs restores focus to fresh .tab.active across innerHTML replacement", () => {
  const h = createHarness({ useRealRenderTabs: true });
  setInstance(h, "running");
  h.api.renderTabs();
  const oldTab = h.els["tabs-container"]._activeTab;
  assert.ok(oldTab);
  h.document.activeElement = oldTab;
  h.api.renderTabs();
  const newTab = h.els["tabs-container"]._activeTab;
  assert.ok(newTab);
  assert.notEqual(newTab, oldTab);
  assert.equal(h.document.activeElement, newTab);
  assert.equal(newTab.tabIndex, -1);
  assert.equal(newTab.focusCalls, 1);
  assert.deepEqual(newTab._focusOpts, { preventScroll: true });
  assert.equal(oldTab.focusCalls, 0);

  const other = { tabIndex: 0, focusCalls: 0, blurCalls: 0, focus() { this.focusCalls++; }, blur() {} };
  setInstance(h, "running");
  h.api.renderTabs();
  h.document.activeElement = other;
  h.api.renderTabs();
  assert.equal(h.document.activeElement, other);
});

test("real refresh() reconciles before render and drives v2 sequence across polls and timer ticks", async () => {
  const queue = [
    [{ id: "A", kind: "pty", worktree_id: "wt1", status: "running", created_at: new Date(BASE_NOW).toISOString() }],
    [{ id: "A", kind: "pty", worktree_id: "wt1", status: "starting", pid: 0, created_at: new Date(BASE_NOW).toISOString() }],
    [{ id: "A", kind: "pty", worktree_id: "wt1", status: "running", created_at: new Date(BASE_NOW).toISOString() }],
    [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopping", stop_attempt_failed: false, created_at: new Date(BASE_NOW).toISOString() }],
    [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopped", created_at: new Date(BASE_NOW).toISOString() }],
  ];
  const h = createHarness({
    useRealRefresh: true,
    apiImpl(path) {
      if (path === "/api/instances") return Promise.resolve({ instances: queue.shift() || [{ id: "A", kind: "pty", worktree_id: "wt1", status: "stopped" }], version: 1 });
      if (path === "/api/worktrees") return Promise.resolve({ worktrees: [] });
      if (path === "/api/tags") return Promise.resolve({ tags: [] });
      if (path === "/api/branches") return Promise.resolve({ branches: [] });
      if (path === "/api/main") return Promise.resolve({ branch: "main" });
      return Promise.resolve({});
    },
  });
  h.state.activeInst = "A";
  await h.api.refresh();
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].disabled, false);

  await h.api.refresh(); // starting Stage 1
  assert.deepEqual(visibleActions(h), ["start"]);
  assert.equal(h.els["restart-btn"].getAttribute("aria-busy"), "true");
  h.advanceClock(2000); // external starting obs timer -> Stage 2 without waiting for poll
  assert.deepEqual(visibleActions(h), ["start", "stop"]);
  assert.equal(h.els["stop-btn"].disabled, false);

  await h.api.refresh(); // running ready
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].disabled, false);

  await h.api.refresh(); // stopping S1 external
  assert.deepEqual(visibleActions(h), ["stop"]);
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "true");
  h.advanceClock(5000); // S2a
  assert.equal(h.els["stop-btn"].getAttribute("aria-busy"), "false");
  assert.equal(h.els["stop-btn"].disabled, false);

  await h.api.refresh(); // stopped P6
  assert.deepEqual(visibleActions(h), ["del", "start"]);
  assertHeaderInvariants(h, "real refresh sequence end");
});

test("2000ms poll anchor untouched and acquirePending timeout no longer touches per-id Set", () => {
  assert.ok(indexSource.includes("setInterval(refresh, 2000)"));
  const acq = sliceBlockQuoted(inlineScript, "function acquirePending");
  assert.ok(!acq.includes("instanceActionInFlight"), "acquirePending timeout has no instanceActionInFlight reference");
  assert.ok(acq.includes("PENDING_CONFIRM_TIMEOUT_MS"), "acquirePending keeps 30s bounded timeout");
  assert.ok(acq.includes("Result unconfirmed"), "acquirePending keeps unconfirmed notice wording");
});
