package app

// logstream_auth_test.go — issue #143 T21 (PLAN §5.B 第 4 条, §2.2 第 3/5
// 条): the log SSE endpoint, once the authentication generation it bound at is
// revoked, writes ONE fixed non-sensitive `event: auth_expired` frame, flushes
// and returns — without advancing its cursor and without serving another log
// frame. Every write on the endpoint (initial frame, ping, log frame, auth
// frame) also runs under its own fixed 15 s write deadline, and a failure to
// arm that deadline ends the connection instead of risking an unbounded write.
//
// Shape of the fixture, and why it is the honest one:
//
//   - The request reaching the handler is produced by the production bind path
//     `authBindAndServeRemote` — the same call withAuth makes for an
//     authenticated remote request (T14 §5.B 第 2 条). httptest dials from
//     loopback, which withAuth bypasses before it binds anything, so binding
//     through the authority is what lets the handler see the real signal: a
//     channel the authority closes, and NOT r.Context().
//   - Revocation is the authority's own: Refresh with a different successfully
//     loaded token bumps authGen and detaches every registration bound at the
//     older generation (T13/T14 semantics, untouched here). No token value is
//     ever formatted by this file; assertions speak of frame bytes, cursors,
//     read counts and channel states only (AGENTS.md §9).
//   - The stalled-peer cases run on a real net.Pipe: a pipe write completes
//     only once the other side consumes it, so the deadline armed by the
//     PRODUCTION handler is the only thing that can release a stalled write.
//     No test clamps that bound, and every assertion about it uses the LITERAL
//     15s, never a production constant (T20 lesson: a constant compared against
//     itself stays green while the contract drifts).

import (
	"bufio"
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/framework"
)

// The revoked-stream wire contract, spelled as LITERALS on purpose: if the
// handler's event name or data drifts, these comparisons must FAIL.
const (
	wireAuthExpiredFrame = "event: auth_expired\ndata: authentication revoked\n\n"
	wireAuthExpiredEvent = "event: auth_expired\n"
	// wireFixedWriteDeadline is the fixed per-write deadline PLAN §5.B 第 4 条
	// prescribes, written out as a literal so that changing the production value
	// (or dropping the arming) breaks this file instead of following it.
	wireFixedWriteDeadline = 15 * time.Second
)

// sseAuthKind answers the log reads of the streams under test. It records
// every `since` it is asked for — that is what turns "the cursor never
// advanced" into an observable fact instead of an inference — and can serve one
// queued chunk or an injected read failure.
type sseAuthKind struct {
	logReplayKind

	mu       sync.Mutex
	sinceLog []int64
	pending  string
	fail     bool
}

func (k *sseAuthKind) Manifest() framework.KindInfo {
	return framework.KindInfo{Name: "sse-auth", Label: "SSE Auth"}
}

func (k *sseAuthKind) Spawn(ctx context.Context, p framework.SpawnParams) (framework.Handle, *framework.ReadySignal, error) {
	ready := framework.NewReadySignal()
	ready.Close()
	return framework.NewHandle("sse-auth", "inner"), ready, nil
}

func (k *sseAuthKind) ReadLogs(h framework.Handle, since, max int64) (string, int64, error) {
	k.mu.Lock()
	k.sinceLog = append(k.sinceLog, since)
	fail := k.fail
	chunk := k.pending
	k.pending = ""
	k.mu.Unlock()
	if fail {
		return "", 0, errors.New("injected ReadLogs failure")
	}
	if since < 0 {
		return "initial-bytes", 1000, nil
	}
	if chunk != "" {
		return chunk, since + int64(len(chunk)), nil
	}
	return "", since, nil
}

// queueChunk makes the next incremental read return exactly one chunk.
func (k *sseAuthKind) queueChunk(s string) {
	k.mu.Lock()
	k.pending = s
	k.mu.Unlock()
}

// setFail turns every subsequent read into the ordinary instance/log error
// that must NOT be recast as an authentication revocation.
func (k *sseAuthKind) setFail(v bool) {
	k.mu.Lock()
	k.fail = v
	k.mu.Unlock()
}

func (k *sseAuthKind) reads() []int64 {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]int64(nil), k.sinceLog...)
}

// newLogStreamAuthServer builds the Server behind the unified authentication
// centre with an injected loader (no file is read, AGENTS.md §8) and returns
// the authority's own revoke button.
func newLogStreamAuthServer(t *testing.T, k *sseAuthKind) (*Server, *framework.Manager, func()) {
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

// streamRequest runs the production bind path in a goroutine: bind the current
// generation, hand the bound request to the production handler, unregister on
// the way out. preHandler runs inside that bound request immediately before
// the handler is entered — revoking there is the deterministic stand-in for a
// revocation landing in the unreadable microsecond window before the first
// frame. May be nil.
func streamRequest(t *testing.T, srv *Server, w http.ResponseWriter, ctx context.Context, target string, preHandler func()) (<-chan *http.Request, <-chan struct{}) {
	t.Helper()
	bound := make(chan *http.Request, 1)
	done := make(chan struct{})
	req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bound <- r
		if preHandler != nil {
			preHandler()
		}
		srv.handleInstanceLogStream(w, r)
	})
	go func() {
		defer close(done)
		srv.authBindAndServeRemote(w, req, srv.AuthnCenter().Snapshot().AuthGen, next)
	}()
	return bound, done
}

// awaitBody waits until the streaming body contains want, then returns it.
func awaitBody(t *testing.T, w *syncStreamWriter, want string, d time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		got := w.String()
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("stream body never contained %q within %s; got %q", want, d, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// assertNothingAfterRevokedFrame is the frame-order half of the card: the
// revoked frame must appear exactly once and NOTHING may follow it.
func assertNothingAfterRevokedFrame(t *testing.T, body string) {
	t.Helper()
	i := strings.Index(body, wireAuthExpiredFrame)
	if i < 0 {
		t.Fatalf("body %q never carried the revoked frame %q", body, wireAuthExpiredFrame)
	}
	if n := strings.Count(body, wireAuthExpiredEvent); n != 1 {
		t.Fatalf("the revoked event appears %d times, want exactly 1 (one frame per connection)", n)
	}
	if tail := body[i+len(wireAuthExpiredFrame):]; tail != "" {
		t.Fatalf("%d bytes followed the revoked frame: %q, want none (no further log, no ping)", len(tail), tail)
	}
}

// TestLogStreamAuthRevokedStopsStreamWithOneAuthExpiredFrame is the card's
// headline: a healthy peer receives its log frames first, then exactly one
// auth_expired frame, and then silence — no further read, no further frame, no
// cursor movement. Three discriminations beyond the frame bytes, so a weaker
// production stays RED instead of green:
//
//   - timing: the revocation lands right after an observed poll tick, so the
//     frame must arrive in well under one tick — only the main select branch on
//     the revocation channel is that fast (the ticker's fallback would take
//     ~1 s);
//   - flush parity: the count grows by EXACTLY one across the revoked frame,
//     which the buffered body alone cannot prove (arbitration F2);
//   - teardown: cursor, reads, bytes and both registrations all stop.
func TestLogStreamAuthRevokedStopsStreamWithOneAuthExpiredFrame(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, revoke := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newSyncStreamWriter()
	bound, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)
	select {
	case r := <-bound:
		if AuthRevoked(r) {
			t.Fatal("the freshly bound request must not start revoked")
		}
		if AuthRevokeNotify(r) == nil {
			t.Fatal("the bound request must carry a revocation channel")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the handler was never entered through the bind path")
	}

	body := awaitBody(t, w, "event: log\n", 3*time.Second)
	if !strings.HasPrefix(body, "event: log\ndata: {\"chunk\":\"initial-bytes\",\"next\":1000}\n\n") {
		t.Fatalf("first frame = %q, want the tail frame with next=end offset", body)
	}
	if got := srv.AuthnCenter().LiveRegistrations(); got != 1 {
		t.Fatalf("live registrations = %d, want 1 while the stream runs", got)
	}

	// Pin the MAIN select branch, not the ticker's fallback check. The poll
	// loop ticks every second (the `: ping\n\n` frame marks a tick boundary
	// with this fake, whose reads return nothing), so revoking immediately
	// after an observed ping puts the next tick ~1 s away — and demanding the
	// revoked frame within 400 ms of the revocation can only be satisfied by
	// the select branch that reads the revocation channel. Delete
	// `case <-revokeNotify:` and the frame still arrives, but at the next tick
	// (~1 s), so this fails.
	body = awaitBody(t, w, ": ping\n\n", 4*time.Second)
	// Flush parity (arbitration F2): the healthy stream has already flushed its
	// initial frame and its ping, so the counter is live before the revocation
	// and must grow by EXACTLY one more — the revoked frame's own flush — by
	// the time the handler returns. Drop the flush in sendAuthExpired and the
	// body still shows the frame (this fixture buffers at Write), but the
	// counter stops, and this fails.
	flushesBefore := w.flushCount()
	if flushesBefore < 2 {
		t.Fatalf("flush count = %d before the revocation, want the initial frame and the ping to have flushed", flushesBefore)
	}
	revokeAt := time.Now()
	revoke()
	body = awaitBody(t, w, wireAuthExpiredFrame, 3*time.Second)
	if el := time.Since(revokeAt); el > 400*time.Millisecond {
		t.Fatalf("the revoked frame arrived %v after the revocation, want well under the %v poll tick: only the main select branch on the revocation channel can deliver that fast, the ticker's fallback would wait for the next tick", el, 1*time.Second)
	}
	t.Logf("revoked frame delivered %v after the revocation, less than one %v poll tick", time.Since(revokeAt), 1*time.Second)
	assertNothingAfterRevokedFrame(t, body)
	if n := strings.Count(body, "event: log\n"); n != 1 {
		t.Fatalf("the stream served %d log frames, want exactly the 1 initial frame (nothing after a revocation)", n)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the handler never returned after the revoked frame")
	}
	if got := w.flushCount(); got != flushesBefore+1 {
		t.Fatalf("flush count = %d after the revoked frame, want exactly %d (one flush, the revoked frame's own; a frame written but never flushed never reaches a real peer)", got, flushesBefore+1)
	}
	// The cursor is frozen: past a full poll interval the handler performs no
	// further read and writes no further byte.
	readsAtRevoke := len(k.reads())
	bodyAtTeardown := w.String()
	time.Sleep(2500 * time.Millisecond)
	if got := len(k.reads()); got != readsAtRevoke {
		t.Fatalf("ReadLogs calls = %d after the revocation, want %d (no polling past a revoked cursor)", got, readsAtRevoke)
	}
	if got := w.String(); got != bodyAtTeardown {
		t.Fatalf("bytes written after teardown: %q", got[len(bodyAtTeardown):])
	}
	if got := srv.instanceMgr.AllConnectionTypes()[id]; got != "" {
		t.Fatalf("connection type after teardown = %q, want the SSE registration gone", got)
	}
	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("live registrations after teardown = %d, want 0", got)
	}
}

// TestLogStreamRevokedBeforeInitialFrameSendsOnlyAuthExpired pins the other
// edge: a revocation that lands before the first frame must reach the peer as
// auth_expired and must not be answered with a log frame or a cursor.
func TestLogStreamRevokedBeforeInitialFrameSendsOnlyAuthExpired(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, revoke := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newSyncStreamWriter()
	_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, revoke)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("the handler never returned; body=%q", w.String())
	}
	if got := w.String(); got != wireAuthExpiredFrame {
		t.Fatalf("body = %q, want exactly the revoked frame %q", got, wireAuthExpiredFrame)
	}
	for _, s := range k.reads() {
		if s >= 0 {
			t.Fatalf("an incremental read at cursor %d ran on a stream revoked before its first frame", s)
		}
	}
	if got := srv.instanceMgr.AllConnectionTypes()[id]; got != "" {
		t.Fatalf("connection type after teardown = %q, want the SSE registration gone", got)
	}
}

// TestLogStreamDeadlineIsArmedAheadOfEveryWrite pins §5.B 第 4 条 literally: a
// healthy stream that serves an initial frame, a log frame and a ping arms the
// fixed 15 s deadline before each of them, still arms one for the revoked
// frame, and arms nothing once the connection is gone.
func TestLogStreamDeadlineIsArmedAheadOfEveryWrite(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, revoke := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newSyncStreamWriter()
	_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)

	awaitBody(t, w, "event: log\n", 3*time.Second)
	k.queueChunk("live-bytes")
	body := awaitBody(t, w, `"chunk":"live-bytes"`, 4*time.Second)
	if !strings.Contains(body, `"next":1010`) {
		t.Fatalf("live frame = %q, want the cursor advanced by the 10-byte chunk", body)
	}
	awaitBody(t, w, ": ping\n\n", 4*time.Second)

	armed, armedAt, dls := w.armedDeadlines()
	if armed < 3 || len(armedAt) != armed || len(dls) != armed {
		t.Fatalf("armed deadlines = %d over %d arming calls, want one per write (>= 3)", len(dls), armed)
	}
	for i := range dls {
		if d := dls[i].Sub(armedAt[i]); d > wireFixedWriteDeadline || d < wireFixedWriteDeadline-100*time.Millisecond {
			t.Fatalf("arming %d set a %v write deadline, want the fixed %v", i, d, wireFixedWriteDeadline)
		}
	}

	revoke()
	awaitBody(t, w, wireAuthExpiredFrame, 3*time.Second)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the handler never returned after the revoked frame")
	}
	revokedArmed, _ := w.deadlineCounts()
	if revokedArmed <= armed {
		t.Fatalf("arming calls = %d after the revocation, want more than the %d the healthy stream made (the revoked frame arms its own deadline)", revokedArmed, armed)
	}
	assertNothingAfterRevokedFrame(t, w.String())
	time.Sleep(2500 * time.Millisecond)
	if later, _ := w.deadlineCounts(); later != revokedArmed {
		t.Fatalf("arming calls grew to %d after teardown, want the %d of the teardown itself", later, revokedArmed)
	}
}

// TestLogStreamDeadlineFailureEndsConnection pins that an ignored arming error
// cannot turn into an infinite write loop: the handler returns at once, without
// any frame, and still unregisters.
func TestLogStreamDeadlineFailureEndsConnection(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, _ := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newSyncStreamWriter()
	w.failDeadlines(errors.New("injected SetWriteDeadline failure"))

	start := time.Now()
	_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("the handler kept streaming although arming failed; body=%q", w.String())
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("the handler took %v to give up on a failed deadline, want an immediate return", el)
	}
	if got := w.String(); got != "" {
		t.Fatalf("body = %q, want no frame at all when the write deadline cannot be armed", got)
	}
	attempts, armed := w.deadlineCounts()
	if attempts != 1 || armed != 0 {
		t.Fatalf("deadline bookkeeping = %d attempts / %d armed, want exactly 1 attempt and no successful arming", attempts, armed)
	}
	if got := srv.instanceMgr.AllConnectionTypes()[id]; got != "" {
		t.Fatalf("connection type after teardown = %q, want the SSE registration gone", got)
	}
	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("live registrations after teardown = %d, want 0", got)
	}
}

// TestLogStreamOrdinaryExitsStayOrdinary is the forbidden-side regression: a
// client disconnect, an instance stop, a log error and an UNBOUND request all
// behave as before, and none of them answers auth_expired.
func TestLogStreamOrdinaryExitsStayOrdinary(t *testing.T) {
	t.Parallel()

	// (a) client disconnect: context cancellation, no revoked frame.
	t.Run("client disconnect", func(t *testing.T) {
		k := &sseAuthKind{}
		srv, m, _ := newLogStreamAuthServer(t, k)
		id := startKindInstance(t, m, "sse-auth")

		ctx, cancel := context.WithCancel(context.Background())
		w := newSyncStreamWriter()
		_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)
		awaitBody(t, w, "event: log\n", 3*time.Second)
		if got := srv.AuthnCenter().LiveRegistrations(); got != 1 {
			t.Fatalf("live registrations = %d, want 1 while the stream runs", got)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("the handler never returned on the client disconnect")
		}
		if got := w.String(); strings.Contains(got, wireAuthExpiredEvent) {
			t.Fatalf("an ordinary disconnect answered the revoked frame: %q", got)
		}
		if got := srv.instanceMgr.AllConnectionTypes()[id]; got != "" {
			t.Fatalf("connection type after teardown = %q, want the SSE registration gone", got)
		}
		if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
			t.Fatalf("live registrations after teardown = %d, want 0 (the bind is symmetric)", got)
		}
	})

	// (b) ReadSince error: the stream just ends, still no revoked frame.
	t.Run("read error", func(t *testing.T) {
		k := &sseAuthKind{}
		srv, m, _ := newLogStreamAuthServer(t, k)
		id := startKindInstance(t, m, "sse-auth")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := newSyncStreamWriter()
		_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)
		awaitBody(t, w, "event: log\n", 3*time.Second)
		k.setFail(true)
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Fatal("the handler never returned on a ReadSince error")
		}
		body := w.String()
		if strings.Contains(body, wireAuthExpiredEvent) {
			t.Fatalf("a ReadSince error answered the revoked frame: %q", body)
		}
		if !strings.HasPrefix(body, "event: log\ndata: {\"chunk\":\"initial-bytes\",\"next\":1000}\n\n") {
			t.Fatalf("body = %q, want the initial log frame and nothing invented", body)
		}
		if got := srv.instanceMgr.AllConnectionTypes()[id]; got != "" {
			t.Fatalf("connection type after teardown = %q, want the SSE registration gone", got)
		}
		if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
			t.Fatalf("live registrations after teardown = %d, want 0", got)
		}
	})

	// (c) instance stopped: the pre-existing slow-consumer path keeps pinging
	// an empty stream; it is not an authentication event.
	t.Run("instance stopped", func(t *testing.T) {
		k := &sseAuthKind{}
		srv, m, _ := newLogStreamAuthServer(t, k)
		id := startKindInstance(t, m, "sse-auth")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := newSyncStreamWriter()
		_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)
		awaitBody(t, w, "event: log\n", 3*time.Second)
		if err := m.Stop(id); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		body := awaitBody(t, w, ": ping\n\n", 4*time.Second)
		if strings.Contains(body, wireAuthExpiredEvent) {
			t.Fatalf("a stopped instance answered the revoked frame: %q", body)
		}
		cancel()
		<-done
	})

	// (d) unbound request: the authority revokes a generation it never bound,
	// so this stream keeps serving logs and stays silent about authentication.
	t.Run("unbound request is not revoked", func(t *testing.T) {
		k := &sseAuthKind{}
		srv, m, revoke := newLogStreamAuthServer(t, k)
		id := startKindInstance(t, m, "sse-auth")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		w := newSyncStreamWriter()
		req := httptest.NewRequest(http.MethodGet, "/api/instances/log/stream?id="+id, nil).WithContext(ctx)
		if AuthRevoked(req) || AuthRevokeNotify(req) != nil {
			t.Fatal("an unbound request must carry no revocation state")
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.handleInstanceLogStream(w, req)
		}()
		awaitBody(t, w, "event: log\n", 3*time.Second)
		revoke()
		k.queueChunk("after-rotation-bytes")
		body := awaitBody(t, w, `"chunk":"after-rotation-bytes"`, 4*time.Second)
		if strings.Contains(body, wireAuthExpiredEvent) {
			t.Fatalf("an unbound stream answered the revoked frame: %q", body)
		}
		cancel()
		<-done
	})
}

// ssePipeWriter writes SSE frames straight into one end of a net.Pipe, so a
// peer that stops reading really does stop the handler: a pipe write completes
// only once the other side consumes it. SetWriteDeadline is forwarded to the
// pipe, which honours it, so the production handler's own fixed bound is the
// only thing that can free a stalled write.
type ssePipeWriter struct {
	conn      net.Conn
	header    http.Header
	mu        sync.Mutex
	armedAt   []time.Time
	deadlines []time.Time
	written   int
	flushes   int
}

func (p *ssePipeWriter) Header() http.Header { return p.header }

func (p *ssePipeWriter) Write(b []byte) (int, error) {
	n, err := p.conn.Write(b)
	p.mu.Lock()
	p.written += n
	p.mu.Unlock()
	return n, err
}

func (p *ssePipeWriter) WriteHeader(code int) {}

// Flush is a no-op because a net.Pipe write is already a delivery attempt, but
// it is COUNTED (issue #143 T21 arbitration F2) so the fixture pair observes
// flush discipline uniformly: a missing flush is a counted difference, never a
// silent one.
func (p *ssePipeWriter) Flush() {
	p.mu.Lock()
	p.flushes++
	p.mu.Unlock()
}

func (p *ssePipeWriter) flushCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.flushes
}

func (p *ssePipeWriter) SetWriteDeadline(t time.Time) error {
	p.mu.Lock()
	p.armedAt = append(p.armedAt, time.Now())
	p.mu.Unlock()
	if err := p.conn.SetWriteDeadline(t); err != nil {
		return err
	}
	p.mu.Lock()
	p.deadlines = append(p.deadlines, t)
	p.mu.Unlock()
	return nil
}

func (p *ssePipeWriter) snapshot() (armedAt, deadlines []time.Time, written int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]time.Time(nil), p.armedAt...), append([]time.Time(nil), p.deadlines...), p.written
}

// drainFrame reads exactly one SSE frame (up to the blank line) off the peer
// end of the pipe and returns it.
func drainFrame(t *testing.T, r *bufio.Reader, d time.Duration, what string) string {
	t.Helper()
	var sb strings.Builder
	buf := make([]byte, 1)
	deadline := time.Now().Add(d)
	for {
		if time.Now().After(deadline) {
			t.Fatalf("never received %s within %s; got %q", what, d, sb.String())
		}
		n, err := r.Read(buf)
		if err != nil {
			t.Fatalf("read %s: %v", what, err)
		}
		if n == 0 {
			continue
		}
		sb.Write(buf[:n])
		if strings.HasSuffix(sb.String(), "\n\n") {
			return sb.String()
		}
	}
}

// TestLogStreamInitialWriteStallExitsWithinFixedDeadline parks a peer that
// never reads a single byte: the handler must not sit in its first write
// forever, it exits on its own fixed bound.
func TestLogStreamInitialWriteStallExitsWithinFixedDeadline(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, _ := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	peer, handlerSide := net.Pipe()
	defer func() { _ = peer.Close() }()
	w := &ssePipeWriter{conn: handlerSide, header: http.Header{}}
	t.Cleanup(func() { _ = handlerSide.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)

	start := time.Now()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the handler never returned although the peer never read a byte")
	}
	el := time.Since(start)
	if el > wireFixedWriteDeadline+3*time.Second || el < wireFixedWriteDeadline-5*time.Second {
		t.Fatalf("the stalled handler returned after %v, want the fixed %v write bound", el, wireFixedWriteDeadline)
	}
	armedAt, deadlines, written := w.snapshot()
	if len(armedAt) != 1 || len(deadlines) != 1 {
		t.Fatalf("arming calls = %d / armed = %d, want exactly 1 (the stalled initial frame)", len(armedAt), len(deadlines))
	}
	if d := deadlines[0].Sub(armedAt[0]); d > wireFixedWriteDeadline || d < wireFixedWriteDeadline-100*time.Millisecond {
		t.Fatalf("the stalled initial write armed %v, want the fixed %v", d, wireFixedWriteDeadline)
	}
	if written != 0 {
		t.Fatalf("%d bytes reached the stalled peer, want 0", written)
	}
	assertNoTeardownLeak(t, srv, id)
}

// TestLogStreamLogWriteStallExitsWithinFixedDeadline is the same bound inside
// the streaming loop: the peer paints the initial frame and then goes deaf, so
// the first live log frame is the write that must die at the fixed bound.
func TestLogStreamLogWriteStallExitsWithinFixedDeadline(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, _ := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	peer, handlerSide := net.Pipe()
	defer func() { _ = peer.Close() }()
	w := &ssePipeWriter{conn: handlerSide, header: http.Header{}}
	t.Cleanup(func() { _ = handlerSide.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	k.queueChunk("live-bytes")
	_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)

	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	frame := drainFrame(t, bufio.NewReader(peer), 5*time.Second, "the initial frame")
	if !strings.HasPrefix(frame, "event: log\n") {
		t.Fatalf("first frame = %q, want the initial log frame", frame)
	}
	// Prove the stall is real before waiting for the bound: at 5 s the handler
	// is still inside its write, so the deadline — not an early error — is what
	// will end it.
	select {
	case <-done:
		t.Fatal("the handler ended before its write bound")
	case <-time.After(5 * time.Second):
	}
	armedAt, _, _ := w.snapshot()
	if len(armedAt) < 2 {
		t.Fatalf("arming calls = %d, want an arming for the stalled log write as well", len(armedAt))
	}
	stalledArm := armedAt[len(armedAt)-1]

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the handler never returned although the peer stopped reading")
	}
	since := time.Since(stalledArm)
	if since > wireFixedWriteDeadline+3*time.Second || since < wireFixedWriteDeadline-5*time.Second {
		t.Fatalf("the stalled log write was released after %v, want the fixed %v bound", since, wireFixedWriteDeadline)
	}
	assertNoTeardownLeak(t, srv, id)
}

// TestLogStreamRevokedWriteIsDeadlineProtected is the deaf-peer half of the
// revoked contract: a peer that stops reading cannot pin the handler on the
// revoked frame, and that frame is still the only thing the handler tries to
// write after the revocation.
func TestLogStreamRevokedWriteIsDeadlineProtected(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, revoke := newLogStreamAuthServer(t, k)
	id := startKindInstance(t, m, "sse-auth")

	peer, handlerSide := net.Pipe()
	defer func() { _ = peer.Close() }()
	w := &ssePipeWriter{conn: handlerSide, header: http.Header{}}
	t.Cleanup(func() { _ = handlerSide.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, done := streamRequest(t, srv, w, ctx, "/api/instances/log/stream?id="+id, nil)

	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	frame := drainFrame(t, bufio.NewReader(peer), 5*time.Second, "the initial frame")
	if !strings.HasPrefix(frame, "event: log\n") {
		t.Fatalf("first frame = %q, want the initial log frame", frame)
	}
	// Settle first: the trailing bytes of the frame the peer just painted are
	// still landing inside the handler's own Write when drainFrame returns (a
	// net.Pipe write completes byte by byte), so snapshotting here would race
	// the write this assertion is not about.
	time.Sleep(200 * time.Millisecond)
	_, _, painted := w.snapshot()
	flushesBefore := w.flushCount()
	revoke()

	start := time.Now()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("a deaf peer pinned the handler past its revoked teardown")
	}
	el := time.Since(start)
	if el > wireFixedWriteDeadline+3*time.Second || el < wireFixedWriteDeadline-5*time.Second {
		t.Fatalf("the revoked write gave up after %v, want the fixed %v bound", el, wireFixedWriteDeadline)
	}
	armedAt, _, written := w.snapshot()
	if len(armedAt) < 2 {
		t.Fatalf("arming calls = %d, want the revoked frame's own arming as well", len(armedAt))
	}
	if written != painted {
		t.Fatalf("%d further bytes reached the deaf peer after the initial frame, want 0 (the revoked frame is all it is ever offered)", written-painted)
	}
	// Flush parity on this fixture: the revoked write died on its deadline, so
	// it never reached its Flush. The count staying flat is the honest shape of
	// a stalled peer — and it keeps this fixture's counter live, so the healthy
	// case's parity assertion is the one that can fail.
	if got := w.flushCount(); got != flushesBefore {
		t.Fatalf("flush count grew to %d from %d on a peer that consumed nothing, want it flat", got, flushesBefore)
	}
	assertNoTeardownLeak(t, srv, id)
}

// assertNoTeardownLeak pins the symmetric unregister of both registrations this
// endpoint owns: the instance's SSE connection type and the authority's ledger
// entry.
func assertNoTeardownLeak(t *testing.T, srv *Server, id string) {
	t.Helper()
	if got := srv.instanceMgr.AllConnectionTypes()[id]; got != "" {
		t.Fatalf("connection type after teardown = %q, want the SSE registration gone", got)
	}
	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("live registrations after teardown = %d, want 0", got)
	}
}

// deadlineCounts / armedDeadlines / failDeadlines read or drive the arming
// bookkeeping of the shared streaming fixture under its own lock.
func (s *syncStreamWriter) deadlineCounts() (attempts, armed int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.armedAt), len(s.deadlines)
}

func (s *syncStreamWriter) armedDeadlines() (attempts int, armedAt, deadlines []time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.armedAt), append([]time.Time(nil), s.armedAt...), append([]time.Time(nil), s.deadlines...)
}

func (s *syncStreamWriter) failDeadlines(err error) {
	s.mu.Lock()
	s.deadlineErr = err
	s.mu.Unlock()
}
