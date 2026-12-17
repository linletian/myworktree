package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/store"
)

// T32 (PLAN §5.C.2 第 1/2 条): the opencode-web reverse proxy gets its
// revocation view ONLY through the bridge internal/app installs at mount time.
// These two tests pin the two halves of that seam and nothing else:
//
//   ① the resolver mirrors the request's own auth context — nothing more, so a
//     bound request reaches the proxy with the SAME channel and the SAME lease
//     fields the T14/T19 bind published, and an unbound one with a zero
//     ProxyAuth (transparent path);
//   ② the mount step installs it, and a revocation of the generation a live
//     proxied stream is bound at ends that stream over a real socket.

// TestOpenCodeProxyAuthBridgeMirrorsRequestAuthContext pins ① as a pure read:
// no socket, no proxy. A bound request must hand the proxy the very channel the
// ledger owns plus the exact lease context of that bind; an unbound request must
// hand it the zero value.
func TestOpenCodeProxyAuthBridgeMirrorsRequestAuthContext(t *testing.T) {
	srv := newAuthLifecycleServer(t)
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline auth initialise: ok=%v", res.OK)
	}
	gen := srv.AuthnCenter().Snapshot().AuthGen

	expiry := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	ac := AuthContext{
		CookieSession: true,
		Purpose:       authn.PurposeMain,
		Audience:      "aud-t32",
		Expiry:        expiry,
	}
	req := remoteRequest(http.MethodGet, "/__opencode/inst1/events", authTokAlpha)
	bound, err := srv.authBindRemoteRequestContext(req, gen, ac)
	if err != nil {
		t.Fatalf("bind at gen %d: %v", gen, err)
	}
	t.Cleanup(func() { srv.authUnbindRequest(bound) })

	got := opencodeProxyAuth(bound)
	if got.RevokeNotify == nil {
		t.Fatal("a bound request must hand the proxy a live revoke channel")
	}
	if got.RevokeNotify != AuthRevokeNotify(bound) {
		t.Fatal("the proxy channel must BE the ledger's channel, not a copy of it")
	}
	if got.RevokeNotify == bound.Context().Done() {
		t.Fatal("the revoke channel must stay distinguishable from r.Context().Done()")
	}
	want, ok := AuthRequestContext(bound)
	if !ok || got.Purpose != string(want.Purpose) || got.Audience != want.Audience || !got.Expiry.Equal(want.Expiry) {
		t.Fatalf("proxy view %+v must mirror the request auth context %+v (ok=%v)", got, want, ok)
	}

	// The authority's revoke button reaches the channel the proxy holds.
	if res := srv.AuthnCenter().Refresh(func() (string, error) { return authTokBravo, nil }); !res.Bumped {
		t.Fatalf("the rotation must bump authGen: ok=%v gen=%d", res.OK, res.Gen)
	}
	select {
	case <-got.RevokeNotify:
	case <-time.After(2 * time.Second):
		t.Fatal("revocation must close the channel the proxy holds")
	}

	// Unbound (loopback bypass / never gated): the ZERO ProxyAuth, i.e. the
	// transparent pre-T32 path.
	if z := opencodeProxyAuth(httptest.NewRequest(http.MethodGet, "/__opencode/inst1/events", nil)); z.RevokeNotify != nil || z.Purpose != "" || z.Audience != "" || !z.Expiry.IsZero() {
		t.Fatalf("an unbound request must yield the zero ProxyAuth, got %+v", z)
	}
}

// TestOpenCodeProxyBridgeMountRevokesProxiedStream pins ② end to end: the
// bridge goes in at registerAPIs — the same mount call New() makes — and a
// revocation of the bound generation ends a live proxied SSE stream on a real
// socket. The bridge-off control in the same test proves the assertion is not
// vacuous: without the bridge the same revocation ends nothing.
func TestOpenCodeProxyBridgeMountRevokesProxiedStream(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		f, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			fmt.Fprintf(w, "data: tick-%d\n\n", i)
			f.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-tick.C:
			}
		}
	}))
	defer up.Close()
	host, port, err := net.SplitHostPort(up.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(opencode_web.Blob{Host: host, Port: port, WorktreeAbs: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}

	srv, _ := newIsolatedTestServer(t, store.State{
		Instances: []store.ManagedInstance{{ID: "inst1", Kind: "opencode-web", Status: "running", KindBlob: blob}},
	})
	srv.opencodeAuthToken = "t32-upstream-secret"
	srv.ocScope = opencode_web.NewScopeTracker()
	srv.authRev = authn.New()
	srv.authLoader = func() (string, error) { return authTokAlpha, nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline auth initialise: ok=%v", res.OK)
	}
	// The bridge starts absent, so a live bridge after this line can only come
	// from the mount step itself.
	opencode_web.SetAuthBridge(nil)
	t.Cleanup(func() { opencode_web.SetAuthBridge(nil) })
	srv.registerAPIs(srv.mux)

	// The production bind path over a real listener, so the request the proxy
	// sees is bound to the current generation exactly like withAuth's.
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.authBindAndServeRemote(w, r, srv.AuthnCenter().Snapshot().AuthGen, srv.mux)
	}))
	defer front.Close()

	// rotate is the authority's revoke button: a token rotation bumps authGen
	// and revokes every connection bound at the previous generation.
	rotate := func(t *testing.T, tok, label string) {
		t.Helper()
		if res := srv.AuthnCenter().Refresh(func() (string, error) { return tok, nil }); !res.Bumped {
			t.Fatalf("%s: the rotation must bump authGen: ok=%v gen=%d", label, res.OK, res.Gen)
		}
	}

	// openStream dials a bound SSE request and waits for the first frame, so
	// every round starts from a stream that is provably live.
	openStream := func(t *testing.T, label string) (net.Conn, *strings.Builder) {
		t.Helper()
		c, err := net.Dial("tcp", front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		// No t.Cleanup here: Cleanups run AFTER the test function's defers, and
		// `defer up.Close()` is one of them — an httptest.Server blocks in
		// Close while any of its connections is live, so a FAILED arm would turn
		// a clean FAIL into a 2-minute timeout. The two call sites therefore own
		// a real `defer c.Close()`, registered after `defer up.Close()` and so
		// executed first, on the failure paths included.
		if _, err := fmt.Fprintf(c, "GET /__opencode/inst1/events HTTP/1.1\r\nHost: %s\r\nAccept: text/event-stream\r\n\r\n", front.Listener.Addr().String()); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 512)
		head := &strings.Builder{}
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c.SetReadDeadline(time.Now().Add(time.Second))
			n, err := c.Read(buf)
			head.Write(buf[:n])
			if strings.Contains(head.String(), "data: tick-0") {
				break
			}
			if err != nil && !isTimeout(err) {
				break
			}
		}
		if !strings.Contains(head.String(), "200 OK") || !strings.Contains(head.String(), "data: tick-0") {
			t.Fatalf("%s: the proxy must serve the live upstream stream, got %q", label, head.String())
		}
		return c, head
	}

	// endedByRevocation is the installed arm: read ON until the socket reports a
	// real end — EOF or a connection-level error. A read that only expired its
	// deadline is not an end but the proof the stream is still alive, and a
	// single leading frame after the revoke is ordinary buffered drain, so
	// neither may be scored as a teardown.
	endedByRevocation := func(t *testing.T, label string, c net.Conn) {
		t.Helper()
		buf := make([]byte, 512)
		var drained int
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c.SetReadDeadline(deadline)
			n, err := c.Read(buf)
			drained += n
			if err == nil {
				continue
			}
			if isTimeout(err) {
				t.Fatalf("%s: stream still alive after the revocation (%d bytes drained, no end)", label, drained)
			}
			t.Logf("%s: stream ended with %v after %d bytes drained", label, err, drained)
			return
		}
		t.Fatalf("%s: stream never ended within the deadline after the revocation (%d bytes drained)", label, drained)
	}

	// stillStreaming is the control arm: NEW frames must keep arriving across
	// several ticks — one non-empty read could be a leftover buffer, a rising
	// tick marker cannot.
	stillStreaming := func(t *testing.T, label string, c net.Conn, head *strings.Builder) {
		t.Helper()
		buf := make([]byte, 512)
		last := newestTick(head.String())
		fresh := 0
		for k := 0; k < 6; k++ {
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, err := c.Read(buf)
			if err != nil {
				t.Fatalf("%s: transparent proxy lost the stream at batch %d: %v", label, k, err)
			}
			if n == 0 {
				t.Fatalf("%s: empty read at batch %d on a stream that must stay live", label, k)
			}
			if m := newestTick(string(buf[:n])); m > last {
				last, fresh = m, fresh+1
			}
		}
		if fresh < 3 {
			t.Fatalf("%s: only %d new tick markers across the control window, the stream is not verifiably live", label, fresh)
		}
		t.Logf("%s: stream stayed live, %d new tick markers up to tick-%d", label, fresh, last)
	}

	// ② the mounted bridge: revoke ends the live proxied stream.
	c, _ := openStream(t, "bridge installed")
	defer c.Close()
	rotate(t, authTokBravo, "bridge installed")
	endedByRevocation(t, "bridge installed", c)
	// Hang up as soon as the teardown is proven, rather than waiting for the
	// defer above: httptest blocks in Close until every connection is gone.
	_ = c.Close()

	// Control: the same revocation with the bridge uninstalled ends nothing —
	// the proxy stays transparent exactly as before T32, proven by NEW frames
	// arriving across several ticks rather than by one read not failing.
	opencode_web.SetAuthBridge(nil)
	defer opencode_web.SetAuthBridge(opencodeProxyAuth)
	rotate(t, authTokAlpha, "control baseline")
	c2, head2 := openStream(t, "bridge uninstalled")
	defer c2.Close()
	rotate(t, authTokBravo, "bridge uninstalled")
	stillStreaming(t, "bridge uninstalled", c2, head2)
	// The control stream is live BY DESIGN, so it is hung up here as soon as it
	// is proven live; the defer above covers the paths that never get here.
	_ = c2.Close()
}

// tickRe matches the mock upstream's frame marker.
var tickRe = regexp.MustCompile(`data: tick-(\d+)`)

// newestTick returns the highest tick marker in s, or -1 when there is none.
// The control arm compares these across reads, so only genuinely new frames
// can move it.
func newestTick(s string) int {
	best := -1
	for _, m := range tickRe.FindAllStringSubmatch(s, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > best {
			best = n
		}
	}
	return best
}

// isTimeout reports a read that merely expired its deadline: still alive, not
// ended.
func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// TestOpenCodeBridgeSuiteCarriesNoRecorder is T30 ⑩ for this file: the stream
// evidence here must come from a real socket. The check walks the file and
// identifies the callee by IMPORT PATH plus SYMBOL NAME, so renaming the import
// (`hh "net/http/httptest"`) or dot-importing it cannot slip a recorder past
// it — a recorder cannot carry a revoked stream, a hijack or a stalled write.
func TestOpenCodeBridgeSuiteCarriesNoRecorder(t *testing.T) {
	const name = "opencode_auth_bridge_test.go"
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	locals := map[string]bool{}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if path != "net/http/httptest" {
			continue
		}
		if imp.Name != nil {
			locals[imp.Name.Name] = true
		} else {
			locals["httptest"] = true
		}
	}
	var hits, realTCPCalls int
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || !locals[id.Name] {
			return true
		}
		if sel.Sel.Name == "NewRecorder" {
			hits++
		}
		if sel.Sel.Name == "NewServer" {
			realTCPCalls++
		}
		return true
	})
	if hits > 0 {
		t.Fatalf("httptest.NewRecorder is forbidden in %s (T30 ⑩): %d call sites", name, hits)
	}
	if realTCPCalls == 0 {
		t.Fatalf("%s lost its real TCP front/upstream (T30 ⑩)", name)
	}
	t.Logf("%s: 0 recorder, %d real-TCP httptest.NewServer listeners", name, realTCPCalls)
}
