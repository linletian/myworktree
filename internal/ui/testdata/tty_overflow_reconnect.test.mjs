// Behavioral tests for the issue #114 Phase B client contract in index.html:
// the exponential reconnect backoff (decision 2), the overflow-notice
// consumption path (reset + visible notice + tail reconnect, decision 1/R6),
// the generation+fencing of every async artifact, the app-layer `compress`
// consumption pipeline (decision 5a) and its client-side backlog bound
// (B-1.6; the v7 inflation-ratio guard was retired by the v8
// re-arbitration, PR129-ADJUDICATION P1), plus the R16
// graceful degradation when the server never echoes ready.compress.
//
// Like the sibling suites, every function under test is SLICED out of the
// shipped index.html and evaluated against stubbed browser state - nothing
// here re-implements the logic, so a source edit that breaks the contract
// breaks these tests. Run: node --test testdata/tty_overflow_reconnect.test.mjs
// (also wired into tty_overflow_reconnect_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import zlib from "node:zlib";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(process.env.PRODUCT_HTML || join(staticDir, "index.html"), "utf8");

// Server-like deflate-raw framing (mirrors app.go: ONE persistent deflate
// context, Z_SYNC_FLUSH after every WS frame, the writer NEVER closed).
// Given plaintext chunks (one per WS frame) it returns the per-frame wire
// bytes; feeding those sequentially into a real
// DecompressionStream('deflate-raw') reproduces the production wire exactly,
// which is what the R7 "real DecompressionStream" tests need. Returns the
// frames plus the measured wire/inflated totals so a test can assert the
// actual inflation ratio it constructed.
async function makeServerFrames(chunks, level = 1) {
  const d = zlib.createDeflateRaw({ level });
  const out = [];
  d.on("data", (c) => out.push(c));
  const frames = [];
  let off = 0;
  let inflated = 0;
  for (const ch of chunks) {
    const buf = Buffer.from(ch.buffer ? ch.buffer : ch, ch.byteOffset || 0, ch.byteLength);
    inflated += buf.length;
    d.write(buf);
    await new Promise((r) => d.flush(zlib.constants.Z_SYNC_FLUSH, r));
    const all = Buffer.concat(out);
    frames.push(new Uint8Array(all.subarray(off, all.length)));
    off = all.length;
  }
  const wire = frames.reduce((n, f) => n + f.length, 0);
  d.destroy(); // server never closes the context mid-connection; release it
  return { frames, wire, inflated, ratio: wire > 0 ? inflated / wire : Infinity };
}

// --- source slicing helpers (same shape as terminal_status.test.mjs) ----

function inlineScript(html) {
  const start = html.lastIndexOf("<script>");
  const end = html.indexOf("</script>", start);
  assert.ok(start > 0 && end > start, "could not locate index.html's inline <script> block");
  return html.slice(start + "<script>".length, end);
}

// Quote/comment-aware brace matcher: the sliced functions carry literal "{"
// inside strings and regexes the naive counter cannot balance.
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

// --- backoff factory: the delay math and the 60s anchor, in isolation ---
// ttyReconnectDelayMs and armTTYBackoffReconnect are sliced verbatim;
// Math.random and Date.now are injected so the whole sequence and the
// anchor arithmetic are deterministic (TASK-B B3.4 "injectable clock").
const backoffConstHeaders = [
  "const TTY_RECONNECT_BASE_MS",
  "const TTY_RECONNECT_CAP_MS",
  "const TTY_RECONNECT_CAP_MS_HIDDEN",
  "const TTY_BACKOFF_RESET_ALIVE_MS",
];

const backoffFactory = new Function("deps", `
  const { setTimeout, clearTimeout, connectTTY, Math, Date, document } = deps;
  ${backoffConstHeaders.map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${[
    "function ttyReconnectDelayMs",
    "function armTTYBackoffReconnect",
  ].map(h => sliceBlockQuoted(inlineScript(indexSource), h)).join("\n\n")}
  return {
    ttyReconnectDelayMs,
    armTTYBackoffReconnect,
    TTY_RECONNECT_BASE_MS,
    TTY_RECONNECT_CAP_MS,
    TTY_RECONNECT_CAP_MS_HIDDEN,
    TTY_BACKOFF_RESET_ALIVE_MS,
  };
`);

// A deterministic backoff world: random()=0.5 puts the ±25% jitter factor
// on exactly 1.0, so each step lands on min(base*2^n, cap) exactly; the
// fake Date hands a single mutable `now` to every clock reader.
function backoffHarness({ hidden = false, attempts = 0, closingSyncAt = 0, now = 1_000_000 } = {}) {
  const timers = [];
  const connects = [];
  let nextId = 1;
  let clockNow = now;
  const clock = { now: () => clockNow };
  const api = backoffFactory({
    setTimeout: (fn, ms) => { const t = { id: nextId++, fn, ms }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const at = timers.findIndex(t => t.id === id); if (at >= 0) timers.splice(at, 1); },
    connectTTY: (s) => { connects.push(s); },
    Math: { min: (...a) => Math.min(...a), pow: Math.pow, random: () => 0.5 },
    Date: clock,
    document: { hidden },
  });
  const session = { ttyReconnectAttempts: attempts, ttyClosingSyncAt: closingSyncAt };
  const fireNext = () => {
    assert.ok(session.ttyReconnectTimer != null, "a reconnect must be armed to fire");
    const at = timers.findIndex(t => t.id === session.ttyReconnectTimer);
    const t = timers.splice(at, 1)[0];
    session.ttyReconnectTimer = null;
    t.fn();
  };
  return { api, session, timers, connects, clock, fireNext };
}

test("issue #114 B3: backoff doubles per attempt from base ~1s and honors the visible cap", () => {
  const h = backoffHarness();
  const armed = [];
  for (let i = 0; i < 6; i++) {
    const delay = h.api.armTTYBackoffReconnect(h.session);
    armed.push(delay);
    // fire so the loop models consecutive deaths (the stub connectTTY does
    // not re-arm; the counter is what matters here).
    h.fireNext();
  }
  // random()=0.5 -> jitter factor exactly 1.0.
  assert.deepEqual(armed, [1000, 2000, 4000, 8000, 8000, 8000],
    "1s x2 growth, capped at 8000ms while visible (decision 2)");
  assert.equal(h.session.ttyReconnectAttempts, 6, "attempts increments once per scheduled retry");
  assert.equal(h.connects.length, 6, "every armed timer's callback calls connectTTY");
});

test("issue #114 B3: the hidden-tab cap is 30s and the jitter stays inside ±25%", () => {
  const hidden = backoffHarness({ hidden: true, attempts: 4 });
  // attempts=4 -> 16000 raw; visible cap would clamp at 8000, hidden at 30000.
  assert.equal(hidden.api.ttyReconnectDelayMs(hidden.session), 16000, "16000 < 30000 so no clamp yet");
  const big = backoffHarness({ hidden: true, attempts: 10 });
  assert.equal(big.api.ttyReconnectDelayMs(big.session), 30000, "hidden cap 30000 (decision 2 R10)");

  // The jitter bounds, pinned at the shipped random() endpoints: the
  // product stays inside [0.75, 1.25] * the clamped base.
  const lowFactory = new Function("deps", `
    const { setTimeout, connectTTY, Math, Date, document } = deps;
    ${backoffConstHeaders.map(x => sliceStatement(inlineScript(indexSource), x)).join("\n")}
    ${["function ttyReconnectDelayMs"].map(x => sliceBlockQuoted(inlineScript(indexSource), x)).join("\n")}
    return { ttyReconnectDelayMs };
  `);
  for (const [rnd, want] of [[0, 750], [1, 1250]]) {
    const api = lowFactory({
      setTimeout: () => 0, connectTTY: () => {}, Date: { now: () => 0 }, document: { hidden: false },
      Math: { min: (...a) => Math.min(...a), pow: Math.pow, random: () => rnd },
    });
    assert.equal(api.ttyReconnectDelayMs({ ttyReconnectAttempts: 0 }), want,
      `random=${rnd} must land the first step on exactly ${want}ms`);
  }
});

test("issue #114 B3: the ONLY reset anchor is a closing sync survived >= 60s on the same connection", () => {
  // Under 60s: no reset. The counter keeps growing even though a closing
  // sync landed - that is the v4 MED-1 fix (a notice->tail reconnect that
  // reaches its closing sync in ~1.3s must NOT clear the sequence).
  const h = backoffHarness({ attempts: 3, closingSyncAt: 1_000_000, now: 1_000_000 + 59_999 });
  const delay = h.api.armTTYBackoffReconnect(h.session);
  assert.equal(delay, 8000, "attempts=3 stays put when the connection survived only 59.999s");
  assert.equal(h.session.ttyReconnectAttempts, 4, "and the sequence keeps climbing");

  // At exactly 60s: reset, then the fresh sequence starts from the base.
  const ok = backoffHarness({ attempts: 3, closingSyncAt: 1_000_000, now: 1_000_000 + 60_000 });
  const d2 = ok.api.armTTYBackoffReconnect(ok.session);
  assert.equal(d2, 1000, "survived >= 60s after closing sync resets the sequence to base");
  assert.equal(ok.session.ttyReconnectAttempts, 1, "reset then the increment for THIS retry");

  // No closing sync ever (anchor 0): never reset, no matter the uptime.
  const no = backoffHarness({ attempts: 2, closingSyncAt: 0, now: 99_999_999 });
  assert.equal(no.api.armTTYBackoffReconnect(no.session), 4000, "anchor 0 never resets");
});

// --- WS/consume harness: the shipped connectTTY wired to stub sockets ---
// The big factory slices connectTTY together with EVERYTHING its #114
// paths call - notice handling, the inflate pump and feed, the fence
// bumps, the stream reset and the backoff scheduler - so each assertion
// runs against shipped code, never a stub of the behavior under test.
// The pump is sliced once, then a TEST-ONLY observation hook is spliced
// into the test copy of appendChunk (at its entry, before the current
// chunk's token is pushed): it reports the physical ownedToks.length and
// ownedFront left by the previous append. The shipped index.html carries
// no diagnostic field on session/pipe - the hook exists only in the
// harness-evaluated copy, guarded by __ownedProbe (undefined by default).
function buildConsumeFactory() {
  const script = inlineScript(indexSource);
  const pumpSource = sliceBlockQuoted(script, "async function pumpTTYDecompressor");
  const probeAnchor = "const appendChunk = async (chunk) => {\n                if (!chunk || !chunk.byteLength) return true;";
  assert.ok(pumpSource.includes(probeAnchor),
    "pump appendChunk entry anchor missing - test-only owned probe cannot be spliced");
  const probedPump = pumpSource.replace(probeAnchor,
    probeAnchor + "\n                if (__ownedProbe) __ownedProbe({ length: ownedToks.length, front: ownedFront, suffix: ownedToks.length - ownedFront });");
  const funcHeaders = [
    "function isInstanceLiveStatus",
    "function isInstancePendingStatus",
    "function parseTTYControlMessage",
    "function getTerminalSession",
    "function isTTYHeartbeatStale",
    "function hasLiveTTYConnection",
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
    "function connectTTY",
  ];
  const funcs = funcHeaders.map((h) => h === "async function pumpTTYDecompressor"
    ? probedPump : sliceBlockQuoted(script, h));
  return new Function("deps", `
  const {
    state, updateStatus, token, window, location, WebSocket, terminalSessions,
    resetTTYOutputDecoder, applyTTYSize, sendResize,
    syncTerminalToAppliedSize, focusTerminalIfPossible,
    writeSanitizedTerminalOutput, decodeTTYOutputChunk, startSSE,
    setTimeout, clearTimeout, setInterval, clearInterval, console,
    Math, Date, DecompressionStream, __ownedProbe,
  } = deps;
  ${[
    "const INSTANCE_LIVE_STATUSES",
    "const INSTANCE_PENDING_STATUSES",
    "const TTY_LIVENESS_CHECK_MS",
    "const TTY_LIVENESS_STALE_MS",
    "const TTY_RECONNECT_BASE_MS",
    "const TTY_RECONNECT_CAP_MS",
    "const TTY_RECONNECT_CAP_MS_HIDDEN",
    "const TTY_BACKOFF_RESET_ALIVE_MS",
    "const TTY_CLIENT_BACKLOG_MAX_BYTES",
    "const CURSOR_UNKNOWN",
    "const CURSOR_FOLLOW_LIVE_END",
  ].map(h => sliceStatement(inlineScript(indexSource), h)).join("\n")}
  ${funcs.join("\n\n")}
  return {
    connectTTY,
    disconnectTTY,
    reconnectStaleTTY,
    handleTTYOverflow,
    bumpTTYGeneration,
    resetTTYStreamAndReconnect,
    teardownTTYDecompressor,
    parseTTYControlMessage,
    armTTYBackoffReconnect,
    TTY_CLIENT_BACKLOG_MAX_BYTES,
    TTY_RECONNECT_BASE_MS,
    TTY_RECONNECT_CAP_MS,
    TTY_BACKOFF_RESET_ALIVE_MS,
    CURSOR_UNKNOWN,
    CURSOR_FOLLOW_LIVE_END,
  };
`);
}
const consumeFactory = buildConsumeFactory();

// A controllable stand-in for DecompressionStream('deflate-raw'):
// writer.write(u8) "inflates" by asking the harness how big the output of
// THIS frame is (inflateFn), enqueues it, and wakes a parked reader. The
// real stream flushes per frame server-side, so one frame in -> one chunk
// out is the faithful shape for the guards under test.
function makeFakeDS(registry) {
  const counters = registry.counters || null;
  const trackRead = (p) => {
    if (!counters) return p;
    counters.readStarts++;
    counters.readInFlight++;
    if (counters.readInFlight > counters.maxReadInFlight) counters.maxReadInFlight = counters.readInFlight;
    const fin = () => { counters.readInFlight--; };
    p.then(fin, fin);
    return p;
  };
  const noteCancel = () => { if (counters) counters.readerCancels++; };
  const ds = {
    _out: [],
    _parked: [],
    _parkedWrites: [],
    _aborted: false,
    _writes: [],
    writable: {
      getWriter() {
        return {
          write(u8) {
            if (ds._aborted) return Promise.reject(new Error("aborted"));
            // v8 P2 fault injection: write rejects (errored transform).
            if (registry.writeReject) return Promise.reject(new Error(registry.writeRejectMsg || "inflate write rejected"));
            // v8 P2 write-direction teardown pin: holdWrites parks the write
            // UNRESOLVED (the transform is "in flight") so the test can call
            // teardown (bump generation, THEN abort) mid-await and drive the
            // feed's write-catch on a fenced generation. The frame is NOT
            // processed while parked.
            if (registry.holdWrites) {
              return new Promise((res, rej) => ds._parkedWrites.push({ res, rej }));
            }
            ds._writes.push(u8.length);
            const size = registry.inflate(u8.length);
            // registry.split models a large frame surfacing as MULTIPLE
            // read() chunks (proven: the server flushes per frame into one
            // shared deflate context, so a >internal-chunk frame splits).
            const split = Math.max(1, registry.split || 1);
            const per = Math.ceil(size / split);
            let remaining = size;
            while (remaining > 0) {
              const n = Math.min(per, remaining);
              const chunk = new Uint8Array(n);
              // identity content by default so painted text equals fed text
              if (size === u8.length) chunk.set(u8.subarray(size - remaining, size - remaining + n));
              ds._out.push(chunk);
              remaining -= n;
            }
            // wake parked readers, one queued chunk each
            while (ds._parked.length && ds._out.length) {
              const r = ds._parked.shift();
              r.res({ done: false, value: ds._out.shift() });
            }
            return Promise.resolve();
          },
          abort(e) {
            ds._aborted = true;
            // v8 P2: a real writer.abort errors the transform, so BOTH
            // pending writes and parked reads must settle - writes reject
            // (the feed's write-catch is what the teardown test drives),
            // parked reads reject with the flag or resolve done.
            const pw = ds._parkedWrites.splice(0);
            pw.forEach(p => p.rej(e || new Error("aborted")));
            const waiting = ds._parked.splice(0);
            // v8 P2: with abortRejectsReads the parked reads REJECT, the
            // way a real errored readable errors its pending read - this is
            // how the test drives the pump's read-catch.
            waiting.forEach(r => registry.abortRejectsReads ? r.rej(e || new Error("aborted")) : r.res({ done: true }));
            return Promise.resolve();
          },
        };
      },
    },
    readable: {
      cancel() {
        // NOT counted: the compress CAPS PROBE releases its throwaway stream
        // this way (index.html deflateRawProbe.readable.cancel()). The
        // never-cancel invariant is about the LIVE PIPE's reader - counted in
        // getReader().cancel below.
        ds._aborted = true;
        const waiting = ds._parked.splice(0);
        waiting.forEach(r => r.res({ done: true }));
        return Promise.resolve();
      },
      getReader() {
        return {
          read() {
            if (ds._out.length) return trackRead(Promise.resolve({ done: false, value: ds._out.shift() }));
            if (ds._aborted) return trackRead(Promise.resolve({ done: true }));
            return trackRead(new Promise((res, rej) => ds._parked.push({ res, rej })));
          },
          cancel() {
            noteCancel();
            ds._aborted = true;
            const waiting = ds._parked.splice(0);
            waiting.forEach(r => r.res({ done: true }));
            return Promise.resolve();
          },
        };
      },
    },
  };
  return ds;
}

// Flush the async pump's promise chains: a macrotask boundary runs after
// every pending microtask, and the pump never re-queues one of its own,
// so a few rounds settle any in-flight feed/pump/write chain. (This
// setTimeout is node's real one - the harness stub only sees sliced code.)
async function settle(n = 4) {
  for (let i = 0; i < n; i++) await new Promise((res) => setTimeout(res, 0));
}

// Quiet-point harness: explicitly advance the shipped pump's ACTUAL quiet
// point
// (the production-injected setTimeout(0), a fake timer here) the given
// number of times. This is per-scenario explicit advancement - settle()
// itself never auto-advances any timer.
async function advanceQuiet(h, times = 1, settleRounds = 2) {
  for (let i = 0; i < times; i++) {
    h.fireTimers(0);
    await settle(settleRounds);
  }
}

// Painted bytes once the pump has fully drained: every inflated byte has
// reached the fake terminal AND the last paint callback has returned (the
// backlog leaves the ledger only at that callback). Bounded - a stuck pump
// fails the test that calls this, not the helper. For the shipped pump the
// burst scenario's scheduling point is the injected quiet timer, so this
// drain advances it explicitly each round (there is no fallback timer any
// more: stall quiet, the 64KiB cap and the batch-age ceiling cut batches).
async function drainPainted(h, target, maxRounds = 4000) {
  const paintedLen = () => h.writes.reduce((n, t) => n + new TextEncoder().encode(t).length, 0);
  for (let i = 0; i < maxRounds && paintedLen() < target && h.session.ttySocket !== null; i++) {
    await settle(1);
    h.fireTimers(0); // the pump's quiet macrotask, explicitly
  }
  await settle(4);
  h.fireTimers(0);
  await settle(4);
  return paintedLen();
}

function consumeHarness({
  ttyOffset = -1,
  status = "running",
  compressCapable = true,
  inflate = (n) => n,
  split = 1,
  realDS = false, // use the REAL global DecompressionStream (rework W7/W12)
  writeReject = false, // v8 P2: writer.write rejects (errored transform)
  holdWrites = false, // v8 P2: writer.write parks UNRESOLVED (in flight),
                      // rejected later by abort — drives the write-direction
                      // teardown race (teardown fenced the generation first)
  abortRejectsReads = false, // v8 P2: parked reader.read() rejects on abort
  failPipeConstruct = false, // v8 P2: the PIPE's construction throws (the
                             // caps probe - construction #1 - still succeeds)
  ownedProbe = null, // test-only: called with the pump closure's physical
                     // ownedToks.length / ownedFront at each appendChunk entry
} = {}) {
  const sockets = [];
  const writes = [];
  const timers = [];
  const intervals = [];
  const statusLines = [];
  const consoleErrors = [];
  const consoleLogs = [];
  let nextId = 1;
  let clockNow = 1_000_000;
  const registry = { inflate, split, writeReject, holdWrites, abortRejectsReads, failPipeConstruct };
  const enc = new TextEncoder();

  // A0 probe metrics (issue #154 PLAN section 3.2): single-read discipline
  // counters on the PIPE's reader, plus the biggest single term.write. The
  // caps probe never reads, so these count the live pipe only.
  const counters = { readStarts: 0, readInFlight: 0, maxReadInFlight: 0, readerCancels: 0 };
  registry.counters = counters;
  let maxBatchBytes = 0;
  // Correct T-A0-2 oracle: the ledger state AT the visible reset entry point.
  // After the reset ttyOffset is CURSOR_UNKNOWN, so asserting the post-reset
  // cursor would be the wrong oracle - the snapshot is captured the moment
  // the first "stream reset" status line is emitted.
  let resetEntrySnapshot = null;

  // Each new DecompressionStream construction (the caps probe and the
  // pipe) gets its own fake; the harness tracks the LATEST so tests can
  // assert against the live pipe.
  const dsList = [];
  function FakeDecompressionStream(format) {
    assert.equal(format, "deflate-raw", "only deflate-raw is negotiated");
    // v8 P2: the caps probe is construction #1 and the live pipe is #2;
    // failPipeConstruct throws ONLY on the pipe so the probe still passes
    // and the compress cap is still declared (the realistic window: the
    // platform probed OK at connect but the ready-time construction throws).
    if (registry.failPipeConstruct && dsList.length >= 1) {
      throw new Error("synthetic pipe construction failure");
    }
    const ds = makeFakeDS(registry);
    dsList.push(ds);
    return ds;
  }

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
      if (this.readyState === 3) return;
      this.readyState = 3;
      if (this.onclose) this.onclose();
    }
  }
  FakeWebSocket.OPEN = 1;

  // The fake terminal: writes are recorded IN ORDER. The parse callback is
  // fired ASYNCHRONOUSLY on a real macrotask (production xterm's contract) -
  // this is the harness fix that EXPOSES the F1 cursor race: with a
  // synchronous callback every replay paint lands inside its own dispatch and
  // the closing-sync overshoot is invisible. _hold additionally lets a test
  // freeze the pump mid-write to drive the post-callback fence check.
  const term = {
    cols: 80,
    rows: 24,
    resets: 0,
    _held: [],
    _writeDelay: 0,
    write(text, cb) {
      writes.push(text);
      const bytes = enc.encode(text).length;
      if (bytes > maxBatchBytes) maxBatchBytes = bytes;
      if (term._hold) { term._held.push(cb); return; }
      if (cb) setTimeout(cb, term._writeDelay);
    },
    reset() { term.resets++; },
    clear() {},
    scrollToBottom() {},
    blur() {},
    focus() {},
  };

  const session = {
    id: "inst1",
    term,
    container: { style: {} },
    ttyState: "IDLE",
    ttySocket: null,
    ttyReconnectTimer: null,
    ttyOffset,
    logCursor: ttyOffset,
    lastDataAt: 0,
    ttyLivenessTimer: null,
    ttyOutputDecoder: null,
    ttyReconnectAttempts: 0,
    ttyGeneration: 0,
    ttyClosingSyncAt: 0,
    ttyCompressed: false,
    ttyBacklogBytes: 0,
    ttyDecompressor: null,
  };

  // A0: when realDS is on, wrap the REAL stream's pipe reader with the same
  // single-read/cancel counters (the product's reader goes through here).
  function instrumentReader(reader) {
    return {
      read() {
        counters.readStarts++;
        counters.readInFlight++;
        if (counters.readInFlight > counters.maxReadInFlight) counters.maxReadInFlight = counters.readInFlight;
        const p = reader.read();
        const fin = () => { counters.readInFlight--; };
        p.then(fin, fin);
        return p;
      },
      cancel() { counters.readerCancels++; return reader.cancel(); },
    };
  }
  function InstrumentedRealDS(format) {
    const ds = new globalThis.DecompressionStream(format);
    const realReadable = ds.readable;
    Object.defineProperty(ds, "readable", {
      get() {
        return {
          getReader: () => instrumentReader(realReadable.getReader()),
          cancel: () => realReadable.cancel(),
        };
      },
    });
    return ds;
  }

  const api = consumeFactory({
    state: { instances: [{ id: "inst1", kind: "pty", status }], activeInst: "inst1" },
    updateStatus: (msg) => {
      if (typeof msg === "string" && msg.startsWith("stream reset") && resetEntrySnapshot === null) {
        resetEntrySnapshot = {
          offset: session.ttyOffset,
          backlog: session.ttyBacklogBytes,
          writes: writes.length,
        };
      }
      statusLines.push(msg);
    },
    token: "",
    window: { WebSocket: FakeWebSocket },
    location: { protocol: "http:", host: "ws.test" },
    WebSocket: FakeWebSocket,
    terminalSessions: { inst1: session },
    resetTTYOutputDecoder: (s) => { s.ttyOutputDecoder = null; },
    applyTTYSize: () => {},
    sendResize: () => {},
    syncTerminalToAppliedSize: () => {},
    focusTerminalIfPossible: () => {},
    decodeTTYOutputChunk: (s, bytes) => {
      if (!bytes || !bytes.length) return "";
      if (!s.ttyOutputDecoder) s.ttyOutputDecoder = new TextDecoder();
      return s.ttyOutputDecoder.decode(bytes, { stream: true });
    },
    writeSanitizedTerminalOutput: (s, text) => { writes.push(text); return text.length; },
    startSSE: () => { throw new Error("must not fall back to SSE while a WebSocket is available"); },
    setTimeout: (fn, ms) => { const t = { id: nextId++, fn, ms }; timers.push(t); return t.id; },
    clearTimeout: (id) => { const at = timers.findIndex(t => t.id === id); if (at >= 0) timers.splice(at, 1); },
    setInterval: (fn, ms) => { const t = { id: nextId++, fn, ms }; intervals.push(t); return t.id; },
    clearInterval: (id) => { const at = intervals.findIndex(t => t.id === id); if (at >= 0) intervals.splice(at, 1); },
    console: {
      warn: () => {},
      error: (...a) => { consoleErrors.push(a.join(" ")); },
      log: (...a) => { consoleLogs.push(a.join(" ")); },
    },
    Math: { min: (...a) => Math.min(...a), pow: Math.pow, random: () => 0.5 },
    Date: { now: () => clockNow },
    DecompressionStream: realDS
      ? InstrumentedRealDS
      : (compressCapable ? FakeDecompressionStream : undefined),
    __ownedProbe: ownedProbe,
  });

  const fireTimers = (ms) => {
    for (const t of timers.filter(t => t.ms === ms)) {
      const at = timers.indexOf(t);
      if (at >= 0) timers.splice(at, 1);
      t.fn();
    }
  };

  const connect = () => api.connectTTY(session);
  const toReady = ({ compress = false } = {}) => {
    const ws = sockets[sockets.length - 1];
    ws.readyState = 1;
    ws.onopen();
    ws.onmessage({ data: compress ? '{"type":"ready","compress":true}' : '{"type":"ready"}' });
    return ws;
  };
  const startSync = (offset = 100) => {
    const ws = sockets[sockets.length - 1];
    ws.onmessage({ data: `{"type":"sync","offset":${offset},"start":true}` });
  };
  const closingSync = (offset) => {
    const ws = sockets[sockets.length - 1];
    ws.onmessage({ data: `{"type":"sync","offset":${offset}}` });
  };
  const advance = (ms) => { clockNow += ms; };

  return {
    api, session, sockets, writes, timers, intervals, statusLines,
    consoleErrors, consoleLogs, term, dsList, enc, advance, clockRef: () => clockNow,
    counters, getMaxBatchBytes: () => maxBatchBytes,
    registry, getResetEntry: () => resetEntrySnapshot,
    fireTimers, connect, toReady, startSync, closingSync,
    firstSocket: () => sockets[0],
  };
}

// --- B1: caps declaration + the R16 plaintext degradation -----------------

test("issue #114 B1: caps declare overflow-notice always and compress only when deflate-raw inflates", () => {
  const yes = consumeHarness();
  yes.connect();
  assert.ok(yes.sockets[0].url.includes("caps=ping,sync,overflow-notice,preamble,compress"),
    `full caps string expected, got ${yes.sockets[0].url}`);

  const no = consumeHarness({ compressCapable: false });
  no.connect();
  assert.ok(no.sockets[0].url.includes("caps=ping,sync,overflow-notice,preamble"),
    `overflow-notice and preamble must survive the probe failure, got ${no.sockets[0].url}`);
  assert.ok(!no.sockets[0].url.includes("compress"),
    "no deflate-raw -> no compress cap (pin 2 graceful degradation)");

  // v8 review A N1 (the adversarial half of the degradation): a server that
  // echoes compress=true to a client that did NOT declare the cap (or whose
  // platform lost the constructor since the probe) must hit the SAME visible
  // reset shape as every other "cannot inflate" branch - never a silent one,
  // never plaintext consumption of deflate bytes.
  no.toReady({ compress: true });
  assert.ok(no.consoleErrors.some((e) => e.includes("DecompressionStream is unavailable")),
    "the unavailable echo is logged");
  assert.ok(no.statusLines.includes("stream reset: stream error, data dropped"),
    "the unavailable branch shows the VISIBLE status line, isomorphic to the construction catch (review A N1)");
  // v8 review A P2-1: the reset line must be the LAST word - the ready
  // handler returns on the failure, so the tail never overwrites it with
  // "websocket live" and never arms the liveness watchdog on the abandoned
  // socket. (Mutant: drop the `!ok -> return` at the ready gate and the
  // tail repaints "websocket live" + arms a tick, reddening both asserts.)
  assert.equal(no.statusLines[no.statusLines.length - 1], "stream reset: stream error, data dropped",
    "the reset line is the LAST status line - the tail did not overwrite it with 'websocket live' (P2-1)");
  assert.ok(!no.statusLines.includes("websocket live"),
    "'websocket live' never appears after a failed pipe arm (P2-1)");
  assert.equal(no.session.ttyLivenessTimer, null, "no liveness watchdog armed on the abandoned socket (P2-1)");
  assert.equal(no.intervals.length, 0, "no setInterval was armed by the ready tail on the dead socket (P2-1)");
  assert.equal(no.session.ttyCompressed, false, "no compressed state survives");
  assert.equal(no.session.ttyDecompressor, null, "no pipe is built without the platform");
  assert.equal(no.session.ttySocket, null, "the socket was abandoned");
  assert.ok(no.term.resets >= 1, "reset + tail reconnect");
  assert.notEqual(no.session.ttyReconnectTimer, null, "the reconnect rides the backoff");

  // replay-window/slow-link stay undeclared by arbitration (TASK-B B1.2).
  assert.ok(!yes.sockets[0].url.includes("replay-window"), "replay-window NOT declared (arbitration)");
  assert.ok(!yes.sockets[0].url.includes("slow-link"), "slow-link NOT declared (arbitration)");
});

test("issue #114 B1.4/R16: ready WITHOUT compress keeps the plaintext path byte-for-byte", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: false }); // the legacy ready frame
  assert.equal(h.session.ttyCompressed, false, "no compress echo -> plaintext state");
  assert.equal(h.session.ttyDecompressor, null, "no inflate pipe is built");

  h.startSync(100);
  ws.onmessage({ data: h.enc.encode("hello").buffer });
  await settle();
  assert.deepEqual(h.writes, ["hello"], "plaintext frames paint verbatim");
  assert.equal(h.session.ttyOffset, 105, "plaintext cursor advances by WIRE bytes");
  assert.equal(h.dsList.length, 1, "only the caps probe ever constructed a stream");
});

test("issue #114 B1: ready.compress===true wires the persistent inflate pipe and the cursor speaks inflated bytes", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  assert.equal(h.session.ttyCompressed, true, "the echo is the switch (B1.4)");
  assert.notEqual(h.session.ttyDecompressor, null, "the per-connection pipe is live");
  assert.equal(h.dsList.length, 2, "one caps probe + one live pipe");

  // Closing sync marks the replay end and stamps ttyClosingSyncAt; frames
  // fed AFTER it are LIVE (head.live) and may advance the cursor (W1/c:
  // cursor additions live causally after the closing-sync assignment).
  h.startSync(100);
  h.closingSync(100);
  // A 5-byte wire frame whose inflated output is the SAME 5 bytes here
  // (identity inflate); a second harness inflates 3x the wire bytes, and
  // the cursor must follow the INFLATED count, not the wire count.
  ws.onmessage({ data: h.enc.encode("hello").buffer });
  await settle();
  // A0 probe: explicitly advance this scenario's quiet point (the injected
  // setTimeout(0)); the flush must come from the quiet probe, not a 4ms wait.
  h.fireTimers(0);
  await settle();
  assert.deepEqual(h.writes, ["hello"]);
  assert.equal(h.session.ttyOffset, 105, "cursor advanced by inflated bytes after the closing sync");
  assert.equal(h.counters.maxReadInFlight, 1, "never more than ONE read in flight");
  assert.equal(h.counters.readerCancels, 0, "the probe never cancels the reader");

  const h2 = consumeHarness({ inflate: () => 3 });
  h2.connect();
  const ws2 = h2.toReady({ compress: true });
  h2.startSync(200);
  h2.closingSync(200);
  ws2.onmessage({ data: h2.enc.encode("X").buffer }); // 1 wire byte -> 3 inflated
  await settle();
  h2.fireTimers(0);
  await settle();
  assert.equal(h2.session.ttyOffset, 203, "cursor follows the inflated length, never the wire length (5a)");
});

// --- B2: overflow notice -> fence + reset + visible notice + tail --------

test("issue #114 B2: an overflow notice fences, resets, shows the status line and tail-reconnects", () => {
  const h = consumeHarness({ ttyOffset: 4242 });
  h.connect();
  const ws = h.toReady();
  h.startSync(4242);
  ws.onmessage({ data: '{"type":"overflow","droppedBytes":9000,"droppedChunks":9}' });

  assert.ok(h.consoleLogs.some(l => l.includes("droppedBytes=9000") && l.includes("droppedChunks=9")),
    "the notice lands in the console with both counters");
  // ONE visible status line (MED-3). Wording is English because the shipped
  // TestUICopyIsEnglishOnly (#73) forbids CJK in served copy - it carries
  // the SAME meaning as the Chinese text quoted in TASK-B B2 (report query).
  assert.ok(h.statusLines.includes("stream reset: slow link, data dropped"),
    "ONE visible status line (MED-3), shipped wording");
  assert.ok(h.term.resets >= 1, "the screen is reset");
  assert.equal(h.session.ttyOffset, h.api.CURSOR_UNKNOWN, "cursor unknown -> the reconnect sends NO since");
  assert.equal(h.session.ttySocket, null, "the socket was abandoned");
  assert.equal(ws.readyState, 3, "the socket is closed");

  // tail reconnect on the FIRST backoff step, counted into the sequence.
  assert.notEqual(h.session.ttyReconnectTimer, null, "the tail reconnect is scheduled");
  assert.equal(h.timers.filter(t => t.ms === h.api.TTY_RECONNECT_BASE_MS).length, 1,
    "first notice-triggered retry rides the base step (attempts 0)");
  h.fireTimers(h.api.TTY_RECONNECT_BASE_MS);
  assert.equal(h.sockets.length, 2, "the tail reconnect opened exactly one socket");
  assert.ok(!h.sockets[1].url.includes("&since="),
    "a notice reconnect carries NO since -> the server replays its tail");
  assert.equal(h.session.ttyReconnectAttempts, 1, "notice reconnects COUNT into the backoff");
});

test("issue #114 B2: the notice handler parses only via the whitelist - a bogus type still paints", () => {
  const h = consumeHarness();
  assert.notEqual(h.api.parseTTYControlMessage('{"type":"overflow","droppedBytes":1,"droppedChunks":1}'), null,
    "overflow is whitelisted");
  assert.equal(h.api.parseTTYControlMessage('{"type":"overflowed"}'), null,
    "whitelisting overflow must not widen to anything else");
});

// --- B2: generation fencing --------------------------------------------------

test("issue #114 B2 fencing: output of a fenced generation never paints or moves the cursor", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100); // frame below is LIVE: without the fence it would advance the cursor

  // Freeze the pump mid-write: the inflated chunk reached xterm, the parse
  // callback has NOT fired. Now an out-of-band fence bump (what a notice or
  // a backlog reset does synchronously) must stop the write's continuation
  // from claiming the bytes.
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("late").buffer });
  await settle();
  h.fireTimers(0); // quiet point -> the single-record batch flushes into xterm
  await settle();
  assert.deepEqual(h.writes, ["late"], "the paint itself happened before the fence");
  assert.equal(h.session.ttyOffset, 100, "the cursor only moves AFTER the awaited write callback");

  h.api.bumpTTYGeneration(h.session);
  const held = h.term._held.splice(0);
  assert.equal(held.length, 1, "the write callback is parked");
  held.forEach(cb => cb());
  await settle();
  assert.equal(h.session.ttyOffset, 100,
    "a callback that lands after the fence must NOT advance the cursor");
});

test("issue #114 B2 fencing: a binary frame dispatched after the fence never enters the pipe", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  ws.onmessage({ data: h.enc.encode("first").buffer });
  await settle();
  h.fireTimers(0); // quiet point for the isolated first frame
  await settle();
  assert.equal(h.writes.length, 1);

  h.api.bumpTTYGeneration(h.session); // fence without replacing the socket
  ws.onmessage({ data: h.enc.encode("fenced").buffer });
  await settle();
  assert.deepEqual(h.writes, ["first"], "the fenced frame is dropped, not painted");
  assert.equal(h.session.ttyOffset, 105, "and it never touched the cursor");
});

// --- B1.6: the client-side backlog bound ------------------------------------
// The v7 sliding-window inflation-ratio guard (B1.5/W7) was RETIRED by the
// v8 re-arbitration (PR129-ADJUDICATION P1): legit BestSpeed output measures
// 118-209x at 64KB frames, no fixed ratio threshold separates legit from
// degenerate, and the windowed denominator collapses to <=0 when one frame
// inflates past the window. The backlog bound below is the surviving memory
// guard; corrupt streams surface as inflate read/write errors (the P2
// failure paths, pinned in their own section).

test("issue #114 B1.6: a backlog past 2MB abandons the connection and tail-reconnects", async () => {
  // A single inflated chunk past the backlog bound (2MB) but with essentially
  // no wire, so the trip is unambiguously the pump-side backlog accounting.
  const h = consumeHarness({ inflate: () => h.api.TTY_CLIENT_BACKLOG_MAX_BYTES + 1 });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  ws.onmessage({ data: h.enc.encode("x").buffer });
  await settle();

  assert.ok(h.consoleErrors.some(e => e.includes("client backlog exceeded") && e.includes("(pump)")),
    "the backlog guard logs WHY and WHERE it fired - the PUMP site for a pump-driven trip (review B N-3)");
  assert.ok(!h.consoleErrors.some(e => e.includes("(feed)")),
    "the feed-side reason never appears on a pump-driven trip - the two sites are distinguishable in the log (N-3)");
  assert.ok(h.statusLines.includes("stream reset: backlog exceeded, data dropped"),
    "the backlog guard shows the VISIBLE status line, not just console (rework W16/N5)");
  assert.ok(h.term.resets >= 1);
  assert.equal(h.session.ttySocket, null);
  assert.equal(h.session.ttyOffset, h.api.CURSOR_UNKNOWN);
  assert.notEqual(h.session.ttyReconnectTimer, null);
});

test("issue #114 B1.6/W16: a feed-side backlog past 2MB shows the VISIBLE status line", async () => {
  // The FEED-side trip (distinct from the pump-side one above): identity
  // inflate so the wire bytes ARE the backlog; a single >2MB wire frame
  // crosses TTY_CLIENT_BACKLOG_MAX_BYTES at the feed site before the pump
  // drains any of it. rework W16/N5 - both backlog trip points must show the
  // visible status line, isomorphic to the overflow-notice path.
  const h = consumeHarness({ inflate: (n) => n });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  const big = new Uint8Array(h.api.TTY_CLIENT_BACKLOG_MAX_BYTES + 1);
  ws.onmessage({ data: big.buffer });
  await settle();
  assert.ok(h.consoleErrors.some(e => e.includes("client backlog exceeded") && e.includes("(feed)")),
    "the feed-side backlog guard logged WHY and WHERE it fired - the FEED site (review B N-3)");
  assert.ok(!h.consoleErrors.some(e => e.includes("(pump)")),
    "the pump-side reason never appears on a feed-driven trip - the two sites are distinguishable in the log (N-3)");
  assert.ok(h.statusLines.includes("stream reset: backlog exceeded, data dropped"),
    "the feed-side backlog guard shows the VISIBLE status line (rework W16/N5)");
  assert.equal(h.session.ttySocket, null);
});

test("issue #114 B1.6: a healthy compressed stream drains the backlog to zero (no false trip)", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0); // replay done; the 50 frames below are LIVE and advance the cursor
  for (let i = 0; i < 50; i++) {
    ws.onmessage({ data: h.enc.encode("chunk-" + i).buffer });
    await settle();
    // A0: this frame's OWN quiet checkpoint (explicit, no auto-advance) must
    // already have flushed it - isolated frames never wait on a fixed timer.
    h.fireTimers(0);
    await settle();
    assert.equal(h.writes.length, i + 1, "isolated frame " + i + " painted at its quiet checkpoint");
    assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained to zero at checkpoint " + i);
  }
  assert.equal(h.session.ttyBacklogBytes, 0, "wire bytes leave the ledger at the transform, inflated bytes at delivery");
  assert.equal(h.writes.length, 50, "all 50 frames painted");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight across the 50 quiet flushes");
  assert.equal(h.session.ttySocket, ws, "the healthy connection was never abandoned");
  assert.equal(h.session.ttyOffset, h.writes.reduce((n, t) => n + new TextEncoder().encode(t).length, 0),
    "the cursor equals the sum of inflated bytes painted");
  assert.equal(h.session.ttyDecompressor.frameLedger.length, 1,
    "every frame but the LAST drained off the head as the next was fed; the " +
    "trailing token stays until a later frame arrives (or the socket dies) - " +
    "the head only advances when a LATER token exists (W8 cursor attribution)");
});

// --- v8 P2: compressed-pipe failure paths - never silent, never plaintext --

test("issue #114 v8 P2: pipe construction failure resets visibly and NEVER falls back to plaintext", async () => {
  // The caps probe (construction #1) passed so the compress cap was declared
  // and the server echoes compress=true - then the PIPE's construction
  // throws. The old branch only console.error'd and returned false, and the
  // ready call site dropped the value: the client stayed on the plaintext
  // path and painted deflate garbage. v8 P2: isomorphic reset.
  const h = consumeHarness({ failPipeConstruct: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  await settle();
  assert.ok(h.consoleErrors.some(e => e.includes("construction failed")),
    "the construction failure is logged");
  assert.ok(h.statusLines.includes("stream reset: stream error, data dropped"),
    "the failure shows the VISIBLE status line, isomorphic to the no-DecompressionStream branch");
  // v8 review A P2-1: same fail-fast contract as the unavailable branch -
  // the reset line is the LAST status line (no "websocket live" repaint on
  // the abandoned socket) and no liveness watchdog is armed there.
  assert.equal(h.statusLines[h.statusLines.length - 1], "stream reset: stream error, data dropped",
    "the reset line is the LAST status line - the ready tail did not run on the dead socket (P2-1)");
  assert.ok(!h.statusLines.includes("websocket live"),
    "'websocket live' never appears after a failed pipe arm (P2-1)");
  assert.equal(h.session.ttyLivenessTimer, null, "no liveness watchdog armed on the abandoned socket (P2-1)");
  assert.equal(h.intervals.length, 0, "no setInterval was armed by the ready tail on the dead socket (P2-1)");
  assert.equal(h.session.ttyCompressed, false, "no compressed state survives");
  assert.equal(h.session.ttyDecompressor, null, "no half-built pipe is left behind");
  assert.equal(h.session.ttySocket, null, "the socket was abandoned");
  assert.ok(h.term.resets >= 1, "the screen was reset");
  assert.notEqual(h.session.ttyReconnectTimer, null, "and a tail reconnect is armed");
  // The abandoned socket carries NO message handler at all (stronger than a
  // guarding one): nothing can even attempt plaintext consumption on it.
  assert.notEqual(typeof ws.onmessage, "function",
    "the abandoned socket has no message handler - plaintext consumption is unreachable");
  assert.equal(h.writes.length, 0,
    "nothing painted - no plaintext consumption of compressed bytes");
});

test("issue #114 v8 P2: an inflate read rejection on the CURRENT generation resets visibly", async () => {
  const h = consumeHarness({ abortRejectsReads: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  // Paint one healthy frame, then ERROR the live stream under the still
  // current socket+generation (a corrupt deflate surfacing through read()).
  ws.onmessage({ data: h.enc.encode("ok").buffer });
  await settle();
  h.fireTimers(0); // quiet point: the healthy prefix flushes BEFORE any error
  await settle();
  assert.deepEqual(h.writes, ["ok"], "the healthy frame painted first");
  assert.equal(h.session.ttyOffset, 2, "the healthy prefix was fully accounted (backlog/cursor) before the fence");
  assert.equal(h.session.ttyBacklogBytes, 0, "the healthy prefix drained its backlog before the error");
  h.session.ttyDecompressor.writer.abort(new Error("inflate corrupt"));
  await settle();
  assert.ok(h.consoleErrors.some(e => e.includes("inflate stream error (read)")),
    "the read failure logs its reason");
  assert.ok(h.statusLines.includes("stream reset: stream error, data dropped"),
    "the read failure shows the VISIBLE status line - never a silent freeze with a live socket");
  assert.equal(h.session.ttySocket, null, "the connection was abandoned");
  assert.ok(h.term.resets >= 1, "reset + tail reconnect");
  assert.notEqual(h.session.ttyReconnectTimer, null, "the reconnect rides the backoff");
});

test("issue #114 v8 P2: a writer.write rejection on the CURRENT generation resets visibly", async () => {
  const h = consumeHarness({ writeReject: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  ws.onmessage({ data: h.enc.encode("boom").buffer });
  await settle();
  assert.deepEqual(h.writes, [], "the rejected frame never painted");
  assert.ok(h.consoleErrors.some(e => e.includes("inflate stream error (write)")),
    "the write failure logs its reason");
  assert.ok(h.statusLines.includes("stream reset: stream error, data dropped"),
    "the write failure shows the VISIBLE status line");
  assert.equal(h.session.ttySocket, null, "the connection was abandoned");
  assert.equal(h.session.ttyBacklogBytes, 0,
    "the reset path zeroes the backlog ledger - the bare-return site deliberately does not subtract");
  assert.notEqual(h.session.ttyReconnectTimer, null, "the reconnect rides the backoff");
});

test("issue #114 v8 P2: a read rejection of a FENCED generation stays silent - no reset, no unhandled rejection", async () => {
  const h = consumeHarness({ abortRejectsReads: true });
  const uncaught = [];
  const unhandled = [];
  const onExc = (e) => uncaught.push(e);
  const onRej = (e) => unhandled.push(e);
  process.on("uncaughtException", onExc);
  process.on("unhandledRejection", onRej);
  try {
    h.connect();
    h.toReady({ compress: true });
    h.startSync(0);
    // The shipped teardown order: fence FIRST, abort SECOND. The parked
    // read rejects, but the pump sees the generation has moved - an
    // expected teardown abort - and must return WITHOUT resetting again.
    h.api.teardownTTYDecompressor(h.session);
    await settle(8);
  } finally {
    process.off("uncaughtException", onExc);
    process.off("unhandledRejection", onRej);
  }
  assert.ok(!h.statusLines.some(s => s.includes("stream reset")),
    "the fenced rejection shows NO status line (teardown abort is expected)");
  assert.ok(!h.consoleErrors.some(e => e.includes("inflate stream error")),
    "the fenced rejection logs no stream error");
  assert.deepEqual(uncaught, [], "no uncaught exception");
  assert.deepEqual(unhandled, [], "the rejected read is handled by the pump, never unhandled");
});

test("issue #114 v8 P2: a write rejection DURING teardown (fenced generation) stays silent - no reset, no unhandled rejection", async () => {
  // Write-direction twin of the fenced-read pin above. holdWrites parks the
  // feed's `await pipe.writer.write(u8)` UNRESOLVED (transform in flight).
  // While it is parked, teardown runs the shipped order - bump generation
  // FIRST, abort the writer SECOND - so the abort rejects the parked write
  // AFTER the fence has moved. The feed's write-catch sees the fenced
  // generation and must return WITHOUT a status line or a second reset.
  const h = consumeHarness({ holdWrites: true });
  const uncaught = [];
  const unhandled = [];
  const onExc = (e) => uncaught.push(e);
  const onRej = (e) => unhandled.push(e);
  process.on("uncaughtException", onExc);
  process.on("unhandledRejection", onRej);
  try {
    h.connect();
    const ws = h.toReady({ compress: true });
    h.startSync(0);
    h.closingSync(0);
    const resetsBefore = h.term.resets;
    // Dispatch a binary frame: feed reaches `await pipe.writer.write(u8)`
    // and parks there (the write is held unresolved).
    ws.onmessage({ data: h.enc.encode("in-flight").buffer });
    await settle(2);
    // No live frame painted yet - the write never resolved.
    assert.deepEqual(h.writes, [], "the held write painted nothing while parked");
    // Tear down WHILE the write is parked: bump generation, then abort.
    h.api.teardownTTYDecompressor(h.session);
    await settle(8);
    assert.ok(!h.statusLines.some((s) => s.includes("stream reset")),
      "the fenced write rejection showed NO status line (teardown abort is expected)");
    assert.ok(!h.consoleErrors.some((e) => e.includes("inflate stream error")),
      "the fenced write rejection logged no stream error");
    assert.equal(h.term.resets, resetsBefore,
      "teardown's own reset is the only one - the fenced write-catch did not reset again");
  } finally {
    process.off("uncaughtException", onExc);
    process.off("unhandledRejection", onRej);
  }
  assert.deepEqual(uncaught, [], "no uncaught exception");
  assert.deepEqual(unhandled, [], "the rejected write is handled by the feed, never unhandled");
});

// --- B3 through the real connectTTY: the anchor across connections -------

test("issue #114 B3: the 60s anchor is per-connection - mid-replay deaths never reset, a 60s survivor does", () => {
  const h = consumeHarness();
  h.connect();
  let ws = h.toReady();
  assert.equal(h.session.ttyClosingSyncAt, 0, "no closing sync yet -> no anchor");

  // Death #1: MID-REPLAY, before any closing sync. With a flapping history
  // (attempts=1) the sequence must keep growing - nothing can reset it.
  h.session.ttyReconnectAttempts = 1;
  ws.close(); // onclose arms the retry through the backoff
  assert.equal(h.session.ttyReconnectAttempts, 2, "mid-replay death never resets");
  assert.equal(h.timers[h.timers.length - 1].ms, 2000, "attempts was 1 -> the 2s step");

  h.fireTimers(2000);
  ws = h.toReady();
  assert.equal(h.session.ttyClosingSyncAt, 0, "the fresh connect cleared any anchor");

  // Death #2: closing sync lands, the connection dies at 30s - UNDER the
  // anchor, so the sequence keeps growing (the notice-loop shape the v4
  // MED-1 fix exists to stop from self-erasing).
  h.closingSync(500);
  assert.ok(h.session.ttyClosingSyncAt > 0, "closing sync stamps the anchor");
  h.advance(30_000);
  ws.close();
  assert.equal(h.session.ttyReconnectAttempts, 3, "30s survivor -> no reset");
  assert.equal(h.timers[h.timers.length - 1].ms, 4000, "the sequence kept climbing");

  // Death #3: closing sync lands, the connection survives >= 60s, THEN
  // dies - the anchor fires and the sequence restarts from the base.
  h.fireTimers(4000);
  ws = h.toReady();
  h.closingSync(700);
  h.advance(60_000);
  ws.close();
  assert.equal(h.session.ttyReconnectAttempts, 1, "reset to 0 by the anchor, then the increment for this retry");
  assert.equal(h.timers[h.timers.length - 1].ms, 1000, "back to the base step after a 60s survivor");
});

// --- legacy path sanity (the zero-change rule) ----------------------------

test("issue #114 legacy: plaintext consumption is untouched and only the reconnect cadence changed", async () => {
  const h = consumeHarness({ ttyOffset: 10 });
  h.connect();
  const ws = h.toReady();
  assert.ok(h.sockets[0].url.includes("&since=10"), "plaintext resume still sends the cursor");
  h.startSync(10);
  ws.onmessage({ data: h.enc.encode("plain").buffer });
  await settle();
  assert.deepEqual(h.writes, ["plain"], "plaintext paints through the legacy writer");
  assert.equal(h.session.ttyOffset, 15, "plaintext cursor advances by wire bytes");
  assert.equal(h.session.ttyCompressed, false);
  ws.close();
  assert.equal(h.timers[h.timers.length - 1].ms, 1000, "the only behavioral change: backoff base 1000");
});

// --- rework W1/W2/W6: the frame-ledger attribution + single-arm ----------

test("issue #114 W1: a replay burst + closing sync in one dispatch leaves the cursor exactly on sync.offset", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  // Replay begins; NO closing sync yet, so every frame fed now is captured
  // replay (head.live=false) at feed time.
  h.startSync(0);
  const SYNC_OFFSET = 9000;
  // Feed a burst of replay binary frames AND the closing sync in the SAME
  // synchronous dispatch batch. term.write callbacks are DELAYED (real xterm
  // contract, the harness fix that EXPOSES F1), so every replay paint lands
  // AFTER the closing sync already pinned the cursor. The old pump read the
  // session latch there and added the replay bytes on top - overshooting the
  // absolute head by the whole replay volume, so the next `since` landed
  // beyond head and lost data. The frame ledger must NOT move the cursor for
  // those replay bytes.
  ws.onmessage({ data: h.enc.encode("replay-aaaa").buffer });
  ws.onmessage({ data: h.enc.encode("replay-bbbb").buffer });
  ws.onmessage({ data: h.enc.encode("replay-cccc").buffer });
  ws.onmessage({ data: `{"type":"sync","offset":${SYNC_OFFSET}}` }); // closing sync, same batch
  await settle(16);
  // A0 probe: three explicit quiet-point advances carry the three replay
  // chunks through the probe (each park is this scenario's ACTUAL scheduling
  // point); the final quiet park flushes the coalesced batch.
  await advanceQuiet(h, 3);
  await settle(8);
  assert.equal(h.writes.join(""), "replay-aaaareplay-bbbbreplay-cccc",
    "all replay bytes still painted, in order, content verbatim under batching");
  assert.ok(h.writes.length >= 1 && h.writes.length <= 4,
    "flush count stays bounded (" + h.writes.length + " writes) - coalesced, never per-chunk chopping");
  assert.equal(h.session.ttyOffset, SYNC_OFFSET,
    "cursor is EXACTLY sync.offset - replay bytes painted after the sync never overshoot (F1)");
  // RESIDUAL (why this exact shape is not asserted here): the bounded
  // misattribution (a lagged head popping while the head frame's tail is
  // still queued, attributing <= one frame tail to the next LIVE head) needs
  // a REAL browser that splits one frame across several read() chunks AND
  // lags the paint behind the next frame's feed. The fake DS wakes a parked
  // reader deterministically IN STREAM ORDER (one queue entry per flush), so
  // in-harness a frame's bytes never straddle a head pop - the residual is
  // structurally unobservable here. Its bound is the server beyond-head tail
  // fallback (app.go:3577 `cursor > head` -> tail replay), pinned by the
  // server-side suite, so the residual cannot lose data regardless.
});

// --- rework W8/W10 + v8 P1: real DecompressionStream timing --------------
// These exercise the REAL global DecompressionStream('deflate-raw') driven
// by REAL deflate-raw wire produced server-style (one persistent context,
// Z_SYNC_FLUSH per frame) - closing R7's "no real-stream coverage" gap and
// pinning the paint-time cursor resume (W8) and the teardown-under-load
// rejection hygiene (W10). The v8 re-arbitration (PR129-ADJUDICATION P1)
// RETIRED the sliding-window ratio guard the old W7/W15 tests pinned: no
// fixed ratio separates legit from degenerate (legit BestSpeed output runs
// 118-209x at 64KB frames) and the windowed denominator collapses to <=0
// when one frame inflates past the window. What these tests pin NOW is the
// flip side of that ruling: a LEGIT high-inflation stream - the exact shape
// the retired guard false-killed - must paint every byte and survive.

test("issue #114 v8: a legit yes-style high-inflation stream (>32:1) paints every byte and survives (real DS)", async () => {
  const h = consumeHarness({ realDS: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  // A `yes`-style stream at the shipped BestSpeed basis (level=1): 64KB of
  // "y\n" per frame collapses ~200:1 - past the retired 32 limit, exactly
  // the shape PR129-ADJUDICATION measured at 209.4x and ruled CORRECT to
  // paint. The surviving guards (2MB backlog, inflate error paths) must let
  // it through untouched.
  const enc = new TextEncoder();
  const chunks = [];
  for (let i = 0; i < 64; i++) chunks.push(enc.encode("y\n".repeat(32 * 1024))); // 4MB output
  const { frames, ratio, inflated } = await makeServerFrames(chunks);
  assert.ok(inflated >= 4 * 1024 * 1024, "content produces >=4MB of output (got " + inflated + ")");
  assert.ok(ratio > 32,
    "legit yes-style content DOES inflate past the retired 32 limit (measured " + ratio.toFixed(0) + ":1)");
  for (const f of frames) {
    if (h.session.ttySocket === null) break;
    ws.onmessage({ data: f.buffer });
    await settle();
  }
  assert.equal(h.session.ttySocket, ws, "the healthy high-inflation connection was never abandoned");
  assert.ok(!h.statusLines.some(s => s.includes("stream reset")),
    "no reset status line on a legit stream");
  assert.ok(!h.consoleErrors.some(e => e.includes("resetting stream")),
    "no stream reset was logged for legit repetitive output");
  // Drain the pump fully (the real stream surfaces each 64KB frame as
  // several read chunks; settle rounds only advance one chunk each).
  const painted = await drainPainted(h, inflated);
  assert.equal(painted, inflated, "every inflated byte reached the terminal");
  assert.equal(h.session.ttyBacklogBytes, 0, "the backlog drained to zero");
  assert.ok(h.writes.length <= 300, "high-inflation 4MB burst: writes <= 300 (got " + h.writes.length + ")");
  assert.ok(h.getMaxBatchBytes() <= 65536, "no batch exceeds the 64KiB cap (max " + h.getMaxBatchBytes() + ")");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight through the whole burst");
  assert.equal(h.counters.readerCancels, 0, "reader never cancelled");
  console.log("[A0-METRICS realDS-yes4MB] writes=" + h.writes.length +
    " maxBatchBytes=" + h.getMaxBatchBytes() + " painted=" + painted +
    " inflated=" + inflated + " residual=" + (inflated - painted) +
    " backlog=" + h.session.ttyBacklogBytes + " cursor=" + h.session.ttyOffset +
    " maxInflightReads=" + h.counters.maxReadInFlight + " readerCancels=" + h.counters.readerCancels);
});

test("issue #114 v8: a multi-frame burst of mixed compressibility over >=4MB paints every byte and survives (real DS)", async () => {
  const h = consumeHarness({ realDS: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  // ~72 x ~60.7KB of repetitive-log-template frames with a 640-byte
  // pseudo-random tail (one persistent deflate context, delivered one
  // message at a time) -> >=4MB inflated. Drain-lag regression shape kept
  // from the old W13/N1+N2 pin: the pump lags the feed during a burst of
  // this size, and the connection must still survive with the painted total
  // complete and the backlog drained. Digits, semicolons and response-like
  // terminators are deliberate: issue #163 requires every plain-text byte to
  // survive sanitizeTerminalOutput, so this test accounts every byte exactly.
  let s = 99 >>> 0;
  const ALPHA = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789;:?$ ";
  const rand = (n) => {
    let out = "";
    for (let j = 0; j < n; j++) { s = (s * 1103515245 + 12345) & 0x7fffffff; out += ALPHA[s % ALPHA.length]; }
    return out;
  };
  const enc = new TextEncoder();
  const chunks = [];
  for (let i = 0; i < 72; i++) {
    let str = "";
    const lines = Math.floor((65536 - 640) / 52);
    for (let k = 0; k < lines; k++) str += "[2024-01-01 00:00:0" + (k % 7) + "] svc worker-" + (k % 11) + " task done ok\n";
    str += rand(640);
    chunks.push(enc.encode(str));
  }
  const { frames, inflated } = await makeServerFrames(chunks);
  assert.ok(inflated >= 4 * 1024 * 1024, "content produces >=4MB of output (got " + inflated + ")");
  for (const f of frames) {
    if (h.session.ttySocket === null) break;
    ws.onmessage({ data: f.buffer });
    await settle();
  }
  assert.equal(h.session.ttySocket, ws, "the healthy burst connection survives");
  assert.ok(!h.statusLines.some(s => s.includes("stream reset")),
    "no reset status line on a healthy burst");
  const painted = await drainPainted(h, inflated);
  assert.equal(painted, inflated, "every inflated byte reached the terminal (prototype residual 41,928B must be 0: got residual " + (inflated - painted) + ")");
  assert.equal(h.session.ttyBacklogBytes, 0, "the backlog drained to zero");
  assert.ok(h.writes.length <= 300, "mixed 4MB burst: writes <= 300 (got " + h.writes.length + ")");
  assert.ok(h.getMaxBatchBytes() <= 65536, "no batch exceeds the 64KiB cap (max " + h.getMaxBatchBytes() + ")");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight through the whole burst");
  assert.equal(h.counters.readerCancels, 0, "reader never cancelled");
  console.log("[A0-METRICS realDS-mixed4MB] writes=" + h.writes.length +
    " maxBatchBytes=" + h.getMaxBatchBytes() + " painted=" + painted +
    " inflated=" + inflated + " residual=" + (inflated - painted) +
    " backlog=" + h.session.ttyBacklogBytes + " cursor=" + h.session.ttyOffset +
    " maxInflightReads=" + h.counters.maxReadInFlight + " readerCancels=" + h.counters.readerCancels);
});

test("issue #114 W8: a mid-replay disconnect resumes at the painted position, not the replay start", async () => {
  const h = consumeHarness({ realDS: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  const BASE = 5000;
  h.startSync(BASE); // sync base known, replay begins; NO closing sync yet
  const chunks = [new TextEncoder().encode("A".repeat(200)), new TextEncoder().encode("B".repeat(200))];
  const { frames } = await makeServerFrames(chunks);
  for (const f of frames) {
    ws.onmessage({ data: f.buffer });
    await settle();
    // A0 probe: advance this scenario's quiet point explicitly per frame.
    await advanceQuiet(h, 1, 3);
  }
  const painted = h.writes.reduce((n, t) => n + new TextEncoder().encode(t).length, 0);
  assert.ok(painted > 0, "replay bytes painted during replay");
  assert.equal(h.session.ttyOffset, BASE + painted,
    "cursor advanced from the start-sync base by painted replay bytes (mid-replay resume)");
  ws.close(); // die mid-replay, before any closing sync
  h.fireTimers(1000); // the backoff reconnect fires
  const next = h.sockets[h.sockets.length - 1];
  assert.ok(next.url.includes("&since=" + (BASE + painted)),
    "reconnect `since` is the painted position, not the replay start (#94-isomorphic)");
});

test("issue #114 W10/W14: teardown while the transform is still producing leaves NO uncaught exception and NO unhandled rejection (real DS)", async () => {
  const h = consumeHarness({ realDS: true });
  const uncaught = [];
  const unhandled = [];
  const onExc = (e) => uncaught.push(e);
  const onRej = (e) => unhandled.push(e);
  process.on("uncaughtException", onExc);
  process.on("unhandledRejection", onRej);
  try {
    h.connect();
    const ws = h.toReady({ compress: true });
    h.startSync(0);
    // Put the pump mid-flight (parked on reader.read()) with a LARGE bomb
    // still being transformed, then tear down: fence first, abort the writer
    // second. NO reader.cancel() (rework W14/N3) - cancelling the readable
    // races the transform's in-flight output and throws ERR_INVALID_STATE as
    // an UNCAUGHT exception (variant-proven), which a synchronous try/catch
    // and an unhandledRejection listener would both MISS. Aborting the writer
    // alone makes reader.read() reject, which the pump's try/catch turns into
    // a normal return.
    const chunks = [];
    for (let i = 0; i < 32; i++) chunks.push(new Uint8Array(64 * 1024)); // ~2MB zeros still inflating
    const { frames } = await makeServerFrames(chunks);
    for (const f of frames) ws.onmessage({ data: f.buffer }); // no settle - transform busy
    // Tear down WHILE the transform is still producing output.
    h.api.teardownTTYDecompressor(h.session);
    await settle(12);
    // A second teardown of an already-torn pipe must also stay silent.
    h.api.teardownTTYDecompressor(h.session);
    await settle(12);
  } finally {
    process.off("uncaughtException", onExc);
    process.off("unhandledRejection", onRej);
  }
  assert.deepEqual(uncaught, [], "teardown produced NO uncaught exception (rework W14/N3)");
  assert.deepEqual(unhandled, [], "teardown produced NO unhandled rejection (rework W10)");
});

test("issue #114 W6: arming the backoff twice clears the prior timer - exactly one reconnect is ever pending", () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.closingSync(500);
  // Drive two arm calls back to back WITHOUT the socket dying in between -
  // the shape a stray reconnectStaleTTY plus a late onclose could produce.
  // The clear-then-arm invariant in armTTYBackoffReconnect (the ONLY
  // scheduling entry) means the second arm clears the first, so a reconnect
  // can never stack into a double connect.
  h.api.armTTYBackoffReconnect(h.session);
  const id1 = h.session.ttyReconnectTimer;
  assert.ok(id1, "the first arm set a reconnect timer handle");
  assert.ok(h.timers.some((t) => t.id === id1), "the first timer is pending");
  h.api.armTTYBackoffReconnect(h.session);
  const id2 = h.session.ttyReconnectTimer;
  assert.notEqual(id2, id1, "the second arm re-armed a fresh timer");
  assert.ok(!h.timers.some((t) => t.id === id1), "the prior timer was cleared, not stacked");
  assert.ok(h.timers.some((t) => t.id === id2), "exactly the newly armed timer is pending");
});

// --- issue #154 Phase A0: next-macrotask read-settlement quiet probe -------
// Phase A quiet-point validation (PLAN section 3.2, validated in A0): isolated
// frames
// flush at their OWN explicit quiet checkpoints (never a fixed 4ms wait),
// >=4MB bursts coalesce under the 64KiB cap, ONE read stays in flight with
// the completion flag on the SAME promise, reader is never cancelled, r.done
// and the sync boundary end every tail, fenced generations account nothing.
// Node-only: no claim here about real-browser p95/max scheduling latency.

test("issue #154 A0 probe: fake DS async+sync dequeue, one-burst multi-frame coalesces into ONE write (single read, no cancel)", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  // async dequeue: the parked read is woken by the feed.
  ws.onmessage({ data: h.enc.encode("async-1").buffer });
  await settle();
  await advanceQuiet(h, 1);
  assert.deepEqual(h.writes, ["async-1"], "async-dequeued chunk flushed at its quiet point");
  // ONE synchronous burst of three frames: the first wakes the parked read
  // (async dequeue), the next two surface as SYNC-dequeued reads (already
  // queued when read() starts) and accumulate into the SAME batch.
  ws.onmessage({ data: h.enc.encode("burst-a").buffer });
  ws.onmessage({ data: h.enc.encode("burst-b").buffer });
  ws.onmessage({ data: h.enc.encode("burst-c").buffer });
  await settle();
  await advanceQuiet(h, 3); // sustained, sustained, then the quiet flush
  assert.equal(h.writes.length, 2, "the three-frame burst coalesced into one second write");
  assert.equal(h.writes[1], "burst-aburst-bburst-c", "original chunk content and order verbatim");
  assert.equal(h.session.ttyOffset, 100 + 7 + 21, "cursor advances by the ORIGINAL inflated byte totals");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained");
  assert.equal(h.counters.maxReadInFlight, 1, "never more than ONE read in flight");
  assert.equal(h.counters.readerCancels, 0, "the live pipe reader is never cancelled");
});

test("issue #154 A0 probe: one frame surfacing as multiple read chunks stays ONE batched write", async () => {
  const h = consumeHarness({ split: 3 });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  ws.onmessage({ data: h.enc.encode("chunked-frame").buffer }); // 13B -> 3 read chunks
  await settle();
  await advanceQuiet(h, 3); // two sustained parks + the quiet flush park
  assert.equal(h.writes.length, 1, "all three chunks of one frame land in one batched write");
  assert.equal(h.writes[0], "chunked-frame", "content reassembled in stream order");
  assert.equal(h.session.ttyOffset, 113, "cursor advances by the full 13 inflated bytes across 3 records");
  assert.equal(h.getMaxBatchBytes(), 13, "batch size is the sum of original chunk bytes");
  assert.equal(h.counters.maxReadInFlight, 1);
  assert.equal(h.counters.readerCancels, 0);
});

test("issue #154 A0 probe: r.done flushes the pending tail before the pump exits", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  ws.onmessage({ data: h.enc.encode("tail-me").buffer });
  await settle();
  assert.deepEqual(h.writes, [], "nothing painted before any quiet/done advance");
  // Test-side stream end (NOT the product cancelling): the SAME parked read
  // resolves done, and r.done must flush the pending batch.
  h.dsList[h.dsList.length - 1].readable.cancel();
  await settle();
  await advanceQuiet(h, 1); // probe park sees settled-done -> flush -> exit
  assert.deepEqual(h.writes, ["tail-me"], "r.done flushed the tail - no fixed 4ms wait");
  assert.equal(h.session.ttyBacklogBytes, 0, "the flushed tail cleared its backlog");
  assert.equal(h.counters.readerCancels, 0, "the product itself never cancelled the reader");
});

test("issue #154 A0 probe: r.done with a flush in flight and a pending tail batch chains B after A and exits only after the whole chain", async () => {
  // Multi-batch r.done: A is already in its held term.write callback and B
  // is a pending tail batch when the SAME parked read returns done. The
  // done path must flush B onto the serial chain after A (never issue B
  // before A's callback, never account a batch before its own callback),
  // and pipe.pumpExited must stay unset until the LAST callback completes.
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("A").buffer });
  await settle();
  await advanceQuiet(h, 2); // stall flush: A handed to xterm, callback held
  assert.deepEqual(h.writes, ["A"], "A is in its held write callback");
  assert.equal(h.term._held.length, 1);
  assert.equal(h.session.ttyOffset, 100, "A not accounted before its callback");
  assert.equal(h.session.ttyBacklogBytes, 1, "A pending-write until its callback");
  ws.onmessage({ data: h.enc.encode("B").buffer }); // pending tail batch behind A
  await settle(2);
  assert.deepEqual(h.writes, ["A"], "B stays in the batch while A's callback is held");
  assert.equal(h.session.ttyBacklogBytes, 2, "A plus B, both pending-write");
  const pipe = h.session.ttyDecompressor;
  assert.ok(pipe, "the pipe is live before the done handling");
  assert.notEqual(pipe.pumpExited, true, "the pump has not exited before done");
  const readsBeforeDone = h.counters.readStarts;
  // Test-side stream end (NOT the product cancelling): the parked read
  // resolves done, and the done path must chain B after A.
  h.dsList[h.dsList.length - 1].readable.cancel();
  await settle(3);
  assert.deepEqual(h.writes, ["A"], "B must not be issued before A's callback");
  assert.equal(h.term._held.length, 1, "only A's callback is pending");
  assert.equal(h.session.ttyOffset, 100, "neither batch accounts before its callback");
  assert.equal(h.session.ttyBacklogBytes, 2, "both batches still pending-write");
  assert.notEqual(pipe.pumpExited, true, "the done path awaits the chain: no exit while A is held");
  assert.equal(h.counters.readStarts, readsBeforeDone, "done consumed the parked read; no new read issued");
  // Release A: B's write is issued only now, still held, still no exit.
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.deepEqual(h.writes, ["A", "B"], "B issued only after A's callback completed");
  assert.equal(h.term._held.length, 1, "B's callback is held");
  assert.equal(h.session.ttyOffset, 101, "only A accounted; B waits for its own callback");
  assert.equal(h.session.ttyBacklogBytes, 1, "only B remains pending-write");
  assert.notEqual(pipe.pumpExited, true, "no exit before the last callback");
  // Release B: the full chain completes, then the pump may exit.
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.deepEqual(h.writes, ["A", "B"], "all text arrived in order");
  assert.equal(h.session.ttyOffset, 102, "both batches accounted exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog fully drained");
  assert.equal(pipe.pumpExited, true, "the pump exits only after the whole chain");
  assert.equal(h.counters.readStarts, readsBeforeDone, "no second read after done");
  assert.equal(h.counters.maxReadInFlight, 1, "never more than ONE read in flight");
  assert.equal(h.counters.readerCancels, 0, "the product itself never cancelled the reader");
});

test("issue #154 A0 probe NEGATIVE CONTROL: no timer ever flushes an isolated tail - only the stall quiet point does", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  ws.onmessage({ data: h.enc.encode("isolated").buffer });
  await settle();
  // The flowing path arms NO timer at all (the 4ms fallback is gone): the
  // only pending timer is the stall quiet probe (setTimeout 0).
  assert.equal(h.timers.filter((t) => t.ms === 4).length, 0,
    "no 4ms timer is armed for an isolated tail");
  assert.ok(h.timers.filter((t) => t.ms === 0).length >= 1, "the quiet probe is pending");
  h.fireTimers(4); // nothing is registered for this slot
  await settle();
  assert.deepEqual(h.writes, [],
    "quiet point NOT advanced: the tail must NOT be judged flushed via any timer path");
  h.fireTimers(0); // the scenario's ACTUAL quiet point
  await settle();
  assert.deepEqual(h.writes, ["isolated"], "the quiet point flushes it");
  assert.equal(h.session.ttyBacklogBytes, 0, "isolated flush leaves backlog 0");
});

test("issue #154 A0 probe: a fenced generation drops the batched tail - no paint and no accounting after the fence", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("late-a").buffer });
  ws.onmessage({ data: h.enc.encode("late-b").buffer });
  await settle();
  await advanceQuiet(h, 2); // sustained, then quiet flush: ONE batched write, cb held
  assert.equal(h.writes.length, 1, "both records ride ONE batched write");
  assert.equal(h.writes[0], "late-alate-b");
  assert.equal(h.session.ttyOffset, 100, "cursor untouched before the write callback");
  h.api.bumpTTYGeneration(h.session);
  const held = h.term._held.splice(0);
  assert.equal(held.length, 1);
  held.forEach((cb) => cb());
  await settle();
  assert.equal(h.writes.length, 1, "the fenced pump painted nothing further");
  assert.equal(h.session.ttyOffset, 100,
    "a batch callback landing after the fence advances NO cursor for any record");
  // Status quo carried from the baseline: a bare fence return leaves the
  // un-subtracted records in the ledger; only the reset paths zero it.
  assert.equal(h.session.ttyBacklogBytes, 12, "ledger zeroing stays owned by the reset paths");
});

test("issue #154 A0 probe: closing sync is a hard batch boundary - pre-sync tail flushes before post-sync records", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  // ONE synchronous dispatch: replay frame, closing sync, live frame.
  ws.onmessage({ data: h.enc.encode("replay-1").buffer });
  h.closingSync(9000);
  ws.onmessage({ data: h.enc.encode("live-1").buffer });
  await settle();
  await advanceQuiet(h, 2); // live-1 append hits the boundary flush; then the quiet flush
  assert.deepEqual(h.writes, ["replay-1", "live-1"], "never one batch across a sync");
  assert.equal(h.session.ttyOffset, 9006,
    "replay records decide against the closing-sync snapshot (no advance); the live record advances");
  assert.equal(h.session.ttyBacklogBytes, 0, "both boundary batches drained");
});

test("issue #154 A0 probe: real DS 50 isolated frames each flush at their OWN explicit quiet checkpoint (writes=50, backlog=0)", async () => {
  const h = consumeHarness({ realDS: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  const enc = new TextEncoder();
  const texts = Array.from({ length: 50 }, (_, i) => "iso-frame-" + i);
  const { frames, inflated } = await makeServerFrames(texts.map((t) => enc.encode(t)));
  const waitFor = async (cond, label) => {
    const deadline = Date.now() + 3000;
    while (!cond() && Date.now() < deadline) await settle(1);
    assert.ok(cond(), label);
  };
  for (let i = 0; i < 50; i++) {
    const priorTimerIds = new Set(h.timers.map((t) => t.id));
    ws.onmessage({ data: frames[i].buffer });
    // realDS crosses real async zlib boundaries; 3 fixed real ticks can elapse
    // before the quiet timer is even armed under parallel CI CPU load. Wait for
    // this frame's timer, fire it exactly once, then wait for drain.
    await waitFor(() => h.timers.some((t) => t.ms === 0 && !priorTimerIds.has(t.id)),
      "real DS frame " + i + " armed quiet timer");
    h.fireTimers(0);
    await waitFor(() => h.writes.length === i + 1 && h.session.ttyBacklogBytes === 0,
      "real DS frame " + i + " flushed and drained");
    assert.equal(h.writes.length, i + 1, "real DS isolated frame " + i + " painted at its own quiet checkpoint");
    assert.equal(h.session.ttyBacklogBytes, 0, "backlog 0 at checkpoint " + i);
  }
  assert.equal(h.writes.join(""), texts.join(""), "all 50 frames delivered in order");
  assert.equal(h.session.ttyOffset, inflated, "cursor equals the inflated content total");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight across all 50 real-DS quiet flushes");
  assert.equal(h.counters.readerCancels, 0, "reader never cancelled");
  console.log("[A0-METRICS realDS-50iso] writes=" + h.writes.length + " cursor=" + h.session.ttyOffset +
    " maxBatchBytes=" + h.getMaxBatchBytes() + " backlog=" + h.session.ttyBacklogBytes +
    " maxInflightReads=" + h.counters.maxReadInFlight + " readerCancels=" + h.counters.readerCancels);
});

// --- issue #154 A0 round 2: arbitration fixes T-A0-1 / T-A0-2 / T-A0-3 ----
// (T-A0-4 ruled INVALID: painted = xterm write CALLBACK completed, never
// "bytes handed to write" - pinned here without any contract change.)

test("issue #154 A0 r2 T-A0-1: the closing-sync snapshot is read AFTER the awaited write callback + fence check, before per-record accounting", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("replay-x").buffer }); // head LIVE=false at feed (replay)
  await settle();
  h.fireTimers(0); // quiet point: the flush CALLS term.write; callback held
  await settle();
  assert.equal(h.writes.length, 1, "batch handed to xterm, callback NOT yet run");
  assert.equal(h.session.ttyOffset, 0, "no accounting before the write callback");
  h.closingSync(5000); // lands while the write callback is still PENDING
  const held = h.term._held.splice(0);
  assert.equal(held.length, 1);
  held.forEach((cb) => cb());
  await settle();
  // A pre-callback snapshot (round-1 shape) would see 0 here and wrongly
  // advance +9 past the absolute sync offset. Reading AFTER the callback
  // sees the pinned head and the replay records stay closed.
  assert.equal(h.session.ttyOffset, 5000,
    "snapshot after callback: replay records never re-open the cursor the closing sync pinned");
  assert.equal(h.session.ttyBacklogBytes, 0, "per-record backlog settlement still completed");
});

test("issue #154 A0 r2 T-A0-2 read fatal: unflushed healthy prefix flushes through the serial chain BEFORE the visible reset", async () => {
  const h = consumeHarness({ abortRejectsReads: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  ws.onmessage({ data: h.enc.encode("ok").buffer });
  await settle();
  assert.deepEqual(h.writes, [], "healthy prefix NOT yet flushed (quiet point not advanced)");
  h.session.ttyDecompressor.writer.abort(new Error("inflate corrupt")); // parked read rejects
  await settle();
  h.fireTimers(0); // wake the probe park: the pump now sees the read error
  await settle(3);
  assert.deepEqual(h.writes, ["ok"], "the healthy prefix painted BEFORE the reset destroyed the screen");
  const entry = h.getResetEntry();
  assert.ok(entry, "the visible reset entry snapshot exists");
  assert.equal(entry.writes, 1, "prefix painted at reset entry");
  assert.equal(entry.offset, 2, "prefix cursor fully accounted AT the reset entry (post-reset cursor is CURSOR_UNKNOWN - the wrong oracle)");
  assert.equal(entry.backlog, 0, "prefix backlog/cursor/ledger settled before the reset");
  assert.ok(h.statusLines.includes("stream reset: stream error, data dropped"), "visible reset still shown");
  assert.equal(h.session.ttyOffset, h.api.CURSOR_UNKNOWN, "status quo after the reset: cursor UNKNOWN");
});

test("issue #154 A0 r2 T-A0-2 write fatal: the feed write-catch joins the pump serial flush before the visible reset (no bypass)", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  ws.onmessage({ data: h.enc.encode("ok").buffer }); // healthy frame, still batched
  await settle();
  assert.deepEqual(h.writes, [], "prefix still in the batch (quiet point not advanced)");
  h.registry.writeReject = true; // the NEXT feed write rejects (errored transform)
  ws.onmessage({ data: h.enc.encode("boom").buffer });
  await settle(4);
  assert.deepEqual(h.writes, ["ok"], "the write catch AWAITED the healthy-prefix flush before resetting");
  const entry = h.getResetEntry();
  assert.equal(entry.writes, 1, "prefix painted at reset entry");
  assert.equal(entry.offset, 2, "healthy cursor settled at reset entry");
  assert.equal(entry.backlog, 4, "healthy records fully subtracted; the REJECTED frame's 4B wire stays counted (status quo, reset zeroes it)");
  assert.ok(h.consoleErrors.some((e) => e.includes("inflate stream error (write)")), "the (write) trip site is logged");
  assert.ok(h.statusLines.includes("stream reset: stream error, data dropped"));
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "only the FIRST inflate error routes - the fenced remainder never adds a second reset");
});

test("issue #154 A0 r2 T-A0-3 (replaced): sustained output arms NO timer and accumulates; a fence discards the unflushed batch", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  // Pipelined (round 6): each chunk appends as soon as its read settles -
  // no macrotask probe is awaited - and the stall timer only cuts when a
  // read stays pending at its checkpoint. With no stall timer fired, the
  // whole sustained burst accumulates into ONE batch.
  ws.onmessage({ data: h.enc.encode("sus-1").buffer });
  await settle();
  ws.onmessage({ data: h.enc.encode("sus-2").buffer }); // wakes the parked read
  await settle(1);
  ws.onmessage({ data: h.enc.encode("sus-3").buffer }); // wakes the next parked read
  await settle(1);
  assert.deepEqual(h.writes, [], "no flush before a stall checkpoint, cap or age ceiling");
  assert.equal(h.timers.filter((t) => t.ms === 4).length, 0, "sustained burst armed NO 4ms timer");
  await advanceQuiet(h, 1); // the stall checkpoint flushes the accumulated batch
  assert.equal(h.writes.length, 1, "the whole sustained burst rides ONE write");
  assert.equal(h.writes[0], "sus-1sus-2sus-3", "accumulated records, in order");
  assert.equal(h.session.ttyOffset, 115, "cursor follows the ORIGINAL record totals");
  assert.equal(h.timers.filter((t) => t.ms === 4).length, 0, "still no 4ms timer after the flush");
  // Fence control: accumulate again, fence, then drive the stall checkpoint -
  // nothing paints and nothing accounts; the batch is DISCARDED.
  ws.onmessage({ data: h.enc.encode("sus-4").buffer });
  await settle();
  ws.onmessage({ data: h.enc.encode("sus-5").buffer });
  await settle(1);
  assert.deepEqual(h.writes, ["sus-1sus-2sus-3"], "the fenced leg is still held before the stall checkpoint");
  h.api.bumpTTYGeneration(h.session); // fence
  h.fireTimers(0);
  await settle(1);
  h.fireTimers(4); // nothing registered for this slot
  await settle(2);
  assert.equal(h.writes.length, 1, "the fenced batch painted nothing new");
  assert.equal(h.session.ttyOffset, 115, "sus-4/sus-5 were discarded, never repainted or accounted");
});

test("issue #154 stall-batch: sustained burst accumulates to the 64KiB cap - no cut inside a 4ms window, cap cuts at 66000", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  const frame = "x".repeat(1000);
  // 65 frames = 65000B, under the cap: settle with no quiet advance - the
  // batch is HELD (no timer cuts it, however long the fake clock sits).
  for (let i = 0; i < 65; i++) ws.onmessage({ data: h.enc.encode(frame).buffer });
  await settle();
  assert.deepEqual(h.writes, [], "65 frames held: under the cap and no quiet point advanced");
  assert.equal(h.timers.filter((t) => t.ms === 4).length, 0, "no 4ms timer exists on the flowing path");
  // Pipelined (round 6): the 66th frame crosses the cap and the cut fires
  // on the NEXT loop pass after its append - settle alone (no stall timer
  // fired) already flushes.
  ws.onmessage({ data: h.enc.encode(frame).buffer });
  await settle(1);
  assert.equal(h.writes.length, 1, "cap cut evaluated on settlement, no stall timer needed");
  assert.equal(h.writes[0].length, 66000, "cap flush carries 66 x 1000B");
  await advanceQuiet(h, 70); // stall checkpoints for the parked read: no-ops on an empty batch
  assert.equal(h.writes.length, 1, "the cap cut exactly one batch");
  assert.equal(h.writes[0].length, 66000, "cap flush carries 66 x 1000B");
  // A further 10 frames form a fresh batch and drain at the stall quiet point.
  for (let i = 0; i < 10; i++) ws.onmessage({ data: h.enc.encode(frame).buffer });
  await advanceQuiet(h, 12);
  assert.equal(h.writes.length, 2, "the post-cap batch drained at its quiet point");
  assert.equal(h.writes[1].length, 10000, "second batch carries the remaining 10 frames");
  assert.equal(h.session.ttyOffset, 100 + 76000, "cursor follows every record exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained after the quiet flush");
});

test("issue #154 stall-batch: batch-age ceiling (50ms) cuts a held batch - only as a ceiling, never a latency path", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  // Control leg, no clock advance: two frames coalesce into ONE write.
  ws.onmessage({ data: h.enc.encode("age-a").buffer });
  await settle();
  ws.onmessage({ data: h.enc.encode("age-b").buffer });
  await settle(1);
  await advanceQuiet(h, 2);
  assert.deepEqual(h.writes, ["age-aage-b"], "control: without an age expiry the batch coalesces");
  // Age leg: the first frame's batch is 60ms old when the second frame's
  // read is taken - the settled-branch cut fires BEFORE the append, so the
  // two frames paint as SEPARATE writes (the ceiling, not the stall).
  ws.onmessage({ data: h.enc.encode("old-1").buffer });
  await settle();
  h.advance(60);
  ws.onmessage({ data: h.enc.encode("old-2").buffer });
  await settle(1);
  // Pipelined: the age ceiling is evaluated on read settlement, so old-1
  // flushes before old-2 appends - no stall checkpoint is needed for the cut.
  assert.deepEqual(h.writes.slice(1), ["old-1"], "age ceiling flushed the held batch before the new chunk appended");
  await advanceQuiet(h, 1); // stall checkpoint flushes old-2
  assert.deepEqual(h.writes.slice(1), ["old-1", "old-2"], "the post-ceiling chunk paints on its own");
  assert.equal(h.session.ttyOffset, 100 + 5 + 5 + 5 + 5, "cursor follows every record exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained");
});

test("issue #154 A0 r2 T-A0-4 control: disconnect with the write callback PENDING resumes at BASE; after the callback COMPLETES, since = BASE + painted", async () => {
  const h = consumeHarness({ realDS: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  const BASE = 5000;
  h.startSync(BASE);
  h.term._hold = true;
  const { frames } = await makeServerFrames([new TextEncoder().encode("A".repeat(200))]);
  ws.onmessage({ data: frames[0].buffer });
  await settle(3);
  await advanceQuiet(h, 2, 3); // bytes flow through the probe; flush CALLS write, cb held
  assert.ok(h.writes.length >= 1, "bytes were handed to xterm (paint PENDING)");
  assert.equal(h.session.ttyOffset, BASE, "painted = completed callback: a pending callback advances NOTHING");
  ws.close(); // die with the callback still pending
  assert.notEqual(h.session.ttyReconnectTimer, null, "the backoff reconnect is armed");
  h.fireTimers(1000);
  const next = h.sockets[h.sockets.length - 1];
  assert.ok(next.url.includes("&since=" + BASE),
    "disconnect BEFORE callback completion: since = BASE - conservative, never ahead of painted");
  // Second leg: callback completes, then a later death resumes at BASE+painted.
  const ws2 = h.toReady({ compress: true });
  h.startSync(BASE);
  h.term._hold = false;
  const burst2 = await makeServerFrames([new TextEncoder().encode("B".repeat(150))]);
  ws2.onmessage({ data: burst2.frames[0].buffer });
  await settle(3);
  await advanceQuiet(h, 2, 3);
  assert.equal(h.session.ttyOffset, BASE + 150, "a COMPLETED callback advances the cursor by the painted bytes");
  ws2.close();
  // the backoff sequence has advanced (second reconnect step is the 2s arm)
  h.fireTimers(h.timers[h.timers.length - 1].ms);
  const next2 = h.sockets[h.sockets.length - 1];
  assert.ok(next2.url.includes("&since=" + (BASE + 150)),
    "paint completed: since = BASE + painted (W8 contract unchanged)");
});

// ---------------------------------------------------------------------------
// issue #154 A0 round 3 (F1): write-fatal drain must settle EVERY healthy
// record queued behind the joined flush, on the SAME serial write chain.
// ---------------------------------------------------------------------------

test("issue #154 A0 r3 F1: write fatal after a boundary flush drains the queued healthy live batch before reset", async () => {
  // Reviewer1 strongest boundary: A's callback HELD + B waiting behind the
  // boundary + a later fatal write. B must paint before the reset.
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("A").buffer });
  h.closingSync(0);
  ws.onmessage({ data: h.enc.encode("B").buffer });
  await settle(4);
  h.fireTimers(0);
  await settle(2);
  assert.deepEqual(h.writes, ["A"], "the replay prefix is in its held write callback");
  assert.equal(h.term._held.length, 1);
  assert.equal(h.counters.readStarts, 2, "both healthy reads were consumed before the fatal write");
  await settle(1); // let the settled read's append continuation land (B queued behind the boundary flush)
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer });
  await settle(1);
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 0,
    "reset waits for the held healthy-prefix callback");
  // Release held xterm callbacks as the serial chain issues them (A now,
  // B once the drain chains it): the reset must stay gated until EVERY
  // healthy write on the chain has completed.
  for (let i = 0; i < 4; i++) {
    h.term._held.splice(0).forEach((cb) => cb());
    await settle(3);
    if (h.getResetEntry()) break;
  }
  const snap = h.getResetEntry();
  console.log("[A0-F1-JOIN] writes=" + JSON.stringify(h.writes) +
    " resetEntry=" + JSON.stringify(snap) +
    " trace=" + JSON.stringify(h.consoleErrors.filter((e) => e.includes("TRACE"))));
  assert.deepEqual(h.writes, ["A", "B"],
    "the healthy live record queued behind the joined flush must paint before reset");
  assert.ok(snap, "the reset happened after the drain quiesced");
  assert.equal(snap.writes, 2, "reset entry sees both healthy writes");
  assert.equal(snap.offset, 1, "the healthy live byte is accounted before reset");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "the first error stays routed exactly once");
});

test("issue #154 A0 r3 F1/R2GAP: fatal while a flush is in flight AND a settled read is still unappended drains both", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true; // the first flush's callback stays pending
  ws.onmessage({ data: h.enc.encode("A").buffer });
  await settle(2);
  h.fireTimers(0); // quiet point -> flush A starts, callback HELD
  await settle(2);
  assert.equal(h.writes.length, 1, "A handed to xterm, callback pending");
  ws.onmessage({ data: h.enc.encode("B").buffer }); // healthy read settles (unappended continuation)
  await settle(1);
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("C").buffer }); // fatal feed write
  await settle(2);
  // R2GAP shape: the settled-read continuation appended B AFTER the join,
  // so the drain chains B's write onto the same serial chain. Release each
  // chain write's callback as it appears (drain must finish the whole chain
  // before the reset).
  for (let i = 0; i < 4; i++) {
    h.term._held.splice(0).forEach((cb) => cb());
    await settle(3);
    if (h.getResetEntry()) break;
  }
  const entry = h.getResetEntry();
  console.log("[A0-F1-R2GAP] writes=" + JSON.stringify(h.writes) + " entry=" + JSON.stringify(entry) +
    " trace=" + JSON.stringify(h.consoleErrors.filter((e) => e.includes("TRACE"))));
  assert.deepEqual(h.writes, ["A", "B"], "the settled-read continuation record must paint before reset");
  assert.ok(entry, "reset reached after the chain quiesced");
  assert.equal(entry.offset, 2, "both live bytes accounted before reset");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1);
});

// ---------------------------------------------------------------------------
// issue #154 A0 round 4 (F2): paint-time ledger consumption regressions.
// These tests FAIL on the round-2 consume-time-shift product: while a write
// callback is held, the REAL pipe.frameLedger must not have shifted early.
// ---------------------------------------------------------------------------

test("issue #154 A0 r4 F2a: multi-chunk frame + two tokens - ledger does NOT shift before the held callback, per-record consumption after", async () => {
  const h = consumeHarness({ split: 3 }); // each frame surfaces as 3 read chunks
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0); // live tokens: cursor advances per record at PAINT time
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("frame-one").buffer });
  ws.onmessage({ data: h.enc.encode("x").buffer });
  await advanceQuiet(h, 8, 3);
  const pipe = h.session.ttyDecompressor;
  assert.deepEqual(h.writes, ["frame-onex"], "one batched write, callback held");
  // F2 (PLAN 2.6): consumption waits for the callback. The round-2 product
  // shifted the head at CONSUME time, so here the ledger would already be
  // down to a single token while the callback is still pending.
  assert.equal(pipe.frameLedger.length, 2, "NO early shift: both frame tokens are still in the ledger while the callback is pending");
  assert.equal(h.session.ttyOffset, 0, "no cursor advance before the callback");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.equal(h.session.ttyOffset, 10, "every original record accounted in baseline order after the callback");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog fully settled");
  assert.equal(pipe.frameLedger.length, 1, "ledger consumed by the baseline per-record rule (last token remains)");
});

test("issue #154 A0 r4 F2b: replay->live multi token, closing sync lands DURING the held callback - batched on both sides, cursor exact", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("replay-1").buffer });
  ws.onmessage({ data: h.enc.encode("replay-2").buffer });
  await advanceQuiet(h, 6, 3);
  const pipe = h.session.ttyDecompressor;
  assert.deepEqual(h.writes, ["replay-1replay-2"], "the replay batch is in its held callback");
  assert.equal(pipe.frameLedger.length, 2, "both replay tokens still in the ledger while the callback is pending");
  h.closingSync(9000);
  ws.onmessage({ data: h.enc.encode("live-1").buffer });
  await settle(2);
  // release the replay flush, then the live flush lands as its OWN batch
  h.term._held.splice(0).forEach((cb) => cb());
  await advanceQuiet(h, 4, 3);
  assert.deepEqual(h.writes, ["replay-1replay-2", "live-1"], "start/closing sync is a hard batch boundary on both sides");
  assert.equal(h.session.ttyOffset, 9000, "replay painted after the closing sync never re-opens the pinned cursor");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.equal(h.session.ttyOffset, 9006, "the live record advances from sync.offset after its callback");
});

test("issue #154 A0 r4 F2c: sanitize-empty chunk mid-frame still gets its record (paint-time accounting, invariant 8)", async () => {
  const h = consumeHarness({ split: 2 });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  // one 2-byte UTF-8 char split across two read chunks: the first decodes to
  // EMPTY text (streaming TextDecoder), the second completes it.
  ws.onmessage({ data: h.enc.encode("\u00e9").buffer });
  await advanceQuiet(h, 4, 3);
  assert.deepEqual(h.writes, ["\u00e9"], "the empty-text record contributes no text but the batch paints");
  assert.equal(h.session.ttyOffset, 2, "both original records accounted: the sanitize-empty chunk included");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog settles through the empty record too");
  assert.equal(h.session.ttyDecompressor.frameLedger.length, 1, "ledger consumed exactly once per frame");
});

// ---------------------------------------------------------------------------
// issue #154 A0 round 5 (escalation, T4R4-1): the pump OWNS the first-fatal
// drain request and its completion handshake. An external quiescence guess
// (flushHealthy microtask yielding) MUST NOT decide that a settled-but-
// unappended health read is idle: a feed-side write fatal must wait for the
// pump's OWN quiet checkpoint to append + flush the already delivered health
// prefix BEFORE the visible reset. On the round-4 product the 5 delivered
// bytes "alpha" (chunks 3+2) leave only "alp" painted, while beta (4B, still
// undelivered in _out) is never required to paint.
// ---------------------------------------------------------------------------

test("issue #154 A0 r5 T4R4-1: fatal waits for the pump's own drain handshake - every delivered health byte painted+accounted before reset", async () => {
  const h = consumeHarness({ split: 2 }); // every frame surfaces as TWO read chunks: "alpha" -> 3B + 2B
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  ws.onmessage({ data: h.enc.encode("alpha").buffer }); // 2 read chunks
  ws.onmessage({ data: h.enc.encode("beta").buffer });  // 2 read chunks
  await settle(6);
  // Pipelined (round 6): every delivered chunk appends as soon as its read
  // settles, so all four chunks (alpha 3+2, beta 2+2) are batched and the
  // pump parks on the fifth read. No delivered health is left unappended.
  assert.equal(h.counters.readStarts, 5, "four chunks consumed, one read parked: single-read discipline");
  assert.equal(h.counters.maxReadInFlight, 1, "never a second concurrent read");
  assert.equal(h.session.ttyDecompressor.frameLedger.length, 2, "both fed frames still ledgered");
  h.registry.writeReject = true; // the first fatal in this connection is a FEED-side write
  ws.onmessage({ data: h.enc.encode("Z").buffer });
  // The drain request is consumed at the pump's OWN checkpoint and the
  // healthy batch flushes on the serial chain before the visible reset;
  // release each serial xterm callback as the chain issues it.
  for (let i = 0; i < 8; i++) {
    h.fireTimers(0);
    h.term._held.splice(0).forEach((cb) => cb());
    await settle(3);
    if (h.getResetEntry()) break;
  }
  const snap = h.getResetEntry();
  const painted = h.writes.join("");
  const deliveredHealthy = 9; // alpha (5B) + beta (4B): every chunk was delivered by read() before the fatal
  console.log("[T4R4-1] writes=" + JSON.stringify(h.writes) + " painted=" + painted.length +
    " deliveredHealthy=" + deliveredHealthy + " resetEntry=" + JSON.stringify(snap) +
    " resets=" + h.statusLines.filter((s) => s.startsWith("stream reset")).length);
  assert.equal(painted, "alphabeta", "every DELIVERED health byte drawn before reset (alpha 5B + beta 4B)");
  assert.ok(painted.length >= deliveredHealthy,
    "no delivered health byte is stranded by an external quiescence guess");
  assert.ok(snap, "the first fatal eventually resets after the pump-confirmed drain");
  assert.equal(snap.offset, painted.length, "painted health bytes fully accounted at reset entry");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1, "first-error rule");
  await settle(10);
  assert.equal(h.writes.join(""), "alphabeta", "no stale-generation re-paint after the reset");
});

// ---------------------------------------------------------------------------
// issue #154 A0 round 6 (escalation, reviewer1 R1-A0-R5-01): ONE first-error
// drain owner per generation. The FIRST fatal (write or read) establishes the
// single drain-completion promise; every later fatal ONLY JOINS it - never an
// independent empty confirmation, never its own reset. While the first fatal's
// healthy write callback is still pending, NO fatal may reset. After the
// shared drain completes there is exactly ONE visible reset and one status
// line. These tests FAIL on the round-5 product (the second write fatal got an
// independent res(true) and reset early at offset 0).
// ---------------------------------------------------------------------------

test("issue #154 A0 r6 R1-A0-R5-01: a second write fatal JOINS the first drain chain - no early reset while the healthy callback is pending", async () => {
  const h = consumeHarness({ split: 2 });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("alpha").buffer }); // 3B + 2B: both chunks append as soon as their reads settle (pipelined)
  await settle(6);
  assert.equal(h.counters.readStarts, 3, "single-read discipline: both chunks consumed, one read parked");
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer }); // FIRST fatal (write)
  await settle(2);
  assert.equal(h.getResetEntry(), null, "no reset before the pump's own checkpoint");
  h.fireTimers(0); // post-append checkpoint starts alpha's health write + confirms fatal 1
  await settle(3);
  assert.deepEqual(h.writes, ["alpha"], "the first-drain healthy batch is in its (held) callback");
  assert.equal(h.term._held.length, 1, "alpha's callback is pending");
  assert.equal(h.getResetEntry(), null, "no reset while the first fatal's healthy callback is pending");

  // The pump has continued to a bare read park while alpha's write is flushing.
  // Fatal 2 must JOIN the first drain chain, not receive an independent empty
  // confirmation and reset early at offset 0.
  ws.onmessage({ data: h.enc.encode("Y").buffer }); // SECOND fatal (write)
  await settle(3);
  const early = h.getResetEntry();
  console.log("[R6-DOUBLE-WRITE] early=" + JSON.stringify(early) +
    " writes=" + JSON.stringify(h.writes) + " held=" + h.term._held.length +
    " cursor=" + h.session.ttyOffset + " resets=" + h.term.resets);
  assert.equal(early, null, "a second write fatal may not reset while the first fatal's healthy write callback is pending");

  h.term._held.splice(0).forEach((cb) => cb());
  for (let i = 0; i < 6 && !h.getResetEntry(); i++) { await settle(3); }
  const entry = h.getResetEntry();
  assert.ok(entry, "the single reset lands once the shared drain completes");
  assert.equal(entry.offset, 5, "the whole delivered alpha (3B+2B) was accounted before the one reset");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "exactly one visible reset for the first error; the second fatal stays silent");
  await settle(6);
  assert.equal(h.term._held.length, 0, "no post-reset write was issued from a stale batch");
});

test("issue #154 A0 r6 R1-A0-R5-01: first WRITE fatal then a READ fatal - the read fatal joins the shared drain, one reset", async () => {
  const h = consumeHarness({ split: 2 });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("alpha").buffer });
  await settle(6);
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer }); // FIRST fatal (write)
  await settle(2);
  h.fireTimers(0);
  await settle(3);
  assert.deepEqual(h.writes, ["alpha"], "first-drain healthy batch in its held callback");
  assert.equal(h.getResetEntry(), null, "no reset while the first fatal's callback is pending");
  // Second fatal is a READ error (errored transform surfaces through read).
  h.session.ttyDecompressor && h.session.ttyDecompressor.writer.abort(new Error("inflate corrupt after write fatal"));
  await settle(3);
  assert.equal(h.getResetEntry(), null,
    "a read fatal after a write fatal joins the shared drain and may not reset early");
  h.term._held.splice(0).forEach((cb) => cb());
  for (let i = 0; i < 6 && !h.getResetEntry(); i++) { await settle(3); }
  const entry = h.getResetEntry();
  console.log("[R6-WRITE-THEN-READ] entry=" + JSON.stringify(entry) +
    " resets=" + h.statusLines.filter((s) => s.startsWith("stream reset")).length +
    " held=" + h.term._held.length);
  assert.ok(entry, "the shared drain completes and the first fatal resets once");
  assert.equal(entry.offset, 5, "the delivered healthy alpha was fully accounted before the reset");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "one visible reset for the first error; the read fatal stays silent");
});

test("issue #154 A0 r6 R1-A0-R5-01: first READ fatal then a WRITE fatal - the write fatal joins the shared drain, one reset", async () => {
  const h = consumeHarness({ abortRejectsReads: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("ok").buffer }); // healthy, still batched (quiet not advanced)
  await settle();
  // FIRST fatal is a READ error; the pump becomes the drain owner and proves
  // the healthy prefix on the serial chain (its write callback is HELD here).
  h.session.ttyDecompressor.writer.abort(new Error("inflate corrupt"));
  await settle();
  h.fireTimers(0); // wake the probe park: the pump now sees the read error
  await settle(3);
  assert.deepEqual(h.writes, ["ok"], "the healthy prefix painted through the serial chain");
  assert.equal(h.getResetEntry(), null, "no reset while the first fatal's healthy callback is held");
  // A write fatal arrives while the first (read) fatal's chain is in flight:
  // it must JOIN the shared completion, never reset early.
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("Z").buffer });
  await settle(3);
  assert.equal(h.getResetEntry(), null, "the later write fatal joins the shared drain - no early reset");
  h.term._held.splice(0).forEach((cb) => cb());
  for (let i = 0; i < 6 && !h.getResetEntry(); i++) { await settle(3); }
  const entry = h.getResetEntry();
  console.log("[R6-READ-THEN-WRITE] entry=" + JSON.stringify(entry) +
    " resets=" + h.statusLines.filter((s) => s.startsWith("stream reset")).length +
    " writes=" + JSON.stringify(h.writes));
  assert.ok(entry, "the shared drain completes and the first fatal resets once");
  assert.equal(entry.offset, 2, "the healthy prefix was accounted at reset entry");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "one visible reset only: the later write fatal stays silent");
  await settle(4);
  assert.deepEqual(h.writes, ["ok"], "no stale-generation re-paint after the reset");
});

test("issue #154 A0 r6 joined-read-fatal: write fatal with a flush in flight and a pending batch, then a read fatal - the joined drain chains after flushing and resets once", async () => {
  // Reviewer 1 finding 1: the first (write) fatal registers a drain waiter
  // while a healthy batch is still in its term.write callback (flushing
  // non-null) and a second healthy batch is still pending in the batch
  // array. The read fatal then reaches handleReadError with drainOwner set,
  // the waiter unconfirmed and flushing non-null. The old joined branch
  // gated confirmation on !flushing, so it awaited drainOwner forever: the
  // waiter was never confirmed, drainFirstFatal never settled the owner,
  // and releasing the held callback alone could not reset (clear() only
  // wakes chainIdleWaiters). This test arranges the read error to settle
  // BEFORE the write fatal's drain registration is processed - abort first,
  // then feed the write fatal in the same synchronous block - so the pump
  // enters handleReadError in exactly that state, without first advancing
  // any post-append confirmation (unlike the round-6 write-then-read test).
  const h = consumeHarness({ abortRejectsReads: true });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("alpha").buffer }); // 5B healthy prefix
  await settle();
  await advanceQuiet(h, 2); // stall flush: alpha handed to xterm, callback held
  assert.deepEqual(h.writes, ["alpha"], "healthy batch pA is in its held write callback");
  assert.equal(h.term._held.length, 1, "pA callback is pending, so flushing is in flight");
  assert.equal(h.session.ttyOffset, 0, "no accounting before the pA callback");
  assert.equal(h.session.ttyBacklogBytes, 5, "pA bytes pending-write until its callback");
  ws.onmessage({ data: h.enc.encode("beta").buffer }); // 4B: appends as a pending tail batch behind pA
  await settle(2);
  assert.deepEqual(h.writes, ["alpha"], "beta stays in the batch while pA's callback is held");
  assert.equal(h.session.ttyBacklogBytes, 9, "pA plus the pending beta batch, both pending-write");
  assert.equal(h.session.ttyOffset, 0, "neither batch accounts before its callback");
  // Dual fatal, in one synchronous block: abort settles the parked read
  // with an error first; the write fatal's writer.write then rejects and
  // drainFirstFatal registers its waiter before the pump takes the read.
  h.session.ttyDecompressor.writer.abort(new Error("inflate corrupt after write fatal"));
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer }); // 1B wire frame: the write fatal
  await settle(3);
  assert.equal(h.getResetEntry(), null,
    "no reset while the healthy callbacks are held, however the fatals interleaved");
  assert.deepEqual(h.writes, ["alpha"], "beta must not be issued before pA's callback");
  assert.equal(h.session.ttyOffset, 0, "still no accounting before the callbacks");
  assert.equal(h.session.ttyBacklogBytes, 10, "pA + beta pending-write plus the rejected X wire byte");
  // Release each serial chain callback as it appears, bounded: the joined
  // drain must chain beta after pA, account both, then reset exactly once.
  // On the unfixed product this loop exhausts with no reset entry at all.
  for (let i = 0; i < 6 && !h.getResetEntry(); i++) {
    h.term._held.splice(0).forEach((cb) => cb());
    await settle(3);
  }
  const entry = h.getResetEntry();
  console.log("[R6-JOINED-READ-FATAL-FLUSHING] entry=" + JSON.stringify(entry) +
    " writes=" + JSON.stringify(h.writes) +
    " resets=" + h.statusLines.filter((s) => s.startsWith("stream reset")).length);
  assert.ok(entry, "the joined drain completes and the first fatal resets once");
  assert.deepEqual(h.writes, ["alpha", "beta"], "healthy prefix painted in order before the reset");
  assert.equal(entry.writes, 2, "both healthy writes painted at reset entry");
  assert.equal(entry.offset, 9, "alpha (5B) + beta (4B) fully accounted at reset entry");
  assert.equal(entry.backlog, 1,
    "healthy records fully subtracted; only the rejected X frame's 1B wire stays counted (status quo)");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "exactly one visible reset: the read fatal joins and stays silent");
  assert.ok(h.consoleErrors.some((e) => e.includes("inflate stream error (write)")),
    "the first (write) fatal owns the reset log");
  assert.equal(h.counters.maxReadInFlight, 1, "never a second concurrent read");
  assert.equal(h.counters.readerCancels, 0, "the product never cancelled the reader");
});

// ---------------------------------------------------------------------------
// issue #154 round 5 (decoupled steady flush): steady-state cuts (stall
// quiet, 64KiB cap, age ceiling) only ENQUEUE onto the serial write chain -
// the read loop does not wait for the term.write callback. Hard boundaries
// (start/closing sync, r.done, first-fatal drains) still await the chain.
// These tests pin the new semantics with held callbacks: reads keep flowing
// while a callback is pending, but sync/r.done/drain/fence behavior is
// unchanged.
// ---------------------------------------------------------------------------

test("issue #154 round 5 (a): a held write callback does not stall the read loop - reads accumulate to the 64KiB cap", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("first").buffer });
  await settle();
  await advanceQuiet(h, 2); // stall flush enqueues the first batch, callback held
  assert.deepEqual(h.writes, ["first"], "first batch handed to xterm, callback held");
  assert.equal(h.term._held.length, 1, "one callback pending");
  const readsBeforeBurst = h.counters.readStarts; // includes the parked next read
  const frame = "x".repeat(1000);
  for (let i = 0; i < 66; i++) ws.onmessage({ data: h.enc.encode(frame).buffer });
  await settle(1);
  await advanceQuiet(h, 80); // one quiet checkpoint per queued chunk, plus margin
  // The old implementation awaited the held callback at the first flush, so
  // no further read would ever start. The decoupled pump kept reading and
  // accumulated a second batch to the 64KiB cap while the callback held.
  // Round 7 gate: reads keep flowing while the callback is held, but once
  // the batch reaches the 64KiB cap reading PAUSES - the parked read that
  // consumed the 66th chunk is not followed by a 67th read until the chain
  // drains, so exactly 65 new reads start (the 66th chunk rides the parked
  // read counted in the baseline).
  assert.equal(h.counters.readStarts, readsBeforeBurst + 65,
    "read loop continued while the callback was held, then paused at the cap (readStarts=" + h.counters.readStarts +
    " baseline=" + readsBeforeBurst + ")");
  assert.equal(h.writes.length, 1, "second batch queued behind the held chain, not yet issued");
  assert.equal(h.session.ttyBacklogBytes, 5 + 66000,
    "both batches pending-write: backlog is not deducted before a callback");
  assert.equal(h.session.ttyOffset, 100, "no accounting before any callback");
  for (let i = 0; i < 4 && h.session.ttyBacklogBytes !== 0; i++) {
    h.term._held.splice(0).forEach((cb) => cb());
    await settle(3);
  }
  assert.deepEqual(h.writes, ["first", frame.repeat(66)], "cap batch paints once the held callback releases");
  assert.equal(h.session.ttyOffset, 100 + 5 + 66000, "every record accounted exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drains only at the callbacks");
});

test("issue #154 round 5 (b): closing sync during a held callback - post-sync records do not paint until the pre-sync chain drains", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("replay-1").buffer }); // head LIVE=false at feed
  h.closingSync(9000);
  ws.onmessage({ data: h.enc.encode("live-1").buffer }); // head LIVE=true at feed
  await settle(4);
  h.fireTimers(0); // first quiet checkpoint: replay appends, boundary flush issues its write
  await settle(2);
  assert.deepEqual(h.writes, ["replay-1"], "only the pre-sync batch was issued");
  assert.equal(h.term._held.length, 1, "the pre-sync callback is held");
  assert.equal(h.session.ttyOffset, 9000, "closing sync pinned the cursor; replay records stay closed");
  // The sync boundary is a hard boundary: the live record is still behind
  // the held chain and must not paint (nor mix into the replay batch).
  assert.equal(h.writes.length, 1, "live record must not paint while the pre-sync callback is held");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(2);
  await advanceQuiet(h, 4, 3); // live record now appends as its OWN batch and flushes
  assert.deepEqual(h.writes, ["replay-1", "live-1"], "post-sync record paints as a separate batch after the chain drains");
  assert.equal(h.session.ttyOffset, 9000, "live callback still held: no advance yet");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.equal(h.session.ttyOffset, 9006, "the live record advances from sync.offset after its callback");
});

test("issue #154 round 5 (c): fence while a callback is held discards the deferred batch - zero additional paint, zero accounting", async () => {
  // Current (round 7) semantics: a steady flush is enqueued ONLY while the
  // write chain is idle. While the first callback is held, the second
  // batch is DEFERRED - it stays accumulated in the batch array and is
  // never flushed/queued behind the chain. This test pins the fence
  // outcome for that deferred batch; by itself it does not distinguish a
  // deferred batch from one queued behind the chain.
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("first").buffer });
  await settle();
  await advanceQuiet(h, 2); // first batch flushed, callback held
  assert.deepEqual(h.writes, ["first"]);
  ws.onmessage({ data: h.enc.encode("second").buffer });
  await settle();
  await advanceQuiet(h, 2); // second batch deferred: the in-flight gate holds its flush back
  assert.equal(h.writes.length, 1, "second write not issued while the first callback is held");
  assert.equal(h.session.ttyBacklogBytes, 11, "both batches pending-write");
  h.api.bumpTTYGeneration(h.session); // fence
  h.term._held.splice(0).forEach((cb) => cb()); // release the held callback into the fence
  await settle(3);
  assert.equal(h.writes.length, 1, "the fenced chain issued no further write");
  assert.equal(h.session.ttyOffset, 100, "fenced batches account nothing");
  assert.equal(h.session.ttyBacklogBytes, 11,
    "fenced records stay counted: only the reset paths zero the ledger");
});

test("issue #154 round 5 (d): r.done with a pending batch awaits the whole chain - accounting only after the callback", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("tail-me").buffer });
  await settle();
  assert.deepEqual(h.writes, [], "batch not flushed yet");
  // Test-side stream end: the parked read resolves done with a batch pending.
  h.dsList[h.dsList.length - 1].readable.cancel();
  await settle();
  await advanceQuiet(h, 1); // done path flushes the tail and awaits its callback
  assert.deepEqual(h.writes, ["tail-me"], "r.done flushed the tail");
  assert.equal(h.session.ttyOffset, 100, "no accounting before the callback");
  assert.equal(h.session.ttyBacklogBytes, 7, "tail bytes pending-write until the callback");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.equal(h.session.ttyOffset, 107, "the tail accounted once the chain drained");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained at the callback");
});

test("issue #154 round 5 (e): backlog counts pending-write bytes before the callback (B1.6 pending-write, not regressed)", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("pend-1").buffer });
  await settle();
  await advanceQuiet(h, 2); // stall flush enqueues, callback held
  assert.deepEqual(h.writes, ["pend-1"]);
  assert.equal(h.session.ttyBacklogBytes, 6, "inflated bytes stay counted until the write callback");
  assert.equal(h.session.ttyOffset, 100, "no cursor advance before the callback");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog leaves the ledger at the callback");
  assert.equal(h.session.ttyOffset, 106, "cursor advances at the callback");
});

// ---------------------------------------------------------------------------
// issue #154 round 6 (pipelined stall): the read loop NEVER awaits a
// macrotask probe before the next read. A stall timer armed at read
// initiation decides the batch cut independently: a read that settles first
// cancels the judgement and its chunk appends immediately; a timer that
// fires first flushes the current batch and the pending read is KEPT - its
// chunk enters a NEW batch. These tests pin (a) settlement-driven cap
// accumulation with NO probe/timer advance at all, (b) timer-first flush
// with batch ownership of the late chunk, and (c) settle-first: no false
// stall cut.
// ---------------------------------------------------------------------------

test("issue #154 round 6 (a): sustained burst accumulates to the 64KiB cap by read settlement alone - no stall timer fired", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  const frame = "x".repeat(1000);
  for (let i = 0; i < 66; i++) ws.onmessage({ data: h.enc.encode(frame).buffer });
  await settle(); // NO h.fireTimers call anywhere in this test
  // The old probe structure needed one macrotask checkpoint per chunk to
  // append; the pipelined loop appends on settlement, so the 66th chunk's
  // cap cut fires during settle() alone.
  assert.equal(h.writes.length, 1, "cap batch flushed with zero stall-timer advances");
  assert.equal(h.writes[0].length, 66000, "cap flush carries 66 x 1000B");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight throughout");
  assert.equal(h.session.ttyOffset, 100 + 66000, "every record accounted exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained at the callback");
});

test("issue #154 round 6 (b): stall timer fires first - current batch flushes, the pending read is kept, its chunk enters a NEW batch", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  ws.onmessage({ data: h.enc.encode("first-1").buffer });
  await settle();
  assert.deepEqual(h.writes, [], "batch held until the stall checkpoint");
  assert.equal(h.counters.readStarts, 2, "first chunk consumed, next read parked");
  h.fireTimers(0); // stall timer fires while the parked read is still pending
  await settle(2);
  assert.deepEqual(h.writes, ["first-1"], "timer-first: the current batch flushed on the stall");
  // The pending read was NOT discarded or re-issued: feeding the next frame
  // wakes the SAME parked read, and its chunk lands in a NEW batch.
  ws.onmessage({ data: h.enc.encode("second-2").buffer });
  await settle(2);
  assert.deepEqual(h.writes, ["first-1"], "second chunk appended to the new batch, not yet flushed");
  assert.equal(h.counters.readStarts, 3, "exactly one new read after the kept read settled");
  h.fireTimers(0);
  await settle(2);
  assert.deepEqual(h.writes, ["first-1", "second-2"], "the late chunk painted on its own batch");
  assert.equal(h.session.ttyOffset, 100 + 7 + 8, "both batches accounted exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained");
  assert.equal(h.counters.maxReadInFlight, 1, "never a second concurrent read");
  assert.equal(h.counters.readerCancels, 0, "the pending read was never cancelled");
});

test("issue #154 round 6 (c): read settles first - no false stall cut, sustained reads coalesce into ONE batch", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  // Feed one frame at a time, letting each read settle before feeding the
  // next, and NEVER fire a stall timer: settlement must not be mistaken
  // for a stall - nothing flushes and everything coalesces.
  ws.onmessage({ data: h.enc.encode("settle-a").buffer });
  await settle();
  ws.onmessage({ data: h.enc.encode("settle-b").buffer });
  await settle();
  ws.onmessage({ data: h.enc.encode("settle-c").buffer });
  await settle();
  assert.deepEqual(h.writes, [], "settled reads cut nothing: no stall judgement without a timer fire");
  h.fireTimers(0); // one stall checkpoint for the parked read
  await settle(2);
  assert.equal(h.writes.length, 1, "the three settled reads coalesced into ONE write");
  assert.equal(h.writes[0], "settle-asettle-bsettle-c", "records in stream order");
  assert.equal(h.session.ttyOffset, 100 + 8 + 8 + 8, "cursor follows every record exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drained");
});

// ---------------------------------------------------------------------------
// issue #154 round 7 (in-flight flush gate): a steady flush is enqueued
// ONLY while the write chain is idle. While a callback is pending, reads
// keep accumulating into the current batch; once the batch reaches the
// 64KiB cap with the chain still busy, reading pauses until the chain
// drains. Pending-write therefore stays bounded to the in-flight batch
// plus one capped batch, instead of growing without bound behind a slow
// callback (the Phase B exit-burst backlog reset).
// ---------------------------------------------------------------------------

test("issue #154 round 7 (a): chain busy - reads keep accumulating, flush is deferred until the callback completes", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("first").buffer });
  await settle();
  await advanceQuiet(h, 2); // stall flush enqueues the first batch, callback held
  assert.deepEqual(h.writes, ["first"], "first batch handed to xterm, callback held");
  assert.equal(h.term._held.length, 1, "one callback pending");
  const reads0 = h.counters.readStarts;
  // Feed more frames, each with a stall checkpoint while the chain is busy:
  // the stall judgement must defer, not enqueue a second flush.
  for (const s of ["aa", "bb", "cc"]) {
    ws.onmessage({ data: h.enc.encode(s).buffer });
    await settle(1);
    h.fireTimers(0);
    await settle(2);
    assert.deepEqual(h.writes, ["first"], "no second write issued while the callback is held");
  }
  assert.ok(h.counters.readStarts > reads0, "read loop continued while the callback was held");
  assert.equal(h.session.ttyBacklogBytes, 5 + 2 + 2 + 2,
    "in-flight batch plus the accumulating batch, both pending-write");
  assert.equal(h.session.ttyOffset, 100, "no accounting before any callback");
  // Release the held callback: the deferred flush now enqueues the
  // accumulated batch as ONE write.
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.deepEqual(h.writes, ["first", "aabbcc"], "accumulated batch flushed as one write after the chain drained");
  assert.equal(h.term._held.length, 1, "the second write's callback is held");
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog drains only at the callbacks");
  assert.equal(h.session.ttyOffset, 100 + 5 + 6, "every record accounted exactly once");
});

test("issue #154 round 7 (b): batch at the cap with the chain busy pauses reading; chain drain resumes and flushes", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("first").buffer });
  await settle();
  await advanceQuiet(h, 2); // first batch flushed, callback held
  assert.deepEqual(h.writes, ["first"]);
  const readsBeforeBurst = h.counters.readStarts;
  const frame = "x".repeat(1000);
  for (let i = 0; i < 66; i++) ws.onmessage({ data: h.enc.encode(frame).buffer });
  await settle(1);
  await advanceQuiet(h, 80);
  // The 66th chunk reaches the 64KiB cap with the chain still busy: reading
  // pauses instead of issuing the next read, and the capped batch is held
  // (not enqueued behind the chain).
  assert.equal(h.counters.readStarts, readsBeforeBurst + 65,
    "readStarts froze at the cap while the chain was busy");
  assert.deepEqual(h.writes, ["first"], "capped batch not issued while the chain was busy");
  assert.equal(h.session.ttyBacklogBytes, 5 + 66000, "in-flight batch plus the capped batch");
  // Feeding more while paused queues frames in the DS without any new read.
  for (let i = 0; i < 5; i++) ws.onmessage({ data: h.enc.encode(frame).buffer });
  await settle(2);
  assert.equal(h.counters.readStarts, readsBeforeBurst + 65, "still paused: extra frames sit unread in the DS queue");
  // Release the chain: the capped batch flushes, reading resumes, and the
  // queued frames paint as a following batch.
  h.term._held.splice(0).forEach((cb) => cb());
  h.term._hold = false;
  await settle(3);
  const painted = await drainPainted(h, 5 + 66000 + 5000);
  assert.equal(painted, 5 + 66000 + 5000, "all delivered bytes painted");
  assert.equal(h.writes.length, 3, "first batch, capped batch, then the resumed tail");
  assert.equal(h.writes[1].length, 66000, "cap batch flushed on chain drain");
  assert.equal(h.writes[2].length, 5000, "resumed reads painted after the flush");
  assert.equal(h.session.ttyOffset, 100 + 5 + 66000 + 5000, "every record accounted exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog fully drained");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight throughout");
});

test("issue #154 round 7 (c): burst faster than chain drain keeps the backlog peak bounded (in-flight + one capped batch)", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(100);
  h.closingSync(100);
  h.term._hold = true; // the write chain drains only when the test releases it
  ws.onmessage({ data: h.enc.encode("first").buffer });
  await settle();
  await advanceQuiet(h, 2);
  assert.deepEqual(h.writes, ["first"]);
  const frame = "x".repeat(1000);
  const totalFrames = 300;
  let peakBacklog = h.session.ttyBacklogBytes;
  for (let i = 0; i < totalFrames; i++) {
    ws.onmessage({ data: h.enc.encode(frame).buffer });
    await settle(1);
    if (h.session.ttyBacklogBytes > peakBacklog) peakBacklog = h.session.ttyBacklogBytes;
  }
  // 300KiB delivered while the chain is stuck: without the gate every
  // batch would enqueue behind the held callback and the backlog would
  // grow toward the full 300KiB (and, at production scale, past the 2MB
  // guard). The gate bounds it to the in-flight batch (here the 5-byte
  // first batch, held) plus one capped accumulated batch (66000): at
  // most two 64KiB batches plus one chunk of overshoot, far below the
  // delivered total.
  assert.ok(peakBacklog >= 66000 && peakBacklog <= 140000,
    "backlog peak bounded to in-flight + one capped batch (peak=" + peakBacklog + ")");
  assert.ok(!h.statusLines.some((m) => m.startsWith("stream reset")), "no backlog reset tripped");
  assert.deepEqual(h.writes, ["first"], "no further write issued while the chain was busy");
  // Release and drain: everything delivered still paints, exactly once.
  h.term._held.splice(0).forEach((cb) => cb());
  h.term._hold = false;
  const painted = await drainPainted(h, 5 + totalFrames * 1000);
  assert.equal(painted, 5 + totalFrames * 1000, "the whole burst paints after the chain drains");
  assert.equal(h.session.ttyBacklogBytes, 0, "backlog fully drained");
  assert.equal(h.session.ttyOffset, 100 + 5 + totalFrames * 1000, "every record accounted exactly once");
  assert.equal(h.counters.maxReadInFlight, 1, "single read in flight throughout");
  assert.equal(h.counters.readerCancels, 0, "the reader was never cancelled");
});

// ---------------------------------------------------------------------------
// PR #173 review fixes (8f0977c): three drain / ownership-shadow defects.
// A: post-append confirmation returned the old `flushing` chain, ignoring
//    the batch the just-appended record joined.
// B: the synchronous empty-chain confirmation fired before rec.settled's
//    .then microtask, confirming over a synchronously-dequeued read.
// C: ownedToks only pushed and ownedFront only advanced - history was
//    strongly retained forever.
// ---------------------------------------------------------------------------

test("issue #154 review fix A: same-task healthy B then write fatal - B chains after held A and reset waits for B's callback", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("A").buffer });
  await settle();
  h.fireTimers(0); // stall flush: A handed to xterm, callback held
  await settle(2);
  assert.deepEqual(h.writes, ["A"], "A is in its held write callback");
  assert.equal(h.term._held.length, 1);
  // One synchronous task: healthy B first, then a write-rejecting frame.
  // No settle() between the two feeds.
  ws.onmessage({ data: h.enc.encode("B").buffer });
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer });
  await settle(3); // pump appends B and registers the drain; A still held
  assert.equal(h.getResetEntry(), null, "no reset while A's callback is held");
  // Release each serial-chain callback as it appears (A, then B): the
  // reset must stay gated until B's own callback completes.
  for (let i = 0; i < 4 && !h.getResetEntry(); i++) {
    h.term._held.splice(0).forEach((cb) => cb());
    await settle(3);
  }
  const entry = h.getResetEntry();
  assert.ok(entry, "the reset lands after the whole A+B chain");
  assert.deepEqual(h.writes, ["A", "B"],
    "B - appended after A's flush - paints as the next serial write before reset");
  assert.equal(entry.writes, 2, "reset entry sees both healthy writes");
  assert.equal(entry.offset, 2, "A and B both accounted at reset entry");
  assert.equal(entry.backlog, 1, "only the rejected X frame's wire byte stays counted");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "exactly one visible reset");
  assert.equal(h.counters.maxReadInFlight, 1, "never a second concurrent read");
  assert.equal(h.counters.readerCancels, 0, "the reader was never cancelled");
});

test("issue #154 review fix B: a synchronously-dequeued but unsettled read appends + flushes before reset", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  h.term._hold = true;
  ws.onmessage({ data: h.enc.encode("A").buffer });
  await settle();
  h.fireTimers(0);
  await settle(2);
  assert.deepEqual(h.writes, ["A"], "A handed to xterm, callback held");
  // B appends into a batch while A's chain is busy; the batch then ages
  // past the 50ms ceiling, so the loop-top gate pauses reading on the
  // busy chain and the next frame (C) joins the same held batch.
  ws.onmessage({ data: h.enc.encode("B").buffer });
  await settle(2);
  h.advance(60); // age gate: B's batch is now 60ms old
  ws.onmessage({ data: h.enc.encode("C").buffer });
  await settle(3);
  assert.deepEqual(h.writes, ["A"], "BC stays in the batch behind A's held chain");
  // D is fed while reading is paused: its chunk sits in the DS queue,
  // unread. The next frame's write rejects (the first fatal).
  const readsBeforeD = h.counters.readStarts;
  ws.onmessage({ data: h.enc.encode("D").buffer });
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer });
  await settle(2);
  assert.equal(h.counters.readStarts, readsBeforeD,
    "reading paused by the age gate: D is still only in the DS queue");
  assert.equal(h.getResetEntry(), null, "no reset while A's callback is held");
  // Release A: the drain flushes BC onto the serial chain (held callback).
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  assert.deepEqual(h.writes, ["A", "BC"], "BC paints as one batch after A");
  assert.equal(h.term._held.length, 1, "BC's callback is held");
  assert.equal(h.getResetEntry(), null, "no reset while BC's callback is held");
  // Release BC: reading resumes, D is taken from the DS queue, appended
  // and flushed (held callback) before any reset can fire.
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(4);
  assert.deepEqual(h.writes, ["A", "BC", "D"], "D appended and flushed after BC");
  assert.equal(h.writes.join(""), "ABCD", "all four healthy bytes painted");
  assert.equal(h.term._held.length, 1, "D's callback is held");
  assert.equal(h.session.ttyOffset, 3, "D not accounted before its callback");
  assert.equal(h.getResetEntry(), null, "no reset while D's callback is held");
  // Release D: only now does the reset run, with D accounted.
  h.term._held.splice(0).forEach((cb) => cb());
  await settle(3);
  const entry = h.getResetEntry();
  assert.ok(entry, "reset lands after D's callback");
  assert.equal(entry.writes, 3, "reset entry sees A, BC and D");
  assert.equal(entry.offset, 4, "D accounted at reset entry (old code reset at 3)");
  assert.equal(entry.backlog, 1, "only the rejected X frame's wire byte stays counted");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "exactly one visible reset");
  assert.equal(h.counters.maxReadInFlight, 1, "never a second concurrent read");
  assert.equal(h.counters.readerCancels, 0, "the reader was never cancelled");
});

test("issue #154 review fix B control: a genuinely parked read with no healthy batch confirms the empty chain without a quiet timer", async () => {
  const h = consumeHarness();
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0);
  h.closingSync(0);
  ws.onmessage({ data: h.enc.encode("ok").buffer });
  await settle();
  h.fireTimers(0); // flush the healthy frame; the pump then parks on a read
  await settle(3);
  assert.deepEqual(h.writes, ["ok"]);
  assert.equal(h.session.ttyOffset, 2);
  h.registry.writeReject = true;
  ws.onmessage({ data: h.enc.encode("X").buffer }); // write fatal, parked read
  // No fireTimers(0) after the fatal: the drain must wake the parked
  // read's wait and confirm the empty chain directly - no deadlock and
  // no reliance on a quiet timer.
  await settle(4);
  const entry = h.getResetEntry();
  assert.ok(entry, "empty-chain drain confirmed promptly (no timer fired)");
  assert.equal(entry.writes, 1, "only the healthy prefix painted");
  assert.equal(entry.offset, 2, "healthy prefix accounted at reset entry");
  assert.equal(entry.backlog, 1, "only the rejected X frame's wire byte stays counted");
  assert.equal(h.statusLines.filter((s) => s.startsWith("stream reset")).length, 1,
    "exactly one visible reset");
  assert.equal(h.counters.maxReadInFlight, 1);
  assert.equal(h.counters.readerCancels, 0);
});

test("issue #154 review fix C: owned shadow physical retention stays bounded across many frames and a replay->live boundary", async () => {
  const ownedSnapshots = [];
  const h = consumeHarness({ ownedProbe: (s) => ownedSnapshots.push({ ...s }) });
  h.connect();
  const ws = h.toReady({ compress: true });
  h.startSync(0); // replay: no closing sync yet
  // 80 isolated one-byte replay frames, each drained at its quiet point.
  for (let i = 0; i < 80; i++) {
    ws.onmessage({ data: h.enc.encode("r").buffer });
    await settle();
    h.fireTimers(0);
    await settle();
    assert.equal(h.writes.length, i + 1, "replay frame " + i + " painted");
  }
  assert.equal(h.session.ttyOffset, 80, "replay bytes advanced from the start-sync base");
  assert.equal(h.session.ttyBacklogBytes, 0);
  const dropsBefore = ownedSnapshots.some((s, i) => i > 0 && s.front < ownedSnapshots[i - 1].front);
  assert.ok(dropsBefore, "owned shadow compacted at least once before the sync boundary");
  // Hard boundary after a compaction: the replay frame appends first
  // (its token is captured live=false at feed), then the closing sync
  // lands, then live frames feed (captured live=true). The ownership
  // head walks to the live token as appends land (the documented
  // one-frame head lag), so the boundary cut fires as soon as a live
  // head is seen: the boundary frames must NOT all coalesce into one
  // write, and paint-time accounting must still close the replay
  // record and advance only the live records.
  const writesBeforeBoundary = h.writes.length;
  ws.onmessage({ data: h.enc.encode("replay-1").buffer });
  await settle(2);
  h.closingSync(9000);
  for (const s of ["live-1", "live-2", "live-3", "live-4"]) {
    ws.onmessage({ data: h.enc.encode(s).buffer });
    await settle();
  }
  await advanceQuiet(h, 3);
  assert.ok(h.writes.length - writesBeforeBoundary >= 2,
    "hard flush across the closing sync, even after compaction (writes=" +
      JSON.stringify(h.writes.slice(writesBeforeBoundary)) + ")");
  assert.ok(h.writes.join("").includes("replay-1"), "replay frame still painted");
  // Paint-time head lag (documented W9 residual) can attribute at most
  // one live frame's tail to a replay head, so the cursor may run at
  // most one live frame (6B) SHORT - it must never OVERSHOOT the live
  // total, and the replay frame must never advance it.
  const boundaryOffset = h.session.ttyOffset;
  assert.ok(boundaryOffset >= 9000 + 18 && boundaryOffset <= 9000 + 24,
    "boundary cursor within the one-frame head-lag bound (offset=" + boundaryOffset + ")");
  assert.equal(h.session.ttyBacklogBytes, 0);
  // 80 more isolated one-byte live frames.
  const writesBeforeLive = h.writes.length;
  for (let i = 0; i < 80; i++) {
    ws.onmessage({ data: h.enc.encode("l").buffer });
    await settle();
    h.fireTimers(0);
    await settle();
    assert.equal(h.writes.length, writesBeforeLive + i + 1, "live frame " + i + " painted");
  }
  assert.equal(h.session.ttyOffset, boundaryOffset + 80,
    "once the head has caught up, every live record accounted exactly once");
  assert.equal(h.session.ttyBacklogBytes, 0);
  assert.equal(h.session.ttyDecompressor.frameLedger.length, 1,
    "the real ledger still consumes at paint time (last token remains)");
  // Physical retention - not just the active suffix: the probe reports
  // ownedToks.length itself at each append entry. On the uncompacted
  // shadow it would reach the total frame count (162); bounded here.
  const maxLen = Math.max(...ownedSnapshots.map((s) => s.length));
  assert.ok(maxLen <= 64,
    "physical ownedToks length bounded (max=" + maxLen + ") despite 162 frames");
  assert.ok(maxLen < 162, "physical retention does not grow with total history");
  let drops = 0;
  for (let i = 1; i < ownedSnapshots.length; i++) {
    if (ownedSnapshots[i].front < ownedSnapshots[i - 1].front) drops++;
  }
  assert.ok(drops >= 2, "multiple compaction cycles observed (drops=" + drops + ")");
  assert.equal(h.counters.maxReadInFlight, 1);
  assert.equal(h.counters.readerCancels, 0);
});
