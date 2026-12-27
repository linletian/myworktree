import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import vm from "node:vm";
import { createHash } from "node:crypto";

const here = dirname(fileURLToPath(import.meta.url));
const staticDir = join(here, "..", "static");
const sourceFiles = {
  framework: ["framework.js"],
  renderer: ["kinds", "renderer.js"],
  opencode: ["kinds", "opencode_web.js"],
  dsh: ["kinds", "dsh_web.js"],
};
const shipped = Object.fromEntries(Object.entries(sourceFiles).map(([name, parts]) => [
  name,
  readFileSync(join(staticDir, ...parts), "utf8"),
]));
shipped.index = readFileSync(join(staticDir, "index.html"), "utf8");

function extractInlineSource(html) {
  const dshTag = '<script src="/static/kinds/dsh_web.js"></script>';
  const dshAt = html.indexOf(dshTag);
  assert.ok(dshAt >= 0, "index.html must load dsh_web.js before its inline script");
  const start = html.indexOf("<script>", dshAt + dshTag.length);
  const end = html.indexOf("</script>", start);
  assert.ok(start >= 0 && end > start, "inline script boundaries must exist");
  return html.slice(start + "<script>".length, end);
}

function extractStaticBody(html) {
  const bodyOpen = html.indexOf("<body", html.indexOf("</style>"));
  const firstScript = html.indexOf("<script", bodyOpen);
  assert.ok(bodyOpen >= 0 && firstScript > bodyOpen, "static body boundaries must exist");
  return html.slice(html.indexOf(">", bodyOpen) + 1, firstScript).replace(/<!--[\s\S]*?-->/g, "");
}

const inlineFromDisk = extractInlineSource(shipped.index);
const staticBodyFromDisk = extractStaticBody(shipped.index);
const BASE_NOW = 1700000000000;
const SELF_CHECK_ONLY = process.env.ISSUE167_LIFECYCLE_SELF_CHECK === "1";
const unhandled = [];
process.on("unhandledRejection", (reason) => {
  unhandled.push(String(reason && reason.message ? reason.message : reason).slice(0, 200));
});

const plain = (value) => JSON.parse(JSON.stringify(value));
const clone = (value) => value === undefined ? undefined : plain(value);
const digest = (value) => createHash("sha256").update(value).digest("hex");
const settle = async (rounds = 30) => {
  for (let i = 0; i < rounds; i++) {
    await Promise.resolve();
    await new Promise((resolve) => setImmediate(resolve));
  }
};

function selfCheck(name, fn) {
  test(name, fn);
}

function contract(name, owner, fn) {
  if (SELF_CHECK_ONLY) return;
  test(name, async (t) => {
    await fn(t);
  });
}

function makeChecker() {
  const failures = [];
  return {
    check(fn) {
      try {
        fn();
      } catch (error) {
        if (!error || error.code !== "ERR_ASSERTION") throw error;
        failures.push(String(error.message || error).slice(0, 1200));
      }
    },
    assertClean(context) {
      if (failures.length) {
        assert.fail(`${context} (${failures.length} failed assertions):\n${failures.slice(0, 30).join("\n")}`);
      }
    },
  };
}

function makeClock(startNowMs = BASE_NOW) {
  let now = startNowMs;
  let nextID = 1;
  const timers = [];
  const remove = (id) => {
    const at = timers.findIndex((timer) => timer.id === id);
    if (at >= 0) timers.splice(at, 1);
  };
  const schedule = (fn, ms, interval, args) => {
    const delay = Math.max(0, Number(ms) || 0);
    const timer = { id: nextID++, fn, args, at: now + delay, interval };
    timers.push(timer);
    return timer.id;
  };
  const runTimer = (timer) => {
    if (timer.interval > 0) timer.at = now + timer.interval;
    else remove(timer.id);
    if (typeof timer.fn === "function") timer.fn(...timer.args);
  };
  return {
    now: () => now,
    timers,
    setTimeout: (fn, ms = 0, ...args) => schedule(fn, ms, 0, args),
    clearTimeout: remove,
    setInterval: (fn, ms = 0, ...args) => schedule(fn, ms, Math.max(1, Number(ms) || 0), args),
    clearInterval: remove,
    clearAll() {
      timers.length = 0;
    },
    advance(ms) {
      const target = now + Math.max(0, Number(ms) || 0);
      let guard = 0;
      while (guard++ < 10000) {
        const timer = timers.filter((entry) => entry.at <= target).sort((a, b) => a.at - b.at || a.id - b.id)[0];
        if (!timer) break;
        now = timer.at;
        runTimer(timer);
      }
      if (guard >= 10000) throw new Error("fake clock timer iteration guard reached");
      now = target;
    },
    runNextTimerBatch() {
      const oneShots = timers.filter((entry) => entry.interval === 0);
      if (!oneShots.length) return 0;
      const at = Math.min(...oneShots.map((entry) => entry.at));
      now = Math.max(now, at);
      const batch = oneShots.filter((entry) => entry.at === at).sort((a, b) => a.id - b.id);
      for (const timer of batch) runTimer(timer);
      return batch.length;
    },
  };
}

function makeFetchController(clock) {
  const reqs = [];
  const holds = [];
  const responses = [];
  const pendingHandles = new Set();
  let seq = 0;
  let inFlight = 0;
  let instancesInFlight = 0;
  let maxInFlightInstances = 0;

  const controller = {
    worktrees: [{ id: "wt1", name: "wt1", path: "/synthetic/wt" }],
    instancesSnapshot: { instances: [], replacements: {}, version: 0 },
    dshInfoByID: {},
    ocInfoByID: {},
    reqs,
    fetchLog: reqs,
    get inFlight() { return inFlight; },
    get maxInFlightInstances() { return maxInFlightInstances; },
    resetLog() {
      reqs.length = 0;
      maxInFlightInstances = 0;
    },
  };

  const queryID = (url) => {
    const match = /(?:\?|&)id=([^&]*)/.exec(url);
    return match ? decodeURIComponent(match[1]) : "";
  };
  const defaultBody = (url, method) => {
    const path = url.split("?")[0];
    if (path === "/api/worktrees") return { worktrees: clone(controller.worktrees) };
    if (path === "/api/instances" && method === "GET") return clone(controller.instancesSnapshot);
    if (path === "/api/tags") return { tags: [] };
    if (path === "/api/branches") return { branches: [] };
    if (path === "/api/main") return { branch: "main" };
    if (path === "/api/worktrees/diverged") return {};
    if (path === "/api/monitor/alerts") return { alerts: [] };
    if (path === "/api/instances/dsh/scope" || path === "/api/instances/opencode/scope") {
      return { scope: "in-scope", directory: "" };
    }
    if (path === "/api/instances/dsh") {
      return clone(controller.dshInfoByID[queryID(url)] || {
        iframe_src: "", host: "", port: "19099", version: "0.2.0", version_supported: true,
      });
    }
    if (path === "/api/instances/opencode") {
      return clone(controller.ocInfoByID[queryID(url)] || {
        iframe_src: "", host: "", port: "19099", version: "1.4.0", version_supported: true,
      });
    }
    if (path === "/api/dsh/capability") {
      return { remote_capable: true, version: "0.2.0", min_remote_version: "0.2.0" };
    }
    return {};
  };
  const response = (body, status) => ({
    ok: status >= 200 && status < 300,
    status,
    statusText: status >= 200 && status < 300 ? "OK" : "Error",
    headers: { get: (key) => String(key).toLowerCase() === "content-type" ? "application/json" : null },
    json: async () => clone(body),
    text: async () => JSON.stringify(body),
  });
  const matches = (rule, method, url) => {
    if (rule.method && rule.method !== method) return false;
    if (typeof rule.matcher === "function") return !!rule.matcher(url, method);
    return url.startsWith(rule.matcher);
  };

  controller.holdNext = (method, matcher, body, status = 200) => {
    let requestRecord = null;
    let settled = false;
    let resolveReady;
    let rejectPromise;
    let resolvePromise;
    const promiseReady = new Promise((resolve) => { resolveReady = resolve; });
    const promise = new Promise((resolve, reject) => {
      resolvePromise = resolve;
      rejectPromise = reject;
    });
    promise.catch(() => {});
    const handle = {
      promiseReady,
      promise,
      get requestRecord() { return requestRecord; },
      get url() { return requestRecord ? requestRecord.url : null; },
      get method() { return requestRecord ? requestRecord.method : null; },
      get pending() { return !!requestRecord && requestRecord.pending; },
      _bind(record) {
        requestRecord = record;
        pendingHandles.add(handle);
        resolveReady(record);
      },
      resolve(nextBody = body, nextStatus = status) {
        if (!requestRecord || settled) return;
        settled = true;
        const payload = nextBody === undefined ? defaultBody(requestRecord.url, requestRecord.method) : nextBody;
        finish(requestRecord);
        requestRecord.status = nextStatus;
        resolvePromise(response(clone(payload), nextStatus));
        pendingHandles.delete(handle);
      },
      reject(error) {
        if (!requestRecord || settled) return;
        settled = true;
        finish(requestRecord);
        rejectPromise(error instanceof Error ? error : new Error(String(error)));
        pendingHandles.delete(handle);
      },
    };
    holds.push({ method, matcher, handle });
    return handle;
  };
  controller.respondOnce = (urlPrefix, body, status = 200) => {
    responses.push({ method: null, matcher: urlPrefix, body, status });
  };
  controller.releaseAllPending = () => {
    holds.length = 0;
    responses.length = 0;
    for (const handle of [...pendingHandles]) {
      if (handle.requestRecord) handle.resolve(defaultBody(handle.requestRecord.url, handle.requestRecord.method), 200);
    }
    pendingHandles.clear();
  };

  const finish = (record) => {
    if (!record.pending) return;
    record.pending = false;
    inFlight--;
    if (record.url.split("?")[0] === "/api/instances") instancesInFlight--;
  };
  const attach = (promise) => {
    promise.catch(() => {});
    return promise;
  };
  const fetch = (rawURL, options = {}) => {
    const url = String(rawURL);
    const method = String(options.method || "GET").toUpperCase();
    const record = {
      seq: ++seq,
      url,
      method,
      body: options.body === undefined ? null : String(options.body),
      parsedBody: null,
      status: null,
      pending: true,
      startMs: clock.now(),
    };
    if (typeof record.body === "string") {
      try { record.parsedBody = JSON.parse(record.body); } catch { record.parsedBody = null; }
    }
    reqs.push(record);
    inFlight++;
    if (url.split("?")[0] === "/api/instances") {
      instancesInFlight++;
      maxInFlightInstances = Math.max(maxInFlightInstances, instancesInFlight);
    }
    const holdIndex = holds.findIndex((rule) => matches(rule, method, url));
    if (holdIndex >= 0) {
      const [{ handle }] = holds.splice(holdIndex, 1);
      handle._bind(record);
      return handle.promise;
    }
    const responseIndex = responses.findIndex((rule) => matches(rule, method, url));
    if (responseIndex >= 0) {
      const [rule] = responses.splice(responseIndex, 1);
      return attach(Promise.resolve().then(() => {
        finish(record);
        record.status = rule.status;
        return response(clone(rule.body), rule.status);
      }));
    }
    return attach(Promise.resolve().then(() => {
      const body = defaultBody(url, method);
      finish(record);
      record.status = 200;
      return response(body, 200);
    }));
  };
  controller.fetch = fetch;
  return controller;
}

const VOID_TAGS = new Set([
  "input", "br", "hr", "img", "meta", "link", "area", "base", "col", "embed", "source", "track", "wbr",
  "path", "circle", "rect", "line", "polyline", "polygon", "ellipse", "use",
]);
const decodeEntities = (text) => String(text)
  .replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"')
  .replace(/&#39;/g, "'").replace(/&amp;/g, "&");
const escapeText = (text) => String(text).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const escapeAttribute = (text) => escapeText(text).replace(/"/g, "&quot;");
const dataKey = (name) => name.slice(5).replace(/-([a-z])/g, (_, letter) => letter.toUpperCase());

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

function matchesComplex(el, selector) {
  const tokens = selector.trim().replace(/\s*>\s*/g, " > ").split(/\s+/).filter(Boolean);
  const steps = [];
  let child = false;
  for (const token of tokens) {
    if (token === ">") {
      child = true;
      continue;
    }
    steps.push({ compound: token, combinator: steps.length === 0 ? "" : child ? ">" : " " });
    child = false;
  }
  const visit = (index, node) => {
    if (index < 0) return true;
    if (!node || node.nodeType !== 1 || !matchesCompound(node, steps[index].compound)) return false;
    if (index === 0) return true;
    if (steps[index].combinator === ">") return visit(index - 1, node.parentNode);
    let parent = node.parentNode;
    while (parent && parent.nodeType === 1) {
      if (visit(index - 1, parent)) return true;
      parent = parent.parentNode;
    }
    return false;
  };
  return steps.length > 0 && visit(steps.length - 1, el);
}

const matchesSelector = (el, selector) => selector.split(",").some((part) => part.trim() && matchesComplex(el, part.trim()));
function walkElements(root, callback) {
  for (const child of root.childNodes.slice()) {
    if (child.nodeType !== 1) continue;
    callback(child);
    walkElements(child, callback);
  }
}

function makeDocument(bodyHtml) {
  let document;
  let documentElement;
  let contextProvider = () => null;
  const allIframes = [];

  const connected = (node) => {
    let current = node;
    while (current) {
      if (current === documentElement) return true;
      current = current.parentNode;
    }
    return false;
  };
  const makeText = (text) => {
    const node = { nodeType: 3, _text: String(text), parentNode: null };
    Object.defineProperties(node, {
      textContent: { get() { return this._text; }, set(value) { this._text = String(value ?? ""); } },
      isConnected: { get() { return connected(this); } },
    });
    return node;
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
          const node = makeText(text);
          node.parentNode = top;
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

  function makeElement(tag) {
    const normalized = String(tag).toLowerCase();
    const el = {
      nodeType: 1,
      tagName: normalized.toUpperCase(),
      nodeName: normalized.toUpperCase(),
      parentNode: null,
      childNodes: [],
      attributes: new Map(),
      _classes: new Set(),
      _className: "",
      _listeners: {},
      scrollTop: 0,
      scrollLeft: 0,
      clientWidth: 800,
      clientHeight: 600,
      isContentEditable: false,
    };
    if (normalized === "iframe") Object.assign(el, { _src: "", _srcWrites: 0, _reloadCalls: 0 });
    const setRawAttribute = (key, value) => {
      if (value === null || value === undefined) el.attributes.delete(key);
      else el.attributes.set(key, String(value));
    };
    const syncClass = () => {
      el._className = [...el._classes].join(" ");
      setRawAttribute("class", el._className);
    };
    const booleanProperty = (key) => ({
      get() { return el.hasAttribute(key); },
      set(value) { setRawAttribute(key, value ? "" : null); },
    });
    const stringProperty = (key, fallback = "") => ({
      get() { return el.hasAttribute(key) ? el.attributes.get(key) : fallback; },
      set(value) { setRawAttribute(key, String(value ?? "")); },
    });
    Object.defineProperties(el, {
      id: stringProperty("id"),
      title: stringProperty("title"),
      src: normalized === "iframe" ? {
        get() { return el._src; },
        set(value) {
          el._src = String(value ?? "");
          el._srcWrites++;
          setRawAttribute("src", el._src);
        },
      } : stringProperty("src"),
      type: stringProperty("type"),
      name: stringProperty("name"),
      role: stringProperty("role"),
      value: stringProperty("value"),
      checked: booleanProperty("checked"),
      hidden: booleanProperty("hidden"),
      disabled: booleanProperty("disabled"),
      open: booleanProperty("open"),
      className: {
        get() { return el._className; },
        set(value) {
          el._classes = new Set(String(value ?? "").split(/\s+/).filter(Boolean));
          syncClass();
        },
      },
      isConnected: { get() { return connected(el); } },
      children: { get() { return el.childNodes.filter((node) => node.nodeType === 1); } },
      firstChild: { get() { return el.childNodes[0] || null; } },
      parentElement: { get() { return el.parentNode && el.parentNode.nodeType === 1 ? el.parentNode : null; } },
      options: { get() { return el.children.filter((child) => child.tagName === "OPTION"); } },
      textContent: {
        get() { return el.childNodes.map((node) => node.textContent).join(""); },
        set(value) {
          for (const child of el.childNodes) child.parentNode = null;
          el.childNodes = [];
          if (value !== "" && value !== null && value !== undefined) {
            const node = makeText(String(value));
            node.parentNode = el;
            el.childNodes.push(node);
          }
        },
      },
      innerHTML: {
        get() {
          const serialize = (node) => node.childNodes.map((child) => {
            if (child.nodeType === 3) return escapeText(child.textContent);
            const attrs = [...child.attributes.entries()].map(([key, value]) => ` ${key}="${escapeAttribute(value)}"`).join("");
            const tagName = child.tagName.toLowerCase();
            if (VOID_TAGS.has(tagName)) return `<${tagName}${attrs}>`;
            return `<${tagName}${attrs}>${serialize(child)}</${tagName}>`;
          }).join("");
          return serialize(el);
        },
        set(value) {
          for (const child of el.childNodes) child.parentNode = null;
          el.childNodes = [];
          parseHTML(String(value ?? ""), el);
        },
      },
    });
    el.classList = {
      add(...names) { for (const name of names) el._classes.add(name); syncClass(); },
      remove(...names) { for (const name of names) el._classes.delete(name); syncClass(); },
      contains(name) { return el._classes.has(name); },
      toggle(name, force) {
        const enabled = force === undefined ? !el._classes.has(name) : !!force;
        if (enabled) el._classes.add(name); else el._classes.delete(name);
        syncClass();
        return enabled;
      },
      replace(before, after) {
        if (!el._classes.delete(before)) return false;
        el._classes.add(after);
        syncClass();
        return true;
      },
    };
    el.style = {
      display: "", opacity: "", filter: "", pointerEvents: "", cssText: "",
      setProperty(key, value) { this[key] = String(value); },
      removeProperty(key) { const old = this[key] || ""; delete this[key]; return old; },
      getPropertyValue(key) { return this[key] || ""; },
    };
    el.dataset = new Proxy({}, {
      get(target, key) { return target[key]; },
      set(target, key, value) {
        target[key] = String(value);
        const attribute = "data-" + String(key).replace(/[A-Z]/g, (letter) => "-" + letter.toLowerCase());
        setRawAttribute(attribute, String(value));
        return true;
      },
      deleteProperty(target, key) {
        delete target[key];
        const attribute = "data-" + String(key).replace(/[A-Z]/g, (letter) => "-" + letter.toLowerCase());
        setRawAttribute(attribute, null);
        return true;
      },
    });
    el.getAttribute = (key) => el.attributes.has(key) ? el.attributes.get(key) : null;
    el.hasAttribute = (key) => el.attributes.has(key);
    el.setAttribute = (key, value) => {
      const text = String(value);
      if (key === "class") {
        el.className = text;
        return;
      }
      if (key === "src" && normalized === "iframe") {
        el.src = text;
        return;
      }
      if (["hidden", "disabled", "checked", "open"].includes(key)) {
        setRawAttribute(key, "");
        return;
      }
      setRawAttribute(key, text);
      if (key.startsWith("data-")) el.dataset[dataKey(key)] = text;
    };
    el.removeAttribute = (key) => {
      setRawAttribute(key, null);
      if (key === "class") {
        el._classes.clear();
        el._className = "";
      } else if (key.startsWith("data-")) {
        delete el.dataset[dataKey(key)];
      }
    };
    el.toggleAttribute = (key, force) => {
      const enabled = force === undefined ? !el.hasAttribute(key) : !!force;
      if (enabled) el.setAttribute(key, ""); else el.removeAttribute(key);
      return enabled;
    };
    el.appendChild = (child) => {
      if (child.parentNode) child.parentNode.removeChild(child);
      el.childNodes.push(child);
      child.parentNode = el;
      return child;
    };
    el.insertBefore = (child, reference) => {
      if (!reference) return el.appendChild(child);
      if (child.parentNode) child.parentNode.removeChild(child);
      const at = el.childNodes.indexOf(reference);
      el.childNodes.splice(at < 0 ? el.childNodes.length : at, 0, child);
      child.parentNode = el;
      return child;
    };
    el.removeChild = (child) => {
      const at = el.childNodes.indexOf(child);
      if (at < 0) throw new Error("removeChild target is not a child");
      el.childNodes.splice(at, 1);
      child.parentNode = null;
      return child;
    };
    el.remove = () => { if (el.parentNode) el.parentNode.removeChild(el); };
    el.replaceChildren = (...nodes) => {
      for (const child of el.childNodes) child.parentNode = null;
      el.childNodes = [];
      for (const node of nodes) el.appendChild(node);
    };
    el.hasChildNodes = () => el.childNodes.length > 0;
    el.contains = (node) => {
      let current = node;
      while (current) {
        if (current === el) return true;
        current = current.parentNode;
      }
      return false;
    };
    el.querySelector = (selector) => {
      let found = null;
      walkElements(el, (node) => { if (!found && matchesSelector(node, selector)) found = node; });
      return found;
    };
    el.querySelectorAll = (selector) => {
      const result = [];
      walkElements(el, (node) => { if (matchesSelector(node, selector)) result.push(node); });
      return result;
    };
    el.matches = (selector) => matchesSelector(el, selector);
    el.closest = (selector) => {
      let current = el;
      while (current && current.nodeType === 1) {
        if (matchesSelector(current, selector)) return current;
        current = current.parentNode;
      }
      return null;
    };
    el.addEventListener = (type, listener) => { (el._listeners[type] ||= []).push(listener); };
    el.removeEventListener = (type, listener) => {
      const listeners = el._listeners[type] || [];
      const at = listeners.indexOf(listener);
      if (at >= 0) listeners.splice(at, 1);
    };
    el.dispatchEvent = (event) => {
      event.target ||= el;
      event.currentTarget = el;
      event.preventDefault ||= () => {};
      event.stopPropagation ||= () => {};
      let result;
      for (const listener of (el._listeners[event.type] || []).slice()) {
        result = listener.call(el, event);
      }
      if (typeof el["on" + event.type] === "function") {
        result = el["on" + event.type].call(el, event);
      }
      return result === undefined ? true : result;
    };
    el.click = () => {
      const event = { type: "click", target: el, preventDefault() {}, stopPropagation() {} };
      el.dispatchEvent(event);
      if (typeof el.onclick === "function") return true;
      const code = el.getAttribute("onclick");
      if (!code) return true;
      const provided = contextProvider();
      if (!provided) throw new Error("click attribute requires an initialized vm context");
      provided.sandbox.__tmpEl = el;
      provided.sandbox.__tmpEv = event;
      try {
        return vm.runInContext(`(function(event){${code}\n}).call(__tmpEl, __tmpEv)`, provided.ctx);
      } finally {
        delete provided.sandbox.__tmpEl;
        delete provided.sandbox.__tmpEv;
      }
    };
    el.focus = () => { document.activeElement = el; };
    el.blur = () => { if (document.activeElement === el) document.activeElement = null; };
    el.getBoundingClientRect = () => ({ left: 0, top: 0, right: 800, bottom: 600, width: 800, height: 600, x: 0, y: 0 });
    el.scrollIntoView = () => {};
    el.setSelectionRange = () => {};
    el.select = () => {};
    el.setPointerCapture = () => {};
    el.releasePointerCapture = () => {};
    if (normalized === "iframe") {
      const location = { reload() { el._reloadCalls++; } };
      Object.defineProperty(location, "href", {
        get() { return el._src; },
        set(value) { el.src = value; },
      });
      el.contentWindow = { location };
      allIframes.push(el);
    }
    return el;
  }

  const body = makeElement("body");
  parseHTML(bodyHtml, body);
  documentElement = makeElement("html");
  documentElement.appendChild(body);
  const documentListeners = {};
  document = {
    nodeType: 9,
    body,
    documentElement,
    activeElement: null,
    cookie: "",
    visibilityState: "visible",
    hidden: false,
    readyState: "complete",
    getElementById(id) {
      if (documentElement.id === id) return documentElement;
      let found = null;
      walkElements(documentElement, (node) => { if (!found && node.id === id) found = node; });
      return found;
    },
    createElement: (tag) => makeElement(tag),
    createElementNS: (_namespace, tag) => makeElement(tag),
    createTextNode: (text) => makeText(text),
    querySelector(selector) {
      if (matchesSelector(documentElement, selector)) return documentElement;
      return documentElement.querySelector(selector);
    },
    querySelectorAll(selector) {
      const result = matchesSelector(documentElement, selector) ? [documentElement] : [];
      return result.concat(documentElement.querySelectorAll(selector));
    },
    addEventListener(type, listener) { (documentListeners[type] ||= []).push(listener); },
    removeEventListener(type, listener) {
      const listeners = documentListeners[type] || [];
      const at = listeners.indexOf(listener);
      if (at >= 0) listeners.splice(at, 1);
    },
    dispatchEvent(event) {
      for (const listener of (documentListeners[event.type] || []).slice()) listener.call(document, event);
      return true;
    },
  };
  return {
    document,
    documentElement,
    makeElement,
    allIframes,
    setContextProvider(provider) { contextProvider = provider; },
    clearListeners() {
      for (const key of Object.keys(documentListeners)) delete documentListeners[key];
    },
  };
}

function projectPending(raw) {
  const present = !!(raw && typeof raw === "object");
  return {
    present,
    id: present && raw.id !== undefined ? raw.id : null,
    action: present && raw.action !== undefined ? raw.action : null,
    generation: present && raw.generation !== undefined ? raw.generation : null,
    createPending: present && raw.createPending === true,
    worktreeID: present && raw.worktreeID !== undefined ? raw.worktreeID : null,
  };
}

function projectLastKnown(raw) {
  if (!raw || typeof raw !== "object") return null;
  const entries = {};
  const add = (key, value) => {
    if (!value || typeof value !== "object") return;
    entries[String(key)] = {
      kind: value.kind !== undefined ? value.kind : null,
      worktree_id: value.worktree_id !== undefined ? value.worktree_id : null,
    };
  };
  if (typeof raw.forEach === "function" && typeof raw.get === "function") {
    raw.forEach((value, key) => add(key, value));
  } else {
    for (const key of Object.keys(raw)) add(key, raw[key]);
  }
  return { present: true, entries: plain(entries) };
}

async function createHarness({ startNowMs = BASE_NOW } = {}) {
  const clock = makeClock(startNowMs);
  const controller = makeFetchController(clock);
  const dom = makeDocument(staticBodyFromDisk);
  const rendererCalls = [];
  const alerts = [];
  const confirms = [];
  const consoleErrors = [];
  const windowListeners = {};
  let rendererSequence = 0;
  let confirmResult = true;
  const storage = () => {
    const values = new Map();
    return {
      getItem: (key) => values.has(key) ? values.get(key) : null,
      setItem: (key, value) => values.set(key, String(value)),
      removeItem: (key) => values.delete(key),
      clear: () => values.clear(),
    };
  };
  function HTMLDialogElement() {}
  HTMLDialogElement.prototype.showModal = function () { this.open = true; };
  HTMLDialogElement.prototype.close = function () { this.open = false; };
  const RealDate = Date;
  function FakeDate(...args) {
    return args.length ? new RealDate(...args) : new RealDate(clock.now());
  }
  FakeDate.now = () => clock.now();
  FakeDate.UTC = RealDate.UTC;
  FakeDate.parse = RealDate.parse;
  FakeDate.prototype = RealDate.prototype;
  const sandbox = {
    document: dom.document,
    location: {
      origin: "http://harness.invalid", protocol: "http:", hostname: "harness.invalid", port: "",
      pathname: "/", search: "", hash: "", href: "http://harness.invalid/", replace() {}, assign() {},
    },
    history: { state: null, replaceState(state) { this.state = state; }, pushState(state) { this.state = state; } },
    navigator: { userAgent: "node-harness", platform: "Linux", maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
    screen: { width: 1024, height: 768 },
    innerWidth: 1024,
    innerHeight: 768,
    devicePixelRatio: 1,
    localStorage: storage(),
    sessionStorage: storage(),
    HTMLDialogElement,
    fetch: controller.fetch,
    setTimeout: clock.setTimeout,
    clearTimeout: clock.clearTimeout,
    setInterval: clock.setInterval,
    clearInterval: clock.clearInterval,
    queueMicrotask,
    Date: FakeDate,
    URL,
    URLSearchParams,
    AbortController,
    AbortSignal,
    matchMedia: (media) => ({
      media, matches: false, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {},
    }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} takeRecords() { return []; } },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    WebSocket: class {
      constructor() { this.readyState = 0; }
      send() {} close() {} addEventListener() {} removeEventListener() {}
    },
    EventSource: class {
      constructor() { this.readyState = 0; }
      close() {} addEventListener() {} removeEventListener() {}
    },
    alert(message) { alerts.push(String(message && message.message ? message.message : message)); },
    confirm(message) { confirms.push(String(message)); return confirmResult; },
    console: {
      log() {}, info() {}, warn() {}, debug() {},
      error(...args) { consoleErrors.push(args.map((arg) => String(arg && arg.message ? arg.message : arg)).join(" ").slice(0, 300)); },
    },
    addEventListener(type, listener) { (windowListeners[type] ||= []).push(listener); },
    removeEventListener(type, listener) {
      const listeners = windowListeners[type] || [];
      const at = listeners.indexOf(listener);
      if (at >= 0) listeners.splice(at, 1);
    },
    dispatchEvent(event) {
      for (const listener of (windowListeners[event.type] || []).slice()) listener.call(sandbox, event);
      return true;
    },
    scrollTo() {},
    requestAnimationFrame: (fn) => clock.setTimeout(fn, 16),
    cancelAnimationFrame: clock.clearTimeout,
    focus() {},
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.top = sandbox;
  const ctx = vm.createContext(sandbox);
  dom.setContextProvider(() => ({ ctx, sandbox }));
  walkElements(dom.documentElement, (node) => {
    if (node.tagName === "DIALOG") Object.setPrototypeOf(node, HTMLDialogElement.prototype);
  });

  const ptySessions = [];
  let ptyGetSession = () => null;
  const ptySpy = {
    activate(session) { rendererCalls.push({ renderer: "pty", method: "activate", id: session && session.id, seq: ++rendererSequence }); },
    deactivate(session) { rendererCalls.push({ renderer: "pty", method: "deactivate", id: session && session.id, seq: ++rendererSequence }); },
    destroyFrame(id) { rendererCalls.push({ renderer: "pty", method: "destroyFrame", id, seq: ++rendererSequence }); },
    syncStatus(instance) { rendererCalls.push({ renderer: "pty", method: "syncStatus", id: instance && instance.id, seq: ++rendererSequence }); },
    allSessions() { return ptySessions; },
    getSession(id) { return ptyGetSession(id); },
    cleanup() {},
  };
  sandbox.__ptySpy = ptySpy;
  const loadedSources = {};
  const load = (name, source) => {
    loadedSources[name] = source;
    vm.runInContext(source, ctx, { filename: name + ".js" });
  };
  load("framework", shipped.framework);
  load("renderer", shipped.renderer);
  vm.runInContext('window.registerRenderer("pty", window.__ptySpy); window.__ptyRenderer = window.__ptySpy;', ctx);
  load("opencode", shipped.opencode);
  load("dsh", shipped.dsh);

  const renderers = {
    pty: ptySpy,
    "opencode-web": vm.runInContext('window.KindRenderers["opencode-web"]', ctx),
    "dsh-web": vm.runInContext('window.KindRenderers["dsh-web"]', ctx),
  };
  for (const kind of ["opencode-web", "dsh-web"]) {
    const renderer = renderers[kind];
    for (const method of ["activate", "deactivate", "destroyFrame", "syncStatus", "teardownStopped"]) {
      if (typeof renderer[method] !== "function") continue;
      const original = renderer[method];
      renderer[method] = function (...args) {
        const first = args[0];
        rendererCalls.push({
          renderer: kind,
          method,
          id: first && typeof first === "object" ? first.id : first,
          seq: ++rendererSequence,
        });
        return Reflect.apply(original, this, args);
      };
    }
  }
  load("inline", inlineFromDisk);
  await settle(50);
  clock.clearAll();
  controller.resetLog();
  vm.runInContext(`
    state.activeWT = "wt1";
    state.activeInst = null;
    state.instances = [];
    state.renamingInst = null;
    state.renamingWT = null;
    state.authExpired = false;
    window.__refreshCallsTotal = 0;
    window.__activeRefresh = 0;
    window.__maxActiveRefresh = 0;
    refresh = (function(original) {
      return function(...args) {
        window.__refreshCallsTotal++;
        window.__activeRefresh++;
        window.__maxActiveRefresh = Math.max(window.__maxActiveRefresh, window.__activeRefresh);
        return Promise.resolve(original.apply(this, args)).finally(() => { window.__activeRefresh--; });
      };
    })(refresh);
  `, ctx);

  const call = (expression) => vm.runInContext(expression, ctx);
  const h = {
    ctx,
    sandbox,
    document: dom.document,
    clock,
    controller,
    reqs: controller.reqs,
    fetchLog: controller.reqs,
    rendererCalls,
    renderers,
    ptySpy,
    ptySessions,
    alerts,
    confirms,
    consoleErrors,
    loadedSources,
    call,
    vmFn: (name) => call(`(typeof ${name} === "function" ? ${name} : null)`),
    get: call,
    readPending() {
      const raw = call(`(() => {
        if (typeof pendingAction !== "undefined" && pendingAction != null) return pendingAction;
        if (window.pendingAction != null) return window.pendingAction;
        if (typeof state !== "undefined" && state && state.pendingAction != null) return state.pendingAction;
        return null;
      })()`);
      return projectPending(raw);
    },
    readLastKnown() {
      const raw = call(`(() => {
        if (typeof lastKnownByID !== "undefined" && lastKnownByID != null) return lastKnownByID;
        if (window.lastKnownByID != null) return window.lastKnownByID;
        if (typeof state !== "undefined" && state && state.lastKnownByID != null) return state.lastKnownByID;
        return null;
      })()`);
      return projectLastKnown(raw);
    },
    totalIframeNavActions() {
      return dom.allIframes.reduce((total, frame) => total + frame._srcWrites + frame._reloadCalls, 0);
    },
    currentFrame(kind, id) {
      const renderer = h.renderers[kind];
      const tracked = renderer && renderer._frames && renderer._frames.get(id);
      if (tracked && tracked.isConnected) return tracked;
      const panel = activePanel(h);
      if (!panel) return null;
      const frames = panel.querySelectorAll("iframe").filter((frame) => frame.isConnected);
      return frames.find((frame) => frame.dataset.instance === id) || frames[frames.length - 1] || null;
    },
    setConfirmResult(value) { confirmResult = !!value; },
    setPTYGetSession(fn) { ptyGetSession = fn; },
    seed(instances, activeID = null) {
      sandbox.__seedInstances = clone(instances);
      call(`state.instances = __seedInstances; state.activeInst = ${JSON.stringify(activeID)};`);
      delete sandbox.__seedInstances;
    },
    setSnapshot(instances, replacements = {}, version = 0) {
      controller.instancesSnapshot = { instances: clone(instances), replacements: clone(replacements), version };
    },
    async select(id, advanceMs = 0) {
      call(`selectInstance(${JSON.stringify(id)})`);
      if (advanceMs) clock.advance(advanceMs);
      await settle();
    },
    async refresh() {
      await call("refresh()");
      await settle();
    },
    dispose() {
      controller.releaseAllPending();
      clock.clearAll();
      dom.clearListeners();
      for (const key of Object.keys(windowListeners)) delete windowListeners[key];
    },
  };
  return h;
}

function makeInstance(id, kind = "dsh-web", status = "running", extra = {}) {
  return {
    id,
    worktree_id: "wt1",
    kind,
    status,
    name: `item-${id}`,
    created_at: new RealDateForData(BASE_NOW - 3000).toISOString(),
    ...extra,
  };
}
const RealDateForData = Date;

function countRequests(h, method, prefix) {
  return h.reqs.filter((request) => request.method === method && request.url.startsWith(prefix)).length;
}

function visibleText(node) {
  if (!node) return "";
  if (node.nodeType === 3) return node.textContent;
  if (node.nodeType !== 1) return "";
  if (node.hidden || node.style.display === "none") return "";
  return node.childNodes.map(visibleText).join("");
}

function activePanel(h) {
  const id = h.get("state.activeInst");
  const instance = h.get("state.instances.find((entry) => entry.id === state.activeInst)");
  if (instance && instance.kind === "opencode-web") return h.document.getElementById("opencode-panel");
  if (instance && instance.kind === "dsh-web") return h.document.getElementById("dsh-panel");
  return h.document.getElementById("workspace");
}

function mainText(h) {
  return visibleText(h.document.getElementById("workspace")).replace(/\s+/g, " ").trim();
}

function findTab(h, id) {
  return h.document.getElementById("tabs-container").querySelectorAll(".tab").find((tab) =>
    tab.dataset.instanceId === id || tab.dataset.instance === id || tab.getAttribute("data-instance-id") === id);
}

const actionLabel = (button) => button.textContent.replace(/\s+/g, " ").trim();
function buttonVisible(button) {
  if (!button || button.closest("dialog")) return false;
  let current = button;
  while (current && current.nodeType === 1) {
    if (current.hidden || current.style.display === "none") return false;
    current = current.parentNode;
  }
  return true;
}
const buttonEnabled = (button) => buttonVisible(button) && !button.disabled && button.getAttribute("aria-disabled") !== "true";
function collectActionButtons(h) {
  const result = [];
  for (const root of [h.document.getElementById("instance-actions"), h.document.getElementById("workspace")]) {
    if (!root) continue;
    for (const button of root.querySelectorAll("button")) {
      if (!result.includes(button) && !button.closest("dialog")) result.push(button);
    }
  }
  return result;
}

function actionMatrixProblems(buttons, status, lastError = "") {
  const problems = [];
  const visible = buttons.filter(buttonVisible);
  const enabled = visible.filter(buttonEnabled);
  const has = (list, label) => list.some((button) => actionLabel(button) === label);
  const hasMatching = (list, pattern) => list.some((button) => pattern.test(actionLabel(button)));
  if (["stopped", "failed", "exited"].includes(status)) {
    if (!has(enabled, "Start")) problems.push(`${status}: enabled Start is required`);
    if (has(visible, "Restart")) problems.push(`${status}: visible Restart is forbidden`);
    if (!has(enabled, "Delete")) problems.push(`${status}: enabled Delete is required`);
    if (hasMatching(enabled, /^(Stop|Retry Stop)$/)) problems.push(`${status}: Stop must not be enabled`);
  } else if (["starting", "running", "unhealthy"].includes(status)) {
    if (!has(enabled, "Stop")) problems.push(`${status}: enabled Stop is required`);
    if (has(enabled, "Start")) problems.push(`${status}: Start must not be enabled`);
    if (has(visible, "Restart")) problems.push(`${status}: visible Restart is forbidden`);
    if (has(enabled, "Delete")) problems.push(`${status}: Delete must not be enabled`);
  } else if (status === "stopping") {
    if (has(enabled, "Start")) problems.push("stopping: Start must not be enabled");
    if (has(enabled, "Delete")) problems.push("stopping: Delete must not be enabled");
    if (has(visible, "Restart")) problems.push("stopping: visible Restart is forbidden");
    if (lastError && !hasMatching(enabled, /Retry Stop/)) problems.push("stopping failure: enabled Retry Stop is required");
    if (!lastError && hasMatching(enabled, /Retry Stop/)) problems.push("stopping attempt: Retry Stop must not be enabled");
  }
  return problems;
}

function elapsedPattern(seconds) {
  return new RegExp(`(?:\\b${seconds}\\s*s|\\b${seconds}\\s*sec|0:${seconds}|00:${seconds})`, "i");
}

function cssRuleBlock(selector) {
  const at = shipped.index.indexOf(selector);
  assert.ok(at >= 0, `index.html contains CSS selector ${selector}`);
  const end = shipped.index.indexOf("}", at);
  assert.ok(end > at, `CSS rule for ${selector} has a closing brace`);
  return shipped.index.slice(at, end + 1);
}

function isFrameLoadingShown(h) {
  const panel = activePanel(h);
  if (!panel) return false;
  for (const id of ["dsh-loading", "opencode-loading"]) {
    const overlay = h.document.getElementById(id);
    if (overlay && panel.contains(overlay) && !overlay.hidden && overlay.style.display !== "none") return true;
  }
  const marked = panel.querySelector('[data-frame-state="loading"]');
  if (marked && !marked.hidden && marked.style.display !== "none") return true;
  const markedClass = panel.querySelector(".frame-loading, .loading");
  if (markedClass && !markedClass.hidden && markedClass.style.display !== "none") return true;
  for (const renderer of Object.values(h.renderers)) {
    if (!renderer._frames) continue;
    for (const frame of renderer._frames.values()) {
      if (panel.contains(frame) && (frame.dataset.frameState === "loading" || frame.dataset.navigationState === "loading")) return true;
    }
  }
  return false;
}

function isFrameNotInteractive(h, frame) {
  if (!frame || !frame.isConnected || frame.hidden) return true;
  if (frame.style.pointerEvents === "none" || frame.hasAttribute("inert") || frame.getAttribute("inert") !== null) return true;
  const panel = activePanel(h);
  if (!panel) return true;
  for (const id of ["dsh-loading", "opencode-loading"]) {
    const overlay = h.document.getElementById(id);
    if (overlay && panel.contains(overlay) && !overlay.hidden && overlay.style.display !== "none") return true;
  }
  const loading = panel.querySelector('[data-frame-state="loading"]');
  return !!(loading && !loading.hidden && loading.style.display !== "none");
}

function fireFrameEvent(frame, type) {
  return frame.dispatchEvent({ type, target: frame, preventDefault() {}, stopPropagation() {} });
}

function captureFrameHandlers(frame) {
  const loadListeners = [...(frame._listeners.load || [])];
  const errorListeners = [...(frame._listeners.error || [])];
  const onload = frame.onload;
  const onerror = frame.onerror;
  const fire = (listeners, propertyHandler, type) => {
    const event = { type, target: frame, preventDefault() {}, stopPropagation() {} };
    for (const listener of listeners) listener.call(frame, event);
    if (typeof propertyHandler === "function") propertyHandler.call(frame, event);
  };
  return {
    fireStaleLoad: () => fire(loadListeners, onload, "load"),
    fireStaleError: () => fire(errorListeners, onerror, "error"),
    counts: { load: loadListeners.length + (typeof onload === "function" ? 1 : 0), error: errorListeners.length + (typeof onerror === "function" ? 1 : 0) },
  };
}

function findSubmitButton(h, action) {
  const buttons = collectActionButtons(h);
  if (action === "stop") return buttons.find((button) => /^(Stop|Retry Stop)$/.test(actionLabel(button)) && buttonEnabled(button));
  return buttons.find((button) => /^(Restart|Start)$/.test(actionLabel(button)) && buttonEnabled(button));
}

function findActionButtonAnyState(h, action) {
  const buttons = collectActionButtons(h);
  const pattern = action === "stop" ? /^(Stop|Retry Stop)$/ : /^(Restart|Start)$/;
  return buttons.find((button) => pattern.test(actionLabel(button))) || null;
}

function findStartButton(h) {
  const exact = h.document.getElementById("start-instance-btn");
  if (exact) return exact;
  const modal = h.document.getElementById("modal-start-instance");
  return modal.querySelectorAll("button").find((button) =>
    (button.getAttribute("onclick") || "").includes("doStartInstance") || actionLabel(button) === "Start");
}

function setStartTab(h, tabName) {
  for (const tab of h.document.getElementById("modal-start-instance").querySelectorAll(".modal-tab")) {
    tab.classList.toggle("active", tab.dataset.tab === tabName);
  }
}

selfCheck("self-check: shipped sources loaded whole and body markup parsed from static file", async () => {
  const h = await createHarness();
  try {
    for (const name of ["framework", "renderer", "opencode", "dsh"]) {
      assert.ok(shipped[name].length > 0, `${name} source must be non-empty`);
      assert.equal(h.loadedSources[name], shipped[name], `${name} must execute the exact shipped source`);
      assert.equal(digest(h.loadedSources[name]), digest(shipped[name]), `${name} source digest`);
    }
    assert.equal(h.loadedSources.inline, inlineFromDisk, "inline script must be the exact shipped source");
    for (const marker of ["function refresh", "function selectInstance", "function doStartInstance"]) {
      assert.ok(h.loadedSources.inline.includes(marker), `inline source marker ${marker}`);
    }
    const scriptOrder = ["framework.js", "kinds/renderer.js", "kinds/opencode_web.js", "kinds/dsh_web.js"]
      .map((name) => shipped.index.indexOf(`<script src="/static/${name}"></script>`));
    assert.ok(scriptOrder.every((position, index) => position >= 0 && (index === 0 || position > scriptOrder[index - 1])), "production script order");
    assert.deepEqual(plain(h.get("Object.keys(window.KindRenderers).sort()")), ["dsh-web", "opencode-web", "pty"]);
    for (const name of ["refresh", "selectInstance", "doStartInstance", "stopInstance", "restartInstance", "render"]) {
      assert.equal(typeof h.vmFn(name), "function", `${name} entry point`);
    }
    const dialogIDs = h.document.querySelectorAll("dialog").map((dialog) => dialog.id);
    assert.deepEqual(dialogIDs, [
      "modal-create-wt", "dialog-llm-settings", "modal-import-wt", "modal-start-instance",
      "modal-budget-error", "modal-dsh-missing", "modal-wt-dirty", "modal-monitor",
    ]);
    assert.deepEqual(h.document.getElementById("instance-actions").querySelectorAll("button").map(actionLabel), ["Start", "Stop", "Retry Stop", "Delete"]);
    assert.equal(h.document.querySelector("#modal-start-instance .modal-tab.active").dataset.tab, "terminal");
  } finally {
    h.dispose();
  }
});

selfCheck("self-check: deferred fetch controller holdNext respondOnce and default snapshot work", async () => {
  const h = await createHarness();
  try {
    const instances = [
      makeInstance("alpha-one", "dsh-web", "running"),
      makeInstance("beta-two", "opencode-web", "starting"),
    ];
    h.setSnapshot(instances, { historical: "alpha-one" }, 7);
    const handle = h.controller.holdNext("GET", "/api/instances");
    const promise = h.call("refresh()");
    await settle(5);
    assert.ok(handle.requestRecord, "held request must be issued");
    assert.equal(handle.pending, true);
    assert.ok(h.controller.inFlight >= 1);
    assert.equal(h.controller.maxInFlightInstances, 1);
    handle.resolve(h.controller.instancesSnapshot);
    await promise;
    await settle();
    assert.equal(h.get("state.instances.length"), 2);
    assert.equal(h.get("refreshInFlight"), null);
    assert.equal(h.get("window.__refreshCallsTotal"), 1);
    assert.equal(h.get("window.__activeRefresh"), 0);
    assert.equal(h.get("window.__maxActiveRefresh"), 1);

    h.controller.respondOnce("/api/instances", { instances: [instances[0]], replacements: {}, version: 8 });
    await h.refresh();
    assert.equal(h.get("state.instances.length"), 1, "respondOnce overrides one snapshot");
    await h.refresh();
    assert.equal(h.get("state.instances.length"), 2, "default snapshot resumes after respondOnce");

    h.controller.respondOnce("/api/instances", { id: "created-one" });
    await h.call('api("/api/instances", {method:"POST", body:JSON.stringify({worktree_id:"wt1",kind:"dsh-web"})})');
    const post = h.reqs.find((request) => request.method === "POST" && request.url === "/api/instances");
    assert.ok(post, "POST request log");
    assert.equal(post.parsedBody.worktree_id, "wt1");
    assert.equal(post.parsedBody.kind, "dsh-web");
    assert.equal(h.controller.maxInFlightInstances, 1);
  } finally {
    h.dispose();
  }
});

selfCheck("self-check: fake clock Date now timers and microtask settle are deterministic", async () => {
  const h = await createHarness({ startNowMs: BASE_NOW + 500 });
  try {
    assert.equal(h.get("Date.now()"), BASE_NOW + 500);
    h.clock.advance(1000);
    assert.equal(h.get("Date.now()"), BASE_NOW + 1500);
    h.call(`
      window.__testTimerHits = [];
      window.__onceTimer = setTimeout(() => __testTimerHits.push("once"), 1000);
      window.__cancelTimer = setTimeout(() => __testTimerHits.push("cancel"), 1000);
      window.__repeatTimer = setInterval(() => __testTimerHits.push("repeat"), 500);
      clearTimeout(__cancelTimer);
    `);
    h.clock.advance(499);
    assert.deepEqual(plain(h.get("__testTimerHits")), []);
    h.clock.advance(1);
    assert.deepEqual(plain(h.get("__testTimerHits")), ["repeat"]);
    h.clock.advance(500);
    assert.deepEqual(plain(h.get("__testTimerHits")), ["repeat", "once", "repeat"]);
    h.clock.advance(500);
    h.call('clearInterval(__repeatTimer)');
    h.clock.advance(5000);
    assert.deepEqual(plain(h.get("__testTimerHits")), ["repeat", "once", "repeat", "repeat"]);
    let chained = false;
    Promise.resolve().then(() => { chained = true; });
    await settle(1);
    assert.equal(chained, true, "microtasks settle without wall-clock sleeps");
  } finally {
    h.dispose();
  }
});

selfCheck("self-check: iframe identity load error events and renderer method log work", async () => {
  const h = await createHarness();
  try {
    const instance = makeInstance("frame-alpha", "dsh-web", "running");
    h.seed([instance]);
    h.controller.dshInfoByID[instance.id] = { iframe_src: "/synthetic/frame-alpha/", host: "", port: "19099" };
    await h.select(instance.id, 600);
    const frame = h.renderers["dsh-web"]._frames.get(instance.id);
    assert.ok(frame && frame.tagName === "IFRAME", "real renderer creates an iframe");
    assert.equal(frame.dataset.instance, instance.id);
    assert.equal(frame.isConnected, true);
    assert.notEqual(frame, h.document.createElement("iframe"));
    assert.ok(h.rendererCalls.some((entry) => entry.renderer === "dsh-web" && entry.method === "activate" && entry.id === instance.id));
    let listenerLoads = 0;
    let propertyLoads = 0;
    let errors = 0;
    frame.addEventListener("load", () => { listenerLoads++; });
    frame.onload = () => { propertyLoads++; };
    frame.addEventListener("error", () => { errors++; });
    fireFrameEvent(frame, "load");
    fireFrameEvent(frame, "error");
    assert.deepEqual([listenerLoads, propertyLoads, errors], [1, 1, 1]);
    const captured = captureFrameHandlers(frame);
    captured.fireStaleLoad();
    captured.fireStaleError();
    assert.deepEqual([listenerLoads, propertyLoads, errors], [2, 2, 2]);
    const navBefore = h.totalIframeNavActions();
    frame.src = "/synthetic/navigation-two/";
    frame.contentWindow.location.reload();
    frame.contentWindow.location.href = "/synthetic/navigation-three/";
    assert.equal(h.totalIframeNavActions(), navBefore + 3, "all iframe navigation forms are counted");
    assert.equal(h.currentFrame("dsh-web", instance.id), frame, "currentFrame reacquires the tracked element");
  } finally {
    h.dispose();
  }
});

selfCheck("self-check: core page entry points run happy path with zero console errors and no alerts", async () => {
  const unhandledBefore = unhandled.length;
  const h = await createHarness();
  try {
    const dsh = makeInstance("happy-dsh", "dsh-web", "running");
    const oc = makeInstance("happy-oc", "opencode-web", "starting");
    h.setSnapshot([dsh, oc], {}, 1);
    await h.refresh();
    await h.select(dsh.id, 600);
    assert.equal(h.get("state.activeInst"), dsh.id);
    await h.select(oc.id, 600);
    assert.equal(h.get("state.activeInst"), oc.id);
    assert.equal(h.document.getElementById("opencode-panel").hidden, false);

    setStartTab(h, "opencode-web");
    const created = makeInstance("created-one", "opencode-web", "starting");
    h.controller.respondOnce("/api/instances", { id: created.id, status: "starting" });
    const startPromise = h.call("doStartInstance()");
    await settle(10);
    const createPOST = h.reqs.find((request) => request.method === "POST" && request.url === "/api/instances");
    assert.ok(createPOST, "Start sends one create POST");
    h.setSnapshot([created], {}, 2);
    await startPromise;
    await settle();
    assert.equal(countRequests(h, "POST", "/api/instances"), 1);

    const stopped = makeInstance("restart-old", "dsh-web", "stopped");
    const restarted = makeInstance("restarted-one", "dsh-web", "starting");
    h.seed([stopped], stopped.id);
    h.controller.respondOnce("/api/instances/restart", { id: restarted.id });
    h.setSnapshot([restarted], {}, 3);
    await h.call("restartInstance()");
    await settle();
    assert.equal(h.get("state.activeInst"), restarted.id);

    const running = makeInstance("stop-one", "dsh-web", "running");
    h.seed([running], running.id);
    h.controller.respondOnce("/api/instances/stop", { status: "ok" });
    h.setSnapshot([makeInstance(running.id, running.kind, "stopped")], {}, 4);
    await h.call("stopInstance()");
    await settle();
    assert.equal(h.alerts.length, 0);
    assert.equal(h.consoleErrors.length, 0);
    assert.equal(unhandled.length, unhandledBefore, "no unhandled rejection on happy paths");
  } finally {
    h.dispose();
  }
});

selfCheck("self-check: pure text and selector helper negative checks reject simulated wrong outputs", async () => {
  const h = await createHarness();
  try {
    const stoppedButtons = collectActionButtons(h);
    assert.ok(actionMatrixProblems(stoppedButtons, "stopped").length > 0, "legacy static buttons must be rejected");
    const good = ["Start", "Delete"].map((label) => {
      const button = h.document.createElement("button");
      button.textContent = label;
      return button;
    });
    assert.deepEqual(actionMatrixProblems(good, "stopped"), []);
    good.push(h.document.createElement("button"));
    good[good.length - 1].textContent = "Restart";
    assert.ok(actionMatrixProblems(good, "stopped").some((problem) => problem.includes("Restart")));
    assert.ok(elapsedPattern(23).test("23s"));
    assert.ok(elapsedPattern(23).test("0:23"));
    assert.equal(elapsedPattern(23).test("22s"), false);
    assert.equal(h.document.querySelector("#modal-start-instance .modal-tab.active").dataset.tab, "terminal");
    assert.equal(h.document.querySelector("#modal-start-instance .does-not-exist"), null);

    const pendingShape = h.readPending();
    assert.equal(typeof pendingShape.present, "boolean", "pending reader always returns its shape");
    const knownShape = h.readLastKnown();
    assert.ok(knownShape === null || typeof knownShape.entries === "object", "last-known reader has a stable shape");
    assert.deepEqual(projectPending({ id: "mock-id", action: "stop", generation: 0 }), {
      present: true, id: "mock-id", action: "stop", generation: 0, createPending: false, worktreeID: null,
    });
    const expectedKnown = { present: true, entries: { "mock-id": { kind: "dsh-web", worktree_id: "wt-mock" } } };
    assert.deepEqual(projectLastKnown({ "mock-id": { kind: "dsh-web", worktree_id: "wt-mock" } }), expectedKnown);
    assert.deepEqual(projectLastKnown(new Map([["mock-id", { kind: "dsh-web", worktree_id: "wt-mock" }]])), expectedKnown);

    const hiddenParent = h.document.createElement("div");
    const hiddenChild = h.document.createElement("button");
    hiddenParent.hidden = true;
    hiddenParent.appendChild(hiddenChild);
    assert.equal(buttonVisible(hiddenChild), false, "a hidden ancestor hides its buttons");
    const glyph = h.document.createElement("span");
    glyph.setAttribute("aria-hidden", "true");
    hiddenParent.appendChild(glyph);
    assert.equal(hiddenParent.querySelectorAll('[aria-hidden="true"]').length, 1, "attribute-value selector finds glyphs");
  } finally {
    h.dispose();
  }
});


// Contract owner: T21
// Tab status text on tabs was explicitly removed by owner design revision on 2026-12-24
// (PLAN §5.1 revision + design/status-icon-family.png); state text remains in title/aria-label.
contract("contract: seven-state tab presentation matrix shared across dsh and opencode", "T21", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const labels = {
      starting: "Starting", running: "Running", unhealthy: "Unhealthy", stopping: "Stopping",
      stopped: "Stopped", failed: "Failed", exited: "Exited",
    };
    const observed = {};
    const signatures = new Set();
    for (const kind of ["dsh-web", "opencode-web"]) {
      observed[kind] = {};
      for (const [status, label] of Object.entries(labels)) {
        const id = `matrix-${kind === "dsh-web" ? "ds" : "oc"}-${Object.keys(labels).indexOf(status)}`;
        const instance = makeInstance(id, kind, status, {
          last_error: status === "failed" || status === "unhealthy" ? "synthetic reason" : "",
          exit_code: status === "exited" ? 0 : undefined,
        });
        h.seed([instance]);
        await h.select(id);
        const tab = findTab(h, id);
        checker.check(() => assert.ok(tab, `${kind}/${status}: instance tab must exist`));
        if (!tab) continue;
        const text = visibleText(tab).replace(/\s+/g, " ").trim();
        const title = tab.getAttribute("title") || "";
        const aria = tab.getAttribute("aria-label") || "";
        checker.check(() => assert.equal(tab.dataset.status, status, `${kind}/${status}: tab data-status carries backend state`));
        checker.check(() => assert.ok(text.includes(instance.name), `${kind}/${status}: tab visible text includes instance name; got ${text}`));
        checker.check(() => assert.doesNotMatch(text, new RegExp(`\\b${label}\\b`), `${kind}/${status}: owner revision removes visible status text from tab; got ${text}`));
        checker.check(() => assert.equal(tab.querySelectorAll(".tab-status-label, .tab-status-glyph").length, 0, `${kind}/${status}: no status text/glyph spans on tab`));
        const dot = tab.querySelector(".tab-status");
        checker.check(() => assert.ok(dot && dot.classList.contains(`status-${status}`) && dot.getAttribute("aria-hidden") === "true", `${kind}/${status}: classic 8px status dot carries status-* class and is aria-hidden`));
        checker.check(() => assert.match(cssRuleBlock(`.status-${status} {`), new RegExp(`background:\\s*var\\(--status-${status}\\)`), `${kind}/${status}: dot color token defined (starting must never be transparent)`));
        checker.check(() => assert.ok(new RegExp(`\\b${label}\\b`).test(title) && new RegExp(`\\b${label}\\b`).test(aria), `${kind}/${status}: title and aria-label carry state text (${title} / ${aria})`));
        checker.check(() => assert.ok(title.length > 0 && aria.length > 0, `${kind}/${status}: title and aria non-empty`));
        const indicators = [tab, dot];
        const classText = indicators.filter(Boolean).map((node) => node.className).join(" ");
        checker.check(() => assert.ok(classText.includes(status), `${kind}/${status}: a state-specific class marker is required`));
        signatures.add(classText);
        observed[kind][status] = aria.split(":")[0].trim();
      }
    }
    for (const [status, label] of Object.entries(labels)) {
      checker.check(() => assert.equal(observed["dsh-web"][status], label, `dsh ${status} shared accessible label`));
      checker.check(() => assert.equal(observed["opencode-web"][status], label, `opencode ${status} shared accessible label`));
    }
    checker.check(() => assert.ok(signatures.size >= 5, `state class signatures must distinguish at least five states; got ${signatures.size}`));

    const restarted = makeInstance("matrix-restart", "dsh-web", "starting", { restarted_from: "prior-id" });
    h.seed([restarted]);
    await h.select(restarted.id);
    const restartedTab = findTab(h, restarted.id);
    checker.check(() => assert.ok(restartedTab && restartedTab.dataset.status === "starting" && /\bStarting\b/.test(restartedTab.getAttribute("aria-label") || "") && !/Restarting/.test(visibleText(restartedTab)), "restart-origin tab stays starting dot without text status; panel title carries Restarting"));
    checker.assertClean("seven-state tab presentation matrix");
  } finally {
    h.dispose();
  }
});

// Contract owner: T21
contract("contract: seven-state action button matrix and Retry Stop state", "T21", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const statuses = ["starting", "running", "unhealthy", "stopping", "stopped", "failed", "exited"];
    for (const kind of ["dsh-web", "opencode-web"]) {
      for (const status of statuses) {
        const id = `actions-${kind === "dsh-web" ? "ds" : "oc"}-${statuses.indexOf(status)}`;
        h.seed([makeInstance(id, kind, status)]);
        await h.select(id);
        const problems = actionMatrixProblems(collectActionButtons(h), status);
        checker.check(() => assert.deepEqual(problems, [], `${kind}/${status}: ${problems.join("; ")}`));
      }
      for (const lastError of ["", "synthetic stop failed"]) {
        const id = `retry-${kind === "dsh-web" ? "ds" : "oc"}-${lastError ? "error" : "attempt"}`;
        h.seed([makeInstance(id, kind, "stopping", lastError ? { last_error: lastError, stop_attempt_failed: true } : {})]);
        await h.select(id);
        const problems = actionMatrixProblems(collectActionButtons(h), "stopping", lastError);
        checker.check(() => assert.deepEqual(problems, [], `${kind}/stopping/${lastError ? "failure" : "attempt"}: ${problems.join("; ")}`));
      }
    }
    checker.assertClean("seven-state action button matrix");
  } finally {
    h.dispose();
  }
});

// Contract owner: T21 with T24
contract("contract: seven-state web iframe visibility and interaction matrix", "T21+T24", async () => {
  const checker = makeChecker();
  const statuses = ["starting", "running", "unhealthy", "stopping", "stopped", "failed", "exited"];
  for (const kind of ["dsh-web", "opencode-web"]) {
    for (const status of statuses) {
      const h = await createHarness();
      try {
        const index = statuses.indexOf(status);
        const id = `frame-${kind === "dsh-web" ? "ds" : "oc"}-${index}`;
        const running = makeInstance(id, kind, "running");
        const info = { iframe_src: `/synthetic/f-${kind === "dsh-web" ? "ds" : "oc"}-${index}/`, host: "", port: "19099", version: "1.4.0" };
        if (kind === "dsh-web") h.controller.dshInfoByID[id] = info;
        else h.controller.ocInfoByID[id] = info;
        h.seed([running]);
        await h.select(id, 600);
        const frame0 = h.currentFrame(kind, id);
        checker.check(() => assert.ok(frame0 && frame0.isConnected, `${kind}/${status}: running setup creates a connected iframe`));
        if (!frame0) continue;
        const extra = status === "unhealthy" ? { last_error: "unhealthy-detail-xyz" }
          : status === "exited" ? { exit_code: 0 } : {};
        h.setSnapshot([makeInstance(id, kind, status, extra)], {}, 2);
        await h.refresh();
        const current = h.currentFrame(kind, id) || frame0;
        if (status === "running") {
          fireFrameEvent(current, "load");
          await settle();
          const ready = h.currentFrame(kind, id);
          checker.check(() => assert.ok(ready && ready.isConnected && !ready.hidden, `${kind}/running: loaded iframe remains visible and connected`));
        } else if (status === "unhealthy") {
          checker.check(() => assert.ok((frame0.isConnected || (current && current.isConnected)), `${kind}/unhealthy: existing iframe is preserved`));
          checker.check(() => assert.match(mainText(h), /unhealthy-detail-xyz/, `${kind}/unhealthy: health reason is visible`));
        } else {
          checker.check(() => assert.equal(isFrameNotInteractive(h, current), true, `${kind}/${status}: old iframe is not interactive`));
        }
      } finally {
        h.dispose();
        await settle(5);
      }
    }
  }
  checker.assertClean("seven-state iframe visibility and interaction matrix");
});

// Contract owner: T21
contract("contract: complete repaint clears stale title reason elapsed aria and buttons", "T21", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const id = "repaint-item";
    const checkTab = (current, previous = []) => {
      const tab = findTab(h, id);
      checker.check(() => assert.ok(tab, `${current}: tab exists for ARIA repaint checks`));
      if (!tab) return;
      const title = tab.getAttribute("title") || "";
      const aria = tab.getAttribute("aria-label") || "";
      checker.check(() => assert.ok(title.length > 0, `${current}: title is non-empty`));
      checker.check(() => assert.ok(aria.length > 0, `${current}: aria-label is non-empty`));
      const accessible = `${title} ${aria}`;
      checker.check(() => assert.ok(new RegExp(`\\b${current}\\b`).test(accessible), `${current}: current label appears in title and/or aria-label itself`));
      for (const stale of previous) {
        checker.check(() => assert.doesNotMatch(accessible, new RegExp(`\\b${stale}\\b`), `${current}: title and ARIA clear ${stale}`));
      }
    };
    const show = async (status, extra = {}) => {
      const instance = makeInstance(id, "dsh-web", status, extra);
      h.setSnapshot([instance], {}, 1);
      if (h.get("state.activeInst") !== id) {
        h.seed([instance]);
        await h.select(id);
      } else {
        h.seed([instance], id);
        await h.refresh();
      }
      return instance;
    };
    const starting = await show("starting");
    h.clock.advance(47000);
    await settle();
    const expectedStartSec = Math.round((BASE_NOW + 47000 - Date.parse(starting.created_at)) / 1000);
    checker.check(() => assert.match(mainText(h), /Starting/, "starting panel title"));
    checker.check(() => assert.ok(elapsedPattern(expectedStartSec).test(mainText(h)), `starting panel exposes the computed ${expectedStartSec}-second elapsed value`));
    checkTab("Starting");

    await show("stopped");
    let text = mainText(h);
    checker.check(() => assert.match(text, /\bStopped\b/, "stopped repaint has a Stopped title"));
    checker.check(() => assert.doesNotMatch(text, /\bStarting\b/, "stopped repaint clears Starting"));
    checker.check(() => assert.equal(elapsedPattern(expectedStartSec).test(text), false, "stopped repaint clears the computed elapsed time"));
    const stoppedTab = findTab(h, id);
    checker.check(() => assert.ok(stoppedTab && !stoppedTab.className.includes("status-starting"), "stopped tab clears the starting class"));
    checkTab("Stopped", ["Starting"]);

    await show("failed", { last_error: "fault-alpha-991" });
    text = mainText(h);
    checker.check(() => assert.match(text, /\bFailed\b/, "failed repaint has a Failed title"));
    checker.check(() => assert.match(text, /fault-alpha-991/, "failed repaint shows its reason"));
    checker.check(() => assert.doesNotMatch(text, /\bStopped\b/, "failed repaint clears the Stopped title"));
    checkTab("Failed", ["Stopped"]);

    await show("exited", { exit_code: 0 });
    text = mainText(h);
    checker.check(() => assert.match(text, /\bExited\b/, "exited repaint has an Exited title"));
    checker.check(() => assert.doesNotMatch(text, /fault-alpha-991/, "exited repaint clears the old failure reason"));
    checkTab("Exited", ["Failed"]);

    await show("running");
    text = mainText(h);
    checker.check(() => assert.doesNotMatch(text, /\b(Failed|Exited)\b|fault-alpha-991/, "running repaint clears terminal titles and reason"));
    checker.check(() => assert.deepEqual(actionMatrixProblems(collectActionButtons(h), "running"), [], "running repaint restores the running action matrix"));
    checkTab("Running", ["Failed", "Exited"]);
    checker.assertClean("complete lifecycle repaint");
  } finally {
    h.dispose();
  }
});

// Contract owner: T21
contract("contract: exited exit code zero and nonzero and recovery unconfirmed diagnostics", "T21", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    for (const kind of ["dsh-web", "opencode-web"]) {
      for (const code of [0, 7]) {
        const id = `exit-${kind === "dsh-web" ? "ds" : "oc"}-${code}`;
        h.seed([makeInstance(id, kind, "exited", { exit_code: code })]);
        await h.select(id);
        const text = mainText(h);
        checker.check(() => assert.match(text, /\bExited\b/, `${kind} exited ${code}: title`));
        const exitPattern = new RegExp(`exit(?:_code|\\s+code|\\s*\\(|\\s*:)[^\\d]{0,4}\\b${code}\\b`, "i");
        checker.check(() => assert.ok(exitPattern.test(text), `${kind} exited ${code}: visible exit code; got ${text}`));
      }
      const stoppedID = `plain-stop-${kind === "dsh-web" ? "ds" : "oc"}`;
      h.seed([makeInstance(stoppedID, kind, "stopped")]);
      await h.select(stoppedID);
      checker.check(() => assert.match(mainText(h), /\bStopped\b/, `${kind} ordinary stopped title`));
      checker.check(() => assert.doesNotMatch(mainText(h), /\bExited\b/, `${kind} stopped is not Exited`));
      checker.check(() => assert.doesNotMatch(mainText(h), /unconfirm|not confirmed|not yet confirmed|unverified|not verified/i, `${kind} ordinary stopped has no recovery diagnostic`));

      for (const status of ["stopped", "failed"]) {
        const id = `recovery-${kind === "dsh-web" ? "ds" : "oc"}-${status}`;
        h.seed([makeInstance(id, kind, status, { recovery_unconfirmed: true })]);
        await h.select(id);
        const text = mainText(h);
        checker.check(() => assert.match(text, /unconfirm|not confirmed|not yet confirmed|unverified|not verified|before[^\n]{0,20}restart|previous (?:daemon|run|session)/i, `${kind} ${status}: recovery diagnostic`));
        checker.check(() => assert.doesNotMatch(text, /reclaimed|process cleaned up/i, `${kind} ${status}: no reclaimed-process claim`));
      }
    }
    checker.assertClean("exit codes and recovery diagnostics");
  } finally {
    h.dispose();
  }
});

// Contract owner: T23
contract("contract: pending Stop and Restart synchronously disable submit and merge duplicate calls", "T23", async () => {
  const checker = makeChecker();
  for (const action of ["stop", "restart"]) {
    const h = await createHarness();
    try {
      const id = `pending-${action}-old`;
      const initialStatus = action === "stop" ? "running" : "stopped";
      const instance = makeInstance(id, "dsh-web", initialStatus);
      h.seed([instance]);
      await h.select(id);
      checker.check(() => assert.ok(findSubmitButton(h, action), `${action}: a submit button must be available`));
      const path = `/api/instances/${action}`;
      const handle = h.controller.holdNext("POST", path);
      const first = h.call(`${action}Instance()`);
      first.catch(() => {});
      const currentButton = findActionButtonAnyState(h, action);
      checker.check(() => assert.ok(currentButton && (currentButton.disabled || currentButton.getAttribute("aria-disabled") === "true"), `${action}: its own submit button is disabled synchronously`));
      const pending = h.readPending();
      checker.check(() => assert.equal(pending.present, true, `${action}: pendingAction exists synchronously`));
      checker.check(() => assert.equal(pending.id, instance.id, `${action}: pendingAction carries the instance ID`));
      checker.check(() => assert.ok(action === "stop" ? pending.action === "stop" : ["restart", "start"].includes(pending.action), `${action}: pendingAction carries the action`));
      checker.check(() => assert.ok(pending.generation !== null && pending.generation !== undefined, `${action}: pendingAction carries a generation`));
      checker.check(() => assert.equal(pending.createPending, false, `${action}: existing-instance pending is not createPending`));
      const second = h.call(`${action}Instance()`);
      second.catch(() => {});
      await settle(10);
      checker.check(() => assert.equal(countRequests(h, "POST", path), 1, `${action}: duplicate calls merge into one POST`));
      const resulting = action === "stop"
        ? makeInstance(instance.id, instance.kind, "stopped")
        : makeInstance(`${action}-new`, "dsh-web", "starting");
      h.setSnapshot([resulting], {}, 2);
      handle.resolve(action === "stop" ? { status: "ok" } : { id: resulting.id, status: resulting.status });
      await Promise.allSettled([first, second]);
      await settle();
      checker.check(() => assert.equal(h.readPending().present, false, `${action}: response completion releases pendingAction`));
      checker.check(() => assert.equal(h.alerts.length, 0, `${action}: successful operation has no alert`));
      checker.check(() => assert.equal(h.controller.inFlight, 0, `${action}: all requests settle`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("pending Stop and Restart deduplication");
});

// Contract owner: T23
contract("contract: late operation response does not overwrite manual switch or newer pending generation", "T23", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const old = makeInstance("late-restart-old", "dsh-web", "stopped");
    const other = makeInstance("late-restart-other", "opencode-web", "running");
    h.seed([old, other], old.id);
    await h.select(old.id);
    const handle = h.controller.holdNext("POST", "/api/instances/restart");
    const promise = h.call("restartInstance()");
    promise.catch(() => {});
    checker.check(() => assert.equal(h.readPending().present, true, "manual-switch scenario establishes pendingAction"));
    await settle(5);
    checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/restart"), 1, "restart POST issued"));
    await h.select(other.id);
    checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "manual switch takes effect before the late response"));
    const replacement = makeInstance("late-restart-new", "dsh-web", "starting");
    h.setSnapshot([replacement, other], { [old.id]: replacement.id }, 2);
    handle.resolve({ id: replacement.id, status: "starting" });
    await promise;
    await settle();
    checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "late restart response must not override the user's manual selection"));
    checker.check(() => assert.equal(h.alerts.length, 0, "late successful response has no alert"));
  } finally {
    h.dispose();
    await settle(10);
  }

  const sameID = await createHarness();
  try {
    const instance = makeInstance("same-id-generation", "dsh-web", "stopped");
    sameID.seed([instance]);
    await sameID.select(instance.id);
    const firstHandle = sameID.controller.holdNext("POST", "/api/instances/restart");
    const first = sameID.call("restartInstance()");
    first.catch(() => {});
    const firstPending = sameID.readPending();
    checker.check(() => assert.ok(firstPending.present && firstPending.id === instance.id && firstPending.generation !== null, "first same-ID operation has an identified generation"));
    for (let i = 0; i < 60 && sameID.readPending().present; i++) {
      sameID.clock.advance(1000);
      await settle(3);
    }
    checker.check(() => assert.equal(sameID.readPending().present, false, "bounded confirmation releases the first same-ID operation"));

    sameID.controller.holdNext("POST", "/api/instances/restart");
    const second = sameID.call("restartInstance()");
    second.catch(() => {});
    const secondBefore = sameID.readPending();
    checker.check(() => assert.equal(secondBefore.present, true, "second same-ID operation establishes a new pendingAction"));
    sameID.setSnapshot([instance], {}, 2);
    firstHandle.resolve({ id: "stale-late-server-id", status: "starting" });
    await Promise.allSettled([first]);
    await settle(20);
    const secondAfter = sameID.readPending();
    checker.check(() => assert.equal(secondAfter.present, true, "late first response does not clear the second pendingAction"));
    checker.check(() => assert.equal(secondAfter.id, secondBefore.id, "late first response preserves the second pending ID"));
    checker.check(() => assert.equal(secondAfter.action, secondBefore.action, "late first response preserves the second pending action"));
    checker.check(() => assert.equal(secondAfter.generation, secondBefore.generation, "late first response preserves the second pending generation"));
    checker.check(() => assert.notEqual(sameID.get("state.activeInst"), "stale-late-server-id", "late first response cannot select its stale server ID"));
    checker.check(() => assert.equal(countRequests(sameID, "POST", "/api/instances/restart"), 2, "two explicit operations produce exactly two POSTs"));
  } finally {
    sameID.dispose();
    await settle(10);
  }
  checker.assertClean("late operation response selection and generation guards");
});

// Contract owner: T23
contract("contract: pending releases on status confirmation and bounded timeout shows unconfirmed only", "T23", async () => {
  const checker = makeChecker();
  const confirmed = await createHarness();
  try {
    const instance = makeInstance("status-release", "dsh-web", "running");
    confirmed.seed([instance], instance.id);
    await confirmed.select(instance.id);
    const handle = confirmed.controller.holdNext("POST", "/api/instances/stop");
    const promise = confirmed.call("stopInstance()");
    promise.catch(() => {});
    const pendingBefore = confirmed.readPending();
    checker.check(() => assert.ok(pendingBefore.present && pendingBefore.id === instance.id && pendingBefore.action === "stop", "stop establishes its identified pendingAction before polling"));
    confirmed.setSnapshot([makeInstance(instance.id, instance.kind, "stopped")], {}, 2);
    await confirmed.refresh();
    checker.check(() => assert.equal(confirmed.readPending().present, false, "polled stopped status releases pending before the POST responds"));
    const text = mainText(confirmed) + " " + visibleText(confirmed.document.getElementById("instance-actions"));
    checker.check(() => assert.match(text, /\bStopped\b/, "polled stopped status renders without waiting for the POST response"));
    checker.check(() => assert.doesNotMatch(text, /unconfirmed|not confirmed|not yet confirmed/i, "status-confirmed release has no unconfirmed notice"));
    handle.resolve({ status: "ok" });
    await promise.catch(() => {});
    await settle();
    checker.check(() => assert.equal(confirmed.alerts.length, 0, "status-confirmed stop has no alert"));
  } finally {
    confirmed.dispose();
    await settle(10);
  }

  const bounded = await createHarness();
  try {
    const instance = makeInstance("bounded-release", "dsh-web", "running");
    bounded.seed([instance], instance.id);
    // Controller GET snapshot mirrors the row because Stop S1 timeout now triggers one refresh().
    bounded.setSnapshot([instance], {}, 1);
    await bounded.select(instance.id);
    bounded.controller.holdNext("POST", "/api/instances/stop");
    const promise = bounded.call("stopInstance()");
    promise.catch(() => {});
    for (let i = 0; i < 30; i++) {
      bounded.clock.advance(2000);
      await settle(5);
    }
    await bounded.refresh();
    const text = mainText(bounded) + " " + visibleText(bounded.document.getElementById("instance-actions"));
    checker.check(() => assert.equal(countRequests(bounded, "POST", "/api/instances/stop"), 1, "bounded confirmation never resends Stop"));
    checker.check(() => assert.match(text, /unconfirmed|not confirmed|not yet confirmed|could not confirm|unverified|not verified/i, "bounded confirmation displays an unconfirmed result"));
    // T24 removes the renderer's independent 60-second startup-failure conclusion;
    // a correct implementation therefore never emits that wording in this window.
    checker.check(() => assert.doesNotMatch(text, /startup timed out|failed to start|start failed|stop failed|stopped successfully/i, "bounded confirmation does not infer success or failure"));
    checker.assertClean("pending status release and bounded confirmation");
  } finally {
    bounded.dispose();
    await settle(10);
  }
});


// Contract owner: T23
contract("contract: createPending before first await blocks double click during dsh capability check and maps server id", "T23", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    h.call("isRemoteAccess = () => true");
    h.call('state.activeWT = "wt-cap-remote-1"');
    setStartTab(h, "dsh-web");
    const capability = h.controller.holdNext("GET", "/api/dsh/capability");
    const create = h.controller.holdNext("POST", "/api/instances");
    const first = h.call("doStartInstance()");
    const second = h.call("doStartInstance()");
    first.catch(() => {});
    second.catch(() => {});
    const startButton = findStartButton(h);
    checker.check(() => assert.equal(startButton.disabled, true, "Start is disabled synchronously before the capability await"));
    const createPending = h.readPending();
    checker.check(() => assert.equal(createPending.present, true, "createPending exists before the capability await"));
    checker.check(() => assert.equal(createPending.createPending, true, "pending is marked createPending"));
    checker.check(() => assert.equal(createPending.action, "create", "createPending carries the create action"));
    checker.check(() => assert.equal(createPending.worktreeID, "wt-cap-remote-1", "createPending carries its worktree ID"));
    checker.check(() => assert.ok(createPending.generation !== null && createPending.generation !== undefined, "createPending carries a generation"));
    checker.check(() => assert.equal(createPending.id, null, "createPending has no server ID yet"));
    await settle(5);
    checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances"), 0, "capability gate precedes create POST"));
    capability.resolve({ remote_capable: true, version: "0.2.0", min_remote_version: "0.2.0" });
    await settle(20);
    checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances"), 1, "double click during capability check sends exactly one POST"));
    const created = makeInstance("server-created-9", "dsh-web", "starting");
    h.setSnapshot([created], {}, 2);
    if (create.requestRecord) create.resolve({ id: created.id, status: "starting" });
    await Promise.allSettled([first, second]);
    await settle();
    checker.check(() => assert.equal(h.get("state.activeInst"), created.id, "create response maps to the server instance ID"));
    checker.check(() => assert.equal(h.readPending().present, false, "successful server-ID mapping releases createPending"));
    checker.check(() => assert.equal(startButton.disabled, false, "createPending releases after success"));
    checker.check(() => assert.equal(h.alerts.length, 0, "successful create has no alert"));
    checker.assertClean("createPending capability-window deduplication");
  } finally {
    h.dispose();
  }
});

// Contract owner: T23
contract("contract: createPending network ambiguity and explicit error never auto resend and release pending", "T23", async () => {
  const checker = makeChecker();
  const ambiguous = await createHarness();
  try {
    ambiguous.call("isRemoteAccess = () => false");
    setStartTab(ambiguous, "dsh-web");
    const create = ambiguous.controller.holdNext("POST", "/api/instances");
    const promise = ambiguous.call("doStartInstance()");
    promise.catch(() => {});
    const startButton = findStartButton(ambiguous);
    checker.check(() => assert.equal(startButton.disabled, true, "network-ambiguous create disables Start synchronously"));
    await settle(5);
    const beforeRefresh = countRequests(ambiguous, "GET", "/api/instances");
    create.reject(new Error("synthetic network connection reset"));
    await promise;
    await settle();
    for (let i = 0; i < 30; i++) {
      ambiguous.clock.advance(2000);
      await settle(5);
    }
    checker.check(() => assert.equal(countRequests(ambiguous, "POST", "/api/instances"), 1, "network ambiguity never auto-resends create"));
    checker.check(() => assert.ok(countRequests(ambiguous, "GET", "/api/instances") > beforeRefresh, "network ambiguity performs bounded confirmation refreshes"));
    checker.check(() => assert.equal(startButton.disabled, false, "network-ambiguous createPending releases after its bounded confirmation"));
    checker.check(() => assert.equal(ambiguous.readPending().present, false, "network-ambiguous pendingAction record releases after bounded confirmation"));
    checker.check(() => assert.equal(ambiguous.alerts.length, 0, "network ambiguity is not reported as a definite failure alert"));
  } finally {
    ambiguous.dispose();
  }

  const explicit = await createHarness();
  try {
    explicit.call("isRemoteAccess = () => false");
    setStartTab(explicit, "dsh-web");
    const create = explicit.controller.holdNext("POST", "/api/instances");
    const first = explicit.call("doStartInstance()");
    first.catch(() => {});
    await settle(5);
    create.resolve({ error: "synthetic invalid worktree" }, 400);
    await first;
    await settle();
    const startButton = findStartButton(explicit);
    checker.check(() => assert.equal(startButton.disabled, false, "explicit server error releases createPending"));
    checker.check(() => assert.equal(explicit.readPending().present, false, "explicit-error pendingAction record releases with the error"));
    checker.check(() => assert.equal(countRequests(explicit, "POST", "/api/instances"), 1, "explicit error never auto-resends"));
    const created = makeInstance("explicit-retry-created", "dsh-web", "starting");
    explicit.controller.respondOnce("/api/instances", { id: created.id, status: "starting" });
    explicit.setSnapshot([created], {}, 2);
    await explicit.call("doStartInstance()");
    await settle();
    checker.check(() => assert.equal(countRequests(explicit, "POST", "/api/instances"), 2, "an explicit later click can create after the old pending is released"));
    checker.assertClean("createPending ambiguity and explicit error handling");
  } finally {
    explicit.dispose();
  }
});

// Contract owner: T23
// Two vm contexts prove realm-local createPending independence. Shared storage,
// BroadcastChannel, and server-side cross-tab deduplication are outside this
// harness; PLAN deliberately defines no cross-tab idempotency key.
contract("contract: two browser pages have independent createPending and do not merge creates", "T23", async () => {
  const checker = makeChecker();
  const firstPage = await createHarness();
  const secondPage = await createHarness();
  try {
    const createHandles = new Map();
    for (const h of [firstPage, secondPage]) {
      h.call("isRemoteAccess = () => false");
      setStartTab(h, "dsh-web");
      createHandles.set(h, h.controller.holdNext("POST", "/api/instances"));
    }
    const first = firstPage.call("doStartInstance()");
    const second = secondPage.call("doStartInstance()");
    first.catch(() => {});
    second.catch(() => {});
    checker.check(() => assert.equal(findStartButton(firstPage).disabled, true, "first page owns its createPending"));
    checker.check(() => assert.equal(findStartButton(secondPage).disabled, true, "second page owns its createPending"));
    await settle(10);
    checker.check(() => assert.equal(countRequests(firstPage, "POST", "/api/instances"), 1, "first page sends one create"));
    checker.check(() => assert.equal(countRequests(secondPage, "POST", "/api/instances"), 1, "second page sends one independent create"));
    const firstCreated = makeInstance("tab-one-inst", "dsh-web", "starting");
    const secondCreated = makeInstance("tab-two-inst", "dsh-web", "starting");
    firstPage.setSnapshot([firstCreated], {}, 2);
    secondPage.setSnapshot([secondCreated], {}, 2);
    checker.check(() => assert.ok(createHandles.get(firstPage).requestRecord && createHandles.get(secondPage).requestRecord, "both page POST handles exist"));
    createHandles.get(firstPage).resolve({ id: firstCreated.id, status: "starting" });
    createHandles.get(secondPage).resolve({ id: secondCreated.id, status: "starting" });
    await Promise.allSettled([first, second]);
    await settle();
    checker.check(() => assert.equal(firstPage.get("state.activeInst"), firstCreated.id, "first page selects its own server ID"));
    checker.check(() => assert.equal(secondPage.get("state.activeInst"), secondCreated.id, "second page selects its own server ID"));
    checker.assertClean("independent browser-page createPending");
  } finally {
    firstPage.dispose();
    secondPage.dispose();
  }
});

// Contract owner: T21 with T24
contract("contract: starting elapsed from created_at survives switch and slow start never fabricates failure", "T21+T24", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  const id = "id-alpha";
  const other = makeInstance("id-beta", "opencode-web", "running");
  const starting = makeInstance(id, "dsh-web", "starting");
  try {
    h.seed([starting, other]);
    await h.select(id);
    h.clock.advance(20000);
    await settle();
    let text = mainText(h);
    checker.check(() => assert.match(text, /Starting/, "starting title remains visible"));
    checker.check(() => assert.ok(elapsedPattern(23).test(text), `elapsed uses created_at after 20 seconds; got ${text}`));
    await h.select(other.id);
    await h.select(id);
    h.clock.advance(5000);
    await settle();
    text = mainText(h);
    checker.check(() => assert.ok(elapsedPattern(28).test(text), `switching tabs does not reset created_at elapsed; got ${text}`));
  } finally {
    h.dispose();
  }

  const reloaded = await createHarness({ startNowMs: BASE_NOW + 25000 });
  try {
    reloaded.seed([starting, other]);
    await reloaded.select(id);
    reloaded.clock.advance(5000);
    await settle();
    let text = mainText(reloaded);
    checker.check(() => assert.ok(elapsedPattern(33).test(text), `a fresh page keeps created_at elapsed across reload; got ${text}`));
    reloaded.clock.advance(65000);
    await settle();
    text = mainText(reloaded);
    checker.check(() => assert.match(text, /Starting/, "slow backend starting remains Starting"));
    checker.check(() => assert.doesNotMatch(text, /Startup timed out|failed to start|start failed|did not start/i, "slow start never fabricates process failure"));
    checker.check(() => assert.doesNotMatch(text, /\d+\s*%/, "slow start never fabricates a percentage"));
    checker.assertClean("created_at elapsed and slow-start presentation");
  } finally {
    reloaded.dispose();
  }
});

// Contract owner: T24
contract("contract: frame loading tracks iframe document load with navigation generation", "T24", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const instance = makeInstance("navigation-item", "dsh-web", "running");
    h.seed([instance]);
    const info = h.controller.holdNext("GET", "/api/instances/dsh?id=");
    await h.select(instance.id);
    const frame = h.currentFrame("dsh-web", instance.id);
    checker.check(() => assert.ok(frame, "activation creates the tracked iframe"));
    fireFrameEvent(frame, "load");
    checker.check(() => assert.equal(isFrameLoadingShown(h), true, "initial empty-document load does not ready the frame"));
    info.resolve({ iframe_src: "/synthetic/frame-a/", host: "", port: "19099", version: "1.4.0" });
    await settle();
    const runningTab = () => findTab(h, instance.id);
    checker.check(() => assert.ok(runningTab() && runningTab().dataset.status === "running" && /\bRunning\b/.test(runningTab().getAttribute("aria-label") || ""), "document loading does not change the Running process tab"));
    checker.check(() => assert.doesNotMatch(visibleText(runningTab()), /\b(Failed|Running)\b/, "document loading never paints failure or a text status label on the tab"));
    checker.check(() => assert.equal(isFrameLoadingShown(h), true, "iframe loading stays visible until the navigated document loads"));
    const navigated = h.currentFrame("dsh-web", instance.id);
    fireFrameEvent(navigated, "load");
    await settle();
    const ready = h.currentFrame("dsh-web", instance.id);
    checker.check(() => assert.equal(isFrameLoadingShown(h), false, "current navigation load readies the frame"));
    checker.check(() => assert.ok(ready && ready.hidden === false, "current ready iframe is visible"));
  } finally {
    h.dispose();
    await settle(10);
  }

  const reloaded = await createHarness();
  try {
    const instance = makeInstance("slow-navigation", "dsh-web", "running");
    reloaded.controller.dshInfoByID[instance.id] = { iframe_src: "/synthetic/slow-nav/", host: "", port: "19099", version: "1.4.0" };
    reloaded.seed([instance]);
    await reloaded.select(instance.id);
    let reloadButton = null;
    for (let i = 0; i < 45; i++) {
      reloaded.clock.advance(2000);
      await settle(5);
      reloadButton = reloaded.document.getElementById("workspace").querySelectorAll("button").find((button) =>
        buttonVisible(button) && buttonEnabled(button) && /^Reload\b/.test(actionLabel(button)));
      if (reloadButton) break;
    }
    checker.check(() => assert.ok(reloadButton, "long document loading offers an enabled Reload control"));
    checker.check(() => assert.doesNotMatch(mainText(reloaded), /Startup timed out|failed to start|start failed/i, "long document loading never invents process failure"));
    if (reloadButton) {
      const frameBefore = reloaded.currentFrame("dsh-web", instance.id);
      checker.check(() => assert.ok(frameBefore, "Reload scenario has a current iframe"));
      if (frameBefore) {
        const stale = captureFrameHandlers(frameBefore);
        checker.check(() => assert.ok(stale.counts.load + stale.counts.error > 0, "current navigation registers load/error handlers"));
        const navBefore = reloaded.totalIframeNavActions();
        reloadButton.click();
        await settle();
        checker.check(() => assert.ok(reloaded.totalIframeNavActions() > navBefore, "Reload performs a real iframe navigation action"));
        checker.check(() => assert.equal(isFrameLoadingShown(reloaded), true, "Reload synchronously starts a new loading generation"));
        stale.fireStaleLoad();
        stale.fireStaleError();
        if (reloaded.currentFrame("dsh-web", instance.id) !== frameBefore) fireFrameEvent(frameBefore, "load");
        await settle();
        checker.check(() => assert.equal(isFrameLoadingShown(reloaded), true, "old navigation callbacks cannot complete the Reload generation"));
        const tab = findTab(reloaded, instance.id);
        checker.check(() => assert.ok(tab && tab.dataset.status === "running" && /\bRunning\b/.test(tab.getAttribute("aria-label") || ""), "old navigation callbacks preserve Running"));
        const frameNow = reloaded.currentFrame("dsh-web", instance.id);
        checker.check(() => assert.ok(frameNow, "Reload scenario reacquires its current iframe"));
        if (frameNow) {
          fireFrameEvent(frameNow, "load");
          await settle();
          checker.check(() => assert.equal(isFrameLoadingShown(reloaded), false, "current Reload generation completes on its own load"));
          checker.check(() => assert.ok(tab && tab.dataset.status === "running" && /\bRunning\b/.test(tab.getAttribute("aria-label") || ""), "Reload ready state remains independent of Running"));
        }
      }
    }
    checker.assertClean("iframe navigation generation and real Reload");
  } finally {
    reloaded.dispose();
    await settle(10);
  }
});

// Contract owner: T22
contract("contract: refresh resolves replacement before auto select using last known kind teardown", "T22", async () => {
  const checker = makeChecker();
  const scenarios = [
    {
      name: "unique successor",
      oldID: "old-a",
      newID: "new-b",
      initial: [makeInstance("old-a", "dsh-web", "running")],
      next: [makeInstance("new-b", "dsh-web", "starting")],
      replacements: { "old-a": "new-b" },
    },
    {
      name: "residual old row",
      oldID: "old-residual",
      newID: "new-residual",
      initial: [makeInstance("old-residual", "dsh-web", "running"), makeInstance("unrelated-c", "opencode-web", "running")],
      next: [makeInstance("old-residual", "dsh-web", "stopped"), makeInstance("new-residual", "dsh-web", "starting"), makeInstance("unrelated-c", "opencode-web", "running")],
      replacements: { "old-residual": "new-residual" },
    },
    {
      name: "last-known disappeared row",
      oldID: "old-d",
      newID: "new-d",
      initial: [makeInstance("old-d", "dsh-web", "running"), makeInstance("unrelated-c", "opencode-web", "running")],
      next: [makeInstance("unrelated-c", "opencode-web", "running"), makeInstance("new-d", "dsh-web", "starting")],
      replacements: { "old-d": "new-d" },
    },
  ];
  for (const scenario of scenarios) {
    const h = await createHarness();
    try {
      h.seed(scenario.initial, scenario.oldID);
      await h.select(scenario.oldID, 600);
      h.rendererCalls.length = 0;
      h.setSnapshot(scenario.next, scenario.replacements, 2);
      await h.refresh();
      checker.check(() => assert.equal(h.get("state.activeInst"), scenario.newID, `${scenario.name}: replacement resolves before ordinary auto-select`));
      const calls = h.rendererCalls;
      const activateAt = calls.findIndex((entry) => entry.method === "activate" && entry.id === scenario.newID);
      const destroyAt = calls.findIndex((entry) => entry.renderer === "dsh-web" && entry.method === "destroyFrame" && entry.id === scenario.oldID);
      const deactivateAt = calls.findIndex((entry) => entry.renderer === "dsh-web" && entry.method === "deactivate");
      checker.check(() => assert.ok(activateAt >= 0, `${scenario.name}: successor is activated`));
      checker.check(() => assert.ok(destroyAt >= 0 && destroyAt < activateAt, `${scenario.name}: old frame is destroyed before successor activation`));
      checker.check(() => assert.ok(deactivateAt >= 0 && deactivateAt < activateAt, `${scenario.name}: last-known renderer is deactivated before successor activation`));
    } finally {
      h.dispose();
    }
  }
  checker.assertClean("replacement-before-auto-select ordering");
});

// Contract owner: T22
contract("contract: replacement single hop consecutive and last known metadata reclaimed after notfound and delete", "T22", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const old = makeInstance("r0", "dsh-web", "running");
    const other = makeInstance("other-run", "opencode-web", "running");
    const current = makeInstance("r2", "dsh-web", "starting");
    h.seed([old, other], old.id);
    await h.select(old.id, 600);
    h.setSnapshot([old, other], {}, 1);
    await h.refresh();
    const knownInitial = h.readLastKnown();
    checker.check(() => assert.ok(knownInitial && knownInitial.present, "ordinary refresh maintains lastKnownByID"));
    checker.check(() => assert.ok(knownInitial && knownInitial.entries[old.id] && knownInitial.entries[old.id].kind === "dsh-web", "lastKnownByID records the visible dsh instance and kind"));

    h.setSnapshot([current, other], { r0: "r2", r1: "r2" }, 2);
    await h.refresh();
    checker.check(() => assert.equal(h.get("state.activeInst"), "r2", "single-hop aliases resolve directly to the current ID"));
    const knownAfterReplace = h.readLastKnown();
    checker.check(() => assert.ok(knownAfterReplace && knownAfterReplace.present && !("r0" in knownAfterReplace.entries), "completed replacement reclaims the old r0 metadata"));
    h.rendererCalls.length = 0;
    for (let i = 0; i < 2; i++) {
      h.setSnapshot([current, other], { r0: "r2", r1: "r2" }, 3 + i);
      await h.refresh();
    }
    checker.check(() => assert.equal(h.get("state.activeInst"), "r2", "completed aliases never pull selection back to history"));
    checker.check(() => assert.equal(h.rendererCalls.some((entry) => entry.method === "activate" && entry.id === "r0"), false, "old renderer metadata never reactivates r0"));
    checker.check(() => assert.equal(h.renderers["dsh-web"]._frames.has("r0"), false, "no old iframe is recreated"));

    h.setSnapshot([other], {}, 5);
    await h.refresh();
    checker.check(() => assert.notEqual(h.get("state.activeInst"), "r0", "deleted alias target never resurrects r0"));
    const knownAfterDelete = h.readLastKnown();
    checker.check(() => assert.ok(knownAfterDelete && knownAfterDelete.present && !("r2" in knownAfterDelete.entries), "delete and confirmed not-found reclaim the current r2 metadata"));
    checker.check(() => assert.ok(knownAfterDelete && !("r0" in knownAfterDelete.entries), "deleting the alias target also keeps r0 reclaimed"));
    const later = makeInstance("later-new", "dsh-web", "starting");
    h.setSnapshot([other, later], {}, 6);
    await h.refresh();
    checker.check(() => assert.equal(h.rendererCalls.some((entry) => entry.method === "activate" && entry.id === "r0"), false, "later snapshots do not recreate reclaimed old metadata"));
    checker.assertClean("single-hop replacement and metadata reclamation");
  } finally {
    h.dispose();
    await settle(10);
  }
});


// Contract owner: T22
contract("contract: late 410 follows replacement only when generation and selection still current", "T22+T23", async () => {
  const checker = makeChecker();
  const current = await createHarness();
  try {
    const old = makeInstance("old-c", "dsh-web", "stopped");
    const other = makeInstance("other-r", "opencode-web", "running");
    current.seed([old, other], old.id);
    await current.select(old.id);
    const handle = current.controller.holdNext("POST", "/api/instances/restart");
    const promise = current.call("restartInstance()");
    promise.catch(() => {});
    await settle(5);
    const successor = makeInstance("new-c", "dsh-web", "starting");
    current.setSnapshot([successor, other], { "old-c": "new-c" }, 2);
    handle.resolve({ error: "instance_replaced", id: old.id, new_id: successor.id }, 410);
    await promise;
    await settle();
    checker.check(() => assert.equal(current.get("state.activeInst"), successor.id, "current-generation 410 follows its replacement"));
    checker.check(() => assert.equal(current.alerts.length, 0, "replacement convergence does not use alert"));
  } finally {
    current.dispose();
  }

  const switched = await createHarness();
  try {
    const old = makeInstance("old-d-late", "dsh-web", "stopped");
    const other = makeInstance("other-current", "opencode-web", "running");
    switched.seed([old, other], old.id);
    await switched.select(old.id);
    const handle = switched.controller.holdNext("POST", "/api/instances/restart");
    const promise = switched.call("restartInstance()");
    promise.catch(() => {});
    await settle(5);
    await switched.select(other.id);
    const successor = makeInstance("new-d-late", "dsh-web", "starting");
    switched.setSnapshot([successor, other], { [old.id]: successor.id }, 2);
    handle.resolve({ error: "instance_replaced", id: old.id, new_id: successor.id }, 410);
    await promise;
    await settle();
    checker.check(() => assert.equal(switched.get("state.activeInst"), other.id, "late 410 never forces a manually switched page back"));
    checker.check(() => assert.equal(switched.alerts.length, 0, "late 410 convergence has no alert"));
    checker.assertClean("late 410 generation and selection guards");
  } finally {
    switched.dispose();
  }
});

function countInstanceListGET(h) {
  return h.reqs.filter((request) => request.method === "GET" && request.url.split("?")[0] === "/api/instances").length;
}

async function fireReplacementCheck(h) {
  const before = countInstanceListGET(h);
  for (let i = 0; i < 300 && countInstanceListGET(h) === before; i++) {
    h.clock.advance(100);
    await settle(3);
  }
  return countInstanceListGET(h) - before;
}

// Contract owner: T22
contract("contract: missing replacement target preserves placeholder schedules one retry after finally without overlap", "T22", async () => {
  const checker = makeChecker();
  const manual = await createHarness();
  try {
    const old = makeInstance("missing-old", "dsh-web", "running");
    const other = makeInstance("missing-other", "opencode-web", "running");
    manual.seed([old, other], old.id);
    await manual.select(old.id, 600);
    manual.setSnapshot([other], { [old.id]: "missing-target" }, 1);
    const beforeFirstRefresh = countInstanceListGET(manual);
    let firstSettled = false;
    const first = manual.call("refresh()");
    first.then(() => { firstSettled = true; }, () => { firstSettled = true; });
    first.catch(() => {});
    await settle(10);
    checker.check(() => assert.equal(firstSettled, true, "first refresh must settle without waiting on itself"));
    checker.check(() => assert.equal(manual.get("refreshInFlight"), null, "first refresh finally clears refreshInFlight"));
    checker.check(() => assert.equal(manual.get("state.activeInst"), old.id, "missing target preserves the local old-ID placeholder"));
    checker.check(() => assert.ok(manual.get("window.__maxActiveRefresh") <= 1, "replacement checks never overlap refresh calls"));
    checker.check(() => assert.ok(manual.controller.maxInFlightInstances <= 1, "replacement checks never overlap instance-list requests"));
    const checksDuringFirstSettle = Math.max(0, countInstanceListGET(manual) - beforeFirstRefresh - 1);
    const scheduledDelta = checksDuringFirstSettle === 0 ? await fireReplacementCheck(manual) : 0;
    const automaticDelta = checksDuringFirstSettle + scheduledDelta;
    checker.check(() => assert.equal(automaticDelta, 1, "exactly one independent automatic replacement check is scheduled"));
    const afterRetry = countInstanceListGET(manual);
    manual.clock.advance(60000);
    await settle();
    checker.check(() => assert.equal(countInstanceListGET(manual), afterRetry, "a still-missing target does not start an automatic retry storm"));
    const retry = manual.document.getElementById("workspace").querySelectorAll("button").find((button) =>
      buttonVisible(button) && /Retry/.test(actionLabel(button)) && !/Retry Stop/.test(actionLabel(button)));
    checker.check(() => assert.ok(retry && buttonEnabled(retry), "a still-missing target offers an enabled manual Retry control"));
    if (retry) {
      const target = makeInstance("missing-target", "dsh-web", "starting");
      manual.setSnapshot([target, other], { [old.id]: target.id }, 3);
      const clicked = retry.click();
      if (clicked && typeof clicked.then === "function") await clicked;
      await settle();
      checker.check(() => assert.equal(manual.get("state.activeInst"), target.id, "manual Retry completes continuation when the target appears"));
    }
  } finally {
    manual.dispose();
  }

  const recovered = await createHarness();
  try {
    const old = makeInstance("recover-old", "dsh-web", "running");
    const other = makeInstance("recover-other", "opencode-web", "running");
    const target = makeInstance("target-t", "dsh-web", "starting");
    recovered.seed([old, other], old.id);
    await recovered.select(old.id, 600);
    recovered.setSnapshot([other], { [old.id]: target.id }, 1);
    await recovered.refresh();
    recovered.setSnapshot([target, other], { [old.id]: target.id }, 2);
    const delta = await fireReplacementCheck(recovered);
    if (delta === 0) await recovered.refresh();
    checker.check(() => assert.equal(recovered.get("state.activeInst"), target.id, "the next consistent snapshot completes continuation automatically"));
  } finally {
    recovered.dispose();
  }

  const cancelled = await createHarness();
  try {
    const old = makeInstance("cancel-old", "dsh-web", "running");
    const other = makeInstance("cancel-other", "opencode-web", "running");
    const target = makeInstance("cancel-target", "dsh-web", "starting");
    cancelled.seed([old, other], old.id);
    await cancelled.select(old.id, 600);
    cancelled.setSnapshot([other], { [old.id]: target.id }, 1);
    await cancelled.refresh();
    await cancelled.select(other.id);
    cancelled.setSnapshot([target, other], { [old.id]: target.id }, 2);
    for (let i = 0; i < 5; i++) {
      if (!cancelled.clock.runNextTimerBatch()) break;
      await settle();
    }
    checker.check(() => assert.equal(cancelled.get("state.activeInst"), other.id, "manual selection cancels replacementRetry and late checks never jump back"));
    checker.assertClean("missing replacement target retry lifecycle");
  } finally {
    cancelled.dispose();
  }
});

// Contract owner: T24
contract("contract: refresh cleans all tracked web terminal frames and keeps active-only request budget", "T24", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const a = makeInstance("active-a", "dsh-web", "running");
    const b = makeInstance("background-b", "dsh-web", "running");
    const c = makeInstance("background-c", "opencode-web", "running");
    h.controller.dshInfoByID[a.id] = { iframe_src: "/synthetic/active-a/", port: "19099" };
    h.controller.dshInfoByID[b.id] = { iframe_src: "/synthetic/background-b/", port: "19099" };
    h.controller.ocInfoByID[c.id] = { iframe_src: "/synthetic/background-c/", port: "19099" };
    h.seed([a, b, c]);
    await h.select(b.id, 600);
    await h.select(c.id, 600);
    await h.select(a.id, 600);
    const aFrame = h.renderers["dsh-web"]._frames.get(a.id);
    const bFrame = h.renderers["dsh-web"]._frames.get(b.id);
    const cFrame = h.renderers["opencode-web"]._frames.get(c.id);
    checker.check(() => assert.ok(bFrame && bFrame.isConnected, "background dsh frame setup is tracked"));
    checker.check(() => assert.ok(cFrame && cFrame.isConnected, "background opencode frame setup is tracked"));
    const backgroundRequestCount = () => h.reqs.filter((request) => /id=(?:background-b|background-c)(?:&|$)/.test(request.url)).length;
    const backgroundAtRefreshStart = backgroundRequestCount();
    h.setSnapshot([
      a,
      makeInstance(b.id, b.kind, "stopped"),
      makeInstance(c.id, c.kind, "failed", { last_error: "synthetic background failure" }),
    ], {}, 2);
    await h.refresh();
    checker.check(() => assert.equal(backgroundRequestCount(), backgroundAtRefreshStart, "the cleanup refresh itself issues no background info/scope requests"));
    checker.check(() => assert.ok(!bFrame.isConnected && !h.renderers["dsh-web"]._frames.has(b.id), "refresh removes and disconnects the background stopped dsh frame"));
    checker.check(() => assert.ok(!cFrame.isConnected && !h.renderers["opencode-web"]._frames.has(c.id), "refresh removes and disconnects the background failed opencode frame"));
    checker.check(() => assert.ok(aFrame && aFrame.isConnected && h.renderers["dsh-web"]._frames.has(a.id), "active running frame is preserved"));
    const backgroundBefore = backgroundRequestCount();
    h.clock.advance(5000);
    await settle();
    const backgroundAfter = h.reqs.filter((request) => /id=(?:background-b|background-c)(?:&|$)/.test(request.url)).length;
    checker.check(() => assert.equal(backgroundAfter, backgroundBefore, "terminal background instances have no further info/scope requests"));
    checker.check(() => assert.ok(h.reqs.some((request) => request.url.includes("scope") && request.url.includes("active-a")), "the active instance retains its existing scope request budget"));

    const knownBefore = plain(h.get("state.instances"));
    h.controller.respondOnce("/api/instances", { error: "synthetic transient error" }, 500);
    await h.refresh();
    checker.check(() => assert.deepEqual(plain(h.get("state.instances")), knownBefore, "network failure preserves the last known instances"));
    checker.check(() => assert.ok(aFrame.isConnected, "network failure does not destroy a live frame as stopped"));
    checker.assertClean("background terminal cleanup and active-only request budget");
  } finally {
    h.dispose();
  }
});

// Contract owner: T24
contract("contract: web unknown not-found replaced branches distinct and PTY classification unchanged", "T24", async () => {
  const checker = makeChecker();
  const ptyActivations = (h) => h.rendererCalls.filter((entry) => entry.renderer === "pty" && entry.method === "activate").length;

  {
    const h = await createHarness();
    try {
      checker.check(() => assert.equal(h.get('isInstanceTerminalStatus("running")'), false, "PTY running classification unchanged"));
      checker.check(() => assert.equal(h.get('isInstanceTerminalStatus("stopped")'), true, "PTY stopped classification unchanged"));
      checker.check(() => assert.equal(h.get('isInstanceTerminalStatus("unknown")'), true, "PTY unknown terminal classification unchanged"));
    } finally {
      h.dispose();
    }
  }

  const unknownH = await createHarness();
  try {
    const instance = makeInstance("web-state-alpha", "dsh-web", "unknown");
    unknownH.seed([instance]);
    const ptyBefore = ptyActivations(unknownH);
    await unknownH.select(instance.id);
    const tabText = visibleText(findTab(unknownH, instance.id));
    const panelText = mainText(unknownH);
    const ptyDelta = ptyActivations(unknownH) - ptyBefore;
    checker.check(() => assert.equal(ptyDelta, 0, "Web unknown branch never falls back to PTY activation"));
    checker.check(() => assert.match(tabText + " " + panelText, /unknown/i, "Web unknown branch renders an explicit unknown indicator instead of generic terminal/loading text"));
    checker.check(() => assert.doesNotMatch(tabText + " " + panelText, /\bStopped\b/, "Web unknown branch is not labeled as ordinary Stopped"));
  } finally {
    unknownH.dispose();
  }

  const notFoundH = await createHarness();
  try {
    const missing = makeInstance("nf-web-alpha", "dsh-web", "running");
    const survivor = makeInstance("nf-web-beta", "dsh-web", "running");
    notFoundH.seed([missing, survivor], missing.id);
    await notFoundH.select(missing.id, 600);
    notFoundH.rendererCalls.length = 0;
    notFoundH.setSnapshot([survivor], {}, 2);
    await notFoundH.refresh();
    await settle();
    const destroyCalls = notFoundH.rendererCalls.filter((entry) =>
      entry.renderer === "dsh-web" && entry.method === "destroyFrame" && entry.id === missing.id).length;
    const selectedAfter = notFoundH.get("state.activeInst");
    checker.check(() => assert.ok(destroyCalls >= 1, `confirmed not-found (alias reclaimed and row gone) cleans old Web frame via renderer destroyFrame (calls=${destroyCalls})`));
    checker.check(() => assert.equal(selectedAfter, survivor.id, "confirmed not-found performs ordinary selection correction only after cleanup"));
    notFoundH.rendererCalls.length = 0;
    await notFoundH.refresh();
    const resurrectActivations = notFoundH.rendererCalls.filter((entry) => entry.method === "activate" && entry.id === missing.id).length;
    checker.check(() => assert.equal(resurrectActivations, 0, "reclaimed last-known metadata never resurrects the not-found old ID on later refreshes"));
    checker.check(() => assert.equal(ptyActivations(notFoundH), 0, "Web not-found cleanup never activates PTY fallback"));
  } finally {
    notFoundH.dispose();
  }

  const replacedH = await createHarness();
  try {
    const oldRow = makeInstance("rep-old-alpha", "dsh-web", "running");
    const other = makeInstance("rep-other-gamma", "opencode-web", "running");
    const successor = makeInstance("rep-new-beta", "dsh-web", "starting");
    replacedH.seed([oldRow, other], oldRow.id);
    await replacedH.select(oldRow.id, 600);
    replacedH.setSnapshot([
      makeInstance(oldRow.id, "dsh-web", "stopped"),
      successor,
      other,
    ], { [oldRow.id]: successor.id }, 2);
    await replacedH.refresh();
    checker.check(() => assert.equal(replacedH.get("state.activeInst"), successor.id, "replaced branch resolves alias to current replacement target instead of ordinary not-found selection"));
    checker.check(() => assert.match(mainText(replacedH), /Starting|Running|Restarting/, "replaced branch shows the successor starting/running state"));
    checker.check(() => assert.doesNotMatch(mainText(replacedH), /\bStopped\b/, "replaced branch never repaints the old alias Stopped panel"));
  } finally {
    replacedH.dispose();
  }

  checker.assertClean("Web branch distinctions and PTY classification");
});

// Contract owner: T23
contract("contract: dsh missing dependency recovery uses unified operation pending and selects new server id", "T23", async () => {
  const checker = makeChecker();
  const hasDisabledSubmit = (h) => [
    ...h.document.getElementById("modal-dsh-missing").querySelectorAll("button"),
    ...collectActionButtons(h),
  ].some((button) => button.disabled || button.getAttribute("aria-disabled") === "true");

  const npx = await createHarness();
  try {
    const old = makeInstance("miss-dsh-old", "dsh-web", "failed");
    const other = makeInstance("other-dsh-run", "opencode-web", "running");
    const successor = makeInstance("miss-dsh-new", "dsh-web", "starting");
    npx.seed([old, other], old.id);
    const renderer = npx.renderers["dsh-web"];
    checker.check(() => assert.equal(typeof renderer._chooseMissingAction, "function", "real missing-dsh recovery entry exists"));
    const launch = npx.controller.holdNext("POST", "/api/instances/dsh/launch");
    const restart = npx.controller.holdNext("POST", "/api/instances/restart");
    const promise = renderer._chooseMissingAction(old.id, "npx");
    promise.catch(() => {});
    await settle(5);
    launch.resolve({ status: "ok" });
    await settle(20);
    checker.check(() => assert.equal(countRequests(npx, "POST", "/api/instances/restart"), 1, "npx recovery issues one restart POST"));
    checker.check(() => assert.equal(hasDisabledSubmit(npx), true, "restart leg disables its operation submit entry"));
    const pendingInfo = npx.readPending();
    checker.check(() => assert.equal(pendingInfo.present, true, "npx restart leg has unified pendingAction"));
    checker.check(() => assert.equal(pendingInfo.id, old.id, "npx restart pending carries the old instance ID"));
    checker.check(() => assert.ok(["restart", "start"].includes(pendingInfo.action), "npx restart pending carries the shared action"));
    checker.check(() => assert.ok(pendingInfo.generation !== null && pendingInfo.generation !== undefined, "npx restart pending carries a generation"));
    checker.check(() => assert.equal(pendingInfo.createPending, false, "npx restart pending is not createPending"));
    const extra = npx.call("restartInstance()");
    extra.catch(() => {});
    await settle(5);
    checker.check(() => assert.equal(countRequests(npx, "POST", "/api/instances/restart"), 1, "duplicate recovery Restart merges into the same pending operation"));
    // A committed Restart always persists the replacement alias, so
    // the post-restart snapshot carries it (the refresh continuation,
    // not a snapshot-absence inference, moves selection to the new ID).
    npx.setSnapshot([successor, other], { [old.id]: successor.id }, 2);
    restart.resolve({ id: successor.id, status: "starting" });
    await promise;
    await settle();
    checker.check(() => assert.equal(npx.get("state.activeInst"), successor.id, "npx recovery selects the restart response's new server ID"));
    const activations = npx.rendererCalls.filter((entry) => entry.renderer === "dsh-web" && entry.method === "activate");
    checker.check(() => assert.ok(activations.length && activations[activations.length - 1].id === successor.id, "last dsh activation is the new server ID"));
    checker.check(() => assert.equal(npx.alerts.length, 0, "successful npx recovery has no alert"));
  } finally {
    npx.dispose();
    await settle(10);
  }

  const install = await createHarness();
  try {
    const old = makeInstance("miss-dsh-install", "dsh-web", "failed");
    const other = makeInstance("install-other-run", "opencode-web", "running");
    const successor = makeInstance("miss-dsh-install-new", "dsh-web", "starting");
    install.seed([old, other], old.id);
    const renderer = install.renderers["dsh-web"];
    const first = renderer._chooseMissingAction(old.id, "install");
    await first;
    checker.check(() => assert.match(install.document.getElementById("dsh-missing-install").textContent, /Confirm install\?/, "install keeps its two-step confirmation"));
    checker.check(() => assert.equal(countRequests(install, "POST", "/api/instances/dsh/install"), 0, "first install click does not POST"));
    const installPOST = install.controller.holdNext("POST", "/api/instances/dsh/install");
    const restart = install.controller.holdNext("POST", "/api/instances/restart");
    const second = renderer._chooseMissingAction(old.id, "install");
    second.catch(() => {});
    await settle(5);
    checker.check(() => assert.equal(hasDisabledSubmit(install), true, "install long task keeps its busy progress"));
    installPOST.resolve({ resolved_bin: "/synthetic/bin/dsh" });
    await settle(20);
    checker.check(() => assert.equal(hasDisabledSubmit(install), true, "install restart leg also disables its operation submit entry"));
    const installPending = install.readPending();
    checker.check(() => assert.ok(installPending.present && installPending.id === old.id, "install restart leg has the same unified pending identity"));
    checker.check(() => assert.ok(installPending.action === "restart" || installPending.action === "start", `install restart pending action is restart or start (got ${String(installPending.action)})`));
    checker.check(() => assert.ok(installPending.createPending === false, "install restart pending is not createPending"));
    checker.check(() => assert.ok(installPending.generation !== null && installPending.generation !== undefined, "install restart pending carries a generation"));
    install.setSnapshot([successor, other], { [old.id]: successor.id }, 2);
    restart.resolve({ id: successor.id, status: "starting" });
    await second;
    await settle();
    checker.check(() => assert.equal(install.get("state.activeInst"), successor.id, "install recovery selects the new server ID"));
    checker.check(() => assert.equal(install.alerts.length, 0, "successful install recovery has no alert"));
    checker.assertClean("missing-dsh unified operation handling");
  } finally {
    install.dispose();
    await settle(10);
  }
});

// Contract owner: C1 (fix round 1)
contract("contract: Create and Restart completions blocked in refresh do not override manual switch", "C1", async () => {
  const checker = makeChecker();

  // Create: refresh is held while the user switches away; the late
  // create completion must not select the probe's new ID.
  {
    const h = await createHarness();
    try {
      h.call("isRemoteAccess = () => false");
      const prev = makeInstance("c1-create-prev", "dsh-web", "running");
      const other = makeInstance("c1-create-other", "opencode-web", "running");
      const created = makeInstance("c1-create-probe-new", "dsh-web", "starting");
      h.seed([prev, other], prev.id);
      await h.select(prev.id);
      setStartTab(h, "dsh-web");
      const create = h.controller.holdNext("POST", "/api/instances");
      const promise = h.call("doStartInstance()");
      promise.catch(() => {});
      await settle(5);
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances"), 1, "C1 create: create POST issued"));
      const refreshHold = h.controller.holdNext("GET", "/api/instances");
      h.setSnapshot([prev, other, created], {}, 2);
      create.resolve({ id: created.id, status: "starting" });
      await settle(10);
      checker.check(() => assert.ok(refreshHold.requestRecord, "C1 create: refresh is in flight and held"));
      await h.select(other.id);
      checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "C1 create: manual switch takes effect during refresh"));
      refreshHold.resolve(h.controller.instancesSnapshot);
      await promise;
      await settle();
      checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "C1 create: late completion must not select the probe new ID"));
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // Restart: refresh is held while the user switches away (requested ID
  // stays in the snapshot, so refresh itself cannot correct the choice).
  {
    const h = await createHarness();
    try {
      const old = makeInstance("c1-restart-old", "dsh-web", "stopped");
      const other = makeInstance("c1-restart-other", "opencode-web", "running");
      const replacement = makeInstance("c1-restart-probe-new", "dsh-web", "starting");
      h.seed([old, other], old.id);
      await h.select(old.id);
      const restart = h.controller.holdNext("POST", "/api/instances/restart");
      const promise = h.call("restartInstance()");
      promise.catch(() => {});
      await settle(5);
      const refreshHold = h.controller.holdNext("GET", "/api/instances");
      h.setSnapshot([old, other, replacement], {}, 2);
      restart.resolve({ id: replacement.id, status: "starting" });
      await settle(10);
      checker.check(() => assert.ok(refreshHold.requestRecord, "C1 restart: refresh is in flight and held"));
      await h.select(other.id);
      refreshHold.resolve(h.controller.instancesSnapshot);
      await promise;
      await settle();
      checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "C1 restart: late completion must not select the probe new ID"));
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // 410 after the pending was already released (confirm timeout): the
  // late follow must not jump back to the replacement.
  {
    const h = await createHarness();
    try {
      const old = makeInstance("c1-410-old", "dsh-web", "stopped");
      const other = makeInstance("c1-410-other", "opencode-web", "running");
      const successor = makeInstance("c1-410-new", "dsh-web", "starting");
      h.seed([old, other], old.id);
      await h.select(old.id);
      const restart = h.controller.holdNext("POST", "/api/instances/restart");
      const promise = h.call("restartInstance()");
      promise.catch(() => {});
      await settle(5);
      await h.select(other.id);
      for (let i = 0; i < 40 && h.readPending().present; i++) {
        h.clock.advance(1000);
        await settle(3);
      }
      checker.check(() => assert.equal(h.readPending().present, false, "C1 410: pending is released before the late response"));
      h.setSnapshot([successor, other], { [old.id]: successor.id }, 2);
      restart.resolve({ error: "instance_replaced", id: old.id, new_id: successor.id }, 410);
      await promise;
      await settle();
      checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "C1 410: released-pending late completion must not jump back"));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("C1 late completion generation/selection guards");
});

// Contract owner: D1 (fix round 3)
contract("contract: Restart completion blocked in refresh does not override manual switch when requested ID leaves snapshot", "D1", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    const old = makeInstance("d1-restart-old", "dsh-web", "stopped");
    const other = makeInstance("d1-restart-other", "opencode-web", "running");
    const deltaNew = makeInstance("d1-delta-new", "dsh-web", "starting");
    h.seed([old, other], old.id);
    await h.select(old.id);
    const restart = h.controller.holdNext("POST", "/api/instances/restart");
    const promise = h.call("restartInstance()");
    promise.catch(() => {});
    await settle(5);
    checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/restart"), 1, "D1: restart POST issued"));
    const refreshHold = h.controller.holdNext("GET", "/api/instances");
    // Normal (non-410) restart snapshot: the requested ID has left and
    // the replacement alias points at the new ID.
    h.setSnapshot([deltaNew, other], { [old.id]: deltaNew.id }, 2);
    restart.resolve({ id: deltaNew.id, status: "starting" });
    await settle(10);
    checker.check(() => assert.ok(refreshHold.requestRecord, "D1: refresh is in flight and held"));
    await h.select(other.id);
    checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "D1: manual switch takes effect during refresh"));
    refreshHold.resolve(h.controller.instancesSnapshot);
    await promise;
    await settle();
    checker.check(() => assert.equal(h.get("state.activeInst"), other.id, "D1: late completion must not select delta-new over the manual switch"));
  } finally {
    h.dispose();
    await settle(10);
  }
  checker.assertClean("D1 restart manual-switch guard when requested ID leaves snapshot");
});

// Contract owner: C2 (fix round 1)
contract("contract: background frame load and error do not touch current instance frame or overlay", "C2", async () => {
  const checker = makeChecker();
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const a = makeInstance(`c2-${kind}-a`, kind, "running");
      const b = makeInstance(`c2-${kind}-b`, kind, "running");
      const infoFor = (id) => ({ iframe_src: `/synthetic/c2-${kind}-${id}/`, host: "", port: "19099", version: "1.4.0" });
      if (kind === "dsh-web") { h.controller.dshInfoByID[a.id] = infoFor(a.id); h.controller.dshInfoByID[b.id] = infoFor(b.id); }
      else { h.controller.ocInfoByID[a.id] = infoFor(a.id); h.controller.ocInfoByID[b.id] = infoFor(b.id); }
      h.seed([a, b]);
      await h.select(a.id, 600);
      const aFrame = h.currentFrame(kind, a.id);
      checker.check(() => assert.ok(aFrame && aFrame.isConnected, `${kind}/C2: A frame is tracked`));
      await h.select(b.id, 600);
      const bFrame = h.currentFrame(kind, b.id);
      const overlayId = kind === "dsh-web" ? "dsh-loading" : "opencode-loading";
      const overlay = h.document.getElementById(overlayId);
      checker.check(() => assert.ok(bFrame && bFrame !== aFrame, `${kind}/C2: B has its own frame`));
      checker.check(() => assert.ok(aFrame && aFrame.hidden === true, `${kind}/C2: switching hides A frame`));
      checker.check(() => assert.ok(overlay && !overlay.hidden, `${kind}/C2: B overlay is shown while B loads`));
      fireFrameEvent(aFrame, "load");
      await settle();
      checker.check(() => assert.equal(h.renderers[kind]._navStateFor(a.id), "ready", `${kind}/C2: background load still updates A's own nav state`));
      checker.check(() => assert.ok(aFrame.hidden === true, `${kind}/C2: background load keeps A hidden`));
      checker.check(() => assert.ok(overlay && !overlay.hidden, `${kind}/C2: background load must not hide B overlay`));
      fireFrameEvent(aFrame, "error");
      await settle();
      checker.check(() => assert.ok(overlay && !overlay.hidden, `${kind}/C2: background error must not hide or replace B overlay`));
      checker.check(() => assert.doesNotMatch(overlay ? overlay.textContent : "", /Interface failed to load/, `${kind}/C2: background error must not paint its failure on B overlay`));
      fireFrameEvent(bFrame, "load");
      await settle();
      checker.check(() => assert.ok(overlay && overlay.hidden === true, `${kind}/C2: current instance's own load hides its overlay`));
      checker.check(() => assert.ok(bFrame.hidden === false, `${kind}/C2: current instance's own load shows its frame`));
      checker.check(() => assert.ok(aFrame.hidden === true, `${kind}/C2: A stays hidden after B readies`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("C2 background load/error isolation");
});

// Contract owner: C4 (fix round 1)
contract("contract: renderer polling repaint uses created_at presentation not activation elapsed", "C4", async () => {
  const checker = makeChecker();
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const createdAt = new RealDateForData(BASE_NOW - 23000).toISOString();
      const starting = makeInstance(`c4-${kind}-start`, kind, "starting", { created_at: createdAt });
      if (kind === "dsh-web") h.controller.dshInfoByID[starting.id] = { iframe_src: "", host: "", port: "19099", version: "0.2.0" };
      else h.controller.ocInfoByID[starting.id] = { iframe_src: "", host: "", port: "", version: "1.4.0" };
      h.seed([starting]);
      await h.select(starting.id);
      const overlayId = kind === "dsh-web" ? "dsh-loading" : "opencode-loading";
      const overlayText = () => { const el = h.document.getElementById(overlayId); return el ? el.textContent : ""; };
      checker.check(() => assert.match(overlayText(), /elapsed:\s*23s/, `${kind}/C4: overlay shows created_at elapsed (23s) on tab switch; got ${overlayText()}`));
      h.clock.advance(500);
      await settle();
      checker.check(() => assert.match(overlayText(), /elapsed:\s*23s/, `${kind}/C4: 500ms poll tick keeps created_at elapsed (23s), not activation elapsed; got ${overlayText()}`));
      const stopping = makeInstance(starting.id, kind, "stopping", { created_at: createdAt, last_error: "stop-fault-c4-xyz" });
      h.setSnapshot([stopping], {}, 2);
      await h.refresh();
      h.clock.advance(500);
      await settle();
      checker.check(() => assert.match(overlayText(), /stop-fault-c4-xyz/, `${kind}/C4: stopping last_error survives the 500ms poll tick; got ${overlayText()}`));
      checker.check(() => assert.match(overlayText(), /Stopping/, `${kind}/C4: stopping presentation survives the poll tick; got ${overlayText()}`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("C4 shared presentation polling repaint");
});

// Contract owner: C5 (fix round 1)
contract("contract: modal Start capability gate targets the modal button only", "C5", async () => {
  const checker = makeChecker();
  const modalStart = (h) => h.document.getElementById("modal-start-instance").querySelector("#start-instance-btn");
  const dynamicStart = (h) => h.document.getElementById("instance-actions").querySelectorAll("button")
    .find((button) => (button.getAttribute("onclick") || "").includes("restartInstance()"));

  const incapable = await createHarness();
  try {
    const stopped = makeInstance("c5-stopped", "dsh-web", "stopped");
    incapable.seed([stopped], stopped.id);
    await incapable.select(stopped.id);
    checker.check(() => assert.equal(incapable.document.querySelectorAll("#start-instance-btn").length, 1, "C5: start-instance-btn id is unique"));
    checker.check(() => assert.ok(modalStart(incapable) && modalStart(incapable).closest("dialog"), "C5: the unique start-instance-btn is the modal Start"));
    checker.check(() => assert.ok(dynamicStart(incapable), "C5: dynamic instance Start exists for a stopped instance"));
    incapable.call('state.activeWT = "wt-c5-incapable"');
    setStartTab(incapable, "dsh-web");
    incapable.controller.respondOnce("/api/dsh/capability", { remote_capable: false, version: "0.1.0", min_remote_version: "0.2.0" });
    await incapable.call("updateDshStartAvailability()");
    await settle();
    checker.check(() => assert.equal(modalStart(incapable).disabled, true, "C5: remote-incapable disables the modal Start"));
    checker.check(() => assert.equal(dynamicStart(incapable).disabled, false, "C5: remote-incapable gate must not disable the dynamic instance Start"));
  } finally {
    incapable.dispose();
    await settle(10);
  }

  const capable = await createHarness();
  try {
    const stopped = makeInstance("c5-stopped-capable", "dsh-web", "stopped");
    capable.seed([stopped], stopped.id);
    await capable.select(stopped.id);
    capable.call('state.activeWT = "wt-c5-capable"');
    setStartTab(capable, "dsh-web");
    capable.controller.respondOnce("/api/dsh/capability", { remote_capable: true, version: "0.2.0", min_remote_version: "0.2.0" });
    await capable.call("updateDshStartAvailability()");
    await settle();
    checker.check(() => assert.equal(modalStart(capable).disabled, false, "C5: remote-capable enables the modal Start"));
  } finally {
    capable.dispose();
    await settle(10);
  }
  checker.assertClean("C5 modal Start capability gate");
});

// Contract owner: C3 (fix round 2)
contract("contract: Retry Stop follows stop_attempt_failed, not last_error", "C3", async () => {
  const checker = makeChecker();
  const retryButton = (h) => collectActionButtons(h).find((button) => actionLabel(button) === "Retry Stop");
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const id = `c3-${kind}-retry`;
      // unhealthy carries a historical last_error; entering stopping
      // without stop_attempt_failed must NOT enable Retry Stop.
      h.seed([makeInstance(id, kind, "unhealthy", { last_error: "health probe failed" })]);
      await h.select(id);
      h.setSnapshot([makeInstance(id, kind, "stopping", { last_error: "health probe failed" })], {}, 2);
      await h.refresh();
      checker.check(() => {
        const button = retryButton(h);
        assert.ok(!buttonEnabled(button), `${kind}/C3: stopping with historical last_error only must not enable Retry Stop`);
      });
      // The explicit flag enables Retry Stop (last_error still shown).
      h.setSnapshot([makeInstance(id, kind, "stopping", { last_error: "health probe failed", stop_attempt_failed: true })], {}, 3);
      await h.refresh();
      checker.check(() => assert.ok(buttonEnabled(retryButton(h)), `${kind}/C3: stop_attempt_failed enables Retry Stop`));
      // The flag alone (no last_error) also enables Retry Stop.
      h.setSnapshot([makeInstance(id, kind, "stopping", { stop_attempt_failed: true })], {}, 4);
      await h.refresh();
      checker.check(() => assert.ok(buttonEnabled(retryButton(h)), `${kind}/C3: stop_attempt_failed alone enables Retry Stop`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  // Local pending keeps Retry Stop disabled even with the flag set.
  const pending = await createHarness();
  try {
    const id = "c3-pending-retry";
    pending.seed([makeInstance(id, "dsh-web", "stopping", { last_error: "stop failed", stop_attempt_failed: true })]);
    await pending.select(id);
    checker.check(() => assert.ok(buttonEnabled(retryButton(pending)), "C3: Retry Stop enabled before pending"));
    const handle = pending.controller.holdNext("POST", "/api/instances/stop");
    const promise = pending.call("stopInstance()");
    promise.catch(() => {});
    checker.check(() => assert.equal(pending.readPending().present, true, "C3: stop establishes pendingAction"));
    checker.check(() => {
      const button = retryButton(pending);
      assert.ok(button && !buttonEnabled(button), "C3: pending disables Retry Stop");
    });
    handle.resolve({ status: "ok" });
    await Promise.allSettled([promise]);
    await settle();
  } finally {
    pending.dispose();
    await settle(10);
  }
  checker.assertClean("C3 Retry Stop stop_attempt_failed capability");
});

// Contract owner: T21+T24 (T26 sandbox defect: duplicate Starting panels and 50/50 loading/iframe split)
contract("contract: web main panel renders one status surface and never a 50/50 loading/iframe split", "T21+T24", async () => {
  const checker = makeChecker();
  const cssBlock = (selector) => {
    const at = shipped.index.indexOf(selector);
    assert.ok(at >= 0, `index.html contains ${selector}`);
    const end = shipped.index.indexOf("}", at);
    return shipped.index.slice(at, end + 1);
  };
  checker.check(() => assert.match(cssBlock('#dsh-loading[data-compact="true"]'), /flex:\s*0 0 auto/, "dsh compact banner uses flex: 0 0 auto, never flex: 1"));
  checker.check(() => assert.match(cssBlock('#opencode-loading[data-compact="true"]'), /flex:\s*0 0 auto/, "opencode compact banner uses flex: 0 0 auto, never flex: 1"));
  checker.check(() => assert.match(cssBlock("#dsh-frames[hidden]"), /display:\s*none\s*!important/, "hidden dsh frames host is display:none even against flex CSS"));
  checker.check(() => assert.match(cssBlock("#opencode-frames[hidden]"), /display:\s*none\s*!important/, "hidden opencode frames host is display:none even against flex CSS"));

  const domShown = (node) => {
    if (!node) return false;
    let cur = node;
    while (cur && cur.nodeType === 1) {
      if (cur.hidden || (cur.style && cur.style.display === "none")) return false;
      cur = cur.parentNode;
    }
    return true;
  };

  for (const kind of ["dsh-web", "opencode-web"]) {
    const loadingId = kind === "dsh-web" ? "dsh-loading" : "opencode-loading";
    const infoUrl = kind === "dsh-web" ? "dshInfoByID" : "ocInfoByID";
    const loadingEl = (h) => h.document.getElementById(loadingId);
    const sharedPanel = (h) => h.document.getElementById("instance-status-panel");

    // 1. starting (restart origin): one card, zero visible iframe, no shared duplicate card.
    const s1 = await createHarness();
    try {
      const inst = makeInstance(`one-surf-start-${kind}`, kind, "starting", { restarted_from: "prior-id" });
      s1.controller[infoUrl][inst.id] = { iframe_src: "", host: "", port: "", version: "1.0.0" };
      s1.seed([inst]);
      await s1.select(inst.id, 600);
      const ov = loadingEl(s1);
      checker.check(() => assert.ok(sharedPanel(s1) && sharedPanel(s1).hidden === true, `${kind}/starting: #instance-status-panel must not stack with renderer panel`));
      checker.check(() => assert.ok(ov && !ov.hidden && domShown(ov), `${kind}/starting: single loading/status surface is visible`));
      checker.check(() => assert.match(ov ? ov.textContent : "", /Starting|Restarting/, `${kind}/starting: surface shows Starting/Restarting`));
      for (const frame of s1.renderers[kind]._frames.values()) {
        if (!frame.isConnected) continue;
        checker.check(() => assert.equal(frame.hidden, true, `${kind}/starting: frame.hidden is true (no iframe while starting)`));
        checker.check(() => assert.equal(domShown(frame), false, `${kind}/starting: no iframe actually displayed`));
      }
      // 2. Move to running document loading: loading card only, iframe hidden until load.
      s1.controller[infoUrl][inst.id] = { iframe_src: `/synthetic/${kind}-surf/`, host: "", port: "19099", version: "1.0.0" };
      s1.setSnapshot([makeInstance(inst.id, kind, "running")], {}, 2);
      await s1.refresh();
      s1.clock.advance(600);
      await settle(10);
      const navFrame = s1.currentFrame(kind, inst.id);
      checker.check(() => assert.ok(navFrame && navFrame.dataset.src, `${kind}/loading: poll assigned iframe src`));
      checker.check(() => assert.equal(s1.renderers[kind]._navStateFor(inst.id), "loading", `${kind}/loading: frameState is loading before document load`));
      checker.check(() => assert.ok(sharedPanel(s1).hidden === true, `${kind}/loading: shared status panel stays hidden`));
      checker.check(() => assert.ok(ov && !ov.hidden && /Loading interface/.test(ov.textContent), `${kind}/loading: loading card is the visible surface`));
      checker.check(() => assert.ok(navFrame && navFrame.hidden === true && !domShown(navFrame), `${kind}/loading: iframe is NOT visible beside the loading card (no 50/50 split)`));

      fireFrameEvent(navFrame, "load");
      await settle();
      checker.check(() => assert.ok(ov && ov.hidden === true, `${kind}/ready: loading card hides once current navigation loads`));
      checker.check(() => assert.ok(sharedPanel(s1).hidden === true, `${kind}/ready: shared status panel still hidden`));
      checker.check(() => assert.ok(navFrame && navFrame.hidden === false && domShown(navFrame), `${kind}/ready: iframe shown alone`));

      // 3. unhealthy keeps iframe with a compact banner and last_error; back to running clears banner & pointer-events.
      s1.setSnapshot([makeInstance(inst.id, kind, "unhealthy", { last_error: "health-banner-reason-61" })], {}, 3);
      await s1.refresh();
      checker.check(() => assert.ok(sharedPanel(s1).hidden === true, `${kind}/unhealthy: no second status card`));
      checker.check(() => assert.ok(navFrame && navFrame.isConnected && domShown(navFrame), `${kind}/unhealthy: retained iframe stays displayed`));
      checker.check(() => assert.ok(ov && !ov.hidden && ov.dataset.compact === "true" && /health-banner-reason-61/.test(ov.textContent), `${kind}/unhealthy: compact banner shows last_error above iframe`));

      s1.setSnapshot([makeInstance(inst.id, kind, "running")], {}, 4);
      await s1.refresh();
      checker.check(() => assert.ok(ov && ov.hidden === true, `${kind}/running recovered: compact banner hidden once healthy`));
      checker.check(() => assert.notEqual(navFrame.style.pointerEvents, "none", `${kind}/running recovered: iframe interactive again`));

      // 4. stopping with retained frame: compact banner + non-interactive old iframe, no 50/50 peer.
      s1.setSnapshot([makeInstance(inst.id, kind, "stopping", { last_error: "stop-banner-reason-62", stop_attempt_failed: true })], {}, 5);
      await s1.refresh();
      checker.check(() => assert.ok(sharedPanel(s1).hidden === true, `${kind}/stopping: shared panel does not duplicate Stopping`));
      checker.check(() => assert.ok(ov && !ov.hidden && ov.dataset.compact === "true" && /stop-banner-reason-62/.test(ov.textContent), `${kind}/stopping: compact Stopping banner shows last_error`));
      checker.check(() => assert.ok(navFrame && navFrame.isConnected && domShown(navFrame), `${kind}/stopping: old iframe stays visible per design`));
      checker.check(() => assert.equal(navFrame.style.pointerEvents, "none", `${kind}/stopping: retained old iframe is non-interactive`));

      s1.setSnapshot([makeInstance(inst.id, kind, "running")], {}, 6);
      await s1.refresh();
      checker.check(() => assert.notEqual(navFrame.style.pointerEvents, "none", `${kind}/leaving stopping: pointer-events reset on retained frame`));
    } finally {
      s1.dispose();
      await settle(10);
    }
  }
  checker.assertClean("single status surface without duplicate panels or 50/50 loading split");
});

// Contract owner: T21+T24 (2026-12-24 owner revision: unified ring-family icon slot, no medallion background)
contract("contract: web status cards share one ring-family icon slot without background boxes and transport label follows status", "T21+T24", async () => {
  const checker = makeChecker();
  checker.check(() => assert.match(cssRuleBlock(".web-status-icon[hidden]"), /display:\s*none\s*!important/, "hidden status icon slot is display:none"));
  const baseIconCss = cssRuleBlock(".web-status-icon {");
  checker.check(() => assert.doesNotMatch(baseIconCss, /background|border|border-radius/, "icon slot has NO background fill, border or medallion circle"));
  checker.check(() => assert.doesNotMatch(baseIconCss, /animation/, "icon slot container has no animation of its own"));
  checker.check(() => assert.match(shipped.index, /\.web-ring-spin\s*\{[^}]*animation:/, "only ring spinner carries rotation animation"));
  checker.check(() => assert.match(shipped.index, /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{[^}]*\.web-ring-spin/, "reduced-motion rule pauses .web-ring-spin into static arc"));

  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const id = `ring-${kind}`;
      const infoUrl = kind === "dsh-web" ? "dshInfoByID" : "ocInfoByID";
      const ov = () => h.document.getElementById(kind === "dsh-web" ? "dsh-loading" : "opencode-loading");
      const legacySpinner = () => ov().querySelector(kind === "dsh-web" ? ".dsh-loading-spinner" : ".opencode-loading-spinner");
      const slot = () => ov().querySelector(".web-status-icon");
      const transport = () => h.document.getElementById("status-bar-transport");

      h.seed([makeInstance(id, kind, "starting")]);
      await h.select(id, 600);
      checker.check(() => assert.ok(slot() && !slot().hidden && slot().dataset.icon === "spinner", `${kind}/starting: unified slot shows spinner arc`));
      checker.check(() => assert.match(slot().innerHTML, /class="web-ring-spin"/, `${kind}/starting: spinner svg carries rotation class`));
      checker.check(() => assert.match(slot().innerHTML, /viewBox="0 0 40 40"/, `${kind}/starting: viewBox 40`));
      checker.check(() => assert.equal(legacySpinner() && legacySpinner().hidden, true, `${kind}/starting: legacy spinner stays hidden in shared mode`));
      checker.check(() => assert.match(transport().textContent, /starting/i, `${kind}/starting: transport label shows starting`));
      const spinSvg = slot().innerHTML;

      h.controller[infoUrl][id] = { iframe_src: `/synthetic/ring-${kind}/`, host: "", port: "19099", version: "1.0.0" };
      h.setSnapshot([makeInstance(id, kind, "running")], {}, 2);
      await h.refresh();
      h.clock.advance(600);
      await settle(10);
      const frame = h.currentFrame(kind, id);
      checker.check(() => assert.equal(slot().dataset.icon, "spinner", `${kind}/frame loading: same spinner icon family during frame loading`));
      if (frame) fireFrameEvent(frame, "load");
      await settle();
      checker.check(() => assert.equal(transport().textContent, `Transport: ${kind === "dsh-web" ? "dsh" : "opencode"} web ui`, `${kind}/running ready: transport label updates off starting`));
      checker.check(() => assert.equal(transport().classList.contains("transport-warn"), false, `${kind}/running ready: transport pill not stuck in warn`));

      for (const [status, expectedIcon, extra] of [
        ["stopped", "stopped", {}],
        ["failed", "failed", { last_error: "ring-fail-reason-9" }],
        ["exited", "exited", { exit_code: 0 }],
      ]) {
        h.setSnapshot([makeInstance(id, kind, status, extra)], {}, 10);
        await h.refresh();
        checker.check(() => assert.ok(ov() && !ov().hidden, `${kind}/${status}: status card visible`));
        checker.check(() => assert.ok(slot() && !slot().hidden && slot().dataset.icon === expectedIcon, `${kind}/${status}: static icon "${expectedIcon}" shown`));
        checker.check(() => assert.doesNotMatch(slot().innerHTML, /web-ring-spin/, `${kind}/${status}: static icon never carries spin class`));
        checker.check(() => assert.ok(slot().innerHTML.includes('<circle cx="20" cy="20" r="16.25"'), `${kind}/${status}: static icon shares exact ring geometry with spinner family`));
        checker.check(() => assert.equal(slot().getAttribute("aria-hidden") || "true", "true", `${kind}/${status}: decorative icon is aria-hidden`));
        checker.check(() => assert.equal(legacySpinner() && legacySpinner().hidden, true, `${kind}/${status}: legacy spinner hidden on static state`));
      }
      checker.check(() => assert.equal(transport().textContent, "Transport: stopped", `${kind}/terminal: transport label uses stopped bucket label`));

      // Stopping without live frame uses static ring+square icon, never a spinning loader on a settled card.
      h.setSnapshot([makeInstance(id, kind, "stopping", { last_error: "stop-ring-1" })], {}, 20);
      await h.refresh();
      checker.check(() => assert.ok(slot() && slot().dataset.icon === "stopping", `${kind}/stopping (no frame): ring + stop square icon`));
      checker.check(() => assert.doesNotMatch(slot().innerHTML, /web-ring-spin/, `${kind}/stopping (no frame): no rotating animation class`));

      // Back to starting: arc spinner returns (icon toggles in both directions without DOM drift).
      h.setSnapshot([makeInstance(id, kind, "starting")], {}, 21);
      await h.refresh();
      checker.check(() => assert.ok(slot() && !slot().hidden && slot().dataset.icon === "spinner" && slot().innerHTML === spinSvg, `${kind}/re-starting: identical spinner markup restored`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("unified ring icon family without background boxes");
});

// Contract owner: T26 remote dsh finding — server appends mw_lease (T45), stale frontend checked token= only
contract("contract: remote dsh iframe src with server mw_lease is credentialed while tokenless src still warns", "T26", async () => {
  const checker = makeChecker();
  const okH = await createHarness();
  try {
    okH.call("window.isRemoteAccess = () => true");
    const inst = makeInstance("lease-ok-dsh", "dsh-web", "running");
    okH.controller.dshInfoByID[inst.id] = {
      iframe_src: "http://203.0.113.10:41000/?mw_lease=synthetic-one-shot-lease",
      host: "", port: "41001", proxy_host: "203.0.113.10", proxy_port: "41000",
      version: "0.2.2", version_supported: true, remote_capable: true, overlay_verified: true,
    };
    okH.seed([inst]);
    await okH.select(inst.id, 600);
    okH.clock.advance(1500);
    await settle(10);
    const renderer = okH.renderers["dsh-web"];
    const warn = okH.document.getElementById("dsh-scope-warning");
    const frame = okH.currentFrame("dsh-web", inst.id);
    checker.check(() => assert.ok(frame && frame.src.includes("mw_lease="), "server lease iframe src is navigated unmodified"));
    checker.check(() => assert.equal(renderer._remoteAuthMissing, false, "mw_lease-bearing src is recognized as credentialed remotely"));
    checker.check(() => assert.doesNotMatch(warn ? warn.textContent : "", /Remote access requires authentication/, "no false remote-auth banner on mw_lease src, even after scope ticks"));

    // Also verify _tokenizeIframeSrc directly in both directions.
    renderer._tokenizeIframeSrc("http://203.0.113.10:41000/?mw_lease=abc");
    checker.check(() => assert.equal(renderer._remoteAuthMissing, false, "_tokenizeIframeSrc clears flag for mw_lease"));
    renderer._tokenizeIframeSrc("http://203.0.113.10:41000/?not_mw_lease=1&foo=2");
    checker.check(() => assert.equal(renderer._remoteAuthMissing, true, "query key lookalike does not count as credential"));
  } finally {
    okH.dispose();
    await settle(10);
  }

  // Negative control: truly credential-less remote src must still surface the warning (guard is not just disabled).
  const negH = await createHarness();
  try {
    negH.call("window.isRemoteAccess = () => true");
    const inst = makeInstance("lease-missing-dsh", "dsh-web", "running");
    negH.controller.dshInfoByID[inst.id] = {
      iframe_src: "http://203.0.113.10:41000/",
      host: "", port: "41001", proxy_host: "203.0.113.10", proxy_port: "41000",
      version: "0.2.2", version_supported: true, remote_capable: true, overlay_verified: true,
    };
    negH.seed([inst]);
    await negH.select(inst.id, 600);
    negH.clock.advance(600);
    await settle(10);
    const warn = negH.document.getElementById("dsh-scope-warning");
    checker.check(() => assert.equal(negH.renderers["dsh-web"]._remoteAuthMissing, true, "tokenless remote src still marks credential missing"));
    checker.check(() => assert.match(warn ? warn.textContent : "", /Remote access requires authentication/, "tokenless remote src still warns"));
    checker.check(() => assert.equal(warn ? warn.hidden : true, false, "tokenless warning banner is visible"));
  } finally {
    negH.dispose();
    await settle(10);
  }
  checker.assertClean("remote mw_lease credential detection with negative control");
});

// Contract owner: T21 (2026-12-24 owner design revision: classic dot + name on tabs, status text in title/aria)
contract("contract: tabs show classic status dot and instance name without text status label and carry state in title and aria", "T21", async () => {
  const checker = makeChecker();
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const inst = makeInstance(`tab-clean-${kind}`, kind, "running", { name: "alpha-demo" });
      h.seed([inst]);
      await h.select(inst.id);
      const tab = findTab(h, inst.id);
      checker.check(() => assert.ok(tab, `${kind}: tab exists`));
      if (!tab) continue;
      const text = visibleText(tab).replace(/\s+/g, " ").trim();
      checker.check(() => assert.equal(tab.querySelectorAll(".tab-status").length, 1, `${kind}: exactly one classic status dot on tab`));
      checker.check(() => assert.equal(tab.querySelectorAll(".tab-status-label, .tab-status-glyph").length, 0, `${kind}: no status text or unicode glyph span on tab`));
      checker.check(() => assert.match(text, /alpha-demo/, `${kind}: instance name visible in tab`));
      checker.check(() => assert.doesNotMatch(text, /\bRunning\b/, `${kind}: no status word in visible tab text`));
      checker.check(() => assert.match(tab.getAttribute("title") || "", /\bRunning\b/, `${kind}: title keeps status text`));
      checker.check(() => assert.match(tab.getAttribute("aria-label") || "", /\bRunning\b/, `${kind}: aria-label keeps status text`));

      // starting tab's dot uses a defined background token (the historical missing piece).
      const startInst = makeInstance(`tab-clean-start-${kind}`, kind, "starting", { name: "beta-start" });
      h.seed([startInst], startInst.id);
      h.call("renderTabs()");
      const sTab = findTab(h, startInst.id);
      const dot = sTab && sTab.querySelector(".tab-status");
      checker.check(() => assert.ok(dot && dot.classList.contains("status-starting"), `${kind}/starting: dot carries status-starting class`));
      checker.check(() => assert.match(cssRuleBlock(".status-starting {"), /background:\s*var\(--status-starting\)/, `${kind}/starting: .status-starting background token defined`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("classic dot and name tabs with accessible status text");
});

// Contract owner: T21+T24 (2026-12-24 owner detail: icon vertical position locked relative to page/card height)
contract("contract: status card icon row position is locked against variable text line counts and DOM nodes stay stable", "T21+T24", async () => {
  const checker = makeChecker();
  const splitTracks = (css) => {
    const m = css.match(/grid-template-rows:\s*([^;]+);/);
    assert.ok(m, `grid-template-rows declared in ${css}`);
    const out = [];
    let depth = 0, cur = "";
    for (const ch of m[1].trim()) {
      if (ch === "(") depth++;
      if (ch === ")") depth--;
      if (/\s/.test(ch) && depth === 0) { if (cur) { out.push(cur); cur = ""; } }
      else cur += ch;
    }
    if (cur) out.push(cur);
    return out;
  };
  for (const panelId of ["#dsh-loading", "#opencode-loading"]) {
    const rule = cssRuleBlock(panelId + " {");
    checker.check(() => assert.match(rule, /display:\s*grid/, `${panelId} uses fixed-track grid, not shared stack centering`));
    checker.check(() => assert.doesNotMatch(rule, /justify-content:\s*center/, `${panelId} must not vertically re-center variable text stacks`));
    checker.check(() => assert.match(rule, /align-content:\s*start/, `${panelId} anchors tracks to top on overflow`));
    const tracks = splitTracks(rule);
    checker.check(() => assert.equal(tracks.length, 6, `${panelId} has 6 explicit rows [top band, icon, title, info, reload, bottom absorber]; got ${tracks.join(",")}`));
    checker.check(() => assert.equal(tracks[1], "36px", `${panelId} icon track is fixed 36px`));
    checker.check(() => assert.match(tracks[0], /%/, `${panelId} top band is a fixed page/card height percentage, never fr flexible`));
    checker.check(() => assert.doesNotMatch(tracks.slice(1, -1).join(" "), /fr/, `${panelId} icon/text rows contain no flexible fr units`));
    checker.check(() => assert.match(tracks[tracks.length - 1], /1fr/, `${panelId} only bottom row is 1fr flexible absorber`));
    checker.check(() => assert.match(rule, /overflow-y:\s*auto/, `${panelId} overflows scroll internally rather than shifting icon`));
  }
  checker.check(() => assert.match(cssRuleBlock(".web-status-icon,"), /grid-row:\s*2/, "icon slot pinned to grid row 2"));
  checker.check(() => assert.match(cssRuleBlock(".dsh-loading-title,"), /grid-row:\s*3/, "title pinned to grid row 3"));
  checker.check(() => assert.match(cssRuleBlock(".dsh-loading-info,"), /grid-row:\s*4/, "info pinned to grid row 4"));
  checker.check(() => assert.match(shipped.index, /#dsh-loading\[data-compact="true"\][^{]*\{[^}]*display:\s*grid[^}]*grid-template-columns:\s*auto auto/, "compact banner uses fixed 2-column icon+text grid on left"));

  // DOM stability: switching statuses with different text line counts updates icon in place on the SAME slot element.
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const id = `lock-pos-${kind}`;
      const slotOf = () => h.document.getElementById(kind === "dsh-web" ? "dsh-loading" : "opencode-loading").querySelector(".web-status-icon");
      h.seed([makeInstance(id, kind, "starting")]);
      await h.select(id, 600);
      const s0 = slotOf();
      const infoEl = () => (kind === "dsh-web" ? h.document.querySelector("#dsh-loading .dsh-loading-info") : h.document.querySelector("#opencode-loading .opencode-loading-info"));
      const lineCount = () => infoEl().textContent.split("\n").filter(Boolean).length;
      const startLines = lineCount();
      checker.check(() => assert.equal(startLines, 3, `${kind}: starting renders 3 info lines (precondition, got ${startLines})`));

      // plain stopped renders 2 info lines -> text height changes while slot DOM must not move.
      h.setSnapshot([makeInstance(id, kind, "stopped")], {}, 2);
      await h.refresh();
      checker.check(() => assert.equal(lineCount(), 2, `${kind}: plain stopped renders 2 info lines (got ${lineCount()})`));
      checker.check(() => assert.equal(slotOf(), s0, `${kind}: icon slot DOM element is never re-created across Starting(3 lines) -> Stopped(2 lines)`));
      checker.check(() => assert.equal(slotOf().dataset.icon, "stopped", `${kind}: icon updates to static ring in same slot`));

      // recovery_unconfirmed adds a line back on the SAME stopped icon state (2 -> 3 lines without icon swap).
      h.setSnapshot([makeInstance(id, kind, "stopped", { recovery_unconfirmed: true })], {}, 3);
      await h.refresh();
      checker.check(() => assert.equal(lineCount(), 3, `${kind}: recovery line restores 3rd info line (got ${lineCount()})`));
      checker.check(() => assert.equal(slotOf(), s0 && slotOf().dataset.icon === "stopped" ? s0 : null, `${kind}: adding a text line inside Stopped keeps the exact same icon slot node`));

      // failed with long last_error -> icon changes to failed on same slot.
      const longErr = "failure-detail-segment-".repeat(30);
      h.setSnapshot([makeInstance(id, kind, "failed", { last_error: longErr })], {}, 4);
      await h.refresh();
      checker.check(() => assert.equal(slotOf(), s0, `${kind}: failed transition keeps the exact same icon slot node`));
      checker.check(() => assert.equal(slotOf().dataset.icon, "failed", `${kind}: failed icon swapped in place`));

      // And back to starting (2/3 line variation again).
      h.setSnapshot([makeInstance(id, kind, "starting")], {}, 5);
      await h.refresh();
      checker.check(() => assert.equal(slotOf(), s0 && slotOf().dataset.icon === "spinner" ? s0 : null, `${kind}: returning to Starting reuses identical slot node`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("icon vertical position lock against text line count changes");
});

// Contract owner: T24 (T26 live defect: reloadFrame threw cross-origin SecurityError on remote embed origins)
contract("contract: cross-origin iframe Reload falls back to src reassignment without SecurityError and readies current generation", "T24", async () => {
  const checker = makeChecker();
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const id = `xorigin-reload-${kind}`;
      const infoUrl = kind === "dsh-web" ? "dshInfoByID" : "ocInfoByID";
      h.controller[infoUrl][id] = { iframe_src: `/synthetic/xorigin-${kind}/`, host: "", port: "19099", version: "1.0.0" };
      h.seed([makeInstance(id, kind, "running")]);
      await h.select(id, 600);
      const frame = h.currentFrame(kind, id);
      assert.ok(frame, `${kind}: frame created`);
      fireFrameEvent(frame, "load");
      await settle();
      checker.check(() => assert.equal(isFrameLoadingShown(h), false, `${kind}: initial frame ready`));
      const genBefore = h.renderers[kind]._navStateFor(id);
      void genBefore;

      // Simulate real Chromium cross-origin WindowProxy: reading .location throws SecurityError.
      const crossWin = {};
      Object.defineProperty(crossWin, "location", {
        get() { const err = new Error("Blocked a frame with origin from accessing a cross-origin frame."); err.name = "SecurityError"; throw err; },
        configurable: true,
      });
      Object.defineProperty(frame, "contentWindow", { value: crossWin, configurable: true });
      const writesBefore = h.totalIframeNavActions();
      const navBefore = h.renderers[kind]._navSessions.get(id).navigationGeneration;
      const renderer = h.renderers[kind];
      let threw = null;
      try { renderer.reloadFrame(id); } catch (e) { threw = e; }
      checker.check(() => assert.equal(threw, null, `${kind}: reloadFrame must NOT throw cross-origin SecurityError (got ${threw && threw.message})`));
      checker.check(() => assert.equal(h.renderers[kind]._navSessions.get(id).navigationGeneration, navBefore + 1, `${kind}: new navigationGeneration started despite cross-origin fallback`));
      checker.check(() => assert.equal(isFrameLoadingShown(h), true, `${kind}: loading overlay shown while cross-origin frame reloads`));
      checker.check(() => assert.ok(h.totalIframeNavActions() > writesBefore, `${kind}: fallback performed a real iframe src navigation action`));
      checker.check(() => assert.equal(findTab(h, id) && findTab(h, id).dataset.status, "running", `${kind}: process status stays Running during frame reload`));

      const curFrame = h.currentFrame(kind, id);
      fireFrameEvent(curFrame, "load");
      await settle();
      checker.check(() => assert.equal(isFrameLoadingShown(h), false, `${kind}: current generation load readies cross-origin reload`));
      checker.check(() => assert.ok(curFrame && curFrame.hidden === false, `${kind}: iframe visible after cross-origin reload ready`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("cross-origin iframe Reload src fallback");
});

// Contract owner: T24 (T26 live defect: 5s long-loading Reload hint was overwritten by next 500ms/2s tick and poll re-showed loading frame)
contract("contract: long-loading Reload hint survives periodic status repaints and keeps loading iframe hidden until ready", "T24", async () => {
  const checker = makeChecker();
  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const id = `long-load-persist-${kind}`;
      const infoUrl = kind === "dsh-web" ? "dshInfoByID" : "ocInfoByID";
      h.controller[infoUrl][id] = { iframe_src: `/synthetic/long-load-${kind}/`, host: "", port: "19099", version: "1.0.0" };
      h.seed([makeInstance(id, kind, "running")]);
      await h.select(id, 600);
      const ov = () => h.document.getElementById(kind === "dsh-web" ? "dsh-loading" : "opencode-loading");
      const reloadBtn = () => ov().querySelector(".web-loading-reload");
      const frame0 = h.currentFrame(kind, id);
      checker.check(() => assert.ok(frame0, `${kind}: frame exists`));
      if (frame0) fireFrameEvent(frame0, "load");
      await settle();
      const renderer = h.renderers[kind];
      const genBeforeManual = renderer._navSessions.get(id).navigationGeneration;
      renderer.reloadFrame(id);
      const genAfterManual = renderer._navSessions.get(id).navigationGeneration;
      checker.check(() => assert.equal(genAfterManual, genBeforeManual + 1, `${kind}: manual reload opened new generation`));

      // Advance clock past 5s timer so long-loading timer fires.
      h.clock.advance(5300);
      await settle(10);
      const visibleReloadAtTimer = () => {
        const b = reloadBtn();
        return !!(b && !b.hidden);
      };
      checker.check(() => assert.ok(visibleReloadAtTimer(), `${kind}: Reload button visible immediately after 5s timer`));

      // Simulate repeated periodic poll ticks and status repaints (every ~500ms over next 3s)
      for (let step = 0; step < 6; step++) {
        h.clock.advance(500);
        await settle(10);
        checker.check(() => {
          const curFrame = h.currentFrame(kind, id);
          assert.ok(visibleReloadAtTimer(), `${kind}: Reload button STILL visible after +${(step + 1) * 500}ms periodic repaint (tick ${step + 1})`);
          assert.match(ov().textContent, /taking a long time to load/, `${kind}: long-loading copy preserved across periodic repaint (tick ${step + 1})`);
          assert.ok(curFrame && curFrame.hidden === true, `${kind}: loading iframe remains hidden during periodic repaint (tick ${step + 1})`);
          assert.equal(findTab(h, id) && findTab(h, id).dataset.status, "running", `${kind}: process tab stays Running throughout document loading`);
        });
      }

      // Click real Reload button -> new generation, timer resets (showReload false until new 5s timer), then current load readies
      reloadBtn().click();
      await settle(10);
      checker.check(() => assert.equal(renderer._navSessions.get(id).navigationGeneration, genAfterManual + 1, `${kind}: Reload button click opened the next generation`));
      const frameAfterClick = h.currentFrame(kind, id);
      if (frameAfterClick) fireFrameEvent(frameAfterClick, "load");
      await settle();
      checker.check(() => assert.equal(ov().hidden, true, `${kind}: loading overlay hidden once current reloaded generation loads`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("long-loading Reload hint persistence across ticks");
});

// Contract owner: T21+T24 (owner-approved v3 banner: design/status-banner-layout.png, left icon + left-aligned text, full-screen cards unchanged)
contract("contract: retained-iframe Unhealthy and Stopping use left-icon banner without instance line and fall back to centered card without iframe", "T21+T24", async () => {
  const checker = makeChecker();
  const compactCss = cssRuleBlock('#dsh-loading[data-compact="true"],');
  checker.check(() => assert.match(compactCss, /flex:\s*0 0 auto/, "banner keeps flex: 0 0 auto inside panel flex column"));
  checker.check(() => assert.match(compactCss, /display:\s*grid/, "banner internal layout is grid for icon+text alignment"));
  checker.check(() => assert.match(compactCss, /grid-template-columns:\s*auto auto minmax\(0, 1fr\)/, "banner columns: icon | title | desc"));
  checker.check(() => assert.match(shipped.index, /data-banner-tone="unhealthy"\][^{]*\{[^}]*background:\s*var\(--warning-bg\)/, "unhealthy tone uses theme warning background"));
  checker.check(() => assert.match(shipped.index, /\[data-compact="true"\]\s+\.web-banner-desc\s*\{[^}]*grid-row:\s*1/, "banner desc sits on row 1 beside title"));
  checker.check(() => assert.match(shipped.index, /\[data-compact="true"\]\s+\.dsh-loading-title[^{]*\{[^}]*align-self:\s*baseline[^}]*font-size:\s*14px[^}]*line-height:\s*20px/, "banner title uses 14px/20px baseline alignment"));
  checker.check(() => assert.match(shipped.index, /\[data-compact="true"\]\s+\.web-banner-desc[^{]*\{[^}]*align-self:\s*baseline[^}]*font-size:\s*14px[^}]*line-height:\s*20px/, "banner desc uses matching 14px/20px baseline alignment"));
  const compactIconCss = cssRuleBlock('#dsh-loading[data-compact="true"] .web-status-icon,');
  checker.check(() => assert.match(compactIconCss, /width:\s*22px/, "compact banner icon slot sized 22px on the left"));
  checker.check(() => assert.doesNotMatch(compactIconCss, /display:\s*none/, "compact banner icon slot is displayed, not display:none"));

  for (const kind of ["dsh-web", "opencode-web"]) {
    const h = await createHarness();
    try {
      const id = `banner-v3-${kind}`;
      const infoUrl = kind === "dsh-web" ? "dshInfoByID" : "ocInfoByID";
      const loadingId = kind === "dsh-web" ? "dsh-loading" : "opencode-loading";
      const ov = () => h.document.getElementById(loadingId);
      const titleEl = () => ov().querySelector(`.${kind === "dsh-web" ? "dsh" : "opencode"}-loading-title`);
      const infoEl = () => ov().querySelector(`.${kind === "dsh-web" ? "dsh" : "opencode"}-loading-info`);
      const descEl = () => ov().querySelector(".web-banner-desc");
      const iconEl = () => ov().querySelector(".web-status-icon");
      const frameOf = () => h.currentFrame(kind, id);

      // Set up running frame first so iframe is ready.
      h.controller[infoUrl][id] = { iframe_src: `/synthetic/banner-v3-${kind}/`, host: "", port: "19099", version: "1.0.0" };
      h.seed([makeInstance(id, kind, "running")]);
      await h.select(id, 600);
      h.clock.advance(600);
      await settle(10);
      if (frameOf()) fireFrameEvent(frameOf(), "load");
      await settle();

      // 1. Unhealthy with retained iframe -> left icon + banner tone + desc + last_error, no instance: line
      h.setSnapshot([makeInstance(id, kind, "unhealthy", { last_error: "probe-timeout-banner-v3" })], {}, 2);
      await h.refresh();
      checker.check(() => assert.equal(ov().dataset.compact, "true", `${kind}/unhealthy: compact banner mode`));
      checker.check(() => assert.equal(ov().dataset.bannerTone, "unhealthy", `${kind}/unhealthy: warning banner tone`));
      checker.check(() => assert.ok(iconEl() && !iconEl().hidden && iconEl().dataset.icon === "unhealthy", `${kind}/unhealthy: static ring-exclamation icon present on left`));
      checker.check(() => assert.equal(titleEl().textContent, "Unhealthy", `${kind}/unhealthy: title is exact Unhealthy`));
      checker.check(() => assert.ok(descEl() && !descEl().hidden && descEl().textContent === "The process is still running and can be stopped.", `${kind}/unhealthy: description on right row 1`));
      checker.check(() => assert.ok(infoEl() && !infoEl().hidden && /last_error:\s*probe-timeout-banner-v3/.test(infoEl().textContent), `${kind}/unhealthy: last_error on row 2`));
      checker.check(() => assert.doesNotMatch(ov().textContent, /instance:/, `${kind}/unhealthy: no instance: ID debug line in banner`));
      checker.check(() => assert.ok(frameOf() && frameOf().hidden === false, `${kind}/unhealthy: iframe kept visible`));
      checker.check(() => assert.notEqual(frameOf().style.pointerEvents, "none", `${kind}/unhealthy: kept iframe remains interactive`));

      // 2. Stopping in progress (no error) with retained iframe -> icon + desc, last_error row hidden (collapses), iframe dimmed & non-interactive
      h.setSnapshot([makeInstance(id, kind, "stopping")], {}, 3);
      await h.refresh();
      checker.check(() => assert.equal(ov().dataset.compact, "true", `${kind}/stopping: compact banner mode`));
      checker.check(() => assert.equal(ov().dataset.bannerTone, "stopping", `${kind}/stopping: stopping banner tone`));
      checker.check(() => assert.ok(iconEl() && !iconEl().hidden && iconEl().dataset.icon === "stopping", `${kind}/stopping: ring+square icon on left`));
      checker.check(() => assert.equal(titleEl().textContent, "Stopping", `${kind}/stopping: title exact Stopping`));
      checker.check(() => assert.ok(descEl() && !descEl().hidden && /not interactive/.test(descEl().textContent), `${kind}/stopping: non-interactive note beside title`));
      checker.check(() => assert.ok(infoEl() && infoEl().hidden === true && infoEl().textContent === "", `${kind}/stopping: empty error row hidden cleanly`));
      checker.check(() => assert.doesNotMatch(ov().textContent, /instance:/, `${kind}/stopping: no instance: line in banner`));
      checker.check(() => assert.equal(frameOf().style.pointerEvents, "none", `${kind}/stopping: old iframe pointer-events none`));

      // 3. Stopping failed (stop_attempt_failed=true + last_error) -> last_error row shown, Retry Stop enabled, NO fake Attempt N number
      h.setSnapshot([makeInstance(id, kind, "stopping", { last_error: "SIGTERM timed out 77", stop_attempt_failed: true })], {}, 4);
      await h.refresh();
      checker.check(() => assert.ok(infoEl() && !infoEl().hidden && /last_error:.*SIGTERM timed out 77/.test(infoEl().textContent), `${kind}/stopping failed: last_error visible`));
      checker.check(() => assert.doesNotMatch(ov().textContent, /Attempt\s+\d/i, `${kind}/stopping: no fabricated attempt count`));
      const retryBtns = collectActionButtons(h).filter((b) => actionLabel(b) === "Retry Stop");
      checker.check(() => assert.ok(retryBtns.some((b) => buttonEnabled(b)), `${kind}/stopping failed: header Retry Stop button enabled`));

      // 4. Back to running ready -> compact off, opacity restored, interactive again
      h.setSnapshot([makeInstance(id, kind, "running")], {}, 5);
      await h.refresh();
      checker.check(() => assert.equal(ov().hidden, true, `${kind}/running restored: banner hidden when iframe ready`));
      checker.check(() => assert.notEqual(frameOf().style.opacity, "0.55", `${kind}/running restored: iframe opacity restored from dim`));
      checker.check(() => assert.notEqual(frameOf().style.pointerEvents, "none", `${kind}/running restored: pointer events restored`));
      checker.check(() => assert.equal(descEl().textContent, "", `${kind}/running: hidden desc cleared text`));

      // 5. Full-screen card (stopped) untouched: desc hidden & empty, info visible with lines
      h.setSnapshot([makeInstance(id, kind, "stopped")], {}, 6);
      await h.refresh();
      checker.check(() => assert.equal(ov().dataset.compact, "false", `${kind}/stopped: full-screen card mode`));
      checker.check(() => assert.ok(!ov().hidden && iconEl() && iconEl().dataset.icon === "stopped", `${kind}/stopped: centered stopped card and static ring`));
      checker.check(() => assert.equal(descEl().hidden, true, `${kind}/stopped: banner desc hidden in full card`));
      checker.check(() => assert.equal(infoEl().hidden, false, `${kind}/stopped: full card info lines visible`));
    } finally {
      h.dispose();
      await settle(10);
    }
  }
  checker.assertClean("v3 left-icon banner without instance line and centered full cards unchanged");
});
// Contract owner: PR review (cross-instance pending isolation, T23)
contract("contract: concurrent operations on different instances keep independent pending timers and late errors", "T23", async () => {
  const checker = makeChecker();

  // Scenario 1: Restart on A hangs; user starts Stop on B, B completes.
  // A must still hold its pending identity and disabled Start button, and
  // A's own 30s confirm timer must still fire (never cleared by B).
  {
    const h = await createHarness();
    try {
      const a = makeInstance("iso-a", "dsh-web", "stopped");
      const b = makeInstance("iso-b", "dsh-web", "running");
      h.setSnapshot([a, b], {}, 1);
      h.seed([a, b]);
      await h.select(a.id);

      const restartA = h.controller.holdNext("POST", "/api/instances/restart");
      const pa = h.call("restartInstance()");
      pa.catch(() => {});
      await settle(5);
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/restart"), 1, "A restart POST issued once"));

      await h.select(b.id);
      const stopB = h.controller.holdNext("POST", "/api/instances/stop");
      const pb = h.call("stopInstance()");
      pb.catch(() => {});
      await settle(5);
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/stop"), 1, "B stop POST issued once"));

      // Finish B's stop while A's restart POST is still hanging.
      h.setSnapshot([a, makeInstance(b.id, b.kind, "stopped")], {}, 2);
      stopB.resolve({ status: "ok" });
      await pb;
      await settle(20);

      const afterB = h.readPending();
      checker.check(() => assert.equal(afterB.present, true, "B completion must not clear A's still-pending slot"));
      checker.check(() => assert.equal(afterB.id, a.id, "remaining pending is A's operation"));
      checker.check(() => assert.equal(afterB.action, "restart", "A pending action preserved after B settles"));

      await h.select(a.id);
      h.setSnapshot([a, makeInstance(b.id, b.kind, "stopped")], {}, 3);
      await h.refresh();
      await settle();
      const aStartBtn = findActionButtonAnyState(h, "restart");
      checker.check(() => assert.ok(aStartBtn && !buttonEnabled(aStartBtn), "A Start/Restart submit stays disabled while A POST is still in flight"));

      // Advance past A's 30s bounded confirmation: A's own timer still fires.
      for (let i = 0; i < 32 && h.readPending().present; i++) {
        h.clock.advance(1000);
        await settle(3);
      }
      checker.check(() => assert.equal(h.readPending().present, false, "A's 30s confirm timer was not lost when B started/finished"));
      const noticeText = mainText(h) + " " + visibleText(h.document.getElementById("instance-actions"));
      checker.check(() => assert.match(noticeText, /unconfirmed|not confirmed|not yet confirmed/i, "A timeout renders bounded unconfirmed notice"));

      // Cleanup pending A held POST so dispose leaves nothing dangling.
      h.setSnapshot([makeInstance("iso-a-new", "dsh-web", "starting", { restarted_from: a.id }), makeInstance(b.id, b.kind, "stopped")], { [a.id]: "iso-a-new" }, 4);
      restartA.resolve({ id: "iso-a-new", status: "starting" });
      await pa;
      await settle(10);
      checker.assertClean("cross-instance pending/timer isolation");
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // Scenario 2: A restart POST in flight; another operation on B starts (and stays
  // in flight); A then rejects with explicit 400. A is NOT superseded by B, so its
  // failure carries .error (not swallowed into bare {ok:false}), and A's late
  // completion must not release B's still-in-flight pending.
  {
    const h = await createHarness();
    try {
      const a = makeInstance("iso2-a", "dsh-web", "stopped");
      const b = makeInstance("iso2-b", "dsh-web", "running");
      h.setSnapshot([a, b], {}, 1);
      h.seed([a, b]);
      await h.select(a.id);

      const restartA = h.controller.holdNext("POST", "/api/instances/restart");
      const pa = h.call(`restartOperation(${JSON.stringify(a.id)})`);
      pa.catch(() => {});
      await settle(5);

      const stopB = h.controller.holdNext("POST", "/api/instances/stop");
      const pb = h.call(`stopOperation(${JSON.stringify(b.id)})`);
      pb.catch(() => {});
      await settle(5);

      // A rejects 400 while B's Stop POST is still held.
      restartA.resolve({ error: "synthetic pre-commit restart failure" }, 400);
      const ra = await pa;
      await settle(20);
      checker.check(() => assert.equal(ra && ra.ok, false, "A failed operation reports ok:false"));
      checker.check(() => assert.ok(ra && ra.error, "A late explicit 400 failure carries error instead of being silently swallowed"));

      // B's pending must still be alive after A's completion.
      await h.select(b.id);
      const bBtn = findActionButtonAnyState(h, "stop");
      checker.check(() => assert.ok(bBtn && !buttonEnabled(bBtn), "A completion does not re-enable B submit while B POST is in flight"));
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/stop"), 1, "B stop POST not duplicated"));

      h.setSnapshot([makeInstance(a.id, a.kind, "stopped"), makeInstance(b.id, b.kind, "stopped")], {}, 2);
      stopB.resolve({ status: "ok" });
      await pb;
      await settle(10);
      checker.check(() => assert.equal(h.alerts.length, 0, "operation-level promises do not alert by themselves"));
      checker.assertClean("cross-instance independent late failure delivery");
    } finally {
      h.dispose();
      await settle(10);
    }
  }
});
// Contract owner: PR review (Restart post-commit Spawn failure HTTP 400, API.md)
contract("contract: Restart 400 refreshes and follows replacements to new failed card while pre-commit 400 still reports", "T22+T23", async () => {
  const checker = makeChecker();

  // Post-commit Spawn failure: old ID is now an alias in replacements; new failed row visible.
  {
    const h = await createHarness();
    try {
      const old = makeInstance("r400-old", "dsh-web", "stopped");
      const other = makeInstance("r400-other", "opencode-web", "running");
      h.setSnapshot([old, other], {}, 1);
      h.seed([old, other]);
      await h.select(old.id);
      await h.refresh();

      const restart = h.controller.holdNext("POST", "/api/instances/restart");
      const promise = h.call("restartInstance()");
      promise.catch(() => {});
      await settle(5);
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/restart"), 1, "restart POST issued"));

      const newFailed = makeInstance("r400-new", "dsh-web", "failed", {
        restarted_from: old.id,
        last_error: "spawn failed: synthetic binary error",
      });
      h.setSnapshot([newFailed, other], { [old.id]: newFailed.id }, 2);
      const listGetsBefore = countInstanceListGET(h);
      restart.resolve({ error: "spawn failed: synthetic binary error" }, 400);
      await promise;
      await settle(20);

      checker.check(() => assert.ok(countInstanceListGET(h) > listGetsBefore, "Restart 400 triggers GET /api/instances refresh"));
      checker.check(() => assert.equal(h.get("state.activeInst"), newFailed.id, "Restart 400 after commit continues selection to new instance ID"));
      checker.check(() => assert.equal(h.alerts.length, 0, "post-commit Spawn failure converges on new card without generic alert"));
      const text = mainText(h);
      checker.check(() => assert.match(text, /Failed/, "new failed card is rendered after continuation"));
      checker.check(() => assert.ok(text.includes("spawn failed: synthetic binary error"), "new failed card shows the Spawn failure reason (last_error)"));
      checker.assertClean("Restart post-commit 400 continuation");
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // Pre-commit 400 (no replacement committed): still surfaces error feedback to user and refreshes.
  {
    const h = await createHarness();
    try {
      const old = makeInstance("r400-pre-old", "dsh-web", "stopped");
      h.setSnapshot([old], {}, 1);
      h.seed([old]);
      await h.select(old.id);
      await h.refresh();
      const listGetsBefore = countInstanceListGET(h);

      const restart = h.controller.holdNext("POST", "/api/instances/restart");
      const promise = h.call("restartInstance()");
      promise.catch(() => {});
      await settle(5);
      h.setSnapshot([old], {}, 3);
      restart.resolve({ error: "pre-commit write failed" }, 400);
      await promise;
      await settle(20);

      checker.check(() => assert.ok(countInstanceListGET(h) > listGetsBefore, "pre-commit Restart 400 also refreshes list"));
      checker.check(() => assert.equal(h.get("state.activeInst"), old.id, "pre-commit failure keeps old record selected"));
      checker.check(() => assert.equal(h.alerts.length, 1, "pre-commit 400 without replacement reports error to user"));
      checker.assertClean("Restart pre-commit 400 feedback");
    } finally {
      h.dispose();
      await settle(10);
    }
  }
});
// Contract owner: PR review (unified Delete convergence, PLAN §3.3/§4.2, API.md)
contract("contract: Delete operation disables on pending and converges 409/404/410 without alert or re-delete", "T22+T23", async () => {
  const checker = makeChecker();

  // 1. Pending dedup + synchronous Delete button disable + confirm=false guard.
  {
    const h = await createHarness();
    try {
      const a = makeInstance("del-pend-a", "dsh-web", "stopped");
      const b = makeInstance("del-pend-b", "dsh-web", "running");
      h.setSnapshot([a, b], {}, 1);
      h.seed([a, b]);
      await h.select(a.id);

      h.setConfirmResult(false);
      await h.call("deleteInstance()");
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/delete"), 0, "cancelled confirm sends no Delete POST"));
      checker.check(() => assert.equal(h.readPending().present, false, "cancelled confirm establishes no pending"));

      h.setConfirmResult(true);
      const handle = h.controller.holdNext("POST", "/api/instances/delete");
      const p1 = h.call("deleteInstance()");
      p1.catch(() => {});
      await settle(5);
      const pend = h.readPending();
      checker.check(() => assert.equal(pend.present, true, "confirmed Delete establishes pendingAction"));
      checker.check(() => assert.ok(pend.action === "delete" && pend.id === a.id, "delete pending carries action delete and target ID"));
      const delBtn = h.document.getElementById("instance-actions").querySelectorAll("button").find((btn) => (btn.textContent || "").trim() === "Delete");
      checker.check(() => assert.ok(delBtn && buttonEnabled(delBtn) === false, "Delete button is disabled while delete pending"));

      // Duplicate deleteOperation for same ID while in flight merges into same promise (one POST).
      const dupResult = h.call(`deleteOperation(${JSON.stringify(a.id)})`);
      await settle(5);
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/delete"), 1, "duplicate delete merges into one POST"));

      h.setSnapshot([b], {}, 2);
      handle.resolve({ status: "ok" });
      await p1;
      await dupResult;
      await settle(20);
      checker.check(() => assert.equal(h.readPending().present, false, "Delete completion releases pending"));
      checker.check(() => assert.equal(h.alerts.length, 0, "successful Delete has no alert"));
      checker.check(() => assert.equal(h.get("state.activeInst"), b.id, "deleted active row auto-selects surviving instance after refresh"));
      checker.assertClean("Delete pending and confirm guard");
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // 2. Cross-tab 404 (already deleted elsewhere): refresh convergence, no alert.
  {
    const h = await createHarness();
    try {
      const a = makeInstance("del-404-a", "dsh-web", "stopped");
      const b = makeInstance("del-404-b", "dsh-web", "stopped");
      h.setSnapshot([a, b], {}, 1);
      h.seed([a, b]);
      await h.select(a.id);
      const handle = h.controller.holdNext("POST", "/api/instances/delete");
      const p = h.call("deleteInstance()");
      p.catch(() => {});
      await settle(5);
      h.setSnapshot([b], {}, 2);
      const listBefore = countInstanceListGET(h);
      handle.resolve({ error: "not found" }, 404);
      await p;
      await settle(20);
      checker.check(() => assert.equal(h.alerts.length, 0, "Delete 404 (already deleted) does not alert"));
      checker.check(() => assert.ok(countInstanceListGET(h) > listBefore, "Delete 404 triggers refresh"));
      checker.check(() => assert.equal(h.get("state.activeInst"), b.id, "Delete 404 converges selection to surviving row"));
      checker.assertClean("Delete 404 convergence");
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // 3. Cross-tab 409 (status changed, e.g. running again): refresh convergence, keep row selected, no alert.
  {
    const h = await createHarness();
    try {
      const a = makeInstance("del-409-a", "dsh-web", "stopped");
      h.setSnapshot([a], {}, 1);
      h.seed([a]);
      await h.select(a.id);
      const handle = h.controller.holdNext("POST", "/api/instances/delete");
      const p = h.call("deleteInstance()");
      p.catch(() => {});
      await settle(5);
      h.setSnapshot([makeInstance(a.id, a.kind, "running")], {}, 2);
      handle.resolve({ error: "invalid_instance_state", id: a.id, status: "running" }, 409);
      await p;
      await settle(20);
      checker.check(() => assert.equal(h.alerts.length, 0, "Delete 409 does not alert"));
      checker.check(() => assert.equal(h.get(`state.instances.find(i => i.id === ${JSON.stringify(a.id)}).status`), "running", "Delete 409 applies fresh status"));
      checker.check(() => assert.equal(h.get("state.activeInst"), a.id, "Delete 409 keeps surviving row selected"));
      checker.check(() => assert.equal(countRequests(h, "POST", "/api/instances/delete"), 1, "Delete 409 never auto-retries delete"));
      checker.assertClean("Delete 409 convergence");
    } finally {
      h.dispose();
      await settle(10);
    }
  }

  // 4. Cross-tab 410 (alias replaced by new_id): follow UI selection to current ID,
  //    never delete new_id, never alert.
  {
    const h = await createHarness();
    try {
      const oldRow = makeInstance("del-410-old", "dsh-web", "stopped");
      const other = makeInstance("del-410-other", "dsh-web", "stopped");
      const newRow = makeInstance("del-410-new", "dsh-web", "stopped");
      h.setSnapshot([oldRow, other], {}, 1);
      h.seed([oldRow, other]);
      await h.select(oldRow.id);
      const handle = h.controller.holdNext("POST", "/api/instances/delete");
      const p = h.call("deleteInstance()");
      p.catch(() => {});
      await settle(5);
      h.setSnapshot([newRow, other], { [oldRow.id]: newRow.id }, 2);
      handle.resolve({ error: "instance_replaced", id: oldRow.id, new_id: newRow.id }, 410);
      await p;
      await settle(20);
      checker.check(() => assert.equal(h.alerts.length, 0, "Delete 410 does not alert"));
      checker.check(() => assert.equal(h.get("state.activeInst"), newRow.id, "Delete 410 continues UI selection to current replacement ID"));
      const deletePosts = h.reqs.filter((r) => r.method === "POST" && r.url === "/api/instances/delete");
      checker.check(() => assert.equal(deletePosts.length, 1, "Delete 410 sends exactly one delete POST"));
      checker.check(() => assert.equal(JSON.parse(deletePosts[0].body || "{}").id, oldRow.id, "Delete never re-issues delete against new_id (API.md 410 rule)"));
      checker.assertClean("Delete 410 continuation without re-delete");
    } finally {
      h.dispose();
      await settle(10);
    }
  }
});
// Contract owner: PR review (unknown action matrix, PLAN §1.1 rule 1 and §4.4)
contract("contract: unknown lifecycle status offers neither Start nor Delete in capability matrix or buttons", "T21", async () => {
  const checker = makeChecker();
  const h = await createHarness();
  try {
    for (const kind of ["dsh-web", "opencode-web"]) {
      const inst = makeInstance(`unknown-act-${kind}`, kind, "unknown");
      h.setSnapshot([inst], {}, 1);
      h.seed([inst]);
      await h.select(inst.id);
      const pres = h.get(`lifecyclePresentation(${JSON.stringify(inst)})`);
      checker.check(() => assert.equal(pres.status, "unknown", `${kind}: unknown status mapped to unknown presentation`));
      checker.check(() => assert.equal(pres.actions.start, false, `${kind}: unknown must not expose Start`));
      checker.check(() => assert.equal(pres.actions.delete, false, `${kind}: unknown must not expose Delete`));
      checker.check(() => assert.equal(pres.actions.stop, false, `${kind}: unknown must not expose Stop`));
      const buttons = h.document.getElementById("instance-actions").querySelectorAll("button").filter((btn) => buttonVisible(btn));
      checker.check(() => assert.ok(!buttons.some((btn) => /^(Start|Delete)$/.test((btn.textContent || "").trim())), `${kind}: unknown renders no visible Start/Delete button`));
    }
    // Positive control: the three terminal statuses still expose Start + Delete.
    for (const st of ["stopped", "failed", "exited"]) {
      const pres = h.get(`lifecyclePresentation(${JSON.stringify(makeInstance("pos-" + st, "dsh-web", st))})`);
      checker.check(() => assert.ok(pres.actions.start && pres.actions.delete && !pres.actions.stop, `${st}: keeps Start + Delete`));
    }
    checker.assertClean("unknown capability matrix");
  } finally {
    h.dispose();
    await settle(10);
  }
});
