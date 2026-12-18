package app

// app_dsh_token_gate_test.go — T40 (PLAN §5.C.3 第 1 条, §2.2 第 1/4 条,
// §2.1 显式 -auth 新语义): the dsh-web reverse proxy's client-token gate is
// fed by the daemon-wide authentication centre, not by this process's startup
// token snapshot or an explicit -auth value.
//
// This is the narrow app-side half of the evidence. The dsh gate itself lives
// in internal/instance/dsh_web (proxy.go checkToken), whose own tests drive a
// stand-in bridge; what is pinned HERE is the production wiring only — that
// New() installs a bridge, that the bridge reads the centre's CURRENT
// in-memory snapshot (so a rotated / emptied / damaged per-process token file
// reaches the gate without a restart), and that the opencode upstream
// credential — the former cfg.AuthToken role, kept separate since T12a —
// never answers the gate.
//
// Every token here is synthetic. The real ~/.config/myworktree/auth/ is
// never read or written: the per-process store is pinned to a package-wide
// temp root by TestMain (AGENTS.md §8). No token value is printed on a
// mismatch — assertToken reports lengths only (§2.2 第 8 条).

import (
	"io"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestDshProxyClientTokenBridgeFollowsAuthCentre proves the bridge is live:
// it reports the auth.json value the centre last loaded successfully — never
// the -auth flag — and it tracks rotation, emptying and failure through the
// centre's snapshot with no restart and no extra file read of its own.
func TestDshProxyClientTokenBridgeFollowsAuthCentre(t *testing.T) {
	// Non-loopback listen: remote mode, so the proxy config carries the gate.
	// T12a: the explicit CLIENT token seeds the per-process file (alpha); the
	// flag-shaped authTokFlag survives only as the opencode upstream decoy,
	// which must never answer a client gate.
	out := &lockedLogBuffer{}

	srv, err := New(Config{ListenAddr: "192.168.1.5:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(out, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	t.Cleanup(srv.Shutdown)

	if !srv.dshDrv.Proxy.RequireToken {
		t.Fatal("fixture must produce a remote (require-token) dsh proxy")
	}
	src := srv.dshDrv.Proxy.ClientToken
	if src == nil {
		t.Fatal("New() must install the dsh client-token bridge from the auth centre (T40)")
	}

	tok, _, ok := src()
	if !ok {
		t.Fatal("a healthy authority must report loadOK=true to the dsh gate")
	}
	assertToken(t, tok, authTokAlpha, "the dsh gate's token is the per-process file value, not the opencode upstream credential")

	// Rotation by another process (`mw config set-auth`), observed through the
	// centre — the bridge is a live view, not a second snapshot.
	writeAuthToken(t, path, authTokBravo)
	srv.AuthnCenter().Refresh(srv.tokenLoader())
	tok, _, ok = src()
	if !ok {
		t.Fatal("loadOK must stay true after a successful reload")
	}
	assertToken(t, tok, authTokBravo, "a rotated per-process file reaches the dsh gate without a restart")

	// Empty token: the centre reports a successfully loaded EMPTY value; the
	// dsh gate turns that into 401 for non-loopback clients (pinned in
	// dsh_web's TestProxyTokenGateEmptyTokenKeepsRemoteClosed).
	writeAuthToken(t, path, "")
	srv.AuthnCenter().Refresh(srv.tokenLoader())
	tok, _, ok = src()
	if !ok {
		t.Fatal("an empty token is a successful load, so loadOK must be true")
	}
	if tok != "" {
		t.Fatalf("empty token not observed through the bridge (len=%d)", len(tok))
	}

	// Unreadable file: unknown, not empty-and-fine. loadOK=false is what makes
	// the dsh gate answer 503 for a NEW session; the retained value is the
	// last SUCCESSFULLY loaded one — the empty token from the previous step —
	// and it is carried untrusted, never used to pass anything (§2.1 读取失败
	// row: unknown freezes the state instead of inventing one).
	if err := os.WriteFile(path, []byte(`{"auth_token":`), 0o600); err != nil {
		t.Fatalf("write truncated auth.json: %v", err)
	}
	srv.AuthnCenter().Refresh(srv.tokenLoader())
	tok, _, ok = src()
	if ok {
		t.Error("a failed load must report loadOK=false so the dsh gate answers 503")
	}
	if tok != "" {
		t.Errorf("a failed load must freeze the last successful value (empty here), got len=%d", len(tok))
	}

	if len(out.String()) != 0 {
		t.Errorf("this wiring logs nothing per request; got %q", out.String())
	}
}

// TestDshProxyClientTokenBridgeSurvivesConcurrentRefreshAndReads pins the
// bridge read against the centre's own refresh path (PLAN §2.2 第 4 条): a
// rotator in the shape of an external `mw config set-auth` — file write plus
// Refresh through the centre, exactly what its single poller does — runs
// concurrently with continuous gate reads. Every read must observe a
// CONSISTENT (token, loadOK) pair: ok=true and a value the file actually held,
// never the -auth flag, never a torn or invented value. The reads and the
// state machine live in different goroutines here, so this is the test that
// fails under -race the moment the centre's Snapshot read lock is removed.
// No token value is ever reported (§2.2 第 8 条) — counts only.
func TestDshProxyClientTokenBridgeSurvivesConcurrentRefreshAndReads(t *testing.T) {
	srv, err := New(Config{ListenAddr: "192.168.1.5:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	t.Cleanup(srv.Shutdown)
	src := srv.dshDrv.Proxy.ClientToken
	if src == nil {
		t.Fatal("New() must install the dsh client-token bridge (T40)")
	}

	stop := make(chan struct{})
	var reads, bad, writes, writeErrs atomic.Int64
	var wg sync.WaitGroup

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				tok, _, ok := src()
				reads.Add(1)
				if !ok || (tok != authTokAlpha && tok != authTokBravo) {
					bad.Add(1)
				}
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		want := authTokBravo
		for {
			select {
			case <-stop:
				return
			default:
			}
			if err := os.WriteFile(path, []byte(`{"auth_token":"`+want+`"}`), 0o600); err != nil {
				writeErrs.Add(1)
			}
			srv.AuthnCenter().Refresh(srv.tokenLoader())
			writes.Add(1)
			if want == authTokBravo {
				want = authTokAlpha
			} else {
				want = authTokBravo
			}
		}
	}()

	time.Sleep(150 * time.Millisecond)
	close(stop)
	wg.Wait()

	if n := writeErrs.Load(); n != 0 {
		t.Fatalf("%d rotation writes failed", n)
	}
	r, w := reads.Load(), writes.Load()
	if r == 0 || w == 0 {
		t.Fatalf("no overlap between gate reads and rotations (reads=%d writes=%d)", r, w)
	}
	if n := bad.Load(); n != 0 {
		t.Errorf("%d/%d bridge reads observed an inconsistent (token,loadOK) state", n, r)
	}
}

// TestDshClientTokenSourceWithoutAuthorityPinsNilBridge proves the
// fail-closed shape of the injection seam: no authority, no bridge — so the
// gate reports UNKNOWN (503) instead of falling back to the ProxyConfig
// startup snapshot it no longer reads.
func TestDshClientTokenSourceWithoutAuthorityPinsNilBridge(t *testing.T) {
	if got := dshClientTokenSource(nil); got != nil {
		t.Error("dshClientTokenSource(nil) must hand back a nil bridge, not a fallback")
	}
}
