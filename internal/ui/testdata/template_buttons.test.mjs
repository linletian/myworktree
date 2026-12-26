// Behavioural tests for issue #191: the Start Instance modal's Terminal tab
// replaces the Template <select> with side-by-side template-name buttons.
// Functions and the dialog markup are sliced from the shipped index.html so
// tests run the real code rather than a copy.
//
// Run: node --test testdata/template_buttons.test.mjs
// (also wired into template_buttons_test.go for `go test`).
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import vm from "node:vm";

const here = dirname(fileURLToPath(import.meta.url));
const indexSource = readFileSync(join(here, "..", "static", "index.html"), "utf8");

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

function sliceElement(html, id) {
  const marker = `id="${id}"`;
  const attrAt = html.indexOf(marker);
  assert.notEqual(attrAt, -1, `markup no longer contains ${marker}`);
  const start = html.lastIndexOf("<", attrAt);
  const tagMatch = /^<([a-zA-Z0-9-]+)/.exec(html.slice(start));
  assert.ok(tagMatch, `could not read tag for #${id}`);
  const tag = tagMatch[1];
  const tagRe = new RegExp(`<(/?)${tag}\\b[^>]*?(/?)>`, "g");
  tagRe.lastIndex = start;
  let depth = 0;
  let match;
  while ((match = tagRe.exec(html))) {
    if (match[1] === "/") {
      depth--;
      if (depth === 0) return html.slice(start, tagRe.lastIndex);
    } else if (!match[2]) {
      depth++;
    }
  }
  throw new Error(`could not find balanced closing tag for #${id}`);
}

const script = inlineScript(indexSource);

const escapeStart = script.indexOf("const escapeHtml = ");
assert.ok(escapeStart >= 0, "escapeHtml declaration missing");
const escapeEnd = script.indexOf(";\n", escapeStart);
assert.ok(escapeEnd > escapeStart, "escapeHtml declaration terminator missing");
const escapeDecl = script.slice(escapeStart, escapeEnd + 1);

const selectedDeclStart = script.indexOf("let selectedTagId");
assert.ok(selectedDeclStart >= 0, "selectedTagId declaration missing");
const selectedDeclEnd = script.indexOf(";\n", script.indexOf("let templateButtonsSig", selectedDeclStart));
assert.ok(selectedDeclEnd > selectedDeclStart, "templateButtonsSig declaration missing");

const combinedSource = [
  escapeDecl,
  script.slice(selectedDeclStart, selectedDeclEnd + 1),
  sliceBlock(script, "function tagButtonTooltip("),
  sliceBlock(script, "function renderTemplateButtons("),
  sliceBlock(script, "function syncTemplateButtonSelection("),
  sliceBlock(script, "function renderModals("),
  sliceBlock(script, "function promptStartInstance("),
  sliceBlock(script, "function onTemplateButtonClick("),
  sliceBlock(script, "async function doStartInstance("),
  "globalThis.__api = { renderTemplateButtons, onTemplateButtonClick, renderModals, promptStartInstance, doStartInstance, getSelectedTagId: () => selectedTagId };",
].join("\n");

const VOID_TAGS = new Set([
  "input", "br", "hr", "img", "meta", "link", "area", "base", "col", "embed", "source", "track", "wbr",
  "path", "circle", "rect", "line", "polyline", "polygon", "ellipse", "use",
]);
const decodeEntities = (text) => String(text)
  .replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"')
  .replace(/&#39;/g, "'").replace(/&amp;/g, "&");
const escapeText = (text) => String(text).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const escapeAttribute = (text) => escapeText(text).replace(/"/g, "&quot;");

function matchesCompound(el, compound) {
  if (!el || el.nodeType !== 1) return false;
  const pattern = /([.#]?[a-zA-Z0-9_-]+|\*|\[[^\]]+\])/g;
  let match;
  let any = false;
  while ((match = pattern.exec(compound))) {
    any = true;
    const token = match[1];
    if (token === "*") continue;
    if (token.startsWith("#")) {
      if (el.id !== token.slice(1)) return false;
    } else if (token.startsWith(".")) {
      if (!el.classList.contains(token.slice(1))) return false;
    } else if (token.startsWith("[")) {
      const inner = token.slice(1, -1);
      const equals = inner.indexOf("=");
      if (equals < 0) {
        if (!el.hasAttribute(inner.trim())) return false;
      } else {
        const key = inner.slice(0, equals).trim();
        const value = inner.slice(equals + 1).trim().replace(/^["']|["']$/g, "");
        if (el.getAttribute(key) !== value) return false;
      }
    } else if (el.tagName.toLowerCase() !== token.toLowerCase()) return false;
  }
  return any || compound === "";
}

function matchesSelector(el, selector) {
  return selector.split(",").some((part) => {
    const tokens = part.trim().split(/\s+/).filter(Boolean);
    const visit = (index, node) => {
      if (index < 0) return true;
      if (!node || !matchesCompound(node, tokens[index])) return false;
      if (index === 0) return true;
      let parent = node.parentNode;
      while (parent && parent.nodeType === 1) {
        if (visit(index - 1, parent)) return true;
        parent = parent.parentNode;
      }
      return false;
    };
    return tokens.length > 0 && visit(tokens.length - 1, el);
  });
}

function walkElements(root, callback) {
  for (const child of root.childNodes.slice()) {
    if (child.nodeType !== 1) continue;
    callback(child);
    walkElements(child, callback);
  }
}

function createEnv({ tags = [] } = {}) {
  let sandbox;
  let ctx;

  const makeElement = (tag) => {
    const normalized = tag.toLowerCase();
    const el = {
      nodeType: 1,
      tagName: normalized.toUpperCase(),
      parentNode: null,
      childNodes: [],
      attributes: new Map(),
      _classes: new Set(),
      style: {},
      value: "",
    };
    Object.defineProperties(el, {
      id: {
        get() { return el.getAttribute("id") || ""; },
        set(v) { el.setAttribute("id", v); },
      },
      title: {
        get() { return el.getAttribute("title") || ""; },
        set(v) { el.setAttribute("title", v); },
      },
      className: {
        get() { return [...el._classes].join(" "); },
        set(v) {
          el._classes = new Set(String(v ?? "").split(/\s+/).filter(Boolean));
          el.attributes.set("class", el.className);
        },
      },
      children: { get() { return el.childNodes.filter((n) => n.nodeType === 1); } },
      options: { get() { return el.children.filter((c) => c.tagName === "OPTION"); } },
      textContent: {
        get() { return el.childNodes.map((n) => (n.nodeType === 3 ? n._text : n.textContent)).join(""); },
        set(v) {
          el.childNodes = [{ nodeType: 3, _text: String(v ?? ""), parentNode: el }];
        },
      },
      dataset: {
        get() {
          const out = {};
          for (const [k, v] of el.attributes) {
            if (k.startsWith("data-")) {
              const key = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
              out[key] = v;
            }
          }
          return out;
        },
      },
      innerHTML: {
        get() {
          return el.childNodes.map((n) => {
            if (n.nodeType === 3) return escapeText(n._text);
            const attrs = [...n.attributes.entries()].map(([k, v]) => ` ${k}="${escapeAttribute(v)}"`).join("");
            if (VOID_TAGS.has(n.tagName.toLowerCase())) return `<${n.tagName.toLowerCase()}${attrs}>`;
            return `<${n.tagName.toLowerCase()}${attrs}>${n.innerHTML}</${n.tagName.toLowerCase()}>`;
          }).join("");
        },
        set(html) {
          for (const child of el.childNodes) child.parentNode = null;
          el.childNodes = [];
          parseHTML(String(html ?? ""), el);
        },
      },
    });
    el.classList = {
      add(...names) { for (const n of names) el._classes.add(n); el.attributes.set("class", el.className); },
      remove(...names) { for (const n of names) el._classes.delete(n); el.attributes.set("class", el.className); },
      contains(name) { return el._classes.has(name); },
      toggle(name, force) {
        const on = force === undefined ? !el._classes.has(name) : !!force;
        if (on) el._classes.add(name); else el._classes.delete(name);
        el.attributes.set("class", el.className);
        return on;
      },
    };
    el.getAttribute = (k) => (el.attributes.has(k) ? el.attributes.get(k) : null);
    el.hasAttribute = (k) => el.attributes.has(k);
    el.setAttribute = (k, v) => {
      if (k === "class") el.className = v;
      else el.attributes.set(k, String(v));
    };
    el.appendChild = (child) => {
      el.childNodes.push(child);
      child.parentNode = el;
      return child;
    };
    el.querySelectorAll = (selector) => {
      const out = [];
      walkElements(el, (node) => { if (matchesSelector(node, selector)) out.push(node); });
      return out;
    };
    el.querySelector = (selector) => el.querySelectorAll(selector)[0] || null;
    el.click = () => {
      const code = el.getAttribute("onclick");
      if (!code) return true;
      sandbox.__clickEl = el;
      try {
        return vm.runInContext(`(function(event){${code}\n}).call(__clickEl, { type: "click", target: __clickEl })`, ctx);
      } finally {
        delete sandbox.__clickEl;
      }
    };
    return el;
  };

  function parseHTML(html, parent) {
    const stack = [parent];
    const tokenPattern = /<(\/?)([a-zA-Z0-9-]+)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
    let match;
    while ((match = tokenPattern.exec(html))) {
      const top = stack[stack.length - 1];
      if (match[5] !== undefined) {
        const text = decodeEntities(match[5]);
        if (text) {
          const node = { nodeType: 3, _text: text, parentNode: top };
          top.childNodes.push(node);
        }
        continue;
      }
      const closing = match[1];
      const tag = match[2].toLowerCase();
      if (closing) {
        for (let i = stack.length - 1; i >= 1; i--) {
          if (stack[i].tagName === tag.toUpperCase()) {
            stack.length = i;
            break;
          }
        }
        continue;
      }
      const el = makeElement(tag);
      const attrsRaw = (match[3] || "").replace(/\/\s*$/, "");
      const attrPattern = /([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g;
      let attr;
      while ((attr = attrPattern.exec(attrsRaw))) {
        el.setAttribute(attr[1], decodeEntities(attr[2] ?? attr[3] ?? attr[4] ?? ""));
      }
      top.childNodes.push(el);
      el.parentNode = top;
      if (!VOID_TAGS.has(tag) && !match[4]) stack.push(el);
    }
  }

  const document = {
    nodeType: 1,
    tagName: "#document",
    parentNode: null,
    childNodes: [],
    activeElement: null,
    getElementById(id) {
      let found = null;
      walkElements(document, (node) => { if (!found && node.id === id) found = node; });
      return found;
    },
    querySelectorAll(selector) {
      const out = [];
      walkElements(document, (node) => { if (matchesSelector(node, selector)) out.push(node); });
      return out;
    },
    querySelector(selector) { return document.querySelectorAll(selector)[0] || null; },
  };

  const body = makeElement("body");
  document.childNodes.push(body);
  body.parentNode = document;
  const baseSelect = makeElement("select");
  baseSelect.setAttribute("id", "wtBaseSelect");
  body.appendChild(baseSelect);
  parseHTML(sliceElement(indexSource, "modal-start-instance"), body);

  const posts = [];
  const alerts = [];
  const openedModals = [];
  const closedModals = [];
  let pendingSeq = 0;

  const state = {
    activeWT: "wt-1",
    activeInst: null,
    instances: [],
    tags,
    branches: { branches: ["main"], default: "main" },
  };

  sandbox = {
    state,
    document,
    isRemoteAccess: () => false,
    alert: (msg) => alerts.push(String(msg)),
    openModal: (id) => openedModals.push(id),
    closeModal: (id) => closedModals.push(id),
    acquirePending: () => ({ isNew: true, pending: { generation: ++pendingSeq, timedOut: false, promise: null } }),
    isCurrentPending: (gen) => gen === pendingSeq,
    releasePending: () => {},
    scheduleBoundedCreateConfirmation: () => {},
    showBudgetError: () => {},
    api: async (path, opts = {}) => {
      const bodyObj = opts.body ? JSON.parse(opts.body) : null;
      posts.push({ path, method: opts.method || "GET", body: bodyObj });
      return { id: "created-inst-1", status: "starting" };
    },
    refresh: async () => {},
    selectInstance: () => {},
    console: { log() {}, error() {} },
  };
  ctx = vm.createContext(sandbox);
  vm.runInContext(combinedSource, ctx);
  const api = sandbox.__api;

  const els = {
    cmd: document.getElementById("cmd"),
    instName: document.getElementById("instName"),
    instNameOc: document.getElementById("instNameOc"),
    instNameDsh: document.getElementById("instNameDsh"),
    tagButtons: document.getElementById("tagButtons"),
  };
  assert.ok(els.cmd && els.instName && els.tagButtons, "dialog fields must exist in parsed markup");

  const buttons = () => els.tagButtons.querySelectorAll("button");
  const clickButton = (tagId) => {
    const btn = buttons().find((b) => b.dataset.tagId === tagId);
    assert.ok(btn, `expected a template button for ${tagId}`);
    btn.click();
    return btn;
  };

  return { api, state, document, els, buttons, clickButton, posts, alerts, openedModals, closedModals, sandbox };
}

const DEFAULT_TAGS = [
  { id: "docs", command: "pwd", env: {} },
  { id: "dev", command: "pwd", env: {} },
  { id: "review", command: "npm run review", preStart: "npm ci", cwd: "packages/web", env: { CI: "1" } },
  { id: "opencode-web", env: {} },
  { id: "dsh-web", env: {} },
];

test("static markup: Terminal tab has a button group instead of a Template select, CSS side-by-side styles exist", () => {
  const dialogHtml = sliceElement(indexSource, "modal-start-instance");
  assert.ok(!dialogHtml.includes('id="tagSelect"'), "tagSelect must be removed from Start Instance dialog");
  assert.ok(!dialogHtml.includes("onTagChange"), "onTagChange handler must be removed from markup");
  assert.ok(!indexSource.includes('id="tagSelect"'), "no tagSelect element anywhere in index.html");
  assert.ok(!script.includes("onTagChange"), "no onTagChange function or caller remains");

  const terminalPanel = sliceElement(indexSource, "modal-tab-terminal");
  assert.ok(terminalPanel.includes('id="tagButtons"'), "tagButtons container lives in Terminal panel");
  assert.ok(terminalPanel.includes('class="template-buttons"'), "tagButtons uses .template-buttons layout class");

  const cssStart = indexSource.indexOf(".template-buttons {");
  assert.ok(cssStart >= 0, ".template-buttons CSS block must exist");
  const cssBlock = indexSource.slice(cssStart, cssStart + 1400);
  assert.ok(cssBlock.includes("display: flex") && cssBlock.includes("flex-wrap: wrap"), "buttons lay out side-by-side and wrap");
  assert.ok(cssBlock.includes(".template-btn.active"), "selected button has an active visual state");

  const cmdBaseAt = indexSource.indexOf(".template-buttons .template-btn-cmd {");
  assert.ok(cmdBaseAt >= 0 && cmdBaseAt < cssStart + 2000, ".template-btn-cmd base CSS block must exist near template buttons");
  const cmdCss = indexSource.slice(cmdBaseAt, cmdBaseAt + 700);
  assert.ok(cmdCss.includes("display: none"), "command subtitle is hidden by default on hover desktops");
  assert.ok(cmdCss.includes("@media (hover: none)") && cmdCss.includes("display: block") && cmdCss.includes("text-overflow: ellipsis"), "command subtitle becomes visible and ellipsized on touch (hover: none)");
});

test("renderModals renders one side-by-side button per PTY template named by template id, none selected by default", () => {
  const env = createEnv({ tags: DEFAULT_TAGS.map((t) => ({ ...t })) });
  env.api.renderModals();

  const btns = env.buttons();
  assert.deepEqual(btns.map((b) => b.querySelector(".template-btn-name").textContent), ["docs", "dev", "review"], "visible primary label is template id only, excluding web kinds");
  assert.deepEqual(btns.map((b) => b.dataset.tagId), ["docs", "dev", "review"]);
  const expectedAria = ["docs — pwd", "dev — pwd", "review — npm run review"];
  const expectedCmd = ["pwd", "pwd", "npm run review"];
  for (let i = 0; i < btns.length; i++) {
    const b = btns[i];
    assert.equal(b.tagName, "BUTTON");
    assert.equal(b.getAttribute("type"), "button");
    assert.equal(b.getAttribute("aria-pressed"), "false");
    assert.equal(b.classList.contains("active"), false);
    assert.equal(b.getAttribute("aria-label"), expectedAria[i], "aria-label carries full command for screen readers even where title is not shown");
    const cmdEl = b.querySelector(".template-btn-cmd");
    assert.ok(cmdEl, "touch-visible command subtitle element rendered");
    assert.equal(cmdEl.textContent, expectedCmd[i]);
    assert.equal(cmdEl.getAttribute("aria-hidden"), "true", "visual cmd span hidden from AT so untruncated aria-label is the single label");
  }
  assert.ok(btns[2].title.includes("npm run review") && btns[2].title.includes("cwd: packages/web") && btns[2].title.includes("pre: npm ci"), "button tooltip keeps command and tag details");
  assert.equal(env.api.getSelectedTagId(), "");
});

test("templates without a non-blank command omit command subtitle and use bare id aria-label", () => {
  const env = createEnv({ tags: [{ id: "bare", command: "", env: {} }, { id: "blankcmd", command: "   ", env: {} }] });
  env.api.renderModals();

  const btns = env.buttons();
  assert.equal(btns.length, 2);
  for (const b of btns) {
    assert.equal(b.querySelector(".template-btn-cmd"), null, "no empty command subtitle for command-less template");
    assert.equal(b.getAttribute("aria-label"), b.querySelector(".template-btn-name").textContent);
  }
});

test("clicking a button fills Custom Command and Name and selects it; clicking another switches; re-clicking deselects", () => {
  const env = createEnv({ tags: DEFAULT_TAGS.map((t) => ({ ...t })) });
  env.api.renderModals();

  env.clickButton("review");
  assert.equal(env.els.cmd.value, "npm run review");
  assert.equal(env.els.instName.value, "review");
  assert.equal(env.api.getSelectedTagId(), "review");
  assert.deepEqual(env.buttons().filter((b) => b.classList.contains("active")).map((b) => b.dataset.tagId), ["review"]);
  assert.equal(env.buttons().find((b) => b.dataset.tagId === "review").getAttribute("aria-pressed"), "true");

  env.clickButton("dev");
  assert.equal(env.els.cmd.value, "pwd");
  assert.equal(env.els.instName.value, "dev");
  assert.equal(env.api.getSelectedTagId(), "dev");
  assert.deepEqual(env.buttons().filter((b) => b.classList.contains("active")).map((b) => b.dataset.tagId), ["dev"]);

  env.clickButton("dev");
  assert.equal(env.api.getSelectedTagId(), "");
  assert.equal(env.buttons().filter((b) => b.classList.contains("active")).length, 0, "no button active after deselect");
  for (const b of env.buttons()) assert.equal(b.getAttribute("aria-pressed"), "false");

  // Web-ui tags are never valid PTY template button selections even if called directly.
  env.api.onTemplateButtonClick("opencode-web");
  assert.equal(env.api.getSelectedTagId(), "");
  env.api.onTemplateButtonClick("nonexistent");
  assert.equal(env.api.getSelectedTagId(), "");
});

test("Start submits clicked template as tag_id on Terminal tab and empty tag_id when nothing selected", async () => {
  const env = createEnv({ tags: DEFAULT_TAGS.map((t) => ({ ...t })) });
  env.state.activeWT = "wt-abc";
  env.api.promptStartInstance();
  env.api.renderModals();

  assert.equal(env.els.cmd.value, "");
  assert.equal(env.els.instName.value, "");
  assert.equal(env.openedModals.at(-1), "modal-start-instance");

  await env.api.doStartInstance();
  assert.equal(env.posts.length, 1);
  assert.equal(env.posts[0].path, "/api/instances");
  assert.deepEqual(env.posts[0].body, {
    worktree_id: "wt-abc", tag_id: "", command: "", name: "", kind: "",
  });
  assert.deepEqual(env.closedModals, ["modal-start-instance"]);

  env.api.promptStartInstance();
  env.api.renderModals();
  env.clickButton("review");
  await env.api.doStartInstance();
  assert.equal(env.posts[1].body.tag_id, "review");
  assert.equal(env.posts[1].body.command, "npm run review");
  assert.equal(env.posts[1].body.name, "review");
  assert.equal(env.posts[1].body.kind, "");
  assert.deepEqual(env.closedModals, ["modal-start-instance", "modal-start-instance"]);
});

test("OpenCode-Web / DSH-Web tabs keep their own tag_id and are unaffected by Terminal template buttons", async () => {
  const env = createEnv({ tags: DEFAULT_TAGS.map((t) => ({ ...t })) });
  env.api.promptStartInstance();
  env.api.renderModals();
  env.clickButton("docs");
  assert.equal(env.api.getSelectedTagId(), "docs");

  const ocTab = env.document.querySelector('#modal-start-instance .modal-tab[data-tab="opencode-web"]');
  const dshTab = env.document.querySelector('#modal-start-instance .modal-tab[data-tab="dsh-web"]');
  const termTab = env.document.querySelector('#modal-start-instance .modal-tab[data-tab="terminal"]');
  assert.ok(ocTab && dshTab && termTab);

  termTab.classList.remove("active");
  ocTab.classList.add("active");
  await env.api.doStartInstance();
  assert.equal(env.posts[0].body.tag_id, "opencode-web");
  assert.equal(env.posts[0].body.kind, "opencode-web");

  ocTab.classList.remove("active");
  dshTab.classList.add("active");
  await env.api.doStartInstance();
  assert.equal(env.posts[1].body.tag_id, "dsh-web");
  assert.equal(env.posts[1].body.kind, "dsh-web");
});

test("reopening dialog resets prior template selection (unselected default preserved)", async () => {
  const env = createEnv({ tags: DEFAULT_TAGS.map((t) => ({ ...t })) });
  env.api.renderModals();
  env.clickButton("dev");
  assert.equal(env.api.getSelectedTagId(), "dev");

  env.api.promptStartInstance();
  assert.equal(env.api.getSelectedTagId(), "");
  assert.equal(env.els.cmd.value, "");
  assert.equal(env.els.instName.value, "");
  assert.equal(env.buttons().filter((b) => b.classList.contains("active")).length, 0);
  await env.api.doStartInstance();
  assert.equal(env.posts[0].body.tag_id, "");
});

test("2s poll re-renders preserve selection, focus and DOM nodes; tag edits sync cleanly", async () => {
  const env = createEnv({ tags: DEFAULT_TAGS.map((t) => ({ ...t })) });
  env.api.renderModals();
  env.clickButton("review");

  const reviewBtn = env.buttons().find((b) => b.dataset.tagId === "review");
  env.document.activeElement = reviewBtn;

  for (let i = 0; i < 3; i++) env.api.renderModals();
  assert.equal(env.buttons().find((b) => b.dataset.tagId === "review"), reviewBtn, "unchanged poll must not rebuild button nodes");
  assert.equal(env.document.activeElement, reviewBtn, "focus is preserved across poll re-renders");
  assert.equal(env.api.getSelectedTagId(), "review");
  assert.equal(reviewBtn.classList.contains("active"), true);

  env.state.tags = [...env.state.tags, { id: "build", command: "make build", env: {} }];
  env.api.renderModals();
  assert.deepEqual(env.buttons().map((b) => b.querySelector(".template-btn-name").textContent), ["docs", "dev", "review", "build"]);
  assert.equal(env.api.getSelectedTagId(), "review");
  assert.equal(env.buttons().find((b) => b.dataset.tagId === "review").classList.contains("active"), true);

  env.state.tags = env.state.tags.filter((t) => t.id !== "review");
  env.api.renderModals();
  assert.equal(env.buttons().some((b) => b.dataset.tagId === "review"), false);
  assert.equal(env.api.getSelectedTagId(), "", "removed selected template clears selected tag_id");
  await env.api.doStartInstance();
  assert.equal(env.posts[0].body.tag_id, "");

  env.state.tags = [];
  env.api.renderModals();
  assert.equal(env.buttons().length, 0, "no PTY tags renders zero buttons without error");
});

test("template ids with HTML/quotes are escaped and submitted verbatim", async () => {
  const weirdId = 'feat"a<b>&\'c';
  const env = createEnv({ tags: [{ id: weirdId, command: 'echo "<b>" && ls', env: {} }, { id: "plain", command: "ls", env: {} }] });
  env.api.renderModals();

  assert.equal(env.els.tagButtons.querySelectorAll("button").length, 2, "no markup breakout from escaped id");
  assert.equal(env.els.tagButtons.querySelectorAll("script, img, b").length, 0);
  const btn = env.buttons()[0];
  assert.equal(btn.querySelector(".template-btn-name").textContent, weirdId);
  assert.equal(btn.querySelector(".template-btn-cmd").textContent, 'echo "<b>" && ls');
  assert.equal(btn.getAttribute("aria-label"), `${weirdId} — echo "<b>" && ls`);
  assert.equal(btn.dataset.tagId, weirdId);

  btn.click();
  assert.equal(env.api.getSelectedTagId(), weirdId);
  assert.equal(env.els.cmd.value, 'echo "<b>" && ls');
  assert.equal(env.els.instName.value, weirdId);
  await env.api.doStartInstance();
  assert.equal(env.posts[0].body.tag_id, weirdId);
});
