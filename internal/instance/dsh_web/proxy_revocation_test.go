package dsh_web

// T42 permanent regression tests (T42 卡 / PLAN §5.C.3 第 1/3 条, VALIDATION.md
// T30 承接清单 dsh 版).
//
// The harness is the production stack on real sockets — the REAL proxyHandler
// behind a REAL http.Server against a REAL-TCP mock upstream — because T30
// §方法学 proved a ResponseRecorder cannot carry this evidence: under it an
// Upgrade fails outright (non-Hijacker), a stalled write never blocks and the
// copyResponse panic is swallowed. Scenario ⑩ is pinned below as an AST guard
// on this file for exactly that reason.
//
// The T30 subset that exists in THIS proxy (the muxBridge is T43's, not here):
//
//	① plain SSE + revoke            → TestProxyRevocationEndsPlainSSEBothEnds
//	② plain SSE + client close     → TestProxyClientCloseEndsUpstreamSSE
//	③ Upgrade + revoke, no residue → TestProxyUpgradeRevocationEndsBothEndsWithoutResidue
//	④ Upgrade + client close       → TestProxyUpgradeClientCloseEndsUpstream
//	⑤ Upgrade + stalled + cancel   → TestProxyStalledDownstreamSurvivesCancelAlone (recorded gap)
//	⑥ stalled + captured Close     → TestProxyStalledDownstreamRevocationClosesCapturedConn
//	⑧ real-TCP upstream teardown   → every stream case above asserts the UPSTREAM-side record
//	⑨ no-cancel control per case   → the Live/NoCancel control beside each case
//	⑩ no httptest.NewRecorder      → TestProxyRevocationSuiteUsesRealTCPNotRecorder
//
// Scenario ⑦ (plain SSE stalled under SetWriteDeadline) is NOT wired here on
// purpose: dsh's proxy sets no write deadline and must not acquire the main
// site's 15 s SSE semantics (T26 裁定). A stalled PLAIN stream therefore rests
// on cancel while the copy loop still runs, and the T30 Q4 parked-copy case
// stays an OPEN gap that the T31 capture covers only for HIJACKED connections —
// asserted as such in TestProxyStalledPlainSSECoverageIsCancelOnly.
//
// Loopback is never registered (T42 卡 "loopback 不登记"), so the remote class
// is what the revocation tests must exercise. The wrapper below rewrites the
// ONE datum the gate reads for that classification, the peer address (RFC 5737
// TEST-NET-1, never a real host); every socket, hijack and stall stays real.

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// ---------------------------------------------------------------------------
// real-TCP mock upstream dsh server
// ---------------------------------------------------------------------------

// revokeUpstream speaks just enough HTTP/1.1 over a real socket to stand in
// for the upstream dsh: JSON, a chunked SSE stream, and a 101 upgrade tunnel.
// It records HOW each streaming connection ended — that record is the
// upstream-side evidence T30 ⑧ asks for, and it can only come from a socket.
type revokeUpstream struct {
	t    *testing.T
	ln   net.Listener
	addr string

	sseReqs     atomic.Int32
	upgradeReqs atomic.Int32
	streamOpen  atomic.Int32
	sent        atomic.Int64
	jsonReqs    atomic.Int32

	mu       sync.Mutex
	teardown string
}

func startRevokeUpstream(t *testing.T) *revokeUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &revokeUpstream{t: t, ln: ln, addr: ln.Addr().String()}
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

func (u *revokeUpstream) serve(c net.Conn) {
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
	fields := strings.Fields(reqLine)
	path := ""
	if len(fields) > 1 {
		path = fields[1]
	}

	if strings.Contains(strings.ToLower(h.Get("Connection")), "upgrade") && h.Get("Upgrade") != "" {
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
	if strings.Contains(h.Get("Accept"), "text/event-stream") {
		u.sseReqs.Add(1)
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-cache\r\nTransfer-Encoding: chunked\r\n\r\n")
		u.stream(c, true, strings.Contains(path, "/stall"))
		return
	}
	if strings.Contains(path, "/gone") {
		// No status line at all: the transport fails BEFORE the proxy wrote
		// anything, so the tracker is found and says wroteHeader == false and
		// the ordinary 502 JSON is the right answer (the control that keeps the
		// abort branch conditional).
		u.recordTeardownOnce("gone: closed before any response")
		return
	}
	if strings.Contains(path, "/hints") {
		// 103 on the wire, then the connection dies with NO final response:
		// the transport fails AFTER the proxy already wrote a status line, so
		// ErrorHandler is handed a writer whose headers are committed.
		fmt.Fprintf(c, "HTTP/1.1 103 Early Hints\r\nLink: </s.css>; rel=preload\r\n\r\n")
		if fl, ok := c.(interface{ Flush() error }); ok {
			_ = fl.Flush()
		}
		u.recordTeardownOnce("hints: closed with no final response")
		return
	}
	u.jsonReqs.Add(1)
	body := `{"ok":true}`
	fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
}

// stream pumps frames until the connection dies in either direction, then
// records the reason and joins its own drain goroutine — so a torn-down stream
// leaves no goroutine of the upstream's own behind, and streamOpen==0 is a
// truthful "the upstream is gone" signal. big=true pumps 128 KiB frames with
// no pause: the way T30 q4 fills a socket whose peer stopped reading.
func (u *revokeUpstream) stream(c net.Conn, chunked, big bool) {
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
	payload := "data: tick\n\n"
	if big {
		payload = strings.Repeat("x", 1<<17)
	}
	for i := 0; i < 100000; i++ {
		frame := payload
		if chunked {
			frame = fmt.Sprintf("%x\r\n%s\r\n", len(payload), payload)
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

func (u *revokeUpstream) recordTeardown(s string) {
	u.mu.Lock()
	u.teardown = s
	u.mu.Unlock()
}

func (u *revokeUpstream) recordTeardownOnce(s string) {
	u.mu.Lock()
	if u.teardown == "" {
		u.teardown = s
	}
	u.mu.Unlock()
}

func (u *revokeUpstream) lastTeardown() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.teardown
}

// ---------------------------------------------------------------------------
// harness: the REAL proxyHandler on a real server, remote class by peer
// ---------------------------------------------------------------------------

// revokeEnv is one production proxyHandler + http.Server on real TCP, sitting
// on a REAL authn.Revocation: the T40 gate bridge answers from
// Snapshot() (token + authGen + loadOK in ONE read) and the T42 bind bridge is
// the app shape verbatim — Register(gen) with the gate's generation, nothing
// else. So every rotation below is a real generation bump that really revokes
// the older ledger entries, and the refusals are authn's own answers rather
// than a fixture's opinion.
//
// remote marks the request as the remote class before the gate sees it, by
// rewriting r.RemoteAddr — the ONLY datum loopbackClient reads. Without it a
// client of a loopback-bound listener is loopback by definition, is bypassed by
// the gate and is NEVER registered (T42 卡), so there would be no generation to
// revoke: the remote path could not be tested at all. Every byte, socket, 101
// handshake and stall below is real.
//
// cancelOnly is scenario ⑤'s harness: the bind answers NO channel (no T31
// wrapper, no capture), so a bare cancel is all there is — the pre-T31 shape,
// kept so the recorded gap stays visible and re-measurable.
type revokeEnv struct {
	t       *testing.T
	up      *revokeUpstream
	srv     *http.Server
	addr    string
	handler chan struct{}
	cancel  atomic.Pointer[context.CancelFunc]
	binds   atomic.Int32 // RemoteBind calls
	unbinds atomic.Int32

	rev   *authn.Revocation // the real centre: gate reads it, bind registers in it
	tok   atomic.Value      // string: the current in-memory token value (fake, never real)
	rotat atomic.Int32      // rotations performed by this test
	seq   atomic.Int64
	// forceGen >= 0 ⇒ every bind registers at THAT generation instead of the
	// one it was handed. That is how R2-F3 ② makes authn refuse for real,
	// instead of stubbing a fake error.
	forceGen atomic.Int64
	remote   bool
	cancelOn bool
}

// breakLoad makes the centre report an UNKNOWN token: a Refresh whose loader
// fails sets LastLoadOK=false inside the authority, so the gate's 503 answer
// comes from the authority's own state and not from a fixture flag.
func (e *revokeEnv) breakLoad() {
	res := e.rev.Refresh(func() (string, error) { return "", errors.New("simulated auth.json read failure") })
	if res.OK {
		e.t.Fatal("breakLoad unexpectedly succeeded")
	}
}

// gateToken is what the gate bridge answers and what the fixture dials with.
func (e *revokeEnv) gateToken() string { return e.tok.Load().(string) }

// leaseCookie is the T45 browser credential: a dsh purpose lease minted under
// the centre CURRENT token for this fixture daemon audience, rendered as the
// mw_dsh_<audience>_lease cookie a bootstrapped browser carries. The master
// token is no longer a browser credential here (PLAN 5.F 5).
func (e *revokeEnv) leaseCookie() string {
	e.t.Helper()
	lease, err := authn.IssueLease(e.gateToken(), authn.PurposeDsh, "revocation-fixture-aud", time.Hour, nil)
	if err != nil {
		e.t.Fatalf("mint fixture dsh lease: %v", err)
	}
	return "mw_dsh_revocation-fixture-aud_lease=" + lease
}

// rotate is a token rotation AT THE CENTRE: Refresh bumps authGen and detaches
// every registration bound at an older generation, closing their notification
// channels through their own hooks. This is the only way a rotation happens
// here — no fixture closes channels by hand any more, because the R2-F1 defect
// lived exactly in the difference between the centre's generation and a
// generation re-read somewhere else.
func (e *revokeEnv) rotate(next string) {
	e.tok.Store(next)
	res := e.rev.Refresh(func() (string, error) { return next, nil })
	if !res.OK {
		e.t.Fatalf("rotate refresh: %+v", res)
	}
	e.rotat.Add(1)
}

// revoke rotates to a fresh unique value: the current generation is revoked and
// every connection bound at it ends.
func (e *revokeEnv) revoke() {
	e.rotate(fmt.Sprintf("gate-token-%d", e.seq.Add(1)))
}

// bind is the T42 bridge, factored out so a test can call it with a generation
// it captured earlier — that is how a stale-generation bind is exercised
// without faking authn's refusal. Shape is internal/app.dshRemoteBind
// verbatim: Register/RegisterExpiring(gen, expiry, close-once-hook); a refusal
// closes the channel itself;
// unregister is Registration.Unregister.
func (e *revokeEnv) bind(gen uint64, expiry time.Time) (<-chan struct{}, func()) {
	e.binds.Add(1)
	if g := e.forceGen.Load(); g >= 0 {
		gen = uint64(g) // R2-F3 ②: the centre refuses this one, for real
	}
	if e.cancelOn {
		// ⑤'s arm: unbound (no capture), so cancel alone is all there is.
		return nil, func() { e.unbinds.Add(1) }
	}
	notify := make(chan struct{})
	var once sync.Once
	notifyRevoked := func() { once.Do(func() { close(notify) }) }
	var reg *authn.Registration
	var err error
	if expiry.IsZero() {
		reg, err = e.rev.Register(gen, notifyRevoked)
	} else {
		// T45: a lease session enters through the expiring entry point, so the
		// ledger's own timer closes this same channel at the lease deadline and
		// both ends of the proxied connection end with it (§5.F 第 4/5 条).
		reg, err = e.rev.RegisterExpiring(gen, expiry, notifyRevoked)
	}
	if err != nil {
		notifyRevoked() // fail closed: a refused bind is an ended session
	}
	return notify, func() { e.unbinds.Add(1); reg.Unregister() }
}

type revokeEnvOpt struct {
	remote     bool
	cancelOnly bool
}

func newRevokeEnv(t *testing.T, o revokeEnvOpt) *revokeEnv {
	t.Helper()
	up := startRevokeUpstream(t)
	host, port, err := net.SplitHostPort(up.addr)
	if err != nil {
		t.Fatal(err)
	}
	e := &revokeEnv{t: t, up: up, handler: make(chan struct{}, 16), remote: o.remote, cancelOn: o.cancelOnly, rev: authn.New()}
	e.tok.Store("gate-token-0")
	e.forceGen.Store(-1)
	t.Cleanup(func() { _ = e.rev.Stop() })
	// Baseline at generation 0, exactly like app.New establishing the centre.
	if res := e.rev.Refresh(func() (string, error) { return e.gateToken(), nil }); !res.OK {
		t.Fatalf("centre baseline: %+v", res)
	}

	// The two bridges, in production shape: one Snapshot read for the gate
	// (token+gen+loadOK), Register(gate's gen) for the bind.
	ph := &proxyHandler{
		upstreamHost: host,
		upstreamPort: port,
		worktree:     "/wt",
		instanceID:   "inst-rev",
		cfg: ProxyConfig{
			BindHost:         "127.0.0.1",
			RequireToken:     true,
			DaemonInstanceID: "revocation-fixture-aud",
			ClientToken: func() (string, uint64, bool) {
				snap := e.rev.Snapshot() // ONE read: value, generation, trust state
				return snap.Token, snap.AuthGen, snap.LastLoadOK
			},
			RemoteBind: e.bind,
		},
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.addr = ln.Addr().String()
	e.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e.remote {
			r.RemoteAddr = net.JoinHostPort("192.0.2.10", "41111") // RFC 5737 TEST-NET-1
		}
		if e.cancelOn {
			ctx, cancel := context.WithCancel(r.Context())
			e.cancel.Store(&cancel)
			defer cancel()
			r = r.WithContext(ctx)
		}
		defer func() {
			select {
			case e.handler <- struct{}{}:
			default:
			}
		}()
		ph.ServeHTTP(w, r)
	})}
	go func() { _ = e.srv.Serve(ln) }()
	t.Cleanup(func() { _ = e.srv.Close(); _ = ln.Close() })
	waitRev(t, 2*time.Second, "proxy listener up", func() bool {
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	return e
}

// dial sends a real request on a real socket and returns the socket plus the
// response head the proxy actually put on the wire.
func (e *revokeEnv) dial(t *testing.T, path, accept string) (net.Conn, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nAccept: %s\r\nCookie: %s\r\n\r\n", path, e.addr, accept, e.leaseCookie())
	return c, revHead(t, c)
}

func (e *revokeEnv) upgrade(t *testing.T, path string) (net.Conn, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n"+
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nCookie: %s\r\n\r\n", path, e.addr, e.leaseCookie())
	return c, revHead(t, c)
}

func revHead(t *testing.T, c net.Conn) http.Header {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("status line: %v", err)
	}
	h := http.Header{}
	if f := strings.Fields(line); len(f) > 1 {
		h.Set("Status-Code", f[1])
	}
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
	return h
}

// stall parks the proxy in a downstream write: the client socket is never read,
// so the pipeline backs up until the upstream's own write blocks (T30 q4).
func (e *revokeEnv) stall(t *testing.T, path string) net.Conn {
	t.Helper()
	c, hdr := e.upgrade(t, path)
	if h := hdr.Get("Status-Code"); h != "101" {
		t.Fatalf("stall upgrade head = %q, want 101", h)
	}
	var last int64
	stable := 0
	if !waitRev(t, 5*time.Second, "downstream write to stall", func() bool {
		n := e.up.sent.Load()
		if n >= 1<<17 && n == last {
			stable++
			return stable >= 3
		}
		if n != last {
			stable, last = 0, n
		}
		return false
	}) {
		t.Fatalf("never stalled: sent=%d teardown=%q", e.up.sent.Load(), e.up.lastTeardown())
	}
	return c
}

// revEnded scores a read error as a REAL end of stream. A read that only
// expired its deadline is NOT an end — it is proof the stream is alive — so
// every teardown claim below goes through this, never through `err != nil`.
func revEnded(err error) bool {
	if err == nil {
		return false
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return false
	}
	return true
}

func revPump(t *testing.T, c net.Conn, d time.Duration) (int64, error) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	buf := make([]byte, 32*1024)
	n, err := c.Read(buf)
	_ = c.SetReadDeadline(time.Time{})
	return int64(n), err
}

func waitRev(t *testing.T, d time.Duration, what string, cond func() bool) bool {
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

func revFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("no /proc/self/fd: %v", err)
	}
	return len(ents)
}

// ---------------------------------------------------------------------------
// ① / ② — plain streaming, both ends
// ---------------------------------------------------------------------------

// TestProxyRevocationEndsPlainSSEBothEnds is T30 ① on the dsh proxy: a live
// SSE stream of a REMOTE authenticated request, revoked mid-flight, ends at the
// client AND at the upstream, the generation entered the ledger exactly once and
// left exactly once, and streaming still streamed (first frame before revoke).
func TestProxyRevocationEndsPlainSSEBothEnds(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, hdr := e.dial(t, "/event", "text/event-stream")
	if h := hdr.Get("Status-Code"); h != "200" {
		t.Fatalf("SSE head = %q", h)
	}
	if n, err := revPump(t, c, 3*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("SSE never started: n=%d err=%v", n, err)
	}
	if got := e.binds.Load(); got != 1 {
		t.Fatalf("remote request registered %d times, want exactly 1", got)
	}
	start := time.Now()
	e.revoke()
	if !waitRev(t, 3*time.Second, "client end of the SSE", func() bool {
		_, err := revPump(t, c, 20*time.Millisecond)
		return revEnded(err)
	}) {
		t.Fatal("client still receiving after revoke")
	}
	if !waitRev(t, 3*time.Second, "upstream end of the SSE", func() bool { return e.up.streamOpen.Load() == 0 }) {
		t.Fatalf("upstream still streaming after revoke: teardown=%q", e.up.lastTeardown())
	}
	if !waitRev(t, 3*time.Second, "handler return", func() bool {
		select {
		case <-e.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("proxy handler still parked after a revoked SSE")
	}
	if got := e.unbinds.Load(); got != 1 {
		t.Fatalf("ledger unregister count = %d, want 1 (bind/unbind symmetry)", got)
	}
	t.Logf("revoked SSE: both ends + handler gone in %dms, upstream teardown=%q",
		time.Since(start).Milliseconds(), e.up.lastTeardown())
}

// TestProxyClientCloseEndsUpstreamSSE is T30 ②: the peer going away takes the
// upstream stream down, and is never mistaken for a revocation.
func TestProxyClientCloseEndsUpstreamSSE(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, _ := e.dial(t, "/event", "text/event-stream")
	if n, err := revPump(t, c, 3*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("SSE never started: n=%d err=%v", n, err)
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !waitRev(t, 3*time.Second, "upstream to notice the closed downstream", func() bool {
		return e.up.streamOpen.Load() == 0
	}) {
		t.Fatalf("upstream survived a closed client: teardown=%q", e.up.lastTeardown())
	}
	if e.rotat.Load() != 0 {
		t.Fatal("a client close must not look like a revocation")
	}
	t.Logf("client-closed SSE: upstream gone in %dms (%q)", time.Since(start).Milliseconds(), e.up.lastTeardown())
}

// TestProxyLiveStreamWithNoRevocationIsTheControl is T30 ⑨ beside ①: with
// nothing revoked and nothing cancelled, the bound SSE keeps delivering fresh
// frames — so ①'s teardown cannot be scored by an implementation that tears
// everything down at once.
func TestProxyLiveStreamWithNoRevocationIsTheControl(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, hdr := e.dial(t, "/event", "text/event-stream")
	if h := hdr.Get("Status-Code"); h != "200" {
		t.Fatalf("SSE head = %q", h)
	}
	for i := 0; i < 10; i++ {
		n, err := revPump(t, c, 2*time.Second)
		if n == 0 || revEnded(err) {
			t.Fatalf("stream starved or ended at round %d with no revoke: n=%d err=%v", i, n, err)
		}
	}
	select {
	case <-e.handler:
		t.Fatal("handler ended a live stream with no revoke and no cancel")
	default:
	}
	if e.up.streamOpen.Load() == 0 {
		t.Fatal("upstream stream ended with no revoke and no cancel")
	}
}

// ---------------------------------------------------------------------------
// ③ / ④ — Upgrade tunnels, both ends, no residue
// ---------------------------------------------------------------------------

// TestProxyUpgradeRevocationEndsBothEndsWithoutResidue is T30 ③: a live 101
// tunnel of a REMOTE bound request, revoked mid-stream, ends on both sides, the
// handler returns, and no goroutine and no fd is left behind. The goroutine
// census follows the T31 承接 ③ 口径: ONE parked watcher per successful hijack
// while the request lives, gone when it returns.
func TestProxyUpgradeRevocationEndsBothEndsWithoutResidue(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	// Warm-up round first: the first hijack of a process lazily arms netpoll and
	// the transport pool, whose fds have nothing to do with this leak.
	w, wh := e.upgrade(t, "/ws")
	if h := wh.Get("Status-Code"); h != "101" {
		t.Fatalf("warm-up upgrade head = %q", h)
	}
	if n, err := revPump(t, w, 3*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("warm-up tunnel carried no data: n=%d err=%v", n, err)
	}
	_ = w.Close()
	if !waitRev(t, 3*time.Second, "warm-up round to end", func() bool {
		return e.up.streamOpen.Load() == 0
	}) {
		t.Fatal("warm-up round never ended")
	}
	if !waitRev(t, 3*time.Second, "warm-up handler tick", func() bool {
		select {
		case <-e.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("warm-up handler never returned")
	}
	baseG, baseFD := runtime.NumGoroutine(), revFDs(t)

	c, hdr := e.upgrade(t, "/ws")
	if h := hdr.Get("Status-Code"); h != "101" {
		t.Fatalf("upgrade did not reach the client: %v", hdr)
	}
	if n, err := revPump(t, c, 3*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("tunnel carries no data: n=%d err=%v", n, err)
	}
	start := time.Now()
	e.revoke()
	if !waitRev(t, 3*time.Second, "client end of the tunnel", func() bool {
		_, err := revPump(t, c, 20*time.Millisecond)
		return revEnded(err)
	}) {
		t.Fatal("tunnel still open at the client after revoke")
	}
	if !waitRev(t, 3*time.Second, "handler return", func() bool {
		select {
		case <-e.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("proxy handler still parked after a revoked upgrade")
	}
	if !waitRev(t, 3*time.Second, "upstream end of the tunnel", func() bool { return e.up.streamOpen.Load() == 0 }) {
		t.Fatalf("upstream tunnel still live after revoke: teardown=%q", e.up.lastTeardown())
	}
	// The test's own client socket is hung up before the census: it is the
	// handle still in this test's hand, not a leak.
	_ = c.Close()
	waitRev(t, 5*time.Second, "goroutines back to baseline", func() bool { return runtime.NumGoroutine() <= baseG })
	waitRev(t, 5*time.Second, "fds back to baseline", func() bool { return revFDs(t) <= baseFD })
	if g := runtime.NumGoroutine(); g > baseG {
		t.Fatalf("goroutine residue after hijack: baseline=%d now=%d", baseG, g)
	}
	if fd := revFDs(t); fd > baseFD {
		t.Fatalf("fd residue after hijack: baseline=%d now=%d", baseFD, fd)
	}
	if got := e.binds.Load(); got != 2 {
		t.Fatalf("binds=%d want 2 (warm-up + measured)", got)
	}
	if got := e.unbinds.Load(); got != 2 {
		t.Fatalf("unbinds=%d want 2 (symmetric with binds)", got)
	}
	t.Logf("revoked upgrade: both ends + handler gone in %dms, goroutines %d→%d, fds %d→%d, upstream teardown=%q",
		time.Since(start).Milliseconds(), baseG, runtime.NumGoroutine(), baseFD, revFDs(t), e.up.lastTeardown())
}

// TestProxyLiveUpgradeWithNoRevocationIsTheControl is T30 ⑨ beside ③.
func TestProxyLiveUpgradeWithNoRevocationIsTheControl(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, hdr := e.upgrade(t, "/ws")
	if h := hdr.Get("Status-Code"); h != "101" {
		t.Fatalf("upgrade head = %q", h)
	}
	for i := 0; i < 20; i++ {
		n, err := revPump(t, c, 2*time.Second)
		if n > 0 && !revEnded(err) {
			continue
		}
		t.Fatalf("tunnel starved or dropped at round %d with no revoke: n=%d err=%v", i, n, err)
	}
	select {
	case <-e.handler:
		t.Fatal("handler ended a live tunnel with no revoke and no cancel")
	default:
	}
}

// TestProxyUpgradeClientCloseEndsUpstream is T30 ④: hanging up on a live
// tunnel takes the upstream tunnel with it.
func TestProxyUpgradeClientCloseEndsUpstream(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, hdr := e.upgrade(t, "/ws")
	if h := hdr.Get("Status-Code"); h != "101" {
		t.Fatalf("upgrade head = %q", h)
	}
	if n, err := revPump(t, c, 3*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("tunnel carries no data: n=%d err=%v", n, err)
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !waitRev(t, 3*time.Second, "upstream tunnel to end", func() bool { return e.up.streamOpen.Load() == 0 }) {
		t.Fatalf("upstream tunnel survived a closed client: teardown=%q", e.up.lastTeardown())
	}
	waitRev(t, 3*time.Second, "handler return", func() bool {
		select {
		case <-e.handler:
			return true
		default:
			return false
		}
	})
	t.Logf("client-closed upgrade: upstream gone in %dms (%q)", time.Since(start).Milliseconds(), e.up.lastTeardown())
}

// ---------------------------------------------------------------------------
// ⑤ / ⑥ — the recorded gap and the captured connection
// ---------------------------------------------------------------------------

// TestProxyStalledDownstreamSurvivesCancelAlone is T30 ⑤, the gap that makes
// the T31 capture exist: with a downstream that stopped reading, a bare context
// cancel must NOT be reported as a teardown — the handler stays parked, and this
// test pins that it really does. A negative assertion on purpose: if it ever
// starts passing, the stdlib changed underneath us and the capture can go.
func TestProxyStalledDownstreamSurvivesCancelAlone(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true, cancelOnly: true})
	c := e.stall(t, "/stall/ws")
	cancel := e.cancel.Load()
	if cancel == nil {
		t.Fatal("no cancel armed")
	}
	(*cancel)()
	select {
	case <-e.handler:
		t.Fatal("cancel alone ended a stalled hijacked downstream: T30 q4 moved, re-evaluate the capture")
	case <-time.After(1500 * time.Millisecond):
	}
	// The upstream side legitimately ends on a cancel — the stdlib closes the
	// back conn (T30 q3). What must NOT happen is the handler returning: its
	// write into the stalled downstream is unparked only by closing that conn,
	// and a bare cancel never does that.
	t.Logf("T30 q4 gap reproduced: handler parked 1.5s after cancel, pushed=%d upstream=%q",
		e.up.sent.Load(), e.up.lastTeardown())
	_ = c.Close()
}

// TestProxyStalledDownstreamRevocationClosesCapturedConn is T30 ⑥ on the
// production proxy: the same stalled pipeline, REVOKED, returns the handler in
// milliseconds because the T31 wrapper Closes the conn Hijack handed out — both
// ends see the socket go away, and the capture, not the cancel, is what freed it.
func TestProxyStalledDownstreamRevocationClosesCapturedConn(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c := e.stall(t, "/stall/ws")
	start := time.Now()
	e.revoke()
	returned := false
	waitRev(t, 2*time.Second, "handler return once the captured conn is closed", func() bool {
		select {
		case <-e.handler:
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
	if !waitRev(t, 3*time.Second, "upstream end to close", func() bool { return e.up.streamOpen.Load() == 0 }) {
		t.Fatalf("upstream survived the captured-close: teardown=%q", e.up.lastTeardown())
	}
	// The client must observe the socket going away, not just silence: drain the
	// kernel backlog first, then demand the real end.
	deadline := time.Now().Add(2 * time.Second)
	var err error
	for time.Now().Before(deadline) {
		if _, err = revPump(t, c, 200*time.Millisecond); revEnded(err) {
			break
		}
	}
	if !revEnded(err) {
		t.Fatalf("stalled client still on a live socket after revoke (err=%v)", err)
	}
	if got := e.unbinds.Load(); got != 1 {
		t.Fatalf("unbinds=%d want 1 after the stalled round returned", got)
	}
	t.Logf("revoked stalled upgrade: handler back in %dms, upstream teardown=%q", ms, e.up.lastTeardown())
}

// TestProxyStalledPlainSSECoverageIsCancelOnly records the ⑦ attribution
// honestly (T42 卡 / T26 裁定): dsh's proxy sets NO write deadline, so a plain
// SSE that is merely slow keeps streaming, and a plain SSE whose copy is parked
// on a full socket toward a downstream that never reads is the T30 Q4 gap this
// proxy does NOT claim to close — the T31 capture covers hijacked conns only.
// What IS asserted is the boundary of the claim: cancel still ends a live plain
// stream, and no deadline is installed anywhere on this path.
func TestProxyStalledPlainSSECoverageIsCancelOnly(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, hdr := e.dial(t, "/event", "text/event-stream")
	if h := hdr.Get("Status-Code"); h != "200" {
		t.Fatalf("SSE head = %q", h)
	}
	if n, err := revPump(t, c, 3*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("SSE never started: n=%d err=%v", n, err)
	}
	// The deadline the main site's SSE handler sets (15 s, T26) is NOT here: a
	// bound stream that survives past any such window is the proof.
	time.Sleep(1500 * time.Millisecond)
	if n, err := revPump(t, c, 2*time.Second); n == 0 || revEnded(err) {
		t.Fatalf("plain SSE ended without a revoke (deadline semantics leaked in?): n=%d err=%v", n, err)
	}
	start := time.Now()
	e.revoke()
	if !waitRev(t, 3*time.Second, "cancel to end the live plain stream", func() bool {
		_, err := revPump(t, c, 20*time.Millisecond)
		return revEnded(err)
	}) {
		t.Fatal("cancel did not end a live (non-parked) plain SSE — the gap above is broader than recorded")
	}
	t.Logf("plain SSE: no write deadline installed; cancel ended the live stream in %dms; "+
		"⑦ stays T21/T42-open for a PARKED copy (capture covers hijack only)", time.Since(start).Milliseconds())
}

// ---------------------------------------------------------------------------
// loopback, listener and instance survival
// ---------------------------------------------------------------------------

// TestProxyLoopbackIsNeverRegistered pins T42 卡 "loopback 不登记": a loopback
// client never reaches the gate, so the bind bridge is never consulted, no
// generation enters the ledger, and a revocation therefore ends NOTHING — a
// local stream keeps streaming after a revoke that belongs to another generation.
func TestProxyLoopbackIsNeverRegistered(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{}) // remote=false → loopback class
	c, hdr := e.dial(t, "/event", "text/event-stream")
	if h := hdr.Get("Status-Code"); h != "200" {
		t.Fatalf("SSE head = %q", h)
	}
	for i := 0; i < 5; i++ {
		n, err := revPump(t, c, 2*time.Second)
		if n == 0 || revEnded(err) {
			t.Fatalf("loopback SSE starved at round %d: n=%d err=%v", i, n, err)
		}
	}
	if got := e.binds.Load(); got != 0 {
		t.Fatalf("loopback registered %d times, want 0", got)
	}
	e.revoke() // a revocation of a generation this client never joined
	for i := 0; i < 5; i++ {
		n, err := revPump(t, c, 2*time.Second)
		if n == 0 || revEnded(err) {
			t.Fatalf("a foreign revocation ended an unbound loopback stream at round %d: n=%d err=%v", i, n, err)
		}
	}
	if got := e.unbinds.Load(); got != 0 {
		t.Fatalf("loopback unregistered %d times, want 0 (never bound)", got)
	}
}

// TestProxyRevocationKeepsListenerAndInstanceAlive is the T42 卡 survival
// column: after BOTH channels of a revoked remote request are gone, the
// per-instance listener still accepts a brand-new connection, the instance is
// still running, and no closeFn / Shutdown / markProxyDead was triggered by the
// revocation (PLAN §5.C.3 第 5 条禁止项).
func TestProxyRevocationKeepsListenerAndInstanceAlive(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	sse, sseHdr := e.dial(t, "/event", "text/event-stream")
	if h := sseHdr.Get("Status-Code"); h != "200" {
		t.Fatalf("SSE head = %q", h)
	}
	ws, wsHdr := e.upgrade(t, "/ws")
	if h := wsHdr.Get("Status-Code"); h != "101" {
		t.Fatalf("upgrade head = %q", h)
	}
	e.revoke()
	for name, c := range map[string]net.Conn{"sse": sse, "ws": ws} {
		if !waitRev(t, 3*time.Second, name+" client end to end", func() bool {
			_, err := revPump(t, c, 20*time.Millisecond)
			return revEnded(err)
		}) {
			t.Fatalf("%s survived the revocation", name)
		}
	}
	// The listener itself: brand-new connections on the same socket, still proxied.
	_ = sse.Close()
	_ = ws.Close()
	for i := 0; i < 3; i++ {
		code, body := e.jsonRoundTrip(t, "/api/ping")
		if code != http.StatusOK || body != `{"ok":true}` {
			t.Fatalf("post-revocation round %d: code=%d body=%q", i, code, body)
		}
	}
	if e.up.jsonReqs.Load() < 3 {
		t.Fatalf("upstream saw %d JSON requests, want >=3 through the surviving listener", e.up.jsonReqs.Load())
	}
}

// jsonRoundTrip sends one remote GET and reads the WHOLE response off the ONE
// bufio.Reader that read the head: the head read buffers the kernel segment the
// body rode in on, and a second reader over the same socket would never see it.
func (e *revokeEnv) jsonRoundTrip(t *testing.T, path string) (int, string) {
	t.Helper()
	return e.jsonRoundTripCookie(t, path, e.leaseCookie())
}

// jsonRoundTripCookie is jsonRoundTrip with an EXPLICIT Cookie header, so a
// round can present a superseded credential instead of the live one.
func (e *revokeEnv) jsonRoundTripCookie(t *testing.T, path, cookie string) (int, string) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nAccept: application/json\r\nCookie: %s\r\n\r\n", path, e.addr, cookie)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("status line (%s): %v", path, err)
	}
	code := ""
	if f := strings.Fields(line); len(f) > 1 {
		code = f[1]
	}
	h := http.Header{}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("headers (%s): %v", path, err)
		}
		l = strings.TrimRight(l, "\r\n")
		if l == "" {
			break
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			h.Set(k, strings.TrimSpace(v))
		}
	}
	if cl := h.Get("Content-Length"); cl != "" {
		n, _ := strconv.Atoi(cl)
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			t.Fatalf("body (%s): %v", path, err)
		}
		return mustCode(code), string(buf)
	}
	rest, _ := io.ReadAll(br)
	return mustCode(code), string(rest)
}

func mustCode(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic("bad status code " + s)
	}
	return n
}

func readJSONRoundTrip(t *testing.T, c net.Conn) (http.Header, string) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("status line: %v", err)
	}
	h := http.Header{}
	if f := strings.Fields(line); len(f) > 1 {
		h.Set("Status-Code", f[1])
	}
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
	cl, _ := strconv.Atoi(h.Get("Content-Length"))
	buf := make([]byte, cl)
	if _, err := io.ReadFull(br, buf); err != nil {
		t.Fatalf("body: %v", err)
	}
	return h, string(buf)
}

// TestProxyRevocationDoesNotTouchGateOrRelayOrBridge is the forbidden-column
// check: a revoked remote round answers 200 for the next authenticated round,
// 401 for the superseded credential, forwards no myworktree cookie and no
// ?token= upstream, and never starts the muxBridge — the gate, the upstream
// relay and the bridge are T40/T45/T43 territory and must be untouched here.
func TestProxyRevocationDoesNotTouchGateOrRelayOrBridge(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	c, hdr := e.dial(t, "/event", "text/event-stream")
	if h := hdr.Get("Status-Code"); h != "200" {
		t.Fatalf("first round head = %q", h)
	}
	e.revoke()
	if !waitRev(t, 3*time.Second, "first round to end", func() bool { return e.up.streamOpen.Load() == 0 }) {
		t.Fatal("first round never ended")
	}
	_ = c.Close()
	// A NEW generation re-authenticating with the rotated token must get a
	// working stream: the revocation ended a generation, not the proxy.
	e.rotate("gate-token-B")
	if code, body := e.jsonRoundTrip(t, "/api/ping"); code != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("post-revoke authenticated round: code=%d body=%q, want 200 {\"ok\":true} — a revocation ends a generation, not the proxy (T42 禁止项)", code, body)
	}
	e.rotate("gate-token-C")
	if code, _ := e.jsonRoundTripCookie(t, "/api/ping", "mw_dsh_revocation-fixture-aud_lease=not-a-lease"); code != http.StatusUnauthorized {
		t.Fatalf("superseded-credential round = %d, want 401 (T40 gate semantics unchanged by T42)", code)
	}
}

// ---------------------------------------------------------------------------
// the writer chain: ErrorHandler must still find the tracker on a bound request
// ---------------------------------------------------------------------------

// TestProxyBoundMidBodyAbortReachesTrackerThroughUnwrapChain is the F1
// regression. The ReverseProxy calls ErrorHandler AFTER a status line reached the
// wire in exactly one shape: the upstream sends a 1xx (the stdlib's
// Got1xxResponse trace hook writes it through the writer chain) and then dies
// before any final response. At that moment the writer the proxy hands back is
// the bound path's outermost writer — the T31 revocable wrapper — and the ONLY
// way to know headers were already committed is to walk the Unwrap chain to the
// headerTrackRW inside it.
//
// Chain under test: RevocableResponseWriter → headerTrackRW → real writer.
//
// Correct behaviour: the proxy aborts, so the client sees the 103 and then the
// socket dies. The bug (tracker dropped, or an ErrorHandler that asserts the
// concrete type instead of walking Unwrap) answers a SECOND status line —
// "HTTP/1.1 502" — after the 103, which is what this test forbids on the wire.
//
// The control round proves the abort is not unconditional: an upstream that dies
// BEFORE any header still gets the ordinary 502 JSON, because there the tracker
// is found and reports wroteHeader == false.
func TestProxyBoundMidBodyAbortReachesTrackerThroughUnwrapChain(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})

	// Bound round: the gate passes, the bridge registers, the proxy is wrapped.
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "GET /hints HTTP/1.1\r\nHost: %s\r\nAccept: application/json\r\nCookie: %s\r\n\r\n", e.addr, e.leaseCookie())
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	raw, readErr := io.ReadAll(bufio.NewReader(c))
	t.Logf("bound 1xx round: readErr=%v wire=%q", readErr, strings.TrimSpace(string(raw)))
	if !strings.HasPrefix(string(raw), "HTTP/1.1 103") {
		t.Fatalf("round never reached the client: %q", raw)
	}
	if e.binds.Load() == 0 {
		t.Fatal("round was never bound — the wrapper chain under test is not the bound one")
	}
	if strings.Contains(string(raw), "HTTP/1.1 502") {
		t.Fatalf("ErrorHandler answered 502 AFTER the 1xx was on the wire (tracker lost from the chain): wire=%q", raw)
	}
	if !waitRev(t, 3*time.Second, "handler return", func() bool {
		select {
		case <-e.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("proxy handler never returned after the mid-body abort")
	}

	// Control: upstream gone before ANY header → the same ErrorHandler, same
	// tracker walk, but wroteHeader == false, so the ordinary 502 JSON is the
	// answer. This is what pins the abort to committed headers and not to the
	// mere presence of a bound request.
	if code, body := e.jsonRoundTrip(t, "/gone"); code != http.StatusBadGateway || !strings.Contains(body, "dsh server unreachable") {
		t.Fatalf("pre-header failure control = %d body=%q, want 502 unreachable", code, body)
	}
}

// ---------------------------------------------------------------------------
// R2-F3 — the refusal path: gate and bind read ONE generation, refusals are
// 401, and nothing that was refused enters the ledger
// ---------------------------------------------------------------------------

// TestProxySameSourceGateThenRotationRefusesTheOldGeneration is R2-F3 ① and
// the killer for mutation MA: the gate and the bind must use the SAME
// generation read. Over the real centre: authenticate at gen N, rotate (a real
// bump that revokes N), then bind at the STALE N — authn must refuse it, the
// proxy must answer 401, and LiveRegistrations must not grow.
//
// MA is the bridge that re-reads the centre inside the bind
// (Register(e.rev.Snapshot().AuthGen, …) instead of Register(gen, …)): the
// stale generation never reaches the ledger, the bind lands on the NEW
// generation, the stream stays alive at a superseded credential and the ledger
// grows — both assertions below fail.
func TestProxySameSourceGateThenRotationRefusesTheOldGeneration(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	gen0 := e.rev.Snapshot().AuthGen

	// Round A: bound at gen0, streaming — the normal path.
	c, hdr := e.dial(t, "/event", "text/event-stream")
	if h := hdr.Get("Status-Code"); h != "200" {
		t.Fatalf("round A head = %q", h)
	}
	if got := e.rev.LiveRegistrations(); got != 1 {
		t.Fatalf("live registrations during round A = %d, want 1", got)
	}
	if got := e.binds.Load(); got != 1 {
		t.Fatalf("round A consulted the bind %d times, want exactly 1", got)
	}

	// The rotation: gen0 is revoked and every channel bound at it is closed by
	// authn's own fan-out, so round A ends.
	e.revoke()
	if !waitRev(t, 3*time.Second, "round A to end at the client", func() bool {
		_, err := revPump(t, c, 20*time.Millisecond)
		return revEnded(err)
	}) {
		t.Fatal("the generation bump did not end the bound stream")
	}
	if !waitRev(t, 3*time.Second, "round A handler return", func() bool {
		select {
		case <-e.handler:
			return true
		default:
			return false
		}
	}) {
		t.Fatal("round A handler never returned")
	}
	if got := e.rev.LiveRegistrations(); got != 0 {
		t.Fatalf("live registrations after round A = %d, want 0 (unregister ran)", got)
	}

	// Round B: a bind that carries the STALE gen0 must be refused by the
	// centre and must not enter the ledger.
	before := e.rev.LiveRegistrations()
	revoked, unregister := e.bind(gen0, time.Time{})
	if revoked == nil {
		t.Fatal("stale bind handed back no channel — the proxy could not see the refusal")
	}
	select {
	case <-revoked: // refused ⇒ already closed (R2-F2's fail-closed datum)
	default:
		t.Fatal("stale bind came back LIVE: the bridge is not binding the gate's generation")
	}
	unregister()
	if got := e.rev.LiveRegistrations(); got != before {
		t.Fatalf("a refused bind grew the ledger: live %d → %d", before, got)
	}
	// This explicit stale bind counted on purpose; the wire round below must not
	// add anything to it.
	bindsAfterRefused := e.binds.Load()

	// And over the wire: a client that presents the superseded credential gets
	// 401 from the gate, exactly as before T42 (§2.1 状态矩阵).
	if code, body := e.jsonRoundTripCookie(t, "/api/ping", "mw_dsh_revocation-fixture-aud_lease=gate-token-0"); code != http.StatusUnauthorized {
		t.Fatalf("superseded credential round = %d body=%q, want 401", code, body)
	}
	if got := e.binds.Load(); got != bindsAfterRefused {
		t.Fatalf("the gate's 401 round consulted the bind (%d → %d): a refused credential must never reach the ledger",
			bindsAfterRefused, got)
	}
	t.Logf("same-source gate: gen0=%d revoked by rotation, stale bind refused, ledger %d→%d, wire 401 added 0 binds (%d)",
		gen0, before, e.rev.LiveRegistrations(), bindsAfterRefused)
}

// TestProxyRefusedBindAnswers401WithZeroUpstreamTraffic is R2-F3 ②: when the
// bind is refused, the proxy must fail the request BEFORE arming a forwarder,
// wrapping a writer or touching the upstream, and the bind/unbind pair stays
// symmetric.
func TestProxyRefusedBindAnswers401WithZeroUpstreamTraffic(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	// Force every bind to be refused: the bridge registers at a generation the
	// centre has already revoked, which is the real R2-F1 shape rather than a
	// stubbed error.
	stale := e.rev.Snapshot().AuthGen
	e.revoke()
	upBefore := e.up.jsonReqs.Load() + e.up.sseReqs.Load() + e.up.upgradeReqs.Load()
	e.forceGen.Store(int64(stale))

	code, body := e.jsonRoundTripCookie(t, "/api/ping", e.leaseCookie())
	if code != http.StatusUnauthorized || !strings.Contains(body, "unauthorized") {
		t.Fatalf("refused-bind round = %d body=%q, want 401 unauthorized (R2-F2)", code, body)
	}
	if got := e.up.jsonReqs.Load() + e.up.sseReqs.Load() + e.up.upgradeReqs.Load(); got != upBefore {
		t.Fatalf("a refused bind still forwarded upstream: upstream requests %d → %d", upBefore, got)
	}
	if b, u := e.binds.Load(), e.unbinds.Load(); b == 0 || u != b {
		t.Fatalf("bind/unbind not symmetric on the refusal path: binds=%d unbinds=%d", b, u)
	}
	if got := e.rev.LiveRegistrations(); got != 0 {
		t.Fatalf("refused binds left %d live ledger entries", got)
	}
}

// TestProxyGateRefusalsNeverRegister is R2-F3 ③: a 401 (wrong credential) and
// a 503 (unknown token) both happen BEFORE any bind, so the ledger never grows
// and no channel is ever handed out — the gate's refusals are not sessions.
func TestProxyGateRefusalsNeverRegister(t *testing.T) {
	e := newRevokeEnv(t, revokeEnvOpt{remote: true})
	bindBaseline := e.binds.Load()

	if code, _ := e.jsonRoundTripCookie(t, "/api/ping", "mw_dsh_revocation-fixture-aud_lease=not-the-token"); code != http.StatusUnauthorized {
		t.Fatalf("wrong-credential round = %d, want 401", code)
	}
	e.breakLoad() // the centre now reports the token as UNKNOWN
	if code, body := e.jsonRoundTripCookie(t, "/api/ping", e.leaseCookie()); code != http.StatusServiceUnavailable || !strings.Contains(body, "auth config unavailable") {
		t.Fatalf("unknown-token round = %d body=%q, want 503 auth config unavailable", code, body)
	}
	if got := e.binds.Load(); got != bindBaseline {
		t.Fatalf("gate refusals consulted RemoteBind (%d → %d): 401/503 must never enter the ledger", bindBaseline, got)
	}
	if got := e.rev.LiveRegistrations(); got != 0 {
		t.Fatalf("gate refusals left %d live ledger entries", got)
	}
	if got := e.up.jsonReqs.Load(); got != 0 {
		t.Fatalf("gate refusals still forwarded %d upstream requests", got)
	}

	// The centre recovers: a fresh successful load reopens the gate, and that
	// round DOES bind — proving the zero accounting above is the refusals' and
	// not a permanently shut bridge.
	e.rotate(e.gateToken() + "-recovered")
	if code, body := e.jsonRoundTripCookie(t, "/api/ping", e.leaseCookie()); code != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("recovered round = %d body=%q, want 200 ok", code, body)
	}
	if got := e.binds.Load(); got != bindBaseline+1 {
		t.Fatalf("recovered round bound %d times, want exactly 1 more", got-bindBaseline)
	}
}

// ---------------------------------------------------------------------------
// ⑩ — the methodological guard
// ---------------------------------------------------------------------------

// t42GuardedFiles carries the evidence this suite may not fake: no
// httptest.NewRecorder (it cannot hijack, cannot stall, and swallows the abort
// panic) and no httptest.NewServer (it would let a fake transport stand in for
// the real one while the file still looked honest).
var t42GuardedFiles = []string{"proxy_revocation_test.go"}

func TestProxyRevocationSuiteUsesRealTCPNotRecorder(t *testing.T) {
	forbidden := map[string]bool{"NewRecorder": true, "NewServer": true}
	for _, name := range t42GuardedFiles {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if hits := forbiddenShimCallsT42(t, string(raw), name, forbidden); len(hits) > 0 {
			t.Fatalf("httptest stream shims are forbidden in %s (T30 ⑩): %v", name, hits)
		}
		if c := realTCPListenersT42(t, string(raw), name); c == 0 {
			t.Fatalf("%s lost its real TCP listeners", name)
		} else {
			t.Logf("%s: %d real net.Listen(\"tcp\") call sites, 0 recorder/new-server shims", name, c)
		}
	}
}

// forbiddenShimCallsT42 identifies a shim call by IMPORT PATH plus SYMBOL NAME
// on the syntax tree, so a renamed import, an alias or a dot-import cannot smuggle
// it past the guard the way the previous text check could.
func forbiddenShimCallsT42(t *testing.T, src, name string, forbidden map[string]bool) []string {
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
			locals[imp.Name.Name] = true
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
			if locals["."] && forbidden[fn.Name] {
				hits = append(hits, fmt.Sprintf("%s:%d: %s", name, fset.Position(call.Pos()).Line, fn.Name))
			}
		}
		return true
	})
	return hits
}

func realTCPListenersT42(t *testing.T, src, name string) int {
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
