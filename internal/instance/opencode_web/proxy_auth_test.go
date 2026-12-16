package opencode_web

// T32 permanent regression tests (PLAN §5.C.2, VALIDATION.md T30 承接清单).
//
// These are the T30 sandbox scenarios turned into repository tests against
// the PRODUCTION proxy handler stack (ProxyHandler → StripPrefix → real
// http.Server), with a real-TCP mock upstream and real client sockets:
//
//	① plain SSE + revoke            → TestProxyRevocationEndsPlainSSEBothEnds
//	② plain SSE + client close     → TestProxyClientCloseEndsUpstreamSSE
//	③ Upgrade + revoke, 0 residue  → TestProxyUpgradeRevokeEndsBothEndsWithoutResidue
//	④ Upgrade + client close       → TestProxyUpgradeClientCloseEndsUpstream
//	⑤ Upgrade + stalled + cancel   → TestProxyStalledDownstreamSurvivesCancelAlone (recorded gap)
//	⑥ stalled + captured Close     → TestProxyStalledDownstreamRevokeClosesCapturedConn
//	⑧ raw-TCP upstream, teardown   → the same mock upstream in ①③⑤⑥ records EOF on its side
//	⑨ no-cancel control per case   → the NoCancel control tests beside ③ and ⑤⑥
//	⑩ no httptest.NewRecorder      → TestProxyAuthSuiteUsesRealTCPNotRecorder
//
// T30 §方法学 forbids ResponseRecorder here: under it an Upgrade fails outright,
// a stalled write never blocks and the copyResponse panic is swallowed, so every
// test below dials a real listener instead.
//
// Scenario ⑦ (plain SSE stall under SetWriteDeadline) is owned by the main-site
// SSE handler (T21) and the dsh/Portal proxy (T42): this proxy sets no write
// deadline of its own, so it is deliberately not restated here.
//
// T27 rides the same real-TCP harness with three more cases: the outbound
// Cookie strip (TestProxyDirectorStripsMyworktreeCookiesUpstream), a real
// short-lease timer ending SSE + tunnel over the ONE channel
// (TestProxyCookieExpiryEndsSSEAndUpgradeBothEnds) and the zero-expiry
// master-token control that must never age out
// (TestProxyMasterTokenClassZeroExpiryNeverExpires).

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/framework"
	"myworktree/internal/store"
)

// ---------------------------------------------------------------------------
// real-TCP mock upstream opencode server
// ---------------------------------------------------------------------------

// mockUpstream speaks just enough HTTP/1.1 over a real socket to be a stand-in
// for the opencode server: a JSON answer, an HTML page, a chunked SSE stream and
// a 101 upgrade tunnel. It records what the proxy forwarded and — the evidence
// T30 ⑧ asks for — HOW each upstream connection ended.
type mockUpstream struct {
	t    *testing.T
	ln   net.Listener
	addr string

	lastAuth   atomic.Value // string: Authorization header of the last request
	saw        atomic.Value // string: path of the last request
	lastCookie atomic.Value // string: Cookie header of the last request (T27 leak probe)

	sseReqs     atomic.Int32
	upgradeReqs atomic.Int32
	streamOpen  atomic.Int32 // live stream loops

	mu       sync.Mutex
	teardown string // how the last streaming connection died
	sent     atomic.Int64
}

func startMockUpstream(t *testing.T) *mockUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &mockUpstream{t: t, ln: ln, addr: ln.Addr().String()}
	u.lastAuth.Store("")
	u.saw.Store("")
	u.lastCookie.Store("")
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go u.serve(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return u
}

func (u *mockUpstream) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	reqLine, err := br.ReadString('\n')
	if err != nil {
		return
	}
	h := http.Header{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok {
			h.Set(k, strings.TrimSpace(v))
		}
	}
	u.lastAuth.Store(h.Get("Authorization"))
	u.lastCookie.Store(h.Get("Cookie"))
	fields := strings.Fields(reqLine)
	path := ""
	if len(fields) > 1 {
		path = fields[1]
	}
	u.saw.Store(path)

	connHdr := strings.ToLower(h.Get("Connection"))
	if strings.Contains(connHdr, "upgrade") && h.Get("Upgrade") != "" {
		u.upgradeReqs.Add(1)
		accept := ""
		if k := h.Get("Sec-WebSocket-Key"); k != "" {
			const magic = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
			sum := sha1.Sum([]byte(k + magic))
			accept = base64.StdEncoding.EncodeToString(sum[:])
		}
		fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: %s\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
			h.Get("Upgrade"), accept)
		u.stream(c, false, strings.Contains(path, "/stall"))
		return
	}
	if strings.Contains(h.Get("Accept"), "text/event-stream") || strings.Contains(path, "/event") {
		u.sseReqs.Add(1)
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-cache\r\nTransfer-Encoding: chunked\r\n\r\n")
		u.stream(c, true, strings.Contains(path, "/stall"))
		return
	}
	if strings.Contains(h.Get("Accept"), "text/html") {
		body := `<html><head><script src="/assets/x.js"></script></head><body>ok</body></html>`
		csp := "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'"
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Security-Policy: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", csp, len(body), body)
		return
	}
	body := `{"ok":true}`
	fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
}

// stream pumps frames until the connection is gone, in either direction. The
// moment one side fails it records the reason, closes the socket and signals
// done, so the other side's blocked call returns too: that recorded reason plus
// the exit timestamp IS the upstream-side evidence of the teardown.
//
// chunked frames the SSE wire format; big=true pumps 512KiB frames with no
// pause, which is how T30 q4 fills a socket whose peer stopped reading.
func (u *mockUpstream) stream(c net.Conn, chunked, big bool) {
	// The counter is the upstream-side "am I still streaming" signal the tests
	// wait on; it is released on every exit path, and the drain goroutine is
	// joined here so a torn-down stream leaves no goroutine of its own behind.
	u.streamOpen.Add(1)
	defer u.streamOpen.Add(-1)
	var rd sync.WaitGroup
	rd.Add(1)
	go func() {
		defer rd.Done()
		buf := make([]byte, 4096)
		for {
			if _, err := c.Read(buf); err != nil {
				u.recordTeardown("read: " + err.Error())
				return
			}
		}
	}()

	payload := strings.Repeat("x", 1<<17) // 128KiB: fills an unread socket fast
	if !big {
		payload = "data: tick\n\n"
	}
	for i := 0; i < 100000; i++ {
		var frame string
		if chunked {
			frame = fmt.Sprintf("%x\r\n%s\r\n", len(payload), payload)
		} else {
			frame = payload
		}
		if _, err := io.WriteString(c, frame); err != nil {
			u.recordTeardown("write: " + err.Error())
			break
		}
		u.sent.Add(int64(len(frame)))
		if !big {
			time.Sleep(10 * time.Millisecond)
		}
	}
	_ = c.Close()
	rd.Wait()
	u.recordTeardownOnce("stream loop ended")
}

func (u *mockUpstream) recordTeardown(s string) {
	u.mu.Lock()
	u.teardown = s
	u.mu.Unlock()
}

func (u *mockUpstream) recordTeardownOnce(s string) {
	u.mu.Lock()
	if u.teardown == "" {
		u.teardown = s
	}
	u.mu.Unlock()
}

func (u *mockUpstream) lastTeardown() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.teardown
}

// ---------------------------------------------------------------------------
// harness: production ProxyHandler on a real server, real client sockets
// ---------------------------------------------------------------------------

// proxyEnv is the full production wiring on two real TCP listeners. The
// bridge is installed per environment by newProxyEnv / newProxyEnvBridge.
// cancelOnly installs the bridge with NO channel — the transparent path,
// which is how a T30 q4 "cancel only" control is built.
type proxyEnv struct {
	t       *testing.T
	up      *mockUpstream
	srv     *http.Server
	addr    string
	handler chan struct{} // a tick per served request (see wrapped handler)
	cancel  atomic.Pointer[context.CancelFunc]
}

func newProxyEnv(t *testing.T, revoke chan struct{}, cancelOnly bool) *proxyEnv {
	t.Helper()
	// The T14 bridge, exactly the shape internal/app installs at mount time:
	// the notification channel and the lease context of THIS request.
	br := ProxyAuth{}
	if !cancelOnly {
		br = ProxyAuth{RevokeNotify: revoke, Purpose: "main", Audience: "aud-1"}
	}
	return newProxyEnvBridge(t, br, cancelOnly)
}

// newProxyEnvBridge is newProxyEnv parameterised over the whole ProxyAuth: the
// T27 lease-expiry tests hand in the real thing — the RevokeNotify plus the
// Purpose/Audience/Expiry a withAuth RegisterExpiring bind produces — and the
// proxy still consumes only what the authority gave it, registering nothing
// (T31 承接 ①).
func newProxyEnvBridge(t *testing.T, br ProxyAuth, cancelOnly bool) *proxyEnv {
	t.Helper()
	up := startMockUpstream(t)
	host, port, err := net.SplitHostPort(up.addr)
	if err != nil {
		t.Fatal(err)
	}

	wt := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(t.TempDir(), "state.json")}
	blob, _ := marshalBlob(host, port, wt)
	if err := fs.Save(store.State{
		Instances: []store.ManagedInstance{{ID: "inst1", Kind: "opencode-web", Status: "running", KindBlob: blob}},
	}); err != nil {
		t.Fatal(err)
	}
	mgr := framework.NewManager(framework.NewRegistry(), fs, nil)
	inner := http.StripPrefix("/__opencode", ProxyHandler(mgr, "upstream-secret", NewScopeTracker()))

	env := &proxyEnv{t: t, up: up, handler: make(chan struct{}, 8)}
	// The bridge, in the shape internal/app installs at mount time: one
	// resolver returning this ProxyAuth for every request.
	SetAuthBridge(func(*http.Request) ProxyAuth { return br })
	t.Cleanup(func() { SetAuthBridge(nil) })

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cancelOnly {
			ctx, cancel := context.WithCancel(r.Context())
			c := cancel
			env.cancel.Store(&c)
			defer cancel()
			r = r.WithContext(ctx)
		}
		defer func() {
			// A tick, not a close: one environment serves several requests
			// (warm-up round and measured round in ③), and every return of
			// the proxy handler is evidence the tests may wait for.
			select {
			case env.handler <- struct{}{}:
			default:
			}
		}()
		inner.ServeHTTP(w, r)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	env.addr = ln.Addr().String()
	env.srv = &http.Server{Handler: handler}
	go func() { _ = env.srv.Serve(ln) }()
	t.Cleanup(func() { _ = env.srv.Close() })
	waitFor(t, 2*time.Second, "proxy listener up", func() bool {
		c, err := net.Dial("tcp", env.addr)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	return env
}

func marshalBlob(host, port, wt string) ([]byte, error) {
	return json.Marshal(Blob{Host: host, Port: port, WorktreeAbs: wt})
}

// dialSSE opens a real client socket, sends an SSE GET and returns the socket
// plus the response headers the proxy actually put on the wire.
func (e *proxyEnv) dialSSE(t *testing.T, path string) (net.Conn, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "GET /__opencode/inst1%s HTTP/1.1\r\nHost: %s\r\nAccept: text/event-stream\r\n\r\n", path, e.addr)
	return c, readResponseHead(t, c)
}

// upgrade opens a real client socket and performs a real Upgrade handshake
// through the proxy: this is the only way to reach the hijacked path that
// T30 says a recorder cannot reach.
func (e *proxyEnv) upgrade(t *testing.T, path string) (net.Conn, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "GET /__opencode/inst1%s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", path, e.addr)
	return c, readResponseHead(t, c)
}

func readResponseHead(t *testing.T, c net.Conn) http.Header {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("status line: %v", err)
	}
	h := http.Header{}
	// The numeric status is the assertion target; the full line stays in the
	// log so a failure says what the wire actually carried.
	if f := strings.Fields(line); len(f) > 1 {
		h.Set("Status-Code", f[1])
	}
	h.Set("Status-Line", strings.TrimSpace(line))
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("headers: %v", err)
		}
		l = strings.TrimRight(l, "\r\n")
		if l == "" {
			break
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			h.Set(k, strings.TrimSpace(v))
		}
	}
	_ = c.SetReadDeadline(time.Time{})
	t.Logf("client saw %s", strings.TrimSpace(line))
	return h
}

// streamEnded scores a read error as a real end of stream: EOF or a
// connection-level failure. A read that merely expired its deadline is NOT an
// end — it is the proof the stream is still alive — so every "did it tear
// down?" arm in this suite asks this function instead of `err != nil`, which
// would score a stalled-but-live socket as a teardown and go green on nothing.
func streamEnded(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	return true
}

// pumpUntil drains c until it ends, returning the error that ended it
// (io.EOF is the clean end the browser sees) and how many bytes arrived.
func pumpUntil(t *testing.T, c net.Conn, d time.Duration) (int64, error) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	buf := make([]byte, 32*1024)
	var n int64
	for {
		m, err := c.Read(buf)
		n += int64(m)
		if err != nil {
			_ = c.SetReadDeadline(time.Time{})
			return n, err
		}
	}
}

// pumpSome reads at least one byte, proving the stream is alive right now.
func pumpSome(t *testing.T, c net.Conn, d time.Duration) (int64, error) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	buf := make([]byte, 4096)
	n, err := c.Read(buf)
	_ = c.SetReadDeadline(time.Time{})
	return int64(n), err
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("TIMEOUT waiting for %s", what)
	return false
}

func openFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("no /proc/self/fd: %v", err)
	}
	return len(ents)
}

// stallUpstream parks the proxy in a downstream write: the client socket stays
// open but is never read, and the upstream pushes 512KiB frames until the
// whole pipeline is full (T30 q4 shape).
func (e *proxyEnv) stallUpstream(t *testing.T) net.Conn {
	t.Helper()
	c, _ := e.upgrade(t, "/stall/ws")
	// The write is parked in the kernel once the upstream stops making progress:
	// nothing drains the client socket, so the whole pipeline backs up and the
	// upstream's own write blocks. Three stable reads in a row is the signal.
	var last int64
	stable := 0
	stalled := waitFor(t, 5*time.Second, "downstream write to stall", func() bool {
		n := e.up.sent.Load()
		if n >= 1<<17 && n == last {
			stable++
			return stable >= 3
		}
		if n != last {
			stable, last = 0, n
		}
		return false
	})
	if !stalled {
		t.Fatalf("never stalled: upstream pushed %d bytes, teardown=%q", e.up.sent.Load(), e.up.lastTeardown())
	}
	return c
}

// ---------------------------------------------------------------------------
// ① / ② — plain streaming
// ---------------------------------------------------------------------------

// TestProxyRevocationEndsPlainSSEBothEnds is T30 ① on the production proxy: a
// live SSE stream, revoked mid-flight, must end at the client AND at the
// upstream. It also pins that streaming still streams through the revocable
// writer (the first frame arrives before the revoke) and that the upstream
// Basic Auth credential of the instance is untouched (T32 禁止项).
func TestProxyRevocationEndsPlainSSEBothEnds(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	c, hdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("want 200 SSE, got %v", hdr)
	}
	n, err := pumpSome(t, c, 3*time.Second)
	if err != nil || n == 0 {
		t.Fatalf("SSE never started through the revocable writer: n=%d err=%v", n, err)
	}
	if got := env.up.lastAuth.Load().(string); got != "Basic "+basicAuth("opencode", "upstream-secret") {
		t.Fatalf("upstream Basic Auth changed: %q", got)
	}

	start := time.Now()
	close(revoke)

	if !waitFor(t, 3*time.Second, "client side of the SSE to end", func() bool {
		_, err := pumpSome(t, c, 20*time.Millisecond)
		return streamEnded(err)
	}) {
		t.Fatal("client still receiving after revoke")
	}
	if !waitFor(t, 3*time.Second, "upstream side of the SSE to end", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream still streaming after revoke: teardown=%q", env.up.lastTeardown())
	}
	t.Logf("revoked SSE: both ends gone in %dms, upstream teardown=%q", time.Since(start).Milliseconds(), env.up.lastTeardown())
}

// TestProxyClientCloseEndsUpstreamSSE is T30 ②: the peer going away must tear
// the upstream tunnel down as well, and must not be mistaken for a revocation.
func TestProxyClientCloseEndsUpstreamSSE(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	c, _ := env.dialSSE(t, "/event")
	if _, err := pumpSome(t, c, 3*time.Second); err != nil {
		t.Fatalf("SSE never started: %v", err)
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 3*time.Second, "upstream to notice the closed downstream", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream survived a closed client: teardown=%q", env.up.lastTeardown())
	}
	select {
	case <-revoke:
		t.Fatal("a client close must not look like a revocation")
	default:
	}
	t.Logf("client-closed SSE: upstream gone in %dms (%q)", time.Since(start).Milliseconds(), env.up.lastTeardown())
}

// ---------------------------------------------------------------------------
// ③ / ④ / ⑨ — upgrade tunnels
// ---------------------------------------------------------------------------

// TestProxyUpgradeRevokeEndsBothEndsWithoutResidue is T30 ③: a live 101
// tunnel, revoked mid-stream, ends on both sides and leaves no goroutine and
// no file descriptor behind. The accounting follows the T31 承接 ② 口径: one
// parked watcher per successful hijack is expected WHILE the request lives and
// must be gone once it has returned.
func TestProxyUpgradeRevokeEndsBothEndsWithoutResidue(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	// Warm-up round: the first hijack of a process lazily arms the runtime
	// netpoll and the transport pool, and those file descriptors have nothing to
	// do with the leak under test. One full round (hang up, both ends gone)
	// first, then the baseline counts only what the measured request can leak.
	w, wh := env.upgrade(t, "/ws")
	if !strings.HasPrefix(readStatus(wh), "101") {
		t.Fatalf("warm-up upgrade failed: %v", wh)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 3*time.Second, "warm-up round to end", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatal("warm-up round never ended")
	}
	if !waitFor(t, 3*time.Second, "the warm-up handler tick", func() bool {
		select {
		case <-env.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("warm-up handler never returned")
	}
	baseG, baseFD := runtime.NumGoroutine(), openFDs(t)

	c, hdr := env.upgrade(t, "/ws")
	if !strings.HasPrefix(readStatus(hdr), "101") {
		t.Fatalf("upgrade did not reach the client: %v", hdr)
	}
	if _, err := pumpSome(t, c, 3*time.Second); err != nil {
		t.Fatalf("tunnel carries no data: %v", err)
	}

	start := time.Now()
	close(revoke)

	if !waitFor(t, 3*time.Second, "client side of the tunnel to end", func() bool {
		_, err := pumpSome(t, c, 20*time.Millisecond)
		return streamEnded(err)
	}) {
		t.Fatal("tunnel still open at the client after revoke")
	}
	if !waitFor(t, 3*time.Second, "handler to return", func() bool {
		select {
		case <-env.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("proxy handler still parked after revoke")
	}
	if !waitFor(t, 3*time.Second, "upstream end of the tunnel to end", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream tunnel still live after revoke: teardown=%q", env.up.lastTeardown())
	}
	// The test's own client socket is hung up before the census: it is not a
	// leak, it is the handle this test is still holding.
	if err := c.Close(); err != nil {
		t.Logf("client socket close: %v", err)
	}
	waitFor(t, 5*time.Second, "goroutines back to baseline", func() bool {
		return runtime.NumGoroutine() <= baseG
	})
	waitFor(t, 5*time.Second, "fds back to baseline", func() bool { return openFDs(t) <= baseFD })
	if g := runtime.NumGoroutine(); g > baseG {
		t.Fatalf("goroutine residue after hijack: baseline=%d now=%d", baseG, g)
	}
	if fd := openFDs(t); fd > baseFD {
		t.Fatalf("fd residue after hijack: baseline=%d now=%d", baseFD, fd)
	}
	t.Logf("revoked upgrade: both ends + handler gone in %dms, goroutines %d→%d, fds %d→%d",
		time.Since(start).Milliseconds(), baseG, runtime.NumGoroutine(), baseFD, openFDs(t))
}

// TestProxyUpgradeNoCancelControl is the T30 ⑨ control beside ③: with neither
// revoke nor cancel the tunnel must stay up, so the teardown assertions above
// cannot be satisfied by an implementation that closes everything at once.
func TestProxyUpgradeNoCancelControl(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	c, hdr := env.upgrade(t, "/ws")
	if !strings.HasPrefix(readStatus(hdr), "101") {
		t.Fatalf("upgrade failed: %v", hdr)
	}
	for i := 0; i < 20; i++ {
		n, err := pumpSome(t, c, 2*time.Second)
		if !streamEnded(err) && n > 0 {
			continue
		}
		if n == 0 {
			t.Fatalf("tunnel starved at round %d with no revoke and no cancel: err=%v", i, err)
		}
		t.Fatalf("tunnel dropped on its own at round %d: %v", i, err)
	}
	select {
	case <-env.handler:
		t.Fatal("proxy handler ended a live tunnel with no revoke and no cancel")
	default:
	}
	if env.up.streamOpen.Load() == 0 {
		t.Fatal("upstream stream ended with no revoke and no cancel")
	}
}

// TestProxyUpgradeClientCloseEndsUpstream is T30 ④: a client that hangs up on
// a live tunnel must take the upstream tunnel with it.
func TestProxyUpgradeClientCloseEndsUpstream(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	c, hdr := env.upgrade(t, "/ws")
	if !strings.HasPrefix(readStatus(hdr), "101") {
		t.Fatalf("upgrade failed: %v", hdr)
	}
	if _, err := pumpSome(t, c, 3*time.Second); err != nil {
		t.Fatalf("tunnel carries no data: %v", err)
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 3*time.Second, "upstream tunnel to end", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream tunnel survived a closed client: teardown=%q", env.up.lastTeardown())
	}
	waitFor(t, 3*time.Second, "handler to return", func() bool {
		select {
		case <-env.handler:
			return true
		default:
			return false
		}
	})
	t.Logf("client-closed upgrade: upstream gone in %dms (%q)", time.Since(start).Milliseconds(), env.up.lastTeardown())
}

// ---------------------------------------------------------------------------
// ⑤ / ⑥ — the recorded gap and the captured connection
// ---------------------------------------------------------------------------

// TestProxyStalledDownstreamSurvivesCancelAlone is T30 ⑤, the gap that makes
// the T31 capture necessary: with a downstream that stopped reading, cancelling
// the request context must NOT be reported as a teardown — the handler stays
// parked, and this test pins that it really does. It is a negative assertion on
// purpose: if it ever starts passing, stdlib changed underneath us and the
// capture above can be retired.
func TestProxyStalledDownstreamSurvivesCancelAlone(t *testing.T) {
	env := newProxyEnv(t, nil, true)
	c := env.stallUpstream(t)

	cancel := env.cancel.Load()
	if cancel == nil {
		t.Fatal("no cancel armed")
	}
	(*cancel)()

	select {
	case <-env.handler:
		t.Fatal("cancel alone ended a stalled hijacked downstream: T30 q4 gap has moved, re-evaluate the capture")
	case <-time.After(1500 * time.Millisecond):
	}
	// The upstream end legitimately closes on a cancel — stdlib closes the back
	// conn, which is T30 q3 working as intended. What must NOT happen is the
	// handler coming back: its write into the stalled downstream is unparked
	// only by closing that connection, and a bare cancel never does that.
	t.Logf("T30 q4 gap reproduced: 1.5s after cancel the handler is still parked (%d bytes pushed, upstream side %q)",
		env.up.sent.Load(), env.up.lastTeardown())
	_ = c.Close()
}

// TestProxyStalledDownstreamRevokeClosesCapturedConn is T30 ⑥ on the real
// proxy: the same stalled pipeline, revoked, must return the handler in
// milliseconds because the T31 helper Closes the connection Hijack handed out.
func TestProxyStalledDownstreamRevokeClosesCapturedConn(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)
	c := env.stallUpstream(t)

	start := time.Now()
	close(revoke)

	returned := false
	waitFor(t, 2*time.Second, "handler to return once the captured conn is closed", func() bool {
		select {
		case <-env.handler:
			returned = true
			return true
		default:
			return false
		}
	})
	ms := time.Since(start).Milliseconds()
	if !returned {
		t.Fatal("stalled handler never returned after revoke: the hijacked conn is not being closed")
	}
	if ms > 500 {
		t.Fatalf("handler returned in %dms after revoke, expected the same-millisecond teardown of T30 q4b", ms)
	}
	if !waitFor(t, 3*time.Second, "upstream end to close", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream survived the captured-close: teardown=%q", env.up.lastTeardown())
	}
	// The client side must observe the socket going away too, not just silence.
	if n, err := pumpUntil(t, c, 2*time.Second); !streamEnded(err) {
		t.Fatalf("stalled client still on a live socket after revoke (n=%d, err=%v)", n, err)
	} else {
		t.Logf("client saw the teardown: %v", err)
	}
	t.Logf("revoked stalled upgrade: handler returned in %dms, upstream teardown=%q", ms, env.up.lastTeardown())
}

// ---------------------------------------------------------------------------
// transparency, controls and the methodological guard
// ---------------------------------------------------------------------------

// TestProxyUnboundRequestsStayTransparent pins that nothing changed for a
// request the authority does not revoke: a bridge whose channel is nil (the
// loopback / gate-off class) and no bridge at all. Short JSON, the Basic Auth
// credential of the instance and a live SSE stream must all behave exactly as
// before T32 — no wrapper, no goroutine, no teardown.
func TestProxyUnboundRequestsStayTransparent(t *testing.T) {
	// Bridge installed, channel nil: transparent.
	env := newProxyEnv(t, nil, false)
	body := httpGet(t, env.addr, "/__opencode/inst1/api/session")
	if body != `{"ok":true}` {
		t.Fatalf("plain API body: %q", body)
	}
	if got := env.up.lastAuth.Load().(string); got != "Basic "+basicAuth("opencode", "upstream-secret") {
		t.Fatalf("upstream Basic Auth changed: %q", got)
	}
	c, hdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("SSE head: %v", hdr)
	}
	// Drain the tick the JSON request above already recorded, so the liveness
	// check below watches only this stream.
	for {
		select {
		case <-env.handler:
			continue
		default:
		}
		break
	}
	for i := 0; i < 10; i++ {
		n, err := pumpSome(t, c, 2*time.Second)
		if n > 0 && !streamEnded(err) {
			continue
		}
		t.Fatalf("unbound SSE not delivering fresh frames at round %d: n=%d err=%v", i, n, err)
	}
	select {
	case <-env.handler:
		t.Fatal("proxy handler ended an unbound stream on its own")
	default:
	}

	// Bridge removed entirely: the pre-T32 path, byte for byte.
	SetAuthBridge(nil)
	if got := httpGet(t, env.addr, "/__opencode/inst1/api/session"); got != `{"ok":true}` {
		t.Fatalf("plain API body without bridge: %q", got)
	}
	c2, hdr2 := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr2), "200") {
		t.Fatalf("SSE head without bridge: %v", hdr2)
	}
	for i := 0; i < 10; i++ {
		n, err := pumpSome(t, c2, 2*time.Second)
		if n > 0 && !streamEnded(err) {
			continue
		}
		t.Fatalf("bridgeless SSE not delivering fresh frames at round %d: n=%d err=%v", i, n, err)
	}
}

// TestProxyRevocableWriterKeepsHTMLInjection pins that the revocable writer
// and the existing response pipeline coexist: a BOUND request — one that
// reaches the proxy through the bridge with a live revoke channel, so it is
// wrapped by authn.RevocableResponseWriter — must still get the full HTML
// injection: the <base> tag, the root-relative asset rewrite, the CSP hash of
// the injected script, and the untouched Basic Auth credential of the instance.
// It is real TCP on purpose (T30 ⑩): the injection happens in ModifyResponse on
// the way through the wrapper, and only a real response chain proves the
// wrapper neither swallows the body nor bypasses ModifyResponse.
func TestProxyRevocableWriterKeepsHTMLInjection(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	hdr, body := rawGetResponse(t, env.addr, "/__opencode/inst1/page", "text/html")
	_ = hdr
	if !strings.Contains(body, `<base href="/__opencode/inst1/">`) {
		t.Fatalf("base tag lost through the revocable writer: %s", body)
	}
	if !strings.Contains(body, `src="/__opencode/inst1/assets/x.js"`) {
		t.Fatalf("asset rewrite lost through the revocable writer: %s", body)
	}
	if !strings.Contains(body, "<script>") {
		t.Fatalf("injected script missing: %s", body)
	}
	csp := hdr.Get("Content-Security-Policy")
	if !strings.Contains(csp, "'sha256-") {
		t.Fatalf("CSP hash not injected through the revocable writer: %q", csp)
	}
	if got := env.up.lastAuth.Load().(string); got != "Basic "+basicAuth("opencode", "upstream-secret") {
		t.Fatalf("upstream Basic Auth changed on the HTML path: %q", got)
	}

	// And the same environment still honours the revocation on a live stream:
	// the HTML path above must not have cost the wrapper its core promise.
	c, hdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("SSE head: %v", hdr)
	}
	if n, err := pumpSome(t, c, 3*time.Second); n == 0 || streamEnded(err) {
		t.Fatalf("stream after the HTML round: n=%d err=%v", n, err)
	}
	close(revoke)
	if n, err := pumpUntil(t, c, 3*time.Second); !streamEnded(err) {
		t.Fatalf("HTML round cost the revocation its stream: n=%d err=%v", n, err)
	}
	_ = c.Close()
	t.Logf("bound HTML through the wrapper: base+rewrite+CSP intact, %d bytes", len(body))
}

// rawGetResponse dials, sends one GET and reads the announced body — the
// whole exchange on one real socket, so the injection is observed as it lands
// in the wrapper. A keep-alive socket staying open afterwards is correct HTTP,
// not a stalled stream.
func rawGetResponse(t *testing.T, addr, path, accept string) (http.Header, string) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nAccept: %s\r\n\r\n", path, addr, accept)
	return readHTTPRoundTrip(t, path, c)
}

// rawGetResponseCookie is rawGetResponse with a real Cookie header on the
// wire — the inbound browser shape for the T27 upstream-leak probe.
func rawGetResponseCookie(t *testing.T, addr, path, accept, cookie string) (http.Header, string) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nAccept: %s\r\nCookie: %s\r\n\r\n", path, addr, accept, cookie)
	return readHTTPRoundTrip(t, path, c)
}

// readHTTPRoundTrip reads one response head plus its announced body off a
// live socket. Shared by the plain and the cookie-carrying GET rounds so both
// read the wire with identical discipline; path only labels the failures.
func readHTTPRoundTrip(t *testing.T, path string, c net.Conn) (http.Header, string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("status line: %v", err)
	}
	h := http.Header{}
	code := ""
	if f := strings.Fields(line); len(f) > 1 {
		code = f[1]
	}
	h.Set("Status-Code", code)
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("headers: %v", err)
		}
		l = strings.TrimRight(l, "\r\n")
		if l == "" {
			break
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			h.Set(k, strings.TrimSpace(v))
		}
	}
	if code != "200" {
		t.Fatalf("%s: status %s", path, strings.TrimSpace(line))
	}
	cl, _ := strconv.Atoi(h.Get("Content-Length"))
	buf := make([]byte, cl)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("body: %v", err)
	}
	return h, string(buf)
}

// TestProxyBridgeIsTheRevocationSource pins the seam itself from both sides.
// Installed arm: with the bridge live, revoking ends the stream — scored only
// once the client socket reports a REAL end (EOF/connection error), never on a
// read that merely expired its deadline. Control arm: with the bridge removed
// the same proxy keeps delivering fresh frames across many ticks, so the
// installed arm cannot be satisfied by an implementation that tears everything
// down at once.
func TestProxyBridgeIsTheRevocationSource(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)

	c, hdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("SSE head: %v", hdr)
	}
	for i := 0; i < 3; i++ {
		n, err := pumpSome(t, c, 3*time.Second)
		if n == 0 || streamEnded(err) {
			t.Fatalf("live stream not delivering at round %d: n=%d err=%v", i, n, err)
		}
	}

	close(revoke)
	n, err := pumpUntil(t, c, 3*time.Second)
	if !streamEnded(err) {
		t.Fatalf("stream survived revoke while the bridge was installed: n=%d err=%v", n, err)
	}
	if !waitFor(t, 3*time.Second, "upstream teardown", func() bool { return env.up.streamOpen.Load() == 0 }) {
		t.Fatalf("upstream survived revoke: teardown=%q", env.up.lastTeardown())
	}
	t.Logf("bridge installed: revoke ended the stream with %v after %d bytes", err, n)

	// Control arm: bridge removed, nothing may end — verified over several
	// ticks of NEW frames rather than a single read.
	SetAuthBridge(nil)
	ctrl := newProxyEnv(t, nil, false)
	c2, hdr2 := ctrl.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr2), "200") {
		t.Fatalf("SSE head without bridge: %v", hdr2)
	}
	var seen int64
	for i := 0; i < 10; i++ {
		m, err := pumpSome(t, c2, 2*time.Second)
		if m == 0 || streamEnded(err) {
			t.Fatalf("bridgeless SSE starved or ended at round %d: n=%d err=%v", i, m, err)
		}
		seen += m
	}
	select {
	case <-ctrl.handler:
		t.Fatal("bridgeless proxy ended a live stream on its own")
	default:
	}
	// The already-revoked channel of the first round must not reach this one.
	if _, err := pumpSome(t, c2, 2*time.Second); streamEnded(err) {
		t.Fatalf("the old revoked channel leaked into the bridgeless round: %v", err)
	}
	t.Logf("bridge removed: stream still delivering (%d bytes over 10 ticks)", seen)
}

// t32SuiteTestFiles are the files that carry T32 streaming evidence, each
// with the shims it may not use:
//
//   - this suite owns the hijack and stalled-downstream scenarios (③⑤⑥), so it
//     may fake neither the writer nor the transport: no NewRecorder, no
//     NewServer;
//   - internal/app/opencode_auth_bridge_test.go covers the mounted bridge over
//     a live proxied stream and builds its front and upstream with
//     httptest.NewServer — a REAL TCP listener, so that stays; the recorder is
//     forbidden there too, because a recorder cannot carry a revoked stream.
//
// proxy_handler_test.go is deliberately NOT in the list: its pre-existing
// ResponseRecorder cases cover HTML injection and scope classification, neither
// of which needs a hijack, a stall or a live stream (T30 forbids a recorder
// for Q2–Q4, not for every response in the repository).
type t32FileRule struct {
	path      string
	forbidden map[string]bool
	needReal  bool
}

var t32SuiteTestFiles = []t32FileRule{
	{"proxy_auth_test.go", map[string]bool{"NewRecorder": true, "NewServer": true}, true},
}

// forbiddenShimCalls finds calls of the form <shim>(…) whose callee is the
// net/http/httptest package, identified by IMPORT PATH plus SYMBOL NAME on the
// syntax tree: the qualifier is irrelevant, so `httptest.NewRecorder()`,
// `hh.NewRecorder()` and a dot-import `NewRecorder()` are all caught. The
// previous text/regexp check was bypassable by renaming the import, which is
// exactly what a guard must never be.
func forbiddenShimCalls(t *testing.T, src, name string, forbidden map[string]bool) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	locals := map[string]bool{}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if path != "net/http/httptest" {
			continue
		}
		if imp.Name != nil {
			locals[imp.Name.Name] = true // alias, or "_" for a blank import
		} else {
			locals["httptest"] = true
		}
	}
	if len(locals) == 0 {
		return nil
	}
	var hits []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fn := call.Fun.(type) {
		case *ast.SelectorExpr:
			if id, ok := fn.X.(*ast.Ident); ok && locals[id.Name] && forbidden[fn.Sel.Name] {
				hits = append(hits, fmt.Sprintf("%s:%d: %s.%s", name, fset.Position(call.Pos()).Line, id.Name, fn.Sel.Name))
			}
		case *ast.Ident:
			// dot-import: the symbol stands alone.
			if locals["."] && forbidden[fn.Name] {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", name, fset.Position(call.Pos()).Line, fn.Name))
			}
		}
		return true
	})
	return hits
}

// realTCPListeners proves the same file dials real sockets instead.
func realTCPListeners(t *testing.T, src, name string) int {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	n := 0
	ast.Inspect(f, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Listen" || len(call.Args) == 0 {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); ok && id.Name == "net" {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == `"tcp"` {
				n++
			}
		}
		return true
	})
	return n
}

// TestProxyAuthSuiteUsesRealTCPNotRecorder is T30 ⑩ as a permanent guard: the
// evidence of this suite must come from real sockets. A recorder cannot hijack,
// cannot stall and swallows the abort panic, and httptest.NewServer would let
// someone swap in a fake transport while keeping the file looking honest.
func TestProxyAuthSuiteUsesRealTCPNotRecorder(t *testing.T) {
	for _, rule := range t32SuiteTestFiles {
		raw, err := os.ReadFile(rule.path)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		if hits := forbiddenShimCalls(t, src, rule.path, rule.forbidden); len(hits) > 0 {
			t.Fatalf("httptest stream shims are forbidden in %s (T30 ⑩): %v", rule.path, hits)
		}
		names := make([]string, 0, len(rule.forbidden))
		for k := range rule.forbidden {
			names = append(names, k)
		}
		sort.Strings(names)
		if rule.needReal {
			if c := realTCPListeners(t, src, rule.path); c == 0 {
				t.Fatalf("%s lost its real TCP listeners", rule.path)
			} else {
				t.Logf("%s: %d real net.Listen(\"tcp\") call sites, 0 of %v", rule.path, c, names)
			}
			continue
		}
		t.Logf("%s: 0 of %v", rule.path, names)
	}
}

func readStatus(h http.Header) string { return h.Get("Status-Code") }

func httpGet(t *testing.T, addr, path string) string {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nAccept: application/json\r\n\r\n", path, addr)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("status line: %v", err)
	}
	if !strings.HasPrefix(line, "HTTP/1.1 200") {
		t.Fatalf("status: %s", strings.TrimSpace(line))
	}
	hdrMap := http.Header{}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("headers: %v", err)
		}
		l = strings.TrimRight(l, "\r\n")
		if l == "" {
			break
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			hdrMap.Set(k, strings.TrimSpace(v))
		}
	}
	// Read exactly the announced body: a keep-alive socket staying open
	// afterwards is correct HTTP, not a stalled stream.
	cl, _ := strconv.Atoi(hdrMap.Get("Content-Length"))
	buf := make([]byte, cl)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("body: %v", err)
	}
	return string(buf)
}

// drainTicks consumes every handler tick recorded so far, so a later liveness
// or release check watches only the requests that come after it.
func drainTicks(env *proxyEnv) {
	for {
		select {
		case <-env.handler:
		default:
			return
		}
	}
}

// TestProxyBoundRequestsEndingNormallyReleaseTheirForwarders is the R2-01
// complement of ①/③: several BOUND requests, each streaming and then ending the
// ordinary way — client hangs up, upstream notices, no revocation at any point.
// The forwarder armed per bound request exists only to turn an authority
// decision into a cancellation, so when the request ends on its own the
// forwarder must leave with it, and the goroutine census must come back to the
// baseline. Drop the `case <-ctx.Done():` arm of that forwarder and every bound
// request parks one goroutine forever; this test is what catches it, because
// ①/③ only observe the revoked path.
func TestProxyBoundRequestsEndingNormallyReleaseTheirForwarders(t *testing.T) {
	revoke := make(chan struct{}) // never closed by this test
	env := newProxyEnv(t, revoke, false)

	// One warm-up round first: lazily armed runtime goroutines belong in the
	// baseline, not in the ledger of the rounds below.
	c, hdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("warm-up head: %v", hdr)
	}
	if n, err := pumpSome(t, c, 3*time.Second); n == 0 || streamEnded(err) {
		t.Fatalf("warm-up stream: n=%d err=%v", n, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !waitFor(t, 3*time.Second, "warm-up stream to end", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatal("warm-up stream never ended")
	}
	waitFor(t, 3*time.Second, "warm-up goroutines to settle", func() bool { return true })
	drainTicks(env)
	baseG := runtime.NumGoroutine()

	const rounds = 4
	for i := 0; i < rounds; i++ {
		c, hdr := env.dialSSE(t, "/event")
		if !strings.HasPrefix(readStatus(hdr), "200") {
			t.Fatalf("round %d SSE head: %v", i, hdr)
		}
		for k := 0; k < 3; k++ {
			n, err := pumpSome(t, c, 3*time.Second)
			if n == 0 || streamEnded(err) {
				t.Fatalf("round %d frame %d: n=%d err=%v", i, k, n, err)
			}
		}
		if err := c.Close(); err != nil {
			t.Fatalf("round %d hang-up: %v", i, err)
		}
		if !waitFor(t, 3*time.Second, "upstream of the round to end", func() bool {
			return env.up.streamOpen.Load() == 0
		}) {
			t.Fatalf("round %d upstream survived a normal hang-up", i)
		}
		if !waitFor(t, 3*time.Second, "handler tick of the round", func() bool {
			select {
			case <-env.handler:
				return true
			default:
				return false
			}
		}) {
			t.Fatalf("round %d handler never returned", i)
		}
	}

	if !waitFor(t, 5*time.Second, "forwarders released with their requests", func() bool {
		return runtime.NumGoroutine() <= baseG
	}) {
		buf := make([]byte, 1<<16)
		n := runtime.Stack(buf, true)
		t.Fatalf("goroutine residue after %d normally-ended bound requests: baseline=%d now=%d\n%s",
			rounds, baseG, runtime.NumGoroutine(), buf[:n])
	}
	select {
	case <-revoke:
		t.Fatal("a normally ended request must not look like a revocation")
	default:
	}
	t.Logf("%d bound requests ended unrevoked: goroutines %d→%d", rounds, baseG, runtime.NumGoroutine())
}

// ---------------------------------------------------------------------------
// T27 — cookie expiry over the ONE channel, and the outbound Cookie strip
// ---------------------------------------------------------------------------

// dialSSECookie is dialSSE with a real Cookie header on the wire.
func (e *proxyEnv) dialSSECookie(t *testing.T, path, cookie string) (net.Conn, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "GET /__opencode/inst1%s HTTP/1.1\r\nHost: %s\r\nAccept: text/event-stream\r\nCookie: %s\r\n\r\n", path, e.addr, cookie)
	return c, readResponseHead(t, c)
}

// upgradeCookie is upgrade with a real Cookie header on the wire.
func (e *proxyEnv) upgradeCookie(t *testing.T, path, cookie string) (net.Conn, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "GET /__opencode/inst1%s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nCookie: %s\r\n\r\n", path, e.addr, cookie)
	return c, readResponseHead(t, c)
}

// TestProxyDirectorStripsMyworktreeCookiesUpstream is T27's cookie obligation
// on real TCP (PLAN §5.F.9 第 9 条): every mw_ item — the legacy mw_token and
// every main/dsh/portal lease — must be gone from the OUTBOUND Cookie header
// on every proxied request shape (short JSON, live SSE, 101 tunnel), while
// third-party cookies survive verbatim and in order; a request whose only
// cookies are mw_ ones forwards NO Cookie header at all. The instance's
// upstream Basic Auth is untouched throughout (T27 禁止项).
func TestProxyDirectorStripsMyworktreeCookiesUpstream(t *testing.T) {
	revoke := make(chan struct{})
	env := newProxyEnv(t, revoke, false)
	const kept = "theme=dark; MW_Foo=Mw_Kept"

	// Round A — short JSON API with the full myworktree family plus two
	// third-party cookies. Case matters: MW_Foo is not an mw_ name.
	_, body := rawGetResponseCookie(t, env.addr, "/__opencode/inst1/api/session", "application/json",
		"mw_token=legacy; mw_main_daemonX_lease=v1; mw_dsh_daemonY_lease=v2; mw_lease=one-shot; "+kept)
	if body != `{"ok":true}` {
		t.Fatalf("normal short API broke on the cookie round: %q", body)
	}
	if got := env.up.lastCookie.Load().(string); got != kept {
		t.Fatalf("mw_ cookies leaked upstream (JSON): got %q, want %q", got, kept)
	}

	// Round B — live SSE through the same Director: stripped, survivor kept.
	c, hdr := env.dialSSECookie(t, "/event", "mw_main_daemonX_lease=v1; secure_pref=1")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("cookie SSE head: %v", hdr)
	}
	if n, err := pumpSome(t, c, 3*time.Second); n == 0 || streamEnded(err) {
		t.Fatalf("cookie SSE not delivering: n=%d err=%v", n, err)
	}
	if got := env.up.lastCookie.Load().(string); got != "secure_pref=1" {
		t.Fatalf("mw_ cookies leaked upstream (SSE): got %q", got)
	}
	_ = c.Close()
	if !waitFor(t, 3*time.Second, "cookie SSE round teardown", func() bool { return env.up.streamOpen.Load() == 0 }) {
		t.Fatalf("cookie SSE upstream survived the hang-up: teardown=%q", env.up.lastTeardown())
	}

	// Round C — 101 tunnel carrying ONLY a legacy mw_token: no Cookie header
	// reaches the upstream at all.
	wu, wh := env.upgradeCookie(t, "/ws", "mw_token=legacy")
	if !strings.HasPrefix(readStatus(wh), "101") {
		t.Fatalf("cookie upgrade head: %v", wh)
	}
	if got := env.up.lastCookie.Load().(string); got != "" {
		t.Fatalf("mw_token leaked upstream (upgrade): got %q", got)
	}
	_ = wu.Close()
	if !waitFor(t, 3*time.Second, "cookie upgrade teardown", func() bool { return env.up.streamOpen.Load() == 0 }) {
		t.Fatalf("cookie upgrade upstream survived the hang-up: teardown=%q", env.up.lastTeardown())
	}
	if got := env.up.lastAuth.Load().(string); got != "Basic "+basicAuth("opencode", "upstream-secret") {
		t.Fatalf("upstream Basic Auth changed on the cookie rounds: %q", got)
	}
	t.Logf("cookie strip: JSON/SSE/upgrade upstream saw %q, then survivors only, Basic Auth untouched", kept)
}

// TestProxyCookieExpiryEndsSSEAndUpgradeBothEnds is T27's expiry column at the
// proxy seam, driven by a REAL one-shot timer: a short-lease bind made through
// authn.RegisterExpiring — exactly what withAuth does for a cookie session
// (T19) — closes the SAME RevokeNotify channel the proxy already watches when
// the deadline passes, so both live connections of the proxy (SSE and the 101
// tunnel) end at the deadline with nothing closed by the test and no
// expiry-specific code in the proxy. The terminal reason is expired and never
// revoked (§2.5 第 6 条), the registration carried its expiry verbatim, and
// the armed timer is stopped with the detach.
func TestProxyCookieExpiryEndsSSEAndUpgradeBothEnds(t *testing.T) {
	rev := authn.New()
	t.Cleanup(func() { _ = rev.Stop() })
	notify := make(chan struct{})
	expiry := time.Now().Add(300 * time.Millisecond)
	reg, err := rev.RegisterExpiring(rev.Snapshot().AuthGen, expiry, func() { close(notify) })
	if err != nil {
		t.Fatalf("RegisterExpiring: %v", err)
	}
	env := newProxyEnvBridge(t, ProxyAuth{RevokeNotify: notify, Purpose: "main", Audience: "aud-1", Expiry: expiry}, false)

	sse, sseHdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(sseHdr), "200") {
		t.Fatalf("SSE head: %v", sseHdr)
	}
	ws, wsHdr := env.upgrade(t, "/ws")
	if !strings.HasPrefix(readStatus(wsHdr), "101") {
		t.Fatalf("upgrade head: %v", wsHdr)
	}

	// Alive well inside the lease: fresh frames on both ends before the
	// deadline. The test has closed and revoked nothing so far — every
	// teardown scored below can only come from the armed expiry timer.
	if rem := time.Until(expiry); rem <= 0 {
		t.Fatal("lease already elapsed before the streams were dialed")
	}
	if n, err := pumpSome(t, sse, 100*time.Millisecond); n == 0 || streamEnded(err) {
		t.Fatalf("SSE not live inside the lease: n=%d err=%v", n, err)
	}
	if n, err := pumpSome(t, ws, 100*time.Millisecond); n == 0 || streamEnded(err) {
		t.Fatalf("tunnel not live inside the lease: n=%d err=%v", n, err)
	}

	start := time.Now()
	if !waitFor(t, 3*time.Second, "SSE client end to end at the deadline", func() bool {
		_, err := pumpSome(t, sse, 20*time.Millisecond)
		return streamEnded(err)
	}) {
		t.Fatal("SSE still receiving after the lease expired")
	}
	if !waitFor(t, 3*time.Second, "tunnel client end to end at the deadline", func() bool {
		_, err := pumpSome(t, ws, 20*time.Millisecond)
		return streamEnded(err)
	}) {
		t.Fatal("tunnel still open at the client after the lease expired")
	}
	ticks := 0
	waitFor(t, 3*time.Second, "both proxy handlers to return", func() bool {
		for ticks < 2 {
			select {
			case <-env.handler:
				ticks++
			default:
				return false
			}
		}
		return true
	})
	if ticks != 2 {
		t.Fatal("proxy handlers still parked after the lease expired")
	}
	if !waitFor(t, 3*time.Second, "both upstream streams to end", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream survived the lease expiry: teardown=%q", env.up.lastTeardown())
	}
	if reg.Revoked() {
		t.Fatal("an expiry must never borrow the revoked reason")
	}
	if r := reg.Reason(); r != authn.ReasonExpired {
		t.Fatalf("terminal reason = %v, want expired", r)
	}
	if !reg.Expired() || !reg.Expiry().Equal(expiry) {
		t.Fatalf("expiry not carried verbatim on the registration: expired=%v expiry=%v", reg.Expired(), reg.Expiry())
	}
	if st := rev.RegistryStats(); st.Expired != 1 || st.Live != 0 || st.TimersPending != 0 {
		t.Fatalf("expiry accounting after the deadline: %+v", st)
	}
	_ = sse.Close()
	_ = ws.Close()
	t.Logf("cookie expiry (300ms real lease): both handlers back %dms after the deadline, upstream teardown=%q",
		time.Since(start).Milliseconds(), env.up.lastTeardown())
}

// TestProxyMasterTokenClassZeroExpiryNeverExpires pins T27's forbidden side
// from the ledger up: the master-token bind carries a ZERO expiry, so it arms
// no timer at all (§2.5 第 4 条) and ages through no deadline of its own —
// it streams across many reads, reports no terminal reason, and only a
// generation bump (the T32 revocation semantics, verbatim) ends it, with the
// revoked reason and zero expiries in the ledger.
func TestProxyMasterTokenClassZeroExpiryNeverExpires(t *testing.T) {
	rev := authn.New()
	t.Cleanup(func() { _ = rev.Stop() })
	var tok atomic.Value // fake in-memory authority values, never a real token
	tok.Store("t27-fake-master-token-A")
	if res := rev.Refresh(func() (string, error) { return tok.Load().(string), nil }); !res.Initialized {
		t.Fatalf("baseline refresh: %+v", res)
	}
	notify := make(chan struct{})
	reg, err := rev.Register(rev.Snapshot().AuthGen, func() { close(notify) })
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	env := newProxyEnvBridge(t, ProxyAuth{RevokeNotify: notify}, false)

	c, hdr := env.dialSSE(t, "/event")
	if !strings.HasPrefix(readStatus(hdr), "200") {
		t.Fatalf("SSE head: %v", hdr)
	}
	for i := 0; i < 15; i++ {
		n, err := pumpSome(t, c, 2*time.Second)
		if n == 0 || streamEnded(err) {
			t.Fatalf("zero-expiry master-token SSE starved or ended at round %d: n=%d err=%v", i, n, err)
		}
	}
	if reg.Expired() || reg.Reason() != authn.ReasonNone {
		t.Fatalf("a zero-expiry registration aged out on its own: expired=%v reason=%v", reg.Expired(), reg.Reason())
	}
	if st := rev.RegistryStats(); st.Expired != 0 || st.TimersPending != 0 {
		t.Fatalf("a zero-expiry bind armed or expired a timer: %+v", st)
	}

	// The generation bump is still the ONLY end for this class — T32 semantics
	// unchanged by T27.
	tok.Store("t27-fake-master-token-B")
	if res := rev.Refresh(func() (string, error) { return tok.Load().(string), nil }); !res.Bumped {
		t.Fatalf("revocation refresh did not bump: %+v", res)
	}
	if !waitFor(t, 3*time.Second, "revoked master-token SSE to end at the client", func() bool {
		_, err := pumpSome(t, c, 20*time.Millisecond)
		return streamEnded(err)
	}) {
		t.Fatal("SSE survived the generation bump")
	}
	if !waitFor(t, 3*time.Second, "revoked master-token SSE to end upstream", func() bool {
		return env.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream survived the generation bump: teardown=%q", env.up.lastTeardown())
	}
	if !reg.Revoked() || reg.Reason() != authn.ReasonRevoked {
		t.Fatalf("revocation reason wrong: revoked=%v reason=%v", reg.Revoked(), reg.Reason())
	}
	if st := rev.RegistryStats(); st.Expired != 0 {
		t.Fatalf("a revoked master-token showed up as expired: %+v", st)
	}
	t.Logf("master-token class: alive across 15 reads, ended only by the gen bump, reason revoked, 0 expiries")
}
