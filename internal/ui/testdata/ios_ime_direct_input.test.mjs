// Behavioral tests for the ios-ime bridge (issue #115 — iPadOS/iOS Chinese-IME
// direct-commit input loss; docs/plans/fix-issue115/plan.md §四 T2).
// The EXACT 20-scenario matrix of plan.md T2: the bridge block is SLICED from
// the shipped index.html between the §八 BEGIN/END banners (banner-anchored
// indexOf slice, inclusive of both banners — NOT the brace-matching sliceBlock(),
// which silently truncates on banner-anchored blocks) and evaluated inside
// new Function with the scheduler/console/Date injected — real node timers never
// fire, and the debug gate is driven through globalThis.location behind the
// block's own typeof guard. No mirrored copies (§六 slice discipline): moving or
// renaming the block, or deleting a banner, fails LOUDLY at slice time. Every
// expected log-row shape follows DATA-COLLECTION.md §一 (deliver precedes clear;
// armed = at-entry value; rearmed = keptEarliest; branch null on empty-delta
// rows). Pinned behaviors (fix-round review): the iosImeComposing clause of the
// 229 guard (flag-only tap), blur self-heal of the missed-compositionend latch,
// the deliver-before-clear log order, the armed-at-entry value on every deliver
// row, and the iosImeSending flag excluding the bridge's OWN mid-send echo.
// The 2026-11-10 bridge follow-up folds the composition-side deletion
// (B-2/B-6) and mid-line composition reconcile (B-1) stages into scenarios 3
// and 11 — no new `^test(` rows, so the count stayed twenty. The 2026-12-16
// issue #150 adds FOUR rows: the T01 gate case (scenario 21) plus the T03b
// unavailable-state coverage (scenarios 22–24) — 24 `^test(` rows total; the
// CHANGELOG count wording and this header are synced together by issue #150 T03
// (the guard's phrase needs the DIGIT form "24" — a hyphenated word would
// make its (\w+) capture only the last segment).
// Run: node --test testdata/ios_ime_direct_input.test.mjs
// (the Go wrapper wiring is T3's job; the wrapper skips only when node absent).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");

// --- source slicing helpers (house style, quick_keys.test.mjs) --------------

// Input assumptions (§六 helper discipline): brace matching does NOT skip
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

// --- the removable block, sliced between the §八 banners ----------------------
// Banner-anchored indexOf slice INCLUSIVE of both banners — deliberately NOT
// sliceBlock(): a first-"{" brace matcher silently returns a partial slice on
// banner-anchored blocks (plan.md §八, review N4/G6). Every guard below is a
// loud slice-time failure if the block is moved, duplicated or un-bannered.

const IOS_IME_BANNER_BEGIN = "// ==== ios-ime bridge (issue #115) BEGIN - removable block ====";
const IOS_IME_BANNER_END = "// ==== ios-ime bridge (issue #115) END - removable block ====";

function countOccurrences(haystack, needle) {
  let n = 0;
  for (let i = haystack.indexOf(needle); i !== -1; i = haystack.indexOf(needle, i + needle.length)) n++;
  return n;
}

function sliceIosImeBlock(src) {
  assert.equal(countOccurrences(src, IOS_IME_BANNER_BEGIN), 1, "the BEGIN banner must occur exactly once in the whole index.html — a moved/duplicated block breaks the removable-block contract");
  assert.equal(countOccurrences(src, IOS_IME_BANNER_END), 1, "the END banner must occur exactly once in the whole index.html — a moved/duplicated block breaks the removable-block contract");
  const begin = src.indexOf(IOS_IME_BANNER_BEGIN);
  const end = src.indexOf(IOS_IME_BANNER_END);
  assert.notEqual(begin, -1, "the ios-ime BEGIN banner is gone — the block was moved or un-bannered");
  assert.notEqual(end, -1, "the ios-ime END banner is gone — the block was moved or un-bannered");
  assert.ok(end > begin, "the END banner precedes the BEGIN banner — the block got reordered");
  const block = src.slice(begin, end + IOS_IME_BANNER_END.length); // inclusive of BOTH banners
  for (const fn of ["function iosImeDeltaBytes", "function iosImeResidualPayload", "function flushIosIme", "function ensureIosImeDirectInputBridge"]) {
    assert.ok(block.includes(fn), `the sliced block no longer contains ${JSON.stringify(fn)} — the block got split or truncated`);
  }
  return block;
}

const iosImeBlock = sliceIosImeBlock(indexSource);

// The bridge is evaluated inside new Function with the scheduler, console and
// Date INJECTED (§四 T0/T2 slice discipline: the block introduces no new free
// module-level identifiers; location is read only behind the block's own typeof
// guard, so the debug gate is driven via globalThis.location per test).
// issue #150 adds ONE more injection: `isTTYInputReady`, the shared read-only
// availability predicate of PLAN §3.1 that iosImeSendPayload will consult
// before every term.input (PLAN §2.3 item 1). It DEFAULTS to always-true and
// the shipped block does not read the parameter at all, so every pre-existing
// scenario keeps its exact semantics — while the false case below turns the
// ignored parameter into the #150 red: the old bridge keeps sending.
function buildBridge(consoleStub, setTimeoutStub, clearTimeoutStub, isTTYInputReady = () => true) {
  return new Function("session", "console", "Date", "setTimeout", "clearTimeout", "isTTYInputReady",
    iosImeBlock + "\n;return { ensureIosImeDirectInputBridge, iosImeDeltaBytes, iosImeReconcileBytes, iosImeResidualPayload, flushIosIme, iosImeResidualBranch, iosImeFailsafeMs, iosImeEmissionsMaxCount, iosImeEmissionsMaxChars };"
  )(null, consoleStub, Date, setTimeoutStub, clearTimeoutStub, isTTYInputReady);
}

// Scenario 15 needs the REAL app-layer query-response filter, sliced from
// index.html with the house brace matcher (a normal function — brace matching
// works there) plus its MIN_RESPONSE_LENGTH const statement, never a copy.
const isTerminalQueryResponse = new Function(
  sliceStatement(indexSource, "const MIN_RESPONSE_LENGTH") + "\n" +
  sliceBlock(indexSource, "function isTerminalQueryResponse") +
  "\n;return isTerminalQueryResponse;"
)();

// --- fake environment -----------------------------------------------------------
// ONE harness for all 20 tests: fake textarea (listener capture map), fake
// term (onData -> disposable, per-call input recording with an optional throw
// script), fake scheduler (setTimeout -> {id, fn, ms, cleared, ran}; the REAL
// node timers never fire), recording console ([prefix, fields]), and a session
// whose iosIme* fields start undefined — the bridge initializes them itself.

function makeTextarea() {
  return {
    value: "",
    registrations: [], // { type, fn } — every addEventListener call, in order
    addEventListener(type, fn) { this.registrations.push({ type, fn }); },
  };
}

function makeTerm(textarea) {
  const term = {
    textarea,
    inputCalls: [],   // per-call strings, in order
    throwScript: [],  // optional per-call throw: entry i throws instead of recording
    disposables: [],  // every disposable onData returned, in order
    __wm: null,       // the watermark handler (last onData registration)
    onData(fn) {
      const disposable = { disposed: false, disposeCount: 0, dispose() { this.disposed = true; this.disposeCount++; } };
      term.disposables.push(disposable);
      term.__wm = fn;
      return disposable;
    },
    input(bytes) {
      const n = term.inputCalls.length;
      if (term.throwScript[n]) throw term.throwScript[n];
      term.inputCalls.push(bytes);
    },
    blur() {
      // Mirrors the vendored xterm: term.blur() dispatches the helper
      // textarea's blur listener and clears the value programmatically (NO
      // input event). issue #150 T03b disconnect scenarios only; no
      // pre-existing scenario calls term.blur.
      textarea.value = "";
      for (const reg of textarea.registrations) if (reg.type === "blur") reg.fn({});
    },
  };
  return term;
}

function makeHarness({ debug = false, ttyInputReady = true } = {}) {
  // issue #150 T03b: ttyInputReady may ALSO be a predicate function, so one
  // harness can flip availability mid-scenario (the old-callbacks-across-
  // READY case); the boolean form keeps every pre-existing scenario as-is.
  const gate = typeof ttyInputReady === "function" ? ttyInputReady : () => ttyInputReady;
  // the gate: the block reads location only behind its own typeof guard; set
  // or delete globalThis.location per test — it never leaks across tests
  // because every test builds its harness first.
  if (debug) globalThis.location = { search: "?iosime-debug=1" };
  else delete globalThis.location;

  const logs = [];
  const consoleStub = { log: (prefix, fields) => logs.push([prefix, fields]) };

  const timers = []; // { id, fn, ms, cleared, ran }
  let nextTimerId = 1;
  const setTimeoutStub = (fn, ms) => {
    const t = { id: nextTimerId++, fn, ms, cleared: false, ran: false };
    timers.push(t);
    return t.id;
  };
  const clearTimeoutStub = (id) => {
    const t = timers.find((x) => x.id === id);
    if (t) t.cleared = true;
  };

  const session = { id: "s1", term: makeTerm(makeTextarea()) };
  const api = buildBridge(consoleStub, setTimeoutStub, clearTimeoutStub, gate);

  const fire = (type, ev = {}) => {
    for (const reg of session.term.textarea.registrations) if (reg.type === type) reg.fn(ev);
  };
  const fireWatermark = (data) => { if (session.term.__wm) session.term.__wm(data); };

  const lastLiveTimer = (ms) => {
    const live = timers.filter((t) => t.ms === ms && !t.cleared && !t.ran);
    assert.ok(live.length > 0, `no live setTimeout(${ms}) timer is pending`);
    return live[live.length - 1];
  };
  const runDeferred = () => { const t = lastLiveTimer(0); t.ran = true; t.fn(); };
  const runFailsafe = () => { const t = lastLiveTimer(api.iosImeFailsafeMs); t.ran = true; t.fn(); };

  const rows = (name) => logs.filter(([prefix]) => prefix === `[ios-ime] ${name}`).map(([, fields]) => fields);
  const bridgeTimers = () => timers.filter((t) => t.ms === api.iosImeFailsafeMs);

  // FIFO discipline (scenario 19 stage two): run EVERY live setTimeout(0)
  // callback in REGISTRATION order -- xterm's own keydown timer was queued
  // first, so it runs before our keyup-defer and its watermark lands before
  // the flush adjudicates. Running the queue in LIFO order would let the
  // flush see an EMPTY emissions array (branch A) and mask the suppression.
  const runAllZero = () => {
    for (const t of timers.filter((x) => x.ms === 0 && !x.cleared && !x.ran)) { t.ran = true; t.fn(); }
  };
  // Schedule a raw setTimeout(0) through the SAME stub the bridge uses, so a
  // caller can enqueue a callback that must run BEFORE the bridge's own
  // keyup-defer (scenario 19 stage two emulates xterm's keydown timer).
  const scheduleZero = (fn) => setTimeoutStub(fn, 0);
  // Raw plumbing for the external-rewrite stages: a direct value write with NO
  // input event, so seen stays stale while live moves -- xterm's programmatic
  // blur/^C/selection writes dispatch no input event.
  const setValueRaw = (v) => { session.term.textarea.value = v; };

  const bind = () => api.ensureIosImeDirectInputBridge(session);
  const keydown = (keyCode, extra = {}) => fire("keydown", { keyCode, key: String.fromCharCode(keyCode), ...extra });
  const keyup = (keyCode = 229, extra = {}) => fire("keyup", { keyCode, key: String(keyCode), ...extra });
  const input = (extra = {}) => fire("input", { inputType: "insertText", data: "", composed: true, ...extra });
  const compositionstart = () => fire("compositionstart", { data: "" });
  const compositionend = (data = "") => fire("compositionend", { data });
  const blur = () => fire("blur", {});
  // grow the live value and fire the input event — the fake textarea has no
  // real input model; events always target the term's CURRENT textarea.
  const tapAndGrow = (keyCode, append) => { keydown(keyCode); session.term.textarea.value += append; input(); };

  return {
    api, session, timers, logs,
    get term() { return session.term; },
    get textarea() { return session.term.textarea; },
    bind, fire, fireWatermark, runDeferred, runFailsafe, runAllZero, rows, bridgeTimers,
    setValueRaw, scheduleZero,
    keydown, keyup, input, compositionstart, compositionend, blur, tapAndGrow,
  };
}

// --- the 20 scenarios (plan.md §四 T2, verbatim mapping) -----------------------

test("ios-ime 1: pure-append rescue — debug OFF fires the whole path with zero console rows", () => {
  // baseline: the iOS failure mode is the keyCode-229 direct commit whose
  // xterm setTimeout(0) diff misses the late insertion (plan §一); the bridge
  // must deliver the appended code point on the deferred keyup flush — with
  // the debug gate OFF, proving the fix is not a diagnostics artifact.
  const h = makeHarness({ debug: false });
  h.bind();
  // debug-OFF listener census (PR round A-5): EXACTLY the six always-on
  // listeners, and the debug-only beforeinput must not be registered at all.
  assert.equal(h.textarea.registrations.length, 6, "debug OFF pins EXACTLY the six always-on listeners (keydown/input/keyup/compositionstart/compositionend/blur)");
  assert.ok(!h.textarea.registrations.some((r) => r.type === "beforeinput"), "the debug-only beforeinput listener must be ABSENT with the gate OFF");
  h.keydown(229); // baseline ""
  h.textarea.value = "a";
  h.input();
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["a"], "the appended code point reaches term.input");
  assert.equal(h.session.iosImePending, null, "the window closed after delivery");
  assert.equal(h.session.iosImeFailsafeTimer, null, "the failsafe timer cleared on close");
  assert.deepEqual(h.logs, [], "debug OFF means zero console rows");
});

test("ios-ime 2: watermark branch C suppresses the double send", () => {
  // desktop sogou / upstream-keyup paths: xterm already delivered the text via
  // onData (the equal-length branch sends the WHOLE textarea value), the
  // watermark records it, and the flush must go branch C payload "" — deliver
  // row first, then clear(close-window) (DATA-COLLECTION §一).
  const h = makeHarness({ debug: true });
  h.textarea.value = "abc";
  h.bind();
  h.tapAndGrow(229, "."); // baseline "abc" -> "abc."
  h.fireWatermark(h.textarea.value); // xterm self-delivered the current value
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, [], "branch C delivers NOTHING");
  const deliver = h.rows("deliver");
  assert.equal(deliver.length, 1, "one deliver row");
  assert.equal(deliver[0].branch, "C", "branch C — the watermark already contains the delta");
  assert.equal(deliver[0].payload, "", "the payload is empty");
  assert.equal(h.session.iosImePending, null, "the window still closes");
  assert.deepEqual(h.rows("clear").map((r) => r.reason), ["close-window"], "clear(close-window) follows the deliver row");
  // ORDER pinned in the RAW log stream (DATA-COLLECTION §一): moving the
  // non-empty deliver log after closeIosImeWindow must fail here.
  const deliverIdx = h.logs.findIndex(([prefix]) => prefix === "[ios-ime] deliver");
  const clearIdx = h.logs.findIndex(([prefix]) => prefix === "[ios-ime] clear");
  assert.notEqual(deliverIdx, -1, "the non-empty deliver row was logged");
  assert.notEqual(clearIdx, -1, "the clear(close-window) row was logged");
  assert.ok(deliverIdx < clearIdx, "the deliver row PRECEDES its clear(close-window) row in h.logs");
});

test("ios-ime 3: composition never intercepted — taps are inert and compositionstart clears any open window", () => {
  // the candidate-bar path self-delivers via xterm's composition pipeline; the
  // bridge must not open windows mid-composition (the watermark is empty there,
  // an open window would take branch A and leak interim pinyin). compositionstart
  // additionally terminates a pre-existing window: clear + armed reset, timer
  // cleared — while the composing taps themselves touch no bridge state.
  const h = makeHarness({ debug: true });
  h.bind();
  // ARM the window FIRST (empty-delta keyup flush -> armed true, stays open):
  // the armed-reset assertion below is NON-vacuous only if something armed it.
  h.keydown(229); // open a window, baseline ""
  h.keyup();
  h.runDeferred(); // empty delta -> arm, stays open
  assert.equal(h.session.iosImeFailsafeArmed, true, "the empty-delta flush armed the window");
  assert.notEqual(h.session.iosImePending, null, "the armed window exists pre-composition");
  h.compositionstart();
  assert.equal(h.session.iosImePending, null, "compositionstart cleared the open window");
  assert.equal(h.session.iosImeFailsafeArmed, false, "armed reset with the termination");
  assert.ok(h.bridgeTimers().every((t) => t.cleared), "the window's failsafe timer cleared");
  assert.deepEqual(h.rows("clear").map((r) => r.reason), ["compositionstart"], "the compositionstart clear row");
  // flag-only tap: isComposing is UNDEFINED on the event, so ONLY the
  // iosImeComposing clause of the 229 guard can keep this tap inert.
  assert.equal(h.session.iosImeComposing, true, "compositionstart latched the composing flag");
  const failsafesBeforeFlagTap = h.bridgeTimers().length;
  h.keydown(229); // no isComposing on this event — flag-only guard path
  assert.equal(h.session.iosImePending, null, "the iosImeComposing clause kept the flag-only tap out of the state machine");
  assert.equal(h.bridgeTimers().length, failsafesBeforeFlagTap, "the flag-only tap armed no failsafe");
  const failsafesBefore = h.bridgeTimers().length;
  for (const ch of ["n", "i"]) {
    h.keydown(229, { isComposing: true });
    h.textarea.value += ch;
    h.input({ inputType: "insertCompositionText", data: ch, composed: true });
    h.keyup(229, { isComposing: true });
  }
  assert.equal(h.session.iosImePending, null, "composing taps never open a window");
  assert.equal(h.bridgeTimers().length, failsafesBefore, "composing taps never arm a failsafe");
  h.textarea.value = "你好";              // the IME's final composition value
  h.fireWatermark("你好");                // xterm owns composition delivery (onData)
  h.compositionend("你好");
  assert.equal(h.session.iosImeComposing, false, "compositionend unlatches the composing flag");
  h.runDeferred();                        // composition reconcile: model and textarea agree
  assert.deepEqual(h.term.inputCalls, [], "the bridge delivered nothing — the xterm path is untouched");

  // stage two (B-2/B-6): the candidate bar deletes a DELIVERED character with
  // NO keydown while the 229 window is already closed. The bridge must turn
  // that textarea deletion into a terminal DEL; the composition text itself
  // still belongs to xterm, so the reconcile must not re-send it.
  h.tapAndGrow(229, "，");
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["，"], "the comma is delivered by the 229 window");
  h.textarea.value = "你好";              // the IME deleted the delivered comma in the textarea
  h.input({ inputType: "deleteContentBackward" });
  assert.deepEqual(h.term.inputCalls, ["，", "\x7f"], "the windowless deletion becomes exactly one DEL");
  h.compositionstart();
  h.textarea.value = "你好。";
  h.input({ inputType: "insertCompositionText", data: "。" });
  h.fireWatermark("。");                    // xterm owns composition delivery
  h.compositionend("。");
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["，", "\x7f"], "the composition text is NOT re-sent — the model already has it");

  // stage three (B-1): the composition is inserted with the caret BETWEEN a
  // delivered pair. xterm appends the composed text at the terminal END; the
  // reconcile must delete back to the divergence and re-type the surviving
  // suffix, otherwise the next 229 diff eats the wrong tail.
  h.tapAndGrow(229, "“");
  h.keyup();
  h.runDeferred();
  h.tapAndGrow(229, "”");
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls.slice(-2), ["“", "”"], "the pair is delivered by two direct taps");
  h.compositionstart();
  h.textarea.value = "你好。“好”";          // caret between the quotes
  h.input({ inputType: "insertCompositionText", data: "好" });
  h.fireWatermark("好");                    // xterm appends at the terminal end
  h.compositionend("好");
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls.slice(-4), ["\x7f", "\x7f", "好", "”"],
    "mid-line composition: delete the stale tail, then re-type the composed text + closing quote");
  assert.equal(h.session.iosImeSeen, "你好。“好”", "the textarea value is the final state");

  // stage four (B-1 regression guard): the textarea is only a SUFFIX of the
  // terminal line when English/emoji/paste was delivered by xterm without
  // touching it. The reconcile must keep that prefix and rewrite only the
  // suffix; a full-mirror LCP would delete the delivered English text.
  const h2 = makeHarness({ debug: true });
  h2.bind();
  h2.fireWatermark("abc");              // xterm delivered English; the textarea stayed ""
  h2.compositionstart();                // records the "abc" prefix
  h2.textarea.value = "你好";
  h2.input({ inputType: "insertCompositionText", data: "你好" });
  h2.fireWatermark("你好");             // xterm appends the composition at the terminal end
  h2.compositionend("你好");
  h2.runDeferred();
  assert.deepEqual(h2.term.inputCalls, [], "the delivered English prefix is preserved — only the textarea suffix is reconciled");

  // stage five (safety): when the model does NOT end with the textarea's
  // previous value, the deleted characters are not provably delivered. The
  // delete reconcile must leave the model alone instead of deleting blind.
  const h3 = makeHarness({ debug: true });
  h3.bind();
  h3.fireWatermark("abc");              // model holds delivered text
  h3.textarea.value = "zz";
  h3.input();                           // seen "zz", no delete reconcile (insert)
  h3.textarea.value = "z";
  h3.input({ inputType: "deleteContentBackward" });
  assert.deepEqual(h3.term.inputCalls, [], "an unaligned model is not deleted blind");

  // stage six (B-1 race): the next 229 tap can be processed BEFORE xterm's
  // composition-send timer (user input has priority over 0 ms timers). The
  // composition send then lands while the tap's window is open; it must
  // correct the terminal against the window's baseline instead of being
  // recorded as the tap's own delivery (which would skip the correction and
  // leave the pair before the composed text).
  const h4 = makeHarness({ debug: true });
  h4.textarea.value = "“”";
  h4.bind();                             // model == textarea
  h4.keydown(229);                       // the composition's opening key
  h4.compositionstart();
  h4.textarea.value = "“你好”";            // caret between the quotes
  h4.input({ inputType: "insertCompositionText", data: "你好" });
  h4.compositionend("你好");               // queues the reconcile fallback
  h4.keydown(229);                       // RACE: next tap before that timer
  h4.textarea.value = "“你好1”";
  h4.input();
  h4.keyup();
  h4.fireWatermark("你好");               // xterm's delayed composition send
  h4.runAllZero();                       // composition fallback + keyup flush
  assert.deepEqual(h4.term.inputCalls, ["\x7f", "\x7f", "\x7f", "你", "好", "”", "\x7f", "1", "”"],
    "the composition send is corrected against the tap baseline, then the tap delta lands");

  // stage seven (B-1 cross-composition race): the PREVIOUS composition's send
  // can still be in flight when the next composition starts (input outranks
  // the pair's 0 ms send timer). The model is then missing the pair at the
  // next compositionstart, so the prefix cannot be computed yet; when the
  // pair send lands during the new composition, the prefix must be resolved
  // from the model's new tail before the new composition's send arrives.
  const h5 = makeHarness({ debug: true });
  h5.textarea.value = "。";              // anchor: existing line
  h5.bind();
  h5.keydown(229);                      // pair composition's opening key
  h5.compositionstart();
  h5.textarea.value = "。“”";
  h5.input({ inputType: "insertCompositionText", data: "“”" });
  h5.compositionend("“”");               // pair send timer queued, NOT run yet
  h5.keydown(229);                      // next composition's opening key
  h5.compositionstart();                // model still "。", base "。“”" -> prefix unknown
  h5.textarea.value = "。“你好”";         // caret between the pair
  h5.input({ inputType: "insertCompositionText", data: "你好" });
  h5.fireWatermark("“”");               // the PAIR's delayed send lands mid-composition
  h5.compositionend("你好");
  h5.fireWatermark("你好");              // the new composition's send
  h5.runAllZero();
  assert.deepEqual(h5.term.inputCalls, ["\x7f", "\x7f", "\x7f", "你", "好", "”"],
    "the delayed pair send is absorbed, then the mid-line composition is corrected");
});

test("ios-ime 4: multi-tap keeps the EARLIEST baseline and re-arms every 229", () => {
  // upstream semantics: the baseline is never re-read mid-window; iOS long-press
  // streams 229s so each keydown re-arms the failsafe (review M17) — the previous
  // failsafe timer entry is REPLACED, and rearmed === keptEarliest on the pending row.
  const h = makeHarness({ debug: true });
  h.bind();
  h.keydown(229); // baseline ""
  h.textarea.value = "ab";
  h.input();
  h.keydown(229); // second tap mid-window
  assert.equal(h.session.iosImePending.baseline, "", "the baseline stays the FIRST");
  const pending = h.rows("pending");
  assert.equal(pending.length, 2, "one pending row per 229 keydown");
  assert.equal(pending[1].keptEarliest, true, "the second tap keeps the earliest baseline");
  assert.equal(pending[1].rearmed, true, "rearmed === keptEarliest");
  const failsafes = h.bridgeTimers();
  assert.equal(failsafes.length, 2, "the failsafe was re-armed, not skipped");
  assert.ok(failsafes[0].cleared, "the previous failsafe timer entry was replaced");
  assert.ok(!failsafes[1].cleared, "the newest failsafe timer entry is live");
});

test("ios-ime 5: two consecutive windows never swallow each other (HIGH-1)", () => {
  // HIGH-1/M5: emissions reset at baseline creation AND at the closing flush.
  // Without reset ②, window 1's watermark ["b"] would branch-B-suppress window
  // 2's own "b" — the stale watermark must be gone before the next window.
  const h = makeHarness({ debug: true });
  h.bind();
  h.tapAndGrow(229, "a");
  h.fireWatermark("b"); // a watermark entry that WOULD suppress window 2 if it leaked
  h.keyup();
  h.runDeferred();
  assert.equal(h.session.iosImeEmissions.length, 0, "reset ②: the closing flush emptied the emissions");
  h.tapAndGrow(229, "b"); // window 2, fresh baseline "a"
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["a", "b"], "each window delivers its own delta exactly once");
  const deliver = h.rows("deliver");
  assert.equal(deliver.length, 2, "one deliver row per window");
  assert.equal(deliver[1].branch, "A", "window 2 sees an empty watermark — not suppressed by window 1");
});

test("ios-ime 6: failsafe rescue + the dead-key bounded second chance (N2 stage two)", () => {
  // stage one: a MISSED keyup — only the failsafe can rescue the bytes.
  // stage two (N2): a dead-key tap (229, NO insertion) leaves an empty delta:
  // the first keyup flush ARMS and stays open (bounded second chance), the
  // failsafe then closes UNCONDITIONALLY — a pending leak would poison every
  // later tap with a stale baseline. The NEXT character still delivers.
  const h = makeHarness({ debug: true });
  h.bind();
  h.tapAndGrow(229, "x"); // keydown... no keyup
  h.runFailsafe();
  assert.deepEqual(h.term.inputCalls, ["x"], "the failsafe delivers the pending bytes");
  assert.equal(h.session.iosImePending, null, "the failsafe closed the window");
  h.keydown(229); // dead-key tap: the value never grows
  h.keyup(0);
  h.runDeferred(); // empty delta -> arm, stay open
  assert.equal(h.session.iosImeFailsafeArmed, true, "the first empty flush armed");
  assert.notEqual(h.session.iosImePending, null, "the window stayed open for its second chance");
  h.runFailsafe(); // unconditional close (N2)
  assert.equal(h.session.iosImePending, null, "the failsafe closed unconditionally");
  assert.equal(h.session.iosImeFailsafeArmed, false, "armed reset on close");
  h.tapAndGrow(229, "z"); // the NEXT character delivers normally
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["x", "z"], "the dead key delivered nothing, the next char did");
});

test("ios-ime 7: repeated 229 re-arms; two empty-delta keyup flushes close the window (G1 stage two)", () => {
  // G1's else branch: the bounded second chance is spent by the FIRST empty
  // keyup flush; the SECOND empty flush closes (armed was already true), and
  // close resets armed so the next window gets its own fresh second chance.
  const h = makeHarness({ debug: true });
  h.bind();
  h.keydown(229);
  h.keydown(229); // re-arm — the baseline stays ""
  assert.equal(h.bridgeTimers().length, 2, "the second 229 re-armed the failsafe");
  h.keyup();
  h.runDeferred(); // empty delta, unarmed -> arm
  assert.equal(h.session.iosImeFailsafeArmed, true, "the first empty flush armed");
  assert.notEqual(h.session.iosImePending, null, "the window stayed open once");
  // armed is the AT-ENTRY value (DATA-COLLECTION §一): the first flush enters
  // unarmed, the second enters armed — forcing armedAtEntry=false fails here.
  const deliver = h.rows("deliver");
  assert.equal(deliver.length, 1, "the first empty flush emitted its deliver row");
  assert.equal(deliver[0].armed, false, "first flush's deliver row: armed === false (at-entry)");
  assert.equal(deliver[0].branch, null, "first flush's deliver row: branch === null on the empty delta");
  h.keyup();
  h.runDeferred(); // empty delta again, armed -> unconditional close (G1)
  assert.equal(h.session.iosImePending, null, "the second empty flush closed the window");
  assert.equal(h.session.iosImeFailsafeArmed, false, "close resets the armed flag");
  const deliver2 = h.rows("deliver");
  assert.equal(deliver2.length, 2, "the second empty flush emitted its deliver row");
  assert.equal(deliver2[1].armed, true, "second flush's deliver row: armed === true (at-entry)");
  assert.equal(deliver2[1].branch, null, "second flush's deliver row: branch === null on the empty delta");
  h.tapAndGrow(229, "a"); // the next character delivers
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["a"], "the next character delivers normally");
});

test("ios-ime 8: blur is flush-then-clear; an interleaved keyup-defer delivers exactly once (F6 stage two)", () => {
  // F6: the pending guard is the flush's FIRST line, so a keyup-deferred flush
  // that arrives AFTER the blur flush already delivered-and-closed must be a
  // no-op — correctness may not depend on arrival order. Blur also terminates a
  // still-open window: the blur flush arms (empty delta, stays open), then the
  // blur clear branch sweeps pending + timer + armed and logs clear(blur).
  const h = makeHarness({ debug: true });
  h.bind();
  h.tapAndGrow(229, "x");
  h.keyup(); // queues the deferred flush
  h.blur(); // blur flushes FIRST
  assert.deepEqual(h.term.inputCalls, ["x"], "blur delivered exactly once");
  h.runDeferred(); // the still-queued deferred flush
  assert.equal(h.session.iosImePending, null, "the deferred flush found pending null — no-op");
  assert.deepEqual(h.term.inputCalls, ["x"], "exactly ONE delivery total");
  assert.deepEqual(h.rows("clear").map((r) => r.reason), ["close-window"], "one clear row — the blur flush closed, no double log");
  h.tapAndGrow(229, ""); // a STILL-OPEN window whose flush will be empty
  h.blur(); // blur flush arms (stays open) -> blur clear branch sweeps
  assert.equal(h.session.iosImePending, null, "blur cleared the still-open window");
  assert.equal(h.session.iosImeFailsafeArmed, false, "blur reset armed on termination");
  assert.ok(h.bridgeTimers().every((t) => t.cleared), "blur cleared the failsafe timer");
  assert.deepEqual(h.rows("clear").map((r) => r.reason), ["close-window", "blur"], "the blur clear row follows");
  // stage three — blur self-heal of the missed-compositionend latch: focus
  // loss can abort a composition with NO compositionend; the blur handler's
  // UNCONDITIONAL unlatch is the only self-heal. Removing it would leave the
  // composing flag latched and mute the state machine for the term's life.
  h.compositionstart(); // latch composing, never end it
  assert.equal(h.session.iosImeComposing, true, "composing latched with no compositionend to follow");
  h.blur();
  assert.equal(h.session.iosImeComposing, false, "blur unlatched the abandoned composition unconditionally");
  assert.deepEqual(h.rows("clear").map((r) => r.reason), ["close-window", "blur"], "the self-heal blur logged no extra clear row — there was no pending to sweep");
  h.tapAndGrow(229, "y"); // the bridge is NOT muted: a plain direct-commit tap
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["x", "y"], "the post-blur tap delivers — the bridge self-healed");
  assert.deepEqual(h.rows("clear").map((r) => r.reason), ["close-window", "blur", "close-window"], "the self-heal window closes normally");
});

test("ios-ime 9: an external clear emits no ghost DEL — the lastSeen guard holds", () => {
  // the vendored bundle assigns textarea.value= in three places (blur clear,
  // ^C/CR clear, Linux middle-click): an external rewrite is NOT a user delete.
  // The flush diffs against iosImeSeen, never the externally cleared live
  // value — otherwise every ^C would send a phantom \x7f into the shell.
  const h = makeHarness({ debug: true });
  h.bind();
  h.textarea.value = "abc";
  h.keydown(229); // baseline "abc"
  h.textarea.value = ""; // external clear WITHOUT the input handler — xterm's blur/^C
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, [], "current fell back to iosImeSeen — zero ghost bytes");
  const deliver = h.rows("deliver");
  assert.equal(deliver.length, 1, "one deliver row");
  assert.equal(deliver[0].current, "abc", "the deliver row's current is the seen value, not the cleared live value");
  // stage two — R2-M1 replay (PR round 2): an EXTERNAL rewrite mid-window is
  // FLUSH-THEN-TERMINATE at the next 229 tap, never terminate-and-drop. A
  // programmatic textarea.value="" dispatches NO input event, so seen stays
  // stale while live goes empty; the next tap sees live!==seen, flushes the
  // window's last delivery chance (via=external-rewrite) THEN terminates the
  // residue and re-baselines to the LIVE value -- so the flush yields the fresh
  // "x", not a ghost \x7f off the stale "abc" baseline. First settle stage one's
  // STILL-ARMED open window (its second empty-delta keyup flush closes it, G1
  // else-branch) so the window under test is FRESH (armed=false) -- otherwise
  // the divergence flush would take the second-chance-spent close path and the
  // terminator's own clear row could never appear.
  h.keyup();
  h.runDeferred(); // armed was true -> unconditional close (G1): clear(close-window)
  h.setValueRaw("abc");
  h.keydown(229);            // live===seen here: no rewrite, a fresh abc baseline
  assert.equal(h.session.iosImePending.baseline, "abc", "the window rides on the abc baseline");
  h.setValueRaw("");         // external rewrite, NO input event -- seen stays "abc", live goes ""
  h.keydown(229);           // next tap: live!==seen -> flush-then-terminate, re-baseline to live ""
  // the flush rode its LAST delivery chance: empty delta (seen still equals the
  // stale baseline) -> ARM (branch null), the window stays open, THEN the
  // terminator sweeps it (Mavis MINOR: the terminator leaves its own clear row).
  const erDeliver = h.rows("deliver").filter((r) => r.via === "external-rewrite");
  assert.equal(erDeliver.length, 1, "the divergence tap logged exactly ONE deliver row via external-rewrite");
  assert.equal(erDeliver[0].delta, "", "the flush's delta is empty -- seen still equals the stale baseline");
  assert.equal(erDeliver[0].branch, null, "empty delta -> branch null");
  assert.ok(h.rows("clear").some((r) => r.reason === "external-rewrite"), "the terminator logged clear(reason=external-rewrite) -- the flush armed, the terminator cleared");
  assert.equal(h.session.iosImePending.baseline, "", "the stale abc baseline was TERMINATED and re-baselined to the live empty value");
  assert.equal(h.session.iosImeFailsafeArmed, false, "termination reset the armed flag -- no double window, no stale armed carry-over");
  h.textarea.value = "x";
  h.input();                // seen now "x"
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["x"], "the fresh tap delivers its own x -- NOT a ghost DEL off the stale baseline");
  assert.equal(h.session.iosImePending, null, "exactly one window, now closed");
  // stage three — R2-M1 NON-empty rescue (review round 3): the exact proven loss
  // sequence with an UNDELIVERED increment still in seen -- keydown229 on "abc"
  // -> grow to "abcd" (input refreshes seen, NO keyup) -> external clear (NO
  // input event) -> keydown229 divergence: the flush-then-terminate fix must
  // DELIVER the undelivered "d" on the external-rewrite flush (round 1's
  // terminate-and-drop lost exactly this byte). A NON-empty flush CLOSES the
  // window itself (close order), so pending is NULL right after the deliver and
  // the terminator's own clear row must NOT appear -- the behavior that
  // distinguishes this sub-case from the arm-path sub-case above, where the
  // empty flush armed and the terminator logged clear(external-rewrite).
  h.setValueRaw("abc");
  h.input();              // seen "abc" -- the abc state rides in normally
  h.keydown(229);       // live===seen -> no divergence, fresh baseline "abc"
  assert.equal(h.session.iosImePending.baseline, "abc", "the rescue window baselines on abc");
  h.setValueRaw("abcd");
  h.input();            // seen "abcd" -- the undelivered increment "d" rides in seen, NO keyup
  h.setValueRaw("");    // external clear, NO input event -- live "", seen stays "abcd"
  const erClearsBefore = h.rows("clear").filter((r) => r.reason === "external-rewrite").length;
  h.keydown(229);     // divergence -> flush-then-terminate
  assert.deepEqual(h.term.inputCalls, ["x", "d"], "the external-rewrite flush DELIVERED the undelivered d -- NOT terminate-and-drop");
  const erDeliver2 = h.rows("deliver").filter((r) => r.via === "external-rewrite");
  assert.equal(erDeliver2.length, 2, "stage two's arm-path row plus this non-empty rescue row");
  assert.equal(erDeliver2[1].delta, "d", "the flush's delta is the undelivered increment");
  assert.equal(erDeliver2[1].payload, "d", "the payload is the undelivered increment");
  assert.equal(erDeliver2[1].branch, "A", "empty watermark -> branch A");
  assert.equal(h.session.iosImePending.baseline, "", "the non-empty flush CLOSED the window and this same keydown re-baselined to the live empty value -- pending was NULL at the terminator's guard");
  assert.equal(h.rows("clear").filter((r) => r.reason === "external-rewrite").length, erClearsBefore, "the terminator logged NO external-rewrite clear row -- pending was already NULL right after the deliver, so its clear-row guard skipped (the arm-path sub-case above logged one)");
  assert.equal(h.rows("clear")[h.rows("clear").length - 1].reason, "close-window", "the flush's own close-window row is the newest clear row");
  h.tapAndGrow(229, "e"); // a fresh tap riding normally
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["x", "d", "e"], "the fresh tap delivers its own e -- and d was never double-sent");
  assert.equal(h.session.iosImePending, null, "the rescue window closed at the flush; the fresh tap's window now closed too");
});

test("ios-ime 10: the pinned upstream #5835 equal-length sequence yields exactly \\x7f。", () => {
  // plan §3.3 pinned sequence: baseline " ，！ " -> current " ，！。": LCP=3,
  // removed=1 -> DEL + insert, branch A (empty watermark) delivers per code point.
  const h = makeHarness({ debug: true });
  h.bind();
  h.textarea.value = " ，！ ";
  h.keydown(229); // baseline " ，！ "
  h.textarea.value = " ，！。";
  h.input();
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["\x7f", "。"], "DEL the stale space, then insert 。 — exactly, in order");
  assert.equal(h.rows("deliver")[0].branch, "A", "empty watermark -> branch A");
});

test("ios-ime 11: iosImeDeltaBytes — pure shrink is ONE DEL, replace and append shapes pinned", () => {
  // the pure delta function straight from the sliced block: "abc"->"a" is
  // \x7f ONCE (xterm single-DEL semantics), never two; an equal-length replace
  // emits DEL×removed + insert; a pure append emits only the suffix.
  const d = (b, c) => makeHarness().api.iosImeDeltaBytes(b, c);
  assert.equal(d("abc", "a"), "\x7f", "pure shrink is exactly ONE DEL");
  assert.equal(d("abc", "axc"), "\x7f\x7fxc", "replace: DEL×removed + appended");
  assert.equal(d("abc", "abcd"), "d", "pure append: only the suffix");
  // The reconcile helper is the exact-removal counterpart used by the
  // composition/deletion paths: a mid-line edit deletes back to the
  // divergence and re-types the surviving suffix.
  const r = (b, c) => makeHarness().api.iosImeReconcileBytes(b, c);
  assert.equal(r("abc", "abc"), "", "identical states need no bytes");
  assert.equal(r("abc", "a"), "\x7f\x7f", "an exact shrink deletes EVERY removed code point (unlike the 229-window single-DEL parity)");
  assert.equal(r("“”好", "“好”"), "\x7f\x7f好”", "mid-line composition: delete the tail, re-type the suffix");
});

test("ios-ime 12: emissions scope resets — baseline creation and closing flush, armed keeps", () => {
  // HIGH-1/M5 reset points: ① baseline creation empties the watermark list,
  // ② every closing flush empties it; the arm path (empty delta, stays open)
  // KEEPS it so the watermark keeps accumulating across the bounded second chance.
  const h = makeHarness({ debug: true });
  h.bind();
  h.tapAndGrow(229, "a");
  h.fireWatermark("stale");
  assert.deepEqual(h.session.iosImeEmissions, ["stale"], "the watermark recorded");
  h.keyup();
  h.runDeferred(); // closes -> reset ②
  assert.deepEqual(h.session.iosImeEmissions, [], "reset ②: the closing flush emptied the emissions");
  h.tapAndGrow(229, "b");
  h.fireWatermark("stale");
  h.compositionstart(); // clears pending but NOT emissions, latches composing
  assert.deepEqual(h.session.iosImeEmissions, ["stale"], "compositionstart keeps emissions — the next baseline resets them");
  h.compositionend("你好"); // unlatch; emissions untouched
  assert.deepEqual(h.session.iosImeEmissions, ["stale"], "compositionend keeps emissions too");
  h.runDeferred(); // drain the composition reconcile: clears the composition prefix/base
  h.keydown(229); // new baseline -> reset ①
  assert.deepEqual(h.session.iosImeEmissions, [], "reset ①: baseline creation emptied the emissions");
  h.keyup();
  h.runDeferred(); // empty delta -> arm, stays open
  h.fireWatermark("kept");
  assert.deepEqual(h.session.iosImeEmissions, ["kept"], "the arm path keeps the emissions alive across the second chance");
});

test("ios-ime 13: the iosImeSending reentrancy flag excludes the bridge's own echo", () => {
  // HIGH-1/M5: term.input goes through triggerDataEvent -> onData, so without
  // the flag the bridge's own delivery would poison the watermark and suppress
  // the NEXT window's delta. Stage one drives a REAL delivery whose fake
  // term.input RE-FIRES the watermark handler mid-send (the actual
  // triggerDataEvent -> onData echo) and observes the bridge's OWN flag-set —
  // deleting the flag-set line must fail here, not just the manual pin.
  const h = makeHarness({ debug: true });
  h.bind();
  h.tapAndGrow(229, "ab"); // window open, delta "ab"
  const term = h.term;
  const sendingAtInput = [];
  term.input = (bytes) => {
    sendingAtInput.push(h.session.iosImeSending === true);
    term.inputCalls.push(bytes);
    if (term.__wm) term.__wm(bytes); // the real echo: triggerDataEvent -> onData
  };
  h.keyup();
  h.runDeferred();
  assert.deepEqual(term.inputCalls, ["a", "b"], "the delivery itself completed — every code point");
  assert.equal(sendingAtInput.length, 2, "both code points delivered through the instrumented path");
  assert.ok(sendingAtInput.every((s) => s === true), "iosImeSending was TRUE for the whole bridge delivery");
  assert.deepEqual(h.session.iosImeEmissions, [], "the bridge's own mid-send echo never entered the watermark");
  assert.equal(h.session.iosImeSending, false, "iosImeSending reset in finally");
  // stage two: manual pin of the watermark's own flag clause (the window must
  // exist — the watermark only records while pending).
  h.tapAndGrow(229, "c"); // fresh window open
  h.session.iosImeSending = true;
  h.fireWatermark("echo");
  assert.deepEqual(h.session.iosImeEmissions, [], "while sending, the watermark ignores its own echo");
  h.session.iosImeSending = false;
  h.fireWatermark("real");
  assert.deepEqual(h.session.iosImeEmissions, ["real"], "outside sending, the watermark records");
  // stage three — emissions COUNT cap pin (plan §3.3): 70 short distinct
  // emissions through the open watermark must stop at EXACTLY the sliced
  // iosImeEmissionsMaxCount entries and never throw — the short strings keep
  // total chars far below iosImeEmissionsMaxChars, so only the count can bind.
  const shortEmissions = [];
  for (let i = 0; i < 70; i++) shortEmissions.push("e" + i);
  assert.doesNotThrow(() => { for (const s of shortEmissions) h.fireWatermark(s); }, "70 short emissions past the count cap must not throw");
  assert.equal(h.session.iosImeEmissions.length, h.api.iosImeEmissionsMaxCount, "the count cap pinned: EXACTLY iosImeEmissionsMaxCount entries survive");
  // stage four — emissions CHAR cap pin on a FRESH window (flush the capped
  // one closed first, so baseline creation resets the list): 100 long strings
  // whose cumulative length crosses iosImeEmissionsMaxChars BEFORE the 64-entry
  // count cap could bind — 80-char entries stop at 51 (4080 chars), so the
  // char cap is what freezes the list; a removed char-cap line would grow past
  // the cap (or to the count cap) and fail the assertions below.
  h.keyup();
  h.runDeferred(); // closes the capped window, delivering its own "c"
  h.tapAndGrow(229, "f"); // FRESH window, emissions reset by baseline creation
  assert.deepEqual(h.session.iosImeEmissions, [], "the fresh window starts with empty emissions");
  assert.equal(h.session.iosImeSending, false, "sending flag clear — the watermark records again");
  const longEmissions = [];
  for (let i = 0; i < 100; i++) longEmissions.push("L" + String(i).padStart(2, "0") + "x".repeat(77));
  assert.doesNotThrow(() => { for (const s of longEmissions) h.fireWatermark(s); }, "100 long emissions past the char cap must not throw");
  const recordedChars = h.session.iosImeEmissions.reduce((n, s) => n + s.length, 0);
  assert.ok(recordedChars <= h.api.iosImeEmissionsMaxChars, "the char cap pinned: total recorded chars stop at iosImeEmissionsMaxChars");
  assert.ok(h.session.iosImeEmissions.length < h.api.iosImeEmissionsMaxCount, "the char cap — NOT the count cap — halted the growth: the pin is discriminative");
  const frozenSnapshot = h.session.iosImeEmissions.slice();
  assert.doesNotThrow(() => { h.fireWatermark("x".repeat(80)); h.fireWatermark("y".repeat(80)); }, "post-cap emissions must not throw");
  assert.deepEqual(h.session.iosImeEmissions, frozenSnapshot, "stop-appending: the list is frozen at the cap");
  // stage five — the capped window still flushes normally: branch D over a
  // near-full watermark delivers its own delta and closes sane.
  h.keyup();
  h.runDeferred();
  assert.equal(h.term.inputCalls[h.term.inputCalls.length - 1], "f", "the capped window still delivered its own delta");
  assert.equal(h.session.iosImePending, null, "the capped window closed normally");
  assert.deepEqual(h.session.iosImeEmissions, [], "close reset the emissions");
  assert.equal(h.session.iosImeSending, false, "sending flag sane after the flush");
});

test("ios-ime 14: per-code-point chunking — an astral char is ONE code point", () => {
  // M6: the payload is sent per CODE POINT, never per UTF-16 unit: a surrogate
  // pair must arrive as a single term.input call, not two halves.
  const h = makeHarness({ debug: false });
  h.bind();
  h.keydown(229); // baseline ""
  h.textarea.value = "\u{1F600}x";
  h.input();
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["\u{1F600}", "x"], "exactly two calls, the astral char whole");
  // stage two — code-point LCP (PR round M5): replacing an astral char
  // (a😀 -> a😃) must delete exactly ONE code point and insert the new one,
  // never a lone surrogate. At UTF-16-unit granularity the LCP would land
  // mid-surrogate-pair and emit a dangling low surrogate; at code-point
  // granularity (Array.from) the whole 😀 is one removed unit -> one \x7f.
  h.setValueRaw("a\u{1F600}");
  h.keydown(229);            // fresh baseline "a\u{1F600}"
  assert.equal(h.session.iosImePending.baseline, "a\u{1F600}", "the window baselines on the astral string");
  h.textarea.value = "a\u{1F603}"; // replace 😀 with 😃 (both surrogate pairs)
  h.input();
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls.slice(2), ["\x7f", "\u{1F603}"], "one DEL for the whole removed astral char, then the new one whole");
  assert.ok(!h.term.inputCalls.some((c) => c.length === 1 && c.charCodeAt(0) >= 0xDC00 && c.charCodeAt(0) <= 0xDFFF), "no lone low surrogate is EVER emitted");
  assert.ok(!h.term.inputCalls.some((c) => c.length === 1 && c.charCodeAt(0) >= 0xD800 && c.charCodeAt(0) <= 0xDBFF), "no lone high surrogate is EVER emitted");
});

test("ios-ime 15: a whole rgb: delta passes the filter and keeps per-code-point delivery", () => {
  // Issue #163 removed the bare rgb: response guess. The bridge still delivers
  // per code point, preserving its existing ordering and watermark semantics.
  const h = makeHarness({ debug: true });
  assert.equal(isTerminalQueryResponse("rgb:ff0000"), false, "plain text is never a query response without ESC");
  for (const cp of Array.from("rgb:ff0000")) {
    assert.equal(isTerminalQueryResponse(cp), false, `a lone ${JSON.stringify(cp)} is never a query response`);
  }
  h.bind();
  h.keydown(229); // baseline ""
  h.textarea.value = "rgb:ff0000";
  h.input();
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, Array.from("rgb:ff0000"), "delivered per code point — no bulk whole-string to swallow");
});

test("ios-ime 16: ensure-binding is idempotent per term", () => {
  // M10: the idempotency flag is TERM-scoped, so re-ensure on the SAME term is
  // a complete no-op — no extra listeners, no extra watermark registration, and
  // exactly one [ios-ime] bound row (DATA-COLLECTION §二's collection precondition).
  const h = makeHarness({ debug: true });
  h.bind();
  const firstCount = h.textarea.registrations.length;
  const firstDisposables = h.term.disposables.length;
  const firstBoundRows = h.rows("bound").length;
  const firstDisposable = h.session.iosImeDataDisposable;
  h.bind();
  h.bind();
  assert.equal(firstCount, 7, "keydown + input + keyup + compositionstart + compositionend + blur, plus debug-only beforeinput");
  assert.equal(h.textarea.registrations.length, firstCount, "no listener growth on re-ensure");
  assert.equal(h.term.disposables.length, firstDisposables, "no watermark growth on re-ensure");
  assert.equal(h.rows("bound").length, firstBoundRows, "exactly one bound row");
  assert.equal(h.session.iosImeDataDisposable, firstDisposable, "the SAME disposable survives re-ensure");
  assert.equal(firstDisposable.disposeCount, 0, "re-ensure on the same term disposes NOTHING");
});

test("ios-ime 17: a rebuilt term re-binds with fully reset state and zero ghost bytes", () => {
  // M10: the flag is term-scoped BECAUSE a Terminal can be rebuilt onto the
  // same session object — the stale window (old baseline vs the re-initialized
  // seen value) would compute a ghost \x7f into the NEW terminal; a latched
  // composing flag or a stale armed flag would mute or mis-close its first window.
  const h = makeHarness({ debug: true });
  h.bind();
  h.keydown(229); // baseline ""
  h.keyup();
  h.runDeferred(); // empty delta -> armed, stays open
  h.session.iosImeComposing = true; // latched
  h.fireWatermark("live"); // live emissions on the old term
  const oldDisposable = h.session.iosImeDataDisposable;
  const freshTextarea = makeTextarea();
  freshTextarea.value = "fresh";
  h.session.term = makeTerm(freshTextarea); // a rebuilt term on the SAME session
  h.bind(); // rebind — the term-scoped flag allows it
  assert.equal(oldDisposable.disposed, true, "the old watermark disposable disposed");
  assert.equal(oldDisposable.disposeCount, 1, "the old watermark disposable disposed EXACTLY once — not twice");
  assert.equal(h.session.iosImePending, null, "the stale pending window was reset");
  assert.equal(h.session.iosImeFailsafeArmed, false, "the armed flag was reset");
  assert.equal(h.session.iosImeComposing, false, "the composing latch was reset");
  assert.deepEqual(h.session.iosImeEmissions, [], "the emissions were reset");
  assert.equal(h.session.iosImeSeen, "fresh", "iosImeSeen re-initialized from the NEW textarea");
  assert.equal(freshTextarea.registrations.length, 7, "the new term carries exactly one fresh listener set");
  h.tapAndGrow(229, "X");
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.session.term.inputCalls, ["X"], "the post-rebind tap delivers on the NEW term with zero ghost bytes");
});

test("ios-ime 18: dead-term tolerance — guard order and a mid-payload throw (F6 ordering asserted)", () => {
  // the failsafe timer outlives the destroy paths (plan §3.2), so flush must
  // tolerate a null term — and the pending guard is the FIRST line, before the
  // term guard (F6). A term.input throwing mid-payload drops the remainder and
  // resets iosImeSending in finally (the flushQuickKeysQueue precedent).
  const h = makeHarness({ debug: true });
  h.bind();
  h.tapAndGrow(229, "abc"); // open a pending window through the bound listener
  const term = h.session.term;
  h.session.term = null;
  assert.doesNotThrow(() => h.runFailsafe(), "a failsafe flush against a dead term must not throw");
  assert.notEqual(h.session.iosImePending, null, "the term guard returned silently — the window is intact");
  assert.doesNotThrow(() => h.api.flushIosIme({ iosImePending: null, term: null }, "blur"), "dead-term: pending guard and term guard both return silently — no throw");
  // F6 ordering made DISCRIMINATIVE by a throwing term getter: with pending
  // falsy the flush must return on line 1 and NEVER read session.term — a
  // term-first guard would read it on its first line and throw here.
  const throwingTermSession = { get term() { throw new Error("session.term touched before the pending guard"); } };
  assert.doesNotThrow(() => h.api.flushIosIme(throwingTermSession, "blur"), "F6 ordering: pending falsy — the flush never reads session.term; a term-first guard would throw");
  // non-vacuity: with pending SET the flush must reach the line-2 term guard
  // and read session.term — so the doesNotThrow above cannot pass by accident.
  assert.throws(() => h.api.flushIosIme({ iosImePending: { baseline: "" }, get term() { throw new Error("term guard reached with pending set"); } }, "blur"), /term guard reached/, "with pending set the flush reaches the term guard and reads session.term");
  h.session.term = term; // revive
  h.keyup(); // the window is still open; queue the deferred flush
  h.term.throwScript = [null, new Error("disposed"), null];
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["a"], "the remainder after the throw is dropped");
  assert.equal(h.session.iosImeSending, false, "iosImeSending reset in finally");
  assert.equal(h.session.iosImePending, null, "the window closed before the send (close order)");
});

test("ios-ime 19: keyup-before-input — the deferred flush arms, the failsafe delivers exactly once", () => {
  // the assumed order (§六): the deferred flush runs BEFORE the IME insertion
  // lands -> empty delta -> the bounded second chance stays open; the failsafe
  // flush then sees the grown value and delivers exactly once — not zero, not two.
  const h = makeHarness({ debug: true });
  h.bind();
  h.keydown(229); // baseline ""
  h.keyup(); // the insertion has NOT landed yet
  h.runDeferred(); // empty delta -> arm, stay open
  assert.equal(h.session.iosImeFailsafeArmed, true, "the empty-delta flush armed");
  assert.notEqual(h.session.iosImePending, null, "the window stayed open for its second chance");
  h.textarea.value = "a"; // the late insertion
  h.input();
  h.runFailsafe();
  assert.deepEqual(h.term.inputCalls, ["a"], "exactly ONE delivery of the byte");
  assert.equal(h.session.iosImePending, null, "the window closed");
  // stage two — FIFO ordering (PR round M4): emulate xterm's OWN keydown timer.
  // xterm queues its setTimeout(0) textarea diff at KEYDOWN, i.e. before the
  // bridge's keyup-defer, so under FIFO that timer runs first, lands the
  // insertion, and fills the watermark -- so the flush then adjudicates against
  // a NON-empty emissions array and branch C silences the fully-delivered
  // delta (no double send). Running the 0ms queue in LIFO order would flip the
  // branch to A and make the bridge double-send.
  h.keydown(229);                     // fresh window, baseline "a" (live===seen, not a rewrite)
  assert.equal(h.session.iosImePending.baseline, "a", "the new window baselines on the current value");
  h.scheduleZero(() => {             // xterm's own keydown timer: enqueued BEFORE our keyup-defer
    h.textarea.value = "ab";         // the insertion lands on xterm's tick
    h.input();                       // its input event refreshes seen to "ab"
    h.fireWatermark(h.textarea.value); // xterm's own onData diff delivers the whole value
  });
  h.keyup();                         // queues the bridge's keyup-defer AFTER xterm's timer
  h.runAllZero();                    // FIFO: xterm's timer first (fills the watermark), then the flush
  assert.deepEqual(h.term.inputCalls, ["a"], "exactly ONE delivery total -- the bridge added NOTHING");
  const del = h.rows("deliver");
  assert.equal(del[del.length - 1].branch, "C", "the flush adjudicated against the NON-empty watermark -> branch C");
  assert.equal(del[del.length - 1].payload, "", "branch C is silent for the fully-delivered delta");
  assert.equal(h.session.iosImePending, null, "the window closed");
});

test("ios-ime 20: a non-229 keydown is inert — no window, no timer, no pending row", () => {
  // keyCode 229 is the IME-tap signature; plain keys ride xterm's normal path
  // and the bridge must stay completely out of the way (plan §3.2).
  const h = makeHarness({ debug: true });
  h.bind();
  h.keydown(65);
  assert.equal(h.session.iosImePending, null, "no pending window");
  assert.equal(h.bridgeTimers().length, 0, "no failsafe timer");
  assert.deepEqual(h.rows("pending"), [], "no pending row");
  assert.equal(h.session.iosImeFailsafeArmed, false, "armed untouched");
});

test("ios-ime 21 (#150 gate): the shared availability predicate blocks the 229 flush — zero term.input, model UNKNOWN", () => {
  // issue #150 T01 (PLAN §2.3 items 1/2 + §5.1 item 4): the bridge must ask
  // the SAME read-only input-availability predicate as the onData factories
  // BEFORE calling term.input, and a rejected send must leave the terminal-
  // line model UNKNOWN (null) — never claim bytes that never left. The
  // injected isTTYInputReady defaults true for every pre-existing scenario
  // (the shipped block ignores the parameter entirely, so their semantics
  // are byte-identical); the false half below is the #150 red: the old
  // bridge sends anyway and marks the model as if delivered.
  //
  // Control (gate open): the scenario-1 pure-append rescue still delivers —
  // proving the injection is real plumbing, not a vacuous parameter.
  const open = makeHarness({ debug: false, ttyInputReady: true });
  open.bind();
  open.keydown(229); // baseline ""
  open.textarea.value = "a";
  open.input();
  open.keyup();
  open.runDeferred();
  assert.deepEqual(open.term.inputCalls, ["a"], "gate open: the rescue still delivers the appended code point");
  assert.equal(open.session.iosImeTermText, "a", "gate open: the model tracks the delivered terminal line");

  // Gate closed: hard refusal before term.input. Under the new contract the
  // payload path returns false, the flush marks the model UNKNOWN, and zero
  // bytes may reach the term. The shipped bridge reads none of this — it
  // delivers "a" and advances the model to "a" — which is the failing
  // pre-fix behaviour this case exists to pin (TASK T01 completion evidence:
  // "IME 用例在旧实现上确实发送…证明注入判定真实参与而非 vacuous pass").
  const shut = makeHarness({ debug: false, ttyInputReady: false });
  shut.bind();
  shut.keydown(229); // baseline ""
  shut.textarea.value = "a";
  shut.input();
  shut.keyup();
  shut.runDeferred();
  assert.deepEqual(shut.term.inputCalls, [], "gate closed: ZERO term.input (the old bridge ignores the predicate and sends — expected red until T03)");
  assert.equal(shut.session.iosImeTermText, null, "gate closed: iosImeTermText is UNKNOWN (null), not the un-sent text");
});

// --- issue #150 T03b: the unavailable-state coverage ------------------------
// The shipped entering-unavailable cleanup, sliced REAL. dropPendingTTYInput
// lives OUTSIDE the banner block (index.html's narrow duty, PLAN §3.1); its
// bridge-side half is what the three scenarios below drive. Its own
// collaborators are sliced from the shipped source or injected — never
// restated here.
const gateStatusFn = new Function(
  sliceStatement(indexSource, "const INSTANCE_LIVE_STATUSES") + "\n" +
  sliceStatement(indexSource, "const INSTANCE_PENDING_STATUSES") + "\n" +
  ["function isInstanceLiveStatus", "function isInstancePendingStatus", "function isInstanceTerminalStatus"]
    .map((h) => sliceBlock(indexSource, h)).join("\n") +
  "\n;return isInstanceTerminalStatus;"
)();
const dropPendingTTYInputFactory = new Function(
  "state", "isTTYInputReady", "isInstanceTerminalStatus", "clearTimeout",
  sliceBlock(indexSource, "function dropPendingTTYInput") + "\n;return dropPendingTTYInput;"
);

test("ios-ime 22 (#150 unavailable): every bridge send path — failsafe flush, composition reconcile, deletion reconcile — sends ZERO term.input and leaves the model UNKNOWN", () => {
  const gate = { on: false };
  // (a) the 229 window closed by the 750 ms FAILSAFE instead of keyup-defer:
  const a = makeHarness({ ttyInputReady: () => gate.on });
  a.bind();
  a.keydown(229);
  a.textarea.value = "a";
  a.input();
  a.runFailsafe();
  assert.deepEqual(a.term.inputCalls, [], "failsafe flush: zero term.input");
  assert.equal(a.session.iosImeTermText, null, "failsafe flush: model UNKNOWN, not the un-sent text");
  // (b) the compositionend reconcile timer's send:
  const b = makeHarness({ ttyInputReady: () => gate.on });
  b.bind();
  b.compositionstart();
  b.setValueRaw("\u4f60");
  b.compositionend();
  b.runDeferred();
  assert.deepEqual(b.term.inputCalls, [], "composition reconcile: zero term.input");
  assert.equal(b.session.iosImeTermText, null, "composition reconcile: model UNKNOWN");
  // (c) the windowless candidate-bar deletion reconcile:
  const c = makeHarness({ ttyInputReady: () => gate.on });
  c.bind();
  c.setValueRaw("ab");
  c.input();
  c.session.iosImeTermText = "ab"; // the model claims ab is delivered
  c.setValueRaw("a");
  c.fire("input", { inputType: "deleteContentBackward", data: null });
  assert.deepEqual(c.term.inputCalls, [], "delete reconcile: zero term.input");
  assert.equal(c.session.iosImeTermText, null, "delete reconcile: model UNKNOWN, not a half-rewritten lie");
});

test("ios-ime 23 (#150 watermark): gate-rejected onData never advances iosImeTermText or emissions — the model stays UNKNOWN across the blocked window", () => {
  const gate = { on: false };
  const h = makeHarness({ ttyInputReady: () => gate.on });
  h.bind();
  h.keydown(229); // a window opens (the state machine itself is unchanged)
  h.setValueRaw("a");
  h.input();      // the tap moved the textarea; the gate still refuses any send
  h.fireWatermark("x"); // xterm onData carrying data the shared gate refused
  assert.deepEqual(h.session.iosImeEmissions, [], "the watermark records NO gate-rejected data");
  h.session.iosImeCompositionPrefix = "p"; // an anchored composition: without the guard this onData would apply AND reconcile
  h.fireWatermark("q");
  assert.equal(h.session.iosImeTermText, "", "the model is NOT advanced by rejected onData");
  assert.equal(h.session.iosImeCompositionPrefix, "p", "and it never entered the reconcile path");
  h.runFailsafe(); // the window closes as usual — the send attempt is refused
  assert.deepEqual(h.term.inputCalls, [], "zero term.input across the whole blocked window");
  assert.equal(h.session.iosImeTermText, null, "the flush that could not send leaves the model UNKNOWN");
});

test("ios-ime 24 (#150 disconnect/recovery): the shipped dropPendingTTYInput resets blur/helper/IME state in order; old handle-less callbacks crossing READY exit silently; the first post-recovery IME input carries no blocked pending/composition", () => {
  const gate = { on: true };
  const h = makeHarness({ ttyInputReady: () => gate.on });
  const state = { instances: [{ id: "s1", kind: "pty", status: "running" }], activeInst: "s1" };
  const drop = dropPendingTTYInputFactory(state, () => gate.on, gateStatusFn, clearTimeout);
  h.bind();
  h.compositionstart();
  h.setValueRaw("a");
  h.compositionend();                                          // reconcile 0 ms timer queued
  h.keydown(229);                                              // fresh 229 window, baseline "a"
  h.setValueRaw("ab");
  h.input();                                                   // tap moves the textarea
  h.keyup();                                                   // handle-LESS 0 ms defer queued
  assert.ok(h.session.iosImePending, "precondition: window open, defer + reconcile queued");
  // Enter unavailable: the shipped cleanup runs gate-first, then the fake
  // term.blur mirrors xterm (dispatch blur + clear the value), then the
  // helper disabled write, then the resets — all inside ONE drop call.
  gate.on = false;
  drop(h.session);
  assert.equal(h.session.term.textarea.disabled, true, "the blocked helper textarea is disabled");
  assert.deepEqual(h.term.inputCalls, [], "the blur flush ran under the closed gate and sent nothing");
  assert.equal(h.session.iosImePending, null);
  assert.equal(h.session.iosImeComposing, false, "the composition latch/anchor is gone");
  assert.equal(h.session.iosImeCompositionPrefix, null);
  assert.equal(h.session.iosImeCompositionBase, null);
  assert.equal(h.session.iosImeEmissions.length, 0);
  assert.equal(h.session.iosImeTermText, null, "the model is UNKNOWN");
  for (const t of h.bridgeTimers()) assert.ok(t.cleared || t.ran, "every failsafe timer of the blocked window is cancelled");
  // READY arrives. The keyup-defer (NO saved handle) fires now — pending is
  // empty, so it must exit silently, never replaying the blocked "ab".
  gate.on = true;
  h.runAllZero();
  assert.deepEqual(h.term.inputCalls, [], "the deferred keyup flush crossing READY exits silently on the empty window");
  // The FIRST post-recovery IME input is fully fresh: xterm's own blur
  // handler cleared the textarea, the baseline is new, composition state
  // was never inherited.
  h.keydown(229);
  h.setValueRaw("b");
  h.input();
  h.keyup();
  h.runDeferred();
  assert.deepEqual(h.term.inputCalls, ["b"], "post-recovery input carries ONLY the new tap — no blocked pending, no composition residue");
  assert.equal(h.session.iosImeTermText, "b", "the model re-synced and tracks the delivered line");
});
