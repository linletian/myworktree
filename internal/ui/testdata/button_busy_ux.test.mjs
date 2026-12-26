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
