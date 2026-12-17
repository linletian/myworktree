package app

// auth_lifecycle.go — T13: the main site's authentication decisions are made
// by the daemon-wide authentication centre (internal/authn) instead of each
// call site reading auth.json on its own (PLAN §2.1 状态矩阵, §4.2 第 4/7/8
// 条, §5.B 第 1/2/7 条, §5.A 第 6/7 条); T14 adds the per-request generation
// binding and the revocation context handlers select on (§5.B 第 2 条, §2.2
// 第 7 条).
//
// What lives here, and what deliberately does NOT:
//
//   - One handle: Server.authRev (the *authn.Revocation published by
//     AuthnCenter) is the single client-token truth for the main site. withAuth
//     and POST /login ask the centre to refresh and then read its snapshot;
//     neither calls config.Load() to decide a gate any more. The dsh proxy and
//     the dsh iframe src read the SAME centre through their bridge (T40/T41),
//     and the opencode upstream credential is the separate in-memory
//     s.opencodeAuthToken (T12a, §2.3 第 1 条) — that value is the upstream
//     process credential (§4.2 第 7 条), not a client gate, and rewriting the
//     upstream protocol is the job of T40/T41/T62, not of this file.
//   - Request-level refresh is RETAINED, not replaced: the main site keeps the
//     hot-reload behaviour it always had, it just now publishes through the
//     authority (so a per-request change also bumps authGen and feeds the
//     revocation fan-out of T14). The poller added in Start is the detector
//     for rotations that happen while nobody is requesting (§2.2 第 2 条).
//   - Semantics preserved verbatim (T10's pure state machine): read/parse error
//     freezes token and generation and the caller answers 503; a token
//     mismatch keeps 401 / 429 / redirect. Two intentional changes: POST
//     /login's config-error classification, 401 → 503 (§4.2 第 4 条), and
//     #139 §2.2's empty-token row — a successfully loaded EMPTY token is no
//     longer a remote pass-through: withAuth fail-closes non-loopback requests
//     (API 401 / browser 302, never counted by the failure limiter) and POST
//     /login answers 400 "auth token not configured on server" for ANY form
//     token, minting nothing (T13).
//   - T14 request binding (bottom of this file): a remote request that passed
//     the token gate registers its generation in the ledger and detaches it
//     again when it returns (§5.B 第 2 条). Since T13 (#139 §2.2) there is no
//     empty-token pass-through any more — every bound request carries a real
//     credential — while the loopback bypass, the /login + csrf-token
//     passthrough and the empty-token rejection bind nothing. A
//     refused registration is never clamped and never retried (arbitration H4):
//     ErrStaleGeneration means "already revoked", so the request is rejected
//     outright, and ErrFutureGeneration means a caller handed this authority a
//     generation it never published, i.e. an internal, non-retryable 500.
//   - Nil-handle discipline (arbitration G2, option a — no internal/authn
//     change): a refused Register hands back no handle, and calling
//     Registration.Revoked() on a nil receiver panics, so the wiring here keeps
//     the handle inside authRequestBinding, exposes only a non-nil one to
//     handlers, and treats nil as the already-rejected/revoked state. The
//     accessors below guard that case instead of forwarding to nil.
//
// Token discipline: no function here formats, stores or logs a token. The one
// print surface is the poller event hook (authPollEventLog), which renders
// authn.PollEvent.String() — generations and counts only — and never calls
// Stop, never waits and never touches the network (T12 arbitration K1,
// poller.go's verbatim contract). Loader errors are deliberately not printed
// either: a loader failure can still surface the resolved token-file path,
// which embeds the account name (AGENTS.md §9), and the per-request 503 path
// must not spam the log anyway (§6.1 行「错误不连续刷敏感日志」 — the poller's
// debounced edge events are the reporting channel). The bind-refusal line
// added by T14 is the second print surface and carries a generation number plus
// authn's own error text, which names generations and nothing else; a refused
// stale generation is NOT logged at all, because the bump that made it stale is
// already reported by the poller event and this path runs per request.

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"myworktree/internal/authn"
)

// AuthnCenter returns the daemon-wide authentication authority: the single
// source of the client token, of authGen and of the connection ledger.
//
// It is exported on purpose — T40 (dsh) and T50 (Portal) must consume THIS
// handle instead of keeping their own copy of the token — but this task wires
// nothing but the main site through it. The handle is created lazily so a
// Server assembled without New() (the package's hand-wired test servers)
// still answers through one authority rather than panicking or falling back
// to a second, drifting token source.
func (s *Server) AuthnCenter() *authn.Revocation {
	return s.authAuthority()
}

// authAuthority returns the authority, creating it on first use. Guarded by
// authLifeMu; the returned handle is immutable afterwards.
func (s *Server) authAuthority() *authn.Revocation {
	s.authLifeMu.Lock()
	defer s.authLifeMu.Unlock()
	if s.authRev == nil {
		s.authRev = authn.New()
	}
	return s.authRev
}

// tokenLoader returns the Loader bound to the authority (T12a, §6.B 第 3 条).
// Production is authn.ProcessConfigLoader for THIS daemon's ID, assigned in
// New() next to the authority; a missing, damaged or over-permissive file is a
// load error ("unknown" → 503), never a silent empty success.
//
// authLoader is written once — in New(), or by a test before the server
// serves its first request — and never mutated afterwards, so the poller's
// goroutine and the request path may read it without synchronisation.
//
// There is NO global fallback any more: with a nil authLoader (hand-assembled
// fixtures only) this returns nil, Refresh answers ErrNoLoader and every gate
// reports 503. Falling back to the legacy global config would re-open exactly
// the cross-process coupling T12a removes, so a fixture that wants a gate
// must inject its own loader or per-process file. startAuthPoller likewise
// starts nothing without an explicit loader (rework M3①).
func (s *Server) tokenLoader() authn.Loader {
	return s.authLoader
}

// authInitialize performs the one baseline refresh of startup (PLAN §5.B 第 1
// 条): it establishes authGen AND the initial client token — the per-process
// token file's successfully-loaded value — that validateSecurity answers with.
// It is called from New(), i.e. before Start can bind anything. Because New()
// has just written that file (T12a), a successful Save normally makes this
// refresh succeed; a failure keeps the unbaselined behaviour described below.
//
// A failed load is not fatal here: the authority keeps its empty, unbaselined
// state, every remote request then answers 503, and validateSecurity refuses a
// non-loopback listener (§5.B 第 7 条). Returning the result lets New log a
// token-free summary once.
func (s *Server) authInitialize() authn.ApplyResult {
	return s.authAuthority().Refresh(s.tokenLoader())
}

// authRefreshForRequest refreshes the authority the way the main site always
// did, and returns the client token to gate this request against. ok=false
// means "unknown" — a failed or absent load — and the caller must answer 503
// rather than treating the request as unauthenticated (§2.1 读取失败行).
//
// The Snapshot read is a second lock pass after Refresh, so a concurrent bump
// can land in between; that is benign and safe: the token returned is then
// the newest successfully loaded value, which is exactly what a gate must
// compare against. The reverse ordering (snapshot before refresh) is not safe
// and is not used.
func (s *Server) authRefreshForRequest() (token string, ok bool) {
	rev := s.authAuthority()
	res := rev.Refresh(s.tokenLoader())
	if !res.OK {
		return "", false
	}
	return rev.Snapshot().Token, true
}

// authClientToken returns the initial client token for the non-loopback
// startup check (§5.B 第 7 条). ok=false means the authority never observed a
// successful load, which must fail a non-loopback start just as an empty token
// does. The initial refresh of New() normally supplies it; the refresh here
// only covers a Server whose authority was created lazily.
func (s *Server) authClientToken() (token string, ok bool) {
	rev := s.authAuthority()
	snap := rev.Snapshot()
	if !snap.BaselineSet || !snap.LastLoadOK {
		if res := rev.Refresh(s.tokenLoader()); !res.OK {
			return "", false
		}
		snap = rev.Snapshot()
	}
	return snap.Token, snap.BaselineSet
}

// startAuthPoller starts the daemon's ONE background token poller (PLAN §5.A
// 第 6 条, §2.2 第 2 条); the interval defaults to authn.DefaultPollInterval
// (1 second) and authPollInterval is the test seam for a compressed period.
//
// The poller is created once and reused, so a repeated Start is the poller's
// own idempotent no-op instead of a second goroutine competing for the
// authority's single poller slot. A non-nil error means that slot is held by
// another poller — a wiring bug with no sane fallback, since a daemon without
// its detector silently stops honouring §2.2 第 2 条 — and Start propagates
// it so the daemon fails loudly instead.
//
// REWORK M3① — a server whose authLoader was never set starts NO poller and
// returns nil. The earlier "fall back to ConfigLoader" reading of the seam is
// withdrawn here and only here: it turned every hand-assembled fixture in this
// package into a live 1-second poller on the REAL ~/.config/myworktree/auth.json
// (§2.2 第 2 条的检测机制被复制到了填充上), i.e. an amplified read of a credential
// file no test asked to touch (AGENTS.md §8). Production is unaffected: New()
// is the only production constructor and it always assigns authLoader next to
// the authority, so "no loader" means "nobody configured a token source", and
// polling nothing is the honest reading rather than a silent guess.
func (s *Server) startAuthPoller() error {
	// M3①: no explicit loader, no background poller — NOT ConfigLoader. The
	// per-request gate still resolves a loader through tokenLoader(), so this
	// withdraws the background poll only, never the authentication decision.
	if s.authLoader == nil {
		return nil
	}

	// Resolved before authLifeMu is taken: authAuthority locks it itself, and
	// sync.Mutex is not reentrant. A Server assembled without New() (the
	// package's hand-wired test servers) therefore still gets an authority
	// instead of a refused start.
	rev := s.authAuthority()
	s.authLifeMu.Lock()
	if s.authPoller == nil {
		interval := s.authPollInterval
		if interval <= 0 {
			interval = authn.DefaultPollInterval
		}
		p := authn.NewPollerWithInterval(rev, s.tokenLoader(), interval)
		// Hook set before Start, so the seed refresh's baseline event is not
		// missed. This is the only log surface this task adds.
		p.SetEventHook(s.authPollEventLog)
		s.authPoller = p
	}
	p := s.authPoller
	s.authLifeMu.Unlock()
	return p.Start()
}

// authPollEventLog is the poller's token-free event sink (PLAN §5.A 第 7 条).
//
// Re-checked against the hard contract T12 delivered (arbitration K1), point
// by point, because this hook runs inline on the daemon's only detector:
//   - it does NOT call Poller.Stop — not on this poller, not on any other;
//     a Stop here would self-join the goroutine invoking it and leak the
//     authority's poller slot forever;
//   - it waits for nothing: no network, no client, no instance Manager/Stop,
//     no lock held across I/O;
//   - it returns promptly: one buffered logger write of a pre-rendered
//     string;
//   - it cannot print a token: PollEvent carries generations and counts only,
//     and String() is authn's sanctioned renderer for exactly this purpose.
func (s *Server) authPollEventLog(ev authn.PollEvent) {
	if s.logger == nil {
		return
	}
	s.logger.Printf("[authn] %s", ev)
}

// stopAuthPoller stops and JOINS the poller (PLAN §5.A 第 6 条 "停止并 join"),
// idempotently: after it returns there is no tick, no goroutine and no held
// poller slot, and the field is kept so a later Start reuses the same poller.
// Stop is joined outside authLifeMu so a slow in-flight config.Load never
// blocks an unrelated accessor.
func (s *Server) stopAuthPoller() {
	s.authLifeMu.Lock()
	p := s.authPoller
	s.authLifeMu.Unlock()
	if p != nil {
		p.Stop()
	}
}

// authPollerRunning reports whether the poller loop is live (test/diagnostic).
func (s *Server) authPollerRunning() bool {
	s.authLifeMu.Lock()
	defer s.authLifeMu.Unlock()
	return s.authPoller != nil && s.authPoller.Running()
}

// authPollerStats returns the poller's token-free counters (test/diagnostic).
// ok=false when no poller has been built yet.
func (s *Server) authPollerStats() (authn.PollStats, bool) {
	s.authLifeMu.Lock()
	defer s.authLifeMu.Unlock()
	if s.authPoller == nil {
		return authn.PollStats{}, false
	}
	return s.authPoller.Stats(), true
}

// ---------------------------------------------------------------------------
// T14 — per-request generation binding and revocation context (§5.B 第 2 条)
// ---------------------------------------------------------------------------

// authRequestCtxKey is the unexported context key under which a bound remote
// request carries its revocation context. Unexported on purpose: no other
// package can collide with it, and nothing outside this file mints a binding.
type authRequestCtxKey struct{}

// authRequestBinding is the per-request revocation context of ONE remote
// request that passed the token gate.
//
// It owns the two things T20 (TTY), T21 (log SSE) and T32 (proxy) need to tell
// a revocation apart from an ordinary network disconnect:
//
//   - revoked: closed exactly once, either by the authority's revoke hook or by
//     a refused bind. It is NOT the request context: r.Context().Done() still
//     only reports the peer going away, so a handler that selects on both can
//     distinguish "revoked" from "the client dropped" (§5.B 第 2/3 条).
//   - reg: the registry handle that makes the unregister symmetric. It is nil
//     exactly when Register refused, and the nil case is the rejected state
//     (arbitration G2, option a): Registration.Revoked() panics on a nil
//     receiver, so the guard lives here, in the single place that reads it, and
//     a nil handle is reported as revoked rather than ever being dereferenced.
//
// The fields are written before the binding is published into a request context
// and never mutated afterwards, so readers that obtained the binding through a
// *http.Request need no synchronisation beyond that publication.
type authRequestBinding struct {
	gen     uint64
	revoked chan struct{}
	once    sync.Once
	reg     *authn.Registration

	// ac is T19's authentication context (PLAN §5.F 第 3 条): purpose/audience/
	// expiry for a cookie-session request, the zero value for a master-token
	// request, whose lifetime stays bounded by authGen alone (the empty-token
	// pass-through that also used to land here is gone since T13 #139 §2.2).
	// Written before the binding is published, never mutated afterwards — the
	// same discipline as the fields above — so a handler holding the request
	// needs no synchronisation to read it.
	ac AuthContext
}

// AuthContext is the request-scoped authentication context of a request that
// passed the remote gate (PLAN §5.F 第 3 条, §2.5 第 6 条).
//
// It distinguishes the two credentials the main site accepts, which is the
// whole point of the type:
//
//   - a cookie-session request authenticated with a signed main lease: the
//     purpose, the process audience and the lease's absolute expiry, exactly
//     what authn.VerifyLease vouched for and nothing else;
//   - a master-token API request (Bearer or query): CookieSession false and
//     Expiry zero, i.e. no lease
//     lifetime is invented for a credential that never had one — such a
//     session is retired by an authGen revocation only, never by a 24h clock
//     (§2.5 第 4 条, T19 禁止项 "不给 API token 强加 24h").
//
// The zero value is therefore a meaningful, correct context, and no field ever
// carries a token, a lease value or a signature (§2.2 第 8 条).
type AuthContext struct {
	// CookieSession is true only when the request authenticated with a valid
	// per-daemon lease cookie.
	CookieSession bool

	// Purpose is the lease purpose (main for the main site) of a cookie
	// session, and empty for a master-token request.
	Purpose authn.Purpose

	// Audience is the process instance_id the lease was minted for, and empty
	// for a master-token request.
	Audience string

	// Expiry is the lease's absolute expiry, or the zero value when the
	// request carries no lease.
	Expiry time.Time
}

// terminalReason reports why this binding is over, or ReasonNone while it is
// still live. A refused bind (nil handle, arbitration G2 option a) answers
// ReasonRevoked, so the T20 close reason it produces stays exactly the
// pre-T19 literal: nothing about a revocation moved.
func (b *authRequestBinding) terminalReason() authn.DisconnectReason {
	if b == nil {
		return authn.ReasonNone
	}
	if b.reg == nil {
		return authn.ReasonRevoked
	}
	return b.reg.Reason()
}

// notifyRevoked closes the notification channel exactly once. It is the
// RevokeHook handed to the ledger for BOTH terminal reasons: a generation
// revocation (T11) and an expiry deadline (T17/T19) publish through the same
// authn.runHooks, so one hook and one latch serve both — the structural reason
// "expired and revoked at the same instant" notifies exactly once (§5.F 第 4
// 条 "到期与撤销共用幂等断开"). The contract is unchanged: non-blocking (close
// never waits), idempotent (sync.Once, so an extra call from any teardown path
// is a no-op), and free of any token, address or payload — it closes over the
// channel and nothing else. The REASON is deliberately not carried here: the
// handler asks the ledger (terminalReason above) when it wakes up, so whichever
// path won the race is the reason that reaches the wire.
func (b *authRequestBinding) notifyRevoked() {
	b.once.Do(func() { close(b.revoked) })
}

// authBindingFromRequest returns the binding of r, or nil when r carries none
// (loopback bypass, /login and csrf-token passthrough, or a request that never
// went through the gate).
func authBindingFromRequest(r *http.Request) *authRequestBinding {
	if r == nil {
		return nil
	}
	b, _ := r.Context().Value(authRequestCtxKey{}).(*authRequestBinding)
	return b
}

// AuthRevoked reports whether this request's authentication generation has been
// revoked, i.e. whether the handler must stop serving and tear itself down.
//
// The states are exhaustive and each one is pinned by a test:
//
//   - no binding (loopback bypass, /login, a request that never passed the
//     gate): false — nothing was ever bound, so nothing was revoked;
//   - binding with a nil handle (Register refused, arbitration G2 option a):
//     true — a refused bind IS the rejected state;
//   - live handle: the ledger's own answer;
//   - revoked handle: true, and it stays true after the request's own
//     Unregister, so a late close is never mistaken for a normal one.
func AuthRevoked(r *http.Request) bool {
	b := authBindingFromRequest(r)
	if b == nil {
		return false
	}
	if b.reg == nil {
		return true
	}
	return b.reg.Revoked()
}

// AuthRevokeNotify returns the channel that is closed when this request's
// generation is revoked. It is the distinguishable revocation signal §5.B 第 2
// 条 asks for: separate from r.Context(), so a handler can tell a revocation
// from a network disconnect.
//
// nil means "this request is not bound" (loopback /login-class paths): nil is
// inert in a select, which is the correct answer for a transport the authority
// deliberately does not revoke. A refused bind returns an ALREADY CLOSED channel
// (nil-handle semantics, G2), so the handler branch fires instead of waiting
// forever on a registration that does not exist. After a normal Unregister of a
// request that was never revoked the channel stays open and can never fire,
// because the ledger no longer holds the entry.
func AuthRevokeNotify(r *http.Request) <-chan struct{} {
	b := authBindingFromRequest(r)
	if b == nil {
		return nil
	}
	return b.revoked
}

// AuthGeneration returns the generation this request authenticated at and
// whether it is bound in the ledger right now. It is the token-free handle
// T32-style code logs and compares instead of any credential.
//
// bound=false covers both "never bound" (gen 0) and "bind refused" (gen is then
// the generation the bind attempted, so the refusal stays diagnosable).
func AuthGeneration(r *http.Request) (gen uint64, bound bool) {
	b := authBindingFromRequest(r)
	if b == nil {
		return 0, false
	}
	if b.reg == nil {
		return b.gen, false
	}
	return b.reg.Gen(), true
}

// AuthRequestContext returns the authentication context of a bound request and
// whether it carries one at all (PLAN §5.F 第 3 条).
//
// The states are exhaustive:
//
//   - unbound request (loopback bypass, /login, never gated): zero context,
//     false — no credential was ever accepted, so there is nothing to report;
//   - cookie-session request: CookieSession true with the purpose, audience and
//     absolute expiry the lease verification vouched for;
//   - master-token request: bound true with the ZERO
//     context — Expiry is deliberately zero, because such a credential has no
//     lease lifetime and must not acquire one (§2.5 第 4 条).
func AuthRequestContext(r *http.Request) (AuthContext, bool) {
	b := authBindingFromRequest(r)
	if b == nil {
		return AuthContext{}, false
	}
	return b.ac, true
}

// AuthTerminalReason returns the reason the authority ended this request's
// session, and whether it has ended it (PLAN §5.F 第 4 条, §2.5 第 6 条). It
// is how a transport tells "revoked" from "expired" while both still ride the
// ONE notification channel: the channel says stop, this says why.
//
//   - unbound request: (ReasonNone, false) — nothing was ever bound;
//   - live binding: (ReasonNone, false) until the authority decides;
//   - revoked binding: (ReasonRevoked, true), including a refused bind, so the
//     T20 wording for a refused bind is unchanged;
//   - expired binding: (ReasonExpired, true) — and Revoked() stays false for
//     it, which is the observable proof an expiry never borrows the revoked
//     reason (§2.2 第 5 条).
//
// The read is one RLock pass on the ledger and never touches a file, a lease or
// a token (§2.2 第 4 条). It is safe from any handler goroutine: the binding's
// handle is published by the binding goroutine before that goroutine serves the
// request, so a reason can never be read from an unpublished handle.
func AuthTerminalReason(r *http.Request) (authn.DisconnectReason, bool) {
	b := authBindingFromRequest(r)
	if b == nil {
		return authn.ReasonNone, false
	}
	reason := b.terminalReason()
	return reason, reason != authn.ReasonNone
}

// authRefreshRemoteGate is authRefreshForRequest plus the generation the
// request must bind to (§5.B 第 2 条). ok=false means "unknown" and the caller
// answers 503 exactly as before.
//
// The token and the generation come from ONE Snapshot read, so the generation a
// request binds is the generation its token was compared against — which is
// what makes a bump landing after this read a genuine race to be refused by
// Register rather than a mismatch between credential and ledger entry.
func (s *Server) authRefreshRemoteGate() (token string, gen uint64, ok bool) {
	rev := s.authAuthority()
	res := rev.Refresh(s.tokenLoader())
	if !res.OK {
		return "", 0, false
	}
	snap := rev.Snapshot()
	return snap.Token, snap.AuthGen, true
}

// authBindRemoteRequest attaches gen to the ledger and hands back a request
// whose context carries the revocation context for it (§5.B 第 2 条). This is
// the MASTER-TOKEN shape: no expiry, no timer, retired by authGen alone.
//
// The generation read and this Register call leave a window in which the
// authority may have bumped — that window is the §2.2 第 7 条 race, and
// authn answers it inside its own critical section with ErrStaleGeneration. This
// function neither clamps the generation nor retries the registration (仲裁 H4);
// it returns the error for authBindAndServeRemote to map, after marking the
// binding revoked so a nil handle is never an ambiguous "maybe bound" state.
func (s *Server) authBindRemoteRequest(r *http.Request, gen uint64) (*http.Request, error) {
	return s.authBindRemoteRequestContext(r, gen, AuthContext{})
}

// authBindRemoteRequestContext is the single bind body behind both credentials
// (PLAN §5.F 第 3/4 条). The ONLY thing an authentication context changes is
// which ledger entry point the session enters through:
//
//   - zero expiry (master token; since T13 the only zero-expiry binding): plain Register —
//     bit-for-bit the T14 behaviour, no clock read, no timer (§2.5 第 4 条);
//   - a lease expiry (cookie session): RegisterExpiring, so the registry arms
//     exactly one server-side timer for the lease's fixed deadline and the
//     session ends at that deadline even with no traffic and an unchanged
//     master token (§5.F 第 4 条).
//
// Neither entry point bumps authGen — authGen moves only when a Refresh changes
// the token — so a cookie expiring never revokes another session's still-valid
// lease (§2.5 第 6 条, T19 禁止项). The generation comparison, the hook and the
// nil-handle discipline are shared verbatim, which is why both reasons travel
// through the same notification channel and the same idempotent detach.
func (s *Server) authBindRemoteRequestContext(r *http.Request, gen uint64, ac AuthContext) (*http.Request, error) {
	b := &authRequestBinding{gen: gen, revoked: make(chan struct{}), ac: ac}
	// The hook closes over b and nothing else: it cannot see or print a token,
	// and it still reaches the notification channel when Register succeeded and
	// the revocation lands before b.reg is published below.
	var (
		reg *authn.Registration
		err error
	)
	if ac.Expiry.IsZero() {
		reg, err = s.authAuthority().Register(gen, b.notifyRevoked)
	} else {
		reg, err = s.authAuthority().RegisterExpiring(gen, ac.Expiry, b.notifyRevoked)
	}
	b.reg = reg
	if err != nil {
		b.notifyRevoked()
	}
	return r.WithContext(context.WithValue(r.Context(), authRequestCtxKey{}, b)), err
}

// authUnbindRequest is the symmetric counterpart of authBindRemoteRequest
// (§5.A 第 5 条): it detaches the registration when the request returns. It is
// safe on any request — unbound requests carry no binding, a nil handle is a
// documented no-op, and a handle a revocation already detached detaches to
// false — so every return path of the request may call it, repeatedly.
//
// It never closes the notification channel: only a revocation closes it, which
// is what keeps "unregistered normally" distinguishable from "revoked".
func (s *Server) authUnbindRequest(r *http.Request) {
	b := authBindingFromRequest(r)
	if b == nil {
		return
	}
	b.reg.Unregister() // nil handle: authn's documented no-op
}

// authBindAndServeRemote serves a remote request that has PASSED the token
// gate: bind its generation, serve it with the bound request, unregister it on
// the way out. Since T13 (#139 §2.2) withAuth's token-match path reaches the
// bind through the Context variant below, and this shape is the shared
// zero-expiry body — tests and any future master-token call site use it — so
// no path can forget the bind or the unregister (§5.B 第 2 条).
//
// Refusals are mapped here and nowhere else:
//
//   - ErrStaleGeneration: the generation was revoked between the snapshot and
//     this bind, so letting the request continue would be exactly the "旧代际
//     继续以旧凭证访问" the card forbids. Rejected outright, with the close
//     notification already set — 401 for API clients, and the existing login
//     redirect for browsers, matching the mismatch path so no browser sees a
//     new raw 401 page. No clamp, no re-register, no limiter bookkeeping (the
//     client's token was in fact correct).
//   - ErrFutureGeneration anything else: the caller supplied a generation this
//     authority never published, i.e. an internal wiring bug and not a client
//     credential problem. 500, non-retryable, logged once with generations only
//     (authn's error text names generations and nothing else, 仲裁 G6).
func (s *Server) authBindAndServeRemote(w http.ResponseWriter, r *http.Request, gen uint64, next http.Handler) {
	s.authBindAndServeRemoteContext(w, r, gen, AuthContext{}, next)
}

// authBindAndServeRemoteContext is authBindAndServeRemote with T19's
// authentication context (§5.F 第 3/4 条): a cookie-session request arrives here
// carrying the lease it authenticated with, and the bind behind it therefore
// enters the ledger through RegisterExpiring so the deadline is enforced
// server-side; a master-token request arrives with the zero context and takes
// the plain bind, exactly as before. Every other rule — the refusal mapping, the
// unregister-on-the-way-out, the browser redirect shape — is the same code, so
// the two credentials cannot drift.
func (s *Server) authBindAndServeRemoteContext(w http.ResponseWriter, r *http.Request, gen uint64, ac AuthContext, next http.Handler) {
	bound, err := s.authBindRemoteRequestContext(r, gen, ac)
	if err != nil {
		// Nothing entered the ledger, so there is nothing to unregister: the
		// binding returned here is already marked revoked and owns no handle.
		if errors.Is(err, authn.ErrStaleGeneration) {
			if isAPIClient(r) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			redirectURL := "/login"
			if r.URL != nil && r.URL.Path != "/" {
				redirectURL = "/login?next=" + url.QueryEscape(r.URL.Path)
			}
			http.Redirect(w, r, redirectURL, http.StatusFound)
			return
		}
		if s.logger != nil {
			s.logger.Printf("[authn] remote request bind refused at gen %d (internal, not retryable): %v", gen, err)
		}
		http.Error(w, "auth state error", http.StatusInternalServerError)
		return
	}
	defer s.authUnbindRequest(bound)
	next.ServeHTTP(w, bound)
}

// ---------------------------------------------------------------------------
// T16 — per-daemon main lease: issuance, verification, navigation ruling
// (PLAN §5.F 第 2 条, §2.5 第 2/3/4/5/6/10/12 条, §4.3.1 八项 1/2/5)
// ---------------------------------------------------------------------------

// legacyTokenCookie is the pre-T16 browser cookie that used to carry the raw
// master token (§2.5 第 3 条). It is never set again; every successful main
// lease mint clears it on the matching Path as a best-effort cleanup, and a
// cleanup failure can never block the new session because the clear is a
// plain header write with no server state behind it.
const legacyTokenCookie = "mw_token"

// authLeaseNow reads the injected lease clock (T15 authn.Clock seam, Server
// field authLeaseClock): production stays on the real clock, tests inject a
// fake to pin the fixed 24h expiry and its exact boundary (§5.F 第 2 条).
func (s *Server) authLeaseNow() time.Time {
	if s.authLeaseClock != nil {
		return s.authLeaseClock()
	}
	return time.Now()
}

// mainLeaseCookieName resolves mw_main_<instance_id>_lease for THIS process
// audience (authn.CookieName, §2.5 第 3 条). ok=false means the server has
// no cookie-name-safe audience — a hand-assembled fixture without the T28
// daemonID — so it can neither mint nor look up a main lease.
func (s *Server) mainLeaseCookieName() (string, bool) {
	name, err := authn.CookieName(authn.PurposeMain, s.daemonID)
	if err != nil {
		return "", false
	}
	return name, true
}

// cookieIsSecure mirrors the pre-existing Secure rule of this package's
// cookies verbatim: TLS in-process, or the reverse proxy said https.
func cookieIsSecure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// authIssueMainLease mints the fixed now+24h main lease of PLAN §5.F 第 2 条
// for the current master token and writes exactly two Set-Cookie headers:
// the per-daemon lease cookie (HttpOnly, SameSite=Lax, Secure per the
// existing rule, Path=/, MaxAge = remaining lifetime) and the Max-Age=0
// deletion of the legacy mw_token on the same Path.
//
// Refusal branches, none of which touches the caller's redirect or status:
//   - empty master token — no lease is ever minted and no cookie is written
//     at all (§5.F 第 2 条, authn 空 token 拒绝);
//   - no cookie-name-safe audience (hand-assembled fixture) — logged once
//     with authn's static error text, no token, no cookie.
//
// A mint failure never echoes the token or the lease (§5.F 第 1 条).
func (s *Server) authIssueMainLease(w http.ResponseWriter, r *http.Request, masterToken string) bool {
	if authn.IsTokenEmpty(masterToken) {
		return false
	}
	name, ok := s.mainLeaseCookieName()
	if !ok {
		if s.logger != nil {
			s.logger.Printf("[authn] main lease mint refused: audience is not cookie-name safe (T28 daemonID missing)")
		}
		return false
	}
	now := s.authLeaseNow()
	lease, err := authn.IssueLease(masterToken, authn.PurposeMain, s.daemonID, authn.MaxLeaseTTL, func() time.Time { return now })
	if err != nil {
		if s.logger != nil {
			s.logger.Printf("[authn] main lease mint refused: %v", err)
		}
		return false
	}
	// MaxAge = remaining lifetime. The lease expiry is wholeSecond(now+24h),
	// so against the same whole-second floor of now the remainder is exact;
	// the lease never slides — this call mints, ordinary requests never
	// re-issue (§2.5 第 2 条).
	maxAge := int(now.Add(authn.MaxLeaseTTL).Unix() - now.Unix())
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    lease,
		Path:     "/",
		MaxAge:   maxAge,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   cookieIsSecure(r),
	})
	// Best-effort legacy clear (§5.F 第 2 条): same host, same Path,
	// Max-Age=0. Go renders MaxAge<0 on the wire as Max-Age=0.
	http.SetCookie(w, &http.Cookie{
		Name:     legacyTokenCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   cookieIsSecure(r),
	})
	return true
}

// authRequestCarriesMainLease is the cheap cookie-presence pre-check that
// lets GET /login consult the centre ONLY when there is something to verify:
// a request without a lease cookie never triggers a token load there, which
// is exactly the pre-T16 shape of that branch (no ?token= → no refresh).
func (s *Server) authRequestCarriesMainLease(r *http.Request) bool {
	name, ok := s.mainLeaseCookieName()
	if !ok {
		return false
	}
	c, err := r.Cookie(name)
	return err == nil && c.Value != ""
}

// authMainLeaseValid answers the only cookie question the main site asks
// after T16: does this request carry a main-purpose lease signed by the
// CURRENT master token for THIS process audience (§2.5 第 4 条)? The check
// runs authn.VerifyLease — constant-time signature comparison, absolute
// expiry on the injected clock, horizon cap — so expired, forged, tampered,
// wrong purpose, wrong audience and post-rotation leases all answer false,
// and the legacy mw_token cookie is not even consulted: it is never migrated
// and requires a re-login (§5.F 第 2 条). Errors are deliberately not
// returned or logged: they are static authn strings, and this runs per
// request; the caller maps false onto the existing re-login shape.
func (s *Server) authMainLeaseValid(r *http.Request, masterToken string) bool {
	_, ok := s.authMainLeaseContext(r, masterToken)
	return ok
}

// authMainLeaseContext is authMainLeaseValid with the claims it vouched for
// (PLAN §5.F 第 3 条, T19 第 1 条): ONE VerifyLease call, whose purpose,
// audience and absolute expiry become the request's authentication context and
// the expiry the ledger arms its timer from. ok=false is exactly the false of
// authMainLeaseValid — empty token, no cookie-name-safe audience, absent
// cookie, malformed, forged, wrong purpose, wrong audience, rotated token,
// reached expiry or beyond the horizon — and the caller then binds nothing,
// because the request is rejected on the existing re-login path.
//
// T16's issuance and verification semantics are untouched: this function adds
// no check, no second read and no new clock; it stops discarding the claims
// the same verification already produced.
func (s *Server) authMainLeaseContext(r *http.Request, masterToken string) (AuthContext, bool) {
	if authn.IsTokenEmpty(masterToken) {
		return AuthContext{}, false
	}
	name, ok := s.mainLeaseCookieName()
	if !ok {
		return AuthContext{}, false
	}
	c, err := r.Cookie(name)
	if err != nil || c.Value == "" {
		return AuthContext{}, false
	}
	claims, err := authn.VerifyLease(masterToken, c.Value, authn.PurposeMain, s.daemonID, s.authLeaseClock)
	if err != nil {
		return AuthContext{}, false
	}
	return AuthContext{
		CookieSession: true,
		Purpose:       claims.Purpose,
		Audience:      claims.Audience,
		Expiry:        claims.Expiry,
	}, true
}

// authCloseReason is the fixed, token-free WS close reason for this request's
// terminal authority decision (PLAN §2.2 第 5 条, §2.5 第 6 条): "authentication
// revoked" for a generation bump, "authentication expired" for a lease deadline,
// and the revoked literal as the fallback for a refused bind and for any state
// where no reason was recorded. The fallback is deliberate: T20's wire contract
// for a revoked or refused session stays the byte-exact pre-T19 frame, and only
// a genuine ReasonExpired changes the wording.
func authCloseReason(r *http.Request) string {
	if reason, terminated := AuthTerminalReason(r); terminated {
		if cr := reason.CloseReason(); cr != "" {
			return cr
		}
	}
	return ttyAuthRevokedReason
}

// isPageNavigation is the fixed page-navigation ruling of PLAN §5.F 第 2 条,
// used ONLY to decide whether a successful query-token authentication may
// bootstrap a cookie — never to decide authentication itself:
//   - GET/HEAD only;
//   - paths under /api/ are never page navigations;
//   - if Sec-Fetch-Mode is present it MUST be "navigate" (no-cors/cors and
//     every other mode are refused);
//   - only when that header is absent does Accept containing text/html
//     qualify the request. Sec-Fetch is never relied on alone, and its
//     absence never opens the door by itself either.
func isPageNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL == nil || strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return strings.EqualFold(mode, "navigate")
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}
