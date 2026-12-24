// Behavioural tests for issue #178 (image file preview) front-end behaviour:
//
//   * raster extension classification (.png/.jpg/.jpeg/.gif/.webp/.bmp/.avif/.ico)
//     with SVG deliberately excluded, case-insensitively;
//   * raster files never request /api/worktree/file/diff on initial load
//     (default or ?tab=diff), hide #tab-diff and activate #tab-formatted,
//     while SVG keeps both tabs and defaults to diff;
//   * image/* responses are read with resp.blob() (not resp.text()) and
//     rendered as <img alt=fileName src=blob:…>, including SVG, whose bytes
//     never enter innerHTML;
//   * blob URL lifecycle: one create per render, revoke on replace, tab
//     switch, reload and pagehide, no double revoke, no URL for stale
//     (sequence-expired) responses;
//   * text/Markdown still go through resp.text() + the original
//     showFormatted path, and 413 still routes to showContentLoadError's
//     limit state.
//
// Evidence boundary: the pure-helper and showImagePreview /
// showContentLoadError tests slice functions from the shipped preview.html
// and the integration tests execute the real inline script in a vm with
// stub document/fetch/URL/Blob. Stubs can only prove call wiring and state
// transitions — they do NOT prove real browser image decoding or that a
// real browser keeps SVG scripts inert when loaded via <img>. Those need
// the sandbox browser pass (see docs/plans/issue178/evidence/).
//
// Run: node --test internal/ui/testdata/preview_image.test.mjs
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import vm from "node:vm";

const here = dirname(fileURLToPath(import.meta.url));
const previewSource = readFileSync(join(here, "..", "static", "preview.html"), "utf8");

function inlineScript(html) {
  const start = html.lastIndexOf("<script>");
  const end = html.indexOf("</script>", start);
  assert.ok(start > 0 && end > start, "could not locate preview.html inline <script>");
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

const script = inlineScript(previewSource);

// ---------------------------------------------------------------------------
// Minimal DOM stub. Records every innerHTML assignment so tests can assert
// that SVG payload bytes never reach innerHTML. Children are cleared on
// assignment, mirroring real DOM behaviour.
// ---------------------------------------------------------------------------
function makeElement(tag) {
  const el = {
    tagName: String(tag).toUpperCase(),
    children: [],
    listeners: {},
    attributes: {},
    style: {},
    className: "",
    textContent: "",
    scrollHeight: 0,
    parentNode: null,
    disabled: false,
    _innerHTML: "",
    _innerHTMLAssignments: [],
    classList: {
      _set: new Set(),
      add(c) { this._set.add(c); },
      remove(c) { this._set.delete(c); },
      contains(c) { return this._set.has(c); },
    },
    setAttribute(k, v) { this.attributes[k] = String(v); },
    getAttribute(k) { return k in this.attributes ? this.attributes[k] : null; },
    addEventListener(type, fn) { (this.listeners[type] ||= []).push(fn); },
    dispatch(type, event = {}) { (this.listeners[type] || []).forEach((f) => f(event)); },
    appendChild(child) { child.parentNode = el; el.children.push(child); return child; },
    removeChild(child) {
      const i = el.children.indexOf(child);
      if (i >= 0) el.children.splice(i, 1);
      if (child.parentNode === el) child.parentNode = null;
      return child;
    },
    querySelectorAll() { return []; },
  };
  Object.defineProperty(el, "innerHTML", {
    get() { return el._innerHTML; },
    set(v) {
      el._innerHTML = String(v);
      el.children = [];
      el._innerHTMLAssignments.push(String(v));
    },
  });
  return el;
}

function makeDocument() {
  const byId = {};
  const doc = {
    title: "",
    hidden: false,
    getElementById(id) {
      if (!byId[id]) byId[id] = makeElement("div");
      return byId[id];
    },
    createElement(tag) { return makeElement(tag); },
    createDocumentFragment() { return makeElement("#fragment"); },
    querySelectorAll(sel) {
      if (sel === "#tabs button") return [doc.getElementById("tab-diff"), doc.getElementById("tab-formatted")];
      return [];
    },
  };
  doc.getElementById("header");
  doc.getElementById("content");
  doc.getElementById("tab-diff").classList.add("active");
  doc.getElementById("tab-formatted");
  doc.getElementById("hljs-light-theme");
  doc.getElementById("hljs-dark-theme");
  return doc;
}

function makeWindow(search) {
  return {
    location: { search },
    _listeners: {},
    addEventListener(type, fn) { (this._listeners[type] ||= []).push(fn); },
    dispatch(type, event = {}) { (this._listeners[type] || []).forEach((f) => f(event)); },
    matchMedia() { return { matches: false, addEventListener() {} }; },
  };
}

function makeFakeURL(log) {
  let counter = 0;
  return class FakeURL {
    static createObjectURL(blob) {
      counter += 1;
      const url = `blob:fake-${counter}`;
      log.created.push({ url, blob });
      return url;
    }
    static revokeObjectURL(url) { log.revoked.push(url); }
  };
}

function makeResp({ ok = true, status = 200, headers = {}, text = "", blob = null } = {}) {
  const lower = {};
  for (const [k, v] of Object.entries(headers)) lower[k.toLowerCase()] = v;
  const resp = {
    ok, status, statusText: "stub status",
    headers: { get(name) { return lower[String(name).toLowerCase()] ?? null; } },
    _textCalls: 0, _blobCalls: 0,
    text() { resp._textCalls += 1; return Promise.resolve(text); },
    blob() { resp._blobCalls += 1; return Promise.resolve(blob); },
  };
  return resp;
}

function collect(root, pred, out = []) {
  if (pred(root)) out.push(root);
  for (const child of root.children || []) collect(child, pred, out);
  return out;
}
const findImages = (root) => collect(root, (el) => el.tagName === "IMG");
const allText = (root) => collect(root, (el) => typeof el.textContent === "string" && el.textContent)
  .map((el) => el.textContent).join("\n");

async function flush(times = 10) {
  for (let i = 0; i < times; i++) await new Promise((r) => setTimeout(r, 0));
}

// Execute the real inline script in a vm with stubbed surroundings.
// fetchHandler(url, callNumber) may return a resp or a promise of one.
async function runPreview(search, fetchHandler, { Worker } = {}) {
  const document = makeDocument();
  const window = makeWindow(search);
  const urlLog = { created: [], revoked: [] };
  const fetchCalls = [];
  const fetch = (url) => {
    fetchCalls.push(url);
    return Promise.resolve().then(() => fetchHandler(url, fetchCalls.length));
  };
  class FakeAbortController {
    constructor() { this.signal = { aborted: false }; }
    abort() { this.signal.aborted = true; }
  }
  const sandbox = {
    window, document, fetch,
    URL: makeFakeURL(urlLog),
    URLSearchParams,
    AbortController: FakeAbortController,
    setTimeout, clearTimeout,
    performance: { now: () => Date.now() },
    console,
    hljs: undefined,
    Worker: Worker ?? undefined,
  };
  vm.createContext(sandbox);
  vm.runInContext(script, sandbox);
  return { document, window, urlLog, fetchCalls };
}

function imageSearch({ path, file, tab }) {
  const q = new URLSearchParams({ id: "w1", path, file });
  if (tab) q.set("tab", tab);
  return `?${q.toString()}`;
}

// Slice factory for the image helpers and the two render/error entry points.
// `document` / `URL` / `fileName` are injected as parameters so the real
// functions run against the stubs; only their module state is re-declared.
function makeImageUnits(document, FakeURL, fileName) {
  const factory = new Function("document", "URL", "fileName", `
    var activeImageObjectURL = null;
    var cachedImageBlob = null;
    var formattedRenderCache = null;
    var activeFormattedJob = null;
    var activeCodeHighlightObserver = null;
    ${sliceBlock(script, "function isRasterImageFile(")}
    ${sliceBlock(script, "function isImageFileType(")}
    ${sliceBlock(script, "function revokeActiveImageURL(")}
    ${sliceBlock(script, "function showImagePreview(")}
    ${sliceBlock(script, "function clearCodeHighlightObserver(")}
    ${sliceBlock(script, "function cancelActiveFormattedRender(")}
    ${sliceBlock(script, "function formatPreviewBytes(")}
    ${sliceBlock(script, "function formatPreviewCount(")}
    ${sliceBlock(script, "function showContentLoadError(")}
    return {
      isRasterImageFile, isImageFileType, revokeActiveImageURL, showImagePreview, showContentLoadError,
      __getState: () => ({ activeImageObjectURL, cachedImageBlob, formattedRenderCache }),
      __setActiveURL: (u) => { activeImageObjectURL = u; },
      __setCachedBlob: (b) => { cachedImageBlob = b; },
    };
  `);
  return factory(document, FakeURL, fileName);
}

// ---------------------------------------------------------------------------
// 1. Classification
// ---------------------------------------------------------------------------
test("issue #178: raster extensions hit isRasterImageFile, SVG and non-images do not, case-insensitively", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "x.png");
  for (const name of ["a.png", "a.jpg", "a.jpeg", "a.gif", "a.webp", "a.bmp", "a.avif", "a.ico",
    "dir/sub/photo.PNG", "Photo.JpEg", "ICON.ICO", "a.AvIf"]) {
    assert.equal(u.isRasterImageFile(name), true, name);
  }
  for (const name of ["a.svg", "vector.SVG", "a.txt", "a.go", "a.md", "archive.tar.gz",
    "noext", "", "dir.with.dots/file", "a.png.txt"]) {
    assert.equal(u.isRasterImageFile(name), false, name);
  }
  assert.equal(u.isRasterImageFile(null), false);
  assert.equal(u.isRasterImageFile(undefined), false);
});

test("issue #178: isImageFileType matches only the image/ X-File-Type prefix", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "x.png");
  assert.equal(u.isImageFileType("image/png"), true);
  assert.equal(u.isImageFileType("image/jpeg"), true);
  assert.equal(u.isImageFileType("image/svg+xml"), true);
  assert.equal(u.isImageFileType("image/vnd.microsoft.icon"), true);
  assert.equal(u.isImageFileType("text/plain"), false);
  assert.equal(u.isImageFileType("text/markdown"), false);
  assert.equal(u.isImageFileType(""), false);
  assert.equal(u.isImageFileType(null), false);
  assert.equal(u.isImageFileType(undefined), false);
});

// ---------------------------------------------------------------------------
// 3/4. showImagePreview + revokeActiveImageURL (sliced real functions)
// ---------------------------------------------------------------------------
test("issue #178: showImagePreview renders <img> with fileName alt and one blob URL, never via innerHTML payload", () => {
  const document = makeDocument();
  const log = { created: [], revoked: [] };
  const u = makeImageUnits(document, makeFakeURL(log), "evil.svg");
  const blob = { size: 42, _marker: '<svg><script>alert(1)</script></svg>' };
  u.showImagePreview(blob);
  const content = document.getElementById("content");
  const imgs = findImages(content);
  assert.equal(imgs.length, 1);
  assert.equal(imgs[0].alt, "evil.svg");
  assert.equal(imgs[0].src, "blob:fake-1");
  assert.equal(log.created.length, 1);
  assert.equal(log.created[0].blob, blob);
  // Decode is asynchronous: the state stays loading until the <img> loads,
  // and both handlers must already be registered before src is assigned.
  assert.equal(content.getAttribute("data-render-state"), "loading");
  assert.equal((imgs[0].listeners.load || []).length, 1);
  assert.equal((imgs[0].listeners.error || []).length, 1);
  assert.deepEqual(content._innerHTMLAssignments, [""],
    "only the clearing assignment may touch innerHTML");
  assert.ok(!content._innerHTMLAssignments.join("\n").includes("<svg"));
  imgs[0].dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "complete");

  // Replacement: old URL revoked exactly once, a new URL created, and the
  // state returns to loading until the replacement image loads.
  const blob2 = { size: 7 };
  u.showImagePreview(blob2);
  assert.deepEqual(log.revoked, ["blob:fake-1"]);
  assert.equal(log.created.length, 2);
  assert.equal(findImages(content)[0].src, "blob:fake-2");
  assert.equal(u.__getState().activeImageObjectURL, "blob:fake-2");
  assert.equal(content.getAttribute("data-render-state"), "loading");
  findImages(content)[0].dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "complete");

  // Falsy blob is a no-op (no new URL, no revoke).
  u.showImagePreview(null);
  assert.equal(log.created.length, 2);
  assert.deepEqual(log.revoked, ["blob:fake-1"]);
});

test("issue #178: showImagePreview decode error shows error state, removes the broken <img> and revokes exactly once", () => {
  const document = makeDocument();
  const log = { created: [], revoked: [] };
  const u = makeImageUnits(document, makeFakeURL(log), "broken.png");
  u.__setCachedBlob({ size: 3 });
  u.showImagePreview({ size: 3, _marker: "not a png" });
  const content = document.getElementById("content");
  const imgs = findImages(content);
  assert.equal(imgs.length, 1);
  assert.equal(content.getAttribute("data-render-state"), "loading");

  imgs[0].dispatch("error");
  assert.equal(content.getAttribute("data-render-state"), "error");
  assert.equal(findImages(content).length, 0, "broken <img> must not be kept");
  assert.deepEqual(log.revoked, ["blob:fake-1"]);
  assert.equal(u.__getState().activeImageObjectURL, null);
  assert.equal(u.__getState().cachedImageBlob, null);
  assert.ok(allText(content).includes("Failed to decode image"));

  // A load arriving after the error must not resurrect the image.
  imgs[0].dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "error");
  assert.deepEqual(log.revoked, ["blob:fake-1"]);
});

test("issue #178: late load/error from a replaced image do not change the new image's state or revoke its URL", () => {
  const document = makeDocument();
  const log = { created: [], revoked: [] };
  const u = makeImageUnits(document, makeFakeURL(log), "a.png");
  u.showImagePreview({ size: 1 });
  const content = document.getElementById("content");
  const first = findImages(content)[0];

  u.showImagePreview({ size: 2 });
  const second = findImages(content)[0];
  assert.equal(second.src, "blob:fake-2");
  assert.equal(content.getAttribute("data-render-state"), "loading");
  assert.deepEqual(log.revoked, ["blob:fake-1"]);

  // Late load from the replaced image: the new image is still loading.
  first.dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "loading");
  assert.equal(u.__getState().activeImageObjectURL, "blob:fake-2");
  assert.deepEqual(log.revoked, ["blob:fake-1"]);

  // Late error from the replaced image: no error state, no extra revoke,
  // and the new <img> stays in place.
  first.dispatch("error");
  assert.equal(content.getAttribute("data-render-state"), "loading");
  assert.equal(findImages(content).length, 1);
  assert.equal(findImages(content)[0].src, "blob:fake-2");
  assert.deepEqual(log.revoked, ["blob:fake-1"]);

  // The current image's own load completes the render.
  second.dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "complete");
  assert.deepEqual(log.revoked, ["blob:fake-1"]);
});

test("issue #178: revokeActiveImageURL is idempotent — repeated cleanup never double-revokes", () => {
  const log = { created: [], revoked: [] };
  const u = makeImageUnits(makeDocument(), makeFakeURL(log), "a.png");
  u.revokeActiveImageURL(); // nothing active yet
  assert.deepEqual(log.revoked, []);
  u.__setActiveURL("blob:fake-9");
  u.revokeActiveImageURL();
  u.revokeActiveImageURL();
  u.revokeActiveImageURL();
  assert.deepEqual(log.revoked, ["blob:fake-9"]);
  assert.equal(u.__getState().activeImageObjectURL, null);
});

test("issue #178: showContentLoadError(413) revokes the active URL, clears the image cache and shows limit state", () => {
  const document = makeDocument();
  const log = { created: [], revoked: [] };
  const u = makeImageUnits(document, makeFakeURL(log), "big.png");
  u.__setActiveURL("blob:fake-3");
  u.__setCachedBlob({ size: 1 });
  u.showContentLoadError({ status: 413, message: "too large", fileSize: 3_000_000 });
  assert.deepEqual(log.revoked, ["blob:fake-3"]);
  assert.equal(u.__getState().cachedImageBlob, null);
  const content = document.getElementById("content");
  assert.equal(content.getAttribute("data-render-state"), "limit");
  assert.ok(allText(content).includes("Preview limited"), "413 title must be 'Preview limited'");
});

// ---------------------------------------------------------------------------
// 2. Initial load (full inline script)
// ---------------------------------------------------------------------------
async function runRasterInit(tab) {
  const blob = { size: 123 };
  const resps = [];
  const { document, urlLog, fetchCalls } = await runPreview(
    imageSearch({ path: "assets/photo.PNG", file: "photo.PNG", tab }),
    (url) => {
      assert.ok(url.startsWith("/api/worktree/file/content"), `unexpected URL ${url}`);
      const resp = makeResp({ headers: { "X-File-Type": "image/png", "X-File-Size": "123" }, blob });
      resps.push(resp);
      return resp;
    },
  );
  await flush();
  return { document, urlLog, fetchCalls, resps };
}

test("issue #178: raster default load issues no diff request, hides #tab-diff, activates formatted, renders <img>", async () => {
  const { document, urlLog, fetchCalls, resps } = await runRasterInit(undefined);
  assert.equal(fetchCalls.length, 1);
  assert.ok(fetchCalls[0].includes("/api/worktree/file/content"));
  assert.ok(!fetchCalls.some((u) => u.includes("/api/worktree/file/diff")));
  const diffBtn = document.getElementById("tab-diff");
  const fmtBtn = document.getElementById("tab-formatted");
  assert.equal(diffBtn.style.display, "none");
  assert.equal(diffBtn.classList.contains("active"), false);
  assert.equal(fmtBtn.classList.contains("active"), true);
  const content = document.getElementById("content");
  const imgs = findImages(content);
  assert.equal(imgs.length, 1);
  assert.equal(imgs[0].alt, "photo.PNG");
  assert.equal(imgs[0].src, "blob:fake-1");
  assert.equal(urlLog.created.length, 1);
  assert.equal(resps[0]._blobCalls, 1);
  assert.equal(resps[0]._textCalls, 0);
  // Not complete until the <img> actually decodes.
  assert.equal(content.getAttribute("data-render-state"), "loading");
  imgs[0].dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "complete");
});

test("issue #178: HTTP 200 invalid .png decode failure shows error state, no broken <img>, one revoke", async () => {
  const { document, urlLog, fetchCalls } = await runPreview(
    imageSearch({ path: "assets/broken.png", file: "broken.png" }),
    (url) => {
      assert.ok(url.startsWith("/api/worktree/file/content"), `unexpected URL ${url}`);
      return makeResp({
        headers: { "X-File-Type": "image/png", "X-File-Size": "3" },
        blob: { size: 3, _marker: "not a png" },
      });
    },
  );
  await flush();
  assert.equal(fetchCalls.length, 1);
  const content = document.getElementById("content");
  const imgs = findImages(content);
  assert.equal(imgs.length, 1);
  assert.equal(imgs[0].src, "blob:fake-1");
  assert.equal(content.getAttribute("data-render-state"), "loading");
  assert.deepEqual(urlLog.revoked, []);

  imgs[0].dispatch("error");
  assert.equal(content.getAttribute("data-render-state"), "error");
  assert.equal(findImages(content).length, 0, "broken <img> must not be kept");
  assert.equal(urlLog.created.length, 1);
  assert.deepEqual(urlLog.revoked, ["blob:fake-1"], "object URL must be revoked exactly once");
  assert.ok(allText(content).includes("Failed to decode image"));
});

test("issue #178: raster ?tab=diff is forced to formatted before any request", async () => {
  const { document, urlLog, fetchCalls } = await runRasterInit("diff");
  assert.ok(!fetchCalls.some((u) => u.includes("/api/worktree/file/diff")), "diff must not be requested");
  assert.equal(fetchCalls.length, 1);
  assert.equal(document.getElementById("tab-diff").style.display, "none");
  assert.equal(document.getElementById("tab-formatted").classList.contains("active"), true);
  assert.equal(findImages(document.getElementById("content")).length, 1);
  assert.equal(urlLog.created.length, 1);
});

test("issue #178: SVG default keeps both tabs, requests diff first, and does not fetch content", async () => {
  const { document, fetchCalls } = await runPreview(
    imageSearch({ path: "assets/icon.svg", file: "icon.svg" }),
    (url) => {
      assert.ok(url.startsWith("/api/worktree/file/diff"), `unexpected URL ${url}`);
      return makeResp({ text: "diff --git a/icon.svg b/icon.svg\n" });
    },
  );
  await flush();
  assert.equal(fetchCalls.length, 1);
  assert.ok(fetchCalls[0].includes("/api/worktree/file/diff"));
  const diffBtn = document.getElementById("tab-diff");
  assert.notEqual(diffBtn.style.display, "none");
  assert.equal(diffBtn.classList.contains("active"), true);
  assert.equal(document.getElementById("tab-formatted").classList.contains("active"), false);
  assert.equal(document.getElementById("content").getAttribute("data-render-state"), "complete");
});

test("issue #178: SVG ?tab=formatted uses resp.blob() + <img> and never inlines the SVG string", async () => {
  const svgText = '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>';
  const blob = { size: svgText.length, _marker: svgText };
  const resps = [];
  const { document, urlLog, fetchCalls } = await runPreview(
    imageSearch({ path: "assets/icon.svg", file: "icon.svg", tab: "formatted" }),
    (url) => {
      assert.ok(url.startsWith("/api/worktree/file/content"), `unexpected URL ${url}`);
      const resp = makeResp({
        headers: { "X-File-Type": "image/svg+xml", "X-File-Size": String(svgText.length) },
        text: svgText, blob,
      });
      resps.push(resp);
      return resp;
    },
  );
  await flush();
  assert.ok(!fetchCalls.some((u) => u.includes("/file/diff")));
  assert.equal(resps[0]._blobCalls, 1);
  assert.equal(resps[0]._textCalls, 0, "SVG must be read as a blob, not as text");
  const content = document.getElementById("content");
  const imgs = findImages(content);
  assert.equal(imgs.length, 1);
  assert.equal(imgs[0].alt, "icon.svg");
  assert.equal(imgs[0].src, "blob:fake-1");
  assert.equal(urlLog.created.length, 1);
  assert.equal(content.getAttribute("data-render-state"), "loading");
  imgs[0].dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "complete");
  assert.ok(!content._innerHTMLAssignments.join("\n").includes(svgText),
    "SVG payload must not enter innerHTML");
  assert.ok(!content._innerHTMLAssignments.join("\n").includes("<svg"),
    "no SVG markup may be inlined into innerHTML");
});

// ---------------------------------------------------------------------------
// 4. Blob URL lifecycle (full inline script, SVG: diff <-> formatted)
// ---------------------------------------------------------------------------
test("issue #178: SVG tab switches, reload and pagehide revoke each URL exactly once", async () => {
  const blob = { size: 10 };
  const { document, window, urlLog, fetchCalls } = await runPreview(
    imageSearch({ path: "assets/icon.svg", file: "icon.svg", tab: "formatted" }),
    (url) => url.includes("/file/diff")
      ? makeResp({ text: "diff --git a/icon.svg b/icon.svg\n" })
      : makeResp({ headers: { "X-File-Type": "image/svg+xml", "X-File-Size": "10" }, blob }),
  );
  await flush();
  assert.equal(urlLog.created.length, 1, "first formatted load creates one URL");
  assert.deepEqual(urlLog.revoked, []);

  // Switch to diff: loadTab revokes the image URL.
  document.getElementById("tab-diff").dispatch("click");
  await flush();
  assert.deepEqual(urlLog.revoked, ["blob:fake-1"]);
  assert.equal(urlLog.created.length, 1);

  // Back to formatted: served from cachedImageBlob, new URL, no double revoke.
  document.getElementById("tab-formatted").dispatch("click");
  await flush();
  assert.equal(urlLog.created.length, 2);
  assert.deepEqual(urlLog.revoked, ["blob:fake-1"]);

  // Reload (same tab): loadTab revokes, showImagePreview creates a fresh one.
  document.getElementById("tab-formatted").dispatch("click");
  await flush();
  assert.equal(urlLog.created.length, 3);
  assert.deepEqual(urlLog.revoked, ["blob:fake-1", "blob:fake-2"]);

  // pagehide revokes the live URL once; a second pagehide is a no-op.
  window.dispatch("pagehide");
  window.dispatch("pagehide");
  assert.deepEqual(urlLog.revoked, ["blob:fake-1", "blob:fake-2", "blob:fake-3"]);
  assert.ok(fetchCalls.filter((u) => u.includes("/file/content")).length >= 1);
});

test("issue #178: clicking #tab-diff on a raster file is forced back to formatted (no diff request)", async () => {
  const { document, fetchCalls } = await runRasterInit(undefined);
  document.getElementById("tab-diff").dispatch("click");
  await flush();
  assert.ok(!fetchCalls.some((u) => u.includes("/file/diff")));
  assert.equal(document.getElementById("tab-formatted").classList.contains("active"), true);
  assert.equal(findImages(document.getElementById("content")).length, 1);
});

test("issue #178: a late content response for a superseded load creates no blob URL", async () => {
  const deferred = [];
  const { document, urlLog } = await runPreview(
    imageSearch({ path: "assets/icon.svg", file: "icon.svg", tab: "formatted" }),
    (url) => {
      if (url.includes("/file/diff")) return makeResp({ text: "diff --git a/icon.svg b/icon.svg\n" });
      return new Promise((resolve) => deferred.push(resolve));
    },
  );
  await flush(2);
  assert.equal(deferred.length, 1, "first content request is pending");

  // Supersede it: diff, then formatted again (second pending request).
  document.getElementById("tab-diff").dispatch("click");
  await flush();
  document.getElementById("tab-formatted").dispatch("click");
  await flush(2);
  assert.equal(deferred.length, 2);

  // The stale first response arrives: sequence guard must drop it silently.
  deferred[0](makeResp({ headers: { "X-File-Type": "image/svg+xml" }, blob: { size: 1 } }));
  await flush();
  assert.equal(urlLog.created.length, 0, "stale response must not create a URL");

  // The current response renders exactly one URL.
  deferred[1](makeResp({ headers: { "X-File-Type": "image/svg+xml" }, blob: { size: 1 } }));
  await flush();
  assert.equal(urlLog.created.length, 1);
  assert.equal(findImages(document.getElementById("content")).length, 1);
});

// ---------------------------------------------------------------------------
// 5. Text / Markdown regression and 413 (full inline script)
// ---------------------------------------------------------------------------
test("issue #178: plain text still uses resp.text() + showFormatted source render, no blob URL", async () => {
  const resps = [];
  const { document, urlLog } = await runPreview(
    imageSearch({ path: "src/main.go", file: "main.go", tab: "formatted" }),
    (url) => {
      assert.ok(url.startsWith("/api/worktree/file/content"));
      const resp = makeResp({ headers: { "X-File-Type": "text/plain", "X-File-Size": "12" }, text: "hello\nworld\n" });
      resps.push(resp);
      return resp;
    },
  );
  await flush(15);
  assert.equal(resps[0]._textCalls, 1);
  assert.equal(resps[0]._blobCalls, 0);
  assert.equal(urlLog.created.length, 0);
  const content = document.getElementById("content");
  assert.equal(content.getAttribute("data-render-state"), "complete");
  assert.ok(allText(content).includes("hello") && allText(content).includes("world"),
    "source renderer should render the fetched text");
  assert.equal(findImages(content).length, 0);
});

test("issue #178: Markdown still uses resp.text() + the worker showFormatted branch, no blob URL", async () => {
  class FakeWorker {
    constructor() {}
    postMessage(msg) {
      this.onmessage({ data: { type: "result", id: msg.id, html: "<p>rendered markdown</p>" } });
    }
    terminate() {}
  }
  const resps = [];
  const { document, urlLog } = await runPreview(
    imageSearch({ path: "README.md", file: "README.md", tab: "formatted" }),
    () => {
      const resp = makeResp({ headers: { "X-File-Type": "text/markdown" }, text: "# Title\n" });
      resps.push(resp);
      return resp;
    },
    { Worker: FakeWorker },
  );
  await flush();
  assert.equal(resps[0]._textCalls, 1);
  assert.equal(resps[0]._blobCalls, 0);
  assert.equal(urlLog.created.length, 0);
  const content = document.getElementById("content");
  assert.equal(content.getAttribute("data-render-state"), "complete");
  assert.ok(content.innerHTML.includes('<div class="markdown-body">'),
    "Markdown must go through the worker-rendered showFormatted branch");
});

test("issue #178: 413 content response shows the limit state and creates no blob URL", async () => {
  const { document, urlLog } = await runPreview(
    imageSearch({ path: "assets/big.png", file: "big.png" }),
    () => makeResp({
      ok: false, status: 413,
      headers: { "X-File-Type": "image/png", "X-File-Size": "3000000" },
      text: "file too large",
    }),
  );
  await flush();
  assert.equal(urlLog.created.length, 0);
  const content = document.getElementById("content");
  assert.equal(content.getAttribute("data-render-state"), "limit");
  assert.ok(allText(content).includes("Preview limited"));
});

// ---------------------------------------------------------------------------
// Wiring anchors: guard against the image branches silently disappearing.
// ---------------------------------------------------------------------------
test("issue #178: shipped page keeps the image branch, cache and pagehide anchors wired", () => {
  for (const anchor of [
    "function isRasterImageFile(",
    "function isImageFileType(",
    "function revokeActiveImageURL(",
    "function showImagePreview(",
    "var cachedImageBlob = null;",
    "var activeImageObjectURL = null;",
    "if (isImageFileType(ft)) {",
    "return resp.blob().then(function(blob) {",
    "img.alt = fileName;",
    "var imageURL = URL.createObjectURL(blob);",
    "activeImageObjectURL = imageURL;",
    "img.addEventListener('load', function() {",
    "img.addEventListener('error', function() {",
    "if (activeImageObjectURL !== imageURL) return;",
    "showContentLoadError(new Error('Failed to decode image'));",
    "img.src = imageURL;",
    "URL.revokeObjectURL(url)",
    "window.addEventListener('pagehide', function() { revokeActiveImageURL(); });",
    "if (cachedImageBlob !== null) {",
    "showImagePreview(cachedImageBlob);",
    "showImagePreview(data.blob);",
  ]) {
    assert.ok(script.includes(anchor), `preview.html is missing issue #178 anchor: ${anchor}`);
  }
  assert.ok(!script.includes("URL.createObjectURL(data)"), "createObjectURL must be fed the blob, not the wrapper");
});
