// Behavioural tests for issue #143 T24: the two embedded-web renderers stop
// and resume exactly on the sticky #137 credential latch.
//
// Both renderers run TWO self-rescheduling loops of their own, outside the
// page's pollers:
//   * the ready-wait poll (`_startPolling`) — a bare fetch whose success
//     branch ASSIGNS iframe.src, i.e. the renderer's auto-recovery dial;
//   * the scope poll (`_startScopeMonitoring`) — a bare fetch every ~1.5s.
// Neither goes through window.api, so neither inherits the wrapper's auth
// handling: each has to read `window.state.authExpired` itself. Against a
// revoked / expired credential every one of those requests 401s and is
// charged to the per-IP auth limiter (20/min), and a dial would start a new
// iframe navigation against a dead session — both are the #137 retry storm
// PLAN §2.4 / §5.D.5 forbid.
//
// This suite holds NO copy of the logic: the REAL renderer files are loaded
// into a stubbed browser and driven, so what is counted is the requests and
// iframe navigations the shipped code actually performs. The matrix per kind:
//   live            → the poll asks, the iframe dials, exactly once;
//   revoked early   → no request at all, no src ever assigned;
//   revoked in    → ticks stop at the latch; even a server that would now
//     flight         answer ready never gets asked, so no re-dial;
//   re-login      → a FRESH page load (re-loaded renderer, latch gone)
//                    builds the iframe again — the only recovery path.
//
// Run: node --test testdata/web_renderer_auth_latch.test.mjs
// (also wired into web_renderer_auth_latch_test.go for `go test`).
import test, { after } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

const here = dirname(fileURLToPath(import.meta.url));

// Fake DOM: elements are plain objects. The renderers only need identity,
// `hidden`, `dataset`, `src`, visibility helpers and a querySelector that
// resolves their own fixed selectors (the loading overlay's title/info lines
// are auto-stubbed — this suite counts network and navigation, not paint).
function fakeEl(tag, registry, id = '') {
    const el = {
        tagName: (tag || 'div').toUpperCase(),
        id,
        hidden: true,
        isConnected: true,
        style: {},
        textContent: '',
        dataset: {},
        children: [],
        _class: new Set(),
        setAttribute(k, v) { this.dataset['attr_' + k] = v; },
        getAttribute(k) { return this.dataset['attr_' + k]; },
        appendChild(c) { this.children.push(c); if (registry) registry.register(c); return c; },
        insertBefore(c) { this.children.push(c); if (registry) registry.register(c); return c; },
        remove() { this.isConnected = false; },
        showModal() {},
        close() {},
        querySelector(sel) { return el._find(sel, false); },
        querySelectorAll(sel) { return el._find(sel, true) || []; },
        _find(sel, all) {
            const hits = [];
            const walk = (n) => {
                for (const c of n.children) {
                    const name = String(c.className || '').split(/\s+/);
                    const hit = sel.startsWith('#') ? c.id === sel.slice(1)
                        : sel.startsWith('.') ? name.includes(sel.slice(1))
                            : c.tagName === sel.toUpperCase();
                    if (hit) hits.push(c);
                    walk(c);
                }
            };
            walk(el);
            // A class selector only ever targets the loading overlay's text
            // lines in these renderers — auto-stub that leaf so the real
            // element-creating flow still runs untouched.
            if (!hits.length && sel.startsWith('.')) {
                const stub = fakeEl('div', null);
                el.children.push(stub);
                return stub;
            }
            return all ? hits : (hits[0] || null);
        },
    };
    Object.defineProperty(el, 'classList', {
        value: {
            add: (...n) => n.forEach((x) => el._class.add(x)),
            remove: (...n) => n.forEach((x) => el._class.delete(x)),
            contains: (n) => el._class.has(n),
        },
    });
    return el;
}
// Saved browser globals, restored by the `after` hook at the bottom.
let installed = null;

const KINDS = {    'opencode-web': {
        file: 'opencode_web.js',
        panel: 'opencode-panel',
        framesHost: '#opencode-frames',
        infoUrl: '/api/instances/opencode?id=',
        scopeUrl: '/api/instances/opencode/scope?id=',
        // No port on the first ticks: the loop stays armed and self-reschedules,
        // which is the state a revoke can land in.
        infoStarting: { port: '', iframe_src: '' },
        infoReady: { port: '4090', iframe_src: '/__opencode/oc-1/', version: '1.18.0', version_supported: true },
        readySrc: '/__opencode/oc-1/',
    },
    'dsh-web': {
        file: 'dsh_web.js',
        panel: 'dsh-panel',
        framesHost: '#dsh-frames',
        infoUrl: '/api/instances/dsh?id=',
        scopeUrl: '/api/instances/dsh/scope?id=',
        infoStarting: { iframe_src: '' },
        infoReady: {
            iframe_src: 'http://203.0.113.9:40002/?token=PROXYTOKEN',
            version: '0.2.0', version_supported: true, remote_capable: true, overlay_verified: true,
        },
        readySrc: 'http://203.0.113.9:40002/?token=PROXYTOKEN',
    },
};

// Load the shipped renderer against a stubbed browser. `reload: true` models
// the full page load after a re-login: brand new renderer instance, brand new
// state, latch gone.
function loadRenderer(kind, { authExpired = false, remote = false, reload = false, state = null } = {}) {
    const cfg = KINDS[kind];
    const source = readFileSync(join(here, '..', 'static', 'kinds', cfg.file), 'utf8');
    const registry = { els: new Map(), register(e) { if (e.id) this.els.set(e.id, e); } };
    const made = [];
    const calls = { info: 0, scope: 0, other: 0 };
    const timers = [];
    let seq = 0;
    let infoBody = cfg.infoStarting;
    let scopeBody = { scope: 'in-scope', directory: '' };
    // In-flight response control (T24 rework F3): hold=true parks every info
    // answer in `inFlight` until release() resolves it, so a revoke can be
    // placed strictly BETWEEN "request left" and "answer arrived".
    let hold = false;
    const inFlight = [];

    const ids = ['terminal-container', kind === 'dsh-web' ? 'dsh-scope-warning' : 'opencode-scope-warning'];
    for (const id of ids) registry.register(fakeEl('div', registry, id));
    const panel = fakeEl('div', registry, cfg.panel);
    // The frames host lives INSIDE the panel, like the shipped markup.
    panel.appendChild(fakeEl('div', registry, cfg.framesHost.slice(1)));
    registry.register(panel);

    const win = {
        location: { origin: remote ? 'https://203.0.113.9:8080' : 'http://127.0.0.1:8080', hostname: remote ? '203.0.113.9' : '127.0.0.1', search: '' },
        isRemoteAccess: () => remote,
        isInstanceTerminalStatus: (s) => !(s === 'running' || s === 'unhealthy' || s === 'starting' || s === 'stopping'),
        state: state || { authExpired, instances: [{ id: 'oc-1', kind, status: 'running' }], activeInst: 'oc-1' },
        addEventListener() {},
        removeEventListener() {},
        registerRenderer(k, r) { if (k === kind) win.__renderer = r; },
        createElement(tag) { const e = fakeEl(tag, registry); made.push(e); return e; },
        getElementById(id) { return registry.els.get(id) || fakeEl('div', registry, id); },
        fetch: (url) => {
            if (url.startsWith(cfg.infoUrl)) {
                calls.info++;
                const answer = { ok: true, json: async () => infoBody };
                // holdResponse(): the answer stays in flight until release(),
                // so the revoke can be made to land AFTER the request left.
                if (hold) return new Promise((res) => { inFlight.push(res); });
                return Promise.resolve(answer);
            }
            if (url.startsWith(cfg.scopeUrl)) { calls.scope++; return Promise.resolve({ ok: true, json: async () => scopeBody }); }
            calls.other++;
            return Promise.resolve({ ok: true, json: async () => ({}) });
        },
        setTimeout(cb, ms) { timers.push({ cb, ms, id: ++seq }); return seq; },
        clearTimeout(id) { const i = timers.findIndex((t) => t.id === id); if (i >= 0) timers.splice(i, 1); },
        setInterval() { return 0; },
        clearInterval() {},
        console,
    };
    globalThis.window = win;
    // The renderers call the BARE globals (`document`, `fetch`,
    // `setTimeout`), so the stubs have to be installed there: a real timer
    // would keep re-arming a real network loop the test cannot observe.
    // Restored by the `after` hook below.
    if (!installed) {
        installed = { fetch: globalThis.fetch, setTimeout: globalThis.setTimeout, clearTimeout: globalThis.clearTimeout };
    }
    globalThis.fetch = (url, opts) => win.fetch(url, opts);
    globalThis.setTimeout = (cb, ms) => win.setTimeout(cb, ms);
    globalThis.clearTimeout = (id) => win.clearTimeout(id);
    // The renderers touch the DOM through the global `document`, not
    // `window.document`; hand them the same stub.
    globalThis.document = {
        createElement: (tag) => win.createElement(tag),
        getElementById: (id) => win.getElementById(id),
    };
    (0, eval)(source);
    assert.ok(win.__renderer, `${kind} renderer did not register`);

    const frame = () => {
        const host = panel.querySelector(cfg.framesHost);
        return (host && host.children.find((c) => c.tagName === 'IFRAME')) || null;
    };
    return {
        win, panel, frame, calls, cfg,
        // The armed timer queue — what the "loop stopped" assertions read.
        pendingTimers: () => timers.slice(),
        armReady() { infoBody = cfg.infoReady; },
        // Make the info answer a dial instruction AND park it in flight, so a
        // revoke lands strictly between "request left" and "answer arrived".
        holdReadyResponse() { infoBody = cfg.infoReady; hold = true; },
        async release() {
            hold = false;
            const waiters = inFlight.splice(0, inFlight.length);
            for (const res of waiters) res({ ok: true, json: async () => infoBody });
            for (let k = 0; k < 16; k++) await Promise.resolve();
        },
        // Virtual clock: one round = every callback armed right now, then
        // let the stubbed fetch promises settle. Deterministic regardless of
        // which loop armed its next tick first.
        async drain(rounds = 8) {
            for (let i = 0; i < rounds; i++) {
                const batch = timers.splice(0, timers.length);
                if (!batch.length) break;
                for (const t of batch) await t.cb();
                for (let k = 0; k < 12; k++) await Promise.resolve();
            }
        },
        // activate() runs its first tick synchronously and the rest on the
        // microtask queue; flush so the next assertion sees a settled state.
        async activate() {
            win.__renderer.activate({ id: 'oc-1', instance: win.state.instances[0] }, panel);
            for (let k = 0; k < 12; k++) await Promise.resolve();
        },
    };
}

after(() => {
    if (!installed) return;
    globalThis.fetch = installed.fetch;
    globalThis.setTimeout = installed.setTimeout;
    globalThis.clearTimeout = installed.clearTimeout;
    delete globalThis.window;
    delete globalThis.document;
    installed = null;
});

for (const [kind, cfg] of Object.entries(KINDS)) {
    test(`${kind}: live credential — the ready poll dials the iframe exactly once`, async () => {
        const h = loadRenderer(kind);
        await h.activate();
        await h.drain(1);
        assert.ok(h.calls.info >= 1, 'the ready poll never asked the info endpoint');
        assert.equal(h.frame().src, undefined, 'the iframe must stay un-navigated while still starting');
        h.armReady();
        await h.drain(1);
        assert.equal(h.frame().src, cfg.readySrc, 'a ready instance must get its iframe src');
        const dials = h.calls.info;
        await h.drain(4);
        assert.equal(h.calls.info, dials, 'a resolved poll must not re-dial every tick');
    });

    test(`${kind}: revoked BEFORE the loop runs — no request, no iframe navigation`, async () => {
        const h = loadRenderer(kind, { authExpired: true });
        await h.activate();
        await h.drain(6);
        assert.equal(h.calls.info, 0, 'the ready poll must not fetch against a dead credential');
        assert.equal(h.calls.scope, 0, 'the scope poll must not fetch against a dead credential');
        assert.equal(h.calls.other, 0, 'no other request may leave the renderer');
        const f = h.frame();
        assert.ok(!f || f.src === undefined || f.src === '', 'the iframe must never be navigated');
    });

    test(`${kind}: revoked BETWEEN TICKS — the armed loop stops at the latch and never re-dials`, async () => {
        const h = loadRenderer(kind);
        await h.activate();
        await h.drain(2);
        assert.ok(h.calls.info >= 2 && h.calls.scope >= 1, 'live control: both loops must be armed');
        const infoBefore = h.calls.info, scopeBefore = h.calls.scope;
        // The revoke: teardownAllTransportsOnAuthRevoke's latch (#143 T22).
        h.win.state.authExpired = true;
        // Even a server that would now answer ready must never be asked again.
        h.armReady();
        await h.drain(10);
        assert.equal(h.calls.info, infoBefore, 'the ready poll kept hammering after the revoke');
        assert.equal(h.calls.scope, scopeBefore, 'the scope poll kept hammering after the revoke');
        assert.equal(h.frame().src, undefined, 'the revoked renderer re-created / re-navigated an iframe');
        // T24 rework F2: "stopped" means the queue is EMPTY, not merely that
        // the current tick bailed — a guard that returns after re-arming the
        // next tick (M1) leaves a live loop here and dies on this assertion.
        assert.deepEqual(h.pendingTimers(), [], 'a latched renderer must leave no armed timer behind');
    });

    test(`${kind}: revoked WHILE THE RESPONSE IS IN FLIGHT — the late answer must not dial`, async () => {
        // T24 rework F3, the permanent regression for the post-`await fetch`
        // re-check (F1): the request left while the credential was still
        // valid, the revoke lands before the answer arrives, and the answer IS
        // a dial instruction (the ready iframe src). Without the re-check this
        // case is RED — the late response still assigns frame.src.
        const h = loadRenderer(kind);
        h.holdReadyResponse();
        await h.activate();
        assert.equal(h.calls.info, 1, 'the first ready-wait request must have left');
        assert.equal(h.frame().src, undefined, 'nothing to navigate on before the answer arrives');
        h.win.state.authExpired = true;   // the revoke lands mid-flight
        await h.release();                // …and only then does the answer land
        assert.equal(h.calls.info, 1, 'a latched renderer must not ask again');
        assert.equal(h.frame().src, undefined, 'the in-flight answer was used to navigate the iframe after the revoke');
        await h.drain(8);
        assert.equal(h.calls.info, 1, 'the loop kept hammering after the revoke landed mid-flight');
        assert.equal(h.frame().src, undefined, 'a late dial survived into a later tick');
        assert.deepEqual(h.pendingTimers(), [], 'both loops must be disarmed once the latch is set');
    });

    test(`${kind}: re-login = full page load, a fresh renderer dials again`, async () => {
        const dead = loadRenderer(kind, { authExpired: true });
        await dead.activate();
        await dead.drain(3);
        assert.equal(dead.calls.info, 0);
        // Full reload: new renderer, new state (the latch is rebuilt by the
        // document, never un-set in place), same instance still running.
        const fresh = loadRenderer(kind, { reload: true });
        await fresh.activate();
        await fresh.drain(1);
        fresh.armReady();
        await fresh.drain(1);
        assert.ok(fresh.calls.info >= 1, 'the reloaded page must poll again');
        assert.equal(fresh.frame().src, cfg.readySrc, 'the reloaded page must build a live iframe');
    });

    test(`${kind}: the latch is read, never cleared, and no iframe internals are touched`, () => {
        const src = readFileSync(join(here, '..', 'static', 'kinds', cfg.file), 'utf8');
        assert.match(src, /window\.state && window\.state\.authExpired === true/,
            'the renderer lost its authExpired guard');
        assert.ok(!/authExpired\s*=[^=]/.test(src),
            'a renderer must never un-latch the credential — only a fresh page load resets it');
        assert.ok(!/contentDocument/.test(src), 'the renderer must not reach into iframe DOM (cross origin)');
        assert.ok(!/new WebSocket|EventSource|fetch\([^)]*:\d{4}/.test(src),
            'the renderer must not open its own transport into the embed');
        assert.ok(!/iframe_src\s*\+[^;]*token=/.test(src),
            'page JS must not mint a token-bearing iframe URL (T25 cookie-only)');
    });
}

test('dsh-web: the ready poll dials with the SERVER-tokenized src only', async () => {
    const h = loadRenderer('dsh-web', { remote: true });
    await h.activate();
    await h.drain(1);
    h.armReady();
    await h.drain(1);
    assert.equal(h.frame().src, KINDS['dsh-web'].readySrc);
    assert.ok(h.frame().src.includes('token='), 'remote first navigation keeps the server-issued token');
});

test('dsh-web: no address-bar token fallback survives (T24 disposes T25 F3)', () => {
    const src = readFileSync(join(here, '..', 'static', 'kinds', 'dsh_web.js'), 'utf8');
    assert.ok(!/URLSearchParams\(/.test(src) && !/window\.location\.search/.test(src),
        'dsh_web.js must not read the address bar for a credential any more');
    assert.ok(!/\?token= URL/.test(src),
        'the remote warning must not point at a ?token= URL now that T25 strips it');
    assert.match(src, /Remote access requires authentication/,
        'the remote auth warning copy (pinned by TestUICopyIsEnglishOnly) is gone');
});
