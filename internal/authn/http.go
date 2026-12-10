package authn

// This file is the T31 helper and the only HTTP transport shim this package
// owns (PLAN §5.C.2 第 2 条). Its single job comes straight from the T30
// sandbox evidence (VALIDATION.md T30 节): a request whose downstream has been
// hijacked does NOT unwind on a cancellation — q4-upgrade-cancel shows the
// proxy handler parked forever with ctx cancel only, while q4-upgrade-cancel-
// capture shows the same handler returning in the same millisecond once the
// captured hijacked net.Conn is Closed. So the helper does exactly three
// things, and nothing else:
//
//   - capture the net.Conn that Hijack actually returned;
//   - Close it idempotently (at most once) when the authority revokes;
//   - keep every capability the wrapped writer already had — WriteHeader/Write,
//     Flush, Hijack, ReadFrom and Unwrap — because T30 q4-writedeadline proves
//     that SetWriteDeadline only reaches the connection THROUGH the Unwrap
//     chain (q2-httptest-recorder-hijack proves a wrapper that loses Hijack
//     breaks the upgrade outright).
//
// It deliberately does not set deadlines, does not check the revocation on
// every Write, does not buffer, log or track headers: none of that is what T30
// proved was missing (T31 卡 "不做以防万一的抽象"), and T30 已证明 plain
// streaming unwinds on cancel by itself (q1).
//
// The helper is NOT used on the direct TTY 4401 path: that path owns its own
// close order and its bounded write timeout (PLAN §5.B 第 3/5 条, landed by
// T20), and a raw Close there would turn the 4401 close reason into an
// unexplained network error.

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"sync"
)

// Compile-time proof that the wrapper keeps the capability surface the T30
// scenarios exercise: it must remain a ResponseWriter, a Flusher and a
// Hijacker, and it must stay transparent to http.ResponseController.
var (
	_ http.ResponseWriter = (*RevocableResponseWriter)(nil)
	_ http.Flusher        = (*RevocableResponseWriter)(nil)
	_ http.Hijacker       = (*RevocableResponseWriter)(nil)
	_ io.ReaderFrom       = (*RevocableResponseWriter)(nil)
)

// RevocableResponseWriter is an authentication-aware ResponseWriter wrapper
// that remembers the hijacked downstream connection and closes it once when the
// authentication generation behind the request is revoked.
//
// Why a wrapper is needed at all (T30, not an assumption): after a 101 the
// net/http ReverseProxy writes and pumps straight on the hijacked conn, so a
// peer that stops reading parks the handler in a Write that no context
// cancellation can interrupt. Closing that conn is the only observed primitive
// that frees it.
//
// Revocation reaches the helper through the T14 binding shape, i.e. the
// already-closed channel that app.AuthRevokeNotify hands a bound request, and
// NOT through a second ledger registration:
//
//   - the request already occupies exactly one ledger entry, registered by the
//     remote gate with the same generation and the same non-blocking hook; a
//     second Register for the same request would double the ledger entry and
//     create a second at-most-once close to reconcile for no gain;
//   - a closed channel is the same authority decision, already fanned out
//     outside the authority mutex by Revoke/Register's own contract, so the
//     helper consumes it without touching Revocation, without a second mutex
//     domain, and without a second poller (PLAN §2.2 第 4 条).
//
// Concurrency contract:
//
//   - No goroutine exists until a Hijack succeeds, and even then only when both
//     signals were supplied: a plain request costs nothing (no parked goroutine,
//     no timer), matching the ledger's own "master token, no timer" discipline.
//   - The race between revocation and Hijack is closed in both directions,
//     because the revoke signal is a channel and a closed channel is never
//     missed: revoked first → the non-blocking check at capture time closes the
//     conn immediately and arms nothing; conn first → the armed watcher parks and
//     closes when revocation lands; a revoke that lands between the check and
//     the arm is caught by the arm, since the channel is already closed.
//   - The underlying Close happens at most once, guarded by taking the conn out
//     of the field under the helper's own mutex; that mutex is never held while
//     Close runs, so no callback here can block the authority.
type RevocableResponseWriter struct {
	// rw is the wrapped writer. Immutable.
	rw http.ResponseWriter

	// ctx is the request context, i.e. the normal-exit signal of the parked
	// watcher. Immutable; nil means "no normal-exit signal" and arms no watcher.
	ctx context.Context

	// revoked is the T14 revoke notification channel: closed by the authority
	// when this request's generation was revoked. Immutable; nil means "this
	// request is not bound" and is inert, exactly as in AuthRevokeNotify.
	revoked <-chan struct{}

	// mu guards the three fields below and nothing else. It is a private,
	// short-lived mutex: no callback, no network wait and no authority lock ever
	// happens underneath it.
	mu sync.Mutex

	// conn is the hijacked downstream connection that still needs closing: set
	// by Hijack, cleared by the call that actually closes it. nil therefore
	// means either "never hijacked" or "already closed" — both of which make a
	// later close a documented no-op.
	conn net.Conn

	// closeErr records the error of that single Close. A failed close of a
	// connection the peer already dropped is normal, so it is recorded and
	// reported rather than panicked on or silently swallowed (T31 卡 第 6 条).
	// At most one Close happens, so at most one error is ever recorded.
	closeErr error
}

// NewRevocableResponseWriter wraps rw so that a revocation of this request's
// generation closes the hijacked connection instead of leaving the handler
// parked in a blocked downstream write.
//
// ctx is the request's own context (r.Context()): it is the normal-exit signal
// of the watcher, so the watcher cannot outlive the request it was armed for.
// Supplying a revoke channel without one is refused here, at once, with a panic:
// that combination is a watcher with a start signal and no stop signal, and
// substituting context.Background would not fix it — it would only hide it as a
// goroutine that outlives the request and can still close a connection nobody
// owns any more. A nil ctx together with a nil revoked channel stays legal and
// keeps the wrapper fully transparent, because then there is nothing to watch.
//
// revoked is app.AuthRevokeNotify(r) for a request that passed the remote gate.
// A nil channel means the request is not bound (loopback bypass, /login): the
// helper then behaves as a plain transparent wrapper and arms nothing, which is
// the correct answer for a transport the authority deliberately does not revoke.
//
// rw must not be nil: a wrapper with nothing behind it cannot serve a request at
// all, so a nil writer is a caller bug rather than a state to tolerate.
func NewRevocableResponseWriter(rw http.ResponseWriter, ctx context.Context, revoked <-chan struct{}) *RevocableResponseWriter {
	if revoked != nil && ctx == nil {
		panic("authn: RevocableResponseWriter requires the request context when a revoke channel is supplied")
	}
	return &RevocableResponseWriter{rw: rw, ctx: ctx, revoked: revoked}
}

// Header returns the wrapped writer's header map — the very same map, so a
// header set through the wrapper is visible to the server and vice versa.
func (w *RevocableResponseWriter) Header() http.Header { return w.rw.Header() }

// WriteHeader writes the status through unchanged.
func (w *RevocableResponseWriter) WriteHeader(code int) { w.rw.WriteHeader(code) }

// Write writes through unchanged. It deliberately does not consult the
// revocation channel: for an upgrade the hot write loop runs on the hijacked
// conn and never comes back through here, and for plain streaming a cancellation
// already unwinds the copy on its own (T30 q1).
func (w *RevocableResponseWriter) Write(b []byte) (int, error) { return w.rw.Write(b) }

// Flush flushes through the Unwrap chain. It goes through
// http.ResponseController rather than a bare type assertion so a wrapped writer
// that flushes only behind another wrapper — or only with an error — still
// flushes, which is the shape net/http's own ReverseProxy uses.
func (w *RevocableResponseWriter) Flush() {
	// A writer behind us that cannot flush has no buffered data to lose, so the
	// unsupported answer is a no-op here exactly as http.Flusher's contract makes
	// it one when no buffering is in use.
	_ = http.NewResponseController(w.rw).Flush()
}

// ReadFrom copies through to the wrapped writer's own ReadFrom, keeping the
// capability the wrapper would otherwise hide from io.Copy. http.ResponseController
// deliberately exposes no ReadFrom, so the lookup walks the same Unwrap chain the
// controller itself walks. When nothing in the chain supports ReadFrom, the
// fallback is the plain copy io.Copy would have performed on the inner writer
// anyway.
func (w *RevocableResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if rf := readerFromChain(w.rw); rf != nil {
		return rf.ReadFrom(r)
	}
	return io.Copy(w.rw, r)
}

// readerFromChain finds the first ReadFrom implementation behind target, following
// Unwrap until it runs out. It returns nil when no writer in the chain has the
// capability, which is the caller's signal to fall back to a plain copy.
func readerFromChain(target http.ResponseWriter) io.ReaderFrom {
	for {
		if rf, ok := target.(io.ReaderFrom); ok {
			return rf
		}
		u, ok := target.(interface{ Unwrap() http.ResponseWriter })
		if !ok || u.Unwrap() == nil {
			return nil
		}
		target = u.Unwrap()
	}
}

// Unwrap exposes the wrapped writer, so http.ResponseController set-ups made
// against this helper — SetWriteDeadline above all — still reach the real
// connection. Without it T30 q4-writedeadline would fail to break a stalled
// write, and net/http's own Flush/ReadFrom discovery would stop at the wrapper.
func (w *RevocableResponseWriter) Unwrap() http.ResponseWriter { return w.rw }

// Hijack performs the hijack through the wrapped writer and captures the
// connection that was actually handed out.
//
// A second Hijack while a captured connection is still live returns
// http.ErrHijacked before delegating: the wrapper never overwrites a live
// capture, because the first connection would then be unrevocable — the authority
// could only close the second one while the first stayed open and still carrying
// the revoked generation.
//
// The error is passed through verbatim: a writer that cannot hijack still
// cannot hijack because of this wrapper, and nothing is captured (T31 卡 第 6
// 条). On success the connection is captured before Hijack returns, so there is
// no window in which a revoked authority could not reach it: if the revocation
// already happened, the connection is closed right here and no watcher is
// armed; otherwise exactly one watcher is armed for the life of the request.
func (w *RevocableResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if w.captureLive() {
		return nil, nil, http.ErrHijacked
	}
	conn, brw, err := http.NewResponseController(w.rw).Hijack()
	if err != nil {
		return conn, brw, err
	}
	if w.capture(conn) {
		// Revoked before the connection existed: close it here and arm nothing.
		w.CloseHijacked()
		return conn, brw, nil
	}
	w.armWatcher()
	return conn, brw, nil
}

// captureLive reports whether a hijacked connection is already captured and still
// needs closing. Guarded by the helper's own mutex, which is never held across a
// delegate or a Close.
func (w *RevocableResponseWriter) captureLive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.conn != nil
}

// CloseHijacked closes the captured hijacked connection, at most once, and is
// the primitive a caller uses when it wants the stalled downstream write gone
// now rather than at the next pump. It is safe on a writer that never hijacked
// (nil, no-op) and safe to call from several paths at once: the close is claimed
// by clearing the field under the mutex, so every later caller finds nothing left
// to claim and performs no second Close — which is what makes "idempotent"
// observable instead of aspirational when a test counts the closes it sees on the
// connection it handed out. A later caller is told the recorded outcome of the
// attempt that did happen, so a failed Close is not forgotten just because this
// call was not the one that ran it.
//
// A failed Close of a connection the peer already dropped is a normal outcome:
// it is returned, never panicked on (T31 卡 第 6 条).
func (w *RevocableResponseWriter) CloseHijacked() error {
	w.mu.Lock()
	conn := w.conn
	w.conn = nil
	w.mu.Unlock()
	if conn == nil {
		// Nothing to claim: either nothing was ever hijacked, or the one Close has
		// already happened — in which case its recorded error is the honest answer,
		// so a failure is never forgotten just because another path got here first.
		w.mu.Lock()
		err := w.closeErr
		w.mu.Unlock()
		return err
	}
	err := conn.Close()

	w.mu.Lock()
	w.closeErr = err
	w.mu.Unlock()
	return err
}

// capture stores the hijacked connection and reports whether the revocation had
// already happened. The store happens under the mutex; the check afterwards is a
// single non-blocking read, not a poll. The race closes in both directions
// because the revoke signal is a channel and a closed channel is never missed:
// on true the caller closes the connection right here, on false the caller arms
// the watcher, and a revocation landing between the two is still observed by
// that watcher the moment it parks.
func (w *RevocableResponseWriter) capture(conn net.Conn) bool {
	w.mu.Lock()
	w.conn = conn
	w.mu.Unlock()
	return revokedNow(w.revoked)
}

// armWatcher parks exactly one goroutine for the life of this hijacked
// connection. It is not a poller: it holds no ticker and reads nothing on a
// schedule, it waits on two channels and exits with the request.
//
// The ctx branch re-reads the revoke channel before it leaves, because a select
// with two ready cases picks one at random: a revocation that lands in the same
// instant as the request's own cancellation must still close the connection, and
// leaving the ctx branch to return silently would make that one decision depend on
// the scheduler. The re-read is a single non-blocking check, so a normal end that
// was never revoked closes nothing and pays nothing for the guarantee.
//
// Lifetime contract on the caller: the context handed to the constructor must stay
// alive until the hijacked connection has been used up. A revocation that arrives
// after the request has already returned is outside this watcher's lifetime — the
// watcher is gone with the request, and by then the handler has returned and the
// server has closed the connection itself.
func (w *RevocableResponseWriter) armWatcher() {
	if w.revoked == nil || w.ctx == nil {
		// Nothing can revoke this request (unbound), or nothing can tell us the
		// request ended: in both cases arming would only create a goroutine that
		// waits forever, so the helper stays transparent instead.
		return
	}
	go func() {
		select {
		case <-w.revoked:
			w.CloseHijacked()
		case <-w.ctx.Done():
			if revokedNow(w.revoked) {
				w.CloseHijacked()
			}
		}
	}()
}

// revokedNow is the one-shot, non-blocking read of the revoke notification: it
// polls nothing and waits for nothing, it asks once whether the channel is already
// closed. It has exactly two callers — at hijack capture time, to decide between
// closing on the spot and arming a watcher, and in the watcher's ctx.Done branch,
// to make sure a revocation that became ready in the same instant as the request's
// own cancellation is not dropped by the select's random choice between ready arms.
func revokedNow(revoked <-chan struct{}) bool {
	if revoked == nil {
		return false
	}
	select {
	case <-revoked:
		return true
	default:
		return false
	}
}
