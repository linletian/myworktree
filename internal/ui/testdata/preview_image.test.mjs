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
// Round-2 (PR #181): SVG blobs are sanitized (DOMParser -> allowlist ->
// XMLSerializer -> new Blob) before caching / createObjectURL. The
// DOMParser/XMLSerializer stubs below are a minimal, test-only XML
// parser/serializer: they prove the sanitizer wiring and the exact
// serialized output the stub produces, but they do NOT prove that a real
// browser will not execute scripts if a blob URL is navigated to directly
// after sanitization. That differential re-check is the sandbox tester's
// responsibility.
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

// ---------------------------------------------------------------------------
// Minimal test-only XML DOM (DOMParser / XMLSerializer stubs).
// Just enough well-formed XML handling for the SVG fixtures used here:
// elements, quoted/unquoted attributes, text, comments and PIs, entity
// decoding, and parsererror on mismatched/unclosed/multiple roots. This
// proves sanitizer wiring + stub serialization only (see header).
// ---------------------------------------------------------------------------
function svgNamespaceFor(tagName) {
  if (tagName.startsWith("xlink:")) return "http://www.w3.org/1999/xlink";
  if (tagName.includes(":")) return "";
  return "http://www.w3.org/2000/svg";
}
function decodeXmlEntities(s) {
  return String(s)
    .replace(/&#x([0-9a-fA-F]+);/g, (_, h) => String.fromCodePoint(parseInt(h, 16)))
    .replace(/&#(\d+);/g, (_, d) => String.fromCodePoint(parseInt(d, 10)))
    .replace(/&quot;/g, '"').replace(/&apos;/g, "'")
    .replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
}
function makeXmlTextNode(text) {
  return { nodeType: 3, textContent: text, parentNode: null };
}
function makeXmlElement(tagName, attrList) {
  const el = {
    nodeType: 1, tagName, localName: tagName.split(":").pop(),
    namespaceURI: svgNamespaceFor(tagName), parentNode: null,
    childNodes: [], attributes: attrList,
    appendChild(child) { child.parentNode = el; el.childNodes.push(child); return child; },
    removeChild(child) {
      const i = el.childNodes.indexOf(child);
      if (i >= 0) el.childNodes.splice(i, 1);
      if (child.parentNode === el) child.parentNode = null;
      return child;
    },
    setAttribute(name, value) {
      const found = el.attributes.find((a) => a.name === name);
      if (found) found.value = String(value);
      else el.attributes.push({ name, localName: name.split(":").pop(), namespaceURI: svgNamespaceFor(name), value: String(value) });
    },
    removeAttribute(name) { el.attributes = el.attributes.filter((a) => a.name !== name); },
    removeAttributeNS(ns, localName) {
      el.attributes = el.attributes.filter((a) => !(a.namespaceURI === ns && a.localName === localName));
    },
  };
  Object.defineProperty(el, "textContent", {
    get() {
      let out = "";
      for (const c of el.childNodes) out += c.textContent || "";
      return out;
    },
    set(v) {
      el.childNodes = [];
      if (v) { const t = makeXmlTextNode(String(v)); t.parentNode = el; el.childNodes.push(t); }
    },
  });
  return el;
}
function parserErrorDoc() {
  return { documentElement: makeXmlElement("parsererror", []), getElementsByTagName: (n) => (n === "parsererror" ? [{}] : []) };
}
function parseXmlDocument(text) {
  const stack = [];
  let root = null;
  let i = 0;
  const fail = () => { throw new Error("parse error"); };
  const appendNode = (node) => {
    if (stack.length) stack[stack.length - 1].appendChild(node);
    else if (node.nodeType === 1) {
      if (root) fail();
      root = node;
    }
  };
  try {
    while (i < text.length) {
      const lt = text.indexOf("<", i);
      if (lt === -1) {
        if (text.slice(i).trim()) appendNode(makeXmlTextNode(decodeXmlEntities(text.slice(i))));
        break;
      }
      if (lt > i) appendNode(makeXmlTextNode(decodeXmlEntities(text.slice(i, lt))));
      if (text.startsWith("<!--", lt)) {
        const end = text.indexOf("-->", lt + 4);
        if (end === -1) fail();
        appendNode({ nodeType: 8, textContent: text.slice(lt + 4, end), parentNode: null });
        i = end + 3;
      } else if (text.startsWith("<?", lt)) {
        const end = text.indexOf("?>", lt + 2);
        if (end === -1) fail();
        appendNode({ nodeType: 7, textContent: text.slice(lt + 2, end), parentNode: null });
        i = end + 2;
      } else if (text.startsWith("<!", lt)) {
        const end = text.indexOf(">", lt + 2);
        if (end === -1) fail();
        i = end + 1;
      } else if (text.startsWith("</", lt)) {
        const end = text.indexOf(">", lt + 2);
        if (end === -1) fail();
        const name = text.slice(lt + 2, end).trim();
        const top = stack.pop();
        if (!top || top.tagName !== name) fail();
        i = end + 1;
      } else {
        const end = text.indexOf(">", lt + 1);
        if (end === -1) fail();
        let inner = text.slice(lt + 1, end);
        const selfClosing = inner.endsWith("/");
        if (selfClosing) inner = inner.slice(0, -1);
        const nameMatch = /^([^\s/>]+)/.exec(inner.trim());
        if (!nameMatch) fail();
        const tagName = nameMatch[1];
        const attrs = [];
        const attrRe = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+)))?/g;
        attrRe.lastIndex = tagName.length;
        let am;
        while ((am = attrRe.exec(inner)) !== null) {
          const raw = am[2] ?? am[3] ?? am[4] ?? "";
          attrs.push({ name: am[1], localName: am[1].split(":").pop(), namespaceURI: svgNamespaceFor(am[1]), value: decodeXmlEntities(raw) });
        }
        const el = makeXmlElement(tagName, attrs);
        appendNode(el);
        if (!selfClosing) stack.push(el);
        i = end + 1;
      }
    }
    if (stack.length || !root) fail();
  } catch {
    return parserErrorDoc();
  }
  return {
    documentElement: root,
    getElementsByTagName(name) {
      const out = [];
      (function walk(n) { if (n && n.nodeType === 1) { if (n.tagName === name || n.localName === name) out.push(n); for (const c of n.childNodes || []) walk(c); } })(root);
      return out;
    },
  };
}
function escapeXmlText(s) { return String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;"); }
function escapeXmlAttr(s) { return escapeXmlText(s).replace(/"/g, "&quot;"); }
function serializeXmlNode(node) {
  if (!node) return "";
  if (node.nodeType === 3) return escapeXmlText(node.textContent || "");
  if (node.nodeType === 8) return `<!--${node.textContent || ""}-->`;
  if (node.nodeType === 7) return `<?${node.textContent || ""}?>`;
  const attrs = (node.attributes || []).map((a) => ` ${a.name}="${escapeXmlAttr(a.value)}"`).join("");
  const kids = (node.childNodes || []).map(serializeXmlNode).join("");
  return kids === "" ? `<${node.tagName}${attrs}/>` : `<${node.tagName}${attrs}>${kids}</${node.tagName}>`;
}
class StubDOMParser {
  parseFromString(text, _type) { return parseXmlDocument(String(text)); }
}
class StubXMLSerializer {
  serializeToString(node) { return serializeXmlNode(node && node.documentElement ? node.documentElement : node); }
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
    DOMParser: StubDOMParser,
    XMLSerializer: StubXMLSerializer,
    Blob,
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
function makeImageUnits(document, FakeURL, fileName, deps = {}) {
  const factory = new Function(
    "document", "URL", "fileName", "DOMParser", "XMLSerializer", "Blob", `
    var activeImageObjectURL = null;
    var cachedImageBlob = null;
    var formattedRenderCache = null;
    var activeFormattedJob = null;
    var activeCodeHighlightObserver = null;
    ${sliceBlock(script, "function isRasterImageFile(")}
    ${sliceBlock(script, "function isImageFileType(")}
    ${sliceBlock(script, "function svgAllowedElementNames(")}
    ${sliceBlock(script, "function svgBannedAttributeNames(")}
    ${sliceBlock(script, "function svgElementName(")}
    ${sliceBlock(script, "function svgAttributeLocalName(")}
    ${sliceBlock(script, "function unquoteSvgCssValue(")}
    ${sliceBlock(script, "function isAllowedSvgHref(")}
    ${sliceBlock(script, "function svgUrlValueIsDisallowed(")}
    ${sliceBlock(script, "function sanitizeCssText(")}
    ${sliceBlock(script, "function removeSvgAttribute(")}
    ${sliceBlock(script, "function sanitizeSvgElement(")}
    ${sliceBlock(script, "function sanitizeSvgText(")}
    ${sliceBlock(script, "function sanitizeSvgBlob(")}
    ${sliceBlock(script, "function revokeActiveImageURL(")}
    ${sliceBlock(script, "function showImagePreview(")}
    ${sliceBlock(script, "function clearCodeHighlightObserver(")}
    ${sliceBlock(script, "function cancelActiveFormattedRender(")}
    ${sliceBlock(script, "function formatPreviewBytes(")}
    ${sliceBlock(script, "function formatPreviewCount(")}
    ${sliceBlock(script, "function showContentLoadError(")}
    return {
      isRasterImageFile, isImageFileType, revokeActiveImageURL, showImagePreview, showContentLoadError,
      sanitizeSvgText, sanitizeSvgBlob, isAllowedSvgHref, sanitizeCssText,
      __getState: () => ({ activeImageObjectURL, cachedImageBlob, formattedRenderCache }),
      __setActiveURL: (u) => { activeImageObjectURL = u; },
      __setCachedBlob: (b) => { cachedImageBlob = b; },
    };
  `);
  return factory(document, FakeURL, fileName, deps.DOMParser ?? StubDOMParser, deps.XMLSerializer ?? StubXMLSerializer, deps.Blob ?? Blob);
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
// Round 2: sanitizeSvgText / sanitizeSvgBlob (sliced real functions, stub
// DOMParser/XMLSerializer -- wiring + serialized output only, see header).
// ---------------------------------------------------------------------------
test("issue #178 round 2: sanitizeSvgText strips script, event handlers, foreignObject, SMIL and dangerous hrefs", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "evil.svg");
  const out = u.sanitizeSvgText(
    '<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" ONLOAD="alert(1)">' +
    '<script>alert(1)</script><SCRIPT>alert(2)</SCRIPT>' +
    '<foreignObject><div>evil</div></foreignObject>' +
    '<rect width="10" height="10" fill="red" onmouseover="alert(3)"/>' +
    '<circle cx="5" cy="5" r="4" onbegin="alert(4)"/>' +
    '<animate attributeName="x" values="0;10" dur="1s"/>' +
    '<animateMotion path="M0 0"/><animateTransform attributeName="transform" type="rotate"/>' +
    '<set attributeName="opacity" to="0"/><discard/>' +
    '<a xlink:href="JaVaScRiPt:alert(5)"><text>click</text></a>' +
    '<a href="https://example.com/"><text>ext</text></a>' +
    '<image href="data:image/svg+xml;base64,PHN2Zw=="/>' +
    '<image href="https://example.com/x.png"/>' +
    '<use href="data:image/svg+xml;base64,PHN2Zw=="/>' +
    '<use xlink:href="#shape"/>' +
    '<defs><rect id="shape" width="2" height="2"/></defs>' +
    '<text>hello</text></svg>',
  );
  const low = out.toLowerCase();
  for (const needle of ["<script", "foreignobject", "animate", "javascript:", "alert", "onload", "onmouseover", "onbegin", "https://example.com", "data:image/svg+xml"]) {
    assert.ok(!low.includes(needle), `sanitized output still contains ${JSON.stringify(needle)}: ${out}`);
  }
  assert.ok(out.includes("<svg") && out.includes("<rect") && out.includes("<circle") && out.includes("hello") && out.includes('href="#shape"'),
    `static structure should survive: ${out}`);
  // Sanitizer is idempotent on its own output.
  assert.equal(u.sanitizeSvgText(out), out);
});

test("issue #178 round 2: sanitizeSvgText allowlists CSS url() and presentation url() values", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "x.svg");
  const out = u.sanitizeSvgText(
    '<svg xmlns="http://www.w3.org/2000/svg">' +
    '<defs><linearGradient id="grad"><stop offset="0" stop-color="#fff"/></linearGradient></defs>' +
    '<rect width="4" height="4" fill="url(#grad)" style="stroke:#000; fill:url(https://evil.example/x); background:url(&quot;javascript:alert(1)&quot;)"/>' +
    '<rect width="4" height="4" fill="url(javascript:alert(1))"/>' +
    '<image href="data:image/png;base64,iVBORw0KGgo=" width="4" height="4"/>' +
    '<image href="data:image/jpeg;base64,/9j/4AAQ" width="4" height="4"/>' +
    '<style>@import url("https://evil.example/x.css"); .a { fill: url(#grad); stroke: url(javascript:alert(1)); }</style>' +
    '</svg>',
  );
  const low = out.toLowerCase();
  assert.ok(!low.includes("javascript:") && !low.includes("https://evil.example") && !low.includes("@import"),
    `dangerous CSS survived: ${out}`);
  assert.ok(out.includes('fill="url(#grad)"'), `allowed paint server must survive: ${out}`);
  assert.ok(out.includes("data:image/png;base64") && out.includes("data:image/jpeg;base64"),
    `allowed raster data URLs must survive: ${out}`);
});

test("issue #178 round 2: benign static SVG survives sanitization and re-parses as <svg>", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "ok.svg");
  const svg = '<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">' +
    '<title>icon</title><desc>sample</desc>' +
    '<defs><radialGradient id="g"><stop offset="0%" stop-color="#f00"/><stop offset="100%" stop-color="#00f"/></radialGradient></defs>' +
    '<g fill="url(#g)" stroke="black"><circle cx="12" cy="12" r="10"/><path d="M4 12h16" stroke-width="2"/></g>' +
    '<text x="2" y="20">Hi &amp; bye</text></svg>';
  const out = u.sanitizeSvgText(svg);
  assert.ok(out.startsWith("<svg"), out);
  assert.ok(out.includes("<circle") && out.includes("<path") && out.includes("Hi &amp; bye") && out.includes("radialGradient"));
  const doc = new StubDOMParser().parseFromString(out, "image/svg+xml");
  assert.equal(doc.documentElement.localName, "svg");
});

// Round 3 (PR #181): `type` / `values` are legitimate static attributes on
// allowed filter elements. The former global SMIL attribute-name stripping
// deleted them from feColorMatrix etc. Animation elements are still removed
// by the element allowlist (see the round-2 SMIL test above), so no
// attribute-name branch is needed to keep them inert.
test("issue #178 round 3: sanitizeSvgText retains feColorMatrix type/values and filter structure", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "gray.svg");
  const out = u.sanitizeSvgText(
    '<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10">' +
    '<defs><filter id="gray" x="0" y="0" width="100%" height="100%">' +
    '<feColorMatrix type="saturate" values="0"/></filter></defs>' +
    '<rect width="10" height="10" filter="url(#gray)"/></svg>',
  );
  assert.ok(out.includes("<filter"), `filter structure must survive: ${out}`);
  assert.ok(out.includes('<feColorMatrix type="saturate" values="0"/>'),
    `feColorMatrix type/values must survive: ${out}`);
  assert.ok(out.includes('filter="url(#gray)"'), `filter reference must survive: ${out}`);
  assert.equal(u.sanitizeSvgText(out), out);
});

test("issue #178 round 3: static type attributes survive on feFunc* and feTurbulence (table-driven)", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "filter.svg");
  const cases = [
    // [element markup, required substrings]
    ['<feComponentTransfer><feFuncR type="gamma" gamma="2.2" exponent="1" offset="0"/></feComponentTransfer>',
      ['<feFuncR type="gamma" gamma="2.2"']],
    ['<feComponentTransfer><feFuncG type="discrete" tableValues="0 0.5 1"/></feComponentTransfer>',
      ['<feFuncG type="discrete" tableValues="0 0.5 1"']],
    ['<feComponentTransfer><feFuncB type="linear" slope="1.5" intercept="0.1"/></feComponentTransfer>',
      ['<feFuncB type="linear" slope="1.5"']],
    ['<feComponentTransfer><feFuncA type="table" tableValues="0.2 0.4 0.6 0.8"/></feComponentTransfer>',
      ['<feFuncA type="table" tableValues="0.2 0.4 0.6 0.8"']],
    ['<feTurbulence type="fractalNoise" baseFrequency="0.8" numOctaves="2" seed="3"/>',
      ['<feTurbulence type="fractalNoise" baseFrequency="0.8" numOctaves="2"']],
    ['<feTurbulence type="turbulence" baseFrequency="0.05"/>',
      ['<feTurbulence type="turbulence" baseFrequency="0.05"']],
  ];
  for (const [inner, needles] of cases) {
    const out = u.sanitizeSvgText(
      '<svg xmlns="http://www.w3.org/2000/svg"><defs><filter id="f">' + inner + '</filter></defs>' +
      '<rect width="4" height="4" filter="url(#f)"/></svg>',
    );
    for (const needle of needles) {
      assert.ok(out.includes(needle), `static filter attribute lost for ${inner}: ${out}`);
    }
    assert.ok(out.includes("<filter") && out.includes("<rect"), `filter structure must survive: ${out}`);
  }
});

test("issue #178 round 3: sanitizeSvgBlob retains feColorMatrix type/values in the sanitized Blob", async () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "gray.svg");
  const raw = new Blob([
    '<svg xmlns="http://www.w3.org/2000/svg">' +
    '<defs><filter id="gray"><feColorMatrix type="saturate" values="0"/></filter></defs>' +
    '<rect width="10" height="10" filter="url(#gray)"/></svg>',
  ], { type: "image/svg+xml" });
  const clean = await u.sanitizeSvgBlob(raw);
  assert.notEqual(clean, raw);
  assert.equal(clean.type, "image/svg+xml");
  const text = await clean.text();
  assert.ok(text.includes('<feColorMatrix type="saturate" values="0"/>'),
    `sanitized Blob must retain feColorMatrix type/values: ${text}`);
  assert.ok(text.includes("<filter"), `sanitized Blob must retain filter structure: ${text}`);
});

test("issue #178 round 2: sanitizeSvgText fails closed on malformed, non-SVG and empty input", () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "x.svg");
  assert.throws(() => u.sanitizeSvgText("<svg><rect></svg>"), /Invalid SVG/);
  assert.throws(() => u.sanitizeSvgText("<svg"), /Invalid SVG/);
  assert.throws(() => u.sanitizeSvgText(""), /Invalid SVG/);
  assert.throws(() => u.sanitizeSvgText("<html><body>x</body></html>"), /not <svg>/);
  assert.throws(() => u.sanitizeSvgText("not xml at all"), /Invalid SVG/);
});

test("issue #178 round 2: sanitizeSvgBlob returns a new sanitized image/svg+xml Blob and rejects bad input", async () => {
  const u = makeImageUnits(makeDocument(), makeFakeURL({ created: [], revoked: [] }), "evil.svg");
  const raw = new Blob(['<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><script>alert(1)</script><rect width="3" height="3"/></svg>'], { type: "image/svg+xml" });
  const clean = await u.sanitizeSvgBlob(raw);
  assert.notEqual(clean, raw);
  assert.equal(clean.type, "image/svg+xml");
  const text = await clean.text();
  assert.ok(!/<script/i.test(text) && !/onload/i.test(text) && text.includes("<rect"));
  await assert.rejects(u.sanitizeSvgBlob(new Blob(["<svg><rect></svg>"], { type: "image/svg+xml" })), /Invalid SVG/);
  await assert.rejects(u.sanitizeSvgBlob({ size: 1 }), /Failed to read SVG/);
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
  return { document, urlLog, fetchCalls, resps, blob };
}

test("issue #178: raster default load issues no diff request, hides #tab-diff, activates formatted, renders <img>", async () => {
  const { document, urlLog, fetchCalls, resps, blob } = await runRasterInit(undefined);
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
  // Raster blobs pass through untouched: no sanitization, no new Blob.
  assert.equal(urlLog.created[0].blob, blob);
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

test("issue #178 round 2: SVG ?tab=formatted sanitizes the blob before <img> and never inlines the SVG string", async () => {
  const svgText = '<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)">' +
    '<script>alert(1)</script>' +
    '<rect width="10" height="10" fill="red"/><text>ok</text></svg>';
  const blob = new Blob([svgText], { type: "image/svg+xml" });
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
  // createObjectURL must receive a NEW sanitized Blob, never the raw one.
  const rendered = urlLog.created[0].blob;
  assert.notEqual(rendered, blob);
  assert.equal(rendered.type, "image/svg+xml");
  const renderedText = await rendered.text();
  assert.ok(!/<script/i.test(renderedText) && !/onload/i.test(renderedText) && !/alert\(1\)/.test(renderedText),
    `sanitized blob still carries script vectors: ${renderedText}`);
  assert.ok(renderedText.includes("<rect") && renderedText.includes("ok"));
  assert.equal(content.getAttribute("data-render-state"), "loading");
  imgs[0].dispatch("load");
  assert.equal(content.getAttribute("data-render-state"), "complete");
  assert.ok(!content._innerHTMLAssignments.join("\n").includes(svgText),
    "SVG payload must not enter innerHTML");
  assert.ok(!content._innerHTMLAssignments.join("\n").includes("<svg"),
    "no SVG markup may be inlined into innerHTML");
});

test("issue #178 round 2: unparseable SVG fails closed to the error path and creates no object URL", async () => {
  const badText = '<svg xmlns="http://www.w3.org/2000/svg"><rect></svg>';
  const { document, urlLog, fetchCalls } = await runPreview(
    imageSearch({ path: "assets/broken.svg", file: "broken.svg", tab: "formatted" }),
    (url) => {
      assert.ok(url.startsWith("/api/worktree/file/content"), `unexpected URL ${url}`);
      return makeResp({
        headers: { "X-File-Type": "image/svg+xml", "X-File-Size": String(badText.length) },
        blob: new Blob([badText], { type: "image/svg+xml" }),
      });
    },
  );
  await flush();
  assert.equal(urlLog.created.length, 0, "parse failure must not create a blob URL");
  assert.equal(findImages(document.getElementById("content")).length, 0);
  const content = document.getElementById("content");
  assert.equal(content.getAttribute("data-render-state"), "error");
  assert.ok(allText(content).includes("Preview unavailable"));
  assert.ok(fetchCalls.length >= 1);
});

// ---------------------------------------------------------------------------
// 4. Blob URL lifecycle (full inline script, SVG: diff <-> formatted)
// ---------------------------------------------------------------------------
test("issue #178: SVG tab switches, reload and pagehide revoke each URL exactly once", async () => {
  const blob = new Blob(['<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>'], { type: "image/svg+xml" });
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

  // The stale first response arrives: sequence guard must drop it silently,
  // even after the asynchronous sanitization completes.
  const lateSvg = new Blob(['<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>'], { type: "image/svg+xml" });
  deferred[0](makeResp({ headers: { "X-File-Type": "image/svg+xml" }, blob: lateSvg }));
  await flush();
  assert.equal(urlLog.created.length, 0, "stale response must not create a URL");

  // The current response renders exactly one URL.
  deferred[1](makeResp({ headers: { "X-File-Type": "image/svg+xml" }, blob: lateSvg }));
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
    "if (ft === 'image/svg+xml') {",
    "return sanitizeSvgBlob(blob).then(function(cleanBlob) {",
    "function sanitizeSvgText(",
    "function sanitizeSvgBlob(",
    "function isAllowedSvgHref(",
    "function sanitizeCssText(",
    "new DOMParser().parseFromString(text, 'image/svg+xml')",
    "new XMLSerializer().serializeToString(doc)",
    "new Blob([cleanText], { type: 'image/svg+xml' })",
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
