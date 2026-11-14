package opencode_web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestRewriteRootAttrs(t *testing.T) {
	const mount = "/__opencode/abc123"

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			"src and href",
			`<link rel="stylesheet" href="/assets/index.css"><script src="/assets/index.js"></script>`,
			`<link rel="stylesheet" href="/__opencode/abc123/assets/index.css"><script src="/__opencode/abc123/assets/index.js"></script>`,
		},
		{
			"action and poster",
			`<form action="/submit"><video src="/v.mp4" poster="/p.jpg"></video></form>`,
			`<form action="/__opencode/abc123/submit"><video src="/__opencode/abc123/v.mp4" poster="/__opencode/abc123/p.jpg"></video></form>`,
		},
		{
			"protocol-relative untouched",
			`<script src="//cdn.example.com/x.js"></script>`,
			`<script src="//cdn.example.com/x.js"></script>`,
		},
		{
			"already prefixed is idempotent",
			`<script src="/__opencode/abc123/x.js"></script>`,
			`<script src="/__opencode/abc123/x.js"></script>`,
		},
		{
			"data-src and xlink:href untouched",
			`<img data-src="/lazy.png"><use xlink:href="/sprite.svg">`,
			`<img data-src="/lazy.png"><use xlink:href="/sprite.svg">`,
		},
		{
			"unquoted attribute value",
			`<img src=/x.png>`,
			`<img src=/__opencode/abc123/x.png>`,
		},
		{
			"no attributes",
			`<div>hello</div>`,
			`<div>hello</div>`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(rewriteRootAttrs([]byte(tt.in), mount))
			if got != tt.want {
				t.Fatalf("rewriteRootAttrs(%q) =\n  %q\nwant\n  %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestFixProxyHTMLSkipsCompressed(t *testing.T) {
	// A compressed HTML body must be passed through untouched (no splice).
	resp := newHTMLResponse(t, `<html><head></head></html>`)
	resp.Header.Set("Content-Encoding", "gzip")
	fixProxyHTML(resp, "/__opencode/x", "<base>", "/tmp/wt")
	if strings.Contains(readBody(t, resp), "<base>") {
		t.Fatal("compressed HTML must not be injected")
	}
}

func TestFixProxyHTMLCSPAnchor(t *testing.T) {
	// Anchor present → hash appended, no drift flag.
	resp := newHTMLResponse(t, `<html><head></head></html>`)
	resp.Header.Set("Content-Security-Policy", "script-src 'self' 'wasm-unsafe-eval'")
	missing := fixProxyHTML(resp, "/__opencode/x", "<base>", "/tmp/wt")
	if missing {
		t.Fatal("anchor present but reported missing")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "'sha256-") {
		t.Fatalf("hash not appended: %q", csp)
	}

	// Anchor absent → drift flagged, CSP left unchanged.
	resp = newHTMLResponse(t, `<html><head></head></html>`)
	resp.Header.Set("Content-Security-Policy", "script-src 'self'")
	missing = fixProxyHTML(resp, "/__opencode/x", "<base>", "/tmp/wt")
	if !missing {
		t.Fatal("anchor absent but not reported missing")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); strings.Contains(csp, "'sha256-") {
		t.Fatalf("hash appended without anchor: %q", csp)
	}
}

func TestBuildInjectScript(t *testing.T) {
	s := buildInjectScript("/__opencode/abc123", "d3Q", "/tmp/wt") // base64url("wt")
	for _, want := range []string{
		"history.replaceState",
		"opencode.settings.dat:defaultServerUrl",
		"opencode.global.dat:server", // server-list normalization
		"data-project",               // disable foreign projects (visible but inert)
		"home-add-project",           // L2 structural anchor (add-project entry)
		"MutationObserver",
		"d3Q",                 // the worktree base64url is embedded
		"mw-oc/hidden-report", // L2/L3 disable-effectiveness report
		"sidebar-rail",        // L2 structural anchor (session page)
		"home-session-search", // L2 structural anchor (home page, full-page embed lands here)
		// URL rewriting must also cover root-relative paths and URL objects,
		// otherwise opencode's promise client (which fetches `new URL(path,
		// baseUrl)`) hits the myworktree origin instead of the proxy and 404s.
		"u.charAt(0)==='/'", // root-relative path rewrite
		"i.href",            // URL-object branch
		"return new URL(h)", // rewrite a URL object's href
		// Preseed the persisted project list with the worktree so opencode's
		// "new session" button has a project to open (empty projects → the
		// home page's create button silently no-ops).
		"worktree:wtp",               // project list preseed
		"expanded:true",              // project list preseed
		"/tmp/wt",                    // raw worktree path is embedded
		`dn="wt"`,                    // server displayName literal = worktree basename
		"http:{url:location.origin}", // server entry uses the bare origin (single-server
		// mode: same key as opencode's canonical server, so resolveServerList
		// merges them and the home page renders like a native launch)
		"displayName:dn",                    // …and a display name (no raw-URL search placeholder)
		"defaultServerUrl',location.origin", // default server must be the origin too, else
		// state.active keys a server absent from the merged list and the
		// preseeded project (scoped under canonical "local") is never read
		"projects['local']",   // project preseed under the canonical scope key
		"var OW=Worker",       // rewrite Worker() script URLs (markdown highlight worker)
		"project-switch",      // disable session-page project switcher
		"pointer-events:none", // disable = block pointer events (keep visible)
		"aria-disabled",       // disable = mark aria-disabled
		"disable-failed",      // L3 reports when a foreign entry is still enabled
		// The project-switch rule must disable only NON-current worktree
		// entries: the current entry doubles as the sidebar expand/collapse
		// toggle and must stay interactive (WORKTREE-ISOLATION.md §2.4 entry
		// 2: keep current).
		`[data-action="project-switch"]:not([data-project="`,
		// fix3 (T06 attribution): runtime-created asset nodes (vite
		// preload-helper's <link>) bypass <base> with root-relative URLs —
		// the added-node sweep and its entry point must be in the script.
		"fixAssetEl",
		"sweepAssets",
		// fix4 (T06 fix3-flow raw): the observer sweep runs in a microtask
		// AFTER the browser already issued the bare request for a
		// post-insertion href/src assignment, so the rewrite must also exist
		// at the ASSIGNMENT point — the wrapped setAttribute, the wrapped
		// per-interface property setters, the install call itself, and the
		// idempotence marker that keeps a re-run from double-wrapping.
		"patchAssetAssign",
		"Object.getOwnPropertyDescriptor",
		"isAssetAttr",
		"HTMLLinkElement",
		"HTMLSourceElement",
		"__mwOcAsset",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("buildInjectScript missing %q", want)
		}
	}
	// fix2 (T06 real-page attribution): host-level grey-out caused collateral
	// damage on the real v2.2.7 DOM (13 dead elements: content-wrap/aside/etc.,
	// all pointer-events:none!important). The guard is entry-level only (plan
	// §D2): no host-grey code may remain in the script, static CSS included.
	for _, notWant := range []string{"disableHosts", "hostsCurrentRow", "hostsAddEntry", "aside:has(",
		// fix4 registered boundary: SVGUseElement.href is a read-only
		// SVGAnimatedString per spec, so there is no setter to wrap; the
		// interface must not appear in the wrap table (a wrong attempt would
		// shadow the spec getter and break <use> resolution in real browsers).
		"['SVGUseElement'"} {
		if strings.Contains(s, notWant) {
			t.Fatalf("buildInjectScript must not contain host-grey code %q", notWant)
		}
	}
}

// TestBuildInjectScriptSyntax verifies the injected inline script parses as
// valid JavaScript (it is spliced into a CSP-hashed <script> tag — a syntax
// error would white-screen the embedded opencode UI). Requires node on PATH;
// skipped otherwise so the suite still runs in node-less environments.
func TestBuildInjectScriptSyntax(t *testing.T) {
	s := buildInjectScript("/__opencode/abc123", "d3Q", "/tmp/wt")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available; skipping inject-script syntax check")
	}
	tmp, err := os.CreateTemp(t.TempDir(), "inject-*.js")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	if _, err := tmp.WriteString(s); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--check", tmp.Name()).CombinedOutput(); err != nil {
		t.Fatalf("inject script has a syntax error: %v\n%s\n--- script ---\n%s", err, out, s)
	}
}

func newHTMLResponse(t *testing.T, body string) *http.Response {
	t.Helper()
	resp := &http.Response{
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		StatusCode: 200,
	}
	resp.Header.Set("Content-Type", "text/html; charset=utf-8")
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestBuildInjectScriptSingleServer runs the injected script inside a node
// VM with a mocked browser environment and asserts the preseed yields the
// single-server state a native `opencode web` launch has: the persisted
// server entry carries the bare origin (so opencode's resolveServerList
// merges it with the canonical entry.tsx server), the project preseed lands
// under the canonical "local" scope, and the merged server list has exactly
// one entry with the worktree displayName preserved.
//
// It also simulates TWO instances sharing the same origin (as the myworktree
// portal does — iframes differ only by /__opencode/<id> path prefix) and
// asserts the instance-scoped server store redirects the shared
// 'opencode.global.dat:server' key to a per-instance key, so instance B
// loading after instance A neither clobbers A's preseed nor adopts A's
// project (the cross-instance localStorage clash the single-server preseed
// would otherwise introduce).
func TestBuildInjectScriptSingleServer(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	scriptA := buildInjectScript("/__opencode/A", "d3RB", "/wtA")
	scriptB := buildInjectScript("/__opencode/B", "d3RC", "/wtB")
	probe := `
const assert = require("node:assert");
const storage = new Map();
const origin = "http://opencode.test";
global.localStorage = {
  getItem: (k) => (storage.has(k) ? storage.get(k) : null),
  setItem: (k, v) => storage.set(k, String(v)),
  removeItem: (k) => storage.delete(k),
};
global.history = { replaceState() {} };
global.location = { origin, hostname: "opencode.test", pathname: "/__opencode/A" };
global.document = {
  readyState: "complete",
  addEventListener() {},
  querySelector: () => null,
  querySelectorAll: () => [],
  createElement: () => ({ appendChild() {}, set textContent(_) {} }),
  head: { appendChild() {} },
};
global.window = global;
global.XMLHttpRequest = { prototype: { open() {} } };
global.Worker = function () {};
global.EventSource = function () {};
global.MutationObserver = function () { this.observe = function () {} };

function mergeServers(stored) {
  // Mirror opencode's resolveServerList (context/server.tsx): props carries
  // the canonical server from entry.tsx (url = location.origin), stored is
  // what the injected script persisted. They must merge into ONE server.
  const canonical = { type: "http", http: { url: origin } };
  const deduped = new Map([[canonical.http.url, canonical]]);
  for (const value of stored) {
    const conn = value.type === "http" ? value : { type: "http", http: value };
    const key = conn.http.url;
    const existing = deduped.get(key);
    if (existing) deduped.set(key, { ...existing, ...conn, http: { ...existing.http, ...conn.http } });
    else deduped.set(key, conn);
  }
  return [...deduped.values()];
}

// --- Instance A loads first ---
const __scriptA = __SCRIPT_A__;
eval(__scriptA);
assert.strictEqual(storage.get("opencode.settings.dat:defaultServerUrl"), origin);
assert.strictEqual(storage.has("opencode.global.dat:server"), false,
  "the shared key must never be written (instance-scoped redirect)");
const keyA = "opencode.global.dat:server/__opencode/A";
const sdA = JSON.parse(storage.get(keyA));
assert.strictEqual(sdA.list.length, 1, "server list must be a single entry");
assert.strictEqual(sdA.list[0].http.url, origin, "server url must be the bare origin");
assert.strictEqual(sdA.list[0].displayName, "wtA");
assert.deepStrictEqual(sdA.projects["local"], [{ worktree: "/wtA", expanded: true }]);
const serversA = mergeServers(sdA.list);
assert.strictEqual(serversA.length, 1, "canonical + stored must merge into a single server");
assert.strictEqual(serversA[0].displayName, "wtA", "displayName survives the merge");
const storedA = storage.get(keyA);

// --- Instance B loads afterwards (same origin, different instance id) ---
global.location = { origin, hostname: "opencode.test", pathname: "/__opencode/B" };
const __scriptB = __SCRIPT_B__;
eval(__scriptB);
const keyB = "opencode.global.dat:server/__opencode/B";
const sdB = JSON.parse(storage.get(keyB));
assert.deepStrictEqual(sdB.projects["local"], [{ worktree: "/wtB", expanded: true }],
  "B must preseed its own worktree");
assert.strictEqual(sdB.list[0].displayName, "wtB");
assert.strictEqual(storage.get(keyA), storedA,
  "A's store must not be clobbered by B loading later");
const serversB = mergeServers(sdB.list);
assert.strictEqual(serversB.length, 1, "B also presents a single server");
assert.strictEqual(serversB[0].displayName, "wtB");
console.log("SINGLE_SERVER_SIM_OK");
process.exit(0);
`
	cmd := exec.Command(node, "-")
	probe = strings.Replace(probe, "__SCRIPT_A__", scriptA, 1)
	probe = strings.Replace(probe, "__SCRIPT_B__", scriptB, 1)
	cmd.Stdin = strings.NewReader(probe)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("simulation failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "SINGLE_SERVER_SIM_OK") {
		t.Fatalf("simulation did not complete: %s", out)
	}
}

// TestInjectStoreNormalizationCurrentWorktreeOnly executes the REAL script
// produced by buildInjectScript under Node against seeded persisted stores
// (no jsdom, no new dependencies) and asserts what the instance-scoped
// opencode store actually contains afterwards — issue159 T04 step B / plan
// README §D1:
//
//   - the legacy `projects.local` migration input is normalized to the
//     CURRENT worktree on every load, not only when it is missing or empty
//     (before the fix a store that already listed foreign directories kept
//     them, so the v2 home page kept offering foreign projects);
//   - the server `list` converges to a single current-origin entry even when
//     the first entry is already correct but extra servers follow it; the
//     retained entry keeps its credentials;
//   - when the v2 fields exist, `usedProjectIDs.local` is cleared and
//     `lastProjectID.local` deleted, so upstream's own legacy migration maps
//     the single current directory to the current project ID (the proxy never
//     invents a project ID);
//   - only that instance key's `local` presentation metadata changes: foreign
//     scopes, `hidden`, `hostnames`, unrelated localStorage keys and the raw
//     shared `opencode.global.dat:server` key are untouched, and the v1
//     `defaultServerUrl` write stays;
//   - two instances sharing the origin normalize their own keys without
//     clobbering each other;
//   - a corrupt store does NOT silently count as success: the script leaves a
//     store-normalization status marker (window.__mwOcStoreNorm) that batch 2
//     feeds into L3, and it does not overwrite the unreadable value.
func TestInjectStoreNormalizationCurrentWorktreeOnly(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	const origin = "http://opencode.test"
	const keyA = "opencode.global.dat:server/__opencode/A"
	const keyB = "opencode.global.dat:server/__opencode/B"
	const sharedKey = "opencode.global.dat:server"
	const defKey = "opencode.settings.dat:defaultServerUrl"
	scriptA := buildInjectScript("/__opencode/A", "d3RB", "/wtA")
	scriptB := buildInjectScript("/__opencode/B", "d3RC", "/wtB")

	probe := `
const assert = require("node:assert");
const origin = "http://opencode.test";
const storage = new Map();
const SEED = __SEED__;
const seedRaw = new Map();
for (const k of Object.keys(SEED)) {
  const v = SEED[k];
  const raw = typeof v === "string" ? v : JSON.stringify(v);
  seedRaw.set(k, raw);
  storage.set(k, raw);
}
global.localStorage = {
  getItem: function (k) { return storage.has(k) ? storage.get(k) : null; },
  setItem: function (k, v) {
    if (__OPTS__.setItemThrows) throw new Error("QuotaExceededError (fixture)");
    storage.set(k, String(v));
  },
  removeItem: function (k) { storage.delete(k); },
};
global.history = { replaceState: function () {} };
global.location = { origin: origin, hostname: "opencode.test", pathname: "/__opencode/A" };
global.document = {
  readyState: "complete",
  addEventListener: function () {},
  createElement: function () { return { textContent: "", appendChild: function () {} }; },
  head: { appendChild: function () {} },
  documentElement: { nodeType: 1 },
  querySelector: function () { return null; },
  querySelectorAll: function () { return []; },
};
global.window = global;
global.fetch = async function () { return { ok: true, status: 200 }; };
global.EventSource = function () {};
global.XMLHttpRequest = function () {};
global.XMLHttpRequest.prototype.open = function () {};
global.Worker = function () {};
global.WebSocket = function () {};
global.MutationObserver = function () { this.observe = function () {}; };
Object.defineProperty(global, "navigator", { value: { sendBeacon: function () { return true; } }, configurable: true, writable: true });
global.parent = { postMessage: function () {} };

// One eval per instance load, each with its own proxy prefix (location) — a
// faithful reproduction of two iframes on the same origin loading in order.
for (const round of __ROUNDS__) {
  global.location = { origin: origin, hostname: "opencode.test", pathname: round.prefix };
  delete global.__mwOcStoreNorm;
  eval(round.script);
}

const EXPECT = __EXPECT__;
for (const k of Object.keys(EXPECT.store)) {
  const exp = EXPECT.store[k];
  const raw = storage.get(k);
  if (exp === "@UNTOUCHED") {
    assert.strictEqual(raw, seedRaw.has(k) ? seedRaw.get(k) : undefined,
      "key must survive untouched: " + k);
    continue;
  }
  assert.notStrictEqual(raw, undefined, "key must exist after normalization: " + k);
  if (typeof exp === "string") {
    assert.strictEqual(raw, exp, "raw store value for " + k);
    continue;
  }
  let got;
  try { got = JSON.parse(raw); } catch (e) { assert.fail("store value is not valid JSON for " + k + ": " + raw); }
  assert.deepStrictEqual(got, exp, "store content for " + k);
}
if (EXPECT.markerOk !== null) {
  const mk = global.__mwOcStoreNorm;
  assert.ok(mk && typeof mk === "object", "store-normalization status marker must be set on window");
  assert.strictEqual(mk.ok, EXPECT.markerOk, "store normalization marker.ok (error=" + (mk && mk.error) + ")");
  if (EXPECT.markerErrNonEmpty) {
    assert.strictEqual(typeof mk.error, "string", "marker.error must be a string");
    assert.ok(mk.error.length > 0, "marker.error must explain the failure");
  }
}
console.log("STORE_NORM_SIM_OK");
process.exit(0);
`
	// The store shape is the real v2.2.7 ServerState schema (packages/app/src/
	// runtime/server/persistence.ts): list / hidden / lastProjectID /
	// usedProjectIDs / hostnames / projects.
	v2OriginEntry := `{"type":"http","http":{"url":"http://opencode.test"},"displayName":"wtA"}`
	tests := []struct {
		name   string
		rounds string
		seed   string
		expect string
		opts   string
	}{
		{
			name:   "empty_store_preseed_is_unchanged",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{}`,
			expect: `{"store":{"` + keyA + `":{"list":[` + v2OriginEntry + `],"projects":{"local":[{"worktree":"/wtA","expanded":true}]}},"` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":true,"markerErrNonEmpty":false}`,
		},
		{
			// The core defect: a legacy store that already lists foreign
			// directories used to be left alone because the preseed only
			// fired on missing/empty arrays.
			name:   "legacy_store_multiple_projects_collapses_to_current",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{"` + keyA + `":{"list":[` + v2OriginEntry + `],"projects":{"local":[{"worktree":"/wtA"},{"worktree":"/foreign/one"},{"worktree":"/foreign/two"}],"remote":[{"worktree":"/remote/x"}]}}}`,
			expect: `{"store":{"` + keyA + `":{"list":[` + v2OriginEntry + `],"projects":{"local":[{"worktree":"/wtA","expanded":true}],"remote":[{"worktree":"/remote/x"}]}},"` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":true,"markerErrNonEmpty":false}`,
		},
		{
			// v2 store with external project residue: foreign used IDs and a
			// foreign lastProjectID must go, foreign scopes stay.
			name:   "v2_store_external_project_residue_is_cleared",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{"` + keyA + `":{"list":[` + v2OriginEntry + `],"hidden":{"pid_foreign":true},"hostnames":{"local":"host-a"},"lastProjectID":{"local":"pid_foreign","remote":"pid_remote"},"usedProjectIDs":{"local":["pid_foreign","pid_stale"],"remote":["pid_remote"]},"projects":{"local":[{"worktree":"/foreign/one"}],"remote":[{"worktree":"/remote/x"}]}},"opencode.global.dat:model":{"user":[]}}`,
			expect: `{"store":{"` + keyA + `":{"list":[` + v2OriginEntry + `],"hidden":{"pid_foreign":true},"hostnames":{"local":"host-a"},"lastProjectID":{"remote":"pid_remote"},"usedProjectIDs":{"local":[],"remote":["pid_remote"]},"projects":{"local":[{"worktree":"/wtA","expanded":true}],"remote":[{"worktree":"/remote/x"}]}},"opencode.global.dat:model":{"user":[]},"` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":true,"markerErrNonEmpty":false}`,
		},
		{
			// First entry already correct but extra servers listed behind it:
			// must still converge to one entry, credentials preserved.
			name:   "multi_server_list_converges_and_keeps_credentials",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{"` + keyA + `":{"list":[{"type":"http","http":{"url":"http://opencode.test","password":"stored-pw"},"displayName":"kept-name"},{"type":"http","http":{"url":"http://other.test"}},{"type":"http","http":{"url":"http://third.test"}}],"projects":{"local":[{"worktree":"/wtA","expanded":true}]}}}`,
			expect: `{"store":{"` + keyA + `":{"list":[{"type":"http","http":{"url":"http://opencode.test","password":"stored-pw"},"displayName":"kept-name"}],"projects":{"local":[{"worktree":"/wtA","expanded":true}]}},"` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":true,"markerErrNonEmpty":false}`,
		},
		{
			// Two instances on one origin, both polluted: each normalizes its
			// own instance key only.
			name:   "two_instances_do_not_clobber_each_other",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__},{"prefix":"/__opencode/B","script":__SCRIPT_B__}]`,
			seed:   `{"` + keyA + `":{"list":[` + v2OriginEntry + `],"usedProjectIDs":{"local":["pid_foreign_a"]},"lastProjectID":{"local":"pid_foreign_a"},"projects":{"local":[{"worktree":"/foreign/a"}]}},"` + keyB + `":{"list":[{"type":"http","http":{"url":"http://opencode.test"},"displayName":"wtB"},{"type":"http","http":{"url":"http://other.test"}}],"usedProjectIDs":{"local":["pid_foreign_b"]},"lastProjectID":{"local":"pid_foreign_b"},"projects":{"local":[{"worktree":"/foreign/b"}]}}}`,
			expect: `{"store":{"` + keyA + `":{"list":[` + v2OriginEntry + `],"usedProjectIDs":{"local":[]},"lastProjectID":{},"projects":{"local":[{"worktree":"/wtA","expanded":true}]}},"` + keyB + `":{"list":[{"type":"http","http":{"url":"http://opencode.test"},"displayName":"wtB"}],"usedProjectIDs":{"local":[]},"lastProjectID":{},"projects":{"local":[{"worktree":"/wtB","expanded":true}]}},"` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":true,"markerErrNonEmpty":false}`,
		},
		{
			// The current-origin entry is not first: it must be promoted, not
			// discarded, so its credentials survive the convergence.
			name:   "current_origin_entry_not_first_is_promoted",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{"` + keyA + `":{"list":[{"type":"http","http":{"url":"http://other.test"},"displayName":"stale"},{"type":"http","http":{"url":"http://opencode.test","password":"stored-pw"}}],"projects":{"local":[{"worktree":"/foreign/one"}]}}}`,
			expect: `{"store":{"` + keyA + `":{"list":[{"type":"http","http":{"url":"http://opencode.test","password":"stored-pw"}}],"projects":{"local":[{"worktree":"/wtA","expanded":true}]}},"` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":true,"markerErrNonEmpty":false}`,
		},
		{
			// Negative fixture: unreadable JSON must surface as a failed
			// marker instead of being swallowed and reported as success, and
			// the unreadable value must not be overwritten.
			name:   "corrupt_store_json_sets_failure_marker",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{"` + keyA + `":"{not json"}`,
			expect: `{"store":{"` + keyA + `":"@UNTOUCHED","` + defKey + `":"http://opencode.test","` + sharedKey + `":"@UNTOUCHED"},"markerOk":false,"markerErrNonEmpty":true}`,
		},
		{
			// Second negative fixture: a failing persist (quota / storage
			// disabled) must also land in the marker, not in silence — the
			// normalization is reported as failed and the old value stands.
			name:   "store_write_failure_sets_failure_marker",
			rounds: `[{"prefix":"/__opencode/A","script":__SCRIPT_A__}]`,
			seed:   `{"` + keyA + `":{"list":[{"type":"http","http":{"url":"http://other.test"}}],"projects":{"local":[{"worktree":"/foreign/one"}]}}}`,
			expect: `{"store":{"` + keyA + `":"@UNTOUCHED","` + sharedKey + `":"@UNTOUCHED"},"markerOk":false,"markerErrNonEmpty":true}`,
			opts:   `{"setItemThrows":true}`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(probe, "__SEED__", tt.seed, 1)
			src = strings.Replace(src, "__EXPECT__", tt.expect, 1)
			opts := tt.opts
			if opts == "" {
				opts = `{"setItemThrows":false}`
			}
			src = strings.Replace(src, "__OPTS__", opts, 1)
			src = strings.Replace(src, "__ROUNDS__", strings.Replace(strings.Replace(tt.rounds, "__SCRIPT_A__", strconv.Quote(scriptA), 1), "__SCRIPT_B__", strconv.Quote(scriptB), 1), 1)
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(src)
			cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
			out, err := cmd.CombinedOutput()
			t.Logf("node store simulation:\n%s", out)
			if err != nil {
				t.Fatalf("store normalization simulation failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "STORE_NORM_SIM_OK") {
				t.Fatalf("store normalization simulation did not complete: %s", out)
			}
		})
	}
}

// TestBuildInjectScriptEscapes guards against script-tag breakout: the
// injected script is spliced into an HTML <script> element, so any value
// interpolated into it must not contain a raw '<' (a worktree path like
// /tmp/a<b could otherwise terminate the element early). Values are emitted
// as JS string literals with '<' escaped to \u003c.
func TestBuildInjectScriptEscapes(t *testing.T) {
	s := buildInjectScript("/__opencode/abc123", "d3Q", "/tmp/a<b>c</script>")
	// HTML script data ends only at `</script` (case-insensitive) or `<!--`;
	// bare '<' operators in JS (i<len) are inert in that context, but any
	// interpolated value must not be able to form the terminator.
	if strings.Contains(strings.ToLower(s), "</script") || strings.Contains(s, "<!--") {
		t.Fatalf("injected script can terminate its <script> element early:\n%s", s)
	}
	for _, want := range []string{`/tmp/a\u003cb>c\u003c/script>`, `\u003c`, `dn="script>"`} {
		if !strings.Contains(s, want) {
			t.Fatalf("injected script missing escaped literal %q", want)
		}
	}
}

// TestInjectURLRewriteBehavior executes the injected script in a node VM and
// drives every network channel the SDK can use, asserting the r() rewrite
// actually prefixes same-origin/root-relative URLs with the instance prefix
// at runtime (not just textual presence): fetch (string + URL object), XHR,
// EventSource, navigator.sendBeacon and WebSocket. Remote URLs must pass
// through untouched.
func TestInjectURLRewriteBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	script := buildInjectScript("/__opencode/A", "d3RB", "/wtA")
	probe := `
const assert = require("node:assert");
const origin = "http://opencode.test";
const calls = [];
global.localStorage = { getItem: () => null, setItem() {}, removeItem() {} };
global.history = { replaceState() {} };
global.location = { origin, hostname: "opencode.test", pathname: "/__opencode/A" };
global.document = {
  readyState: "complete",
  addEventListener() {},
  querySelector: () => null,
  querySelectorAll: () => [],
  createElement: () => ({ appendChild() {}, set textContent(_) {} }),
  head: { appendChild() {} },
};
global.window = global;
global.fetch = async (u) => {
  calls.push("fetch:" + (u && u.url ? u.url : String(u)));
  if (u instanceof Request) {
    calls.push("fetch-duplex:" + u.duplex + ":" + u.method);
    // Read the rewritten body back: it must still be a readable
    // ReadableStream carrying the original payload (duplex:'half'
    // alone is not enough — a rebuild that drops/clones the stream
    // would pass the duplex check but lose the message). The guard is
    // written so a MISSING body still lands in the call log instead of
    // silently skipping the read.
    const reader = u.body && u.body.getReader ? u.body.getReader() : null;
    if (reader) {
      const chunks = [];
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        chunks.push(new TextDecoder().decode(value));
      }
      calls.push("fetch-body:" + chunks.join(""));
    } else {
      calls.push("fetch-body:MISSING");
    }
  }
  return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({}), text: () => Promise.resolve("") });
};
global.EventSource = function (u) { calls.push("es:" + u); };
global.XMLHttpRequest = function () {};
global.XMLHttpRequest.prototype.open = function (m, u) { calls.push("xhr:" + u); };
global.Worker = function () {};
global.MutationObserver = function () { this.observe = function () {} };
Object.defineProperty(global, "navigator", {
  value: { sendBeacon: (u) => { calls.push("beacon:" + u); return true; } },
  configurable: true,
  writable: true,
});
global.WebSocket = function (u) { calls.push("ws:" + u); };
const __script = __SCRIPT__;
eval(__script);

const P = "/__opencode/A";
const encoder = new TextEncoder();
function streamBody() {
  return new ReadableStream({ start(c) { c.enqueue(encoder.encode("hello")); c.close(); } });
}
// Rewrite-at-construction: the SDK builds every request via
// new Request(url, init); after the inject script runs, that
// constructor must prefix bare-origin URLs itself (so fetch() gets an
// already-prefixed Request and ri() returns it unchanged).
const built = new Request(origin + "/session/2/message", { method: "POST", body: JSON.stringify({ content: "hi" }), headers: { "content-type": "application/json" } });
assert.strictEqual(built.url, origin + P + "/session/2/message", "Request constructor must prefix bare-origin URLs");
assert.strictEqual(built.method, "POST");
// Request copy construction (new Request(existing)) must also keep the
// prefix: the SDK's rewrite() uses new Request(url, request), and a pure
// copy (init omitted) exercises the u.url branch of the wrapper.
const copied = new Request(built);
assert.strictEqual(copied.url, origin + P + "/session/2/message", "copied Request must keep the prefix");
assert.strictEqual(copied.method, "POST");
// Copy with an override init must apply the override on the prefixed URL.
const copied2 = new Request(built, { method: "GET" });
assert.strictEqual(copied2.url, origin + P + "/session/2/message", "copied Request with override init must keep the prefix");
assert.strictEqual(copied2.method, "GET");

Promise.resolve()
  .then(async () => {
    // Copy construction must keep the body (u.url branch passes the source
    // Request as init when no init is given). Use a dedicated source here:
    // undici does not tee the body on Request copy (browsers do), so
    // reading the copy would lock the shared stream and break fetch(built)
    // below.
    const bodySrc = new Request(origin + "/session/9/message", { method: "POST", body: JSON.stringify({ content: "hi" }) });
    const bodyCopy = new Request(bodySrc);
    const cbody = await bodyCopy.text();
    assert.strictEqual(cbody, JSON.stringify({ content: "hi" }), "copied Request must keep the body");
  })
  .then(() => fetch(origin + "/session"))
  .then(() => fetch(new URL("/config", origin)))
  .then(() => fetch("https://example.com/remote"))
  .then(() => fetch(built))
  .then(() => fetch(new Request(origin + "/session/1/message", { method: "POST", body: streamBody(), duplex: "half" })))
  .then(() => { new XMLHttpRequest().open("GET", "/api/event"); })
  .then(() => { new EventSource("/api/health"); })
  .then(() => { navigator.sendBeacon("/telemetry", "{}"); })
  .then(() => { new WebSocket("ws://opencode.test/event"); })
  .then(() => {
    assert.deepStrictEqual(calls, [
      "fetch:" + origin + P + "/session",
      "fetch:" + origin + P + "/config",
      "fetch:https://example.com/remote",
      "fetch:" + origin + P + "/session/2/message",
      "fetch-duplex:half:POST",
      "fetch-body:" + JSON.stringify({ content: "hi" }),
      "fetch:" + origin + P + "/session/1/message",
      // Streaming upload (chat message) must keep duplex:'half', the
      // method, AND the body stream itself after the rewrite — otherwise
      // Chromium rejects the Request with "ReadableStream uploading is not
      // supported" or the message payload silently vanishes.
      "fetch-duplex:half:POST",
      "fetch-body:hello",
      "xhr:" + origin + P + "/api/event",
      "es:" + origin + P + "/api/health",
      "beacon:" + origin + P + "/telemetry",
      "ws:ws://opencode.test" + P + "/event",
    ]);
    console.log("REWRITE_BEHAVIOR_OK");
    process.exit(0);
  })
  .catch((e) => { console.error(e); process.exit(1); });
`
	cmd := exec.Command(node, "-")
	probe = strings.Replace(probe, "__SCRIPT__", script, 1)
	cmd.Stdin = strings.NewReader(probe)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rewrite simulation failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "REWRITE_BEHAVIOR_OK") {
		t.Fatalf("rewrite simulation did not complete: %s", out)
	}
}

// TestInjectHideReportRequiresVerifiableProjectAnchors executes the REAL
// script produced by buildInjectScript under Node with a minimal DOM fixture
// (no new dependencies) and asserts what mw-oc/hidden-report actually posts
// back for every row of the issue159 T03 behavior matrix:
//
//   - generic page anchor present but ZERO [data-project] entries: must NOT
//     report ok — an empty target set proves nothing was verified. Before the
//     T03 fix the real script reported ok here (the false green); after the
//     fix it reports structure-changed with a detail naming the missing
//     [data-project] project anchors;
//   - foreign project entry still enabled at check time (disable() ran but an
//     upstream re-render reverted the aria-disabled mark): disable-failed
//     with foreignEnabled counted;
//   - current project wrongly disabled (aria-disabled preset true):
//     disable-failed with currentDisabled;
//   - valid v1 DOM with the rules in effect: ok.
//
// The injected L2 poll fires its first callback ~500ms after evaluation, so
// every case waits (bounded) for the captured hidden-report to arrive and
// then settles before asserting — it must NOT exit immediately like the
// existing rewrite-probe tail does, or it would never see the report.
func TestInjectHideReportRequiresVerifiableProjectAnchors(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	script := buildInjectScript("/__opencode/A", "d3RB", "/wtA") // wt baked into the script = "d3RB"
	probe := `
const assert = require("node:assert");
const origin = "http://opencode.test";
const WT = "d3RB"; // worktreeB64 baked into the injected script above
const reports = [];
const storage = new Map();
const selCache = new Map();
// Minimal attribute-selector matcher covering exactly the selectors the
// injected script uses: [attr] and [attr="value"], with optional tag prefix
// (button[aria-label="Open project"]). No jsdom, no new dependencies.
function matchOne(el, sel) {
  let s = selCache.get(sel);
  if (!s) {
    const m = /^(?:([a-zA-Z][a-zA-Z0-9]*))?\[([a-zA-Z-]+)(?:="([^"]*)")?\]$/.exec(sel);
    if (!m) throw new Error("fixture selector not supported: " + sel);
    s = { tag: m[1] || null, attr: m[2], value: m[3] };
    selCache.set(sel, s);
  }
  if (s.tag && el.tag !== s.tag) return false;
  const v = el.getAttribute(s.attr);
  return s.value === undefined ? v !== null : v === s.value;
}
const allElements = [];
function makeEl(tag, attrs, opts) {
  opts = opts || {};
  const attrsMap = Object.assign({}, attrs);
  return {
    nodeType: 1,
    tag: tag,
    style: { props: new Map(), setProperty: function (k, v, pri) { this.props.set(k, [v, pri]); } },
    getAttribute: function (k) { return Object.prototype.hasOwnProperty.call(attrsMap, k) ? attrsMap[k] : null; },
    // refuseAttr simulates upstream re-renders reverting our disable marks:
    // the inject script does call disable() on the entry, but the
    // aria-disabled verification anchor never sticks at check time.
    setAttribute: function (k, v) { if (opts.refuseAttr === k) return; attrsMap[k] = String(v); },
    querySelectorAll: function (sel) { return allElements.filter(function (e) { return matchOne(e, sel); }); },
  };
}
global.localStorage = {
  getItem: function (k) { return storage.has(k) ? storage.get(k) : null; },
  setItem: function (k, v) { storage.set(k, String(v)); },
  removeItem: function (k) { storage.delete(k); },
};
global.history = { replaceState: function () {} };
global.location = { origin: origin, hostname: "opencode.test", pathname: "/__opencode/A" };
global.document = {
  readyState: "complete",
  addEventListener: function () {},
  createElement: function () { return { textContent: "", appendChild: function () {} }; },
  head: { appendChild: function () {} },
  documentElement: { nodeType: 1 },
  querySelector: function (sel) { for (const el of allElements) { if (matchOne(el, sel)) return el; } return null; },
  querySelectorAll: function (sel) { return allElements.filter(function (e) { return matchOne(e, sel); }); },
};
global.window = global;
global.fetch = async function () { return { ok: true, status: 200 }; };
global.EventSource = function () {};
global.XMLHttpRequest = function () {};
global.XMLHttpRequest.prototype.open = function () {};
global.Worker = function () {};
global.WebSocket = function () {};
global.MutationObserver = function () { this.observe = function () {}; };
Object.defineProperty(global, "navigator", { value: { sendBeacon: function () { return true; } }, configurable: true, writable: true });
// Capture the report the injected script posts to the parent frame.
global.parent = { postMessage: function (msg) { if (msg && msg.type === "mw-oc/hidden-report") reports.push(msg); } };

const EXPECT = __EXPECT__;
for (const spec of __FIXTURE__) { allElements.push(makeEl(spec[0], spec[1], spec[2])); }
// Execute the real injected script (not a copy): it evaluates synchronously
// (readyState complete), schedules the 500ms L2 poll, then runL3 reports.
__SCRIPT__;
(async function () {
  // Wait for the L2 first callback (~500ms) plus a settle window: a second
  // report would indicate the checker re-verifies and flips its verdict.
  const t0 = Date.now();
  while (reports.length === 0 && Date.now() - t0 < 4000) { await new Promise(function (r) { setTimeout(r, 50); }); }
  await new Promise(function (r) { setTimeout(r, 800); });
  console.log("REPORTS_JSON=" + JSON.stringify(reports));
  assert.ok(reports.length >= 1, "script must emit a mw-oc/hidden-report within the L2 window");
  assert.strictEqual(reports.length, 1, "exactly one hidden-report per verification round");
  assert.strictEqual(reports[0].status, EXPECT.status, "hidden-report status");
  const detail = typeof reports[0].detail === "string" ? reports[0].detail : "";
  for (const frag of EXPECT.detailContains) {
    assert.ok(detail.includes(frag), "detail must contain " + frag + ", got: " + detail);
  }
  if (EXPECT.checks === "valid") {
    for (const el of allElements.filter(function (e) { return matchOne(e, "[data-project]"); })) {
      const d = el.getAttribute("data-project");
      if (d !== WT) { assert.strictEqual(el.getAttribute("aria-disabled"), "true", "foreign entry must end up aria-disabled"); }
      else { assert.notStrictEqual(el.getAttribute("aria-disabled"), "true", "current entry must stay interactive"); }
    }
    const btn = allElements.find(function (e) { return matchOne(e, 'button[aria-label="Open project"]'); });
    assert.ok(btn && btn.style.props.get("pointer-events") && btn.style.props.get("pointer-events")[0] === "none", "Open project button must be disabled");
  }
  if (EXPECT.checks === "foreign") {
    let el = null;
    for (const e of allElements) { if (matchOne(e, "[data-project]") && e.getAttribute("data-project") !== WT) { el = e; } }
    assert.ok(el, "fixture must provide a foreign data-project entry");
    assert.ok(el.style.props.has("pointer-events"), "disable() must have been attempted on the foreign entry");
    assert.notStrictEqual(el.getAttribute("aria-disabled"), "true", "fixture: aria-disabled mark did not stick");
  }
  if (EXPECT.checks === "current") {
    const el = allElements.find(function (e) { return matchOne(e, "[data-project]") && e.getAttribute("data-project") === WT; });
    assert.ok(el && el.getAttribute("aria-disabled") === "true", "current entry is disabled in this fixture");
  }
  console.log("HIDE_REPORT_SIM_OK");
})().catch(function (e) { console.error(e && e.message ? e.message : e); process.exit(1); });
`
	tests := []struct {
		name    string
		fixture string
		expect  string
	}{
		{
			// The false-green row: home-session-search present, zero
			// [data-project] entries. Pre-fix this reported ok (FAIL below).
			name:    "zero_project_anchors_must_not_be_ok",
			fixture: `[["div",{"data-component":"home-session-search"}]]`,
			expect:  `{"status":"structure-changed","detailContains":["[data-project]"],"checks":""}`,
		},
		{
			name:    "foreign_project_not_disabled_reports_disable_failed",
			fixture: `[["div",{"data-component":"home-session-search"}],["div",{"data-project":"d3RB"}],["div",{"data-project":"Zm9yZWlnbg"},{"refuseAttr":"aria-disabled"}]]`,
			expect:  `{"status":"disable-failed","detailContains":["\"foreignEnabled\":1"],"checks":"foreign"}`,
		},
		{
			name:    "current_project_wrongly_disabled_reports_disable_failed",
			fixture: `[["div",{"data-component":"home-session-search"}],["div",{"data-project":"d3RB","aria-disabled":"true"}],["div",{"data-project":"Zm9yZWlnbg"}]]`,
			expect:  `{"status":"disable-failed","detailContains":["\"currentDisabled\":true"],"checks":"current"}`,
		},
		{
			name:    "valid_v1_dom_reports_ok",
			fixture: `[["div",{"data-component":"home-session-search"}],["div",{"data-project":"d3RB"}],["div",{"data-project":"Zm9yZWlnbg"}],["button",{"aria-label":"Open project"}]]`,
			expect:  `{"status":"ok","detailContains":[],"checks":"valid"}`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(probe, "__EXPECT__", tt.expect, 1)
			src = strings.Replace(src, "__FIXTURE__", tt.fixture, 1)
			src = strings.Replace(src, "__SCRIPT__", script, 1)
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(src)
			cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
			out, err := cmd.CombinedOutput()
			t.Logf("node report capture:\n%s", out)
			if err != nil {
				t.Fatalf("hidden-report simulation failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "HIDE_REPORT_SIM_OK") {
				t.Fatalf("hidden-report simulation did not complete: %s", out)
			}
		})
	}
}

// mockV2Dom builds a minimal, subtree-aware DOM for the injected-script
// fixtures: elements hold children, querySelectorAll is scoped to the node's
// own subtree (so a dropdown portal is only found through the node it lives
// under), and document-level queries search every live node. MutationObserver
// is NOT a no-op here: registering a node fires the recorded observer
// callbacks synchronously, which is the behaviour T04 step C relies on for
// dynamically rendered add-project entries. No jsdom, no new dependencies.
func mockV2DomProbe(t *testing.T) string {
	t.Helper()
	return `
const assert = require("node:assert");
const origin = "http://opencode.test";
const WT = "d3RB"; // worktreeB64 baked into the injected script below
const reports = [];
const storage = new Map();
const OPTS = __OPTS__;
for (const k of Object.keys(__SEED__)) {
  const v = __SEED__[k];
  storage.set(k, typeof v === "string" ? v : JSON.stringify(v));
}
global.localStorage = {
  getItem: function (k) { return storage.has(k) ? storage.get(k) : null; },
  setItem: function (k, v) { if (OPTS.setItemThrows) throw new Error("QuotaExceededError (fixture)"); storage.set(k, String(v)); },
  removeItem: function (k) { storage.delete(k); },
};
global.history = { replaceState: function () {} };
global.location = { origin: origin, hostname: "opencode.test", pathname: "/__opencode/A" };
const selCache = new Map();
function parseSel(sel) {
  let s = selCache.get(sel);
  if (!s) {
    const m = /^(?:([a-zA-Z][a-zA-Z0-9]*))?\[([a-zA-Z-]+)(?:="([^"]*)")?\]$/.exec(sel);
    if (!m) throw new Error("fixture selector not supported: " + sel);
    s = { tag: m[1] || null, attr: m[2], value: m[3] };
    selCache.set(sel, s);
  }
  return s;
}
function matchOne(el, sel) {
  const s = parseSel(sel);
  if (s.tag && el.tag !== s.tag) return false;
  const v = el.getAttribute(s.attr);
  return s.value === undefined ? v !== null : v === s.value;
}
const live = [];
function descendants(el) {
  let out = [];
  for (const c of el.children) { out.push(c); out = out.concat(descendants(c)); }
  return out;
}
function makeEl(spec) {
  const attrsMap = Object.assign({}, spec.attrs);
  const el = {
    nodeType: 1,
    tag: spec.tag,
    tagName: spec.tag.toUpperCase(),
    children: [],
    // parentElement is a REAL upward chain (set when the child is attached
    // below): currentRowCollateral() walks ancestors from the project row,
    // and without this chain its loop body never ran in this mock, so the
    // anti-false-green collateral rule had zero coverage (reviewer mutations
    // E/F both stayed green).
    parentElement: null,
    // getPropertyValue is the DOM API disable() writes through, so verify()
    // can observe pointer-events on a node exactly like a browser does.
    style: { props: new Map(), setProperty: function (k, v, pri) { this.props.set(k, [v, pri]); }, getPropertyValue: function (k) { const e = this.props.get(k); return e ? e[0] : ""; } },
    getAttribute: function (k) { return Object.prototype.hasOwnProperty.call(attrsMap, k) ? attrsMap[k] : null; },
    setAttribute: function (k, v) { if (spec.refuseAttr === k) return; attrsMap[k] = String(v); },
    querySelectorAll: function (sel) { return descendants(this).filter(function (e) { return matchOne(e, sel); }); },
    querySelector: function (sel) { const f = descendants(this).filter(function (e) { return matchOne(e, sel); }); return f.length ? f[0] : null; },
  };
  for (const c of (spec.children || [])) { const ch = makeEl(c); ch.parentElement = el; el.children.push(ch); }
  return el;
}
global.document = {
  readyState: "complete",
  addEventListener: function () {},
  createElement: function () { return { textContent: "", appendChild: function () {} }; },
  head: { appendChild: function () {} },
  documentElement: { nodeType: 1 },
  querySelector: function (sel) { for (const el of live) { if (matchOne(el, sel)) return el; } return null; },
  querySelectorAll: function (sel) { return live.filter(function (e) { return matchOne(e, sel); }); },
};
global.window = global;
global.fetch = async function () { return { ok: true, status: 200 }; };
global.EventSource = function () {};
global.XMLHttpRequest = function () {};
global.XMLHttpRequest.prototype.open = function () {};
global.Worker = function () {};
global.WebSocket = function () {};
const observerCallbacks = [];
let observedRoot = null;
global.MutationObserver = function (cb) {
  if (typeof cb !== "function") throw new Error("MutationObserver callback missing");
  this._cb = cb;
  this.observe = function (root) { observedRoot = root; };
  observerCallbacks.push(this);
};
function addLive(el) { live.push(el); for (const d of descendants(el)) live.push(d); }
// addNode = a portal/row appearing after load: register it, then deliver the
// childList mutation to every registered observer (sync; the injected handler
// is synchronous too, so the ordering matches the browser's microtask flush).
function addNode(el) {
  addLive(el);
  for (const o of observerCallbacks) o._cb([{ type: "childList", target: global.document.documentElement, addedNodes: [el], removedNodes: [] }], o);
}
Object.defineProperty(global, "navigator", { value: { sendBeacon: function () { return true; } }, configurable: true, writable: true });
global.parent = { postMessage: function (msg) { if (msg && msg.type === "mw-oc/hidden-report") reports.push({ status: msg.status, detail: typeof msg.detail === "string" ? msg.detail : JSON.stringify(msg.detail || {}), at: Date.now() }); } };
const T0 = Date.now();
for (const spec of __FIXTURE__) addLive(makeEl(spec));
__SCRIPT__;
for (const d of __DYNAMIC__) setTimeout(function () { addNode(makeEl(d.node)); }, d.atMs);
const EXPECT = __EXPECT__;
(async function () {
  while (reports.length === 0 && Date.now() - T0 < EXPECT.firstReportMaxMs) { await new Promise(function (r) { setTimeout(r, 50); }); }
  await new Promise(function (r) { setTimeout(r, EXPECT.settleMs); });
  console.log("REPORTS_JSON=" + JSON.stringify(reports.map(function (r) { return { status: r.status, detail: r.detail, atMs: r.at - T0 }; })));
  assert.strictEqual(reports.length, 1, "exactly one hidden-report per verification round");
  const rep = reports[0];
  assert.strictEqual(rep.status, EXPECT.status, "hidden-report status (detail=" + rep.detail + ")");
  for (const frag of EXPECT.detailContains) { assert.ok(rep.detail.indexOf(frag) !== -1, "detail must contain " + frag + ", got: " + rep.detail); }
  const firstMs = rep.at - T0;
  if (EXPECT.firstReportMinMs) { assert.ok(firstMs >= EXPECT.firstReportMinMs, "verdict must wait for the bounded polling window, got " + firstMs + "ms"); }
  for (const sel of EXPECT.mustBeDisabled) {
    const els = live.filter(function (e) { return matchOne(e, sel); });
    assert.ok(els.length >= 1, "fixture must render " + sel);
    for (const el of els) {
      assert.strictEqual(el.getAttribute("aria-disabled"), "true", sel + " must end aria-disabled");
      const pe = el.style.props.get("pointer-events");
      assert.ok(pe && pe[0] === "none", sel + " must carry pointer-events:none");
    }
  }
  for (const sel of EXPECT.mustNotBeDisabled || []) {
    // Collateral-damage guard: the current project row and the containers that
    // host it (dropdown/portal/scroll) must stay reachable. aria-disabled or
    // an inline pointer-events:none on any of them means the guard greyed out
    // the working project entry instead of only the add entry.
    const els = live.filter(function (e) { return matchOne(e, sel); });
    assert.ok(els.length >= 1, "fixture must render " + sel);
    for (const el of els) {
      assert.notStrictEqual(el.getAttribute("aria-disabled"), "true", sel + " must stay interactive (aria-disabled)");
      const pe = el.style.props.get("pointer-events");
      assert.ok(!pe || pe[0] !== "none", sel + " must not carry pointer-events:none");
    }
  }
  if (EXPECT.mustHaveObserver) {
    assert.ok(observerCallbacks.length >= 1, "inject script must register a MutationObserver");
    assert.ok(observedRoot, "MutationObserver.observe must be called with a root");
  }
  console.log("V2_DOM_SIM_OK");
  process.exit(0);
})().catch(function (e) { console.error(e && e.message ? e.message : e); process.exit(1); });
`
}

// TestInjectAssetRootRelativeUrls runs the REAL script produced by
// buildInjectScript under Node against a mock DOM (no jsdom, no new deps)
// reproducing the T06 real-device failure: opencode's vite preload-helper
// creates <link rel="stylesheet"> AT RUNTIME via
// setAttribute('href','/_assets/list-BHdRw_Na.css') + document.head.appendChild.
// The value is root-relative, so it BYPASSES the injected <base> — <base>
// only redirects RELATIVE resolution; a root-relative URL is already absolute
// against the origin. The browser therefore requests the asset on the
// myworktree parent origin, where the proxy has no /_assets/* route
// (T06 raw evidence, main-thread reviewed: parent origin → 404,
// /__opencode/<id>/_assets/… → 200, upstream direct → 200; user-visible
// toast "Unable to preload CSS for …/_assets/list-BHdRw_Na.css").
// fixProxyHTML only rewrites attributes in the served HTML, so it cannot see
// nodes created later; the existing observer only handled add entries for
// the disable guard.
//
// Asserted (through the REAL MutationObserver + the one-shot initial sweep):
//   - the exact vite-helper order (setAttribute BEFORE appendChild — that is
//     the only order the helper uses, so the childList observer sees href
//     already set) rewrites to /__opencode/A/_assets/list-BHdRw_Na.css;
//   - a subtree batch append (innerHTML-shaped container with link/script/
//     img/source/use children) rewrites every child;
//   - re-delivery of already-fixed nodes is idempotent (no double prefix);
//   - protocol-relative (//host/x), data:, blob: and non-asset attributes on
//     covered tags (img data-src) stay untouched;
//   - a node present in the initial document BEFORE the script runs is fixed
//     by the one-shot initial sweep (defence in depth for attribute
//     spellings fixProxyHTML's whitelist would miss).
//
// REGISTERED, DELIBERATE NON-GOAL: href/src mutated AFTER insertion is not
// caught — the observer options stay childList+subtree unchanged (per the
// fix3 brief the change is scoped to added nodes; attributes:true was
// rejected to keep the behavioural surface minimal). The two implemented
// hooks cover the real-world shape: vite sets the attribute before appending,
// and everything predating the script is covered by the initial sweep.
func TestInjectAssetRootRelativeUrls(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	script := buildInjectScript("/__opencode/A", "d3RB", "/wtA")
	probe := `
const assert = require("node:assert");
const origin = "http://opencode.test";
const P = "/__opencode/A";
const storage = new Map();
global.localStorage = {
  getItem: function (k) { return storage.has(k) ? storage.get(k) : null; },
  setItem: function (k, v) { storage.set(k, String(v)); },
  removeItem: function (k) { storage.delete(k); },
};
global.history = { replaceState: function () {} };
global.location = { origin: origin, hostname: "opencode.test", pathname: P };
// Selector support the sweep needs on top of the attribute selectors the
// other fixtures use: comma-separated LISTS and bare tag selectors
// ('link,script,img,source,use'), which is exactly what real browsers
// answer in querySelectorAll. Anything else throws (loud fixture bugs).
const selCache = new Map();
function parseSel(sel) {
  let s = selCache.get(sel);
  if (!s) {
    s = sel.split(",").map(function (part) {
      part = part.trim();
      const m = /^(?:([a-zA-Z][a-zA-Z0-9]*))?(?:\[([a-zA-Z-]+)(?:="([^"]*)")?\])?$/.exec(part);
      if (!m || (!m[1] && !m[2])) throw new Error("fixture selector not supported: " + part);
      return { tag: m[1] || null, attr: m[2] || null, value: m[3] };
    });
    selCache.set(sel, s);
  }
  return s;
}
function matchEl(el, sel) {
  return parseSel(sel).some(function (s) {
    if (s.tag && el.tag !== s.tag) return false;
    if (!s.attr) return true;
    const v = el.getAttribute(s.attr);
    return s.value === undefined ? v !== null : v === s.value;
  });
}
const live = [];
function descendants(el) {
  let out = [];
  for (const c of el.children) { out.push(c); out = out.concat(descendants(c)); }
  return out;
}
function makeEl(spec) {
  const attrsMap = Object.assign({}, spec.attrs);
  const el = {
    nodeType: 1,
    tag: spec.tag,
    tagName: spec.tag.toUpperCase(),
    children: [],
    parentElement: null,
    style: { props: new Map(), setProperty: function (k, v, pri) { this.props.set(k, [v, pri]); }, getPropertyValue: function (k) { const e = this.props.get(k); return e ? e[0] : ""; } },
    getAttribute: function (k) { return Object.prototype.hasOwnProperty.call(attrsMap, k) ? attrsMap[k] : null; },
    // setAttribute is how the injected fixAssetEl writes the rewritten URL
    // back; in a browser a link.href property assignment reflects onto the
    // attribute, so the vite helper's property assignment and this fixture's
    // setAttribute are equivalent.
    setAttribute: function (k, v) { attrsMap[k] = String(v); },
    querySelectorAll: function (sel) { return descendants(this).filter(function (e) { return matchEl(e, sel); }); },
    querySelector: function (sel) { const f = descendants(this).filter(function (e) { return matchEl(e, sel); }); return f.length ? f[0] : null; },
  };
  for (const c of (spec.children || [])) { const ch = makeEl(c); ch.parentElement = el; el.children.push(ch); }
  return el;
}
function registerLive(el) { live.push(el); for (const d of descendants(el)) live.push(d); }
const observerCallbacks = [];
global.MutationObserver = function (cb) {
  if (typeof cb !== "function") throw new Error("MutationObserver callback missing");
  this._cb = cb;
  this.observe = function () {};
  observerCallbacks.push(this);
};
const headEl = makeEl({ tag: "head", attrs: {} });
const htmlEl = { nodeType: 1, children: [] };
// attachNode = the vite preload-helper's appendChild: the childList mutation
// reaches the observer on the next microtask in a browser; the injected
// callback is synchronous, so delivering it synchronously right after the
// insertion matches the ordering. href is ALREADY SET at this point (the
// helper sets the attribute before appending — the registered 'late attribute
// mutation' limitation below is unreachable for this producer).
function attachNode(parent, el) {
  el.parentElement = parent;
  if (parent && parent.children) parent.children.push(el);
  registerLive(el);
  for (const o of observerCallbacks) o._cb([{ type: "childList", target: parent, addedNodes: [el], removedNodes: [] }], o);
}
global.document = {
  readyState: "complete",
  addEventListener: function () {},
  createElement: function (tag) { return makeEl({ tag: String(tag).toLowerCase(), attrs: {} }); },
  head: headEl,
  documentElement: htmlEl,
  appendChild: function (el) { attachNode(htmlEl, el); },
  querySelector: function (sel) { for (const el of live) { if (matchEl(el, sel)) return el; } return null; },
  querySelectorAll: function (sel) { return live.filter(function (e) { return matchEl(e, sel); }); },
};
headEl.appendChild = function (el) { attachNode(headEl, el); };
global.window = global;
global.fetch = async function () { return { ok: true, status: 200 }; };
global.EventSource = function () {};
global.XMLHttpRequest = function () {};
global.XMLHttpRequest.prototype.open = function () {};
global.Worker = function () {};
global.WebSocket = function () {};
Object.defineProperty(global, "navigator", { value: { sendBeacon: function () { return true; } }, configurable: true, writable: true });
global.parent = { postMessage: function () {} };

// Nodes that predate the injected script: only the one-shot initial sweep
// can reach them (fixProxyHTML would have rewritten the served-HTML
// attribute in a browser; this fixture deliberately starts unprefixed to
// prove the sweep itself works).
for (const spec of __INITIAL__) registerLive(makeEl(spec));
__SCRIPT__;
// Runtime batch — vite-helper-shaped: attributes set at creation (before
// append), then appendChild fires the real childList observer.
const dynEls = [];
for (const spec of __DYNAMIC__) {
  const el = makeEl(spec);
  dynEls.push(el);
  headEl.appendChild(el);
}
// Re-delivery of the SAME already-fixed nodes: the sweep must be idempotent
// and never double-prefix (this is what the startsWith(p) guard guards).
for (const o of observerCallbacks) o._cb([{ type: "childList", target: headEl, addedNodes: dynEls.slice(), removedNodes: [] }], o);
const EXPECT = __EXPECT__;
setTimeout(function () {
  for (const exp of EXPECT) {
    const els = live.filter(function (e) { return matchEl(e, exp.sel); });
    assert.ok(els.length >= 1, "fixture must render " + exp.sel);
    for (const el of els) {
      assert.strictEqual(el.getAttribute(exp.attr), exp.want, exp.sel + " " + exp.attr);
    }
  }
  console.log("ASSET_URL_SIM_OK");
  process.exit(0);
}, 250);
`
	tests := []struct {
		name    string
		initial string
		dynamic string
		expect  string
	}{
		{
			// T06's exact toast: vite preload-helper's runtime stylesheet link.
			name:    "vite_preload_helper_link_is_prefixed",
			initial: `[]`,
			dynamic: `[{"tag":"link","attrs":{"rel":"stylesheet","data-test":"vite","href":"/_assets/list-BHdRw_Na.css"}}]`,
			expect:  `[{"sel":"[data-test=\"vite\"]","attr":"href","want":"/__opencode/A/_assets/list-BHdRw_Na.css"}]`,
		},
		{
			// innerHTML-shaped batch: one container appended, the observer
			// must sweep its whole subtree, not just the added root.
			name:    "subtree_batch_all_asset_tags_prefixed",
			initial: `[]`,
			dynamic: `[{"tag":"div","attrs":{"data-test":"batch"},"children":[
  {"tag":"link","attrs":{"data-test":"l","rel":"stylesheet","href":"/_assets/a.css"}},
  {"tag":"script","attrs":{"data-test":"s","src":"/_assets/app.js"}},
  {"tag":"img","attrs":{"data-test":"i","src":"/logo.png"}},
  {"tag":"source","attrs":{"data-test":"so","src":"/media/v.mp4"}},
  {"tag":"svg","attrs":{},"children":[{"tag":"use","attrs":{"data-test":"u","href":"/sprite.svg#x"}}]}
]}]`,
			expect: `[{"sel":"[data-test=\"l\"]","attr":"href","want":"/__opencode/A/_assets/a.css"},
 {"sel":"[data-test=\"s\"]","attr":"src","want":"/__opencode/A/_assets/app.js"},
 {"sel":"[data-test=\"i\"]","attr":"src","want":"/__opencode/A/logo.png"},
 {"sel":"[data-test=\"so\"]","attr":"src","want":"/__opencode/A/media/v.mp4"},
 {"sel":"[data-test=\"u\"]","attr":"href","want":"/__opencode/A/sprite.svg#x"}]`,
		},
		{
			// Idempotence: prefixed values survive the sweep AND the observer
			// re-delivery byte-identical (no double prefix — the startsWith(p)
			// guard). Separate case so an unconditional-rewrite mutation fails
			// here specifically.
			name:    "prefixed_values_idempotent_untouched",
			initial: `[{"tag":"link","attrs":{"data-test":"keep0","href":"/__opencode/A/assets/early.css"}}]`,
			dynamic: `[{"tag":"link","attrs":{"data-test":"keep1","href":"/__opencode/A/_assets/ok.css"}}]`,
			expect: `[{"sel":"[data-test=\"keep0\"]","attr":"href","want":"/__opencode/A/assets/early.css"},
 {"sel":"[data-test=\"keep1\"]","attr":"href","want":"/__opencode/A/_assets/ok.css"}]`,
		},
		{
			// Pass-through: protocol-relative, data:, blob: and non-asset
			// attributes on covered tags stay untouched.
			name:    "protocol_relative_and_schemes_untouched",
			initial: `[]`,
			dynamic: `[{"tag":"link","attrs":{"data-test":"keep2","href":"//cdn.test/x.css"}},
 {"tag":"img","attrs":{"data-test":"keep3","src":"data:image/gif;base64,R0lGOD"}},
 {"tag":"script","attrs":{"data-test":"keep4","src":"blob:https://opencode.test/abc"}},
 {"tag":"img","attrs":{"data-test":"keep5","data-src":"/lazy.png"}}]`,
			expect: `[{"sel":"[data-test=\"keep2\"]","attr":"href","want":"//cdn.test/x.css"},
 {"sel":"[data-test=\"keep3\"]","attr":"src","want":"data:image/gif;base64,R0lGOD"},
 {"sel":"[data-test=\"keep4\"]","attr":"src","want":"blob:https://opencode.test/abc"},
 {"sel":"[data-test=\"keep5\"]","attr":"data-src","want":"/lazy.png"}]`,
		},
		{
			// Defence in depth: a node the fixProxyHTML attribute whitelist
			// could miss is still caught once by the initial-document sweep.
			name:    "initial_document_swept_once",
			initial: `[{"tag":"link","attrs":{"data-test":"pre","href":"/assets/early.css"}},{"tag":"img","attrs":{"data-test":"preimg","src":"/early.png"}}]`,
			dynamic: `[]`,
			expect: `[{"sel":"[data-test=\"pre\"]","attr":"href","want":"/__opencode/A/assets/early.css"},
 {"sel":"[data-test=\"preimg\"]","attr":"src","want":"/__opencode/A/early.png"}]`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(probe, "__INITIAL__", tt.initial, 1)
			src = strings.Replace(src, "__DYNAMIC__", tt.dynamic, 1)
			src = strings.Replace(src, "__EXPECT__", tt.expect, 1)
			src = strings.Replace(src, "__SCRIPT__", script, 1)
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(src)
			cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
			out, err := cmd.CombinedOutput()
			t.Logf("node asset-URL simulation:\n%s", out)
			if err != nil {
				t.Fatalf("asset URL simulation failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "ASSET_URL_SIM_OK") {
				t.Fatalf("asset URL simulation did not complete: %s", out)
			}
		})
	}
}

// TestInjectAssetAssignmentPointRewrite is the fix4 failing-first fixture for
// the race fix3 could not close. Mock DOM here is PROTOTYPE-shaped (like a
// real browser): setAttribute lives on Element.prototype and href/src are
// reflected ACCESSORS on the per-interface prototypes, and every URL the mock
// "browser" really starts a load for is pushed to `requests` at the moment a
// browser would — the assignment itself.
//
// T06 fix3-flow raw (real click stream on the project page): 117 bare
// /_assets/*.js 404s, unhandledrejection "Unable to preload CSS for
// …/_assets/open-in-app-sdwqxKcO.css", app crashed into the ErrorBoundary.
// WHY fix3 MUST FAIL HERE (not a flake): a MutationObserver callback is a
// microtask queued after the mutation is recorded, while the browser resolves
// and dispatches a resource load synchronously inside the href/src assignment.
// For the observed producer order — appendChild(node) with no URL, then
// node.href='/…' — fix3's sweep runs on a node that has no URL yet (nothing
// to fix), and the later assignment produces no childList record at all, so
// no observer ever sees it; even if it did, its microtask runs after the
// fetch task was already queued. The bare request is therefore unavoidable at
// the observer level. Only rewriting AT THE ASSIGNMENT POINT (the wrapped
// setAttribute and the wrapped property setter, installed from the injected
// <head> script — before any app script in <body> runs) makes the prefixed
// value the first one the engine ever resolves.
//
// Asserted per case: no bare root-relative URL is ever handed to the loader
// (`requests`), the final attribute AND the property read-back carry the
// prefix, prefixed/scheme/protocol-relative values pass through byte-identical
// (idempotence — the target of mutation M2), SVGUseElement.href stays the
// read-only SVGAnimatedString of the spec (no wrapper installed), and a
// parser-internal raw attribute write (innerHTML-shaped) is still caught by
// the retained observer sweep (defence in depth).
//
// The observer callback is delivered SYNCHRONOUSLY on insertion here, which is
// EARLIER than a real browser's microtask — a mock that is more favourable to
// the implementation than reality cannot mask the race it is testing.
func TestInjectAssetAssignmentPointRewrite(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	script := buildInjectScript("/__opencode/A", "d3RB", "/wtA")
	probe := `
const assert = require("node:assert");
const origin = "http://opencode.test";
const P = "/__opencode/A";
const storage = new Map();
global.localStorage = {
  getItem: function (k) { return storage.has(k) ? storage.get(k) : null; },
  setItem: function (k, v) { storage.set(k, String(v)); },
  removeItem: function (k) { storage.delete(k); },
};
global.history = { replaceState: function () {} };
global.location = { origin: origin, hostname: "opencode.test", pathname: P };

// requests = every URL this mock browser starts loading. A browser begins the
// fetch synchronously at the href/src assignment, so that is where it is
// recorded: asserting requests carries no bare root-relative URL is asserting
// no 404-prone request was ever issued, not merely that the attribute ended
// up correct.
const requests = [];
const live = [];
const attrStore = new WeakMap();
function A(el) { let m = attrStore.get(el); if (!m) { m = {}; attrStore.set(el, m); } return m; }
// raw(el,k,v) = a parser-internal attribute write (innerHTML shape): visible
// to getAttribute but it bypasses BOTH patched assignment points, so only the
// retained sweep can fix it. It starts no load of its own.
function raw(el, k, v) { A(el)[k] = String(v); }
function isLoadAttr(tag, name) { return (name === "href" && tag === "link") || (name === "src" && (tag === "script" || tag === "img" || tag === "source")); }

const selCache = new Map();
function parseSel(sel) {
  let s = selCache.get(sel);
  if (!s) {
    s = sel.split(",").map(function (part) {
      part = part.trim();
      const m = /^(?:([a-zA-Z][a-zA-Z0-9]*))?(?:\[([a-zA-Z-]+)(?:="([^"]*)")?\])?$/.exec(part);
      if (!m || (!m[1] && !m[2])) throw new Error("fixture selector not supported: " + part);
      return { tag: m[1] || null, attr: m[2] || null, value: m[3] };
    });
    selCache.set(sel, s);
  }
  return s;
}
function matchEl(el, sel) {
  return parseSel(sel).some(function (s) {
    if (s.tag && el.tag !== s.tag) return false;
    if (!s.attr) return true;
    const v = el.getAttribute(s.attr);
    return s.value === undefined ? v !== null : v === s.value;
  });
}
function descendants(el) { let out = []; for (const c of el.children) { out.push(c); out = out.concat(descendants(c)); } return out; }

function Element(tag) {
  this.nodeType = 1;
  this.tag = String(tag).toLowerCase();
  this.tagName = this.tag.toUpperCase();
  this.children = [];
  this.parentElement = null;
  this.style = { props: new Map(), setProperty: function (k, v, pr) { this.props.set(k, [v, pr]); }, getPropertyValue: function (k) { const e = this.props.get(k); return e ? e[0] : ""; } };
}
// The two assignment entry points the proxy owns, installed where a browser
// installs them: on Element.prototype, not as per-element closures (fix3's
// mock used closures, which a prototype patch cannot reach — that is why this
// fixture is a new one instead of an extension of the old table).
Element.prototype.getAttribute = function (k) { const m = attrStore.get(this); return m && Object.prototype.hasOwnProperty.call(m, k) ? m[k] : null; };
Element.prototype.setAttribute = function (k, v) { const s = String(v); A(this)[k] = s; if (isLoadAttr(this.tag, k)) requests.push(s); };
Element.prototype.appendChild = function (el) { el.parentElement = this; this.children.push(el); live.push(el); for (const d of descendants(el)) live.push(d); fire(this, [el]); return el; };
Element.prototype.querySelectorAll = function (sel) { return descendants(this).filter(function (e) { return matchEl(e, sel); }); };
Element.prototype.querySelector = function (sel) { const f = descendants(this).filter(function (e) { return matchEl(e, sel); }); return f.length ? f[0] : null; };

function reflect(proto, at) {
  Object.defineProperty(proto, at, {
    configurable: true, enumerable: true,
    get: function () { const v = this.getAttribute(at); return v === null ? "" : v; },
    set: function (v) { const s = String(v); A(this)[at] = s; if (isLoadAttr(proto.__tag, at)) requests.push(s); },
  });
}
function htmlCtor(name, tag, at) {
  const C = function () { Element.call(this, tag); };
  C.prototype = Object.create(Element.prototype);
  C.prototype.constructor = C;
  C.prototype.__tag = tag;
  if (at) reflect(C.prototype, at);
  global[name] = C;
  return C;
}
htmlCtor("HTMLLinkElement", "link", "href");
htmlCtor("HTMLScriptElement", "script", "src");
htmlCtor("HTMLImageElement", "img", "src");
htmlCtor("HTMLSourceElement", "source", "src");
htmlCtor("HTMLElement", "div", null);
global.Element = Element;
// SVGUseElement.href is a READ-ONLY SVGAnimatedString per spec — no setter
// exists to wrap, so the proxy must leave this descriptor alone.
function SVGUseElement() { Element.call(this, "use"); }
SVGUseElement.prototype = Object.create(Element.prototype);
SVGUseElement.prototype.constructor = SVGUseElement;
Object.defineProperty(SVGUseElement.prototype, "href", {
  configurable: true, enumerable: true,
  get: function () { const v = this.getAttribute("href") || ""; return { baseVal: v, animVal: v }; },
});
global.SVGUseElement = SVGUseElement;

const observerCallbacks = [];
global.MutationObserver = function (cb) {
  if (typeof cb !== "function") throw new Error("MutationObserver callback missing");
  this._cb = cb;
  this.observe = function () {};
  observerCallbacks.push(this);
};
// Synchronous delivery — strictly EARLIER than a real browser's microtask.
function fire(target, added) { for (const o of observerCallbacks) o._cb([{ type: "childList", target: target, addedNodes: added.slice(), removedNodes: [] }], o); }

const CTORS = { link: HTMLLinkElement, script: HTMLScriptElement, img: HTMLImageElement, source: HTMLSourceElement, use: SVGUseElement, div: HTMLElement };
const htmlEl = new Element("html");
const headEl = new Element("head");
htmlEl.children.push(headEl);
global.document = {
  nodeType: 9,
  readyState: "complete",
  addEventListener: function () {},
  createElement: function (tag) { const t = String(tag).toLowerCase(); const C = CTORS[t] || Element; const el = new C(t); el.tag = t; el.tagName = t.toUpperCase(); live.push(el); return el; },
  head: headEl,
  documentElement: htmlEl,
  querySelector: function (sel) { for (const el of live) { if (matchEl(el, sel)) return el; } return null; },
  querySelectorAll: function (sel) { return live.filter(function (e) { return matchEl(e, sel); }); },
};
global.window = global;
global.fetch = async function () { return { ok: true, status: 200 }; };
global.EventSource = function () {};
global.XMLHttpRequest = function () {};
global.XMLHttpRequest.prototype.open = function () {};
global.Worker = function () {};
global.WebSocket = function () {};
Object.defineProperty(global, "navigator", { value: { sendBeacon: function () { return true; } }, configurable: true, writable: true });
global.parent = { postMessage: function () {} };

__SCRIPT__;
__STEPS__;

setTimeout(function () {
  const bare = requests.filter(function (u) { return u.charAt(0) === "/" && u.charAt(1) !== "/" && u.slice(0, P.length) !== P; });
  assert.deepStrictEqual(bare, [], "no bare root-relative asset request may be issued, got " + JSON.stringify(bare));
  for (const exp of __EXPECT__) {
    const els = live.filter(function (e) { return matchEl(e, exp.sel); });
    assert.ok(els.length >= 1, "fixture must render " + exp.sel);
    for (const el of els) {
      const got = exp.via === "prop" ? el[exp.attr] : el.getAttribute(exp.attr);
      assert.strictEqual(got, exp.want, exp.sel + " " + exp.attr + (exp.via === "prop" ? " (property)" : " (attribute)"));
    }
  }
  console.log("ASSIGN_POINT_SIM_OK requests=" + JSON.stringify(requests));
  process.exit(0);
}, 250);
`
	tests := []struct {
		name   string
		steps  string
		expect string
	}{
		{
			// THE fix3-flow race, verbatim shape: the node enters the document
			// before its URL exists, then href is assigned through the
			// property. Under fix3 the observer already fired with an empty
			// href and never sees the assignment → the loader records the
			// bare URL → this case FAILs (raw: fixture-PRE-fix3.log).
			name: "property_href_after_insert_prefixed_at_assignment",
			steps: `
const l = document.createElement("link");
l.setAttribute("rel", "stylesheet");
l.setAttribute("data-test", "late");
headEl.appendChild(l);
assert.strictEqual(l.getAttribute("href"), null, "precondition: the node is appended WITHOUT a URL");
l.href = "/_assets/x.css";`,
			expect: `[{"sel":"[data-test=\"late\"]","attr":"href","want":"/__opencode/A/_assets/x.css"},
 {"sel":"[data-test=\"late\"]","attr":"href","want":"/__opencode/A/_assets/x.css","via":"prop"}]`,
		},
		{
			// Same post-insertion order through setAttribute, on every covered
			// tag (script/img/source), plus a second assignment to the SAME
			// node: the second value is rewritten too, and the first one was
			// never resolved bare.
			name: "setAttribute_after_insert_prefixed_every_covered_tag",
			steps: `
const s = document.createElement("script");
s.setAttribute("data-test", "lates");
headEl.appendChild(s);
s.setAttribute("src", "/_assets/app.js");
s.setAttribute("src", "/_assets/app2.js");
const im = document.createElement("img");
im.setAttribute("data-test", "lateimg");
headEl.appendChild(im);
im.src = "/logo.png";
const so = document.createElement("source");
so.setAttribute("data-test", "lateso");
headEl.appendChild(so);
so.src = "/media/v.mp4";`,
			expect: `[{"sel":"[data-test=\"lates\"]","attr":"src","want":"/__opencode/A/_assets/app2.js"},
 {"sel":"[data-test=\"lateimg\"]","attr":"src","want":"/__opencode/A/logo.png"},
 {"sel":"[data-test=\"lateso\"]","attr":"src","want":"/__opencode/A/media/v.mp4"}]`,
		},
		{
			// Idempotence at the assignment point (mutation M2 target): a
			// value that already carries the mount prefix is written through
			// UNCHANGED — no double prefix.
			name: "prefixed_assignment_idempotent",
			steps: `
const k1 = document.createElement("link");
k1.setAttribute("data-test", "keep1");
headEl.appendChild(k1);
k1.href = "/__opencode/A/_assets/ok.css";
const k2 = document.createElement("script");
k2.setAttribute("data-test", "keep2");
headEl.appendChild(k2);
k2.setAttribute("src", "/__opencode/A/_assets/ok.js");`,
			expect: `[{"sel":"[data-test=\"keep1\"]","attr":"href","want":"/__opencode/A/_assets/ok.css"},
 {"sel":"[data-test=\"keep2\"]","attr":"src","want":"/__opencode/A/_assets/ok.js"}]`,
		},
		{
			// Pass-through at the assignment point: protocol-relative, data:
			// and blob: URLs are not the proxy's to rewrite.
			name: "scheme_and_protocol_relative_pass_through",
			steps: `
const a1 = document.createElement("link");
a1.setAttribute("data-test", "prot");
headEl.appendChild(a1);
a1.href = "//cdn.test/x.css";
const a2 = document.createElement("img");
a2.setAttribute("data-test", "datauri");
headEl.appendChild(a2);
a2.src = "data:image/gif;base64,R0lGOD";
const a3 = document.createElement("script");
a3.setAttribute("data-test", "blob");
headEl.appendChild(a3);
a3.src = "blob:http://opencode.test/abc";
const a4 = document.createElement("img");
a4.setAttribute("data-test", "datadir");
headEl.appendChild(a4);
a4.setAttribute("data-src", "/lazy.png");`,
			expect: `[{"sel":"[data-test=\"prot\"]","attr":"href","want":"//cdn.test/x.css"},
 {"sel":"[data-test=\"datauri\"]","attr":"src","want":"data:image/gif;base64,R0lGOD"},
 {"sel":"[data-test=\"blob\"]","attr":"src","want":"blob:http://opencode.test/abc"},
 {"sel":"[data-test=\"datadir\"]","attr":"data-src","want":"/lazy.png"}]`,
		},
		{
			// Registered boundary: <use> keeps the spec's read-only
			// SVGAnimatedString accessor (the proxy installs no wrapper there,
			// so the descriptor must stay setter-less), while its setAttribute
			// path is rewritten at the assignment point like every other tag.
			name: "svg_use_set_attribute_rewritten_accessor_untouched",
			steps: `
const u = document.createElement("use");
u.setAttribute("data-test", "use");
headEl.appendChild(u);
u.setAttribute("href", "/sprite.svg#x");
const d = Object.getOwnPropertyDescriptor(SVGUseElement.prototype, "href");
assert.ok(d, "SVGUseElement.prototype.href must exist");
assert.strictEqual(d.set, undefined, "the proxy must NOT install a setter on the read-only SVGAnimatedString href");
assert.strictEqual(typeof u.href, "object", "href still answers an SVGAnimatedString-shaped value");
assert.ok(String(u.href.baseVal).indexOf(P) === 0, "SVGAnimatedString.baseVal carries the prefix");`,
			expect: `[{"sel":"[data-test=\"use\"]","attr":"href","want":"/__opencode/A/sprite.svg#x"}]`,
		},
		{
			// Defence in depth survives the upgrade: an attribute written by
			// the parser (innerHTML-shaped, bypassing both patched points) is
			// still fixed by the retained added-node sweep, subtree included.
			name: "parser_raw_attribute_still_swept_in_subtree",
			steps: `
const box = document.createElement("div");
box.setAttribute("data-test", "box");
const rl = document.createElement("link");
rl.setAttribute("data-test", "rawl");
raw(rl, "href", "/_assets/raw.css");
const rs = document.createElement("script");
rs.setAttribute("data-test", "raws");
raw(rs, "src", "/_assets/raw.js");
box.appendChild(rl);
box.appendChild(rs);
headEl.appendChild(box);`,
			expect: `[{"sel":"[data-test=\"rawl\"]","attr":"href","want":"/__opencode/A/_assets/raw.css"},
 {"sel":"[data-test=\"raws\"]","attr":"src","want":"/__opencode/A/_assets/raw.js"}]`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(probe, "__SCRIPT__", script, 1)
			src = strings.Replace(src, "__STEPS__", tt.steps, 1)
			src = strings.Replace(src, "__EXPECT__", tt.expect, 1)
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(src)
			cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
			out, err := cmd.CombinedOutput()
			t.Logf("node assignment-point simulation:\n%s", out)
			if err != nil {
				t.Fatalf("assignment-point simulation failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "ASSIGN_POINT_SIM_OK") {
				t.Fatalf("assignment-point simulation did not complete: %s", out)
			}
		})
	}
}

// TestInjectV2DomCoverageAndVerdicts runs the REAL injected script (T04 steps
// C+D, plan README §D2/§D3) against v2.2.7-shaped DOM fixtures inside node and
// asserts the actual hidden-report verdict:
//
//   - both v2 add-project entries ([data-action="home-add-project"] and
//     [data-action="home-add-project-row"]) are disabled by the existing
//     disable() rule, including entries that appear later inside the
//     home-projects-dropdown portal (MutationObserver over the added node
//     itself AND its subtree — the observer mock really fires);
//   - a bare [data-component="home-session-search"] no longer unlocks
//     verification, and an empty project list while data is loading is not
//     ok either: the verdict only arrives after the bounded polling window;
//   - a failed instance-store normalization is reported as non-ok with the
//     error in the detail (never swallowed into ok);
//   - a [data-project] anchor carrying an EMPTY value is unverifiable, so it
//     is non-ok (the boundary T03 registered for this batch);
//   - the legitimate v1 DOM keeps its existing ok path (no regression).
//
// Project identity is never inferred from display names or row counts: the
// fixture carries data-project-name on the row and the injected script still
// only proves "the store was normalized to the current worktree" plus
// "the rendered entries are disabled".
func TestInjectV2DomCoverageAndVerdicts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	script := buildInjectScript("/__opencode/A", "d3RB", "/wtA")

	// v2.2.7 home shape per plan §2.4: the project row carries no worktree
	// attribute, only a boolean data-project-name display state.
	const v2Home = `[
 {"tag":"div","attrs":{"data-component":"home-session-search"}},
 {"tag":"button","attrs":{"data-action":"home-add-project"}},
 {"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[
   {"tag":"button","attrs":{"data-action":"home-add-project-row"}},
   {"tag":"div","attrs":{"data-component":"home-project-row"},"children":[{"tag":"span","attrs":{"data-project-name":"wtA"}}]}
 ]}]`
	const v2HomeEmptyList = `[
 {"tag":"div","attrs":{"data-component":"home-session-search"}},
 {"tag":"button","attrs":{"data-action":"home-add-project"}},
 {"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[
   {"tag":"button","attrs":{"data-action":"home-add-project-row"}}
 ]}]`

	tests := []struct {
		name    string
		fixture string
		dynamic string
		opts    string
		expect  string
	}{
		{
			name:    "v2_home_add_entries_disabled_then_ok",
			fixture: v2Home,
			// Plan §D2 entry-level semantics: the add entry gets greyed, EVERY
			// host of it (dropdown, row container) stays reachable — the guard
			// never greys a host, whether or not it also carries the current
			// project row (fix2: host-grey removed after T06 collateral damage).
			expect: `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project\"]","[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-projects-dropdown\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":true}`,
		},
		{
			// The false-green the plan forbids: the list is still empty because
			// the data has not loaded. The verdict must wait for the whole
			// bounded polling window and then report non-ok. fix2: the empty
			// dropdown hosting only the add row must STILL stay reachable —
			// "no current row inside yet" is no longer a reason to grey a host
			// (rows render later; greying the host kills the whole page).
			name:    "v2_empty_project_list_never_ok_while_loading",
			fixture: v2HomeEmptyList,
			expect:  `{"status":"structure-changed","detailContains":["home-project-row"],"firstReportMaxMs":11500,"firstReportMinMs":9000,"settleMs":400,"mustBeDisabled":["[data-action=\"home-add-project\"]","[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-projects-dropdown\"]"],"mustHaveObserver":true}`,
		},
		{
			// home-session-search is a generic page anchor only: on its own it
			// must not unlock the project-hiding verdict.
			//
			// R2-F1 fail-closed timing: an unrecognised structure now gets a
			// bounded grace (6 polls ≈ 3s of continued polling, plan README
			// §D3 "数据尚在加载时继续有界轮询") before it is reported
			// non-ok, because a late-rendering v2 home really does grow its
			// anchors after the first poll (see
			// v2_late_v2_anchors_mount_late_and_recover_ok below). The
			// verdict is still non-ok and still lands well inside the
			// committed T03 window of the same input
			// (TestInjectHideReportRequiresVerifiableProjectAnchors /
			// zero_project_anchors_must_not_be_ok asserts a report inside its
			// 4000+800ms probe window): 3000ms + jitter < 3900ms.
			name:    "v2_generic_anchor_alone_is_not_recognised",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}}]`,
			expect:  `{"status":"structure-changed","detailContains":["v1","v2","[data-project]"],"firstReportMaxMs":3900,"firstReportMinMs":2400,"settleMs":400,"mustBeDisabled":[],"mustHaveObserver":true}`,
		},
		{
			// Store normalization failed (persist refused): nothing about the
			// project list is provable, so the verdict is non-ok and the
			// detail carries the error.
			name:    "v2_store_normalization_failure_is_not_ok",
			fixture: v2Home,
			opts:    `{"setItemThrows":true}`,
			expect:  `{"status":"store-normalization-failed","detailContains":["QuotaExceededError"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project\"]","[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-projects-dropdown\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":false}`,
		},
		{
			// The dropdown portal renders its add-project row after the page
			// shell: the observer must disable the added ENTRY itself (not only
			// its subtree) before the verdict may be ok. fix2: neither the
			// static dropdown (empty at load) nor the late portal may be
			// greyed — hosts stay reachable regardless of their content; the
			// late add entry is caught by the observer at entry level.
			name:    "v2_dynamic_dropdown_entry_is_disabled",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}},{"tag":"button","attrs":{"data-action":"home-add-project"}},{"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[]}]`,
			dynamic: `[{"atMs":700,"node":{"tag":"div","attrs":{"data-component":"home-projects-portal"},"children":[{"tag":"button","attrs":{"data-action":"home-add-project-row"}},{"tag":"div","attrs":{"data-component":"home-project-row"}}]}}]`,
			expect:  `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":4000,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project\"]","[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-projects-dropdown\"]","[data-component=\"home-projects-portal\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":true}`,
		},
		{
			// A dynamically added entry whose disable does not stick (upstream
			// re-render) must fail the dynamic-entry invariant.
			name:    "v2_dynamic_entry_refusing_disable_is_disable_failed",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}},{"tag":"button","attrs":{"data-action":"home-add-project"}},{"tag":"div","attrs":{"data-component":"home-project-row"}}]`,
			dynamic: `[{"atMs":300,"node":{"tag":"button","attrs":{"data-action":"home-add-project-row"},"refuseAttr":"aria-disabled"}}]`,
			expect:  `{"status":"disable-failed","detailContains":["addProjectEnabled"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":[],"mustHaveObserver":true}`,
		},
		{
			// T03 registered boundary closed here: the [data-project] set is
			// non-empty but one anchor carries an empty value, so the project
			// identity cannot be verified at all.
			name:    "v1_empty_data_project_value_is_unverifiable",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}},{"tag":"div","attrs":{"data-project":""}},{"tag":"div","attrs":{"data-project":"d3RB"}}]`,
			expect:  `{"status":"structure-changed","detailContains":["empty value"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":[],"mustHaveObserver":false}`,
		},
		{
			// Regression guard: the legitimate v1 DOM keeps its ok path.
			name:    "v1_valid_dom_still_ok",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}},{"tag":"div","attrs":{"data-project":"d3RB"}},{"tag":"div","attrs":{"data-project":"Zm9yZWlnbg"}},{"tag":"button","attrs":{"aria-label":"Open project"}}]`,
			expect:  `{"status":"ok","detailContains":[],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["button[aria-label=\"Open project\"]","[data-project=\"Zm9yZWlnbg\"]"],"mustNotBeDisabled":["[data-project=\"d3RB\"]"],"mustHaveObserver":false}`,
		},
		{
			// v2 structure whose only add entry is the row variant: still a
			// verified guard (the entry present in the DOM is disabled), while
			// a v2 structure with NO add entry at all never turns ok.
			name:    "v2_row_only_add_entry_is_verified",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}},{"tag":"button","attrs":{"data-action":"home-add-project-row"}},{"tag":"div","attrs":{"data-component":"home-project-row"}}]`,
			expect:  `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-project-row\"]"],"mustHaveObserver":false}`,
		},
		{
			name:    "v2_without_any_add_entry_never_ok",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}},{"tag":"div","attrs":{"data-component":"home-project-row"}}]`,
			expect:  `{"status":"structure-changed","detailContains":["add-project"],"firstReportMaxMs":11500,"firstReportMinMs":9000,"settleMs":400,"mustBeDisabled":[],"mustHaveObserver":false}`,
		},
		{
			// R2-F2, real DOM shape: the add-project row lives INSIDE the same
			// scroll container as the current project row. fix2: NO host on the
			// chain may ever be greyed — this is now the unconditional plan §D2
			// entry-level rule, not an exemption keyed on row presence.
			name: "v2_add_entry_sharing_container_with_current_row_stays_reachable",
			fixture: `[
  {"tag":"div","attrs":{"data-component":"home-session-search"}},
  {"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[
    {"tag":"div","attrs":{"data-slot":"home-projects-scroll"},"children":[
      {"tag":"div","attrs":{"data-component":"home-project-row"},"children":[{"tag":"span","attrs":{"data-project-name":"wtA"}}]},
      {"tag":"button","attrs":{"data-action":"home-add-project-row"}}
    ]}
  ]}]`,
			expect: `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-projects-dropdown\"]","[data-slot=\"home-projects-scroll\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":true}`,
		},
		{
			// R2-F2 false-green killer: identical shape, but the container that
			// hosts the current project row is greyed out (aria-disabled is the
			// observable anchor of pointer-events:none). Every add entry is
			// properly disabled, so only a collateral-damage check can stop this
			// from reporting ok — before the fix it did report ok.
			name: "v2_current_row_host_wrongly_inert_is_not_ok",
			fixture: `[
  {"tag":"div","attrs":{"data-component":"home-session-search"}},
  {"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[
    {"tag":"div","attrs":{"data-slot":"home-projects-scroll","aria-disabled":"true"},"children":[
      {"tag":"div","attrs":{"data-component":"home-project-row"}}
    ]},
    {"tag":"button","attrs":{"data-action":"home-add-project-row"}}
  ]}]`,
			expect: `{"status":"disable-failed","detailContains":["currentRowHostInert","home-project-row"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project-row\"]"],"mustHaveObserver":true}`,
		},
		{
			// REPLACES v2_add_entry_host_with_no_current_row_inside_is_disabled.
			// Old semantics: a host with NO current row inside (dropdown/scroll
			// of a not-yet-populated list, plus the content wrapper above it)
			// was greyed by disableHosts()/the static dropdown rule. T06 real
			// v2.2.7 evidence: that exact walk greyed 13 ancestors of the add
			// entry (content-wrap with 251 children, aside, titlebar BUTTON)
			// because at scan time no project row had rendered inside them —
			// the whole page became a dead shell. New plan §D2 semantics: every
			// host/ancestor of an add entry must stay reachable; only the
			// entry itself is inert. FAILS on the pre-fix2 script.
			name: "v2_add_entry_hosts_with_no_current_row_inside_stay_reachable",
			fixture: `[
  {"tag":"div","attrs":{"data-component":"home-session-search"}},
  {"tag":"div","attrs":{"data-slot":"content-wrap"},"children":[
    {"tag":"div","attrs":{"data-component":"home-project-row"}},
    {"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[
      {"tag":"div","attrs":{"data-slot":"home-projects-scroll"},"children":[
        {"tag":"button","attrs":{"data-action":"home-add-project-row"}}
      ]}
    ]}
  ]}]`,
			expect: `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":3500,"firstReportMinMs":0,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-slot=\"content-wrap\"]","[data-component=\"home-projects-dropdown\"]","[data-slot=\"home-projects-scroll\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":true}`,
		},
		{
			// T06's exact mechanism: the add-project column renders BEFORE the
			// project rows. Pre-fix2 the ancestor walk greyed every host that
			// did not yet contain a row (they never un-greyed), and when the
			// row finally mounted inside the greyed scroll container the round
			// ended in disable-failed — collateral damage on the current
			// project. Post-fix2 every host stays reachable from the first
			// scan and the late entry is disabled at entry level by the
			// observer. FAILS on the pre-fix2 script (greyed hosts + verdict).
			name: "v2_add_entry_hosts_stay_reachable_before_rows_render",
			fixture: `[
  {"tag":"div","attrs":{"data-component":"home-session-search"}},
  {"tag":"div","attrs":{"data-slot":"content-wrap"},"children":[
    {"tag":"div","attrs":{"data-component":"home-column"},"children":[
      {"tag":"button","attrs":{"data-action":"home-add-project"}}
    ]}
  ]},
  {"tag":"div","attrs":{"data-component":"home-projects-dropdown"}}]`,
			dynamic: `[{"atMs":1200,"node":{"tag":"div","attrs":{"data-component":"home-projects-portal"},"children":[
  {"tag":"div","attrs":{"data-slot":"home-projects-scroll"},"children":[
    {"tag":"button","attrs":{"data-action":"home-add-project-row"}}
  ]}
]}},{"atMs":2400,"node":{"tag":"div","attrs":{"data-component":"home-project-row"},"children":[{"tag":"span","attrs":{"data-project-name":"wtA"}}]}}]`,
			expect: `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":4800,"firstReportMinMs":2400,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project\"]","[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-slot=\"content-wrap\"]","[data-component=\"home-column\"]","[data-component=\"home-projects-dropdown\"]","[data-component=\"home-projects-portal\"]","[data-slot=\"home-projects-scroll\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":true}`,
		},
		{
			// R2-F1 false-red killer (reviewer probe, plan README §D3): a real
			// v2 home whose anchors mount at 2500ms. The unrecognised structure
			// must keep polling through the grace window and end in ok; a
			// first-poll fail-closed reported structure-changed here at 502ms.
			name:    "v2_late_v2_anchors_mount_late_and_recover_ok",
			fixture: `[{"tag":"div","attrs":{"data-component":"home-session-search"}}]`,
			dynamic: `[{"atMs":2500,"node":{"tag":"div","attrs":{"data-component":"home-projects-dropdown"},"children":[
  {"tag":"div","attrs":{"data-slot":"home-projects-scroll"},"children":[
    {"tag":"div","attrs":{"data-component":"home-project-row"},"children":[{"tag":"span","attrs":{"data-project-name":"wtA"}}]},
    {"tag":"button","attrs":{"data-action":"home-add-project-row"}}
  ]},
  {"tag":"button","attrs":{"data-action":"home-add-project"}}
]}}]`,
			expect: `{"status":"ok","detailContains":["v2","add-project"],"firstReportMaxMs":4800,"firstReportMinMs":2400,"settleMs":600,"mustBeDisabled":["[data-action=\"home-add-project\"]","[data-action=\"home-add-project-row\"]"],"mustNotBeDisabled":["[data-component=\"home-projects-dropdown\"]","[data-slot=\"home-projects-scroll\"]","[data-component=\"home-project-row\"]"],"mustHaveObserver":true}`,
		},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			src := strings.Replace(mockV2DomProbe(t), "__FIXTURE__", tt.fixture, 1)
			dyn := tt.dynamic
			if dyn == "" {
				dyn = `[]`
			}
			src = strings.Replace(src, "__DYNAMIC__", dyn, 1)
			opts := tt.opts
			if opts == "" {
				opts = `{"setItemThrows":false}`
			}
			src = strings.Replace(src, "__OPTS__", opts, 1)
			src = strings.Replace(src, "__SEED__", `{}`, 1)
			src = strings.Replace(src, "__EXPECT__", tt.expect, 1)
			src = strings.Replace(src, "__SCRIPT__", script, 1)
			cmd := exec.Command(node, "-")
			cmd.Stdin = strings.NewReader(src)
			cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
			out, err := cmd.CombinedOutput()
			t.Logf("node v2 DOM simulation:\n%s", out)
			if err != nil {
				t.Fatalf("v2 DOM/verdict simulation failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "V2_DOM_SIM_OK") {
				t.Fatalf("v2 DOM/verdict simulation did not complete: %s", out)
			}
		})
	}
}

// ── fix5 (T06 round 5): import map prefix remap ────────────────────────────
//
// Decisive raw evidence (/tmp/mw-t06/preload-helper.js, the real helper the
// sandbox upstream serves): vite's preload helper opens with
//
//	var e=function(e){return `/`+e}
//
// — every dependency path gets a HARDCODED leading '/' — and then resolves it
// with
//
//	function l(e){return import.meta.resolve?import.meta.resolve(e):new URL(e,import.meta.url).href}
//
// A root-relative '/_assets/x.css' resolved that way lands on the PARENT
// origin (bare) and 404s (fix4-flow raw: 118 bare /_assets/*.js, initiator=
// script). The DOM-level patches of fix3/fix4 rewrite the link ASSIGNMENT
// point, but import.meta.resolve and a native import() resolve BEFORE any
// setter or observer runs, so no DOM patch can reach them. The page carries no
// existing import map (verified on the real page). An import map with a
// trailing-slash prefix entry is therefore the only mechanism that redirects
// BOTH import() and import.meta.resolve at the source, and the parser must see
// it before the first module resolution — i.e. spliced into <head> ahead of
// every module script.
//
// These fixtures call only fixProxyHTML (no new exported surface) and inspect
// what the browser would actually receive, so against the fix4 implementation
// they fail on behaviour, not on a missing symbol.

// fix5MapRE captures the JSON payload between the import-map script tags.
const fix5MapRE = `(?s)<script[^>]*\btype="importmap"[^>]*>(.*?)</script>`

// fix5MainScriptRE captures the main inline inject script payload.
// The open tag must be a bare <script> (no attributes) so the import map /
// module scripts are not mistaken for it; the capture then starts exactly where
// the CSP hash begins.
const fix5MainScriptRE = `(?s)<script>(.*?)</script>`

// fix5UpstreamPageHTML is a minimal but faithful stand-in for the real
// v2.2.7 page shape: module entry in <head>, a late module in <body>,
// root-relative asset URLs everywhere, no import map of its own.
const fix5UpstreamPageHTML = `<html><head><script type="module" crossorigin src="/_assets/entry.js"></script></head><body><div id="root"></div><script type="module" src="/_assets/app.js"></script></body></html>`

// fix5ExtractMaps returns every import-map JSON payload in a fixed body, in
// document order, with the byte offset of each map tag.
func fix5ExtractMaps(t *testing.T, body string) ([]string, []int) {
	t.Helper()
	var payloads []string
	var offsets []int
	for _, m := range regexp.MustCompile(fix5MapRE).FindAllStringSubmatchIndex(body, -1) {
		payloads = append(payloads, body[m[2]:m[3]])
		offsets = append(offsets, m[0])
	}
	return payloads, offsets
}

// TestInjectImportMapRemapsAssetsPrefix is the decisive fix5 fixture: the
// served body must carry an import map whose /_assets/ prefix entry maps onto
// the proxy mount (parsed as JSON, not just grep'd), positioned ahead of
// <base>, the main inline script and every module script; /assets/ stays
// UNmapped (the Inter.ttf 404 is a CSS url() case, registered separately —
// mapping it here would change behaviour fix5 does not own). A page that
// already declares an import map must not get a second one (Chrome ignores
// duplicates and the upstream mappings would silently win), and a hostile
// mount value must be JSON-escaped so it can never terminate its script tag.
func TestInjectImportMapRemapsAssetsPrefix(t *testing.T) {
	const prefix = "/__opencode/abc"

	// Happy path: exactly one map, correct prefix entry, earliest position.
	resp := newHTMLResponse(t, fix5UpstreamPageHTML)
	fixProxyHTML(resp, prefix, `<base href="`+prefix+`/">`, "/tmp/wt")
	body := readBody(t, resp)
	maps, offs := fix5ExtractMaps(t, body)
	if len(maps) != 1 {
		t.Fatalf("expected exactly one import map spliced, got %d:\n%s", len(maps), body)
	}
	var p struct {
		Imports map[string]string `json:"imports"`
	}
	if err := json.Unmarshal([]byte(maps[0]), &p); err != nil {
		t.Fatalf("spliced import map is not valid JSON: %v\n%s", err, maps[0])
	}
	if len(p.Imports) != 1 {
		t.Fatalf("fix5 maps only the /_assets/ prefix, got %v", p.Imports)
	}
	if got := p.Imports["/_assets/"]; got != prefix+"/_assets/" {
		t.Fatalf("imports[\"/_assets/\"] = %q, want %q", got, prefix+"/_assets/")
	}
	if _, bad := p.Imports["/assets/"]; bad {
		t.Fatal("/assets/ must stay unmapped in fix5 (CSS url() case, registered separately)")
	}
	imIdx, baseIdx := offs[0], strings.Index(body, `<base href="`+prefix+`/">`)
	injIdx, modIdx := strings.Index(body, `<script>(function(){`), strings.Index(body, `<script type="module"`)
	if baseIdx < 0 || injIdx < 0 || modIdx < 0 {
		t.Fatalf("fixture page lost its anchors:\n%s", body)
	}
	if !(imIdx < baseIdx && imIdx < injIdx && imIdx < modIdx) {
		t.Fatalf("import map (offset %d) must precede <base>(%d), the main inline script(%d) and the first module script(%d) — a late map is never consulted:\n%s", imIdx, baseIdx, injIdx, modIdx, body)
	}

	// Idempotent / defensive: upstream's own map is kept, no second map added.
	resp = newHTMLResponse(t, `<html><head><script type="importmap">{"imports":{"x":"y"}}</script></head><body></body></html>`)
	fixProxyHTML(resp, prefix, `<base href="`+prefix+`/">`, "/tmp/wt")
	body = readBody(t, resp)
	maps, _ = fix5ExtractMaps(t, body)
	if len(maps) != 1 || maps[0] != `{"imports":{"x":"y"}}` {
		t.Fatalf("existing import map must survive unchanged and must not be doubled: %#v\n%s", maps, body)
	}
	if strings.Contains(body, prefix+"/_assets/") {
		t.Fatalf("a second map was injected next to the upstream one:\n%s", body)
	}

	// Script-tag breakout safety: '<' '>' '&' are JSON-escaped by the encoder,
	// so a hostile mount value cannot terminate the script element early, yet
	// still decodes back to the exact value the browser must resolve against.
	const hostile = "/__opencode/a<b>&c"
	resp = newHTMLResponse(t, fix5UpstreamPageHTML)
	fixProxyHTML(resp, hostile, `<base href="/__opencode/x/">`, "/tmp/wt")
	body = readBody(t, resp)
	maps, _ = fix5ExtractMaps(t, body)
	if len(maps) != 1 {
		t.Fatalf("hostile prefix: expected one map, got %d:\n%s", len(maps), body)
	}
	if strings.ContainsAny(maps[0], "<>&") {
		t.Fatalf("import map JSON must escape < > & for script-element embedding: %s", maps[0])
	}
	p.Imports = nil
	if err := json.Unmarshal([]byte(maps[0]), &p); err != nil {
		t.Fatalf("hostile import map must stay valid JSON: %v\n%s", err, maps[0])
	}
	if got := p.Imports["/_assets/"]; got != hostile+"/_assets/" {
		t.Fatalf("hostile prefix must decode back intact: %q", got)
	}
}

// TestFixProxyHTMLCSPHashesImportMap pins the CSP contract for fix5: BOTH
// inline scripts — main inject and import map — must be covered by hashes
// computed over the exact bytes spliced between their tags, appended after the
// existing 'wasm-unsafe-eval' anchor (main first). Two hashes is the new
// normal: the previous single-hash shape is widened here, and the pinned
// equality below documents it. When our map is NOT spliced (upstream map
// present) its hash must not be added either, and the main hash must stay
// byte-identical. Anchor drift keeps its old semantics: flagged, CSP
// untouched, zero hashes.
func TestFixProxyHTMLCSPHashesImportMap(t *testing.T) {
	const prefix = "/__opencode/abc"
	csp := "script-src 'self' 'wasm-unsafe-eval'"

	resp := newHTMLResponse(t, fix5UpstreamPageHTML)
	resp.Header.Set("Content-Security-Policy", csp)
	if missing := fixProxyHTML(resp, prefix, `<base href="`+prefix+`/">`, "/tmp/wt"); missing {
		t.Fatal("anchor present but reported missing")
	}
	got := resp.Header.Get("Content-Security-Policy")
	body := readBody(t, resp)

	maps, _ := fix5ExtractMaps(t, body)
	if len(maps) != 1 {
		t.Fatalf("no import map to hash:\n%s", body)
	}
	hm := sha256.Sum256([]byte(maps[0]))
	wantMap := "'sha256-" + base64.StdEncoding.EncodeToString(hm[:]) + "'"
	sm := regexp.MustCompile(fix5MainScriptRE).FindStringSubmatch(body)
	if sm == nil {
		t.Fatalf("main inject script missing from body:\n%s", body)
	}
	hj := sha256.Sum256([]byte(sm[1]))
	wantMain := "'sha256-" + base64.StdEncoding.EncodeToString(hj[:]) + "'"
	if want := csp + " " + wantMain + " " + wantMap; got != want {
		t.Fatalf("CSP must append main-hash then map-hash right after the anchor:\n got %s\nwant %s", got, want)
	}

	// Un-spliced map → no stranded hash; main hash unchanged (same bytes).
	resp = newHTMLResponse(t, `<html><head><script type="importmap">{"imports":{"x":"y"}}</script></head><body></body></html>`)
	resp.Header.Set("Content-Security-Policy", csp)
	fixProxyHTML(resp, prefix, `<base href="`+prefix+`/">`, "/tmp/wt")
	got = resp.Header.Get("Content-Security-Policy")
	if n := strings.Count(got, "'sha256-"); n != 1 {
		t.Fatalf("upstream map must not gain a second hash, hashes=%d csp=%s", n, got)
	}
	if !strings.Contains(got, wantMain) {
		t.Fatalf("main inject hash must stay byte-identical when the map is skipped: %s", got)
	}

	// Anchor drift: unchanged semantics.
	resp = newHTMLResponse(t, fix5UpstreamPageHTML)
	resp.Header.Set("Content-Security-Policy", "script-src 'self'")
	if missing := fixProxyHTML(resp, prefix, `<base href="`+prefix+`/">`, "/tmp/wt"); !missing {
		t.Fatal("anchor absent but not reported missing")
	}
	if got := resp.Header.Get("Content-Security-Policy"); strings.Contains(got, "'sha256-") {
		t.Fatalf("hash appended without anchor: %q", got)
	}
}
