// Behavioral tests for button-busy-ux non-header slices. PR2 covers Start
// modal Start createPending (isCreatePendingActive, syncPendingButtons
// disabled+aria-busy without touching Cancel/tabs, updateDshStartAvailability
// not unlocking Start mid-create) and DSH missing _chooseMissingAction/setBusy
// (npx + install busy with aria-busy on the triggering button only, two-step
// confirm without busy, anti-reentry, errorEl visible after unlock, install
// idle label restore, opToken stale-finally guard). PR3/PR4 append Worktree,
// tags, LLM and replacement Retry tests here.
// All code under test is loaded whole or sliced from shipped sources.
// Run: node --test testdata/button_busy_ux.test.mjs
// (wired into TestButtonBusyUXHandling in button_busy_ux_test.go).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");
const dshSource = readFileSync(join(staticDir, "kinds", "dsh_web.js"), "utf8");
const script = indexSource.slice(
  indexSource.lastIndexOf("<script>") + "<script>".length,
  indexSource.indexOf("</script>", indexSource.lastIndexOf("<script>")),
);
const styleBlock = indexSource.slice(indexSource.indexOf("<style>"), indexSource.indexOf("</style>"));

function sliceBlock(src, header) {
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

const settle = async (rounds = 10) => {
  for (let i = 0; i < rounds; i++) await Promise.resolve();
};

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

// --- Modal Start harness (index.html real slices) -------------------------------

function makeButtonStub(id, onclick, text) {
  const attrs = { onclick };
  return {
    id: id || "",
    dataset: {},
    textContent: text,
    disabled: false,
    getAttribute: (k) => (k in attrs ? attrs[k] : null),
    setAttribute: (k, v) => { attrs[k] = String(v); },
    _attrs: attrs,
  };
}

function createModalHarness({ remote = false, activeTab = "dsh-web", fetchDshCapability } = {}) {
  const startBtn = makeButtonStub("start-instance-btn", "doStartInstance()", "Start");
  const cancelBtn = makeButtonStub("start-cancel-btn", "closeModal('modal-start-instance')", "Cancel");
  const tabBtn = makeButtonStub("", "switchStartInstanceTab('terminal')", "Terminal");
  const warn = { hidden: true, textContent: "" };
  const activeTabEl = { dataset: { tab: activeTab } };
  const modal = {
    _buttons: [startBtn, cancelBtn, tabBtn],
    querySelector: (sel) => (sel === "#start-instance-btn" ? startBtn : null),
    querySelectorAll: (sel) => (sel === "button" ? modal._buttons : []),
  };
  const byId = {
    "modal-start-instance": modal,
    "dsh-remote-warning": warn,
  };
  const document = {
    getElementById: (id) => byId[id] || null,
    querySelector: (sel) => (sel === "#modal-start-instance .modal-tab.active" ? activeTabEl : null),
  };
  let nextTimer = 1;
  const fakeTimers = new Map();
  const fakeSetTimeout = (fn, ms) => { const id = nextTimer++; fakeTimers.set(id, { fn, ms }); return id; };
  const fakeClearTimeout = (id) => { fakeTimers.delete(id); };
  const delegateCalls = [];

  const factory = new Function(
    "document", "isRemoteAccess", "fetchDshCapability", "renderInstanceActions",
    "setTimeout", "clearTimeout", "alert", "state",
    `
    ${sliceStatement(script, "const PENDING_CONFIRM_TIMEOUT_MS")}
    let pendingAction = null;
    const pendingActionsByKey = new Map();
    let operationGeneration = 0;
    let pendingNotice = null;
    ${sliceBlock(script, "function pendingByGeneration")}
    ${sliceBlock(script, "function syncPendingActionMirror")}
    ${sliceBlock(script, "function acquirePending")}
    ${sliceBlock(script, "function releasePending")}
    ${sliceBlock(script, "function isCurrentPending")}
    ${sliceBlock(script, "function isCreatePendingActive")}
    ${sliceBlock(script, "function syncPendingButtons")}
    ${sliceBlock(script, "async function updateDshStartAvailability")}
    return { isCreatePendingActive, syncPendingButtons, updateDshStartAvailability, acquirePending, releasePending, pendingActionsByKey };
    `,
  );
  const api = factory(
    document,
    () => remote,
    fetchDshCapability || (async () => ({ remote_capable: true, min_remote_version: "0.2.0" })),
    (...args) => { delegateCalls.push(args); },
    fakeSetTimeout,
    fakeClearTimeout,
    () => {},
    { activeWT: "wt1" },
  );
  return { api, startBtn, cancelBtn, tabBtn, warn, activeTabEl, fakeTimers, delegateCalls };
}

test("PR2 CSS anchors: form-actions busy spinner in base and reduced-motion lists, busy opacity .85 over .55", () => {
  const baseAt = styleBlock.indexOf(".form-actions button[aria-busy=\"true\"]::before {");
  assert.ok(baseAt >= 0, "base ::before spinner block includes .form-actions selector");
  const baseRule = styleBlock.slice(styleBlock.lastIndexOf("}", baseAt) + 1, styleBlock.indexOf("}", baseAt) + 1);
  assert.ok(baseRule.includes("#instance-actions button[aria-busy=\"true\"]::before,"), "header and form-actions selectors merged in one rule block");

  const rmAt = styleBlock.indexOf("@media (prefers-reduced-motion: reduce)");
  const rmEnd = styleBlock.indexOf("}", styleBlock.indexOf("animation: none", rmAt));
  const rmBlock = styleBlock.slice(rmAt, rmEnd + 1);
  assert.ok(rmBlock.includes(".form-actions button[aria-busy=\"true\"]::before"), "reduced-motion includes .form-actions busy ::before");

  const nonBusyAt = styleBlock.indexOf(".form-actions button:disabled {");
  const nonBusyRule = styleBlock.slice(nonBusyAt, styleBlock.indexOf("}", nonBusyAt) + 1);
  assert.ok(nonBusyRule.includes("opacity: 0.55;"), "non-busy form-actions disabled stays .55");

  const busyAt = styleBlock.indexOf(".form-actions button:disabled[aria-busy=\"true\"] {");
  assert.ok(busyAt >= 0, "busy disabled form-actions rule exists");
  const busyRule = styleBlock.slice(busyAt, styleBlock.indexOf("}", busyAt) + 1);
  assert.ok(busyRule.includes("opacity: 0.85;") && busyRule.includes("cursor: progress;"), "busy disabled form-actions rule .85/progress");
  assert.ok(busyAt > nonBusyAt, "busy rule comes after .55 rule");

  assert.ok(indexSource.includes('<button class="primary" id="start-instance-btn" onclick="doStartInstance()">Start</button>'), "modal Start label and onclick unchanged");
});

test("isCreatePendingActive iterates pendingActionsByKey without array spread and ignores timedOut/non-create", () => {
  const h = createModalHarness();
  const src = sliceBlock(script, "function isCreatePendingActive");
  assert.ok(!src.includes("[..."), "isCreatePendingActive does not spread pendingActionsByKey values into array");
  assert.equal(h.api.isCreatePendingActive(), false);
  const acq = h.api.acquirePending({ createPending: true, worktreeID: "wt1", action: "create" });
  assert.equal(h.api.isCreatePendingActive(), true, "active createPending detected");
  acq.pending.timedOut = true;
  assert.equal(h.api.isCreatePendingActive(), false, "timedOut createPending ignored");
  acq.pending.timedOut = false;
  h.api.releasePending(acq.pending.generation);
  assert.equal(h.api.isCreatePendingActive(), false, "released createPending ignored");
});

test("syncPendingButtons writes modal Start disabled and aria-busy during createPending only and keeps Cancel/tabs usable", () => {
  const h = createModalHarness();
  h.api.syncPendingButtons();
  assert.equal(h.startBtn.disabled, false);
  assert.equal(h.startBtn.getAttribute("aria-busy"), "false");
  assert.equal(h.delegateCalls.length, 1, "header delegation invoked via renderInstanceActions reference");

  const acq = h.api.acquirePending({ createPending: true, worktreeID: "wt1", action: "create" });
  assert.equal(h.startBtn.disabled, true, "modal Start disabled synchronously inside acquirePending");
  assert.equal(h.startBtn.getAttribute("aria-busy"), "true", "modal Start aria-busy=true");
  assert.equal(h.startBtn.textContent, "Start", "modal Start label never changes");
  assert.equal(h.cancelBtn.disabled, false, "L2 Cancel stays enabled during createPending");
  assert.equal(h.tabBtn.disabled, false, "modal tabs stay enabled during createPending");
  assert.equal(h.cancelBtn.getAttribute("aria-busy"), null, "non-submit Cancel not marked aria-busy");

  h.api.releasePending(acq.pending.generation);
  assert.equal(h.startBtn.disabled, false);
  assert.equal(h.startBtn.getAttribute("aria-busy"), "false");
  assert.equal(h.cancelBtn.disabled, false);
});

test("updateDshStartAvailability never unlocks modal Start while createPending active (non-remote and remote pass exits)", async () => {
  // Non-remote exit.
  const hLocal = createModalHarness({ remote: false, activeTab: "dsh-web" });
  const acqL = hLocal.api.acquirePending({ createPending: true, worktreeID: "wt1", action: "create" });
  await hLocal.api.updateDshStartAvailability();
  assert.equal(hLocal.startBtn.disabled, true, "non-remote branch keeps Start disabled while createPending active");
  assert.equal(hLocal.startBtn.getAttribute("aria-busy"), "true");
  hLocal.api.releasePending(acqL.pending.generation);
  await hLocal.api.updateDshStartAvailability();
  assert.equal(hLocal.startBtn.disabled, false, "non-remote branch re-enables Start once createPending released");

  // Remote dsh probe in flight, resolves capable mid-create.
  const capD = deferred();
  const hRemote = createModalHarness({ remote: true, activeTab: "dsh-web", fetchDshCapability: () => capD.promise });
  await (async () => {
    const acqR = hRemote.api.acquirePending({ createPending: true, worktreeID: "wt1", action: "create" });
    const probeP = hRemote.api.updateDshStartAvailability();
    assert.equal(hRemote.startBtn.disabled, true, "probe pending disables Start");
    assert.equal(hRemote.warn.hidden, false, "Checking warning shown");
    assert.match(hRemote.warn.textContent, /Checking dsh version/);
    capD.resolve({ remote_capable: true, min_remote_version: "0.2.0" });
    await probeP;
    assert.equal(hRemote.startBtn.disabled, true, "late capability pass return must NOT unlock Start during createPending");
    assert.equal(hRemote.warn.hidden, true, "capability pass hides warning (not a busy indicator)");
    hRemote.api.releasePending(acqR.pending.generation);
    await hRemote.api.updateDshStartAvailability();
    assert.equal(hRemote.startBtn.disabled, false, "capability pass without createPending enables Start");
  })();

  // Capability blocked branches stay disabled regardless of createPending.
  const hBlocked = createModalHarness({
    remote: true,
    activeTab: "dsh-web",
    fetchDshCapability: async () => ({ remote_capable: false, min_remote_version: "0.2.0", version: "0.1.0" }),
  });
  await hBlocked.api.updateDshStartAvailability();
  assert.equal(hBlocked.startBtn.disabled, true, "remote-incapable branch keeps Start disabled without busy");
  assert.equal(hBlocked.startBtn.getAttribute("aria-busy"), null, "capability-blocked Start is not aria-busy (never ran syncPendingButtons)");
});

// --- DSH missing harness (whole dsh_web.js in new Function) ---------------------

function createDshMissingHarness({ apiImpl, restartImpl } = {}) {
  const buttons = [
    makeButtonStub("dsh-missing-npx", "dshWebChooseMissingAction('npx')", "Launch with npx (recommended)"),
    makeButtonStub("dsh-missing-install", "dshWebChooseMissingAction('install')", "Install now (npm install -g)"),
    makeButtonStub("", "dshWebCloseMissingDialog()", "Cancel"),
    makeButtonStub("", "dshWebCloseMissingDialog()", "close-icon"),
  ];
  buttons[3].className = "modal-close-btn";
  buttons[0].className = "primary";
  const dlg = {
    id: "modal-dsh-missing",
    open: true,
    showModal() { this.open = true; },
    close() { this.open = false; },
    querySelectorAll(sel) { return sel === "button" ? buttons : []; },
  };
  const byId = {
    "modal-dsh-missing": dlg,
    "dsh-missing-title": { textContent: "" },
    "dsh-missing-body": { textContent: "" },
    "dsh-missing-npx": buttons[0],
    "dsh-missing-install": buttons[1],
    "dsh-missing-progress": { hidden: true, textContent: "" },
    "dsh-missing-error": { hidden: true, textContent: "" },
  };
  const document = { getElementById: (id) => byId[id] || null };
  const apiCalls = [];
  const restartCalls = [];
  const api = (path, opts) => {
    apiCalls.push({ path, body: opts && opts.body ? JSON.parse(opts.body) : undefined });
    return apiImpl ? apiImpl(path, opts) : Promise.resolve({});
  };
  const restartOperation = (id) => {
    restartCalls.push(id);
    return restartImpl ? restartImpl(id) : Promise.resolve({ ok: true, newID: "new-id" });
  };
  const window = { registerRenderer() {} };
  const load = new Function("window", "document", "api", "restartOperation", "setTimeout", "clearTimeout",
    dshSource + "\n;return { DshWebRenderer, dshRenderer };");
  const loaded = load(window, document, api, restartOperation, () => 1, () => {});
  const renderer = new loaded.DshWebRenderer();
  renderer._dialogShownFor = "inst-1";
  return {
    renderer,
    DshWebRenderer: loaded.DshWebRenderer,
    dlg, byId, buttons, apiCalls, restartCalls,
    npxBtn: buttons[0], installBtn: buttons[1], cancelBtn: buttons[2], closeBtn: buttons[3],
    progress: byId["dsh-missing-progress"], errorEl: byId["dsh-missing-error"],
  };
}

test("DSH missing npx: first frame sets progress, spinner aria-busy on npx only, all buttons disabled, anti-reentry, clean close and unlock", async () => {
  const launchD = deferred();
  const restartD = deferred();
  const h = createDshMissingHarness({
    apiImpl: (path) => {
      if (path === "/api/instances/dsh/launch") return launchD.promise;
      throw new Error("unexpected api path " + path);
    },
    restartImpl: () => restartD.promise,
  });
  h.errorEl.hidden = false;
  h.errorEl.textContent = "previous error";

  const p = h.renderer._chooseMissingAction("inst-1", "npx");
  assert.equal(h.renderer._missingActionInFlight, true, "busy flag set synchronously before first await");
  assert.equal(h.apiCalls.length, 1);
  assert.deepEqual(h.apiCalls[0], { path: "/api/instances/dsh/launch", body: { id: "inst-1", mode: "npx" } });
  assert.equal(h.progress.hidden, false);
  assert.equal(h.progress.textContent, "Launching with npx…", "npx launch progress string exact U+2026");
  for (const b of h.buttons) {
    assert.equal(b.disabled, true, `button ${b.id || b.textContent} disabled during busy`);
  }
  assert.equal(h.npxBtn.getAttribute("aria-busy"), "true", "npx button carries spinner aria-busy");
  for (const b of [h.installBtn, h.cancelBtn, h.closeBtn]) {
    assert.equal(b.getAttribute("aria-busy"), "false", `non-trigger button ${b.textContent} has aria-busy=false (no spinner)`);
  }
  assert.equal(h.errorEl.hidden, true, "entering busy hides prior errorEl");

  // Re-entrant calls during busy are ignored before any branch.
  await h.renderer._chooseMissingAction("inst-1", "npx");
  await h.renderer._chooseMissingAction("inst-1", "install");
  assert.equal(h.apiCalls.length, 1, "re-entrant npx/install calls send zero extra requests");
  assert.equal(h.installBtn.textContent, "Install now (npm install -g)", "re-entrant install did not alter confirm label");

  launchD.resolve({ status: "ok" });
  await settle(5);
  assert.equal(h.progress.hidden, false);
  assert.equal(h.progress.textContent, "Restarting the instance…", "launch success switches progress to restarting stage");
  assert.deepEqual(h.restartCalls, ["inst-1"], "shared restartOperation invoked with original id");
  assert.equal(h.npxBtn.getAttribute("aria-busy"), "true", "npx button keeps spinner through restart leg");

  restartD.resolve({ ok: true, newID: "new-1" });
  await p;
  assert.equal(h.dlg.open, false, "successful restart closes missing dialog");
  assert.equal(h.renderer._missingActionInFlight, false, "busy flag cleared in finally after success close");
  for (const b of h.buttons) {
    assert.equal(b.disabled, false, "buttons re-enabled in finally for next open");
    assert.equal(b.getAttribute("aria-busy"), "false", "all aria-busy reset to false");
  }
  assert.equal(h.installBtn.textContent, "Install now (npm install -g)");
  assert.equal(h.progress.hidden, true);
  assert.equal(h.errorEl.hidden, true, "success path leaves errorEl hidden");
});

test("DSH missing npx failure: setBusy(false) never hides errorEl afterwards and install idle text is restored", async () => {
  const h = createDshMissingHarness({
    apiImpl: () => Promise.reject(new Error("npx spawn denied")),
  });
  await h.renderer._chooseMissingAction("inst-1", "npx");
  assert.equal(h.renderer._missingActionInFlight, false);
  assert.equal(h.progress.hidden, true);
  assert.equal(h.errorEl.hidden, false, "errorEl visible after failed npx");
  assert.equal(h.errorEl.textContent, "npx spawn denied");
  for (const b of h.buttons) {
    assert.equal(b.disabled, false);
    assert.equal(b.getAttribute("aria-busy"), "false");
  }
  assert.equal(h.installBtn.textContent, "Install now (npm install -g)");
  assert.equal(h.restartCalls.length, 0, "launch failure never reaches restartOperation");
  assert.equal(h.dlg.open, true, "dialog stays open on failure so user can retry or cancel");
});

test("DSH missing install: first click confirm-only (no busy), second click busy on install, restart failure shows error after unlock and restores idle label", async () => {
  const installD = deferred();
  const restartD = deferred();
  const h = createDshMissingHarness({
    apiImpl: (path) => {
      if (path === "/api/instances/dsh/install") return installD.promise;
      throw new Error("unexpected api path " + path);
    },
    restartImpl: () => restartD.promise,
  });

  await h.renderer._chooseMissingAction("inst-1", "install");
  assert.equal(h.apiCalls.length, 0, "first install click sends zero install POST");
  assert.equal(h.renderer._missingActionInFlight, false, "first install click never sets busy");
  assert.equal(h.installBtn.disabled, false);
  assert.equal(h.installBtn.getAttribute("aria-busy"), null, "first click leaves install aria-busy untouched");
  assert.match(h.installBtn.textContent, /^Confirm install\?/);

  const secondP = h.renderer._chooseMissingAction("inst-1", "install");
  assert.equal(h.apiCalls.length, 1, "second click sends one install POST");
  assert.equal(h.renderer._missingActionInFlight, true);
  assert.equal(h.installBtn.getAttribute("aria-busy"), "true", "install is triggering busy button");
  assert.equal(h.npxBtn.getAttribute("aria-busy"), "false", "npx button disabled but not spinning");
  assert.equal(h.npxBtn.disabled, true);
  assert.equal(h.progress.hidden, false);
  assert.equal(h.progress.textContent, "Running npm install -g @deepseek-ai/dsh …");

  // Third click during busy cannot re-enter confirm branch or POST.
  await h.renderer._chooseMissingAction("inst-1", "install");
  assert.equal(h.apiCalls.length, 1, "no duplicate install POST while busy");
  assert.equal(h.installBtn.getAttribute("aria-busy"), "true");

  installD.resolve({ resolved_bin: "/synthetic/bin/dsh" });
  await settle(5);
  assert.equal(h.progress.textContent, "Installed: /synthetic/bin/dsh — restarting the instance…", "install resolved progress preserved");
  assert.deepEqual(h.restartCalls, ["inst-1"]);
  assert.equal(h.installBtn.getAttribute("aria-busy"), "true", "install stays busy through restart leg");

  restartD.resolve({ ok: false, error: new Error("restart failed after install") });
  await secondP;
  assert.equal(h.renderer._missingActionInFlight, false);
  assert.equal(h.installBtn.disabled, false);
  assert.equal(h.installBtn.getAttribute("aria-busy"), "false");
  assert.equal(h.installBtn.textContent, "Install now (npm install -g)", "install idle label restored after busy");
  assert.equal(h.progress.hidden, true);
  assert.equal(h.errorEl.hidden, false, "restart failure error visible after busy release");
  assert.equal(h.errorEl.textContent, "restart failed after install", "error not swallowed by setBusy(false)");
  assert.equal(h.dlg.open, true);
});

test("DSH missing Cancel branch closes dialog without busy or API", async () => {
  const h = createDshMissingHarness();
  await h.renderer._chooseMissingAction("inst-1", "cancel");
  assert.equal(h.dlg.open, false);
  assert.equal(h.renderer._dismissedMissingFor, "inst-1");
  assert.equal(h.renderer._missingActionInFlight, false);
  assert.equal(h.apiCalls.length, 0);
  assert.equal(h.restartCalls.length, 0);
});

test("DSH missing stale operation finally (token mismatch) cannot clear newer operation busy state", async () => {
  const launchD1 = deferred();
  const restartD1 = deferred();
  const launchD2 = deferred();
  let launchCalls = 0;
  const h = createDshMissingHarness({
    apiImpl: () => {
      launchCalls++;
      return launchCalls === 1 ? launchD1.promise : launchD2.promise;
    },
    restartImpl: () => restartD1.promise,
  });
  const p1 = h.renderer._chooseMissingAction("inst-1", "npx");
  launchD1.resolve({ status: "ok" });
  await settle(5);
  assert.deepEqual(h.restartCalls, ["inst-1"], "op1 reached restartOperation (held by restartD1)");

  // Op1 is awaiting restartOperation; force external busy reset + start op2 to supersede opToken.
  h.renderer._missingActionInFlight = false;
  const p2 = h.renderer._chooseMissingAction("inst-1", "npx");
  assert.equal(h.renderer._missingOpToken, 2);
  assert.equal(h.renderer._missingActionInFlight, true);
  assert.equal(h.npxBtn.getAttribute("aria-busy"), "true");

  // Now let op1's restart settle with failure -> op1 catch/finally runs with stale opToken=1.
  restartD1.resolve({ ok: false, error: new Error("stale op1 failure") });
  await p1;
  assert.equal(h.renderer._missingActionInFlight, true, "stale op1 finally did NOT clear op2 busy flag");
  assert.equal(h.npxBtn.getAttribute("aria-busy"), "true", "op2 npx spinner untouched by stale op1 finally");
  assert.equal(h.npxBtn.disabled, true, "op2 buttons remain disabled");
  assert.notEqual(h.errorEl.textContent, "stale op1 failure", "stale op1 failure text not written over op2");

  h.dlg.open = true;
  launchD2.resolve({ status: "ok" });
  await p2;
  assert.equal(h.renderer._missingActionInFlight, false, "op2 finally clears its own busy cleanly");
});

// --- PR3 Worktree / Import / Dirty / tags harness (index.html real slices) -----

function sliceEscapeHtml(src) {
  const start = src.indexOf("const escapeHtml");
  assert.notEqual(start, -1, 'source no longer contains "const escapeHtml"');
  const end = src.indexOf('");', src.indexOf("&#39;", start));
  assert.notEqual(end, -1, "no escapeHtml terminator found");
  return src.slice(start, end + 3);
}

const PENCIL_SVG = '<svg viewBox="0 0 24 24" width="12" height="12" stroke="currentColor" stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round"><path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"></path><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z"></path></svg>';

function makeWtNode(tag = "div") {
  const el = {
    tagName: tag.toUpperCase(),
    id: "",
    _classSet: new Set(),
    textContent: "",
    title: "",
    disabled: false,
    hidden: false,
    value: "",
    checked: false,
    open: false,
    dataset: {},
    style: { cssText: "", display: "" },
    children: [],
    parentNode: null,
    _listeners: {},
    _attrs: {},
    _innerHTML: "",
    showModalCalls: 0,
  };
  Object.defineProperty(el, "className", {
    configurable: true,
    get() { return [...el._classSet].join(" "); },
    set(v) { el._classSet = new Set(String(v).split(/\s+/).filter(Boolean)); },
  });
  Object.defineProperty(el, "innerHTML", {
    configurable: true,
    get() { return el._innerHTML; },
    set(v) {
      el._innerHTML = String(v);
      el.children = [];
    },
  });
  el.classList = {
    add: (c) => el._classSet.add(c),
    remove: (c) => el._classSet.delete(c),
    contains: (c) => el._classSet.has(c),
    toggle: (c, force) => {
      const on = force === undefined ? !el._classSet.has(c) : !!force;
      if (on) el._classSet.add(c); else el._classSet.delete(c);
      return on;
    },
  };
  el.setAttribute = (k, v) => { el._attrs[k] = String(v); };
  el.getAttribute = (k) => (k in el._attrs ? el._attrs[k] : null);
  el.addEventListener = (type, fn) => {
    (el._listeners[type] || (el._listeners[type] = [])).push(fn);
  };
  el.appendChild = (child) => {
    el.children.push(child);
    child.parentNode = el;
    return child;
  };
  el.showModal = function () {
    this.open = true;
    this.showModalCalls++;
    if (this._onShowModal) this._onShowModal();
  };
  el.close = function () {
    const wasOpen = this.open;
    this.open = false;
    if (wasOpen && this._listeners.close) {
      for (const fn of this._listeners.close.slice()) fn({ type: "close", target: this });
    }
  };
  return el;
}

function dispatchDialogEvent(dlg, type) {
  const ev = {
    type,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    target: dlg,
  };
  for (const fn of (dlg._listeners[type] || []).slice()) fn(ev);
  return ev;
}

function collectRowButtons(list) {
  const out = [];
  const walk = (node) => {
    if (node.classList && node.classList.contains("import-row-submit")) out.push(node);
    for (const c of node.children || []) walk(c);
  };
  walk(list);
  return out;
}

function createWtHarness(options = {}) {
  const byId = {};
  const add = (id, tag) => {
    const el = makeWtNode(tag || "div");
    el.id = id;
    byId[id] = el;
    return el;
  };
  const wtList = add("wt-list");
  let wtListWrites = 0;
  Object.defineProperty(wtList, "innerHTML", {
    get() { return wtList._innerHTML; },
    set(v) { wtList._innerHTML = String(v); wtListWrites++; },
  });

  const createDlg = add("modal-create-wt", "dialog");
  const createCancel = makeButtonStub("", "closeModal('modal-create-wt')", "Cancel");
  const createSubmit = makeButtonStub("wt-create-submit", "doCreateWorktree()", "Create");
  createSubmit.className = "primary";
  const createClose = makeButtonStub("", "closeModal('modal-create-wt')", "");
  createClose.className = "modal-close-btn";
  const aiGenBtn = makeButtonStub("btnAIGenerate", "generateBranchName()", "AI Generate");
  const llmBtn = makeButtonStub("btnLLMSettings", "openLLMSettingsDialog()", "LLM Settings");
  createDlg._buttons = [aiGenBtn, llmBtn, createCancel, createSubmit, createClose];
  createDlg.querySelectorAll = (sel) => (sel === "button" ? createDlg._buttons.slice() : []);
  byId["wt-create-submit"] = createSubmit;
  byId["btnAIGenerate"] = aiGenBtn;
  byId["btnLLMSettings"] = llmBtn;

  const importDlg = add("modal-import-wt", "dialog");
  const importCancel = makeButtonStub("", "closeModal('modal-import-wt')", "Cancel");
  const importSubmit = makeButtonStub("wt-import-submit", "doImportWorktree()", "Import");
  importSubmit.className = "primary";
  importSubmit.dataset.importKey = "manual";
  const importClose = makeButtonStub("", "closeModal('modal-import-wt')", "");
  importClose.className = "modal-close-btn";
  importDlg._buttons = [importCancel, importSubmit, importClose];
  importDlg.querySelectorAll = (sel) => (sel === "button" ? importDlg._buttons.slice() : []);
  byId["wt-import-submit"] = importSubmit;
  const importList = add("import-candidates");
  importList.style.display = "none";
  importDlg._onShowModal = () => { if (options.logOrder) options.logOrder.push("showModal:import"); };

  const dirtyDlg = add("modal-wt-dirty", "dialog");
  const forceBtn = makeButtonStub("wt-dirty-force", "forceDeleteDirtyWorktree()", "Force delete");
  forceBtn.className = "danger";
  const dirtyCancel = makeButtonStub("", "closeWorktreeDirtyDialog()", "Cancel");
  const dirtyClose = makeButtonStub("", "closeWorktreeDirtyDialog()", "");
  dirtyClose.className = "modal-close-btn";
  dirtyDlg.querySelectorAll = (sel) => (sel === "button" ? [forceBtn, dirtyCancel, dirtyClose] : []);
  byId["wt-dirty-force"] = forceBtn;

  for (const id of ["wt-dirty-summary", "wt-dirty-ignored", "wt-dirty-porcelain", "wt-dirty-error"]) {
    add(id).hidden = id === "wt-dirty-error";
  }
  add("wtTask").value = "task desc";
  add("wtBaseSelect").value = "develop";
  add("wtBaseCustom").value = "custom";
  add("wtAdopt").checked = false;
  add("wtBranchName").value = "feat/x";
  add("wtBranchPreview").textContent = "Branch name preview";
  add("wtImportName").value = "";
  const tagsBtn = add("template-edit-btn", "span");
  tagsBtn.className = "wt-action-btn";
  tagsBtn.innerHTML = PENCIL_SVG;
  tagsBtn.setAttribute = (k, v) => { tagsBtn._attrs = tagsBtn._attrs || {}; tagsBtn._attrs[k] = String(v); };
  tagsBtn.getAttribute = (k) => (tagsBtn._attrs && k in tagsBtn._attrs ? tagsBtn._attrs[k] : null);

  const document = {
    getElementById: (id) => byId[id] || null,
    createElement: (tag) => makeWtNode(tag),
    querySelectorAll: (sel) => {
      if (sel === "#wt-import-submit, #import-candidates .import-row-submit") {
        return [importSubmit, ...collectRowButtons(importList)];
      }
      return [];
    },
  };

  const state = {
    activeWT: "w1",
    worktrees: [
      { id: "w1", name: "wt-one", branch: "feat/a" },
      { id: "w2", name: "wt-two", branch: "feat/b" },
    ],
    mainRepo: null,
    mainRepoSettled: true,
    renamingWT: null,
    renamingWTValue: "",
    diverged: {},
  };

  let nextTimerID = 1;
  const timers = new Map();
  const fakeSetTimeout = (fn, ms = 0) => { const id = nextTimerID++; timers.set(id, { id, fn, ms }); return id; };
  const fakeClearTimeout = (id) => { timers.delete(id); };
  function fireTimerByDelay(ms) {
    const hit = [...timers.values()].find((t) => t.ms === ms);
    if (!hit) throw new Error("no scheduled timer with ms=" + ms + " (have " + [...timers.values()].map((t) => t.ms).join(",") + ")");
    timers.delete(hit.id);
    hit.fn();
    return hit;
  }

  const apiCalls = [];
  const alerts = [];
  const confirmMsgs = [];
  const selectedIds = [];
  let confirmResult = options.confirmResult !== undefined ? options.confirmResult : true;
  const orderLog = [];
  let refreshCalls = 0;

  const api = (path, opts = {}) => {
    apiCalls.push({ path, body: opts.body ? JSON.parse(opts.body) : undefined, signal: opts.signal });
    return (options.apiImpl || (() => Promise.resolve({ id: "new-wt", ignored_destroyed: 0 })))(path, opts);
  };
  const refresh = async () => {
    refreshCalls++;
    orderLog.push("refresh");
    if (options.refreshImpl) await options.refreshImpl();
  };
  const confirm = (msg) => { confirmMsgs.push(msg); return confirmResult; };
  const alertFn = (m) => { alerts.push(String(m)); orderLog.push("alert"); };
  const selectWorktreeByID = (id) => { selectedIds.push(id); orderLog.push("select:" + id); };
  const closeModalSpy = null; // real closeModal sliced; track close via dialog close wrapper below
  for (const d of [createDlg, importDlg, dirtyDlg]) {
    const origClose = d.close;
    d.close = function () {
      orderLog.push("close:" + d.id);
      origClose.call(d);
    };
  }

  const dirtyCancelListenerCode = (() => {
    const start = script.indexOf("        document.getElementById('modal-wt-dirty').addEventListener('cancel'");
    assert.ok(start >= 0, "dirty cancel listener anchor present");
    const end = script.indexOf("});", start);
    return script.slice(start, end + 3);
  })();

  const factory = new Function(
    "document", "window", "state", "api", "alert", "confirm", "refresh",
    "selectWorktreeByID", "selectWorktree", "MAIN_WT_ID", "isRemoteAccess",
    "divergeBadges", "updateAIGenerateButtonState", "switchStartInstanceTab",
    "console", "AbortController", "setTimeout", "clearTimeout",
    `
    ${sliceStatement(script, "let loadingActions")}
    ${sliceStatement(script, "const buttonBusyRuns")}
    ${sliceStatement(script, "const IMPORT_SCAN_TIMEOUT_MS")}
    ${sliceStatement(script, "let importScanSeq")}
    ${sliceStatement(script, "let dirtyDeleteID")}
    ${sliceEscapeHtml(script)}
    ${sliceBlock(script, "function runWithButtonBusy")}
    ${sliceBlock(script, "function isButtonBusyTimeoutOrNetwork")}
    ${sliceBlock(script, "function buttonBusyUncertainMessage")}
    ${sliceBlock(script, "function isL1DialogCloseButton")}
    ${sliceBlock(script, "function syncL1DialogCloseBusy")}
    ${sliceBlock(script, "function safeRenderSidebarForBusy")}
    ${sliceBlock(script, "function syncCreateBusy")}
    ${sliceBlock(script, "function syncImportButtonsBusy")}
    ${sliceBlock(script, "async function openModal(")}
    ${sliceBlock(script, "function closeModal")}
    ${sliceBlock(script, "async function doCreateWorktree(")}
    ${sliceBlock(script, "async function doImportWorktreePath(")}
    ${sliceBlock(script, "async function doImportWorktree(")}
    ${sliceBlock(script, "async function deleteWorktree(")}
    ${dirtyCancelListenerCode}
    ${sliceBlock(script, "function showWorktreeDirtyDialog(")}
    ${sliceBlock(script, "function closeWorktreeDirtyDialog(")}
    ${sliceBlock(script, "async function forceDeleteDirtyWorktree(")}
    ${sliceBlock(script, "async function openTagsDir(")}
    ${sliceBlock(script, "function renderSidebar(")}
    return {
      runWithButtonBusy, loadingActions, buttonBusyRuns,
      openModal, closeModal, doCreateWorktree, doImportWorktreePath, doImportWorktree,
      deleteWorktree, showWorktreeDirtyDialog, closeWorktreeDirtyDialog, forceDeleteDirtyWorktree,
      openTagsDir, renderSidebar, isButtonBusyTimeoutOrNetwork, buttonBusyUncertainMessage,
      _importSeq() { return importScanSeq; },
      _dirtyDeleteID() { return dirtyDeleteID; },
    };
    `,
  );
  const apiObj = factory(
    document, { KindRenderers: {} }, state, api, alertFn, confirm, refresh,
    selectWorktreeByID, () => {}, "__main__", () => options.isLocal === false,
    () => "", () => {}, () => {},
    { error() {}, log() {}, warn() {} }, AbortController, fakeSetTimeout, fakeClearTimeout,
  );
  return {
    api: apiObj, document, state, byId, apiCalls, alerts, confirmMsgs, selectedIds, orderLog, timers,
    createDlg, createCancel, createSubmit, createClose, aiGenBtn, llmBtn,
    importDlg, importCancel, importSubmit, importClose, importList,
    dirtyDlg, forceBtn, dirtyCancel, dirtyClose,
    tagsBtn, wtList,
    fireTimerByDelay,
    setConfirmResult(v) { confirmResult = v; },
    get refreshCalls() { return refreshCalls; },
    get wtListWrites() { return wtListWrites; },
  };
}

// --- PR3 tests -----------------------------------------------------------------

test("PR3 static anchors: HTML ids/data-import-key and generic openModal free of top-level el.open guard; openTerminal/Finder untouched", () => {
  assert.ok(indexSource.includes('id="wt-create-submit" onclick="doCreateWorktree()"'), "Create submit id present");
  assert.ok(indexSource.includes('id="wt-import-submit" data-import-key="manual" onclick="doImportWorktree()"'), "bottom Import id and manual key present");
  const om = sliceBlock(script, "async function openModal(");
  const beforeImportBranch = om.slice(0, om.indexOf("if (id === 'modal-import-wt')"));
  assert.ok(!beforeImportBranch.includes("if (el.open) return"), "generic openModal top has no global el.open guard");
  const importBranch = om.slice(om.indexOf("if (id === 'modal-import-wt')"), om.indexOf("if (id === 'modal-start-instance'"));
  assert.ok(importBranch.indexOf("el.showModal()") < importBranch.indexOf('await api("/api/worktrees/unmanaged"'), "import branch calls showModal synchronously before scan await");
  assert.ok(importBranch.indexOf("Scanning...") < importBranch.indexOf("el.showModal()"), "Scanning... painted before showModal");
  assert.ok(!sliceBlock(script, "async function openTerminal").includes("runWithButtonBusy"), "openTerminal keeps its own manual lock (PR3 non-goal)");
  assert.ok(!sliceBlock(script, "async function openFinder").includes("runWithButtonBusy"), "openFinder keeps its own manual lock (PR3 non-goal)");
});

test("runWithButtonBusy locks synchronously before task, merges reentry into same promise, aborts signal at timeout and cleans timer/lock", async () => {
  const h = createWtHarness();
  const d = deferred();
  const changes = [];
  let seenSignal = null;
  const p1 = h.api.runWithButtonBusy("k1", { timeoutMs: 30000, onChange: (b) => changes.push(b) }, ({ signal }) => {
    seenSignal = signal;
    return d.promise;
  });
  assert.equal(h.api.loadingActions.has("k1"), true, "lock Set updated synchronously");
  assert.equal(h.api.buttonBusyRuns.has("k1"), true, "run Map updated synchronously");
  assert.deepEqual(changes, [true], "onChange(true) fired synchronously before task await");
  assert.ok(seenSignal && seenSignal.aborted === false, "AbortSignal passed to task");

  let ranSecond = false;
  const p2 = h.api.runWithButtonBusy("k1", { timeoutMs: 30000, onChange: () => {} }, () => { ranSecond = true; });
  assert.equal(p2, p1, "same-key reentry returns exact original promise");
  assert.equal(ranSecond, false, "reentry task not executed");

  h.fireTimerByDelay(30000);
  assert.equal(seenSignal.aborted, true, "timeout callback aborts controller signal");
  assert.equal(h.api.loadingActions.has("k1"), true, "still locked until task promise settles (no premature unlock on abort alone)");

  const err = Object.assign(new Error("aborted"), { name: "AbortError" });
  d.reject(err);
  await assert.rejects(p1, (e) => e && e.name === "AbortError");
  assert.equal(h.api.loadingActions.has("k1"), false, "lock released in finally");
  assert.equal(h.api.buttonBusyRuns.has("k1"), false);
  assert.equal(h.timers.size, 0, "timeout timer cleared in finally");
  assert.deepEqual(changes, [true, false]);
});

test("runWithButtonBusy token guard prevents stale finally from deleting a newer same-key lock", async () => {
  const h = createWtHarness();
  const dA = deferred();
  const dB = deferred();
  const changes = [];
  const onChange = (b) => changes.push(b);
  const pA = h.api.runWithButtonBusy("tok", { timeoutMs: 0, onChange }, () => dA.promise);
  const runA = h.api.buttonBusyRuns.get("tok");
  // Simulate external removal of run A followed by new run B on same key.
  h.api.buttonBusyRuns.delete("tok");
  h.api.loadingActions.delete("tok");
  const pB = h.api.runWithButtonBusy("tok", { timeoutMs: 0, onChange }, () => dB.promise);
  const runB = h.api.buttonBusyRuns.get("tok");
  assert.notEqual(runA.token, runB.token, "distinct execution tokens");
  dA.resolve("old-done");
  await pA;
  assert.equal(h.api.buttonBusyRuns.get("tok"), runB, "stale finally did not delete newer Map entry");
  assert.equal(h.api.loadingActions.has("tok"), true, "stale finally did not delete newer Set lock");
  assert.equal(changes[changes.length - 1], true, "stale notify recomputed current lock state (still busy)");
  dB.resolve("new-done");
  await pB;
  assert.equal(h.api.loadingActions.has("tok"), false, "current owner releases lock cleanly");
});

test("Create busy: body snapshot, Create-only submit lock with Cancel/X/Esc locked while AI Generate and LLM Settings untouched, success order close->refresh->select", async () => {
  const postD = deferred();
  const h = createWtHarness({
    apiImpl: (path) => {
      if (path === "/api/worktrees") return postD.promise;
      return Promise.resolve({});
    },
  });
  await h.api.openModal("modal-create-wt");
  assert.equal(h.createDlg.open, true);
  h.byId.wtTask.value = "task desc";
  h.byId.wtBranchName.value = "feat/x";

  const p = h.api.doCreateWorktree();
  assert.equal(h.createSubmit.disabled, true);
  assert.equal(h.createSubmit.getAttribute("aria-busy"), "true");
  assert.equal(h.createSubmit.textContent, "Create", "Create label unchanged; spinner via CSS ::before");
  assert.equal(h.createCancel.disabled, true, "Cancel locked during L1 write busy");
  assert.equal(h.createClose.disabled, true, "close X locked during L1 write busy");
  assert.equal(h.aiGenBtn.disabled, false, "AI Generate not disabled by Create busy");
  assert.equal(h.llmBtn.disabled, false, "LLM Settings not disabled by Create busy");

  const escEv = dispatchDialogEvent(h.createDlg, "cancel");
  assert.equal(escEv.defaultPrevented, true, "Esc cancel prevented during Create busy");
  assert.equal(h.createDlg.open, true);

  // Mutate input after submit: POST body uses entry snapshot.
  h.byId.wtTask.value = "mutated after click";
  assert.deepEqual(h.apiCalls[0].body, {
    task_description: "task desc", base_ref: "develop", adopt_if_exists: false, branch_name: "feat/x",
  });
  assert.ok(h.apiCalls[0].signal, "fetch signal passed to api");
  await h.api.doCreateWorktree();
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/worktrees").length, 1, "duplicate Create sends one POST");

  postD.resolve({ id: "wt-new-99" });
  await p;
  const iClose = h.orderLog.indexOf("close:modal-create-wt");
  const iRefresh = h.orderLog.indexOf("refresh");
  const iSelect = h.orderLog.indexOf("select:wt-new-99");
  assert.ok(iClose >= 0 && iClose < iRefresh && iRefresh < iSelect, `success order close->refresh->select respected: ${h.orderLog.join(",")}`);
  assert.deepEqual(h.selectedIds, ["wt-new-99"]);
  assert.equal(h.createSubmit.disabled, false);
  assert.equal(h.createSubmit.getAttribute("aria-busy"), "false");
  assert.equal(h.createCancel.disabled, false, "Cancel unlocked after settle");
  assert.equal(h.createClose.disabled, false);
  assert.equal(dispatchDialogEvent(h.createDlg, "cancel").defaultPrevented, false, "Esc guard released after busy");
});

test("Create timeout AbortError reconciles via refresh then English alert and never auto-resends POST; explicit HTTP 400 alerts original without refresh", async () => {
  // Explicit HTTP 400 branch.
  const err400 = Object.assign(new Error("bad branch name"), { status: 400 });
  const h400 = createWtHarness({ apiImpl: () => Promise.reject(err400) });
  await h400.api.doCreateWorktree();
  assert.equal(h400.apiCalls.length, 1);
  assert.equal(h400.refreshCalls, 0, "explicit HTTP error does not run ambiguous-refresh reconciliation");
  assert.equal(h400.alerts.length, 1);
  assert.ok(h400.alerts[0].includes("bad branch name"), "original HTTP error alerted");
  assert.equal(h400.createSubmit.disabled, false);

  // Timeout AbortError branch.
  const h = createWtHarness({
    apiImpl: (path, opts) => new Promise((_, rej) => {
      if (path !== "/api/worktrees") { rej(new Error("unexpected")); return; }
      opts.signal.addEventListener("abort", () => {
        rej(Object.assign(new Error("aborted"), { name: "AbortError" }));
      });
    }),
  });
  const p = h.api.doCreateWorktree();
  h.fireTimerByDelay(30000);
  await p;
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/worktrees").length, 1, "timed-out non-idempotent Create POST never auto-resent");
  assert.equal(h.refreshCalls, 1, "timeout triggers one refresh reconcile");
  assert.equal(h.alerts.length, 1);
  assert.match(h.alerts[0], /timed out or the network result is unclear/i);
  assert.equal(h.alerts[0].includes("Latest data has been refreshed"), true);
  const iRefresh = h.orderLog.indexOf("refresh");
  const iAlert = h.orderLog.indexOf("alert");
  assert.ok(iRefresh >= 0 && iRefresh < iAlert, "refresh reconciliation happens before user prompt");
  assert.equal(h.createSubmit.disabled, false);
  assert.equal(h.api.loadingActions.size, 0);
});

test("Import scan: ↓ opens dialog and Scanning... before fetch, already-open guard blocks rescan/input clobber, candidate buttons carry import-row-submit and dataset.importKey", async () => {
  const scanD = deferred();
  const h = createWtHarness({
    apiImpl: (path) => {
      if (path === "/api/worktrees/unmanaged") return scanD.promise;
      return Promise.resolve({ id: "x" });
    },
  });
  const log = [];
  const pOpen = h.api.openModal("modal-import-wt");
  log.push("after-call-open=" + h.importDlg.open);
  assert.equal(h.importDlg.open, true, "dialog open synchronously on call");
  assert.equal(h.importList.style.display, "block", "candidate area visible immediately");
  assert.ok(h.importList.innerHTML.includes("Scanning..."), "Scanning... painted immediately");
  const scanCallsAtReturn = h.apiCalls.filter((c) => c.path === "/api/worktrees/unmanaged");
  assert.equal(scanCallsAtReturn.length, 1, "scan request issued synchronously after showModal");
  assert.ok(scanCallsAtReturn[0].signal, "scan carries AbortSignal");
  assert.equal(h.importDlg.showModalCalls, 1);

  // Second trigger while open returns early without re-showModal, rescan or input reset.
  h.byId.wtImportName.value = "/user/typed";
  await h.api.openModal("modal-import-wt");
  assert.equal(h.importDlg.showModalCalls, 1, "already-open guard skips second showModal");
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/worktrees/unmanaged").length, 1, "already-open guard skips second scan");
  assert.equal(h.byId.wtImportName.value, "/user/typed", "typed input not clobbered by second ↓ click");

  scanD.resolve({ candidates: [{ branch: "feat/a", path: "/repos/wt-a" }, { branch: "feat/b", path: "/repos/wt-b" }] });
  await pOpen;
  const rowBtns = collectRowButtons(h.importList);
  assert.equal(rowBtns.length, 2, "two candidate Import buttons rendered");
  assert.deepEqual(rowBtns.map((b) => b.dataset.importKey), ["/repos/wt-a", "/repos/wt-b"]);
  assert.deepEqual(rowBtns.map((b) => b.textContent), ["Import", "Import"]);
  assert.ok(rowBtns.every((b) => b.classList.contains("import-row-submit")));
  assert.equal(rowBtns[0].disabled, false);
});

test("Import read-only scan stays closable; close aborts signal and stale response/seq never paint into reopened dialog; error HTML escaped", async () => {
  const scans = [];
  const h = createWtHarness({
    apiImpl: (path) => {
      if (path === "/api/worktrees/unmanaged") {
        const d = deferred();
        scans.push(d);
        return d.promise;
      }
      return Promise.resolve({});
    },
  });
  const p1 = h.api.openModal("modal-import-wt");
  assert.equal(h.importCancel.disabled, false, "read-only scan does not disable Cancel");
  assert.equal(h.importClose.disabled, false, "read-only scan does not disable close X");
  assert.equal(dispatchDialogEvent(h.importDlg, "cancel").defaultPrevented, false, "read-only scan does not block Esc");
  const signal1 = h.apiCalls[0].signal;

  // Close via closeModal -> dialog close event -> seq bump + abort.
  h.api.closeModal("modal-import-wt");
  assert.equal(h.importDlg.open, false);
  assert.equal(signal1.aborted, true, "closing dialog aborts in-flight scan AbortController");
  // Late scan resolution after close must be ignored (dialog closed + seq bumped).
  scans[0].resolve({ candidates: [{ branch: "OLD", path: "/old" }] });
  await p1;
  assert.equal(collectRowButtons(h.importList).length, 0, "closed dialog never receives late scan candidates");

  // Reopen (scan 2), then resolve scan 1 late AGAIN? Use a fresh pair to test late seq while reopened:
  const h2Scans = [];
  const h2 = createWtHarness({
    apiImpl: (path) => (path === "/api/worktrees/unmanaged" ? (() => { const d = deferred(); h2Scans.push(d); return d.promise; })() : Promise.resolve({})),
  });
  const open1 = h2.api.openModal("modal-import-wt");
  h2.api.closeModal("modal-import-wt");
  const open2 = h2.api.openModal("modal-import-wt");
  assert.equal(h2Scans.length, 2, "reopen starts a fresh scan");
  h2Scans[0].resolve({ candidates: [{ branch: "STALE", path: "/stale" }] });
  await open1;
  assert.equal(collectRowButtons(h2.importList).length, 0, "stale seq response ignored even though dialog is open again");
  h2Scans[1].resolve({ candidates: [{ branch: "FRESH", path: "/fresh" }] });
  await open2;
  assert.equal(collectRowButtons(h2.importList).length, 1);
  const freshRowTexts = h2.importList.children[0].children.map((n) => n.textContent);
  assert.ok(freshRowTexts.includes("FRESH") && freshRowTexts.includes("/fresh"), "fresh candidate branch and path rendered");

  // Scan error escaping via real escapeHtml slice.
  const h3 = createWtHarness({
    apiImpl: () => Promise.reject(new Error('<img src=x onerror="alert(1)">')),
  });
  await h3.api.openModal("modal-import-wt");
  assert.ok(h3.importList.innerHTML.includes("Error: "), "scan failure shows Error: prefix");
  assert.ok(!h3.importList.innerHTML.includes("<img src=x"), "raw HTML from error message escaped");
  assert.ok(h3.importList.innerHTML.includes("&lt;img"), "escaped entity present");
});

test("Import row submit: only triggering row button spins (data-import-key), bottom and other rows disabled non-busy, list not rebuilt, input conditional clear", async () => {
  const importPost = deferred();
  const h = createWtHarness({
    apiImpl: (path) => {
      if (path === "/api/worktrees/unmanaged") return Promise.resolve({ candidates: [{ branch: "feat/a", path: "/repos/wt-a" }, { branch: "feat/b", path: "/repos/wt-b" }] });
      if (path === "/api/worktrees/import") return importPost.promise;
      return Promise.resolve({});
    },
  });
  await h.api.openModal("modal-import-wt");
  const rowBtnsBefore = collectRowButtons(h.importList);
  assert.equal(rowBtnsBefore.length, 2);

  // Click row 1 via its real click listener.
  rowBtnsBefore[0]._listeners.click[0]({ stopPropagation() {} });
  assert.equal(h.byId.wtImportName.value, "/repos/wt-a", "row path written into input");
  assert.deepEqual(h.apiCalls.filter((c) => c.path === "/api/worktrees/import")[0].body, { name: "/repos/wt-a" });

  const rowsNow = collectRowButtons(h.importList);
  assert.equal(rowsNow[0], rowBtnsBefore[0], "candidate list DOM not rebuilt by busy projection");
  assert.equal(rowsNow[0].disabled, true);
  assert.equal(rowsNow[0].getAttribute("aria-busy"), "true", "triggering row button spins");
  assert.equal(rowsNow[1].disabled, true, "sibling row Import disabled");
  assert.equal(rowsNow[1].getAttribute("aria-busy"), "false", "sibling row Import does not spin");
  assert.equal(h.importSubmit.disabled, true, "bottom Import disabled");
  assert.equal(h.importSubmit.getAttribute("aria-busy"), "false", "bottom Import does not spin for row trigger");
  assert.equal(h.importCancel.disabled, true, "L1 import write locks Cancel");
  assert.equal(h.importClose.disabled, true);

  // Trigger from second row while first in flight -> ignored, no new POST and first row keeps spinner.
  rowsNow[1]._listeners.click[0]({ stopPropagation() {} });
  assert.equal(h.apiCalls.filter((c) => c.path === "/api/worktrees/import").length, 1, "second import click during lock ignored");
  assert.equal(rowsNow[0].getAttribute("aria-busy"), "true");
  assert.equal(h.byId.wtImportName.value, "/repos/wt-b", "doImportWorktreePath still writes row path per contract, while doImport lock blocks second POST");
  assert.deepEqual(h.apiCalls.filter((c) => c.path === "/api/worktrees/import")[0].body, { name: "/repos/wt-a" }, "in-flight POST body kept original captured name");

  // User edits input during busy: success must not clear edited value.
  h.byId.wtImportName.value = "user-typed-during-busy";
  importPost.resolve({ id: "imp-1" });
  await settle(20);
  assert.equal(h.byId.wtImportName.value, "user-typed-during-busy", "input not cleared when value changed during flight");
  assert.equal(rowsNow[0].disabled, false);
  assert.equal(rowsNow[0].getAttribute("aria-busy"), "false");
  assert.equal(h.importSubmit.disabled, false);
  assert.equal(h.importCancel.disabled, false);
  assert.deepEqual(h.selectedIds, ["imp-1"]);
});

test("Import manual bottom submit: manual key spins bottom button, unchanged input cleared on success; timeout reconciles without auto-resend", async () => {
  const postD = deferred();
  const h = createWtHarness({
    apiImpl: (path) => {
      if (path === "/api/worktrees/import") return postD.promise;
      return Promise.resolve({});
    },
  });
  h.byId.wtImportName.value = "feat/manual";
  const p = h.api.doImportWorktree();
  assert.equal(h.importSubmit.getAttribute("aria-busy"), "true", "bottom Import aria-busy true for manual source");
  assert.equal(h.importSubmit.disabled, true);
  assert.equal(h.apiCalls[0].path, "/api/worktrees/import");
  postD.resolve({ id: "imp-manual" });
  await p;
  assert.equal(h.byId.wtImportName.value, "", "unchanged input cleared on success");
  assert.equal(h.importSubmit.getAttribute("aria-busy"), "false");

  // Timeout / no-status network failure branch for Import.
  let rejectImport;
  const h2 = createWtHarness({
    apiImpl: (path, opts) => {
      if (path !== "/api/worktrees/import") return Promise.resolve({});
      return new Promise((_, rej) => {
        rejectImport = rej;
        opts.signal.addEventListener("abort", () => rej(Object.assign(new Error("aborted"), { name: "AbortError" })));
      });
    },
  });
  h2.byId.wtImportName.value = "feat/slow";
  const p2 = h2.api.doImportWorktree();
  h2.fireTimerByDelay(30000);
  await p2;
  assert.equal(h2.apiCalls.filter((c) => c.path === "/api/worktrees/import").length, 1, "Import timeout never auto-resends");
  assert.equal(h2.refreshCalls, 1, "Import timeout reconciles via refresh");
  assert.match(h2.alerts[0] || "", /timed out or the network result is unclear/i);
  assert.equal(h2.importSubmit.disabled, false);
  assert.equal(h2.importSubmit.getAttribute("aria-busy"), "false");
});

test("renderSidebar row tail swaps to 12px spinner in 18px aria-busy box on active row only and restores; shortcuts untouched", () => {
  const h = createWtHarness();
  h.api.renderSidebar();
  const idleHtml = h.wtList.innerHTML;
  assert.ok(idleHtml.includes('onclick="deleteWorktree(\'w1\', event)"'), "active row has clickable delete button");
  assert.ok(!idleHtml.includes("onclick=\"deleteWorktree('w2'"), "inactive row has no delete button (active-only rule preserved)");

  h.api.loadingActions.add("wt-delete:w1");
  h.api.renderSidebar();
  const busyHtml = h.wtList.innerHTML;
  assert.ok(!busyHtml.includes("onclick=\"deleteWorktree('w1'"), "busy row action replaced by non-click spinner box");
  assert.ok(busyHtml.includes('class="spinner"'), "busy row renders .spinner SVG");
  assert.ok(busyHtml.includes('width="12" height="12"'), "row spinner is 12x12");
  assert.ok(busyHtml.includes("width:18px;height:18px") && busyHtml.includes('aria-busy="true"'), "18px fixed box with aria-busy=true");
  assert.ok(!busyHtml.includes('onclick="deleteWorktree(\'w2\''), "inactive row still has no delete handler while other row busy");

  h.api.loadingActions.delete("wt-delete:w1");
  h.api.renderSidebar();
  assert.ok(h.wtList.innerHTML.includes('onclick="deleteWorktree(\'w1\', event)"'), "idle delete control restored after lock release");

  // PR3 non-goal: Open Terminal/Finder span templates untouched (no aria-busy added in PR3).
  assert.ok(!h.wtList.innerHTML.includes('class="wt-action-btn') || !/class="wt-action-btn[^"]*"[^>]*aria-busy/.test(h.wtList.innerHTML), "shortcut wt-action-btn spans carry no aria-busy in PR3");
});

test("deleteWorktree guards, per-id lock, renamingWT repaint guard, dirty routing after unlock, ignored_destroyed alert and timeout reconcile", async () => {
  // Confirm cancel: ev.stopPropagation called, zero lock and zero requests.
  const ev = { stopped: false, stopPropagation() { this.stopped = true; } };
  const hCancel = createWtHarness({ confirmResult: false });
  await hCancel.api.deleteWorktree("w1", ev);
  assert.equal(ev.stopped, true, "ev.stopPropagation preserved");
  assert.equal(hCancel.confirmMsgs.length, 1);
  assert.equal(hCancel.apiCalls.length, 0);
  assert.equal(hCancel.api.loadingActions.size, 0);

  // Dirty refusal opens dialog after lock release, no alert.
  const errDirty = Object.assign(new Error("worktree_dirty"), { status: 409, body: { error: "worktree_dirty", dirty: { entries: 2 } } });
  const hDirty = createWtHarness({ apiImpl: () => Promise.reject(errDirty) });
  await hDirty.api.deleteWorktree("w1", { stopPropagation() {} });
  assert.equal(hDirty.apiCalls[0].body.id, "w1");
  assert.equal("force" in hDirty.apiCalls[0].body, false, "normal delete body stays {id} without force field");
  assert.equal(hDirty.dirtyDlg.open, true, "dirty dialog opened via showWorktreeDirtyDialog(id, e.body)");
  assert.ok(hDirty.byId["wt-dirty-summary"].textContent.includes("2 uncommitted entries"));
  assert.equal(hDirty.alerts.length, 0, "dirty refusal does not alert flat message");
  assert.equal(hDirty.api.loadingActions.has("wt-delete:w1"), false, "row delete lock released before dirty dialog shown");

  // Renaming guard on row delete finally/onChange: while state.renamingWT truthy, safeRenderSidebarForBusy skips renderSidebar.
  let rejectDel;
  const hRen = createWtHarness({
    apiImpl: () => new Promise((_, rej) => { rejectDel = rej; }),
  });
  const pRen = hRen.api.deleteWorktree("w1", { stopPropagation() {} });
  const writesAfterLockOn = hRen.wtListWrites;
  hRen.state.renamingWT = "w1";
  rejectDel(new Error("network down")); // no status -> ambiguous branch; onChange(false) fires while renamingWT set
  await pRen;
  assert.equal(hRen.wtListWrites, writesAfterLockOn, "no renderSidebar repaint while renamingWT is active");
  assert.equal(hRen.api.loadingActions.has("wt-delete:w1"), false, "lock still released in Set even when repaint skipped");

  // ignored_destroyed notice preserved.
  const hIgn = createWtHarness({ apiImpl: () => Promise.resolve({ ignored_destroyed: 3 }) });
  await hIgn.api.deleteWorktree("w1", { stopPropagation() {} });
  assert.equal(hIgn.alerts.length, 1);
  assert.ok(hIgn.alerts[0].includes("3 gitignored entries"), "ignored_destroyed human notice preserved");
});

test("Force delete two-step, second-click busy lock and close/Esc guard, failure/timeout errorEl paths and success order with dirtyDeleteID check", async () => {
  let callNum = 0;
  const forceDeferreds = [];
  const h = createWtHarness({
    apiImpl: (path, opts) => {
      if (path !== "/api/worktrees/delete") return Promise.resolve({});
      callNum++;
      const d = deferred();
      forceDeferreds.push(d);
      if (opts.signal) opts.signal.addEventListener("abort", () => d.reject(Object.assign(new Error("aborted"), { name: "AbortError" })));
      return d.promise;
    },
  });
  h.api.showWorktreeDirtyDialog("w1", { dirty: { entries: 3, deleted: 1, modified: 2 } });
  assert.equal(h.dirtyDlg.open, true);
  assert.equal(h.forceBtn.dataset.confirm, "");
  assert.equal(h.forceBtn.disabled, false);
  assert.equal(h.forceBtn.getAttribute("aria-busy"), "false");

  // First click: confirm only.
  await h.api.forceDeleteDirtyWorktree();
  assert.equal(h.forceBtn.dataset.confirm, "1");
  assert.ok(h.forceBtn.textContent.startsWith("Confirm force delete?"));
  assert.equal(h.forceBtn.disabled, false, "first confirm click not busy");
  assert.equal(callNum, 0);

  // Second click: busy with spinner aria-busy, original long text retained, close locked.
  const p2 = h.api.forceDeleteDirtyWorktree();
  assert.equal(callNum, 1);
  assert.deepEqual(h.apiCalls[0].body, { id: "w1", force: true });
  assert.equal(h.forceBtn.disabled, true);
  assert.equal(h.forceBtn.getAttribute("aria-busy"), "true");
  assert.ok(h.forceBtn.textContent.startsWith("Confirm force delete?"), "busy keeps original confirm long text (CSS adds spinner)");
  assert.equal(h.dirtyCancel.disabled, true);
  assert.equal(h.dirtyClose.disabled, true);
  const escBusy = dispatchDialogEvent(h.dirtyDlg, "cancel");
  assert.equal(escBusy.defaultPrevented, true, "Esc prevented during Force delete busy");
  assert.equal(h.api._dirtyDeleteID(), "w1", "existing dirty cancel listener does not null dirtyDeleteID during busy");
  assert.equal(h.dirtyDlg.open, true);

  await h.api.forceDeleteDirtyWorktree(); // third call blocked by lock
  assert.equal(callNum, 1, "in-flight Force delete never duplicates POST");

  // Explicit HTTP failure shows body.message and resets confirm state.
  const errHttp = Object.assign(new Error("worktree_dirty"), { status: 409, body: { message: "human summary from body.message" } });
  forceDeferreds[0].reject(errHttp);
  await p2;
  assert.equal(h.dirtyDlg.open, true, "failed Force delete keeps dialog open");
  assert.equal(h.forceBtn.dataset.confirm, "");
  assert.equal(h.forceBtn.textContent, "Force delete");
  assert.equal(h.forceBtn.disabled, false);
  assert.equal(h.forceBtn.getAttribute("aria-busy"), "false");
  assert.equal(h.byId["wt-dirty-error"].hidden, false);
  assert.equal(h.byId["wt-dirty-error"].textContent, "human summary from body.message");
  assert.equal(h.dirtyCancel.disabled, false);
  assert.equal(h.dirtyClose.disabled, false);

  // Timeout branch: 30s timer aborts -> errorEl gets English reconcile message + refresh, no resend.
  await h.api.forceDeleteDirtyWorktree(); // first click again
  const pTimeout = h.api.forceDeleteDirtyWorktree(); // second click
  assert.equal(callNum, 2);
  const refreshBeforeTimeout = h.refreshCalls;
  h.fireTimerByDelay(30000);
  await pTimeout;
  assert.equal(callNum, 2, "timed-out Force delete not auto-resent");
  assert.equal(h.byId["wt-dirty-error"].hidden, false);
  assert.match(h.byId["wt-dirty-error"].textContent, /timed out or the network result is unclear/i);
  assert.equal(h.refreshCalls, refreshBeforeTimeout + 1, "timeout branch refreshes to reconcile");
  assert.equal(h.forceBtn.dataset.confirm, "");
  assert.equal(h.forceBtn.disabled, false);

  // Success branch: closes dialog, clears activeWT when matching, refreshes.
  h.state.activeWT = "w1";
  await h.api.forceDeleteDirtyWorktree();
  const pOk = h.api.forceDeleteDirtyWorktree();
  assert.equal(callNum, 3);
  forceDeferreds[2].resolve({ ok: true });
  await pOk;
  assert.equal(h.dirtyDlg.open, false, "successful Force delete closes dialog");
  assert.equal(h.state.activeWT, null, "activeWT cleared when it matched deleted id");
  assert.equal(h.api.loadingActions.has("wt-force-delete"), false);
  assert.equal(h.forceBtn.disabled, false);
  assert.equal(h.forceBtn.getAttribute("aria-busy"), "false");
});

test("openTagsDir pencil busy: tags-open lock, loading class + aria-busy, .spinner swap and exact pencil restore, 10s abort original alert and success path", async () => {
  let callNum = 0;
  const postD = deferred();
  const h = createWtHarness({
    apiImpl: (path) => {
      if (path !== "/api/tags/open-dir") return Promise.resolve({});
      callNum++;
      return postD.promise;
    },
  });
  const ev1 = { stopped: false, stopPropagation() { this.stopped = true; } };
  const p1 = h.api.openTagsDir(ev1);
  assert.equal(ev1.stopped, true);
  assert.equal(callNum, 1);
  assert.equal(h.tagsBtn.classList.contains("loading"), true, "tags pencil .loading toggled on");
  assert.equal(h.tagsBtn.getAttribute("aria-busy"), "true");
  assert.ok(h.tagsBtn.innerHTML.includes('class="spinner"'), "pencil swapped to .spinner SVG");
  assert.ok(!h.tagsBtn.innerHTML.includes("M11 4H4"), "original pencil path removed while busy");

  await h.api.openTagsDir({ stopPropagation() {} });
  assert.equal(callNum, 1, "second openTagsDir click deduped by tags-open lock");

  postD.resolve({});
  await p1;
  assert.equal(h.tagsBtn.innerHTML, PENCIL_SVG, "original pencil SVG restored verbatim after success");
  assert.equal(h.tagsBtn.classList.contains("loading"), false);
  assert.equal(h.tagsBtn.getAttribute("aria-busy"), "false");
  assert.equal(h.alerts.length, 0);
  assert.equal(h.api.loadingActions.has("tags-open"), false);

  // 10s timeout branch with original alert copy.
  const hTo = createWtHarness({
    apiImpl: (path, opts) => new Promise((_, rej) => {
      opts.signal.addEventListener("abort", () => rej(Object.assign(new Error("aborted"), { name: "AbortError" })));
    }),
  });
  const pTo = hTo.api.openTagsDir({ stopPropagation() {} });
  assert.equal(hTo.tagsBtn.classList.contains("loading"), true);
  hTo.fireTimerByDelay(10000);
  await pTo;
  assert.equal(hTo.alerts.length, 1);
  assert.ok(hTo.alerts[0].startsWith("Failed to open tags directory: "), "original openTagsDir alert prefix preserved");
  assert.equal(hTo.tagsBtn.innerHTML, PENCIL_SVG, "pencil restored after 10s timeout abort");
  assert.equal(hTo.tagsBtn.classList.contains("loading"), false);
  assert.equal(hTo.tagsBtn.getAttribute("aria-busy"), "false");
});
