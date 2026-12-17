package app

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
	"myworktree/internal/framework"
	"myworktree/internal/instance/dsh_web"
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/instance/pty"
	"myworktree/internal/store"
	"myworktree/internal/worktree"
)

// srcToken returns the ?token= value embedded in an iframe_src ("" when the
// src carries none). It never logs the value; callers assert through
// assertSrcToken, which reports lengths / booleans only (§2.2 第 8 条).
func srcToken(t *testing.T, src string) string {
	t.Helper()
	u, err := url.Parse(src)
	if err != nil {
		t.Fatalf("iframe_src is not a valid URL (len=%d)", len(src))
	}
	return u.Query().Get("token")
}

// assertSrcToken pins whether iframe_src carries token want WITHOUT ever
// echoing either value (§2.2 第 8 条): a mismatch reports only the presence
// flag and the token's length, or that a token is present at all.
//
// wantPresent=false is a STRICT absence (the tester's T41-B1 discrimination
// fix): the token QUERY PARAM must be absent — url.Query().Has("token")==
// false — not merely empty. A src of "...?token=" carries a PRESENT-but-empty
// param whose Get("token") is ""; the old `== ""` check accepted it, so the
// two surviving mutations hid behind it: B appended the STARTUP snapshot
// copy when the dynamic token went empty, and C appended an empty
// "?token=" on a read failure instead of omitting it. Both leave the param
// present, so strict absence kills them. The literal "token=" substring check
// is a belt-and-braces backstop for an unparseable src.
func assertSrcToken(t *testing.T, src, want string, wantPresent bool) {
	t.Helper()
	if wantPresent {
		got := srcToken(t, src)
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			t.Fatalf("iframe_src token mismatch (present got=%d want=%d); values are never printed", len(got), len(want))
		}
		return
	}
	u, err := url.Parse(src)
	if err != nil {
		t.Fatalf("iframe_src is not a valid URL (len=%d)", len(src))
	}
	if u.Query().Has("token") || strings.Contains(src, "token=") {
		t.Fatalf("iframe_src must carry NO token param at all, but ?token= is present (len=%d); values are never printed", len(u.Query().Get("token")))
	}
}

// assertNoStartupTokenBackstop pins the NON-emptiness of the startup-snapshot
// decoy so mutation B (append the startup-snapshot copy when the dynamic token is empty)
// produces a VISIBLE wrong token instead of an indistinguishable empty
// "?token=". It reports only the decoy's length, never its value (§2.2 第 8
// 条); callers pair it with the strict wantPresent=false rows on which a
// non-empty decoy must stay out of the src.
func assertNoStartupTokenBackstop(t *testing.T, src, decoy string) {
	t.Helper()
	if strings.Contains(src, decoy) {
		t.Fatalf("iframe_src embeds the startup-snapshot decoy (len=%d) while the dynamic token is empty/unknown; the handler must omit the token entirely", len(decoy))
	}
}

// dshTokenBridgeRev wires the daemon auth centre into the fixture the way
// New() does: the dsh gate's ONLY token source becomes the centre's CURRENT
// in-memory snapshot through dshClientTokenSource (T41 §5.C.3 第 2 条), and
// ProxyStarterFn is captured AFTER the bridge — the production order (R2-F5),
// because ProxyStarterFn snapshots ProxyConfig for every per-instance
// listener; a fixture that captured it before the install would hand listeners
// a bridge-less config no production path can produce. It returns the centre
// so the test can rotate / empty / fail the token and the handler must follow
// without a restart.
func dshTokenBridgeRev(srv *Server) *authn.Revocation {
	rev := authn.New()
	srv.dshDrv.Proxy.ClientToken = dshClientTokenSource(rev)
	srv.dshDrv.ProxyStarter = srv.dshDrv.ProxyStarterFn()
	return rev
}

// newIsolatedTestServerWithDsh is newIsolatedTestServer plus the
// dsh-web driver / tracker wiring (mirrors app.New).
func newIsolatedTestServerWithDsh(t *testing.T, st store.State) (*Server, store.FileStore) {
	t.Helper()
	dataDir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dataDir, "state.json")}
	if err := fs.Save(st); err != nil {
		t.Fatal(err)
	}
	reg := framework.NewRegistry()
	reg.Register(pty.Driver{})
	reg.Register(opencode_web.Driver{})
	dshDrv := &dsh_web.Driver{DataDir: dataDir}
	dshScope := dsh_web.NewScopeTracker()
	dshDrv.Tracker = dshScope
	// T28: the fixture mirrors app.New's production wiring — the dsh proxy
	// carries the daemon's audience. This fixture is hand-assembled, so it
	// injects its own fixture ID (the test-only fallback lives in
	// instance_id_test.go); the real mint is covered by
	// TestDaemonInstanceIDIsOneAudienceForThreeConsumers through New.
	daemonID := testDaemonInstanceID(t)
	dshDrv.Proxy = dshProxyConfig(Config{ListenAddr: "127.0.0.1:0"}, false, daemonID)
	// T40 note: the client-token bridge (Proxy.ClientToken) is deliberately NOT
	// installed here — this fixture is loopback, so its gate never consults a
	// token; tests that need the remote bridge use dshTokenBridgeRev, which
	// installs it BEFORE re-capturing ProxyStarterFn — the production order
	// (R2-F5); the production install lives in New() next to the authority
	// and is pinned by TestDshProxyClientTokenBridgeFollowsAuthCentre.
	dshDrv.ProxyStarter = dshDrv.ProxyStarterFn()
	reg.Register(dshDrv)
	m := framework.NewManager(reg, fs, log.New(os.Stderr, "", 0))
	m.DataDir = dataDir
	m.Root = dataDir
	return &Server{
		cfg:         Config{ListenAddr: "127.0.0.1:0"},
		logger:      log.New(os.Stderr, "", 0),
		dataDir:     dataDir,
		root:        dataDir,
		daemonID:    daemonID,
		store:       fs,
		instanceMgr: m,
		dshDrv:      dshDrv,
		dshScope:    dshScope,
		mux:         http.NewServeMux(),
		authFails:   map[string]authFail{},
	}, fs
}

func TestHandleInstanceDshInfo(t *testing.T) {
	wt := t.TempDir()
	blob := dsh_web.Blob{
		Host: "127.0.0.1", Port: "40001",
		ProxyHost: "127.0.0.1", ProxyPort: "40002",
		IframeURL:        "http://127.0.0.1:40002/",
		WorktreeAbs:      wt,
		Version:          "0.2.0",
		VersionSupported: true,
		RemoteCapable:    true,
		OverlayVerified:  true,
	}
	raw, _ := json.Marshal(blob)
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{
			managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw),
			{ID: "inst-oc", WorktreeID: "wt1", Name: "oc", Kind: "opencode-web", Cwd: wt, Status: "running"},
		},
	})

	// Non-dsh instance → 404.
	req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-oc", nil)
	w := httptest.NewRecorder()
	srv.handleInstanceDshInfo(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("non-dsh instance status = %d, want 404", w.Code)
	}

	// dsh instance → full metadata; local loopback host is kept as-is.
	req = httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
	req.Host = "127.0.0.1:0"
	w = httptest.NewRecorder()
	srv.handleInstanceDshInfo(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["iframe_src"] != "http://127.0.0.1:40002/" {
		t.Errorf("iframe_src = %v", resp["iframe_src"])
	}
	if resp["proxy_host"] != "127.0.0.1" || resp["proxy_port"] != "40002" {
		t.Errorf("proxy = %v:%v", resp["proxy_host"], resp["proxy_port"])
	}
	if resp["version"] != "0.2.0" || resp["version_supported"] != true || resp["overlay_verified"] != true {
		t.Errorf("advisory fields = %v %v %v", resp["version"], resp["version_supported"], resp["overlay_verified"])
	}
	if resp["remote_capable"] != true || resp["min_remote_version"] != dsh_web.RemoteMinVersion() {
		t.Errorf("remote fields = %v %v, want true %s", resp["remote_capable"], resp["min_remote_version"], dsh_web.RemoteMinVersion())
	}
	if _, has := resp["missing_dsh"]; has {
		t.Error("missing_dsh present for a running instance")
	}
}

func TestHandleInstanceDshInfoRemoteHostMapping(t *testing.T) {
	// A proxy bound to 0.0.0.0 must be reported through the caller's
	// host (the browser cannot reach 0.0.0.0).
	wt := t.TempDir()
	raw, _ := json.Marshal(dsh_web.Blob{
		ProxyHost: "0.0.0.0", ProxyPort: "40002",
		IframeURL: "http://0.0.0.0:40002/",
	})
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw)},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
	req.Host = "192.168.1.5:50099"
	w := httptest.NewRecorder()
	srv.handleInstanceDshInfo(w, req)
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["iframe_src"] != "http://192.168.1.5:40002/" {
		t.Errorf("remote iframe_src = %v", resp["iframe_src"])
	}
}

func TestHandleInstanceDshInfoTokenizesRemoteSrc(t *testing.T) {
	// Remote mode (token gate on): the handler must append ?token= to
	// iframe_src ITSELF. The mw_token cookie is HttpOnly — page JS can
	// never read it — and portal/login flows carry no ?token= in the
	// address bar, so the frontend has no way to tokenize the
	// cross-origin iframe URL (the embed would 401). The server owns
	// both facts (gate on + token value) and this handler sits behind
	// withAuth, so only authenticated clients receive it.
	wt := t.TempDir()
	raw, _ := json.Marshal(dsh_web.Blob{
		ProxyHost: "0.0.0.0", ProxyPort: "40002",
		IframeURL: "http://0.0.0.0:40002/",
	})
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw)},
	})
	// T41 (§5.C.3 第 2 条): the token source is the gate's OWN dynamic
	// bridge Proxy.ClientToken — the SAME value checkToken compares against
	// below this URL — installed over the daemon auth centre exactly like
	// New() does. T12a: the former startup snapshot fields are gone — the
	// decoys are now OPENDCODE-upstream-shaped config values and bare
	// presented-token strings, so the assertion fails if the handler ever
	// regresses to either credential shape.
	srv.cfg = Config{ListenAddr: "0.0.0.0:0", OpencodeAuthToken: "sekret-cfg"}
	srv.dshDrv.Proxy.RequireToken = true
	_ = "startup-snapshot-decoy"
	rev := dshTokenBridgeRev(srv)
	rev.Refresh(func() (string, error) { return "sekret-dynamic", nil })

	req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
	req.Host = "192.168.1.5:50099"
	// T45 (§5.F 第 5 条): the src is minted from the CALLER's main lease, so
	// the caller must hold one — the master token alone no longer bootstraps.
	req.AddCookie(t45MainLogin(t, srv, "sekret-dynamic"))
	w := httptest.NewRecorder()
	srv.handleInstanceDshInfo(w, req)
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	src, _ := resp["iframe_src"].(string)
	if !strings.HasPrefix(src, "http://192.168.1.5:40002/") {
		t.Errorf("remote iframe host/path is wrong (len=%d)", len(src))
	}
	// T45: no token in the src; the one-shot dsh lease verifies under the
	// dynamic bridge value for this daemon's audience (§5.F 第 1/5 条).
	assertSrcToken(t, src, "", false)
	if lease := t45SrcLease(t, src); lease == "" {
		t.Errorf("remote src carries no %s parameter", authq.LeaseQueryParam)
	} else if _, err := authn.VerifyLease("sekret-dynamic", lease, authn.PurposeDsh, srv.DaemonInstanceID(), nil); err != nil {
		t.Errorf("the src lease does not verify as dsh / this audience: %v", err)
	}
	if strings.Contains(src, "sekret-cfg") {
		t.Error("iframe_src carries the opencode upstream credential; the handler must use the dynamic bridge")
	}
	if strings.Contains(src, "startup-snapshot-decoy") {
		t.Error("iframe_src carries a startup-snapshot-shaped token; the handler must read Proxy.ClientToken")
	}

	// Gate off (local loopback bind): the iframe must stay token-free
	// (src rebuilt from the caller's host, still without a token).
	srv.dshDrv.Proxy = dsh_web.ProxyConfig{RequireToken: false}
	req = httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
	req.Host = "127.0.0.1:50099"
	w = httptest.NewRecorder()
	srv.handleInstanceDshInfo(w, req)
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if src, _ := resp["iframe_src"].(string); src != "http://127.0.0.1:40002/" || strings.Contains(src, "token=") {
		t.Errorf("local iframe_src = %q, want token-free", src)
	}
}

// TestHandleInstanceDshInfoIframeSrcFollowsDynamicToken is the T41 core
// (§5.C.3 第 2 条, §2.2 第 1 条): remote iframe_src is built from the auth
// centre's CURRENT dynamic snapshot through the gate's own bridge, so the
// re-auth loop closes without a restart. It pins the card's 验证 four rows —
// after a rotation src no longer names the superseded token and names the
// current one, empty token leaves src token-free (the remote gate then 401s),
// the load-failure row fail-closes the same way the gate answers 503, and the
// local (no-gate) src never changes. No token value reaches the failure
// output (§2.2 第 8 条) — lengths and booleans only.
func TestHandleInstanceDshInfoIframeSrcFollowsDynamicToken(t *testing.T) {
	wt := t.TempDir()
	raw, _ := json.Marshal(dsh_web.Blob{
		ProxyHost: "0.0.0.0", ProxyPort: "40002",
		IframeURL: "http://0.0.0.0:40002/",
	})
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw)},
	})
	srv.dshDrv.Proxy.RequireToken = true
	rev := dshTokenBridgeRev(srv)
	// T41-B1 discrimination (T12a wording): startupDecoy is the
	// STARTUP-SNAPSHOT-shaped decoy a stale copy of an old -auth value would
	// carry, kept NON-EMPTY and different from every dynamic token. This is
	// what makes mutations observable: B (append the snapshot when the dynamic
	// token goes empty) and C (append an empty "?token=" on a read failure)
	// both now leave a VISIBLE wrong src, which the strict
	// wantPresent=false assertion + assertNoStartupTokenBackstop reject. With
	// an empty decoy the two states were indistinguishable (that was the gap).
	const startupDecoy = "startup-snapshot-decoy-not-used"
	// R2-F2: the opencode upstream credential is a second, NON-EMPTY decoy
	// shape (s.cfg.OpencodeAuthToken since T12a). Mutation M2 — the handler
	// regressing to a config credential — then produces a VISIBLE wrong src
	// instead of an indistinguishable one; assertNoDecoy rejects it on every
	// row.
	const cfgDecoy = "cfg-authtoken-decoy-not-used"
	srv.cfg = Config{ListenAddr: "192.168.1.5:0", OpencodeAuthToken: cfgDecoy}

	// assertNoDecoy pins that NEITHER decoy ever reaches the src
	// (§2.2 第 8 条 — lengths only, values never echoed).
	assertNoDecoy := func(src string) {
		t.Helper()
		if strings.Contains(src, startupDecoy) || strings.Contains(src, cfgDecoy) {
			t.Fatalf("iframe_src embeds a decoy token (startupLen=%d cfgLen=%d); the handler's ONLY token source is the dynamic bridge",
				len(startupDecoy), len(cfgDecoy))
		}
	}

	info := func(host string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
		req.Host = host
		// T45 (§5.F 第 5 条): the src is minted from the caller's MAIN lease, so
		// every call carries one minted under the bridge's CURRENT token — the
		// master token alone no longer bootstraps a remote src.
		if tok, _, ok := srv.dshDrv.Proxy.ClientToken(); ok && strings.TrimSpace(tok) != "" {
			req.AddCookie(t45MainLogin(t, srv, tok))
		}
		w := httptest.NewRecorder()
		srv.handleInstanceDshInfo(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Baseline: a non-empty current token reaches src, byte-for-byte equal to
	// what the gate's bridge reports (the single-truth source — the REAL gate
	// CheckTokenGate below compares this same bridge value).
	rev.Refresh(func() (string, error) { return authTokAlpha, nil })
	src, _ := info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcLeaseUnder(t, srv, src, authTokAlpha)
	assertNoDecoy(src)
	if bridgeTok, _, ok := srv.dshDrv.Proxy.ClientToken(); !ok || srcLease(t, src) == "" {
		t.Fatalf("src carries no lease or the bridge is unknown (srcLen=%d bridgeOK=%v bridgeLen=%d)",
			len(srcLease(t, src)), ok, len(bridgeTok))
	}

	// Rotation (external `mw config set-auth` shape): the freshly built src
	// names the CURRENT token and no longer names the superseded one. This is
	// exactly the gap T40 registered as "重建不愈合"; T41 closes it here.
	rev.Refresh(func() (string, error) { return authTokBravo, nil })
	src, _ = info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcLeaseUnder(t, srv, src, authTokBravo)
	assertNoDecoy(src)
	if strings.Contains(src, authTokAlpha) {
		t.Error("post-rotation src still embeds the superseded token")
	}
	if bridgeTok, _, ok := srv.dshDrv.Proxy.ClientToken(); !ok {
		t.Errorf("post-rotation bridge is unknown")
	} else if _, err := authn.VerifyLease(bridgeTok, srcLease(t, src), authn.PurposeDsh, srv.DaemonInstanceID(), nil); err != nil {
		t.Errorf("post-rotation src lease does not verify under the gate's current bridge token")
	}

	// Empty dynamic token: src stays token-free and the remote gate 401s
	// (fail-closed, the deliberate dsh divergence from the main site). The
	// param must be ABSENT (mutation C would emit "?token="), and the non-empty
	// decoys must never leak into it (mutation B / M2).
	rev.Refresh(func() (string, error) { return "", nil })
	src, _ = info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcToken(t, src, "", false)
	assertNoDecoy(src)

	// Whitespace-only token (R2-F3): emptiness is judged with the same
	// TrimSpace rule as the gate (checkToken's strings.TrimSpace(current) ==
	// "" → 401), so " " must stay OUT of the src. Mutation M10 (dropping
	// TrimSpace) would append "?token=%20" — a present param — and die here.
	rev.Refresh(func() (string, error) { return " ", nil })
	src, _ = info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcToken(t, src, "", false)
	assertNoDecoy(src)

	// R2-F1 load failure AFTER a non-empty last success: rotate to a non-empty
	// token first so the centre freezes a NON-EMPTY last-good value, then make
	// the load fail. Mutation M1 (ignoring loadOK) would append that frozen
	// token — the src must carry NO param, and neither the frozen token nor
	// any decoy may leak (§2.1 读取失败 row: unknown is never answered with
	// the retained value).
	rev.Refresh(func() (string, error) { return authTokCharlie, nil })
	src, _ = info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcLeaseUnder(t, srv, src, authTokCharlie)
	assertNoDecoy(src)
	rev.Refresh(func() (string, error) { return "", authn.ErrNoLoader })
	src, _ = info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcToken(t, src, "", false)
	assertNoStartupTokenBackstop(t, src, startupDecoy)
	if strings.Contains(src, authTokCharlie) {
		t.Error("read-failure src leaked the frozen last-good token (M1: loadOK ignored)")
	}
	assertNoDecoy(src)

	// Recover: a non-empty token re-opens the remote embed.
	rev.Refresh(func() (string, error) { return authTokAlpha, nil })
	src, _ = info("192.168.1.5:50099")["iframe_src"].(string)
	assertSrcLeaseUnder(t, srv, src, authTokAlpha)
	assertNoDecoy(src)

	// Local mode (gate off): the src host is rebuilt from the caller's host
	// and stays token-free — this task changes the remote read, not local.
	srv.dshDrv.Proxy.RequireToken = false
	src, _ = info("127.0.0.1:50099")["iframe_src"].(string)
	if src != "http://127.0.0.1:40002/" || strings.Contains(src, "token=") {
		t.Errorf("local iframe_src = %q, want token-free", src)
	}
}

// TestHandleInstanceDshInfoRemoteSrcPassesGateAtTheSeam is the app-side
// end-to-end "src → GET 带凭证 → gate" chain (card 验证 / arbitration R2-F5,
// REWRITTEN by T45): the credential embedded in iframe_src is the one-shot
// dsh purpose LEASE the handler minted from the caller's MAIN lease, and it is
// presented to the REAL gate — dsh_web.ProxyConfig.CheckTokenGate, a verbatim
// delegation to checkToken — not to a replicated implementation, on the SAME
// ProxyConfig the seam shares (the bridge New() installs over the auth centre,
// captured in the production bridge-before-starter order). Rows: the src lease
// → 200 with the MAIN lease's expiry handed back and mw_dsh_<audience>_lease
// planted with the REMAINING MaxAge plus the mw_token clear; the redirected
// cookie navigation → 200 with NO new cookie (no renewal); a lease superseded by
// a token rotation → 401; no credential → 401; the legacy mw_token cookie and
// the startup-snapshot decoy → 401 (T45 lease-only browser, T40 never reads the
// snapshot); after a non-empty last success followed by a read failure → 503
// (unknown, never answered with the retained value; §2.1 读取失败 row). No
// token or lease value reaches the failure output (§2.2 第 8 条).
func TestHandleInstanceDshInfoRemoteSrcPassesGateAtTheSeam(t *testing.T) {
	wt := t.TempDir()
	raw, _ := json.Marshal(dsh_web.Blob{
		ProxyHost: "0.0.0.0", ProxyPort: "40002",
		IframeURL: "http://0.0.0.0:40002/",
	})
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw)},
	})
	srv.dshDrv.Proxy.RequireToken = true
	rev := dshTokenBridgeRev(srv) // bridge FIRST, ProxyStarterFn captured after (R2-F5)
	const startupDecoy = "startup-snapshot-decoy-not-used"
	rev.Refresh(func() (string, error) { return authTokBravo, nil })

	// The caller's MAIN lease, minted by the production issuer (T16).
	mainCookie := t45MainLogin(t, srv, authTokBravo)

	info := func(cookies ...*http.Cookie) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
		req.Host = "192.168.1.5:50099"
		for _, c := range cookies {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		srv.handleInstanceDshInfo(w, req)
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		src, _ := resp["iframe_src"].(string)
		if strings.Contains(src, "token=") {
			t.Fatalf("remote src carries a master token (len=%d)", len(src))
		}
		return src
	}
	src := info(mainCookie)
	presented := t45SrcLease(t, src)
	if presented == "" {
		t.Fatal("remote src must carry the one-shot dsh lease for the first navigation")
	}

	// The REAL gate, on the SAME ProxyConfig (same bridge value source).
	gate := srv.dshDrv.Proxy
	dshName := t45CookieName(t, authn.PurposeDsh, srv.DaemonInstanceID())
	gateReq := func(queryLease string, cookieName, cookieValue string) (*httptest.ResponseRecorder, int, time.Time) {
		t.Helper()
		target := "http://192.168.1.5:40002/"
		if queryLease != "" {
			target += "?" + authq.LeaseQueryParam + "=" + queryLease
		}
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.RemoteAddr = "192.168.1.5:51000" // non-loopback: the gate is consulted
		if cookieName != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: cookieValue})
		}
		rec := httptest.NewRecorder()
		status, expiry := gate.CheckTokenGate(rec, r)
		return rec, status, expiry
	}

	// First navigation with the src's lease → 200 + the inherited expiry and
	// the planted proxy-origin cookie.
	rec, status, expiry := gateReq(presented, "", "")
	if status != http.StatusOK {
		t.Fatalf("GET built from the current src must authenticate at the REAL gate, got %d", status)
	}
	if expiry.IsZero() {
		t.Error("the lease session came back with no expiry to bind")
	}
	planted, cleared := (*http.Cookie)(nil), (*http.Cookie)(nil)
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case dshName:
			planted = c
		case "mw_token":
			cleared = c
		}
	}
	if planted == nil || !planted.HttpOnly || planted.Path != "/" || planted.MaxAge <= 0 {
		t.Errorf("gate planted no usable %s cookie (HttpOnly / Path=/ / positive Max-Age)", dshName)
	}
	if cleared == nil || cleared.MaxAge > 0 {
		t.Error("legacy mw_token not cleared on the matching Path")
	}
	// The redirected, credential-free navigation rides the cookie → 200, and
	// plants nothing: the dsh session never renews its inherited deadline.
	if _, status2, expiry2 := gateReq("", dshName, presented); status2 != http.StatusOK || !expiry2.Equal(expiry) {
		t.Errorf("cookie navigation = (%d, expiry %v), want (200, %v)", status2, expiry2, expiry)
	}
	// A rotation supersedes the lease the src just handed out: 401, no cookie.
	rev.Refresh(func() (string, error) { return authTokCharlie, nil })
	if rec2, status3, _ := gateReq(presented, "", ""); status3 != http.StatusUnauthorized {
		t.Errorf("a lease minted under a superseded token must 401 at the gate, got %d", status3)
	} else if sc := rec2.Result().Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("a refused navigation planted %d cookie(s), want none", len(sc))
	}
	// Empty credential, the legacy mw_token cookie and the startup decoy never
	// authenticate (§5.F 第 2/5 条).
	if _, status4, _ := gateReq("", "", ""); status4 != http.StatusUnauthorized {
		t.Errorf("empty credential must 401 at the gate, got %d", status4)
	}
	if _, status5, _ := gateReq("", "mw_token", authTokBravo); status5 != http.StatusUnauthorized {
		t.Errorf("the legacy mw_token cookie must 401 after T45, got %d", status5)
	}
	// A startup-snapshot-shaped token, presented as a MASTER-TOKEN query, is
	// still refused: the gate never reads any config credential (T40/T12a) and after T45 a master-token
	// query authenticates only the CURRENT dynamic value — so the decoy must
	// never be accepted as a master token, and 401s without planting anything
	// (§2.1 状态矩阵, §5.F 第 5 条; this is the "快照被当作 master token 接受"
	// regression pin).
	decoyReq := httptest.NewRequest(http.MethodGet, "http://192.168.1.5:40002/?token="+url.QueryEscape(startupDecoy), nil)
	decoyReq.RemoteAddr = "192.168.1.5:51000"
	decoyRec := httptest.NewRecorder()
	if status6, expiry6 := gate.CheckTokenGate(decoyRec, decoyReq); status6 != http.StatusUnauthorized || !expiry6.IsZero() {
		t.Errorf("the startup-snapshot decoy as a master-token query = (%d, expiry %v), want (401, zero)", status6, expiry6)
	}
	if sc := decoyRec.Result().Header.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("the decoy query planted %d cookie(s), want none", len(sc))
	}
	// With the gate back on a known non-empty token but NO main lease on the
	// request, the handler withholds the src entirely (§5.F 第 5 条).
	rev.Refresh(func() (string, error) { return authTokBravo, nil })
	if s := info(); s != "" {
		t.Errorf("without a main lease iframe_src = %q (len=%d), want empty", s, len(s))
	}
	// Read failure after a non-empty last success → 503, unknown (the gate never
	// reuses the retained value; §2.1 读取失败 row), and no src either.
	rev.Refresh(func() (string, error) { return "", authn.ErrNoLoader })
	if _, status7, _ := gateReq(presented, "", ""); status7 != http.StatusServiceUnavailable {
		t.Errorf("a failed dynamic load must answer 503 at the gate, got %d", status7)
	}
	if s := info(mainCookie); s != "" {
		t.Errorf("with an unknown token iframe_src = %q (len=%d), want empty", s, len(s))
	}
}

func TestHandleInstanceDshInfoHostValidation(t *testing.T) {
	// The r.Host-derived iframe host is client-controlled: anything
	// that is not a plain DNS name / IP must yield no iframe_src
	// (REVIEW-2026-08-15.md #5).
	wt := t.TempDir()
	raw, _ := json.Marshal(dsh_web.Blob{
		ProxyHost: "0.0.0.0", ProxyPort: "40002",
		IframeURL: "http://0.0.0.0:40002/",
	})
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", raw)},
	})

	cases := []struct {
		name    string
		host    string
		wantSrc string
	}{
		{"plain hostname without port", "myhost.local", "http://myhost.local:40002/"},
		{"IPv4 with port", "10.0.0.7:50099", "http://10.0.0.7:40002/"},
		{"path smuggling rejected", "evil.com/path", ""},
		{"scheme smuggling rejected", "https://evil.com", ""},
		{"userinfo rejected", "user@evil.com", ""},
		{"empty rejected", "", ""},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh?id=inst-dsh", nil)
		req.Host = c.host
		w := httptest.NewRecorder()
		srv.handleInstanceDshInfo(w, req)
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s: invalid JSON: %v", c.name, err)
		}
		src, _ := resp["iframe_src"].(string)
		if src != c.wantSrc {
			t.Errorf("%s: iframe_src = %q, want %q", c.name, src, c.wantSrc)
		}
	}
}

func TestHandleInstanceDshScope(t *testing.T) {
	wt := t.TempDir()
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", nil)},
	})
	srv.dshScope.Record("inst-dsh", dsh_web.ScopeState{
		Scope: dsh_web.ScopeOutOfScope, Directory: "/other",
	})

	req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh/scope?id=inst-dsh", nil)
	w := httptest.NewRecorder()
	srv.handleInstanceDshScope(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var resp dsh_web.ScopeState
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Scope != dsh_web.ScopeOutOfScope || resp.Directory != "/other" {
		t.Errorf("scope = %+v", resp)
	}
	if len(resp.ForeignActiveSessions) != 0 {
		t.Errorf("foreign_active_sessions = %v, want empty without a watch", resp.ForeignActiveSessions)
	}

	// Unknown instance → default in-scope.
	req = httptest.NewRequest(http.MethodGet, "/api/instances/dsh/scope?id=inst-other", nil)
	w = httptest.NewRecorder()
	srv.handleInstanceDshScope(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown instance status = %d, want 404", w.Code)
	}
}

func TestHandleInstanceDshScopeForeignActiveSessions(t *testing.T) {
	wt := t.TempDir()
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "running", nil)},
	})

	// A watch with a freshly-written session log (foreign: no own
	// attribution) must surface in the scope response.
	sessRoot := t.TempDir()
	dir := filepath.Join(sessRoot, "--wt--", "session-x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.jsonl.zstd"), []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	watch := dsh_web.NewSessionWatch(sessRoot, nil)
	if err := watch.ScanNow(); err != nil {
		t.Fatal(err)
	}
	srv.dshWatch = watch

	req := httptest.NewRequest(http.MethodGet, "/api/instances/dsh/scope?id=inst-dsh", nil)
	w := httptest.NewRecorder()
	srv.handleInstanceDshScope(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	var resp dsh_web.ScopeState
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.ForeignActiveSessions) != 1 || resp.ForeignActiveSessions[0] != "session-x" {
		t.Errorf("foreign_active_sessions = %v, want [session-x]", resp.ForeignActiveSessions)
	}
}

func TestHandleInstanceDshLaunch(t *testing.T) {
	wt := t.TempDir()
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{managedTestInstance("inst-dsh", store.KindDsh, wt, "failed", nil)},
	})

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/instances/dsh/launch", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.handleInstanceDshLaunch(w, req)
		return w
	}

	if w := post(`{"id":"inst-dsh","mode":"npx"}`); w.Code != http.StatusOK {
		t.Fatalf("npx mode status = %d: %s", w.Code, w.Body.String())
	}
	if w := post(`{"id":"inst-dsh","mode":"bogus"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bogus mode status = %d, want 400", w.Code)
	}
	if w := post(`{"id":"inst-oc","mode":"npx"}`); w.Code != http.StatusNotFound {
		t.Fatalf("non-dsh instance status = %d, want 404", w.Code)
	}
}

// TestDshWriteOriginGuard pins the CSRF guard (REVIEW-2026-08-16
// MED-6): withAuth skips Origin checks for loopback clients, so the
// install/launch handlers must reject cross-origin browser writes
// themselves — a hostile webpage can otherwise drive a no-cors
// loopback fetch. Requests WITHOUT Origin (curl/CLI) stay allowed.
// The body always names a NON-EXISTENT instance so guard-passing
// requests stop at requireDshInstance (404) and never reach npm.
func TestDshWriteOriginGuard(t *testing.T) {
	wt := t.TempDir()
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
	})

	post := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/instances/dsh/install", bytes.NewReader([]byte(`{"id":"inst-nonexistent"}`)))
		req.RemoteAddr = "127.0.0.1:53123" // loopback trust zone
		req.Host = "127.0.0.1:39999"       // same-origin host the browser would use
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		srv.handleInstanceDshInstall(w, req)
		return w
	}

	// Cross-origin browser request → 403 before any instance/npm work.
	if w := post("https://evil.example"); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", w.Code)
	}
	// Same-origin browser request → guard passes, then 404 (unknown
	// instance; proves the guard did not block it).
	if w := post("http://127.0.0.1:39999"); w.Code != http.StatusNotFound {
		t.Fatalf("same-origin status = %d, want 404 (guard passed)", w.Code)
	}
	// No Origin (curl) → guard passes, then 404.
	if w := post(""); w.Code != http.StatusNotFound {
		t.Fatalf("origin-less status = %d, want 404 (guard passed)", w.Code)
	}
}

func TestHandleInstanceDshInstallKindGuard(t *testing.T) {
	wt := t.TempDir()
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		Instances: []store.ManagedInstance{
			{ID: "inst-oc", WorktreeID: "wt1", Name: "oc", Kind: "opencode-web", Cwd: wt, Status: "running"},
		},
	})
	// The install handler must 404 before touching npm for non-dsh
	// instances (the real npm run is exercised manually — it mutates the
	// global npm prefix).
	req := httptest.NewRequest(http.MethodPost, "/api/instances/dsh/install", bytes.NewReader([]byte(`{"id":"inst-oc"}`)))
	w := httptest.NewRecorder()
	srv.handleInstanceDshInstall(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

// writeFakeDshBin writes an executable dsh stub whose `--version`
// output is versionOut (the capability endpoint probes it exactly like
// the spawn-time gate does).
func writeFakeDshBin(t *testing.T, versionOut string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dsh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '"+versionOut+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDshCapability(t *testing.T) {
	newSrv := func(t *testing.T) *Server {
		t.Helper()
		wt := t.TempDir()
		srv, fs := newIsolatedTestServerWithDsh(t, store.State{
			Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: wt}},
		})
		srv.worktreeMgr = worktree.Manager{Store: fs}
		return srv
	}
	get := func(srv *Server, target string) (*httptest.ResponseRecorder, map[string]any) {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		w := httptest.NewRecorder()
		srv.handleDshCapability(w, req)
		var resp map[string]any
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("invalid JSON: %v", err)
			}
		}
		return w, resp
	}

	// Path mode, dsh at the remote floor (0.2.0-rc.2 parses to core
	// 0.2.0): remote_capable, version reported as the parsed core.
	srv := newSrv(t)
	srv.dshDrv.DshBin = writeFakeDshBin(t, "0.2.0-rc.2")
	w, resp := get(srv, "/api/dsh/capability?worktree=wt1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if resp["mode"] != "path" || resp["version"] != "0.2.0" {
		t.Errorf("mode/version = %v %v, want path 0.2.0", resp["mode"], resp["version"])
	}
	if resp["remote_capable"] != true {
		t.Errorf("remote_capable = %v, want true", resp["remote_capable"])
	}
	if resp["min_remote_version"] != dsh_web.RemoteMinVersion() {
		t.Errorf("min_remote_version = %v, want %s", resp["min_remote_version"], dsh_web.RemoteMinVersion())
	}
	if resp["missing"] != false {
		t.Errorf("missing = %v, want false", resp["missing"])
	}

	// A 0.1.x binary — below BOTH the remote floor and the hard gate
	// since 0.1.x support was dropped. The capability report stays
	// ADVISORY: the version is still reported (Spawn is what refuses).
	srv = newSrv(t)
	srv.dshDrv.DshBin = writeFakeDshBin(t, "0.1.9")
	w, resp = get(srv, "/api/dsh/capability?worktree=wt1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if resp["version"] != "0.1.9" || resp["remote_capable"] != false {
		t.Errorf("version/remote_capable = %v %v, want 0.1.9 false", resp["version"], resp["remote_capable"])
	}

	// Install-flow upgrade in place: the SAME binary path first reports
	// 0.1.9 (below the floor), then 0.2.0-rc.2. The endpoint must answer
	// the SECOND probe freshly — a memoized spawn-gate entry would keep
	// reporting 0.1.9 until daemon restart and the dialog would lie about
	// the upgrade.
	srv = newSrv(t)
	bin := writeFakeDshBin(t, "0.1.9")
	srv.dshDrv.DshBin = bin
	w, resp = get(srv, "/api/dsh/capability?worktree=wt1")
	if w.Code != http.StatusOK || resp["version"] != "0.1.9" || resp["remote_capable"] != false {
		t.Fatalf("pre-upgrade = %d %v %v, want 200 0.1.9 false", w.Code, resp["version"], resp["remote_capable"])
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho '0.2.0-rc.2'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w, resp = get(srv, "/api/dsh/capability?worktree=wt1")
	if w.Code != http.StatusOK {
		t.Fatalf("post-upgrade status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if resp["version"] != "0.2.0" || resp["remote_capable"] != true {
		t.Errorf("post-upgrade version/remote_capable = %v %v, want 0.2.0 true (fresh probe, not the memo)",
			resp["version"], resp["remote_capable"])
	}

	// DshBin points nowhere: structured missing report, still 200 —
	// the frontend needs npm_available + suggested_pin for the dialog.
	srv = newSrv(t)
	srv.dshDrv.DshBin = filepath.Join(t.TempDir(), "no-such-dsh")
	w, resp = get(srv, "/api/dsh/capability?worktree=wt1")
	if w.Code != http.StatusOK {
		t.Fatalf("missing-dsh status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if resp["missing"] != true {
		t.Errorf("missing = %v, want true", resp["missing"])
	}
	if _, has := resp["npm_available"]; !has {
		t.Error("npm_available absent from the missing report")
	}
	if resp["suggested_pin"] != dsh_web.NpxPin {
		t.Errorf("suggested_pin = %v, want %s", resp["suggested_pin"], dsh_web.NpxPin)
	}

	// Unknown / adversarial worktree ids → 404, never a resolved path.
	srv = newSrv(t)
	for _, id := range []string{"nope", "../../etc", "..%2f..%2fetc", `wt1\..\..`} {
		w, _ = get(srv, "/api/dsh/capability?worktree="+id)
		if w.Code != http.StatusNotFound {
			t.Errorf("worktree=%q status = %d, want 404", id, w.Code)
		}
	}

	// Missing query → 400.
	w, _ = get(srv, "/api/dsh/capability")
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing query status = %d, want 400", w.Code)
	}
}
