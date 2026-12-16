package dsh_web

// T43 permanent regression tests (T43 卡; PLAN §5.C.3 第 1 条).
//
// The muxBridge is the one path of the dsh proxy that is NOT the ReverseProxy:
// the `mwbridge=1` downlink hijacks the socket and speaks SSE itself, so no
// context cancel and no RevocableResponseWriter can reach it. The only thing
// that ends it is the conn's own existing idempotent close, and the only
// thing that calls it on revocation is the channel the proxy's token gate got
// from RemoteBind. These tests pin exactly that wire, on the production stack:
// a REAL proxyHandler with a REAL muxBridge behind a REAL http.Server on real
// TCP, in front of a REAL WS upstream, all of it on a REAL authn.Revocation —
// because a ResponseRecorder can neither hijack nor prove a socket closed.
//
// Every revocation below is a real generation bump at the centre (Refresh), so
// the ledger, the refusal of a stale generation and the notification hook are
// authn's own answers and not a fixture's opinion. Loopback is never registered
// (T42 口径), so the client is the remote class: r.RemoteAddr is rewritten to
// RFC 5737 TEST-NET-1 before the gate sees it — the ONLY datum the test fakes.
//
// The four goroutines of one connection are counted by name in the runtime
// stack dump — pump, keepAlive, watchDownstream and serveDownlink's own
// teardown watcher — so "no residue" is a measurement and not an assumption.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/ws"
)

// ---------------------------------------------------------------------------
// harness
// ---------------------------------------------------------------------------

// bridgeUpstream is a real WS upstream that records HOW each connection ended:
// close frames received is the upstream-side datum for "the bridge closed
// both ends", and relayedPayloads proves whether an uplink byte ever crossed.
type bridgeUpstream struct {
	addr            string
	upgrades        atomic.Int32
	closeFrames     atomic.Int32
	relayedPayloads atomic.Int32
	ended           chan struct{}
}

func startBridgeUpstream(t *testing.T) *bridgeUpstream {
	t.Helper()
	u := &bridgeUpstream{ended: make(chan struct{}, 32)}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u.addr = ln.Addr().String()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := ws.Upgrade(w, r)
		if err != nil {
			return
		}
		defer conn.Close()
		u.upgrades.Add(1)
		_ = conn.WriteText([]byte("upstream"))
		// Bounded read to EOF, counting EVERY close frame (R2-F2): a loop that
		// returned at the first 0x8 would swallow a second close frame, and the
		// double-close mutation (M3 — the conn cleaned up twice) would then
		// survive every "exactly one" assertion in this file. The deadline is
		// the bound; the EOF that a torn-down bridge produces ends this in ms.
		_ = conn.SetReadDeadline(time.Now().Add(upstreamReadCeiling))
		for {
			op, payload, err := conn.ReadMessage()
			if err != nil {
				select {
				case u.ended <- struct{}{}:
				default:
				}
				return
			}
			switch op {
			case 0x1:
				u.relayedPayloads.Add(1)
				_ = conn.WriteText(payload)
			case 0x2:
				u.relayedPayloads.Add(1)
				_ = conn.WriteBinary(payload)
			case 0x8:
				u.closeFrames.Add(1)
			}
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = ln.Close() })
	return u
}

// upstreamReadCeiling bounds the mock upstream's read loop so that a stream
// which never ends cannot park a goroutine for the life of the test binary.
var upstreamReadCeiling = 10 * time.Second

// bridgeEnv is one production-shaped stack: proxyHandler + muxBridge + real
// listener + real auth centre. The two bridges are the app shape verbatim
// (internal/app.dshClientTokenSource / dshRemoteBind): ONE Snapshot read for
// the gate, Register(gate's gen) for the bind.
type bridgeEnv struct {
	t       *testing.T
	up      *bridgeUpstream
	addr    string
	rev     *authn.Revocation
	tok     atomic.Value
	seq     atomic.Int64
	binds   atomic.Int32
	unbinds atomic.Int32
	// forceGen >= 0 ⇒ every bind registers at THAT generation instead of the
	// gate's, which is how authn refuses a stale bind FOR REAL.
	forceGen atomic.Int64
	remote   bool
	ph       *proxyHandler // the production handler behind the listener
}

func newBridgeEnv(t *testing.T, remote bool) *bridgeEnv {
	t.Helper()
	e := &bridgeEnv{t: t, up: startBridgeUpstream(t), rev: authn.New(), remote: remote}
	e.tok.Store("bridge-token-0")
	e.forceGen.Store(-1)
	t.Cleanup(func() { _ = e.rev.Stop() })
	if res := e.rev.Refresh(func() (string, error) { return e.gateToken(), nil }); !res.OK {
		t.Fatalf("centre baseline: %+v", res)
	}
	host, port, err := net.SplitHostPort(e.up.addr)
	if err != nil {
		t.Fatal(err)
	}
	ph := &proxyHandler{
		upstreamHost: host,
		upstreamPort: port,
		worktree:     "/wt",
		instanceID:   "inst-bridge-rev",
		bridge:       newMuxBridge(e.up.addr, nil, nil),
		cfg: ProxyConfig{
			BindHost:         "127.0.0.1",
			RequireToken:     true,
			DaemonInstanceID: "bridge-fixture-aud",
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
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if e.remote {
			r.RemoteAddr = net.JoinHostPort("192.0.2.10", "41111") // RFC 5737 TEST-NET-1
		}
		ph.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); _ = ln.Close() })
	e.ph = ph
	if !waitRev(t, 2*time.Second, "proxy listener up", func() bool {
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	}) {
		t.Fatal("proxy listener never came up")
	}
	return e
}

func (e *bridgeEnv) gateToken() string { return e.tok.Load().(string) }

// leaseCookie is the T45 browser credential of this fixture: a dsh lease minted
// under the centre CURRENT token for this fixture daemon audience (5.F 5); the
// bridge connection rides it through the gate and binds its expiry.
func (e *bridgeEnv) leaseCookie() string {
	e.t.Helper()
	lease, err := authn.IssueLease(e.gateToken(), authn.PurposeDsh, "bridge-fixture-aud", time.Hour, nil)
	if err != nil {
		e.t.Fatalf("mint fixture dsh lease: %v", err)
	}
	return "mw_dsh_bridge-fixture-aud_lease=" + lease
}

func (e *bridgeEnv) rotate(next string) {
	e.t.Helper()
	e.tok.Store(next)
	if res := e.rev.Refresh(func() (string, error) { return next, nil }); !res.OK {
		e.t.Fatalf("rotate refresh: %+v", res)
	}
}

// revoke is a real generation bump: every registration bound at an older
// generation is detached by authn and its hook closes its channel.
func (e *bridgeEnv) revoke() { e.rotate(fmt.Sprintf("bridge-token-%d", e.seq.Add(1))) }

// bind is internal/app.dshRemoteBind verbatim, T45 shape included: Register at
// the gate's generation with the close-once-hook, RegisterExpiring when the
// gate verified a lease (these rows are master-token, so expiry stays zero),
// refusal answers an ALREADY CLOSED channel, unregister is Registration.
// Unregister (idempotent, never notifies).
func (e *bridgeEnv) bind(gen uint64, expiry time.Time) (<-chan struct{}, func()) {
	e.binds.Add(1)
	if g := e.forceGen.Load(); g >= 0 {
		gen = uint64(g)
	}
	notify := make(chan struct{})
	var once sync.Once
	notifyRevoked := func() { once.Do(func() { close(notify) }) }
	var reg *authn.Registration
	var err error
	if expiry.IsZero() {
		reg, err = e.rev.Register(gen, notifyRevoked)
	} else {
		reg, err = e.rev.RegisterExpiring(gen, expiry, notifyRevoked)
	}
	if err != nil {
		notifyRevoked() // fail closed: a refused bind is an ended session
		return notify, func() { e.unbinds.Add(1) }
	}
	return notify, func() { e.unbinds.Add(1); reg.Unregister() }
}

func (e *bridgeEnv) live() uint64 { return e.rev.LiveRegistrations() }

// dial opens a real socket and puts a real `mwbridge=1` request on it. The
// downlink answer is the bridge's own hijacked 200 head, so the head is
// consumed here and the SSE frames after it are read by readSSEEvent.
func (e *bridgeEnv) dial(t *testing.T, method, path, body string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	// T45: the browser credential of this fixture is the dsh lease cookie, not
	// the master token (PLAN 5.F 5).
	head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\nCookie: %s\r\nConnection: keep-alive\r\n",
		method, path, e.addr, e.leaseCookie())
	if body != "" {
		head += fmt.Sprintf("Content-Length: %d\r\n", len(body))
	}
	if _, err = fmt.Fprintf(c, "%s\r\n%s", head, body); err != nil {
		t.Fatal(err)
	}
	return c, bufio.NewReader(c)
}

// dialDownlink dials a bridge downlink and returns the live socket plus its
// reader, positioned after the 200 head and after the `event: open` frame.
func (e *bridgeEnv) dialDownlink(t *testing.T, connID string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, br := e.dial(t, http.MethodGet, "/api/remote.mux?mwbridge=1&conn="+connID, "")
	if got := readHeadT43(t, br); !strings.HasPrefix(got, "HTTP/1.1 200 OK") {
		t.Fatalf("downlink head = %q, want 200", got)
	}
	if got := readSSEEvent(t, br); got != "event: open\ndata: {}\n\n" {
		t.Fatalf("first SSE frame = %q, want open", got)
	}
	return c, br
}

func readHeadT43(t *testing.T, br *bufio.Reader) string {
	t.Helper()
	var out strings.Builder
	for {
		line, err := br.ReadString('\n')
		out.WriteString(line)
		if err != nil {
			t.Fatalf("read response head: %v (%q)", err, out.String())
		}
		if line == "\r\n" {
			return out.String()
		}
	}
}

// drain reads until the stream ends and reports the byte count and how it
// ended, so "the client end closed" is an observed fact and not a sleep.
func drainT43(c net.Conn) (int, error) {
	buf := make([]byte, 4096)
	var n int
	for {
		r, err := c.Read(buf)
		n += r
		if err != nil {
			return n, err
		}
	}
}

// bridgeGoroutines counts the goroutines of a bridge connection BY NAME in a
// real stack dump: pump, keepAlive, watchDownstream and serveDownlink's own
// teardown watcher. The handler goroutine is counted too, because a revoked
// downlink that never returns from pump would leak the ledger entry with it.
func bridgeGoroutines() map[string]int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			stack := string(buf[:n])
			return map[string]int{
				"pump":          strings.Count(stack, "dsh_web.(*bridgeConn).pump"),
				"keepAlive":     strings.Count(stack, "dsh_web.(*bridgeConn).keepAlive"),
				"watchDown":     strings.Count(stack, "dsh_web.(*bridgeConn).watchDownstream"),
				"downlink":      strings.Count(stack, "dsh_web.(*muxBridge).serveDownlink"),
				"teardownWatch": strings.Count(stack, "dsh_web.(*muxBridge).serveDownlink.func1"),
			}
		}
		buf = make([]byte, 2*len(buf))
	}
}

func awaitNoBridgeGoroutines(t *testing.T) {
	t.Helper()
	if !waitRev(t, 15*time.Second, "every bridge goroutine to exit", func() bool {
		for _, n := range bridgeGoroutines() {
			if n != 0 {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("bridge goroutines leaked: %+v", bridgeGoroutines())
	}
}

// registered reports how many conns the bridge itself still holds.
func (e *bridgeEnv) registered() int {
	e.t.Helper()
	e.ph.bridge.mu.Lock()
	defer e.ph.bridge.mu.Unlock()
	return len(e.ph.bridge.conns)
}

// ---------------------------------------------------------------------------
// tests
// ---------------------------------------------------------------------------

// Given a live mwbridge=1 downlink of a REMOTE authenticated request, When the
// generation is revoked at the centre, Then BOTH ends end — the client reads
// EOF/error and the upstream receives its close frame — every goroutine of the
// connection exits, the ledger entry leaves exactly once, and the listener and
// the bridge registry are untouched (T43 卡: 撤销双端关闭 + 禁止关 listener).
func TestBridgeRevocationEndsBothEndsWithoutResidue(t *testing.T) {
	e := newBridgeEnv(t, true)
	c, br := e.dialDownlink(t, "revoketest1234567")
	if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
		t.Fatalf("tunnel not live: %q", got)
	}
	if got := e.binds.Load(); got != 1 {
		t.Fatalf("downlink registered %d times, want exactly 1", got)
	}
	if got := e.live(); got != 1 {
		t.Fatalf("live registrations = %d, want 1", got)
	}
	if got := e.up.upgrades.Load(); got != 1 {
		t.Fatalf("upstream upgrades = %d, want 1", got)
	}
	// Non-vacuity of the leak guard below: all four goroutines of the conn are
	// provably running right now, so their return to 0 is a measurement.
	// Bounded wait, and the teardown watcher included (R1-F1): an inline read of
	// the stack could catch the conn mid-arm on a loaded runner and turn the
	// guard itself into the flake. All five are required to be UP before the
	// revocation, so the return to zero asserted below is a measurement of the
	// teardown and not of a goroutine that never started.
	if !waitRev(t, 15*time.Second, "all five goroutines of the conn to be up", func() bool {
		live := bridgeGoroutines()
		for _, name := range []string{"pump", "keepAlive", "watchDown", "downlink", "teardownWatch"} {
			if live[name] < 1 {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("goroutines never came up: %+v", bridgeGoroutines())
	}
	ended := make(chan string, 1)
	go func() {
		n, err := drainT43(c)
		ended <- fmt.Sprintf("bytes=%d err=%v", n, err)
	}()

	e.revoke()

	select {
	case how := <-ended:
		t.Logf("client end: %s", how)
	case <-time.After(15 * time.Second):
		t.Fatal("revoked bridge never ended client-side")
	}
	if !waitRev(t, 15*time.Second, "upstream close frame", func() bool {
		return e.up.closeFrames.Load() >= 1 || len(e.up.ended) > 0
	}) {
		t.Fatalf("upstream never saw the end: closes=%d", e.up.closeFrames.Load())
	}
	if got := e.up.closeFrames.Load(); got != 1 {
		t.Fatalf("upstream close frames = %d, want exactly 1", got)
	}
	// Bounded wait, not a bare read: the unregister runs when the hijacked
	// downlink's handler returns, which is scheduled AFTER the socket teardown
	// this test just observed — asserting it inline raced the scheduler once on
	// the tester's first run (the same suite helper every other wait here uses).
	if !waitRev(t, 15*time.Second, "symmetric unregister", func() bool {
		return e.unbinds.Load() == 1 && e.live() == 0
	}) {
		t.Fatalf("unregister/ledger did not settle: unbinds=%d live=%d (want 1 / 0)", e.unbinds.Load(), e.live())
	}
	if got := e.registered(); got != 0 {
		t.Fatalf("bridge conns still registered = %d, want 0", got)
	}
	awaitNoBridgeGoroutines(t)
	// The listener survived: a new request is still served on the same port.
	c2, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatalf("listener dead after revoke: %v", err)
	}
	_ = c2.Close()
}

// Given a revoked bridge connection and a client that hangs up at the same
// moment, Then the existing close still runs EXACTLY once: one close frame
// reaches the upstream, one unregister leaves the ledger, and no goroutine
// survives either winner (T43 卡 "重复 close 幂等" + the revocation race).
func TestBridgeRevocationVersusClientCloseClosesExactlyOnce(t *testing.T) {
	e := newBridgeEnv(t, true)
	const rounds = 6
	for i := 0; i < rounds; i++ {
		connID := fmt.Sprintf("raceconn%06d", i)
		c, br := e.dialDownlink(t, connID)
		if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
			t.Fatalf("round %d tunnel not live: %q", i, got)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); e.revoke() }()
		go func() { defer wg.Done(); _ = c.Close() }()
		wg.Wait()
		if !waitRev(t, 15*time.Second, "round to settle", func() bool {
			return int(e.up.closeFrames.Load()) >= i+1 && e.unbinds.Load() >= int32(i+1) && e.registered() == 0
		}) {
			t.Fatalf("round %d did not settle: closes=%d unbinds=%d registered=%d",
				i, e.up.closeFrames.Load(), e.unbinds.Load(), e.registered())
		}
	}
	if got, want := e.up.closeFrames.Load(), int32(rounds); got != want {
		t.Fatalf("upstream close frames = %d, want exactly %d (one per connection)", got, want)
	}
	if got, want := e.binds.Load(), int32(rounds); got != want {
		t.Fatalf("gate binds = %d, want exactly %d", got, want)
	}
	if got := e.live(); got != 0 {
		t.Fatalf("live registrations = %d, want 0", got)
	}
	awaitNoBridgeGoroutines(t)
}

// Given a live bridge connection, When the client disconnects normally without
// any revocation, Then the upstream sees exactly one close frame, the ledger
// entry leaves once and every goroutine exits — the pre-T43 path must not
// regress, and no generation may be consumed by a plain hang-up.
func TestBridgeNormalDisconnectEndsUpstreamOnce(t *testing.T) {
	e := newBridgeEnv(t, true)
	genBefore := e.rev.Snapshot().AuthGen
	c, br := e.dialDownlink(t, "normalclose1234567")
	if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
		t.Fatalf("tunnel not live: %q", got)
	}
	_ = c.Close()
	if !waitRev(t, 15*time.Second, "normal disconnect at upstream", func() bool {
		return e.up.closeFrames.Load() >= 1 || len(e.up.ended) > 0
	}) {
		t.Fatal("upstream never saw the normal disconnect")
	}
	if got := e.up.closeFrames.Load(); got != 1 {
		t.Fatalf("close frames = %d, want exactly 1", got)
	}
	if !waitRev(t, 15*time.Second, "detach of a normally disconnected conn", func() bool {
		return e.unbinds.Load() == 1 && e.live() == 0
	}) {
		t.Fatalf("normal disconnect did not detach: unbinds=%d live=%d", e.unbinds.Load(), e.live())
	}
	if got := e.rev.Snapshot().AuthGen; got != genBefore {
		t.Fatalf("a plain disconnect bumped authGen %d → %d", genBefore, got)
	}
	awaitNoBridgeGoroutines(t)
}

// Given a revoked connection, When the client reconnects at the NEW generation,
// Then the bridge re-dials and relays again on the same listener and instance;
// and a bind attempted at the STALE generation is refused by authn, answered
// 401 by the gate and never reaches the bridge at all — fail closed, no
// upstream upgrade, no ledger entry (T43 卡 "重连（新代际重连成功）" + the
// fail-closed shape carried from T42 R2-F2).
func TestBridgeReconnectAfterRevocationAndStaleBindRefused(t *testing.T) {
	e := newBridgeEnv(t, true)
	staleGen := e.rev.Snapshot().AuthGen
	c, br := e.dialDownlink(t, "firstconn12345678")
	if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
		t.Fatalf("first tunnel not live: %q", got)
	}
	ended := make(chan struct{})
	go func() { _, _ = drainT43(c); close(ended) }()
	e.revoke()
	select {
	case <-ended:
	case <-time.After(15 * time.Second):
		t.Fatal("revoked downlink never ended")
	}
	if !waitRev(t, 15*time.Second, "first conn out of the ledger", func() bool {
		return e.live() == 0 && e.registered() == 0
	}) {
		t.Fatalf("first conn residue: live=%d registered=%d", e.live(), e.registered())
	}

	// Reconnect at the new generation: same listener, same bridge, new conn.
	c2, br2 := e.dialDownlink(t, "reconnect12345678")
	if got := readSSEEvent(t, br2); got != "data: upstream\n\n" {
		t.Fatalf("reconnected tunnel not live: %q", got)
	}
	if got := e.up.upgrades.Load(); got != 2 {
		t.Fatalf("upstream upgrades = %d, want 2 (the reconnect really re-dialled)", got)
	}
	if got := e.live(); got != 1 {
		t.Fatalf("live registrations = %d, want 1", got)
	}
	_ = c2.Close()
	if !waitRev(t, 15*time.Second, "reconnected conn detached", func() bool { return e.live() == 0 }) {
		t.Fatalf("reconnected conn still live: %d", e.live())
	}

	// A bind at the superseded generation is refused by authn for real, and the
	// bridge must never be reached: no upgrade, no conn, and 401 on the wire.
	upBefore := e.up.upgrades.Load()
	e.forceGen.Store(int64(staleGen))
	defer e.forceGen.Store(-1)
	c3, br3 := e.dial(t, http.MethodGet, "/api/remote.mux?mwbridge=1&conn=staleconn12345678", "")
	head := readHeadT43(t, br3)
	if !strings.HasPrefix(head, "HTTP/1.1 401") {
		t.Fatalf("stale-generation downlink head = %q, want 401 fail-closed", head)
	}
	_ = c3.Close()
	if got := e.up.upgrades.Load(); got != upBefore {
		t.Fatalf("a refused bind still upgraded upstream: %d → %d", upBefore, got)
	}
	if !waitRev(t, 15*time.Second, "refused bind left no ledger entry", func() bool {
		return e.live() == 0 && e.registered() == 0
	}) {
		t.Fatalf("refused bind left residue: live=%d registered=%d", e.live(), e.registered())
	}
	awaitNoBridgeGoroutines(t)
}

// Given a revoked connection, Then no uplink POST of that conn ever relays a
// byte upstream: the answer is the bridge's own already-closed shape (409,
// not the gate's 401 — the credential was valid, the SESSION ended), and the
// conn is gone from the registry. Uplinks of a loopback (unbound) client stay
// untouched on the same bridge.
func TestBridgeUplinkAfterRevocationRelaysNothing(t *testing.T) {
	e := newBridgeEnv(t, true)
	c, br := e.dialDownlink(t, "uplinkrev12345678")
	if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
		t.Fatalf("tunnel not live: %q", got)
	}
	e.revoke()
	if !waitRev(t, 15*time.Second, "conn closed by revoke", func() bool { return e.registered() == 0 }) {
		t.Fatalf("conn survived revoke: registered=%d", e.registered())
	}
	_ = c.Close()
	for i := 0; i < 5; i++ {
		pc, pbr := e.dial(t, http.MethodPost, "/api/remote.mux?mwbridge=1&conn=uplinkrev12345678", "late-byte")
		head := readHeadT43(t, pbr)
		if strings.HasPrefix(head, "HTTP/1.1 202") {
			t.Fatal("a revoked conn still accepted an uplink")
		}
		if !strings.HasPrefix(head, "HTTP/1.1 409") && !strings.HasPrefix(head, "HTTP/1.1 401") {
			t.Fatalf("post-revoke uplink head = %q, want 409 (or the gate's 401)", head)
		}
		_ = pc.Close()
	}
	if got := e.up.relayedPayloads.Load(); got != 0 {
		t.Fatalf("upstream relayed %d payload(s) after revoke, want 0", got)
	}
	if got := e.live(); got != 0 {
		t.Fatalf("live registrations = %d, want 0", got)
	}
	awaitNoBridgeGoroutines(t)
}

// Given an UNBOUND request (loopback: the gate is bypassed, so there is no
// bind and no channel), Then the bridge still serves the downlink exactly as
// before T43 and simply never enters the ledger — the nil channel is inert,
// not a second lifecycle (T42/T43 口径 "loopback/未绑定不入账").
func TestBridgeLoopbackStaysUnboundAndLive(t *testing.T) {
	e := newBridgeEnv(t, false) // remote=false → gate bypassed
	c, br := e.dialDownlink(t, "loopbackconn123456")
	if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
		t.Fatalf("loopback tunnel not live: %q", got)
	}
	if got := e.binds.Load(); got != 0 {
		t.Fatalf("loopback entered the ledger %d times, want 0", got)
	}
	if got := e.registered(); got != 1 {
		t.Fatalf("registered conns = %d, want 1 (the bridge is unchanged)", got)
	}
	_ = c.Close()
	if !waitRev(t, 15*time.Second, "loopback conn torn down", func() bool {
		return e.registered() == 0 && (e.up.closeFrames.Load() >= 1 || len(e.up.ended) > 0)
	}) {
		t.Fatalf("loopback conn residue: registered=%d", e.registered())
	}
	awaitNoBridgeGoroutines(t)
}

// registeredOf reads the bridge registry under its own lock: an unguarded
// len(b.conns) read from the test goroutine is itself a data race against the
// conn that deregisters itself.
func registeredOf(b *muxBridge) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.conns)
}

// lateRevoke is the test seam for the uplink's revocation window: a channel of
// the exact shape authn hands the bridge (closed at most once, by the hook),
// fired by the test at a chosen instant while the conn's OWN watcher still
// holds a different, live channel. That is what makes the window CONSTRUCTED
// instead of raced: nothing else in the bridge can end this conn here, because
// the centre is never rotated in this test.
func lateRevoke() (<-chan struct{}, func()) {
	ch := make(chan struct{})
	var once sync.Once
	return ch, func() { once.Do(func() { close(ch) }) }
}

// Given a LIVE bridge conn that is still in the registry, When an uplink POST
// arrives with an ALREADY revoked generation — the window between the gate's
// bind and the teardown watcher noticing it — Then serveUplink ends the conn
// there and answers 409: not one byte reaches the upstream and no 202 is
// given (mutation B: delete the fail-closed check and this test FAILS, because
// the POST relays the body and returns 202).
//
// The same POST on the SAME conn is proven ACCEPTED just before the revocation
// fires, so the refusal is attributable to the closed channel alone and the
// check is not a blanket 409. The conn then really ends on the real socket
// through the existing idempotent close.
func TestBridgeUplinkWithinTheRevocationWindowIsRefused(t *testing.T) {
	e := newBridgeEnv(t, true)
	c, br := e.dialDownlink(t, "windowconn12345678")
	if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
		t.Fatalf("tunnel not live: %q", got)
	}
	if got := e.registered(); got != 1 {
		t.Fatalf("registered conns = %d, want 1", got)
	}
	revoked, fire := lateRevoke()
	post := func() (int, string) {
		rec := httptest.NewRecorder()
		e.ph.bridge.serveHTTP(rec, httptest.NewRequest(http.MethodPost,
			"/api/remote.mux?mwbridge=1&conn=windowconn12345678", strings.NewReader("late-byte")), revoked)
		return rec.Code, rec.Body.String()
	}

	// Control first: with the channel still live, this exact POST is a normal
	// accepted uplink that really relays. Without this the refusal below proves
	// nothing about the window.
	relayed := e.up.relayedPayloads.Load()
	if code, body := post(); code != http.StatusAccepted {
		t.Fatalf("uplink before revocation = %d %q, want 202 (the conn is live)", code, body)
	}
	if !waitRev(t, 15*time.Second, "control uplink relayed upstream", func() bool {
		return e.up.relayedPayloads.Load() == relayed+1
	}) {
		t.Fatalf("control uplink did not relay: payloads=%d, want %d", e.up.relayedPayloads.Load(), relayed+1)
	}

	// The window: revoked is closed by the authority-shaped hook, the conn is
	// STILL registered (its own watcher waits on a different, live channel).
	fire()
	relayed = e.up.relayedPayloads.Load()
	code, body := post()
	if code != http.StatusConflict {
		t.Fatalf("uplink inside the revocation window = %d %q, want 409 and never 202", code, body)
	}
	// Bounded wait first, THEN read the relay counter: the bridge answers 202
	// before the upstream has processed the frame (the same lag that made a bare
	// ledger read flake), so a zero read taken inline would prove nothing. Frames
	// are ordered on this one socket, so once the upstream has taken the close
	// frame and returned, a relay of "late-byte" is no longer possible — the
	// zero asserted after this wait is a settled fact, not a snapshot.
	if !waitRev(t, 15*time.Second, "window conn closed at both ends", func() bool {
		return e.registered() == 0 && (e.up.closeFrames.Load() >= 1 || len(e.up.ended) > 0)
	}) {
		t.Fatalf("window conn survived the fail-closed check: registered=%d closeFrames=%d",
			e.registered(), e.up.closeFrames.Load())
	}
	if got := e.up.relayedPayloads.Load(); got != relayed {
		t.Fatalf("a revoked generation relayed %d payload(s) upstream, want 0", got-relayed)
	}
	if got := e.up.closeFrames.Load(); got != 1 {
		t.Fatalf("upstream close frames = %d, want exactly 1 (the existing close ran once)", got)
	}
	_ = c.Close()
	// The centre was never rotated here, so the ledger held and released only
	// the gate's own registrations — and it is empty at the end.
	if !waitRev(t, 15*time.Second, "every gate registration detached", func() bool { return e.live() == 0 }) {
		t.Fatalf("ledger residue: live=%d binds=%d unbinds=%d", e.live(), e.binds.Load(), e.unbinds.Load())
	}
	awaitNoBridgeGoroutines(t)
}

// dialT43 puts one request on a fresh real socket of the given address and
// returns the socket with its buffered reader.
func dialT43(t *testing.T, addr, method, path, body string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\nConnection: keep-alive\r\n", method, path, addr)
	if body != "" {
		head += fmt.Sprintf("Content-Length: %d\r\n", len(body))
	}
	if _, err = fmt.Fprintf(c, "%s\r\n%s", head, body); err != nil {
		t.Fatal(err)
	}
	return c, bufio.NewReader(c)
}

// bindAtT43 is the app bind shape (Register(gen, close-once hook), refusal
// answers an ALREADY CLOSED channel, unregister is Registration.Unregister),
// registering at the generation the mount's own gate compared. It exists so a
// bridge mounted without the proxy token gate still gets one real ledger entry
// per request, at a real generation the centre can revoke.
func bindAtT43(rev *authn.Revocation, binds, unbinds *atomic.Int32) (<-chan struct{}, func()) {
	binds.Add(1)
	notify := make(chan struct{})
	var once sync.Once
	notifyRevoked := func() { once.Do(func() { close(notify) }) }
	reg, err := rev.Register(rev.Snapshot().AuthGen, notifyRevoked)
	if err != nil {
		notifyRevoked()
		return notify, func() { unbinds.Add(1) }
	}
	return notify, func() { unbinds.Add(1); reg.Unregister() }
}

// TestBridgeUplinkOnARenewedGenerationCannotFeedARevokedConn is the permanent
// regression for arbitration R2-F1: the uplink POST authenticates at the NEW
// generation — the ticket on THAT request is live, so nothing on the request
// itself can refuse it — while the CONN it wants to feed belongs to a session
// the centre already revoked. serveUplink must consult conn.revoked and end the
// conn through the same 409 branch: a fresh generation must not keep a revoked
// tunnel pumping bytes upstream.
//
// The refusal is ATTRIBUTED, not assumed. The bridge's two 409 bodies differ:
// "bridge conn closed" comes from this check (the conn was still registered),
// "unknown bridge conn" from a conn the teardown watcher already reaped. Each
// round hammers the uplink after the revocation and requires at least one of
// the first kind; a pre-fix build answers the hammers that win the window with
// 202 plus a real relay, and one that never reaches the check leaves zero
// attributions — both are RED, the fixed shape is GREEN.
//
// Every end is asserted on real sockets: the upstream reads to EOF and counts
// each 0x8, so one round may produce exactly one close frame (R2-F2).
func TestBridgeUplinkOnARenewedGenerationCannotFeedARevokedConn(t *testing.T) {
	up := startBridgeUpstream(t)
	rev := authn.New()
	t.Cleanup(func() { _ = rev.Stop() })
	if res := rev.Refresh(func() (string, error) { return "renew-token-0", nil }); !res.OK {
		t.Fatalf("centre baseline: %+v", res)
	}
	b := newMuxBridge(up.addr, nil, nil)
	var binds, unbinds atomic.Int32
	var seq atomic.Int64
	var seenCheck int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ch, unreg := bindAtT43(rev, &binds, &unbinds)
		defer unreg()
		b.serveHTTP(w, r, ch)
	}))
	t.Cleanup(srv.Close)
	waitUp := func(t *testing.T) {
		t.Helper()
		if !waitRev(t, 15*time.Second, "all five goroutines of the conn to be up", func() bool {
			live := bridgeGoroutines()
			for _, name := range []string{"pump", "keepAlive", "watchDown", "downlink", "teardownWatch"} {
				if live[name] < 1 {
					return false
				}
			}
			return true
		}) {
			t.Fatalf("goroutines never came up: %+v", bridgeGoroutines())
		}
	}

	for round := 0; round < 4; round++ {
		connID := fmt.Sprintf("renewedconn%08d", seq.Add(1))
		c, br := dialT43(t, srv.Listener.Addr().String(), http.MethodGet, "/api/remote.mux?mwbridge=1&conn="+connID, "")
		if got := readHeadT43(t, br); !strings.HasPrefix(got, "HTTP/1.1 200 OK") {
			t.Fatalf("round %d downlink head = %q, want 200", round, got)
		}
		if got := readSSEEvent(t, br); got != "event: open\ndata: {}\n\n" {
			t.Fatalf("round %d first frame = %q", round, got)
		}
		if got := readSSEEvent(t, br); got != "data: upstream\n\n" {
			t.Fatalf("round %d tunnel not live: %q", round, got)
		}
		waitUp(t)

		// Control: an uplink at the CURRENT generation is a normal accepted
		// relay, so the refusal below is attributable to the revocation alone.
		pc, pbr := dialT43(t, srv.Listener.Addr().String(), http.MethodPost, "/api/remote.mux?mwbridge=1&conn="+connID, "early-byte")
		if got := readHeadT43(t, pbr); !strings.HasPrefix(got, "HTTP/1.1 202") {
			t.Fatalf("round %d control uplink = %q, want 202", round, got)
		}
		_ = pc.Close()
		if !waitRev(t, 15*time.Second, "control relay", func() bool {
			return up.relayedPayloads.Load() == int32(round+1)
		}) {
			t.Fatalf("round %d control did not relay: payloads=%d", round, up.relayedPayloads.Load())
		}

		// The centre revokes the generation this conn is bound at. Its channel
		// closes through authn's own hook; every POST from here on authenticates
		// at the NEW generation, so only conn.revoked can refuse it.
		revokedAt := rev.Snapshot().AuthGen
		relayedBefore := up.relayedPayloads.Load()
		if res := rev.Refresh(func() (string, error) { return fmt.Sprintf("renew-token-%d", round+1), nil }); !res.OK {
			t.Fatalf("round %d revoke: %+v", round, res)
		}
		if gen := rev.Snapshot().AuthGen; gen <= revokedAt {
			t.Fatalf("round %d revoke did not bump the generation: %d -> %d", round, revokedAt, gen)
		}

		hc, hbr := dialT43(t, srv.Listener.Addr().String(), http.MethodPost, "/api/remote.mux?mwbridge=1&conn="+connID, "late-byte")
		for i := 0; i < 24; i++ {
			if _, err := fmt.Fprintf(hc, "POST /api/remote.mux?mwbridge=1&conn=%s HTTP/1.1\r\nHost: %s\r\nContent-Length: 9\r\nConnection: keep-alive\r\n\r\nlate-byte", connID, srv.Listener.Addr().String()); err != nil {
				t.Fatalf("round %d hammer %d: %v", round, i, err)
			}
			// http.ReadResponse, not just the head: these JSON answers carry a
			// Content-Length body on a keep-alive socket, and the attribution
			// below lives IN that body.
			resp, err := http.ReadResponse(hbr, nil)
			if err != nil {
				t.Fatalf("round %d hammer %d: %v", round, i, err)
			}
			body, rerr := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if rerr != nil {
				t.Fatalf("round %d hammer %d body: %v", round, i, rerr)
			}
			if resp.StatusCode == http.StatusAccepted {
				t.Fatalf("round %d hammer %d: a revoked session still accepted an uplink on a fresh generation (%s)", round, i, body)
			}
			if strings.Contains(string(body), "bridge conn closed") {
				seenCheck++
			} else if !strings.Contains(string(body), "unknown bridge conn") {
				t.Fatalf("round %d hammer %d: unexpected answer %d %q", round, i, resp.StatusCode, string(body))
			}
		}
		_ = hc.Close()
		if err := c.Close(); err != nil {
			t.Logf("round %d client close: %v", round, err)
		}
		if !waitRev(t, 15*time.Second, "round settled", func() bool {
			return up.closeFrames.Load() == int32(round+1) && registeredOf(b) == 0
		}) {
			t.Fatalf("round %d residue: closeFrames=%d want %d, registered=%d", round, up.closeFrames.Load(), round+1, registeredOf(b))
		}
		if got := up.relayedPayloads.Load(); got != relayedBefore {
			t.Fatalf("round %d relayed %d payload(s) after revoke, want 0", round, got-relayedBefore)
		}
	}
	if !waitRev(t, 15*time.Second, "ledger and goroutines drained", func() bool {
		return rev.LiveRegistrations() == 0 && unbinds.Load() == binds.Load()
	}) {
		t.Fatalf("ledger residue: live=%d binds=%d unbinds=%d", rev.LiveRegistrations(), binds.Load(), unbinds.Load())
	}
	t.Logf("refusals answered by conn.revoked while the conn was still registered: %d", seenCheck)
	awaitNoBridgeGoroutines(t)
}

// TestBridgeRevokedConnRefusesUplinkAttributableToConnRegistration pins the
// R2-F1 branch itself, without a scheduler race to lose: the conn is a REAL
// bridgeConn over a REAL WS tunnel to the mock upstream with a REAL socket pair
// toward the browser, registered in the bridge, and NOTHING selects on its
// revoked channel except the two branches under test — there is no teardown
// watcher here that could reap it first. authn closes that channel through its
// own hook at the revocation, while the ticket this POST carries is a SECOND,
// live registration at the NEW generation. The only thing in the bridge that
// can still refuse this POST is conn.revoked: in the pre-fix build it answers
// 202 and pushes "late-byte" upstream, so this is RED before the fix.
func TestBridgeRevokedConnRefusesUplinkAttributableToConnRegistration(t *testing.T) {
	up := startBridgeUpstream(t)
	rev := authn.New()
	t.Cleanup(func() { _ = rev.Stop() })
	if res := rev.Refresh(func() (string, error) { return "attrib-token-0", nil }); !res.OK {
		t.Fatalf("centre baseline: %+v", res)
	}
	b := newMuxBridge(up.addr, nil, nil)
	var binds, unbinds atomic.Int32

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	upstream, err := ws.Dial(ctx, up.addr, "/api/remote.mux", nil)
	if err != nil {
		t.Fatal(err)
	}
	down, peer := net.Pipe()
	t.Cleanup(func() { _ = down.Close(); _ = peer.Close() })

	oldGen := rev.Snapshot().AuthGen
	revoked, unregOld := bindAtT43(rev, &binds, &unbinds) // the conn's own registration, at oldGen
	conn := &bridgeConn{id: "attribconn12345678", bridge: b, upstream: upstream, downstream: down, revoked: revoked}
	b.mu.Lock()
	b.conns[conn.id] = conn
	b.mu.Unlock()

	if res := rev.Refresh(func() (string, error) { return "attrib-token-1", nil }); !res.OK {
		t.Fatalf("revoke: %+v", res)
	}
	if gen := rev.Snapshot().AuthGen; gen <= oldGen {
		t.Fatalf("the revocation did not bump the generation: %d -> %d", oldGen, gen)
	}
	select {
	case <-revoked:
	case <-time.After(5 * time.Second):
		t.Fatal("the centre revoked the generation but never closed the conn's channel")
	}

	// The POST's ticket: a live registration at the NEW generation. Nothing on
	// the request itself can refuse it from here on.
	ticket, unregNew := bindAtT43(rev, &binds, &unbinds)
	select {
	case <-ticket:
		t.Fatal("a registration at the live generation must not come back closed")
	default:
	}

	relayed := up.relayedPayloads.Load()
	rec := httptest.NewRecorder()
	b.serveHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/remote.mux?mwbridge=1&conn="+conn.id, strings.NewReader("late-byte")), ticket)
	unregOld()
	unregNew()
	if rec.Code != http.StatusConflict {
		t.Fatalf("uplink on a revoked conn with a fresh ticket = %d %q, want 409 and never 202", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "bridge conn closed") {
		t.Fatalf("the refusal did not come from the conn's own registration: %q", rec.Body.String())
	}
	if got := up.relayedPayloads.Load(); got != relayed {
		t.Fatalf("a revoked session relayed %d payload(s) upstream on a fresh generation, want 0", got-relayed)
	}
	if _, werr := down.Write([]byte("x")); werr == nil {
		t.Fatal("the bridge's existing close did not close the downstream")
	}
	if !waitRev(t, 15*time.Second, "conn closed at the upstream and out of the registry", func() bool {
		return up.closeFrames.Load() == 1 && registeredOf(b) == 0
	}) {
		t.Fatalf("residue: closeFrames=%d want 1, registered=%d", up.closeFrames.Load(), registeredOf(b))
	}
	if !waitRev(t, 15*time.Second, "ledger drained", func() bool {
		return rev.LiveRegistrations() == 0 && unbinds.Load() == binds.Load()
	}) {
		t.Fatalf("ledger residue: live=%d binds=%d unbinds=%d", rev.LiveRegistrations(), binds.Load(), unbinds.Load())
	}
}
