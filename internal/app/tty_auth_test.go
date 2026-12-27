package app

// tty_auth_test.go — issue #143 T20 (PLAN §5.B 第 3 条, §2.2 第 3/5 条): a
// TTY WebSocket whose authentication generation has been revoked answers
// `4401 authentication revoked` and then unwinds completely, on EVERY write
// path of the handler, within at most one in-flight write of the detection.
//
// Shape of the fixture, and why it is the honest one:
//
//   - The handler mounted is the production `handleInstanceTTYWSLiveness`;
//     only the two liveness intervals are compressed (the issue #83 seam), so
//     heartbeats are observable in milliseconds instead of the 10 s default.
//   - The request reaching it is produced by the production bind path
//     `authBindAndServeRemote` — the same call withAuth makes for an
//     authenticated remote request (T14 §5.B 第 2 条). httptest dials from
//     loopback, which withAuth bypasses before it ever binds a generation, so
//     calling the binder directly is what lets the handler see the real
//     thing: a request whose `app.AuthRevokeNotify(r)` channel the authority
//     closes, and NOT `r.Context()`.
//   - Revocation is the authority's own: Refresh with a different
//     successfully-loaded token bumps authGen and detaches every registration
//     bound at the older generation (T13/T14 semantics, untouched here). No
//     token value is ever formatted by this file; assertions speak of close
//     codes, offsets, byte counts and channel states only.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/framework"
	"myworktree/internal/ws"
)

// The revoked-session wire contract, spelled here as LITERALS and deliberately
// NOT as the production constants (tester gap D3/D4): if app.go's
// ttyCloseAuthRevoked drifts to 4499, or ttyAuthRevokedReason stops being the
// fixed non-sensitive literal, these comparisons must FAIL. Reading the raw
// payload of the frame that came off the socket is the whole point — a test
// that compares the production constant against itself would stay green while
// the contract broke.
const (
	wireRevokedCloseCode   uint16 = 4401
	wireRevokedCloseReason        = "authentication revoked"
	// wireRevokedCloseFrame is the byte-exact close payload: 4401 in RFC 6455
	// big-endian is 0x11 0x31, followed by the reason with no separator, no
	// trailing newline and nothing else.
	wireRevokedCloseFrame = "\x11\x31authentication revoked"
)

// newTTYWSAuthServer builds the Server behind the unified authentication
// centre with an injected loader (no file is read, AGENTS.md §8) and returns
// the authority's own revoke button.
func newTTYWSAuthServer(t *testing.T, k *ttyHandshakeKind) (*Server, *framework.Manager, func()) {
	t.Helper()
	_, m := newLogTestServer(t, k)
	srv := &Server{instanceMgr: m, logger: log.New(&lockedLogBuffer{}, "", 0)}
	srv.authRev = authn.New()
	var loaded atomic.Value // string, never printed
	loaded.Store(authTokAlpha)
	srv.authLoader = func() (string, error) { return loaded.Load().(string), nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline auth initialise: ok=%v", res.OK)
	}
	revoke := func() {
		res := srv.AuthnCenter().Refresh(func() (string, error) { return authTokBravo, nil })
		if !res.Bumped {
			t.Fatalf("the rotation must bump authGen (ok=%v gen=%d)", res.OK, res.Gen)
		}
	}
	return srv, m, revoke
}

// mountTTYWSAuth serves the TTY route at its canonical path through the
// production bind path. preHandler runs inside the already-bound request
// immediately before the handler is entered: revoking there is the
// deterministic stand-in for a revocation landing anywhere in the
// upgrade→ready window, which is microseconds wide and otherwise unpinable.
// May be nil.
func mountTTYWSAuth(t *testing.T, srv *Server, m *framework.Manager, pingInterval, readDeadline time.Duration, preHandler func()) (string, string) {
	t.Helper()
	logOut := &lockedLogBuffer{}
	srv.logger = log.New(logOut, "", 0)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/instances/tty/ws", func(w http.ResponseWriter, r *http.Request) {
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if preHandler != nil {
				preHandler()
			}
			srv.handleInstanceTTYWSLiveness(w, r, pingInterval, readDeadline)
		})
		srv.authBindAndServeRemote(w, r, srv.AuthnCenter().Snapshot().AuthGen, next)
	})
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return strings.TrimPrefix(hs.URL, "http://"), startKindInstance(t, m, "tty-handshake")
}

// dialTTYRaw dials without consuming a frame, so a test can pin which frame
// the handler writes FIRST — the whole point of the ready-vs-4401 cases.
func dialTTYRaw(t *testing.T, addr, path string) *ws.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := ws.Dial(ctx, addr, path, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// expectSilentThenEOF asserts the peer receives no further output. A read
// that FAILS is the pass — the server closed the socket, which is the
// strongest form of "output stopped"; only an arriving frame is a failure.
func expectSilentThenEOF(t *testing.T, c *ws.Conn, d time.Duration, what string) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(d)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	type outcome struct {
		op  byte
		n   int
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		op, p, err := c.ReadMessage()
		ch <- outcome{op: op, n: len(p), err: err}
	}()
	select {
	case o := <-ch:
		_ = c.SetReadDeadline(time.Time{})
		if o.err == nil {
			t.Fatalf("%s: frame op=%d len=%d reached the peer after the revocation, want silence", what, o.op, o.n)
		}
	case <-time.After(d + 2*time.Second):
		t.Fatal("the read neither returned a frame nor failed")
	}
}

// awaitBinary reads until a BINARY frame arrives, tolerating the control
// traffic that legitimately precedes live output on this endpoint (the
// resize echo from the shared-size recompute, TEXT pings, sync frames). It
// fails on a close, because a close before the frame a test asked for means
// the connection went away for a reason the test did not ask for.
func awaitBinary(t *testing.T, c *ws.Conn, d time.Duration, what string) []byte {
	t.Helper()
	for {
		op, p := readFrame(t, c, d)
		switch op {
		case wsOpBinary:
			return p
		case wsOpText, wsOpPing:
			var ctl struct {
				Type  string `json:"type"`
				Start bool   `json:"start"`
			}
			_ = json.Unmarshal(p, &ctl)
			if ctl.Type == "sync" && !ctl.Start {
				t.Fatalf("closing sync arrived before %s: %q", what, p)
			}
		case wsOpClose:
			t.Fatalf("connection closed with code %d reason %q while waiting for %s", closeCodeOf(p), p[2:], what)
		default:
			t.Fatalf("unexpected opcode %d while waiting for %s", op, what)
		}
	}
}

// stallPeerAndConfirm puts the peer into a PROVEN stalled state and returns
// only once the stall is observable (T20 F2 — no fixed sleep, no assumption):
//
//   - the client's receive buffer is shrunk (SO_RCVBUF), so the advertised
//     window closes after far fewer bytes and the stall becomes real quickly;
//   - the peer never reads again;
//   - the poll's exit condition is the triple "live subscriber queue AT
//     capacity + drops counted + handler still registered". A producer that
//     merely runs a little ahead drains the queue and never satisfies it; a
//     dead handler fails the ttyClients term. The only state that satisfies
//     all three is a handler parked inside a frame write that cannot complete —
//     an in-flight write, which is exactly what the bound is then measured
//     against.
func stallPeerAndConfirm(t *testing.T, c *ws.Conn, k *ttyHandshakeKind, srv *Server, id, chunk string, d time.Duration) {
	t.Helper()
	if tc, ok := c.Conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(4096) // best-effort window shrink; the proof below does not depend on it
	}
	deadline := time.Now().Add(d)
	for {
		k.publish(chunk)
		queued, capacity, subs := k.queueDepth()
		dropChunks, _ := k.droppedTotals()
		if subs > 0 && capacity > 0 && queued == capacity && dropChunks > 0 {
			srv.ttyMu.Lock()
			alive := len(srv.ttyClients[id])
			srv.ttyMu.Unlock()
			if alive == 1 {
				return
			}
		}
		if time.Now().After(deadline) {
			queued, capacity, subs = k.queueDepth()
			dropChunks, _ = k.droppedTotals()
			t.Fatalf("no stalled in-flight write was ever established (queued=%d capacity=%d subs=%d droppedChunks=%d): the peer never blocked a write, so this test would pin no bound", queued, capacity, subs, dropChunks)
		}
		time.Sleep(time.Millisecond)
	}
}

// awaitStreamEnd asserts the peer's stream ENDS within d, and the ONLY
// outcomes that satisfy it are a real teardown: a delivered close frame, EOF
// or a reset (T20 F2 — "不得把 read timeout 当结束信号"). A read that times
// out mid-loop is not a failure either, it is simply "still waiting": the
// daemon's socket close can legitimately lag the handler's reclaim while the
// stack flushes what a stalled peer had no room for. What fails is the whole
// budget elapsing on an open, silent socket — the state in which the client
// cannot tell a revoked session from a live one.
func awaitStreamEnd(t *testing.T, c *ws.Conn, d time.Duration, what string) {
	t.Helper()
	deadline := time.Now().Add(d)
	slice := 200 * time.Millisecond
	for {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatalf("%s: the stream never ended within %s — open and silent, no close frame, no EOF, no reset", what, d)
		}
		if left < slice {
			slice = left
		}
		if err := c.SetReadDeadline(time.Now().Add(slice)); err != nil {
			t.Fatalf("set read deadline: %v", err)
		}
		op, _, err := c.ReadMessage()
		if err == nil {
			if ws.IsClose(op) {
				_ = c.SetReadDeadline(time.Time{})
				return // a delivered close frame is an end
			}
			continue
		}
		_ = c.SetReadDeadline(time.Time{})
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			continue // still waiting; a timeout never satisfies this assertion
		}
		return // EOF / reset: the abnormal close PLAN §2.2 第 3 条 allows a stalled peer
	}
}

// ttyHandlerSource returns the source text of handleInstanceTTYWSLiveness,
// extracted by go/parser so the span cannot silently widen to the whole file
// (issue #143 T20 F3: some properties of this handler are ordering
// properties of its own statements, and the idiomatic way to pin them in this
// repo — cf. internal/authn/poller_test.go — is against the source text).
func ttyHandlerSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "app.go", b, 0)
	if err != nil {
		t.Fatalf("parse app.go: %v", err)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "handleInstanceTTYWSLiveness" {
			continue
		}
		start := fset.Position(fn.Pos()).Offset
		end := fset.Position(fn.End()).Offset
		return string(b[start:end])
	}
	t.Fatal("handleInstanceTTYWSLiveness not found in app.go")
	return ""
}

// waitTTYClients polls the handler's ttyClients entry so a test pins WHEN the
// teardown ran, not merely that it ran eventually.
func waitTTYClients(t *testing.T, srv *Server, id string, want int, d time.Duration) time.Time {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		srv.ttyMu.Lock()
		n := len(srv.ttyClients[id])
		srv.ttyMu.Unlock()
		if n == want {
			return time.Now()
		}
		if time.Now().After(deadline) {
			t.Fatalf("ttyClients[%s] stayed at %d, want %d, within %s", id, n, want, d)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitLiveRegistrations polls the ledger until it holds `want` entries; the
// symmetric unregister is the mux's defer, so it lands just after the handler
// returns and is the proof that a revoked connection left no registration.
func waitLiveRegistrations(t *testing.T, srv *Server, want uint64, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		if n := srv.AuthnCenter().LiveRegistrations(); n == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ledger still holds %d registrations, want %d, within %s", srv.AuthnCenter().LiveRegistrations(), want, d)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestTTYWSAuthRevokedBeforeReadyAnswers4401WithoutReady pins the first
// frame of a connection whose generation is revoked while the handler is in
// its upgrade→ready window: the close, not the ready. A peer that has lost
// its authority must not be told it has a session, and the close itself runs
// under the per-write deadline armed BEFORE ready (T20), so it is bounded.
func TestTTYWSAuthRevokedBeforeReadyAnswers4401WithoutReady(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(1024)
	srv, m, revoke := newTTYWSAuthServer(t, k)
	addr, instID := mountTTYWSAuth(t, srv, m, 40*time.Millisecond, ttyReadDeadline, revoke)

	c := dialTTYRaw(t, addr, ttyWSPath(instID, "caps=sync"))
	op, p := readFrame(t, c, 5*time.Second)
	if op != wsOpClose {
		t.Fatalf("first frame op=%d payload=%q, want the 4401 close BEFORE any ready frame", op, p)
	}
	// Raw-literal assertions (D3/D4): the code and the reason read off the
	// socket are compared to literals, never to app.go's constants.
	if len(p) < 2 {
		t.Fatalf("close frame payload too short to carry a status: %v", p)
	}
	if got := binary.BigEndian.Uint16(p); got != wireRevokedCloseCode {
		t.Fatalf("close code = %d, want the literal %d", got, wireRevokedCloseCode)
	}
	if got := string(p[2:]); got != wireRevokedCloseReason {
		t.Fatalf("close reason = %q, want the fixed literal %q (no token, no lease)", got, wireRevokedCloseReason)
	}
	if got := string(p); got != wireRevokedCloseFrame {
		t.Fatalf("close payload bytes = %q, want exactly %q", got, wireRevokedCloseFrame)
	}
	// Nothing else was ever set up for this connection: no output
	// subscription, no ttyClients entry, no ledger registration.
	if n := k.subscriberCount(); n != 0 {
		t.Fatalf("a revoked connection took %d output subscriptions, want 0", n)
	}
	waitTTYClients(t, srv, instID, 0, 5*time.Second)
	waitLiveRegistrations(t, srv, 0, 5*time.Second)
}

// closeCodeOf reads the two-byte status of a close frame defensively (0 when
// the frame is short, which the assertions below report as a mismatch).
func closeCodeOf(p []byte) uint16 {
	if len(p) < 2 {
		return 0
	}
	return binary.BigEndian.Uint16(p)
}

// TestTTYWSAuthRevokedAfterReadyStopsInputAndOutput is the card's headline
// case on a healthy, writable connection: ready and the handshake complete,
// then revoked. The peer receives 4401; after that the PTY receives no
// keystroke and the socket receives no output byte, and every resource the
// handler held is gone.
func TestTTYWSAuthRevokedAfterReadyStopsInputAndOutput(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(1024)
	srv, m, revoke := newTTYWSAuthServer(t, k)
	addr, instID := mountTTYWSAuth(t, srv, m, 40*time.Millisecond, ttyReadDeadline, nil)

	c, _, _ := dialHandshake(t, addr, ttyWSPath(instID, "caps=sync"))
	k.waitSubscribers(t, 5*time.Second)

	// The live subscription is up and output is flowing, so the connection is
	// demonstrably healthy BEFORE the revocation — otherwise "4401 arrived"
	// would prove nothing about which path closed it.
	k.publish("before-revoke\n")
	if got := awaitBinary(t, c, 5*time.Second, "the pre-revocation live chunk"); string(got) != "before-revoke\n" {
		t.Fatalf("pre-revocation chunk = %q, want the live chunk", got)
	}

	// F4: keystrokes and the revocation run CONCURRENTLY, so the race the
	// msgChan guard exists for is actually produced rather than assumed. Each
	// keystroke is a distinct payload, which makes the PTY-side record a
	// sequence a test can reason about: the bytes the kind holds must be a
	// PREFIX of the bytes the client sent, and nothing sent after the
	// revocation's linearization point (the authority's bump, which closes the
	// channel the handler selects on) may reach the PTY once the handler has
	// gone away. A keystroke read before that point and forwarded before the
	// handler looked is the one in-flight action the bound allows, so the
	// post-revoke leak is counted in BYTES — every quantity below is bytes on
	// both sides of every comparison, never a frame count subtracted from a
	// byte count — bounded by the depth of the handler's own channel, and
	// asserted to stop dead at the teardown.
	stop := make(chan struct{})
	done := make(chan struct{})
	// sentMu guards the concatenated byte stream the client has actually put on
	// the wire, so "sent" is one byte quantity everywhere it is used — the
	// prefix check and the leak arithmetic both compare bytes to bytes.
	var sentMu sync.Mutex
	var sentSeq strings.Builder
	sentBytesSoFar := func() string {
		sentMu.Lock()
		defer sentMu.Unlock()
		return sentSeq.String()
	}
	// longestFrame is the widest payload this loop has sent; the leak bound is
	// the handler's 64-frame channel depth expressed in the same bytes unit.
	var longestFrame atomic.Int64
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			frame := "k" + strconv.FormatInt(int64(i), 10)
			if err := c.WriteText([]byte(frame)); err != nil {
				return
			}
			longestFrame.Store(int64(len(frame))) // non-decreasing as i grows
			sentMu.Lock()
			sentSeq.WriteString(frame)
			sentMu.Unlock()
		}
	}()

	revokeAt := time.Now()
	revoke()
	sentBytesAtRevoke := sentBytesSoFar()
	c2op, c2 := readFrame(t, c, 2*time.Second)
	close(stop)
	<-done
	if c2op != wsOpClose {
		t.Fatalf("frame after the revocation op=%d payload=%q, want the close frame", c2op, c2)
	}
	// Raw-literal assertions (D3/D4): both the two-byte status and the reason
	// text are compared to literals, and the whole frame byte-for-byte, so a
	// drift of the close code or of the reason fails HERE rather than being
	// cancelled out by the constant it is checked against.
	if len(c2) < 2 {
		t.Fatalf("close frame payload too short to carry a status: %v", c2)
	}
	if got := binary.BigEndian.Uint16(c2); got != wireRevokedCloseCode {
		t.Fatalf("close code = %d, want the literal %d", got, wireRevokedCloseCode)
	}
	if got := string(c2[2:]); got != wireRevokedCloseReason {
		t.Fatalf("close reason = %q, want the fixed literal %q (no token, no lease)", got, wireRevokedCloseReason)
	}
	if got := string(c2); got != wireRevokedCloseFrame {
		t.Fatalf("close payload bytes = %q, want exactly %q", got, wireRevokedCloseFrame)
	}
	if el := time.Since(revokeAt); el > 2*time.Second {
		t.Fatalf("the close arrived %s after the revocation, want well inside one write bound", el)
	}

	// Prefix + leak accounting around the linearization point, in bytes.
	got := k.gotInput()
	if !strings.HasPrefix(sentBytesAtRevoke, got) {
		t.Fatalf("the PTY holds %d bytes (%q), which is not a prefix of the %d bytes sent before the revocation", len(got), got, len(sentBytesAtRevoke))
	}
	inputBytesAtClose := len(k.gotInput())

	// After the teardown: no further output, and the PTY record frozen.
	k.publish("after-revoke-1\n")
	k.publish("after-revoke-2\n")
	expectSilentThenEOF(t, c, 500*time.Millisecond, "post-revocation output")
	_ = c.WriteText([]byte("ls -la\r"))
	reclaimed := waitTTYClients(t, srv, instID, 0, 5*time.Second)
	if after := len(k.gotInput()); after != inputBytesAtClose {
		t.Fatalf("the PTY received %d more bytes after the close (tail %q), want the record frozen at %d bytes", after-inputBytesAtClose, k.gotInput()[inputBytesAtClose:], inputBytesAtClose)
	}
	// The leak in front of the teardown is the in-flight allowance, bounded by
	// the depth of the handler's own channel (64 frames) expressed in bytes:
	// the bytes the PTY holds beyond everything that had been sent when the
	// generation bumped.
	if leakBytes := int64(inputBytesAtClose) - int64(len(sentBytesAtRevoke)); leakBytes > 0 {
		bound := 64 * longestFrame.Load()
		if leakBytes > bound {
			t.Fatalf("%d bytes reached the PTY beyond the %d bytes sent at the bump, want at most %d (64 frames x %d bytes)", leakBytes, len(sentBytesAtRevoke), bound, longestFrame.Load())
		}
		t.Logf("in-flight leak: %d bytes at-or-after the bump reached the PTY before the handler exited (bound %d = 64 frames x %d bytes)", leakBytes, bound, longestFrame.Load())
	}
	if reclaimed.IsZero() {
		t.Fatal("the handler was never reclaimed")
	}

	// Symmetric teardown: subscription cancelled, ttyClients entry dropped,
	// ledger unregistered — the existing defers, not a second path.
	if n := k.subscriberCount(); n != 0 {
		t.Fatalf("%d output subscriptions survived the revocation, want 0", n)
	}
	waitLiveRegistrations(t, srv, 0, 5*time.Second)
}

// TestTTYWSAuthRevokedMidReplaySuppressesRemainingChunks pins that the
// handshake replay is NOT one uninterruptible operation (§5.B 第 3 条). The
// revocation is fired inside the replay's incremental read — the instant the
// kind hands the handler a chunk it has not written yet, which the existing
// liveWriteOnce seam makes deterministic. Every write behind that read is
// gated by its own latch read, so the wire stops right there: no replay
// byte, no start-sync, no closing sync, no live subscription — only the
// close.
func TestTTYWSAuthRevokedMidReplaySuppressesRemainingChunks(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(512 * 1024)
	k.buf.Write(make([]byte, 64*1024+4096)) // two 64 KB reads' worth of replay
	srv, m, revoke := newTTYWSAuthServer(t, k)
	addr, instID := mountTTYWSAuth(t, srv, m, 40*time.Millisecond, ttyReadDeadline, nil)
	// The hook runs inside the FIRST incremental ReadLogs, before the ring
	// answers: at that instant the handler has written ready and nothing of
	// the replay.
	k.armLiveWriteOnce(revoke)

	c := dialTTYRaw(t, addr, ttyWSPath(instID, "since=0&caps=sync"))
	op, p := readFrame(t, c, 5*time.Second)
	if op != wsOpText || !strings.Contains(string(p), `"type":"ready"`) {
		t.Fatalf("frame 1 op=%d payload=%.60q, want the ready frame", op, p)
	}
	sendResize(t, c)

	for {
		op, p := readFrame(t, c, 5*time.Second)
		switch op {
		case wsOpBinary:
			t.Fatalf("%d replay bytes reached the peer after the revocation during the read", len(p))
		case wsOpText:
			var ctl struct {
				Type  string `json:"type"`
				Start bool   `json:"start"`
			}
			if err := json.Unmarshal(p, &ctl); err != nil {
				t.Fatalf("control frame %.80q is not JSON: %v", p, err)
			}
			if ctl.Type == "sync" {
				t.Fatalf("sync frame %.80q went out after the revocation — the replay was treated as one uninterruptible write", p)
			}
			// resize echo / TEXT ping: no replay bytes, tolerated.
		case wsOpPing:
		case wsOpClose:
			if got := binary.BigEndian.Uint16(p); got != wireRevokedCloseCode {
				t.Fatalf("close code = %d (reason %q), want the literal %d", got, p[2:], wireRevokedCloseCode)
			}
			if got := string(p[2:]); got != wireRevokedCloseReason {
				t.Fatalf("close reason = %q, want the fixed literal %q", got, wireRevokedCloseReason)
			}
			waitTTYClients(t, srv, instID, 0, 5*time.Second)
			waitLiveRegistrations(t, srv, 0, 5*time.Second)
			if n := k.subscriberCount(); n != 0 {
				t.Fatalf("a revoked handshake took %d live subscriptions, want 0", n)
			}
			return
		default:
			t.Fatalf("unexpected opcode %d during the replay", op)
		}
	}
}

// TestTTYWSAuthRevokedBetweenHeartbeatWritesIsCheckedPerWrite covers the
// consecutive-write legs of one heartbeat tick. The peer takes a TEXT ping,
// which proves the tick's writes are complete; the revocation is fired after
// that, so the very next frame this connection can ever receive is the close.
// With a drop-oldest subscriber the same tick also owes a pending notice, and
// that leg has its own latch read too (app.go, heartbeat flush).
func TestTTYWSAuthRevokedBetweenHeartbeatWritesIsCheckedPerWrite(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(1024)
	srv, m, revoke := newTTYWSAuthServer(t, k)
	addr, instID := mountTTYWSAuth(t, srv, m, 30*time.Millisecond, ttyReadDeadline, nil)

	c, _, _ := dialHandshake(t, addr, ttyWSPath(instID, "caps=sync,ping,overflow-notice"))
	k.waitSubscribers(t, 5*time.Second)

	// Wait for an observable TEXT ping: the tick that produced it is over,
	// so a revocation fired here lands strictly between two writes.
	for {
		op, p := readFrame(t, c, 3*time.Second)
		if op == wsOpText && strings.Contains(string(p), `"type":"ping"`) {
			break
		}
	}
	revoke()
	op, p := readFrame(t, c, 3*time.Second)
	if op != wsOpClose {
		t.Fatalf("frame after the revocation op=%d payload=%q, want the %d close", op, p, wireRevokedCloseCode)
	}
	if got := binary.BigEndian.Uint16(p); got != wireRevokedCloseCode {
		t.Fatalf("close code = %d, want the literal %d", got, wireRevokedCloseCode)
	}
	if got := string(p[2:]); got != wireRevokedCloseReason {
		t.Fatalf("close reason = %q, want the fixed literal %q", got, wireRevokedCloseReason)
	}
	// No further heartbeat, and no pending-notice flush behind the close.
	expectSilentThenEOF(t, c, 200*time.Millisecond, "post-revocation heartbeat")
	waitTTYClients(t, srv, instID, 0, 5*time.Second)
	waitLiveRegistrations(t, srv, 0, 5*time.Second)
}

// TestTTYWSAuthRevokedWithStalledPeerExitsWithinOneWriteBound is the deaf
// peer (§2.2 第 3 条, T20 F2): the peer stops reading, an in-flight frame
// write is PROVEN stalled before the revocation is fired, and the handler
// must still be released by the per-write deadline — one bound, measured from
// the revocation, no 2x grace and no fixed sleep standing in for the proof.
// The peer's side of the contract is that its stream ENDS: a delivered close
// frame, EOF or a reset — a read timeout is explicitly not accepted as the
// end signal, because a silent open socket would otherwise pass.
//
// OneWriteBound in the name is the product contract being pinned: the write
// already in flight is released by its own timeout, with no second timeout
// and no 2x grace. The assertion compares elapsed time against timeout+slack
// only because observation from outside the handler adds overhead after that
// deadline: goroutine wakeup once the socket write deadline fires, the defer
// chain up to clientHandle.Close() dropping the ttyClients entry (cancel,
// SetConnectionType, logSummary and unregisterTTYClient — lock-bounded steps;
// conn.Close runs after clientHandle.Close, so socket teardown is not on this
// path), and waitTTYClients' 5ms poll interval. slack = 100ms is ~3.5x the
// largest CI overshoot observed (28.3ms over 500ms), not another write bound.
//
// Not parallel: t.Setenv.
func TestTTYWSAuthRevokedWithStalledPeerExitsWithinOneWriteBound(t *testing.T) {
	const timeout = 500 * time.Millisecond
	t.Setenv(envTTYWriteTimeoutMS, strconv.FormatInt(int64(timeout/time.Millisecond), 10))

	k := newTTYHandshakeKind(1024)
	srv, m, revoke := newTTYWSAuthServer(t, k)
	addr, instID := mountTTYWSAuth(t, srv, m, ttyPingInterval, ttyReadDeadline, nil)
	c, _, _ := dialHandshake(t, addr, ttyWSPath(instID, "caps=sync,overflow-notice"))
	k.waitSubscribers(t, 5*time.Second)

	// The stall is confirmed by polling, not by sleeping: the subscriber queue
	// at capacity + counted drops + the handler still registered can only mean
	// a write that cannot complete (see stallPeerAndConfirm).
	// 4 KB chunks: the queue still fills (16 slots) and the write still stalls,
	// but the volume stuck in the socket at teardown stays small, so the
	// peer's side of the assertion is about the END of the stream rather than
	// about how long the daemon takes to flush half a megabyte it was never
	// allowed to send.
	stallPeerAndConfirm(t, c, k, srv, instID, strings.Repeat("x", 4*1024), 5*time.Second)

	revokeAt := time.Now()
	revoke()
	// One write bound: the write already in flight carries a deadline armed at
	// its own start, which is at most one timeout before this instant, so the
	// teardown is due no later than one timeout from the revocation (plus
	// scheduling slack, not a second timeout).
	const slack = 100 * time.Millisecond
	// Keep the poll budget strictly above the assertion bound so the detailed
	// assertion below is the primary failure point and reports the real elapsed
	// time; waitTTYClients' own deadline Fatalf is only the backstop for a
	// handler that never unwinds at all.
	reclaimed := waitTTYClients(t, srv, instID, 0, timeout+2*slack)
	if el := reclaimed.Sub(revokeAt); el > timeout+slack {
		t.Fatalf("the stalled handler was released %s after the revocation, want at most the %s write bound plus %s scheduling slack", el, timeout, slack)
	}
	// The slices below are 1 s because a FIN that follows a flushed-but-stalled
	// write can legitimately sit behind a retransmit timer; what must NOT
	// happen is the whole budget elapsing without a real end (F2).
	awaitStreamEnd(t, c, 5*time.Second, "revoked stalled peer")
	waitLiveRegistrations(t, srv, 0, 5*time.Second)
}

// TestTTYWSAuthWriteDeadlineIsArmedAheadOfEveryRevokeClose is the F3 half of
// "写 4401 时刻对端停读". A peer that has stopped reading cannot be forced to
// block on a specific 30-byte frame from test code — the send side's buffer is
// the daemon's socket, not the test's — so this property is an ORDERING
// property of the handler's own statements, and it is pinned where this repo
// pins such properties: against the source text (cf.
// internal/authn/poller_test.go's textual contract). What it kills:
//
//   - the deadline armed AFTER the pre-ready revocation check (arbitration F1,
//     the mutation that leaves the first 4401 unbounded);
//   - any disarm placed on a revoke path, which would turn a stalled peer's
//     close into the indefinite stall §5.B 第 3 条 forbids — the single
//     legitimate disarm stays where it shipped, inside the 1013
//     subscriber-overflow teardown with its documented tighter 5 s deadline.
func TestTTYWSAuthWriteDeadlineIsArmedAheadOfEveryRevokeClose(t *testing.T) {
	t.Parallel()
	src := ttyHandlerSource(t)

	arm := strings.Index(src, "conn.SetWriteTimeout(ttyWriteTimeout())")
	firstClose := strings.Index(src, "closeRevoked()")
	if arm < 0 {
		t.Fatal("the handler never arms the per-write deadline from ttyWriteTimeout()")
	}
	if firstClose < 0 {
		t.Fatal("the handler never writes the revoked close")
	}
	if arm > firstClose {
		t.Fatalf("the per-write deadline is armed %d bytes AFTER the first revoked close — that close is unbounded on a stalled peer (F1)", firstClose-arm)
	}
	// The revoked close is emitted from exactly one place, and that place is
	// behind the armed deadline.
	if n := strings.Count(src, "ttyCloseAuthRevoked"); n != 1 {
		t.Fatalf("the revoked close code appears %d times in the handler body, want exactly 1 (the single closeRevoked emission point): a second site is a second close reason on this endpoint", n)
	}
	disarm := strings.Index(src, "conn.SetWriteTimeout(0)")
	if n := strings.Count(src, "conn.SetWriteTimeout(0)"); n != 1 {
		t.Fatalf("the deadline is disarmed %d times in the handler, want exactly 1 (the documented 1013 overflow teardown)", n)
	}
	if disarm >= 0 && disarm < arm {
		t.Fatalf("the deadline is disarmed (offset %d) BEFORE it is ever armed (offset %d) — every write after that disarm would run with no bound", disarm, arm)
	}
	// F4's depth guard, pinned structurally for the same reason as F1: the
	// input fallthrough must sit BEHIND its own latch read. Behaviourally the
	// two are indistinguishable on a healthy peer (the revoke branch of the
	// select releases the handler on the same instant, so a keystroke already
	// read off the socket may legitimately be forwarded once), which is why the
	// behavioural test counts and bounds the leak instead of pretending a
	// zero-leak guarantee exists — this assertion is what kills that guard's
	// removal.
	// The anchor is the SELECT case itself, not the phrase as it also appears
	// inside the reader goroutine's comment — an anchor that matched the
	// comment would measure the wrong span and pass vacuously.
	caseIdx := strings.Index(src, "\t\tcase msg, ok := <-msgChan:\n\t\t\tif !ok {\n\t\t\t\treturn\n\t\t\t}\n")
	if caseIdx < 0 {
		t.Fatal("the msgChan select case was not found at its expected shape")
	}
	inBranch := src[caseIdx:]
	inputCall := strings.Index(inBranch, "s.instanceMgr.SendInput")
	guard := strings.Index(inBranch, "revokedNow()")
	if inputCall < 0 || guard < 0 || guard > inputCall {
		t.Fatalf("the inbound-frame latch read (offset %d) does not precede the input fallthrough to the PTY (offset %d) in the msgChan branch", guard, inputCall)
	}
	// And the overflow teardown's disarm sits behind the revoke branch, so the
	// revoke path can never inherit a disarmed deadline.
	revokeCase := strings.Index(src, "case <-revokeNotify:")
	if revokeCase < 0 || disarm < revokeCase {
		t.Fatalf("the disarm (offset %d) precedes the revoke branch (offset %d): a revoked write could then run unbounded", disarm, revokeCase)
	}
}

// TestTTYWSAuthNormalCloseReasonsUnchanged is the regression half of the
// card: adding the revoke branch must not steal any other exit. The client's
// own close still answers 1000 bye, an unrevoked connection still streams,
// and nothing on these paths ever carries 4401.
func TestTTYWSAuthNormalCloseReasonsUnchanged(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(1024)
	srv, m, _ := newTTYWSAuthServer(t, k)
	addr, instID := mountTTYWSAuth(t, srv, m, 30*time.Millisecond, ttyReadDeadline, nil)

	// caps=ping so the TEXT heartbeat leg is on the wire and observable;
	// without it the server never sends the frame this loop waits on.
	c, _, _ := dialHandshake(t, addr, ttyWSPath(instID, "caps=sync,ping"))
	k.waitSubscribers(t, 5*time.Second)
	k.publish("still-live\n")
	if got := awaitBinary(t, c, 5*time.Second, "the live chunk on an unrevoked connection"); string(got) != "still-live\n" {
		t.Fatalf("live chunk = %q, want the chunk the unrevoked connection must still receive", got)
	}
	// A heartbeat tick elapses with the authority untouched: ping / TEXT ping
	// still arrive, and no 4401 appears anywhere near them.
	sawPing := false
	for !sawPing {
		op, p := readFrame(t, c, 3*time.Second)
		if op == wsOpClose {
			t.Fatalf("an unrevoked connection was closed with code %d reason %q", closeCodeOf(p), p[2:])
		}
		if op == wsOpText && strings.Contains(string(p), `"type":"ping"`) {
			sawPing = true
		}
	}
	// The client's close still gets the documented best-effort 1000 bye.
	_ = c.WriteClose(ws.CloseMessage(1000, "bye"))
	op, p := readFrame(t, c, 5*time.Second)
	if op != wsOpClose || closeCodeOf(p) != 1000 {
		t.Fatalf("client close answered op=%d code=%d, want the 1000 echo", op, closeCodeOf(p))
	}
	waitTTYClients(t, srv, instID, 0, 5*time.Second)
	waitLiveRegistrations(t, srv, 0, 5*time.Second)
}
