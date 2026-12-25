// Behavioral tests for issue #172: on page load with no selected worktree,
// the sidebar defaults to the pinned main workspace and falls back to the
// first child worktree only when the main repo is absent.
//
// The cold-load ordering matters: refresh() starts api("/api/main") only AFTER
// Promise.all(worktrees, instances, tags, branches) resolves and calls render()
// synchronously in the same turn, so the first renderSidebar() always runs
// before /api/main's continuation. Swapping the two branches alone would still
// pick state.worktrees[0] on that first render. These cases slice the shipped
// renderSidebar / render / selectWorktree / refresh / divergeBadges functions
// and the shipped window.state initializer and drive the real refresh +
// selectWorktree loop against stubbed DOM/fetch/storage.
// Run:
//   node --test testdata/sidebar_default_worktree.test.mjs
// (also wired into terminal_status_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");
const frameworkSource = readFileSync(join(staticDir, "framework.js"), "utf8");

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

function sliceStatement(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  const end = src.indexOf(";", start);
  assert.notEqual(end, -1, `no statement terminator after ${JSON.stringify(header)}`);
  return src.slice(start, end + 1);
}

const script = inlineScript(indexSource);
const stateInit = sliceStatement(frameworkSource, "window.state = {");

const factory = new Function("deps", `
  const {
    state, window, document, localStorage, isRemoteAccess, escapeHtml, loadingActions,
    api, reconcileTerminalSessions, fetchDiverge, fetchDivergeSingle,
    hideConnectionOverlay, reconnectRunningTerminalSessions, syncActiveWebStatus,
    showConnectionFailure, renderTabs, renderWorkspace, renderModals,
    deactivateInstanceRenderer, maybeDestroyInactiveStoppedSession, refreshGitChanges,
    setInterval, clearInterval, setTimeout, clearTimeout, selectInstance,
  } = deps;
  ${sliceStatement(script, "const MAIN_WT_ID")}
  ${sliceStatement(script, "const WEB_UI_KINDS")}
  ${sliceStatement(script, "const WEB_FRAME_CLEANUP_STATUSES")}
  ${sliceStatement(script, "const PENDING_CONFIRM_TIMEOUT_MS")}
  let refreshInFlight = null;
  let gitChangesTimer = null;
  // Issue #167 T22/T23 module state refresh() now reads/writes: the
  // replacement continuation (pendingReplacementCheck, replacementRetry,
  // lastKnownByID, refreshSequence) and the unified pending helper
  // (pendingAction, pendingActionsByKey, operationGeneration,
  // pendingNotice). Declared here with the same initializers as index.html.
  let lastKnownByID = {};
  let refreshSequence = 0;
  let pendingReplacementCheck = null;
  let replacementRetry = null;
  let replacementCheckFired = null;
  let pendingAction = null;
  const pendingActionsByKey = new Map();
  let pendingNotice = null;
  let operationGeneration = 0;
  ${[
    // T22/T23 helpers refresh() drives after applying a snapshot. All are
    // sliced whole from the shipped source; selectInstance (reached only
    // when a replacements target is present in the snapshot) and the
    // document/timer plumbing are injected deps, never exercised by the
    // /api/instances mock below (it returns no replacements).
    "function pendingReplacementFor",
    "function teardownReplacedRenderer",
    "function cancelReplacementRetry",
    "function scheduleReplacementRetry",
    "function fireReplacementRetry",
    "function handleReplacementContinuation",
    "function pendingIdentityMatches",
    "function pendingByGeneration",
    "function syncPendingActionMirror",
    "function findPendingFor",
    "function acquirePending",
    "function isCurrentPending",
    "function releasePending",
    "function syncPendingButtons",
    "function checkPendingConfirmed",
    "function reconcileTrackedWebFrames",
    "function pruneLastKnown",
    "function divergeBadges(id)",
    "function renderSidebar()",
    "function render()",
    "function selectWorktree(id)",
    "async function refresh()",
  ].map((h) => sliceBlock(script, h)).join("\n\n")}
  return { MAIN_WT_ID, renderSidebar, render, selectWorktree, refresh };
`);

const MAIN_REPO = { name: "myrepo", branch: "main", github_url: "" };
const DEFAULT_WORKTREES = [
  { id: "wt-1", name: "child-one", branch: "feat/one" },
  { id: "wt-2", name: "child-two", branch: "feat/two" },
];

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function makeStorageSpy(seed = {}) {
  const ops = [];
  const backing = new Map(Object.entries(seed));
  const target = {
    getItem(k) { return backing.has(k) ? backing.get(k) : null; },
    setItem(k, v) { backing.set(k, String(v)); },
    removeItem(k) { backing.delete(k); },
  };
  const proxy = new Proxy(target, {
    get(t, prop) {
      if (typeof prop === "string") ops.push(prop);
      return t[prop];
    },
  });
  return { proxy, ops, backing };
}

function makeHarness({ worktrees = DEFAULT_WORKTREES, instances = [], mainHandler, storage } = {}) {
  const win = {};
  new Function("window", stateInit)(win);
  assert.ok(win.state, "framework.js window.state slice produced state");
  assert.equal(win.state.activeWT, null, "shipped window.state starts with activeWT === null (issue #172 premise)");
  const state = win.state;
  state.worktrees = worktrees.map((w) => ({ ...w }));
  state.instances = instances.map((i) => ({ ...i }));

  const listEl = { innerHTML: "" };
  const overlayEl = { style: { display: "none" } };
  const document = {
    getElementById(id) {
      if (id === "wt-list") return listEl;
      if (id === "connection-overlay") return overlayEl;
      return null;
    },
  };
  const storageSpy = storage || makeStorageSpy();
  const calls = { api: [], fetchDiverge: 0, fetchDivergeSingle: [], refreshGitChanges: 0 };
  const failures = [];
  const fetchMain = mainHandler || (() => Promise.resolve(MAIN_REPO));

  async function api(path) {
    calls.api.push(path);
    if (path === "/api/worktrees") return { worktrees: state.worktrees.map((w) => ({ ...w })) };
    if (path === "/api/instances") return { instances: state.instances.map((i) => ({ ...i })), version: 1 };
    if (path === "/api/tags") return { tags: [] };
    if (path === "/api/branches") return { default: "main", branches: ["main"] };
    if (path === "/api/main") return fetchMain();
    throw new Error(`unexpected api path ${path}`);
  }

  const apiObj = factory({
    state,
    window: {},
    document,
    localStorage: storageSpy.proxy,
    isRemoteAccess: () => false,
    escapeHtml: (s) => String(s ?? "")
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;"),
    loadingActions: new Set(),
    api,
    reconcileTerminalSessions: () => {},
    fetchDiverge: () => { calls.fetchDiverge += 1; },
    fetchDivergeSingle: (id) => { calls.fetchDivergeSingle.push(id); },
    hideConnectionOverlay: () => {},
    reconnectRunningTerminalSessions: () => {},
    syncActiveWebStatus: () => {},
    showConnectionFailure: (e) => { failures.push(String((e && e.message) || e)); },
    renderTabs: () => {},
    renderWorkspace: () => {},
    renderModals: () => {},
    deactivateInstanceRenderer: () => {},
    maybeDestroyInactiveStoppedSession: () => {},
    refreshGitChanges: () => { calls.refreshGitChanges += 1; },
    setInterval: () => 1,
    clearInterval: () => {},
    setTimeout: () => 1,
    clearTimeout: () => {},
    // Injected only for handleReplacementContinuation's target-present
    // path, which the /api/instances mock never reaches (no replacements);
    // its first observable effect is re-pointing state.activeInst.
    selectInstance: (id) => { state.activeInst = id; },
  });
  assert.equal(apiObj.MAIN_WT_ID, "__main__", "MAIN_WT_ID matches the pinned row id");

  return { api: apiObj, state, listEl, calls, failures, storage: storageSpy };
}

// Reads back which worktree rows carry the `active` class in the rendered #wt-list HTML.
function renderedSelection(html) {
  const out = [];
  const re = /<li class="([^"]+)" onclick="selectWorktree\((MAIN_WT_ID|'[^']+')\)"/g;
  let m;
  while ((m = re.exec(html)) !== null) {
    const id = m[2] === "MAIN_WT_ID" ? "__main__" : m[2].slice(1, -1);
    if (m[1].split(/\s+/).includes("active")) out.push(id);
  }
  return out;
}

const flush = async (turns = 4) => {
  for (let i = 0; i < turns; i++) await new Promise((r) => setTimeout(r, 0));
};

test("issue #172: cold load with child worktrees waits for a slow /api/main and selects main", async () => {
  const mainGate = deferred();
  const h = makeHarness({ mainHandler: () => mainGate.promise });

  await h.api.refresh();
  assert.equal(h.state.activeWT, null, "while /api/main is still pending, the first render must not lock in the first child worktree");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), [], "no worktree row is painted active before initial selection settles");

  mainGate.resolve({ ...MAIN_REPO });
  await flush();

  assert.equal(h.state.activeWT, "__main__", "main workspace wins even though state.worktrees is non-empty");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["__main__"], "only the pinned main row carries .active");
  assert.ok(h.listEl.innerHTML.indexOf("wt-item-main") < h.listEl.innerHTML.indexOf("selectWorktree('wt-1')"),
    "pinned main row renders above child worktrees");
  assert.deepEqual(h.calls.fetchDivergeSingle, ["__main__"], "shipped selectWorktree(MAIN_WT_ID) ran");
  assert.ok(h.calls.fetchDiverge > 0, "shipped refresh ran its normal diverge kickoff");
  assert.deepEqual(h.failures, [], "refresh reported no connection failure");
  assert.deepEqual(h.storage.ops, [], "default selection never touches localStorage");
});

test("issue #172: cold load with an immediately resolving /api/main still selects main over children", async () => {
  const h = makeHarness({ mainHandler: () => Promise.resolve({ ...MAIN_REPO }) });
  await h.api.refresh();
  await flush();

  assert.equal(h.state.activeWT, "__main__");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["__main__"]);

  // Later 2s polls keep the selection and do not re-run selectWorktree.
  const divergeFetches = h.calls.fetchDivergeSingle.length;
  await h.api.refresh();
  await flush();
  assert.equal(h.state.activeWT, "__main__");
  assert.equal(h.calls.fetchDivergeSingle.length, divergeFetches, "active main selection is not re-selected on later polls");
});

test("issue #172: falls back to the first child worktree when main repo is absent (main=null)", async () => {
  const h = makeHarness({ mainHandler: () => Promise.resolve(null) });
  await h.api.refresh();
  await flush();

  assert.equal(h.state.activeWT, "wt-1", "without a main repo, falls back to state.worktrees[0].id in /api/worktrees order");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-1"]);
  assert.ok(!h.listEl.innerHTML.includes("wt-item-main"), "no pinned main row is rendered when mainRepo is null");
});

test("issue #172: falls back to the first child worktree when /api/main fails, without surfacing connection failure", async () => {
  const mainGate = deferred();
  const h = makeHarness({ mainHandler: () => mainGate.promise });

  await h.api.refresh();
  assert.equal(h.state.activeWT, null, "no premature child fallback while the main request is still in flight");

  mainGate.reject(new Error("synthetic /api/main failure"));
  await flush();

  assert.equal(h.state.activeWT, "wt-1", "failed main lookup falls back to first child worktree");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-1"]);
  assert.deepEqual(h.failures, [], "/api/main rejection stays non-blocking (handled by its own catch, not refresh's catch)");
});

test("issue #172: stays unselected when main is absent and there are no child worktrees", async () => {
  const h = makeHarness({ worktrees: [], mainHandler: () => Promise.resolve(null) });
  await h.api.refresh();
  await flush();

  assert.equal(h.state.activeWT, null);
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), []);
  assert.deepEqual(h.calls.fetchDivergeSingle, [], "selectWorktree is never called when neither target exists");
});

test("issue #172: an existing activeWT is never overridden by auto-select or later polls", async () => {
  const h = makeHarness();
  h.state.activeWT = "wt-2";
  h.state.activeInst = "inst-keep";
  await h.api.refresh();
  await flush();

  assert.equal(h.state.activeWT, "wt-2", "child selection wt-2 survives main arriving and later polls");
  assert.equal(h.state.activeInst, "inst-keep", "sidebar auto-select does not reset the active instance when selection already exists");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-2"]);
});

test("issue #172: an explicit user click while /api/main is pending is not overwritten when main arrives", async () => {
  const mainGate = deferred();
  const h = makeHarness({ mainHandler: () => mainGate.promise });
  await h.api.refresh();
  assert.equal(h.state.activeWT, null);

  // Same entry point as the child row's inline onclick="selectWorktree('wt-2')".
  h.api.selectWorktree("wt-2");
  assert.equal(h.state.activeWT, "wt-2");

  mainGate.resolve({ ...MAIN_REPO });
  await flush();

  assert.equal(h.state.activeWT, "wt-2", "late /api/main arrival must not yank selection away from an explicit user click");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-2"]);
});

test("issue #172: deleting/resetting activeWT to null with main already loaded selects main immediately", async () => {
  const h = makeHarness();
  h.state.mainRepo = { ...MAIN_REPO };
  h.state.mainRepoSettled = true;
  h.state.activeWT = null;
  h.api.renderSidebar();

  assert.equal(h.state.activeWT, "__main__");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["__main__"]);
});

test("issue #172 non-goal: no persistence — storage is never read or written and a fresh load defaults to main again", async () => {
  const storage = makeStorageSpy({
    activeWT: "wt-2",
    activeWorktreeId: "wt-2",
    "mw.activeWorktree": "wt-2",
  });

  const load1 = makeHarness({ storage });
  await load1.api.refresh();
  await flush();
  assert.equal(load1.state.activeWT, "__main__", "seeded storage keys do not restore a previous child selection");

  load1.api.selectWorktree("wt-2");
  await flush();
  assert.equal(load1.state.activeWT, "wt-2", "user can still switch to a child worktree within the page session");

  const load2 = makeHarness({ storage });
  await load2.api.refresh();
  await flush();
  assert.equal(load2.state.activeWT, "__main__", "reopening the page defaults to main again rather than last session's wt-2");
  assert.deepEqual(storage.ops, [], "no localStorage read or write happened for worktree selection");
});

// --- cross-refresh() /api/main overlap races (PR #174 review P2) ----------------
// refreshInFlight clears before the independently started /api/main settles, so
// back-to-back refresh() calls used to stack overlapping /api/main requests: an
// older A failing/returning null unlocked child fallback while a newer B was still
// pending, and B's later main result could not move selection off that child.

function makeMainSequenceHarness() {
  const gates = [deferred(), deferred(), deferred()];
  let idx = 0;
  let started = 0;
  const h = makeHarness({
    mainHandler: () => {
      const g = gates[idx];
      idx += 1;
      started += 1;
      return g ? g.promise : Promise.resolve({ ...MAIN_REPO });
    },
  });
  return { h, gates, mainStarted: () => started };
}

test("issue #172 review P2: overlapping refresh() polls never overlap /api/main; main settles on main and later polls still update branch", async () => {
  const { h, gates, mainStarted } = makeMainSequenceHarness();

  await h.api.refresh(); // poll #1 starts main A (gates[0]), still pending
  assert.equal(mainStarted(), 1);
  assert.equal(h.state.activeWT, null);

  await h.api.refresh(); // polls #2 and #3 run while main A is still pending
  await h.api.refresh();
  assert.equal(mainStarted(), 1, "refresh() while an earlier /api/main is pending must not start an overlapping main request");
  assert.equal(h.state.activeWT, null, "initial selection stays deferred while the single in-flight main lookup is pending");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), []);

  gates[0].resolve({ ...MAIN_REPO }); // A resolves with main repo
  await flush();
  assert.equal(h.state.activeWT, "__main__", "main lookup settling selects main workspace");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["__main__"]);
  assert.deepEqual(h.failures, []);

  // After A settles, later polls still fetch /api/main (flag reset on success).
  const rgcBefore = h.calls.refreshGitChanges;
  await h.api.refresh();
  assert.equal(mainStarted(), 2, "after main A settled, a later poll starts a fresh /api/main request");
  assert.equal(h.state.activeWT, "__main__", "pending branch-refresh poll does not disturb main selection");

  gates[1].resolve({ name: "myrepo", branch: "develop" });
  await flush();
  assert.equal(h.state.mainRepo.branch, "develop", "later main lookup updates state.mainRepo branch");
  assert.equal(h.state.activeWT, "__main__", "branch update keeps main workspace selected");
  assert.ok(h.calls.refreshGitChanges > rgcBefore, "branch change on selected main still triggers refreshGitChanges()");
  assert.deepEqual(h.failures, []);
});

test("issue #172 review P2: A returning null while refresh() polls overlap never races a concurrent B; fallback settles once and flag resets", async () => {
  const { h, gates, mainStarted } = makeMainSequenceHarness();

  await h.api.refresh(); // A (gates[0]) started, pending
  await h.api.refresh(); // overlapping poll while A is pending

  assert.equal(mainStarted(), 1, "no concurrent /api/main B is started while A is still pending");
  assert.equal(h.state.activeWT, null, "no child fallback while the only in-flight main lookup is still pending");

  gates[0].resolve(null); // A settles with mainRepo === null
  await flush();
  assert.equal(h.state.activeWT, "wt-1", "with no newer main request pending, A=null falls back to first child worktree");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-1"]);
  assert.deepEqual(h.failures, []);

  // Ensure one fresh post-settle poll B (gates[1]) is running (selectWorktree's follow-up refresh may already have started it).
  if (mainStarted() === 1) {
    await h.api.refresh();
  }
  assert.equal(mainStarted(), 2, "after A=null settled and flag reset, a subsequent refresh starts a fresh main lookup");

  gates[1].resolve({ ...MAIN_REPO });
  await flush();
  assert.equal(h.state.mainRepo && h.state.mainRepo.name, "myrepo", "later main lookup still updates state.mainRepo");
  assert.equal(h.state.activeWT, "wt-1", "fallback selection already made is not overridden by a later poll");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-1"]);
  assert.deepEqual(h.failures, []);

  await flush();
  assert.equal(mainStarted(), 2, "settled state is quiescent — no extra main request storm");
});

test("issue #172 review P2: A rejecting while refresh() polls overlap never races a concurrent B; fallback settles once and flag resets on catch", async () => {
  const { h, gates, mainStarted } = makeMainSequenceHarness();

  await h.api.refresh(); // A (gates[0]) started, pending
  await h.api.refresh(); // overlapping poll while A is pending

  assert.equal(mainStarted(), 1, "no concurrent /api/main B is started while A is still pending");
  assert.equal(h.state.activeWT, null, "no premature child fallback while the only main request is pending");

  gates[0].reject(new Error("synthetic A timeout")); // A rejects before any hypothetical newer lookup
  await flush();
  assert.equal(h.state.activeWT, "wt-1", "A rejection with nothing newer pending unblocks child fallback");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-1"]);
  assert.deepEqual(h.failures, [], "/api/main rejection remains non-blocking (no showConnectionFailure)");

  if (mainStarted() === 1) {
    await h.api.refresh();
  }
  assert.equal(mainStarted(), 2, "in-flight flag is reset on the reject/catch path so later polls retry main");

  gates[1].resolve({ ...MAIN_REPO });
  await flush();
  assert.equal(h.state.mainRepo && h.state.mainRepo.name, "myrepo");
  assert.equal(h.state.activeWT, "wt-1", "later successful poll updates mainRepo without overriding existing selection");
  assert.deepEqual(renderedSelection(h.listEl.innerHTML), ["wt-1"]);
  assert.deepEqual(h.failures, []);

  await flush();
  assert.equal(mainStarted(), 2, "settled state is quiescent after catch recovery — no main request loop");
});
