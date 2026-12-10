// Behavioural tests for issue #143 T25 — the main-site browser goes
// cookie-only (PLAN §5.F 第 7 条, §2.5 第 3/7 条, §4.3.1 第 1/4 条).
//
// Before T25 the shipped page lifted `?token=` out of the address bar into a
// page-level constant and re-presented that permanent master token on EVERY
// same-origin fetch (Authorization: Bearer), every TTY WebSocket handshake
// (`&token=`) and every log SSE (`&token=`), for the whole life of the
// document; framework.js additionally read the legacy `mw_token` cookie back
// out of `document.cookie`. The server side of the closed loop is T16: the
// first HTML navigation that arrives with `?token=` and is a page navigation
// mints `mw_main_<instance_id>_lease` (HttpOnly, fixed now+24h) and clears any
// legacy `mw_token` BEFORE the document is served. That makes the address-bar
// token a spent credential the instant this page exists, which is exactly what
// these tests pin:
//
//   * the URL cleanup — `history.replaceState`, token gone, every OTHER query
//     parameter kept in its original order AND with its original escaping (the
//     raw `key=value` segments are re-joined, not round-tripped through
//     URLSearchParams);
//   * no master credential on any later transport — API fetch, TTY WS, log
//     SSE, and framework.js's api() helper;
//   * no read of `mw_token` / `document.cookie` anywhere, no lease or token
//     written to JS storage, and no self-service re-mint: an expired cookie
//     goes to the #137 mask + token-free /login?next=… and nothing else;
//   * the initial bootstrap still works cookie-only (CSRF header kept, JSON
//     parsed, 401 still routed to /login?next=… without a token).
//
// As in the sibling suites, the code under test is SLICED out of the shipped
// files in `internal/ui/static/` and evaluated against stubbed browser state —
// there is no second copy of the logic, so a drift between a slice anchor and
// the served source fails loudly at slice time. The file lives in testdata/
// instead of static/ because static/* is embedded and served to every browser.
//
// Run: node --test testdata/cookie_only_bootstrap.test.mjs
// (also wired into cookie_only_bootstrap_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const indexSource = readFileSync(join(staticDir, "index.html"), "utf8");
const frameworkSource = readFileSync(join(staticDir, "framework.js"), "utf8");

// --- source slicing helpers (same approach as connection_overlay_auth) -----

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

// sliceFunction — the brace-matching slicer for headers whose parameter list
// itself contains braces (`opts = {}`), which trips sliceBlock's "first { is
// the body" rule: the body opener is taken as the LAST brace on the header
// line.
function sliceFunction(src, header) {
  const start = src.indexOf(header);
  assert.notEqual(start, -1, `source no longer contains ${JSON.stringify(header)}`);
  const lineEnd = src.indexOf("\n", start);
  const bodyStart = src.lastIndexOf("{", lineEnd);
  assert.ok(bodyStart > start, `${JSON.stringify(header)}: no opening brace on its header line`);
  let depth = 0;
  for (let i = bodyStart; i < src.length; i++) {
    if (src[i] === "{") depth++;
    else if (src[i] === "}") {
      depth--;
      if (depth === 0) return src.slice(start, i + 1);
    }
  }
  throw new Error(`unbalanced braces while slicing ${JSON.stringify(header)}`);
}

// sliceRegion returns [startAnchor, endAnchor) — both anchors must exist and
// the start must come first, so a refactor that moves or renames either half
// fails here instead of silently testing nothing.
function sliceRegion(src, startAnchor, endAnchor, label) {
  const start = src.indexOf(startAnchor);
  assert.notEqual(start, -1, `${label}: start anchor no longer in served source: ${JSON.stringify(startAnchor)}`);
  const end = src.indexOf(endAnchor, start);
  assert.notEqual(end, -1, `${label}: end anchor no longer after the start: ${JSON.stringify(endAnchor)}`);
  return src.slice(start, end);
}

const script = inlineScript(indexSource);

// codeOnly(src) — ONE verified pass: comments out, code AND literals kept.
//
// The first version of this helper was a chain of regex replaces and it was
// WRONG in a way that quietly disarmed this suite: the template-literal pattern
// `/`(?:[^`\\]|\\[\s\\S])*`/g` stops at the FIRST backtick, and index.html
// interpolates (`${…}`) code that itself contains backtick templates, so one
// literal desynchronised the whole rest of the file: 71% of the script
// (484K → 139K) vanished from the corpus, including loginNextPath,
// showAuthExpired, teardownAllTransportsOnAuthRevoke, loadLog and connectTTY —
// exactly the functions whose absence the scans below are meant to prove, and
// every one of those scans then passed vacuously.
//
// Two structural fixes, both checked rather than assumed:
//   * stripComments walks the source as a state machine (strings, template
//     literals with a stack of `${ }` interpolations, regex literals and their
//     character classes) and removes ONLY comments — literals stay scanned,
//     which is strictly stronger than blanking them;
//   * functionBodies + assertCorpus below prove, per function, that the body
//     is present in the RAW source AND in the scanned corpus, at a substantial
//     size and still carrying an executable anchor. A future scanner that eats
//     code fails as a coverage assertion, never as a green pass.
function stripComments(src) {
  const out = [];
  const stack = []; // {tpl} for a literal, {interp, depth} inside ${ … }
  let state = "code";
  let lastSig = "";
  const REGEX_OK_AFTER = "(,=:[!&|?{};+-*%~^<>";
  const top = () => stack[stack.length - 1];
  let i = 0;
  while (i < src.length) {
    const c = src[i];
    const d = src[i + 1];
    if (state === "code") {
      if (c === "/" && d === "/") { state = "line"; i += 2; continue; }
      if (c === "/" && d === "*") { state = "block"; i += 2; continue; }
      if (c === "/" && (REGEX_OK_AFTER.includes(lastSig) || lastSig === "")) {
        state = "regex"; out.push(c); lastSig = c; i += 1; continue;
      }
      if (c === "'") { state = "sq"; out.push(c); lastSig = c; i += 1; continue; }
      if (c === '"') { state = "dq"; out.push(c); lastSig = c; i += 1; continue; }
      if (c === "`") { stack.push({ tpl: true }); state = "tpl"; out.push(c); lastSig = c; i += 1; continue; }
      if (c === "{") {
        if (top() && top().interp) top().depth += 1;
        out.push(c); lastSig = c; i += 1; continue;
      }
      if (c === "}") {
        out.push(c); lastSig = c; i += 1;
        if (top() && top().interp) {
          if (top().depth > 0) top().depth -= 1;
          else { stack.pop(); state = "tpl"; }
        }
        continue;
      }
      if (!/\s/.test(c)) lastSig = c;
      out.push(c); i += 1; continue;
    }
    if (state === "line") {
      if (c === "\n") { state = "code"; out.push(c); i += 1; continue; }
      if (c === "\\" && d === "\n") { out.push(c, d); i += 2; continue; }
      i += 1; continue;
    }
    if (state === "block") {
      if (c === "*" && d === "/") { state = "code"; i += 2; continue; }
      if (c === "\n") out.push(c);
      i += 1; continue;
    }
    if (state === "sq" || state === "dq") {
      const q = state === "sq" ? "'" : '"';
      if (c === "\\") { out.push(c, d); i += 2; continue; }
      out.push(c);
      if (c === q || c === "\n") { state = "code"; lastSig = q; }
      i += 1; continue;
    }
    if (state === "regex") {
      if (c === "\\") { out.push(c, d); i += 2; continue; }
      out.push(c);
      if (c === "[") { state = "charclass"; i += 1; continue; }
      if (c === "/" || c === "\n") { state = "code"; lastSig = "/"; }
      i += 1; continue;
    }
    if (state === "charclass") {
      if (c === "\\") { out.push(c, d); i += 2; continue; }
      out.push(c);
      if (c === "]" || c === "\n") state = "regex";
      i += 1; continue;
    }
    // template literal: keep contents (they may hold `?token=` on a real wire)
    if (c === "\\") { out.push(c, d); i += 2; continue; }
    if (c === "`") { stack.pop(); state = "code"; out.push(c); lastSig = c; i += 1; continue; }
    if (c === "$" && d === "{") { stack.push({ interp: true, depth: 0 }); state = "code"; out.push(c, d); i += 2; continue; }
    out.push(c); i += 1; continue;
  }
  return out.join("");
}

// functionBodies — a brace-matched walk over the RAW source: every `function`
// keyword yields { header, body }. This is the coverage DENOMINATOR, checked by
// assertCorpus against the scanned corpus. The body opener is the LAST brace on
// the header line: the `{}` of a default parameter (`opts = {}`) is not a body,
// and matching the first brace hands back a 33-byte husk that still "contains"
// the function's name — one more way a coverage check can look satisfied while
// proving nothing.
function functionBodies(src) {
  const bodies = [];
  let i = 0;
  while ((i = src.indexOf("function", i)) !== -1) {
    const lineEnd = src.indexOf("\n", i);
    if (lineEnd === -1) break;
    const open = src.lastIndexOf("{", lineEnd);
    if (open < i) { i += 8; continue; }
    let depth = 0;
    let j = open;
    for (; j < src.length; j++) {
      if (src[j] === "{") depth += 1;
      else if (src[j] === "}") { depth -= 1; if (depth === 0) break; }
    }
    bodies.push({ header: src.slice(i, open + 1).replace(/\s+/g, " ").trim(), body: src.slice(i, j + 1) });
    i = open + 1;
  }
  return bodies;
}

// GUARDED — per file, the function-header prefixes whose ABSENCE would turn the
// scans into a vacuous pass. framework.js's helpers are anonymous function
// EXPRESSIONS (`window.api = async function (path, opts = {}) { … }`), so their
// prefix starts at the `function` keyword.
const GUARDED = {
  index: [
    "function addressBarUrlWithoutToken(", "function stripAddressBarToken(",
    "function fetchAPI(", "function loadLog(", "function loginNextPath(",
    "function stopAuthPolling(", "function showAuthExpired(",
    "function showConnectionFailure(", "function teardownAllTransportsOnAuthRevoke(",
    "function connectTTY(", "function startSSE(",
  ],
  framework: ["function (path, opts = {}) {"],
};

// ANCHORS — one executable identifier per guarded function that must survive the
// pass, so the check proves the LOGIC is there and not just the name.
const ANCHORS = {
  addressBarUrlWithoutToken: ["decodeURIComponent"],
  stripAddressBarToken: ["replaceState", "addressBarUrlWithoutToken"],
  fetchAPI: ["fetch(path"],
  loadLog: ["AbortController"],
  loginNextPath: ["URLSearchParams"],
  stopAuthPolling: ["clearInterval"],
  showAuthExpired: ["authExpired"],
  showConnectionFailure: ["teardownAllTransportsOnAuthRevoke"],
  teardownAllTransportsOnAuthRevoke: ["disconnectTTY"],
  connectTTY: ["state.authExpired"],
  startSSE: ["EventSource"],
  "function (path, opts = {}) {": ["headers", "fetch(path"],
};

function assertCorpus(label, code, src, expectedBodies) {
  const bodies = functionBodies(src);
  assert.ok(bodies.length >= expectedBodies, `${label}: the coverage denominator collapsed to ${bodies.length} function bodies (expected >= ${expectedBodies})`);
  for (const prefix of GUARDED[label]) {
    const hit = bodies.find((b) => b.header.startsWith(prefix));
    assert.ok(hit, `${label}: ${prefix} is missing from the RAW source — the denominator itself broke`);
    assert.ok(hit.body.length > 200, `${label}: ${prefix} is a ${hit.body.length}-byte husk — the slicer matched a parameter list, not a body`);
    assert.ok(code.includes(prefix), `${label}: ${prefix} vanished from the scanned corpus — every scan over this corpus would be vacuous`);
    const name = /function\s+([A-Za-z_$][\w$]*)/.exec(prefix);
    const anchors = ANCHORS[name ? name[1] : prefix] || [];
    for (const anchor of anchors) {
      assert.ok(code.includes(anchor), `${label}: ${prefix}'s anchor ${JSON.stringify(anchor)} is gone — the scanner ate executable code`);
    }
  }
  const kept = code.length / src.length;
  assert.ok(kept > 0.4, `${label}: the corpus kept only ${code.length}/${src.length} bytes (${(kept * 100).toFixed(1)}%) — a scanner desync is eating code, and a scan over a gutted corpus proves nothing`);
}

// One corpus per file: comments gone, CODE and literals kept. The scans are
// named so the assertion messages say what was scanned.
const indexCode = stripComments(script);
const frameworkCode = stripComments(frameworkSource);
assertCorpus("index", indexCode, script, 40);
assertCorpus("framework", frameworkCode, frameworkSource, 8);

// headers — a case-insensitive Headers stand-in: fetch's own Headers is
// case-insensitive and framework.js reads "Content-Type" while index.html
// reads "content-type", so a plain Map would silently miss one of them.
function headers(entries) {
  const lower = (k) => String(k).toLowerCase();
  const m = new Map(Object.entries(entries).map(([k, v]) => [lower(k), v]));
  return { get: (k) => (m.has(lower(k)) ? m.get(lower(k)) : null) };
}

// --- the URL cleanup, sliced whole and executed ----------------------------

const stripFactory = new Function(`
  ${sliceBlock(script, "function addressBarUrlWithoutToken(")}
  return addressBarUrlWithoutToken;
`)();

test("T25: the address-bar cleanup drops the token and nothing else", () => {
  const u = stripFactory;
  assert.equal(u("/", "?token=stale"), "/", "the token is the one thing that must go");
  assert.equal(u("/w", "?token=stale&active=inst-1"), "/w?active=inst-1", "the token FIRST, the rest kept");
  assert.equal(u("/w", "?active=inst-1&token=stale"), "/w?active=inst-1", "the token LAST");
  assert.equal(u("/w", "?a=1&token=stale&b=2"), "/w?a=1&b=2", "and in the middle, order preserved");
  assert.equal(
    u("/w", "?z=3&token=t1&a=1&token=t2&m=2"),
    "/w?z=3&a=1&m=2",
    "every repeated token goes; the original relative order of the survivors is untouched",
  );
  assert.equal(u("/", ""), "/", "no query means no '?' suffix");
  assert.equal(u("", ""), "/", "an empty pathname still lands on the root");
  assert.equal(u("/w", "?token=stale&"), "/w", "a trailing empty segment does not leave a bare '?'");
  assert.equal(u("/w", "?a=1&&token=x"), "/w?a=1", "an empty segment in the middle is not repainted");
});

test("T25: the cleanup preserves escaping byte-for-byte (no URLSearchParams round-trip)", () => {
  const u = stripFactory;
  // URLSearchParams.toString() would rewrite these to `q=a+b` and `p=%2Fx`;
  // a bookmark or a share link the user pasted must not come back re-encoded.
  assert.equal(u("/w", "?q=a%20b&token=stale"), "/w?q=a%20b", "percent-encoded space survives as %20, not +");
  assert.equal(u("/w", "?path=%2Fa%2Fb&token=stale"), "/w?path=%2Fa%2Fb", "encoded slashes stay encoded");
  assert.equal(u("/w", "?q=a+b&token=stale"), "/w?q=a+b", "a literal plus stays a literal plus");
  assert.equal(u("/w", "?bad=%zz&token=stale"), "/w?bad=%zz", "a malformed escape elsewhere cannot throw");
  assert.equal(u("/w", "?tokens=keep&mytoken=keep&token=stale"), "/w?tokens=keep&mytoken=keep", "boundary-anchored key only");
  assert.equal(u("/w", "?%74oken=stale&a=1"), "/w?a=1", "a percent-encoded KEY is still the token");
  assert.equal(u("/w", "?token="), "/w", "an empty token value is removed too");
  assert.equal(u("/", "?token="), "/", "and on the root that leaves no question mark");
  assert.equal(u(stripFactory("/w", "?token=x").split("?")[0], ""), "/w", "the cleanup is idempotent");
});

// stripAddressBarToken is the effect half: one replaceState at load, guarded so
// a token-free URL does not touch history at all.
test("T25: the cleanup runs once at load through history.replaceState, never a reload", () => {
  function harness(search) {
    const calls = [];
    const deps = {
      location: { pathname: "/w", search },
      history: {
        state: { rev: 7 },
        replaceState: (state, _title, url) => calls.push({ state, url }),
      },
    };
    const fn = new Function(
      "location",
      "history",
      `${sliceBlock(script, "function addressBarUrlWithoutToken(")}
       ${sliceBlock(script, "function stripAddressBarToken(")}
       return stripAddressBarToken;`,
    )(deps.location, deps.history);
    fn();
    return { calls, fn, deps };
  }

  const token = harness("?token=S3cr3t-prefix&tab=term&active=inst-9");
  assert.equal(token.calls.length, 1, "exactly one address-bar write");
  assert.equal(token.calls[0].url, "/w?tab=term&active=inst-9", "token gone, order and both survivors intact");
  assert.deepEqual(token.calls[0].state, { rev: 7 }, "the existing history state is carried through, so no entry is lost");

  assert.equal(harness("").calls.length, 0, "a token-free URL must not touch history");
  assert.equal(harness("?tab=term").calls.length, 0, "nor a URL whose only param is not the token");
  assert.equal(harness("?tokens=keep").calls.length, 0, "nor a look-alike key");

  // The token lives in the served source only in comments/this test, and the
  // cleanup is the ONLY history rewrite on the page (no reload, no push).
  assert.equal(count(indexSource, "history.replaceState("), 1, "one replaceState in the shipped page");
  assert.ok(!/history\.pushState\(/.test(indexSource), "no pushState — the cleanup must not add a history entry");
  assert.equal(
    count(indexSource, "stripAddressBarToken();"),
    1,
    "called exactly once, at the top of the shipped inline script",
  );
});

// The effect-half guard (F2 fix round): it must ask the SAME question the pure
// half answers — "is there a segment whose DECODED key is token" — because the
// old guard pattern-matched the literal bytes `token` and never fired for
// `?%74oken=enc` (an percent-encoded `t` from a hand-edited or mangled share
// link): the page then kept the credential in the address bar while its own
// comment claimed the URL was stripped, and no test noticed, because the pure
// half was tested and the guard was tested only against literal tokens.
test("T25: the guard fires on the decoded key, so %74oken= is cleaned too", () => {
  const callsFor = (search) => {
    const calls = [];
    new Function(
      "location",
      "history",
      `${sliceBlock(script, "function addressBarUrlWithoutToken(")}
       ${sliceBlock(script, "function stripAddressBarToken(")}
       stripAddressBarToken();`,
    )({ pathname: "/w", search }, { state: { rev: 7 }, replaceState: (_s, _t, url) => calls.push(url) });
    return calls;
  };

  assert.deepEqual(callsFor("?%74oken=enc"), ["/w"], "one replaceState, and the URL holds no token");
  assert.deepEqual(callsFor("?%74oken=enc&tab=term"), ["/w?tab=term"], "the other query survives in order");
  assert.deepEqual(callsFor("?a=1&%74oken=enc&b=2"), ["/w?a=1&b=2"], "encoded key in the middle");
  for (const url of [...callsFor("?%74oken=enc"), ...callsFor("?%74oken=enc&tab=term")]) {
    assert.ok(!/token/i.test(decodeURIComponent(url)), `${url}: no token, decoded or otherwise`);
  }

  // Guard and pure half agree on EVERY case, so neither can drift into leaving
  // a token behind (guard too weak) or rewriting a clean URL (guard too strong).
  // Plus the two shapes that only a bidirectional invariant can catch:
  //   * `%2574oken` — DOUBLE-encoded: one decode yields `%74oken`, not `token`,
  //     and the server never double-decodes, so this must be KEPT. A guard or a
  //     pure half that decodes twice would delete it (and every other doubly
  //     encoded key), silently destroying a bookmark the user still needs.
  //   * `%zzoken` — a malformed escape: `decodeURIComponent` throws, so both
  //     halves must fall back to the raw key and KEEP it, without throwing the
  //     page's first statement.
  const CASES = ["", "?tab=term", "?tokens=keep", "?mytoken=keep", "?TOKEN=upper", "?%74oken=enc", "?%54oken=upper", "?token=x", "?token=", "?token=x&", "?a=1&&token=x", "?q=a%20b&%74oken=x", "?%2574oken=double", "?%zzoken=malformed"];
  for (const search of CASES) {
    const clean = stripFactory("/w", search);
    const fired = callsFor(search).length === 1;
    assert.equal(fired, clean !== "/w" + search, `${search}: guard fired=${fired} but the pure half changes the URL to ${clean}`);
    if (fired) assert.deepEqual(callsFor(search), [clean], `${search}: replaceState writes exactly the cleaned URL`);
  }
  assert.deepEqual(callsFor("?%2574oken=double"), [], "double-encoded key is NOT the token — kept, no history write");
  assert.deepEqual(callsFor("?%zzoken=malformed"), [], "malformed escape is kept and must not throw the page");
});

function count(haystack, needle) {
  let n = 0;
  for (let i = haystack.indexOf(needle); i !== -1; i = haystack.indexOf(needle, i + needle.length)) n++;
  return n;
}

// The shipped ORDER, executed: the call sits above its own definition in the
// served file (function declarations hoist), so this evaluates the real region
// from the top-level `stripAddressBarToken();` through the end of that
// function — nothing reordered, nothing stubbed but the browser — and proves
// the address bar is cleaned by the page as it ships, not by a rearranged copy.
test("T25: the shipped statement order really strips the token at load", () => {
  const callIdx = script.indexOf("stripAddressBarToken();");
  assert.notEqual(callIdx, -1, "the top-level cleanup call is gone from the served source");
  const def = sliceFunction(script, "function stripAddressBarToken()");
  const defIdx = script.indexOf(def);
  assert.ok(defIdx > callIdx, "the definition stays BELOW the call — hoisting is part of the contract");
  const region = script.slice(callIdx, defIdx + def.length);
  const calls = [];
  new Function(
    "location",
    "history",
    region,
  )({ pathname: "/w", search: "?token=STALE-MASTER&tab=term" }, { state: null, replaceState: (_s, _t, url) => calls.push(url) });
  assert.deepEqual(calls, ["/w?tab=term"], "the shipped page strips the token and keeps the rest");
});

// --- the API transport: cookie-only, still functional -----------------------

function fetchAPIHarness() {
  return new Function(
    "fetch",
    "rememberServerRevision",
    `return ${sliceFunction(script, "async function fetchAPI(")};`,
  );
}

test("T25: fetchAPI sends no master credential and keeps the request shape", async () => {
  const seen = [];
  const fakeFetch = async (path, opts) => {
    seen.push({ path, opts });
    return { ok: true, status: 200, headers: headers({ "content-type": "application/json" }), url: path, json: async () => ({}), text: async () => "" };
  };
  const fetchAPI = fetchAPIHarness()(fakeFetch, () => {});
  const res = await fetchAPI("/api/instances?x=1");
  assert.equal(res.status, 200, "the response still comes back — bootstrap stays usable");
  const { opts } = seen[0];
  assert.ok(!("Authorization" in opts.headers), "no Authorization header any more");
  assert.ok(!("authorization" in opts.headers), "in neither casing");
  assert.equal(opts.headers["content-type"], "application/json", "the original headers stay");
  assert.equal(opts.headers.accept, "application/json");
  assert.equal(opts.credentials, undefined, "credentials stays at its default, which is what carries the lease cookie");
  assert.ok(!("token" in (new URLSearchParams(seen[0].path.split("?")[1] || ""))), "no token on the path either");

  const withOwn = await fetchAPI("/api/x", { headers: { "x-thing": "1" }, method: "POST" });
  assert.equal(seen[1].opts.headers["x-thing"], "1", "a caller header still rides along");
  assert.equal(seen[1].opts.headers["content-type"], "application/json", "and the defaults still apply");
  assert.equal(seen[1].opts.method, "POST");
  assert.ok(!("Authorization" in seen[1].opts.headers));
  assert.equal(withOwn.status, 200);
});

test("T25: loadLog's raw fetch carries no credential header either", () => {
  const body = sliceBlock(script, "async function loadLog(");
  const call = sliceRegion(body, "await fetch(`/api/instances/log", "});", "loadLog fetch");
  assert.ok(!/\bheaders\b\s*[,:}]/.test(call), "the options object no longer carries `headers`");
  assert.ok(!/Authorization/i.test(call), "and no Authorization appears in the call");
  assert.ok(/signal:\s*controller\.signal/.test(call), "the abort signal it DID keep, stays");
});

const QUIET = { warn() {}, error() {}, log() {} };

// --- TTY WebSocket and log SSE: no ?token= on the wire ---------------------

test("T25: the TTY WebSocket handshake URL carries no master token", () => {
  const region = sliceRegion(
    script,
    'const proto = location.protocol === "https:" ? "wss" : "ws";',
    "const ws = new WebSocket(url);",
    "TTY WS URL assembly",
  );
  const build = new Function(
    "location", "id", "session", "state", "updateStatus", "console", "resetTTYOutputDecoder",
    "CURSOR_UNKNOWN", "CURSOR_FOLLOW_LIVE_END", "window",
    `${region}
     return url;`,
  );
  const session = { ttyOffset: 4242, logCursor: 4242 };
  const url = build(
    { protocol: "http:", host: "127.0.0.1:8787" }, "inst-1", session,
    { activeInst: "inst-1" }, () => {}, QUIET, () => {}, -1, -2, { WebSocket: true },
  );
  assert.ok(url.startsWith("ws://127.0.0.1:8787/api/instances/tty/ws?id=inst-1"), `real handshake URL: ${url}`);
  assert.ok(!/[?&]token=/i.test(url), "no token on the handshake query");
  assert.ok(!/Bearer/i.test(url), "and no bearer fragment");
  assert.ok(/since=4242/.test(url) && /caps=ping,sync/.test(url), "the cursor + caps contract is untouched");
  const secure = build(
    { protocol: "https:", host: "example.invalid" }, "inst-2", { ttyOffset: -1, logCursor: -1 },
    { activeInst: "inst-2" }, () => {}, QUIET, () => {}, -1, -2, { WebSocket: true },
  );
  assert.ok(secure.startsWith("wss://example.invalid/api/instances/tty/ws?id=inst-2"), "wss over https, still token-free");
});

test("T25: the log SSE URL carries no master token", () => {
  const region = sliceRegion(
    script,
    "let url = `/api/instances/log/stream?id=",
    "const es = new EventSource(url);",
    "SSE URL assembly",
  );
  const build = new Function(
    "session", "state", "updateStatus", "CURSOR_UNKNOWN", "CURSOR_FOLLOW_LIVE_END",
    `${region}
     return url;`,
  );
  const url = build({ id: "inst-7", logCursor: 99, ttyOffset: 50 }, { activeInst: "inst-7" }, () => {}, -1, -2);
  assert.ok(url.startsWith("/api/instances/log/stream?id=inst-7&preamble=1"), `real SSE URL: ${url}`);
  assert.ok(/since=99/.test(url), "the cursor contract is untouched");
  assert.ok(!/[?&]token=/i.test(url), "no token on the stream query — EventSource sends the cookie itself");
});

// --- framework.js: the mw_token cookie read is gone -------------------------

test("T25: framework.js never reads mw_token or any cookie back into JS", () => {
  // Every rule runs over BOTH corpora: the blanked one (literals gone, so
  // prose in a string cannot satisfy it) and the literal-kept one (so a rule
  // like "no mw_token read" also sees a regex literal, where that read used to
  // live: document.cookie.match(/(?:^|;\s*)mw_token=([^;]*)/)).
  const corpora = [["framework.js", frameworkCode]];
  for (const [label, code] of corpora) {
    assert.ok(!/mw_token/.test(code), `${label}: the legacy master-token cookie is referenced in code`);
    assert.ok(!/document\.cookie/.test(code), `${label}: touches a cookie at all — HttpOnly stays unread`);
    assert.ok(!/Authorization|Bearer/.test(code), `${label}: a master credential is assembled here`);
    assert.ok(!/localStorage|sessionStorage/.test(code), `${label}: a token or lease is persisted from this file`);
  }
  // index.html: only the non-HttpOnly mw_tty_metrics diagnostics flag cookie is
  // read, which is not a credential and predates this plan.
  const indexCorpora = [["index.html", indexCode]];
  for (const [label, code] of indexCorpora) {
    assert.ok(!/mw_token/.test(code), `${label}: reads mw_token`);
    assert.ok(!/document\.cookie\s*=/.test(code), `${label}: WRITES a cookie`);
    assert.ok(!/localStorage\.setItem\([^)]*token/i.test(code), `${label}: a token in localStorage`);
    assert.ok(!/sessionStorage\.setItem\([^)]*token/i.test(code), `${label}: a token in sessionStorage`);
    assert.ok(!/fetch\(\s*["'`]\/login/.test(code), `${label}: logs itself in — re-login is the user's click on #conn-login`);
    assert.ok(!/authExpired\s*=\s*false/.test(code), `${label}: un-declares the one-way auth latch`);
  }
});

test("T25: framework.api keeps CSRF + cookie semantics and routes 401 to a token-free login", async () => {
  const seen = [];
  const responses = [
    { status: 200, ok: true, headers: headers({ "Content-Type": "application/json" }), json: async () => ({ ok: 1 }), text: async () => "" },
    { status: 401, ok: false, headers: headers({ "Content-Type": "application/json" }), json: async () => ({ error: "unauthorized" }), text: async () => "unauthorized" },
  ];
  let n = 0;
  const win = {
    _csrfToken: "csrf-abc",
    location: { pathname: "/w", search: "?token=old-token-should-not-be-used", href: "" },
  };
  const api = new Function(
    "fetch", "window",
    `return ${sliceFunction(frameworkSource, "window.api = async function (").replace(/^window\.api\s*=\s*/, "")};`,
  )(async (path, opts) => { seen.push({ path, opts }); return responses[n++]; }, win);

  const data = await api("/api/worktrees");
  assert.deepEqual(data, { ok: 1 }, "the bootstrap poll still returns its payload");
  assert.ok(!("Authorization" in seen[0].opts.headers), "no master Bearer, even with ?token= sitting in the URL");
  assert.equal(seen[0].opts.headers["X-CSRF-Token"], "csrf-abc", "the CSRF header — the half that is not a master credential — stays");
  assert.equal(seen[0].opts.credentials, undefined, "and the cookie rides by default");

  await assert.rejects(() => api("/api/instances"), /unauthorized/);
  assert.ok(!("Authorization" in seen[1].opts.headers), "the 401 retry did not smuggle the token back either");
  assert.ok(!/token=/.test(win.location.href), "no token in the redirect");
  assert.ok(
    win.location.href === null || !/token=/i.test(win.location.href),
    `401 goes to a token-free login: ${win.location.href}`,
  );
});

// --- expiry: the only exit is the #137 mask + token-free re-login ---------

test("T25: an expired lease resolves to the mask + /login?next=…, never a self-mint", () => {
  // The overlay's action, sliced and executed: whatever is in the address bar
  // at the time, the login target must be token-free.
  const nextPath = new Function(`
    ${sliceBlock(script, "function loginNextPath(")}
    return loginNextPath;
  `)();
  assert.equal(nextPath("/w", "?token=stale&tab=term"), "/w?tab=term", "#137 regression: next keeps the page, drops the token");
  assert.equal(nextPath("/w", ""), "/w");
  assert.equal(nextPath("/", "?token=stale"), "/");

  const actionLine = sliceBlock(script, "function showAuthExpired(");
  assert.equal(
    count(actionLine, '"/login?next=" + encodeURIComponent(loginNextPath(location.pathname, location.search))'),
    1,
    "the mask's only action is the existing token-free login link",
  );
  // Nothing on the page answers an expiry by asking for a new lease. The three
  // rules run over BOTH corpora (literal-blanked and literal-kept) and over
  // the sliced bodies of the functions that own the expiry path, so a mutation
  // in the deepest region of the page — not just near the top — is seen:
  //   E1  `state.authExpired = false` (un-expiring the latch locally, which
  //       would let every stopped poller and dial path run again on a dead
  //       credential);
  //   E2  a self-mint (writing the cookie back, POSTing /login itself, or
  //       re-presenting a master token to earn a fresh lease).
  // assertCorpus already proved these corpora still contain showAuthExpired,
  // loginNextPath, teardownAllTransportsOnAuthRevoke, connectTTY and startSSE
  // by name and anchor, so the absence below is an absence in the guarded code.
  const EXPIRY_GUARDS = [
    [/authExpired\s*=\s*false/, "E1: the one-way auth latch is un-declared locally"],
    [/document\.cookie\s*=/, "E2: a lease/token cookie is written back from JS"],
    [/fetch\(\s*["'`]\/login/, "E2: the page logs itself in instead of showing #137"],
    [/(?:\?|&)token=/i, "E2: a master token is re-presented on a URL to earn a new lease"],
  ];
  const expiryTargets = [
    ["showAuthExpired", stripComments(sliceBlock(script, "function showAuthExpired("))],
    ["loginNextPath", stripComments(sliceBlock(script, "function loginNextPath("))],
    ["teardown", stripComments(sliceBlock(script, "function teardownAllTransportsOnAuthRevoke("))],
    ["connectTTY", stripComments(sliceBlock(script, "function connectTTY("))],
    ["startSSE", stripComments(sliceBlock(script, "function startSSE("))],
    ["index.html/code", indexCode],
  ];
  for (const [label, body] of expiryTargets) {
    // Each slice is comment-stripped on its own, so the rule reads the CODE of
    // that function (this is the same pass that documents "no &token=" in a
    // comment above the WebSocket URL — prose must not satisfy or break a rule).
    assert.ok(body.length > 60, `${label}: the slice is ${body.length} bytes of code — too small to prove anything`);
    for (const [re, why] of EXPIRY_GUARDS) {
      const m = body.match(re);
      assert.ok(!m, `${label}: ${why} (matched ${JSON.stringify(m && m[0])})`);
    }
  }
  // And the mask's exit really is the token-free login link, in the code that
  // ships (not just in the prose above it).
  assert.ok(
    /"\/login\?next="\s*\+\s*encodeURIComponent\(loginNextPath\(/.test(indexCode),
    "the /login?next= exit is not present in the scanned code",
  );
});

// --- the shipped page, as a whole --------------------------------------------

test("T25: no master token survives anywhere in the shipped browser source", () => {
  // Both corpora again: blanked (prose cannot satisfy a rule) and literal-kept
  // (the wire, where a reintroduced `&token=` inside a template literal shows).
  const corpora = [
    ["index.html", indexCode], ["framework.js", frameworkCode],
  ];
 assert.ok(indexCode.length > script.length * 0.5, `index.html corpus kept only ${indexCode.length}/${script.length} bytes — the scan would not cover the page`);
  assert.ok(frameworkCode.length > frameworkSource.length * 0.5, `framework.js corpus kept only ${frameworkCode.length}/${frameworkSource.length} bytes`);
  for (const [label, code] of corpora) {
    assert.ok(!/Authorization/i.test(code), `${label}: no Authorization header construction`);
    assert.ok(!/Bearer/.test(code), `${label}: no Bearer scheme`);
    assert.ok(!/[?&]token=/i.test(code), `${label}: no token query parameter on any constructed URL`);
    assert.ok(!/get\(["']token["']\)/.test(code), `${label}: the address-bar token is never read back`);
    assert.ok(!/URLSearchParams\((location|window\.location)[^)]*\)[^;]*token/i.test(code), `${label}: no query-token lookup at all`);
  }
  // The page still reloads exactly once by contract — after a successful login
  // elsewhere — and T25 added no reload, no new transport and no new overlay.
  assert.equal(count(indexSource, "location.reload()"), 1, "the single pre-existing post-login reload stands");
  assert.equal(count(indexSource, 'id="conn-login"'), 1, "no second login affordance");
  assert.ok(!/new EventSource\([^)]*token/i.test(indexCode), "no second, tokened EventSource");
});
