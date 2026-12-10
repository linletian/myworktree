package authn

// T31 tests for the auth-aware hijack helper. Method is inherited verbatim from
// the T30 sandbox evidence (VALIDATION.md T30 节, permanent list items ⑤⑥⑦⑨⑩):
// every hijack, stall and deadline assertion runs over a REAL TCP listener,
// because httptest.NewRecorder cannot hijack ("can't switch protocols using
// non-Hijacker ResponseWriter"), can never block a write, and swallows the
// copyResponse panic — a green Recorder test here would prove nothing.
//
// Every scenario that claims "would hang without the helper" carries a control
// observation (the handler must still be parked when revocation is issued), so
// the assertions measure an exit rather than a fast machine.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const upgradeResponse = "HTTP/1.1 101 Switching Protocols\r\n" +
	"Upgrade: websocket\r\nConnection: Upgrade\r\nX-T31: ok\r\n\r\n"

var stallChunk = make([]byte, 256<<10) // fills an 8 KiB peer window in one write

// --- test doubles -------------------------------------------------------------

// countedConn counts the Close calls it receives, so "the wrapper closes at most
// once" is a number a test reads instead of a claim it must trust. It also
// records the identity of the goroutine that performed the one Close, which is
// what lets a test tell a synchronous close (the revoked-first branch, closing on
// the hijacking goroutine before Hijack returns) from an asynchronous one (a
// watcher that happens to get there eventually).
type countedConn struct {
	net.Conn
	closes   atomic.Int32
	closeGID atomic.Uint64
}

func (c *countedConn) Close() error {
	c.closeGID.Store(goroutineID())
	if c.closes.Add(1) == 1 {
		return c.Conn.Close()
	}
	return nil
}

// goroutineID is the standard in-test idiom for "who ran this": the runtime
// prints the goroutine id on the first line of its stack. Recording it at Close
// time is what turns "closed synchronously, before Hijack returned" into a checked
// fact — a transient watcher goroutine has a different id, so it can no longer
// pass by simply being fast.
func goroutineID() uint64 {
	b := make([]byte, 64)
	b = b[:runtime.Stack(b, false)]
	b = bytes.TrimPrefix(b, []byte("goroutine "))
	if i := bytes.IndexByte(b, ' '); i >= 0 {
		b = b[:i]
	}
	id, _ := strconv.ParseUint(string(b), 10, 64)
	return id
}

// failingConn always fails Close, and counts the attempts it was asked to make:
// it pins that a failed close is reported, never panicked on, and never retried
// by a later caller.
type failingConn struct {
	net.Conn
	closes atomic.Int32
	err    error
}

func (c *failingConn) Close() error {
	if c.closes.Add(1) == 1 {
		_ = c.Conn.Close()
	}
	return c.err
}

type hijackResult struct {
	conn net.Conn
	bw   *bufio.Writer
}

// fakeRW is an in-process ResponseWriter used only for the assertions that need
// to hand out an observable connection (close counting, error passthrough).
// Everything that depends on kernel buffering lives in the real-TCP tests.
type fakeRW struct {
	header      http.Header
	out         chan hijackResult
	fail        error
	forced      net.Conn     // when set, Hijack hands this out instead of a fresh pipe
	delegations atomic.Int32 // how many times the wrapped Hijack was actually reached
}

func newFakeRW(fail error) *fakeRW {
	return &fakeRW{header: http.Header{}, out: make(chan hijackResult, 8), fail: fail}
}

func (w *fakeRW) Header() http.Header         { return w.header }
func (w *fakeRW) WriteHeader(int)             {}
func (w *fakeRW) Write(b []byte) (int, error) { return len(b), nil }

func (w *fakeRW) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.delegations.Add(1)
	if w.fail != nil {
		return nil, nil, w.fail
	}
	conn := w.forced
	if conn == nil {
		c, peer := net.Pipe()
		conn = &countedConn{Conn: c}
		w.out <- hijackResult{conn: conn, bw: bufio.NewWriter(peer)}
	}
	return conn, bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn)), nil
}

// plainRW has no Hijack at all: it proves the wrapper forwards a hijack failure
// unchanged instead of inventing a half-hijacked state.
type plainRW struct{ header http.Header }

func (w *plainRW) Header() http.Header         { return w.header }
func (w *plainRW) WriteHeader(int)             {}
func (w *plainRW) Write(b []byte) (int, error) { return len(b), nil }

// --- real TCP scaffolding ---------------------------------------------------

type testServer struct {
	addr string
	srv  *http.Server
}

// startServer binds a real listener and returns the goroutine baseline taken
// before anything of this test exists. tinyBuffers shrinks the socket buffers so
// a peer that stops reading blocks the writer within one 256 KiB chunk — the
// T30 q4 stall shape.
func startServer(t *testing.T, h http.Handler, tinyBuffers bool) (*testServer, int) {
	t.Helper()
	baseline := runtime.NumGoroutine()
	lc := net.ListenConfig{}
	if tinyBuffers {
		lc.Control = func(_, _ string, c syscall.RawConn) error {
			var serr error
			if err := c.Control(func(fd uintptr) {
				if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 8192); e != nil {
					serr = e
				}
				if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_SNDBUF, 8192); e != nil {
					serr = e
				}
			}); err != nil {
				return err
			}
			return serr
		}
	}
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &testServer{addr: ln.Addr().String(), srv: srv}, baseline
}

// dialStalled connects with a tiny receive window and never reads, so the
// server's downstream writes block.
func dialStalled(t *testing.T, addr string) net.Conn {
	t.Helper()
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) {
			if e := syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 8192); e != nil {
				serr = e
			}
		}); err != nil {
			return err
		}
		return serr
	}}
	c, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func sendRequest(t *testing.T, c net.Conn, path string, upgrade bool) {
	t.Helper()
	req := "GET " + path + " HTTP/1.1\r\nHost: 127.0.0.1\r\n"
	if upgrade {
		req += "Upgrade: websocket\r\nConnection: Upgrade\r\n"
	}
	if _, err := io.WriteString(c, req+"\r\n"); err != nil {
		t.Fatalf("write request: %v", err)
	}
}

func waitGoroutinesAtMost(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		cur := runtime.NumGoroutine()
		if cur <= baseline {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine residue: baseline %d, still %d", baseline, cur)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitCloseCount(t *testing.T, c *countedConn, want int32) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := c.closes.Load()
		if got >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("close count: want %d, got %d", want, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func upgradeHandshake(t *testing.T, br *bufio.Reader) {
	t.Helper()
	line, err := br.ReadString('\n')
	if err != nil || !strings.Contains(line, "101") {
		t.Fatalf("upgrade status: %q err=%v", line, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("upgrade headers: %v", err)
		}
		if line == "\r\n" {
			return
		}
	}
}

// readUntil keeps reading until the stream contains want, re-arming the read
// deadline on every chunk: a flushing server keeps producing data, while a
// keep-alive connection never closes, so waiting for EOF is not an option.
func readUntil(t *testing.T, c net.Conn, br *bufio.Reader, want string) string {
	t.Helper()
	buf := make([]byte, 4096)
	acc := make([]byte, 0, 4096)
	for {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, err := br.Read(buf)
		acc = append(acc, buf[:n]...)
		if strings.Contains(string(acc), want) {
			return string(acc)
		}
		if err != nil {
			t.Fatalf("read until %q: %v (read so far %q)", want, err, acc)
		}
	}
}

// staticLoader is the test Loader: these tokens are literals invented by the
// test, meaningful only as "a different string means a new generation".
func staticLoader(token string) Loader {
	return func() (string, error) { return token, nil }
}

// hijackedBack performs the hijack the way a proxy does — through the wrapper —
// and reads the captured connection back off the fake, so no test races the
// fake's own fields.
func hijackedBack(t *testing.T, rw *RevocableResponseWriter, fake *fakeRW) (net.Conn, error) {
	t.Helper()
	conn, _, err := rw.Hijack()
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, errors.New("hijack returned a nil conn")
	}
	return conn, nil
}

func counted(t *testing.T, conn net.Conn) *countedConn {
	t.Helper()
	cc, ok := conn.(*countedConn)
	if !ok {
		t.Fatalf("captured conn is %T, want the counted double", conn)
	}
	return cc
}

// --- capability passthrough -------------------------------------------------

// TestRevocableWriterPassesThroughWriteFlushReadFrom pins WriteHeader/Write/
// Flush/ReadFrom/Unwrap over a real connection: no buffering, no reordering, no
// lost flush, and the header map stays the server's own.
func TestRevocableWriterPassesThroughWriteFlushReadFrom(t *testing.T) {
	srv, baseline := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := NewRevocableResponseWriter(w, r.Context(), nil)
		if rw.Unwrap() != w {
			t.Error("Unwrap must hand back the wrapped writer for ResponseController")
		}
		rw.Header().Set("Content-Type", "text/event-stream")
		rw.Header().Set("X-T31", "passthrough")
		if w.Header().Get("X-T31") != "passthrough" {
			t.Error("Header() must return the wrapped writer's own map")
		}
		rw.WriteHeader(200)
		if _, err := rw.Write([]byte("first")); err != nil {
			t.Errorf("write first: %v", err)
		}
		rw.Flush()
		time.Sleep(150 * time.Millisecond)
		if _, err := rw.Write([]byte("second")); err != nil {
			t.Errorf("write second: %v", err)
		}
		rw.Flush()
		if n, err := rw.ReadFrom(strings.NewReader("third")); err != nil || n != 5 {
			t.Errorf("ReadFrom: n=%d err=%v", n, err)
		}
		rw.Flush()
	}), false)

	c, err := net.Dial("tcp", srv.addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	sendRequest(t, c, "/plain", false)
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, "200 OK") {
		t.Fatalf("status: %q err=%v", status, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("headers: %v", err)
		}
		if line == "\r\n" {
			break
		}
	}
	// A flush must reach the socket before the handler's 150 ms pause: reading
	// now must return data, not time out.
	t0 := time.Now()
	body := make([]byte, 64)
	n, err := br.Read(body)
	if err != nil {
		t.Fatalf("read flushed body: %v", err)
	}
	if el := time.Since(t0); el > 120*time.Millisecond {
		t.Errorf("flush not visible before the pause: first read took %v", el)
	}
	if !strings.Contains(string(body[:n]), "first") {
		t.Errorf("first chunk missing: %q", body[:n])
	}
	// The connection stays keep-alive open after the handler returns, so the
	// client reads forward until it has seen both later chunks instead of
	// waiting for an EOF that HTTP/1.1 chunked framing never sends.
	rest := readUntil(t, c, br, "third")
	if !strings.Contains(rest, "second") {
		t.Errorf("later chunks missing: %q", rest)
	}
	_ = c.Close()
	_ = srv.srv.Close()
	waitGoroutinesAtMost(t, baseline) // never hijacked: nothing may be armed
}

// TestRevocableWriterKeepsSetWriteDeadlineReachable is scenario ⑦: a stalled
// plain stream is freed by a write deadline that has to travel through the
// wrapper's Unwrap chain to reach the connection.
func TestRevocableWriterKeepsSetWriteDeadlineReachable(t *testing.T) {
	done := make(chan error, 1)
	srv, baseline := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := NewRevocableResponseWriter(w, r.Context(), nil)
		rc := http.NewResponseController(rw)
		if err := rc.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
			done <- err
			return
		}
		rw.WriteHeader(200)
		for i := 0; i < 1<<20; i++ {
			if _, err := rw.Write(stallChunk); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}), true)

	c := dialStalled(t, srv.addr)
	sendRequest(t, c, "/plain", false)
	select {
	case err := <-done:
		t.Fatalf("handler returned before any write could block: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	err := <-done
	if err == nil {
		t.Fatal("a stalled write must fail once the deadline passes")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) && !strings.Contains(err.Error(), "i/o timeout") {
		t.Errorf("expected a deadline error through the Unwrap chain, got %v", err)
	}
	_ = srv.srv.Close()
	waitGoroutinesAtMost(t, baseline)
}

// --- real hijack -----------------------------------------------------------

// TestRevocableWriterRealHijackStreamsAndRevokes proves that revoking a request
// that already hijacked the downstream ends the stream: the handler exits on its
// own write error, not on a context cancellation.
func TestRevocableWriterRealHijackStreamsAndRevokes(t *testing.T) {
	revoked := make(chan struct{})
	entered := make(chan struct{}, 1)
	type exit struct {
		err     error
		ctxDone bool
	}
	done := make(chan exit, 1)

	srv, baseline := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := NewRevocableResponseWriter(w, r.Context(), revoked)
		conn, _, err := rw.Hijack()
		if err != nil {
			done <- exit{err: err}
			return
		}
		if _, err := conn.Write([]byte(upgradeResponse)); err != nil {
			done <- exit{err: err}
			return
		}
		entered <- struct{}{}
		for i := 0; i < 1<<20; i++ {
			if _, err := conn.Write([]byte("ping\n")); err != nil {
				done <- exit{err: err}
				return
			}
			select {
			case <-r.Context().Done():
				done <- exit{ctxDone: true}
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
		done <- exit{}
	}), false)

	c, err := net.Dial("tcp", srv.addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	sendRequest(t, c, "/ws", true)
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	upgradeHandshake(t, br)
	<-entered
	if b, err := br.ReadString('\n'); err != nil || b != "ping\n" {
		t.Fatalf("first frame: %q err=%v", b, err)
	}

	revAt := time.Now()
	close(revoked)
	select {
	case e := <-done:
		if el := time.Since(revAt); el > time.Second {
			t.Errorf("handler exit took %v after revocation", el)
		}
		if e.ctxDone {
			t.Error("handler must exit on the closed conn, not on ctx cancellation")
		}
		if e.err == nil {
			t.Error("writing to a revoked conn must fail")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler still parked after revocation: the hijacked conn was not closed")
	}
	if _, err := br.ReadString('\n'); err == nil {
		t.Error("the client must see the conn end")
	}
	_ = c.Close()
	_ = srv.srv.Close()
	waitGoroutinesAtMost(t, baseline)
}

// TestRevocableWriterRevokeUnblocksStalledDownstream is scenario ⑥ over a real
// socket: the peer stops reading, the handler parks in a 256 KiB write that no
// cancellation can interrupt (T30 q4-upgrade-cancel), and revocation frees it by
// closing the captured connection.
func TestRevocableWriterRevokeUnblocksStalledDownstream(t *testing.T) {
	revoked := make(chan struct{})
	writing := make(chan struct{}, 1)
	done := make(chan error, 1)

	srv, baseline := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := NewRevocableResponseWriter(w, r.Context(), revoked)
		conn, _, err := rw.Hijack()
		if err != nil {
			done <- err
			return
		}
		if _, err := conn.Write([]byte(upgradeResponse)); err != nil {
			done <- err
			return
		}
		// Announced before the loop on purpose: the write that parks the handler
		// never returns to announce anything itself (T30 q4-upgrade-cancel).
		writing <- struct{}{}
		for i := 0; i < 1<<20; i++ {
			if _, err := conn.Write(stallChunk); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}), true)

	c := dialStalled(t, srv.addr)
	sendRequest(t, c, "/ws", true)
	select {
	case <-writing:
	case err := <-done:
		t.Fatalf("handler exited before stalling: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("handler never started writing")
	}
	// Control observation (permanent list item ⑨): until the revocation is
	// issued the handler must stay parked, otherwise the next assertion would be
	// measuring a fast machine instead of the Close.
	select {
	case err := <-done:
		t.Fatalf("handler exited without revocation, so the stall is not reproducible: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	revAt := time.Now()
	close(revoked)
	select {
	case err := <-done:
		el := time.Since(revAt)
		if err == nil {
			t.Error("the stalled write must fail once the conn is closed")
		}
		if el > time.Second {
			t.Errorf("handler exit took %v after revocation", el)
		}
		t.Logf("stalled downstream freed by Close of the captured conn in %v (err=%v)", el, err)
	case <-time.After(2 * time.Second):
		t.Fatal("handler still parked 2s after revocation")
	}
	_ = c.Close()
	_ = srv.srv.Close()
	waitGoroutinesAtMost(t, baseline)
}

// --- revocation / hijack race -----------------------------------------------

// TestRevocableWriterRevokedBeforeHijackClosesImmediately pins the first
// direction of the race: the revocation arrives while there is no connection yet,
// so the connection captured at the next Hijack is closed on the spot and no
// watcher goroutine is armed.
func TestRevocableWriterRevokedBeforeHijackClosesImmediately(t *testing.T) {
	revoked := make(chan struct{})
	close(revoked) // revoked first
	fake := newFakeRW(nil)
	baseline := runtime.NumGoroutine()
	callerGID := goroutineID() // the goroutine that will call Hijack

	rw := NewRevocableResponseWriter(fake, context.Background(), revoked)
	conn, err := hijackedBack(t, rw, fake)
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	cc := counted(t, conn)
	// Synchronicity, not eventualness: the revoked-first branch closes on THIS
	// goroutine before Hijack hands the connection back, so the count is already 1
	// at that instant and the recorded closer is this goroutine. A "just always arm
	// a watcher" variant reaches the same end state a microsecond later — which is
	// precisely what must not be accepted, because between Hijack returning and that
	// watcher being scheduled the proxy is free to write frames onto a connection
	// the authority has already revoked.
	if n := cc.closes.Load(); n != 1 {
		t.Fatalf("close count at Hijack return = %d, want 1 already (inline close, not a watcher)", n)
	}
	if got := cc.closeGID.Load(); got != callerGID {
		t.Fatalf("closed by goroutine %d, want the hijacking goroutine %d: the revoked-first close must be synchronous", got, callerGID)
	}
	if _, err := conn.Write([]byte("x")); err == nil {
		t.Error("a conn captured after revocation must already be closed")
	}
	if cur := runtime.NumGoroutine(); cur > baseline {
		t.Fatalf("revoked-before-hijack must arm no watcher goroutine: %d -> %d", baseline, cur)
	}
}

// TestRevocableWriterConcurrentRevokeAndHijackClosesOnce drives both directions
// of the race at once, together with concurrent explicit closes: exactly one
// underlying Close per hijack, in every round.
func TestRevocableWriterConcurrentRevokeAndHijackClosesOnce(t *testing.T) {
	for round := 0; round < 50; round++ {
		revoked := make(chan struct{})
		fake := newFakeRW(nil)
		rw := NewRevocableResponseWriter(fake, context.Background(), revoked)

		var wg sync.WaitGroup
		for i := 0; i < 3; i++ {
			wg.Add(1)
			go func() { defer wg.Done(); _ = rw.CloseHijacked() }()
		}
		wg.Add(1)
		go func() { defer wg.Done(); close(revoked) }()

		conn, err := hijackedBack(t, rw, fake)
		if err != nil {
			t.Fatalf("round %d hijack: %v", round, err)
		}
		cc := counted(t, conn)
		wg.Wait()
		waitCloseCount(t, cc, 1)
		time.Sleep(20 * time.Millisecond) // let a would-be second close show up
		if n := cc.closes.Load(); n != 1 {
			t.Fatalf("round %d: close count = %d, want exactly 1", round, n)
		}
	}
}

// TestRevocableWriterCloseIsIdempotent pins the no-op repeat, the never-hijacked
// case, and that a failing Close is recorded and returned instead of panicking.
func TestRevocableWriterCloseIsIdempotent(t *testing.T) {
	fake := newFakeRW(nil)
	rw := NewRevocableResponseWriter(fake, context.Background(), make(chan struct{}))
	if err := rw.CloseHijacked(); err != nil {
		t.Errorf("close before hijack must be a no-op, got %v", err)
	}
	conn, err := hijackedBack(t, rw, fake)
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	cc := counted(t, conn)
	if err := rw.CloseHijacked(); err != nil {
		t.Errorf("first close: %v", err)
	}
	for i := 0; i < 4; i++ {
		if err := rw.CloseHijacked(); err != nil {
			t.Errorf("repeat close %d: %v", i, err)
		}
	}
	if n := cc.closes.Load(); n != 1 {
		t.Errorf("close count = %d, want exactly 1", n)
	}

	// A Close that fails is reported to the caller that ran it, recorded on the
	// helper, and a repeat call performs no second attempt while still telling the
	// caller how the one attempt went: nothing panics anywhere.
	boom := errors.New("close boom")
	c, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	failing := &failingConn{Conn: c, err: boom}
	fake2 := newFakeRW(nil)
	fake2.forced = failing
	rw2 := NewRevocableResponseWriter(fake2, context.Background(), nil)
	if _, err := hijackedBack(t, rw2, fake2); err != nil {
		t.Fatalf("hijack failing conn: %v", err)
	}
	if err := rw2.CloseHijacked(); !errors.Is(err, boom) {
		t.Errorf("failing close = %v, want it reported as %v", err, boom)
	}
	if err := rw2.CloseHijacked(); !errors.Is(err, boom) {
		t.Errorf("repeat close must report the recorded outcome, got %v", err)
	}
	if n := failing.closes.Load(); n != 1 {
		t.Errorf("failing conn close count = %d, want exactly 1", n)
	}
}

// TestRevocableWriterHijackErrorPassesThrough pins that a writer which cannot
// hijack still cannot hijack because of the wrapper, and that nothing is captured
// or closed on that path.
func TestRevocableWriterHijackErrorPassesThrough(t *testing.T) {
	plain := &plainRW{header: http.Header{}}
	rw := NewRevocableResponseWriter(plain, context.Background(), make(chan struct{}))
	conn, brw, err := rw.Hijack()
	if !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("hijack error = %v, want http.ErrNotSupported passed through", err)
	}
	if conn != nil || brw != nil {
		t.Error("a failed hijack must hand back nothing")
	}
	if err := rw.CloseHijacked(); err != nil {
		t.Errorf("nothing was captured, so close must be a no-op, got %v", err)
	}
}

// TestRevocableWriterRegistryRevocationClosesHijackedConn wires the helper to
// the real authority through the T14 binding shape — one ledger entry and one
// non-blocking hook that closes the notification channel — and proves a token
// rotation over the wire ends the hijacked stream and leaves no ledger, timer or
// goroutine residue.
func TestRevocableWriterRegistryRevocationClosesHijackedConn(t *testing.T) {
	rev := New()
	if res := rev.Refresh(staticLoader("alpha")); !res.OK || !res.Initialized || res.Bumped {
		t.Fatalf("baseline refresh: %+v", res)
	}
	gen := rev.Snapshot().AuthGen

	notify := make(chan struct{})
	reg, err := rev.Register(gen, func() { close(notify) })
	if err != nil {
		t.Fatalf("register gen %d: %v", gen, err)
	}

	done := make(chan error, 1)
	entered := make(chan struct{}, 1)
	srv, baseline := startServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := NewRevocableResponseWriter(w, r.Context(), notify)
		conn, _, err := rw.Hijack()
		if err != nil {
			done <- err
			return
		}
		if _, err := conn.Write([]byte(upgradeResponse)); err != nil {
			done <- err
			return
		}
		entered <- struct{}{}
		for i := 0; i < 1<<20; i++ {
			if _, err := conn.Write([]byte("frame\n")); err != nil {
				done <- err
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		done <- nil
	}), false)

	c, err := net.Dial("tcp", srv.addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	sendRequest(t, c, "/ws", true)
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	upgradeHandshake(t, br)
	<-entered
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatalf("first frame: %v", err)
	}

	revAt := time.Now()
	if res := rev.Refresh(staticLoader("beta")); !res.Bumped || res.RevokedConns != 1 {
		t.Fatalf("revoking refresh: bumped=%v revoked=%d", res.Bumped, res.RevokedConns)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("the hijacked write must fail once the authority revokes")
		}
		if el := time.Since(revAt); el > time.Second {
			t.Errorf("handler exit took %v after revocation", el)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("registry revocation did not reach the hijacked connection")
	}
	if !reg.Revoked() || reg.Reason() != ReasonRevoked {
		t.Errorf("registration reason = %v revoked=%v, want revoked", reg.Reason(), reg.Revoked())
	}
	if reg.Unregister() {
		t.Error("a revoked registration is already detached; Unregister must report false")
	}
	if got := rev.LiveRegistrations(); got != 0 {
		t.Errorf("live registrations = %d, want 0", got)
	}
	stats := rev.RegistryStats()
	if stats.TimersPending != 0 || stats.Expired != 0 {
		t.Errorf("timer residue: %+v", stats)
	}
	if stats.Published != 1 || stats.Panics != 0 {
		t.Errorf("fan-out accounting: %+v", stats)
	}
	_ = c.Close()
	_ = srv.srv.Close()
	waitGoroutinesAtMost(t, baseline)
}

// TestRevocableWriterNormalCancelWithoutRevocationKeepsConnOpen pins the ctx
// branch itself (F2): a request that ends on its own cancellation, without any
// revocation, must leave the hijacked connection untouched and must not leave a
// watcher parked behind it. Deleting the ctx.Done branch survives every other
// scenario in this file — the stream there is ended by Close — so this case is the
// one that measures it.
func TestRevocableWriterNormalCancelWithoutRevocationKeepsConnOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	revoked := make(chan struct{}) // never closed: no revocation in this scenario
	fake := newFakeRW(nil)
	baseline := runtime.NumGoroutine()

	rw := NewRevocableResponseWriter(fake, ctx, revoked)
	conn, err := hijackedBack(t, rw, fake)
	if err != nil {
		t.Fatalf("hijack: %v", err)
	}
	cc := counted(t, conn)
	cancel() // the request ends normally
	waitGoroutinesAtMost(t, baseline)
	if n := cc.closes.Load(); n != 0 {
		t.Fatalf("close count = %d, want 0: a normal end must not close the hijacked conn", n)
	}
	// Still open, not merely unflushed: a write to an unreading pipe times out
	// rather than reporting a closed pipe.
	_ = conn.SetDeadline(time.Now().Add(80 * time.Millisecond))
	if _, err := conn.Write([]byte("still-open")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("conn must still be open, got %v", err)
	}
	_ = conn.SetDeadline(time.Time{})
	_ = conn.Close()
}

// TestRevocableWriterSecondHijackRefusedWithoutOverwriting pins F3: while a
// captured connection is live, a second Hijack answers http.ErrHijacked before
// delegating, so the first connection can never be orphaned out of reach of the
// authority; that first connection is then still revoked exactly once.
func TestRevocableWriterSecondHijackRefusedWithoutOverwriting(t *testing.T) {
	revoked := make(chan struct{})
	fake := newFakeRW(nil)
	rw := NewRevocableResponseWriter(fake, context.Background(), revoked)

	first, err := hijackedBack(t, rw, fake)
	if err != nil {
		t.Fatalf("first hijack: %v", err)
	}
	firstCC := counted(t, first)
	second, brw, err := rw.Hijack()
	if !errors.Is(err, http.ErrHijacked) {
		t.Fatalf("second hijack = %v, want http.ErrHijacked", err)
	}
	if second != nil || brw != nil {
		t.Error("a refused second hijack must hand back nothing")
	}
	if n := fake.delegations.Load(); n != 1 {
		t.Errorf("wrapped hijack delegations = %d, want 1: the second hijack must not reach the writer", n)
	}
	if n := firstCC.closes.Load(); n != 0 {
		t.Errorf("the live capture must not be closed by a refused hijack, got %d close(s)", n)
	}

	close(revoked)
	waitCloseCount(t, firstCC, 1)
	time.Sleep(20 * time.Millisecond)
	if n := firstCC.closes.Load(); n != 1 {
		t.Errorf("first conn close count = %d, want exactly 1", n)
	}
	if n := fake.delegations.Load(); n != 1 {
		t.Errorf("wrapped hijack delegations = %d, want still 1 after revocation", n)
	}
}

// TestRevocableWriterConstructorRefusesRevokedWithoutContext pins F4: a revoke
// channel with no request context is a watcher with no exit signal, so the
// constructor refuses it outright instead of substituting immortal context; a nil
// pair stays legal and fully transparent.
func TestRevocableWriterConstructorRefusesRevokedWithoutContext(t *testing.T) {
	fake := newFakeRW(nil)
	refused := false
	func() {
		defer func() {
			if r := recover(); r != nil {
				refused = true
			}
		}()
		_ = NewRevocableResponseWriter(fake, nil, make(chan struct{}))
	}()
	if !refused {
		t.Fatal("a revoke channel without a request context must be refused at construction")
	}

	// nil ctx together with nil revoked stays transparent: same writer, no panic,
	// no close, nothing armed.
	baseline := runtime.NumGoroutine()
	rw := NewRevocableResponseWriter(fake, nil, nil)
	conn, err := hijackedBack(t, rw, fake)
	if err != nil {
		t.Fatalf("transparent hijack: %v", err)
	}
	cc := counted(t, conn)
	rw.Flush() // must not panic: the writer behind it cannot flush
	if err := http.NewResponseController(fake).Flush(); !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("the double behind the wrapper must be unflushable, got %v", err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := cc.closes.Load(); n != 0 {
		t.Errorf("close count = %d, want 0: nothing was revoked", n)
	}
	if cur := runtime.NumGoroutine(); cur > baseline {
		t.Errorf("transparent wrapper must arm nothing: %d -> %d", baseline, cur)
	}
	_ = conn.Close()
}

// sameInstantCtx is a context whose Done() IS the revoke channel that gets handed
// to the wrapper. Revocation and the end of the request then become one and the
// same closed channel, so both arms of the watcher's select are ready at the same
// instant and the runtime must pick between them. This is the only way to pin the
// ctx branch's revoke re-read deterministically: two separate channels can be
// closed "at the same time" only by luck, and a test that relies on that luck keeps
// passing when the re-read is deleted.
type sameInstantCtx struct {
	context.Context
	done chan struct{}
}

func (c sameInstantCtx) Done() <-chan struct{} { return c.done }

func (c sameInstantCtx) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

// TestRevocableWriterRevokeAndCancelSameChannelAlwaysCloses pins F1 in-repo: when
// the revocation and the request's own cancellation are the same event, every round
// must end with the hijacked connection closed exactly once — whichever arm the
// select happened to wake on. Without the re-read in the ctx branch roughly half of
// all rounds leave a revoked connection open, so this test, not a sandbox probe, is
// the guard.
func TestRevocableWriterRevokeAndCancelSameChannelAlwaysCloses(t *testing.T) {
	for round := 0; round < 50; round++ {
		both := make(chan struct{})
		fake := newFakeRW(nil)
		rw := NewRevocableResponseWriter(fake, sameInstantCtx{Context: context.Background(), done: both}, both)
		conn, err := hijackedBack(t, rw, fake)
		if err != nil {
			t.Fatalf("round %d hijack: %v", round, err)
		}
		cc := counted(t, conn)

		close(both) // revocation and request end: one and the same instant

		waitCloseCount(t, cc, 1)
		if n := cc.closes.Load(); n != 1 {
			t.Fatalf("round %d: close count = %d, want exactly 1: the ctx branch must re-read the revoke channel", round, n)
		}
		_ = conn.Close()
	}
}
