package app

// portal_bridge_test.go — T50-B1: portalConfig hands the Portal the SAME
// client-token bridge the dsh gate got in T40 (dshClientTokenSource) over the
// SAME centre handle (Server.authRev), so portal login and every protected
// route answer from the daemon-wide live snapshot — no startup copy, no
// second cache (PLAN §5.C.4 第 1 条, §2.2 第 1/2/4 条). What the Portal does
// with each bridge answer (503 for nil bridge / loadOK=false, exact compare
// otherwise) is pinned inside the portal package by portal_shared_token_test.go;
// THIS file pins only the app-side wiring: same function, same centre, live
// through rotation and load failure, and nil authority ⇒ nil bridge.
//
// Every token here is synthetic and NEVER printed (assertToken reports lengths
// only, AGENTS.md §9); the per-process token store is pinned to TestMain's
// temp root, so the real ~/.config/myworktree is neither read nor written
// (AGENTS.md §8).

import (
	"io"
	"log"
	"os"
	"regexp"
	"testing"

	"myworktree/internal/portal"
)

// Synthetic, distinct values with distinct lengths for the token-free report.
const (
	t50BridgeAlpha = "t50-bridge-alpha-aaaa"     // len 21
	t50BridgeBravo = "t50-bridge-bravo-bbbbbbb"  // len 25
	t50BridgeFlag  = "t50-retained-auth-flag-cc" // len 27 — the RETAINED-UNUSED decoy
)

// TestPortalConfigClientTokenSharesTheDshAuthCentre is the integration half
// of T50-B1 on a REAL Server built by the production constructor: both
// gates' bridges are installed by newServerWithMint itself (dsh at the T40
// injection point, portal via portalConfig), so equality of their answers
// across three states — baseline, external rotation without any restart, and
// a failed load — can only come from one shared in-memory source. The
// portal-side status of each state (200/503/…) is pinned by
// portal_shared_token_test.go against the identical bridge shape.
func TestPortalConfigClientTokenSharesTheDshAuthCentre(t *testing.T) {
	id := testDaemonInstanceID(t)
	logger := log.New(io.Discard, "", 0)
	// T12a: the client token seeds the per-process file (alpha, written by
	// New under TestMain's temp root); the flag-shaped value survives only as
	// the opencode upstream decoy, which no gate may ever answer with.
	srv, err := newServerWithMint(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: t50BridgeAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: t50BridgeFlag}, logger, func() (string, error) {
		return id, nil
	})
	if err != nil {
		t.Fatalf("newServerWithMint: %v", err)
	}
	path := processAuthPathOfTest(t, id)
	t.Cleanup(srv.Shutdown)

	pcfg, err := srv.portalConfig(54321)
	if err != nil {
		t.Fatalf("portalConfig: %v", err)
	}
	if pcfg.ClientToken == nil {
		t.Fatal("portalConfig handed the Portal a nil ClientToken bridge while the daemon has an auth centre")
	}
	portalBridge := pcfg.ClientToken
	dshBridge := srv.dshDrv.Proxy.ClientToken
	if dshBridge == nil {
		t.Fatal("dsh gate lost its T40 bridge — the comparison below would prove nothing")
	}

	// Baseline: one snapshot answers both gates, and it is the per-process
	// token file value — not the opencode upstream credential.
	pTok, pGen, pOK := portalBridge()
	dTok, dGen, dOK := dshBridge()
	snap := srv.authRev.Snapshot()
	if !pOK || !dOK {
		t.Fatalf("baseline must be loaded: portal loadOK=%v dsh loadOK=%v", pOK, dOK)
	}
	assertToken(t, pTok, snap.Token, "portal bridge token vs centre snapshot")
	assertToken(t, dTok, snap.Token, "dsh bridge token vs centre snapshot")
	assertToken(t, pTok, t50BridgeAlpha, "baseline bridge token")
	if pGen != snap.AuthGen || dGen != snap.AuthGen {
		t.Fatalf("generations diverge: portal=%d dsh=%d centre=%d", pGen, dGen, snap.AuthGen)
	}
	if pTok == t50BridgeFlag {
		t.Fatal("portal bridge answers the opencode upstream credential, not the centre")
	}

	// External rotation (a sibling `mw config set-auth` rewriting THIS
	// process's token file) then one
	// centre Refresh — what the single poller does — and BOTH gates follow
	// WITHOUT any restart or re-assembly of portalConfig. This is the datum
	// that makes the Portal's login/protected surface follow the new token.
	writeAuthToken(t, path, t50BridgeBravo)
	res := srv.authRev.Refresh(srv.tokenLoader())
	if !res.Bumped {
		t.Fatal("rotation did not bump authGen — the fixture proved nothing")
	}
	pTok2, pGen2, pOK2 := portalBridge()
	dTok2, dGen2, dOK2 := dshBridge()
	if !pOK2 || !dOK2 {
		t.Fatalf("post-rotation loadOK: portal=%v dsh=%v", pOK2, dOK2)
	}
	assertToken(t, pTok2, t50BridgeBravo, "portal token after rotation (no restart)")
	assertToken(t, dTok2, t50BridgeBravo, "dsh token after rotation (no restart)")
	if pGen2 != dGen2 || pGen2 != res.Gen {
		t.Fatalf("post-rotation generations diverge: portal=%d dsh=%d centre=%d", pGen2, dGen2, res.Gen)
	}
	if pTok2 == t50BridgeFlag || pTok2 == pTok {
		t.Fatal("portal bridge still answers the old or upstream value after rotation")
	}

	// Failed load: the token becomes UNKNOWN on both gates AT THE SAME TIME —
	// the portal answers 503 (pinned by portal.go checkAuthStatus/handleAuth
	// and portal_shared_token_test.go), never 401 and never the retained
	// value. loadOK is the only datum the gates need for that row.
	failed := srv.authRev.Refresh(func() (string, error) { return "", errAuthLoaderInjected })
	if failed.OK {
		t.Fatal("injected loader failure reported OK")
	}
	_, pGen3, pOK3 := portalBridge()
	_, dGen3, dOK3 := dshBridge()
	if pOK3 || dOK3 {
		t.Fatalf("failed load must report loadOK=false on both gates: portal=%v dsh=%v", pOK3, dOK3)
	}
	if pGen3 != dGen3 {
		t.Fatalf("failed load must not move generations apart: portal=%d dsh=%d", pGen3, dGen3)
	}
}

// TestPortalConfigWithoutAuthorityYieldsNilBridge pins the fail-closed input:
// a Server assembled without the centre (the bare-fixture shape used across
// this package) hands the Portal a nil bridge — dshClientTokenSource is nil
// in, nil out — and Portal.New accepts that config precisely because the
// gate turns the nil into 503 on login and every protected route
// (portal.go checkAuthStatus/handleAuth, T50 §2.1 状态矩阵 unknown 行; the
// 503 statuses themselves are pinned by portal_shared_token_test.go). No
// Server.Start and no port: nothing is served here.
func TestPortalConfigWithoutAuthorityYieldsNilBridge(t *testing.T) {
	srv := &Server{
		cfg:      Config{PortalPort: 12345},
		logger:   log.New(io.Discard, "", 0),
		root:     t.TempDir(),
		daemonID: testDaemonInstanceID(t),
	}
	pcfg, err := srv.portalConfig(54321)
	if err != nil {
		t.Fatalf("portalConfig: %v", err)
	}
	if pcfg.ClientToken != nil {
		t.Fatal("nil authRev must produce a nil ClientToken bridge (fail closed), not a fallback token source")
	}
	if _, err := portal.New(pcfg); err != nil {
		t.Fatalf("portal.New must accept the nil bridge it fail-closes on: %v", err)
	}
}

// TestPortalConfigWiresTheSharedBridgeVerbatim is the cheap structural lock:
// the production wiring literally reads dshClientTokenSource(s.authRev) —
// the SAME function object the dsh gate uses over the SAME centre field, not
// a look-alike closure. A behavioural copy pasted into portalConfig would
// pass every runtime assertion above for one process's lifetime; this scan
// is what makes "同源" a fact about the code, not just about the run.
func TestPortalConfigWiresTheSharedBridgeVerbatim(t *testing.T) {
	src, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	pin := regexp.MustCompile(`(?s)func \(s \*Server\) portalConfig.*?ClientToken:\s*dshClientTokenSource\(s\.authRev\)`)
	if !pin.Match(src) {
		t.Fatal("portalConfig does not wire ClientToken: dshClientTokenSource(s.authRev) verbatim")
	}
}
