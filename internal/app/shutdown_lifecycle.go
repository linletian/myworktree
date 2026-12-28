package app

// shutdown_lifecycle.go — T12b: the graceful Shutdown lifecycle of PLAN §2.1
// 第 6 条 and §6.B 第 2 条, i.e. what happens between "the daemon stops" and
// "this process's own token file is gone".
//
// The contract this file implements, in the order it is enforced:
//
//  1. The token poller is stopped and JOINED first (stopAuthPoller). It is the
//     only loader user running on its own clock, so joining it is the proof
//     that no background refresh can outlive the shutdown.
//  2. A shutdown signal is armed (shutdownSignal). Long-lived streams that the
//     5-second ordinary-request bound must NOT wait for — the log SSE endpoint
//     and the /__opencode/ reverse proxy — select on that signal and end. They
//     never call the loader after establishment (the gate already bound them),
//     which is the §2.1 第 6 条 precondition for deleting the file.
//  3. New requests are refused and in-flight ORDINARY requests get the
//     existing 5-second bound (httpSrv.Shutdown). Portal.Stop runs CONCURRENTLY
//     with it, so the two 5-second bounds cannot stack into 10.
//  4. Every background loop is joined (dsh/opencode-web instances, session watch, samplers).
//  5. Only then the token file decision: a clean shutdown deletes THIS
//     daemon's own file (config.DeleteProcessAuth(daemonID), and only when
//     New() actually initialized it — processAuthFileReady). A shutdown error
//     or the ordinary-request timeout RETAINS the 0600 file and logs a
//     token-free, path-free, account-free warning: deleting on the way out
//     would manufacture authentication 503s for requests still running.
//     A failed delete is a warning too, never an error to the caller.
//
// TTY/WebSocket connections need no special case: they hijack their connection,
// and net/http's Shutdown deliberately does not wait for hijacked connections.
// They are therefore never part of the 5-second ordinary-request bound, and
// after establishment they read the authority's in-memory channels, not a file.
//
// Shutdown keeps its pre-T12b public shape — `Shutdown()` returns nothing and
// the CLI defers it — while the outcome is recorded in unexported fields
// (shutdownErr / shutdownTokenRemoved) so the tests can assert the decision
// instead of inferring it from a file.
//
// No string produced here carries a token, a resolved path or an account name
// (AGENTS.md §9): the only formatted values are the shutdown errors
// (context deadline exceeded / net/http statics / Portal's own statics) and
// config's static sentinels, which never quote a path or an ID.

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"myworktree/internal/config"
	"myworktree/internal/store"
)

// defaultHTTPShutdownGrace is PLAN §2.1 第 6 条's bound for ORDINARY in-flight
// HTTP requests ("普通 HTTP 在途请求沿用现有 5 秒等待上限"). It is a constant,
// not an environment knob: production has exactly one value. A per-Server test
// seam (httpShutdownGrace) shortens it for the timeout tests; the default is
// pinned separately by a measured test.
const defaultHTTPShutdownGrace = 5 * time.Second

// shutdownSignal returns the channel that is closed when graceful shutdown
// begins. Handlers use it in a select, so it is created lazily: a Server
// assembled without New() (the package's hand-wired fixtures) still gets a real
// channel instead of a nil dereference, and a nil channel would silently never
// fire. The channel object itself is created once and never replaced, so a
// handler may capture it before Shutdown arms it.
func (s *Server) shutdownSignal() <-chan struct{} {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	if s.shutdownCh == nil {
		s.shutdownCh = make(chan struct{})
	}
	return s.shutdownCh
}

// beginShutdownSignal arms the signal exactly once. It is called by the
// shutdown sequence before the ordinary-request grace starts ticking, so a
// long-lived stream never has to wait for that grace to notice the shutdown.
func (s *Server) beginShutdownSignal() {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	if s.shutdownCh == nil {
		s.shutdownCh = make(chan struct{})
	}
	if !s.shutdownSignaled {
		close(s.shutdownCh)
		s.shutdownSignaled = true
	}
}

// Shutdown stops this daemon: poller first, then the long-stream signal, then
// the two listeners (main + Portal) with the 5-second ordinary-request bound,
// then every background loop, and finally the per-process token file decision
// of §2.1 第 6 条.
//
// It is idempotent and safe from any goroutine: the first caller runs the
// sequence, every other caller waits for it and returns without repeating a
// warning, a delete or a close.
func (s *Server) Shutdown() {
	s.shutdownMu.Lock()
	if s.shutdownStarted {
		done := s.shutdownDone
		s.shutdownMu.Unlock()
		if done != nil {
			<-done
		}
		return
	}
	s.shutdownStarted = true
	done := make(chan struct{})
	s.shutdownDone = done
	s.shutdownMu.Unlock()

	s.shutdownSequence()
	close(done)
}

// shutdownSequence is the single ordered body of Shutdown.
func (s *Server) shutdownSequence() {
	// 1. Poller first (T13 §5.A 第 6 条, unchanged): its event hook logs, and
	//    it is the one loader user with its own clock. Joining it here is what
	//    makes "no loader user survives the delete" checkable.
	s.stopAuthPoller()

	// 2. Arm the long-stream signal BEFORE the grace tick starts, so the log
	//    SSE and the opencode proxy end on the signal instead of consuming the
	//    5 seconds reserved for ordinary requests.
	s.beginShutdownSignal()

	// 3. Main listener and Portal stop concurrently: each carries its own
	//    5-second bound, and running them in series would double the worst-case
	//    wall time of a graceful stop.
	var (
		wg        sync.WaitGroup
		httpErr   error
		portalErr error
	)
	if s.httpSrv != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			grace := s.httpShutdownGrace
			if grace <= 0 {
				grace = defaultHTTPShutdownGrace
			}
			ctx, cancel := context.WithTimeout(context.Background(), grace)
			defer cancel()
			if err := s.httpSrv.Shutdown(ctx); err != nil {
				httpErr = err
				// Best-effort hard close: past the bound, Close force-closes
				// every connection that did not drain, so a stalled ordinary
				// request cannot keep the process's sockets alive. The token
				// file is retained in this branch (step 5 below) because the
				// shutdown did not complete cleanly — with these sockets
				// severed nothing may assume an in-flight request is still
				// authenticated.
				_ = s.httpSrv.Close()
			}
		}()
	}
	if s.portal != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// T12b: Portal.Stop now reports its shutdown error, which is why
			// the token file may NOT be deleted here. portalStopFn is the test
			// seam for this branch; production never sets it.
			stop := s.portal.Stop
			if s.portalStopFn != nil {
				stop = s.portalStopFn
			}
			portalErr = stop()
		}()
	}

	// 4. Web-kind instances before the loops: dsh first (behavior parity
	//    with tty instances, which die when their PTY hangs up) so its SSE
	//    connections close and the HTTP servers above shut down promptly,
	//    then opencode-web, whose `opencode serve` child is a plain
	//    exec.Command with no parent-death link and would otherwise outlive
	//    the daemon as an orphan (issue #142). The session watch and the
	//    two samplers are joined on the same contract as before T12b —
	//    Shutdown returning is the proof no tick survives it. None of them
	//    reads a token file.
	if s.instanceMgr != nil {
		s.instanceMgr.StopAllKind(store.KindDsh)
		s.instanceMgr.StopAllKind(store.KindOpencode)
	}
	if s.dshWatch != nil {
		s.dshWatch.Stop()
	}
	if s.alertSampler != nil {
		s.alertSampler.Stop()
	}
	s.runtimeHealth.Stop()

	wg.Wait()

	// Closing the listener is best-effort: httpSrv.Shutdown already closed the
	// listener it owns, so a second Close reports "use of closed network
	// connection". Treating that as a shutdown failure would retain the token
	// file on every clean stop.
	if s.ln != nil {
		_ = s.ln.Close()
	}

	// 5. The token file decision, last (§2.1 第 6 条).
	s.finishProcessAuthCleanup(httpErr, portalErr)
}

// finishProcessAuthCleanup applies §2.1 第 6 条's delete rule. The guard is the
// fact recorded by New(): only a Server that initialized its own per-process
// file may remove it — a hand-assembled fixture, a Server whose New() failed
// before the save, or one whose Start-failure cleanup already removed the file
// touches nothing. Another daemon's file and the legacy global auth.json are
// never in reach: DeleteProcessAuth addresses exactly this daemon's path.
func (s *Server) finishProcessAuthCleanup(httpErr, portalErr error) {
	s.shutdownMu.Lock()
	owned := s.processAuthFileReady
	s.shutdownErr = errors.Join(httpErr, portalErr)
	s.shutdownMu.Unlock()
	if !owned {
		return
	}
	if s.shutdownErr != nil {
		// Any shutdown error or ordinary-request timeout: keep the 0600 file
		// for operator cleanup. Deleting here would turn a still-running (or
		// still-retrying) request into an authentication 503 — the exact
		// "不得提前删除制造 503" the plan forbids — and an abnormal exit's
		// residue must never be auto-removed by anyone else either.
		s.logger.Printf("[shutdown] warning: graceful shutdown incomplete; this daemon's per-process token file is RETAINED for operator cleanup (no token, path or account is printed): http=%v portal=%v", httpErr, portalErr)
		return
	}
	if err := config.DeleteProcessAuth(s.daemonID); err != nil {
		// Delete failure is a warning, not a shutdown failure: the file stays
		// (the remove did not happen) and nothing else is touched.
		s.logger.Printf("[shutdown] warning: graceful shutdown completed but this daemon's per-process token file could not be removed; it is RETAINED for operator cleanup: %v", err)
		return
	}
	s.shutdownMu.Lock()
	s.processAuthFileReady = false
	s.shutdownTokenRemoved = true
	s.shutdownMu.Unlock()
}

// startFailureCleanup is the Start-failure half of §6.B 第 2 条 / TASK T12
// "失败清理": a Start that never completed must not leave this daemon's token
// file behind. The poller rollback stays where it already is (the single
// rollback point in Start); this is the file half, and it is best-effort — a
// failed remove is a token-free warning.
//
// The startedOK guard is what keeps this safe: a SECOND Start that fails on a
// server whose FIRST Start succeeded must not delete the file the running
// listener is still authenticating with.
func (s *Server) startFailureCleanup() {
	s.shutdownMu.Lock()
	started := s.startedOK
	owned := s.processAuthFileReady
	s.shutdownMu.Unlock()
	if started || !owned {
		return
	}
	if err := config.DeleteProcessAuth(s.daemonID); err != nil {
		s.logger.Printf("[shutdown] warning: start failed and this daemon's per-process token file could not be removed; it is RETAINED for operator cleanup: %v", err)
		return
	}
	s.shutdownMu.Lock()
	s.processAuthFileReady = false
	s.shutdownTokenRemoved = true
	s.shutdownMu.Unlock()
}

// withShutdownAbort wraps the /__opencode/ proxy mount so an established
// upstream stream (opencode's own SSE/events) ends on the shutdown signal
// instead of occupying the 5-second ordinary-request bound. The cancellation
// is scoped to THIS request's derived context, so ordinary main-site requests
// keep their full grace, and the ReverseProxy inside the handler aborts its
// round trip because it forwards the request context verbatim.
func (s *Server) withShutdownAbort(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sig := s.shutdownSignal()
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			// r.Context() is cancelled by net/http when ServeHTTP returns, so
			// this goroutine cannot outlive the request either way.
			select {
			case <-sig:
				cancel()
			case <-ctx.Done():
			}
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
