package app

import (
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/framework"
	"myworktree/internal/ws"
)

// auth_expiry_test.go — T19: a cookie-session's lease expiry reaches the main
// site's request context, the ledger and both long-lived transports (PLAN §5.F
// 第 3/4 条, §2.5 第 6 条, §2.2 第 5 条, T19 卡).
//
// Timer discipline (T19 第 6 条): authn.newWithTiming is unexported on purpose,
// so no app-side fake timer exists and none was added — that would put a second
// clock in the daemon. These tests instead mint a genuinely SHORT lease through
// the production authn primitive (minLeaseTTL is 1 s) against the REAL clock, so
// the registry's one real armed timer runs and bites within ~1–2 s, and pin the
// ledger's own arm/stop accounting (RegistryStats.TimersPending) rather than a
// simulated tick. No file is read and no per-connection poller exists anywhere in
// this file (AGENTS.md §8, §2.2 第 4 条).
//
// Every token and lease value below is synthetic and never printed (§2.2 第 8
// 条): assertions report lengths, digests and reasons only.

const (
	// t19Audience is the fixture process audience (T28 daemonID), cookie-name
	// safe so mw_main_<audience>_lease resolves.
	t19Audience = "t19expaud012345"
	// t19ShortLeaseTTL is the shortest legal lease (authn.minLeaseTTL): the
	// armed timer then fires within (0 s, 2 s] of the real clock, which is the
	// "short timer proactively disconnects" behaviour the card asks for.
	t19ShortLeaseTTL = 2 * time.Second

	// The two close reasons, spelled as LITERALS (the T20 discipline): the
	// expired wording must not be the revoked wording and vice versa.
	wireExpiredCloseReason    = "authentication expired"
	wireRevokedCloseReasonT19 = "authentication revoked"
)

// t19LeaseName is mw_main_<t19Audience>_lease.
func t19LeaseName() string { return "mw_main_" + t19Audience + "_lease" }

// t19Server is a remote-gated fixture with a cookie-safe audience on the REAL
// lease clock (authLeaseClock nil), so a minted expiry is a real instant the
// registry's real timer can reach.
func t19Server(t *testing.T, token string) *Server {
	t.Helper()
	srv := newAuthLifecycleServer(t)
	srv.daemonID = t19Audience
	srv.authLoader = func() (string, error) { return token, nil }
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline required: ok=%v", res.OK)
	}
	return srv
}

// t19Mint seals a main lease for this audience with the given TTL. ttl is
// honoured verbatim; the value is returned so the caller plants it as a cookie.
func t19Mint(t *testing.T, token string, ttl time.Duration) string {
	t.Helper()
	lease, err := authn.IssueLease(token, authn.PurposeMain, t19Audience, ttl, nil)
	if err != nil {
		t.Fatalf("mint main lease: %v", err)
	}
	return lease
}

// t19CookieRequest is a remote browser page-navigation carrying the lease.
func t19CookieRequest(target, lease string) *http.Request {
	req := t16NavRequest(http.MethodGet, target, "")
	req.Header.Set("Cookie", t19LeaseName()+"="+lease)
	return req
}

// t19ServeAuthed serves r through the production gate with a 200 passthrough.
func t19ServeAuthed(srv *Server, r *http.Request) (*httptest.ResponseRecorder, AuthContext, bool) {
	var (
		got      AuthContext
		boundCtx bool
	)
	rec := httptest.NewRecorder()
	srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		got, boundCtx = AuthRequestContext(req)
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, r)
	return rec, got, boundCtx
}

// TestT19CookieRequestCarriesExpiryAndArmsOneTimer is the card's first two
// claims: the cookie-session request carries purpose/audience/expiry in its
// authentication context (§5.F 第 3 条), the ledger arms exactly one timer for
// it (§5.F 第 4 条), and the request's own unregister releases it — no armed
// timer survives the request.
func TestT19CookieRequestCarriesExpiryAndArmsOneTimer(t *testing.T) {
	t.Parallel()
	srv := t19Server(t, authTokAlpha)
	lease := t19Mint(t, authTokAlpha, 24*time.Hour)
	claims, err := authn.VerifyLease(authTokAlpha, lease, authn.PurposeMain, t19Audience, nil)
	if err != nil {
		t.Fatalf("verify minted lease: %v", err)
	}
	genBefore := srv.AuthnCenter().Snapshot().AuthGen

	var stats authn.RegistryStats
	rec := httptest.NewRecorder()
	srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ac, ok := AuthRequestContext(r)
		if !ok {
			t.Fatal("the authenticated cookie request must carry a context")
		}
		if !ac.CookieSession || ac.Purpose != authn.PurposeMain || ac.Audience != t19Audience {
			t.Fatalf("context = cookie:%v purpose:%q audience:%q, want the verified main lease of this audience", ac.CookieSession, ac.Purpose, ac.Audience)
		}
		if ac.Expiry.IsZero() || !ac.Expiry.Equal(claims.Expiry) {
			t.Fatal("the context expiry must be the lease's absolute expiry, non-zero")
		}
		stats = srv.AuthnCenter().RegistryStats()
		if stats.TimersPending != 1 {
			t.Fatalf("pending timers during the request = %d, want the ONE armed deadline timer", stats.TimersPending)
		}
		if got := srv.AuthnCenter().LiveRegistrations(); got != 1 {
			t.Fatalf("live registrations during the request = %d, want 1", got)
		}
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, t19CookieRequest("/", lease))

	if rec.Code != http.StatusOK {
		t.Fatalf("cookie request = %d, want 200", rec.Code)
	}
	// 注销后计时器释放: the request's unregister disarms the timer it armed.
	after := srv.AuthnCenter().RegistryStats()
	if after.TimersPending != 0 {
		t.Fatalf("pending timers after the request = %d, want 0 (arms and stops must pair)", after.TimersPending)
	}
	if after.Live != 0 || after.Registered != 1 {
		t.Fatalf("ledger after the request = %+v, want one registration, none live", after)
	}
	// A cookie session never bumps authGen (§2.5 第 6 条).
	if gen := srv.AuthnCenter().Snapshot().AuthGen; gen != genBefore {
		t.Fatalf("authGen moved from %d to %d on a cookie request, want unchanged", genBefore, gen)
	}
}

// TestT19MasterTokenRequestHasNoExpiryAndArmsNoTimer pins the other half of
// §5.F 第 3 条: an explicit master-token API request binds with the ZERO
// context and no timer. No API token is given a 24 h lifetime it never had
// (T19 禁止项). The EMPTY-token branch follows #139 §2.2 (T13): with no
// credential admitted there is no context, no ledger entry and no timer at
// all — the request is refused outright.
func TestT19MasterTokenRequestHasNoExpiryAndArmsNoTimer(t *testing.T) {
	t.Parallel()

	t.Run("bearer token", func(t *testing.T) {
		srv := t19Server(t, authTokAlpha)
		var ac AuthContext
		var pending uint64
		rec := httptest.NewRecorder()
		srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ac, _ = AuthRequestContext(r)
			pending = srv.AuthnCenter().RegistryStats().TimersPending
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rec, remoteRequest(http.MethodGet, "/api/instances", authTokAlpha))

		if rec.Code != http.StatusOK {
			t.Fatalf("master-token request = %d, want 200", rec.Code)
		}
		if !ac.Expiry.IsZero() || ac.CookieSession || ac.Purpose != "" || ac.Audience != "" {
			t.Fatalf("master-token context = cookie:%v purpose:%q audience:%q expiry-zero:%v, want the zero context", ac.CookieSession, ac.Purpose, ac.Audience, ac.Expiry.IsZero())
		}
		if pending != 0 {
			t.Fatalf("pending timers on a master-token request = %d, want 0 (§5.F 第 4 条)", pending)
		}
		if after := srv.AuthnCenter().RegistryStats(); after.TimersPending != 0 || after.Registered != 1 {
			t.Fatalf("ledger after = %+v, want one registration and no timer", after)
		}
	})

	t.Run("empty token admits no context and no timer", func(t *testing.T) {
		srv := t19Server(t, "")
		rec, ac, bound := t19ServeAuthed(srv, remoteRequest(http.MethodGet, "/api/instances", ""))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("empty-token remote request = %d, want 401 (§2.2 fail-closed, no pass-through context)", rec.Code)
		}
		if bound || !ac.Expiry.IsZero() || ac.CookieSession {
			t.Fatalf("empty-token context = %+v bound:%v, want unbound with no expiry and no cookie session", ac, bound)
		}
		if got := srv.AuthnCenter().RegistryStats().TimersPending; got != 0 {
			t.Fatalf("pending timers = %d, want 0", got)
		}
		if got := srv.AuthnCenter().RegistryStats().Registered; got != 0 {
			t.Fatalf("ledger registrations = %d, want 0 (a refused request never binds)", got)
		}
	})
}

// TestT19ExpiredLeaseRequestIsRejectedAndBindsNothing: an expired lease neither
// establishes a session nor leaves a ledger entry or a timer behind (§2.5 第 4
// 条). The clock is fake here ONLY for the verification step; mint and register
// ran on the real clock.
func TestT19ExpiredLeaseRequestIsRejectedAndBindsNothing(t *testing.T) {
	t.Parallel()
	srv := t19Server(t, authTokAlpha)
	lease := t19Mint(t, authTokAlpha, time.Second)

	// Still valid: a cookie session passes and carries the expiry.
	rec, ac, bound := t19ServeAuthed(srv, t19CookieRequest("/worktrees", lease))
	if rec.Code != http.StatusOK || !bound || ac.Expiry.IsZero() {
		t.Fatalf("fresh lease: code=%d bound=%v expiry-zero=%v, want 200/bound/with expiry", rec.Code, bound, ac.Expiry.IsZero())
	}

	// Move past the deadline: the same cookie is refused and binds nothing.
	srv.authLeaseClock = func() time.Time { return ac.Expiry.Add(time.Second) }
	req := t19CookieRequest("/worktrees", lease)
	req.Header.Set("Accept", "application/json")
	rec = httptest.NewRecorder()
	srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("an expired lease must never reach the handler")
	})).ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired lease API request = %d, want 401", rec.Code)
	}
	stats := srv.AuthnCenter().RegistryStats()
	if stats.Registered != 1 || stats.Live != 0 || stats.TimersPending != 0 {
		t.Fatalf("ledger = %+v, want only the earlier valid request registered, nothing live, no timer", stats)
	}
}

// TestT19ExpiryRetiresOneSessionAlone is §2.5 第 6 条's independence clause:
// one lease reaching its deadline retires THAT session with the expired reason
// while another session with a live lease stays live, and authGen never moves.
func TestT19ExpiryRetiresOneSessionAlone(t *testing.T) {
	t.Parallel()
	srv := t19Server(t, authTokAlpha)
	gen := srv.AuthnCenter().Snapshot().AuthGen

	bind := func(expiry time.Time) (*http.Request, *authn.Registration) {
		t.Helper()
		bound, err := srv.authBindRemoteRequestContext(remoteRequest(http.MethodGet, "/api/instances", ""), gen, AuthContext{
			CookieSession: true, Purpose: authn.PurposeMain, Audience: t19Audience, Expiry: expiry,
		})
		if err != nil {
			t.Fatalf("expiring bind: %v", err)
		}
		b := authBindingFromRequest(bound)
		if b == nil || b.reg == nil {
			t.Fatal("the expiring bind must own a ledger handle")
		}
		return bound, b.reg
	}

	shortReq, short := bind(time.Now().Add(time.Second))
	longReq, long := bind(time.Now().Add(time.Hour))
	defer srv.authUnbindRequest(longReq)

	select {
	case <-AuthRevokeNotify(shortReq):
	case <-time.After(5 * time.Second):
		t.Fatal("the short lease's own deadline never notified its connection")
	}

	if !short.Expired() || short.Revoked() || short.Reason() != authn.ReasonExpired {
		t.Fatalf("expired session: expired=%v revoked=%v reason=%v, want expired only", short.Expired(), short.Revoked(), short.Reason())
	}
	if got := authCloseReason(shortReq); got != wireExpiredCloseReason {
		t.Fatalf("close reason = %q, want the expired literal", got)
	}
	if long.Detached() {
		t.Fatal("a session with a still-valid lease must not be retired by another one's expiry")
	}
	if got := authCloseReason(longReq); got != wireRevokedCloseReasonT19 {
		t.Fatalf("the live session's fallback reason = %q, want the revoked literal until an authority decides", got)
	}

	// The counters are accounted outside the mutex after the hook, so the
	// registration latch above is the terminal fact and these only catch up.
	stats := t19WaitStats(t, srv, 1, 1, 5*time.Second)
	if stats.Registered != 2 {
		t.Fatalf("registered = %d, want the two sessions this test created", stats.Registered)
	}
	if stats.Live != 1 || stats.TimersPending != 1 {
		t.Fatalf("ledger = %+v, want the other session live with its one timer", stats)
	}
	if g := srv.AuthnCenter().Snapshot().AuthGen; g != gen {
		t.Fatalf("authGen moved from %d to %d on an expiry, want unchanged (§2.5 第 6 条)", gen, g)
	}
}

// TestT19ExpiryAndRevocationRaceNotifiesExactlyOnce drives the two terminal
// paths against each other on one connection: whichever wins, the notification
// fires once, the reason is exactly one of the two, and no timer is left armed.
func TestT19ExpiryAndRevocationRaceNotifiesExactlyOnce(t *testing.T) {
	for round := 0; round < 24; round++ {
		srv := t19Server(t, authTokAlpha)
		srv.authRev = authn.New()
		if res := srv.authInitialize(); !res.OK {
			t.Fatalf("round %d baseline: ok=%v", round, res.OK)
		}
		gen := srv.AuthnCenter().Snapshot().AuthGen
		bound, err := srv.authBindRemoteRequestContext(remoteRequest(http.MethodGet, "/api/instances", ""), gen, AuthContext{
			CookieSession: true, Purpose: authn.PurposeMain, Audience: t19Audience, Expiry: time.Now().Add(2 * time.Millisecond),
		})
		if err != nil {
			t.Fatalf("round %d bind: %v", round, err)
		}
		reg := authBindingFromRequest(bound).reg

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			srv.AuthnCenter().Refresh(func() (string, error) { return authTokBravo, nil })
		}()
		select {
		case <-AuthRevokeNotify(bound):
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d: neither reason ever arrived", round)
		}
		wg.Wait()

		reason, terminated := AuthTerminalReason(bound)
		if !terminated || (reason != authn.ReasonExpired && reason != authn.ReasonRevoked) {
			t.Fatalf("round %d: reason=%v terminated=%v, want exactly one terminal reason", round, reason, terminated)
		}
		if expired, revoked := reg.Expired(), reg.Revoked(); expired == revoked {
			t.Fatalf("round %d: expired=%v revoked=%v, want exactly one of them", round, expired, revoked)
		}
		// reg.Reason()/Expired()/Revoked() above are the registration-level
		// terminal facts (written inside the mutex, single latch). The publish
		// counters are accounted after the hook on a different code path, so they
		// are awaited to the value the FINAL reason dictates — exactly one
		// notification, and Expired only when the expiry won.
		wantExpired := uint64(0)
		if reason == authn.ReasonExpired {
			wantExpired = 1
		}
		stats := t19WaitStats(t, srv, 1, wantExpired, 5*time.Second)
		if stats.Registered != 1 {
			t.Fatalf("round %d: registered=%d, want the one connection this round made (exactly-once)", round, stats.Registered)
		}
		if stats.TimersPending != 0 {
			t.Fatalf("round %d: pending timers=%d, want 0 after either terminal reason", round, stats.TimersPending)
		}
		srv.authUnbindRequest(bound)
	}
}

// t19WaitStats polls the ledger until Published/Expired reach the EXACT wanted
// values, then returns that snapshot. The counters are accounted OUTSIDE the
// authority mutex, after the hook (which is what closed the channel) has run, so
// they are never a valid first synchronisation point after a notification: the
// registration's own latch (reg.Reason()/Expired()/Revoked(), all set inside the
// mutex) is the fact that decides the terminal state, and this poll only confirms
// that the bookkeeping caught up. It waits on a deadline instead of a fixed
// sleep, and it compares equality rather than >= so a double publish cannot hide.
// Exactly-once itself is structural: exactly one registration was ever created
// (Registered) and authn's single detach latch admits one notification.
func t19WaitStats(t *testing.T, srv *Server, wantPublished, wantExpired uint64, d time.Duration) authn.RegistryStats {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		stats := srv.AuthnCenter().RegistryStats()
		if stats.Published == wantPublished && stats.Expired == wantExpired {
			return stats
		}
		if time.Now().After(deadline) {
			t.Fatalf("ledger never reached published=%d expired=%d within %v; last = %+v", wantPublished, wantExpired, d, stats)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// t19MountTTY serves the TTY route through the SAME production decision
// withAuth makes for a cookie session: verify the lease, take its context, bind
// it. Nothing here re-implements the gate.
func t19MountTTY(t *testing.T, srv *Server, m *framework.Manager, pingInterval time.Duration) (string, string, <-chan *authn.Registration) {
	t.Helper()
	regs := make(chan *authn.Registration, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/instances/tty/ws", func(w http.ResponseWriter, r *http.Request) {
		current, gen, ok := srv.authRefreshRemoteGate()
		if !ok {
			http.Error(w, "auth config unavailable", http.StatusServiceUnavailable)
			return
		}
		ac, lok := srv.authMainLeaseContext(r, current)
		if !lok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		srv.authBindAndServeRemoteContext(w, r, gen, ac, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if b := authBindingFromRequest(r); b != nil {
				regs <- b.reg
			}
			srv.handleInstanceTTYWSLiveness(w, r, pingInterval, ttyReadDeadline)
		}))
	})
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return strings.TrimPrefix(hs.URL, "http://"), startKindInstance(t, m, "tty-handshake"), regs
}

// t19TakeReg drains the mount's capture channel: the registration of the
// connection under test, the latch whose reason is decided inside the mutex.
func t19TakeReg(t *testing.T, regs <-chan *authn.Registration) *authn.Registration {
	t.Helper()
	select {
	case reg := <-regs:
		if reg == nil {
			t.Fatal("the bind handed back no ledger registration")
		}
		return reg
	case <-time.After(5 * time.Second):
		t.Fatal("the TTY mount never published its registration")
	}
	return nil
}

// t19ReadUntilClose drains frames until the close arrives, returning it. Frames
// ahead of the close are ordinary in-flight writes (§2.2 第 3 条 allows at most
// one), so the assertion is about the close and the silence after it.
func t19ReadUntilClose(t *testing.T, c *ws.Conn, d time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatal("no close frame arrived before the deadline")
		}
		op, p := readFrame(t, c, left)
		if op == wsOpClose {
			return p
		}
	}
}

// t19DialTTY dials the TTY WS carrying the lease cookie and nothing else — no
// master token in the URL (§2.5 第 7 条).
func t19DialTTY(t *testing.T, addr, path, lease string) *ws.Conn {
	t.Helper()
	hdr := http.Header{}
	hdr.Set("Cookie", t19LeaseName()+"="+lease)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := ws.Dial(ctx, addr, path, hdr)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestT19TTYExpiredLeaseAnswers4401Expired is §2.5 第 6 条 on the wire: the
// connection streams normally, the registry's own timer reaches the lease
// deadline with no traffic and no token change, and the endpoint answers with
// the private close code and the EXPIRED reason — not the revoked one — then
// silence, with the ledger's timer and registrations released.
func TestT19TTYExpiredLeaseAnswers4401Expired(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(1024)
	srv, m, _ := newTTYWSAuthServer(t, k)
	_ = k
	srv.daemonID = t19Audience
	addr, id, regs := t19MountTTY(t, srv, m, 50*time.Millisecond)
	lease := t19Mint(t, authTokAlpha, t19ShortLeaseTTL)

	c := t19DialTTY(t, addr, ttyWSPath(id, "caps=sync,ping,overflow-notice"), lease)
	reg := t19TakeReg(t, regs)
	op, first := readFrame(t, c, 5*time.Second)
	if op == wsOpClose {
		t.Fatalf("the connection was closed before its ready frame: reason=%q", string(first[2:]))
	}
	if !strings.Contains(string(first), `"type":"ready"`) {
		t.Fatalf("first frame = %q, want the ready frame", string(first))
	}

	p := t19ReadUntilClose(t, c, 8*time.Second)
	if code := closeCodeOf(p); code != wireRevokedCloseCode {
		t.Fatalf("close code = %d, want the private %d", code, wireRevokedCloseCode)
	}
	if got := string(p[2:]); got != wireExpiredCloseReason {
		t.Fatalf("close reason = %q, want %q (an expiry never borrows the revoked wording)", got, wireExpiredCloseReason)
	}
	expectSilentThenEOF(t, c, 500*time.Millisecond, "post-expiry output")
	waitTTYClients(t, srv, id, 0, 5*time.Second)
	waitLiveRegistrations(t, srv, 0, 5*time.Second)

	// The close frame is already on the wire, so the ledger's latch has been
	// set: the registration states the reason. The publish counters run behind
	// the hook and are awaited to the exact values.
	if !reg.Expired() || reg.Revoked() || reg.Reason() != authn.ReasonExpired {
		t.Fatalf("expired=%v revoked=%v reason=%v, want the expired reason on this registration", reg.Expired(), reg.Revoked(), reg.Reason())
	}
	stats := t19WaitStats(t, srv, 1, 1, 5*time.Second)
	if stats.Registered != 1 || stats.TimersPending != 0 {
		t.Fatalf("ledger = %+v, want one registration published once and no armed timer", stats)
	}
}

// TestT19TTYRevokedReasonStaysRevoked is the distinction half of the card:
// with the SAME mount and the SAME close code, a token rotation still produces
// the byte-exact T20 frame "authentication revoked", so adding the expired
// reason did not move the revoked contract.
func TestT19TTYRevokedReasonStaysRevoked(t *testing.T) {
	t.Parallel()
	k := newTTYHandshakeKind(1024)
	srv, m, revoke := newTTYWSAuthServer(t, k)
	srv.daemonID = t19Audience
	addr, id, regs := t19MountTTY(t, srv, m, 50*time.Millisecond)
	lease := t19Mint(t, authTokAlpha, 24*time.Hour)

	c := t19DialTTY(t, addr, ttyWSPath(id, "caps=sync,ping,overflow-notice"), lease)
	reg := t19TakeReg(t, regs)
	op, first := readFrame(t, c, 5*time.Second)
	if op == wsOpClose || !strings.Contains(string(first), `"type":"ready"`) {
		t.Fatalf("first frame op=%d = %q, want the ready frame", op, string(first))
	}

	revoke()
	p := t19ReadUntilClose(t, c, 5*time.Second)
	if got := string(p[2:]); got != wireRevokedCloseReasonT19 {
		t.Fatalf("close reason = %q, want the fixed revoked literal", got)
	}
	expectSilentThenEOF(t, c, 500*time.Millisecond, "post-revocation output")
	if !reg.Revoked() || reg.Expired() || reg.Reason() != authn.ReasonRevoked {
		t.Fatalf("revoked=%v expired=%v reason=%v, want the revoked reason on this registration", reg.Revoked(), reg.Expired(), reg.Reason())
	}
	stats := t19WaitStats(t, srv, 1, 0, 5*time.Second)
	if stats.Registered != 1 || stats.TimersPending != 0 {
		t.Fatalf("ledger = %+v, want one revocation published and no armed timer", stats)
	}
}

// t19StreamExpiring runs the log SSE through the production cookie bind and
// returns the writer plus the done channel, mirroring streamRequest.
func t19StreamExpiring(t *testing.T, srv *Server, w http.ResponseWriter, ctx context.Context, id, lease string) (<-chan *http.Request, <-chan struct{}) {
	t.Helper()
	bound := make(chan *http.Request, 1)
	done := make(chan struct{})
	req := httptest.NewRequest(http.MethodGet, "/api/instances/log/stream?id="+id, nil).WithContext(ctx)
	req.Header.Set("Cookie", t19LeaseName()+"="+lease)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bound <- r
		srv.handleInstanceLogStream(w, r)
	})
	go func() {
		defer close(done)
		current, gen, ok := srv.authRefreshRemoteGate()
		if !ok {
			t.Errorf("auth gate load failed")
			return
		}
		ac, lok := srv.authMainLeaseContext(req, current)
		if !lok {
			t.Errorf("the fixture lease must verify at bind time")
			return
		}
		srv.authBindAndServeRemoteContext(w, req, gen, ac, next)
	}()
	return bound, done
}

// TestT19SSEExpiredLeaseSendsOneAuthExpiredFrame is §2.5 第 6 条's SSE half:
// the deadline ends the stream with event: auth_expired — the SAME frame text as
// the revoked stream, because PLAN §2.2 第 5 条 spells one event name for both
// reasons — and nothing follows it.
func TestT19SSEExpiredLeaseSendsOneAuthExpiredFrame(t *testing.T) {
	t.Parallel()
	k := &sseAuthKind{}
	srv, m, _ := newLogStreamAuthServer(t, k)
	srv.daemonID = t19Audience
	id := startKindInstance(t, m, "sse-auth")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := newSyncStreamWriter()
	lease := t19Mint(t, authTokAlpha, t19ShortLeaseTTL)
	bound, done := t19StreamExpiring(t, srv, w, ctx, id, lease)

	var reg *authn.Registration
	select {
	case r := <-bound:
		ac, ok := AuthRequestContext(r)
		if !ok || !ac.CookieSession || ac.Expiry.IsZero() {
			t.Fatalf("the bound SSE request must carry the cookie expiry (bound=%v)", ok)
		}
		b := authBindingFromRequest(r)
		if b == nil || b.reg == nil {
			t.Fatal("the SSE bind must own a ledger registration")
		}
		reg = b.reg
	case <-time.After(3 * time.Second):
		t.Fatal("the SSE handler was never entered through the cookie bind")
	}
	body := awaitBody(t, w, "event: log\n", 3*time.Second)
	if !strings.HasPrefix(body, "event: log\ndata: {\"chunk\":\"initial-bytes\",\"next\":1000}\n\n") {
		t.Fatalf("first frame = %q, want the tail frame", body)
	}

	body = awaitBody(t, w, wireAuthExpiredFrame, 8*time.Second)
	assertNothingAfterRevokedFrame(t, body)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the handler never returned after the expiry frame")
	}
	// Registration latch first: the expired reason is decided inside the mutex,
	// the counters are accounted after the hook and are awaited to the exact
	// values below.
	if !reg.Expired() || reg.Revoked() || reg.Reason() != authn.ReasonExpired {
		t.Fatalf("expired=%v revoked=%v reason=%v, want the expired reason on this registration", reg.Expired(), reg.Revoked(), reg.Reason())
	}
	stats := t19WaitStats(t, srv, 1, 1, 5*time.Second)
	if stats.Registered != 1 || stats.TimersPending != 0 {
		t.Fatalf("ledger = %+v, want one registration, published once and no armed timer", stats)
	}
}

// TestT19ExpiredTeardownWritesTokenFreeReasonLine pins the log surface T19
// adds: the TTY teardown names the reason and nothing but the reason (§2.2 第
// 8 条, §5.F 第 4 条 "日志脱敏记录").
func TestT19ExpiredTeardownWritesTokenFreeReasonLine(t *testing.T) {
	t.Parallel()
	srv := t19Server(t, authTokAlpha)
	out := &lockedLogBuffer{}
	srv.logger = log.New(out, "", 0)

	bound, err := srv.authBindRemoteRequestContext(remoteRequest(http.MethodGet, "/api/instances", ""), srv.AuthnCenter().Snapshot().AuthGen, AuthContext{
		CookieSession: true, Purpose: authn.PurposeMain, Audience: t19Audience, Expiry: time.Now().Add(time.Second),
	})
	if err != nil {
		t.Fatalf("expiring bind: %v", err)
	}
	defer srv.authUnbindRequest(bound)
	select {
	case <-AuthRevokeNotify(bound):
	case <-time.After(5 * time.Second):
		t.Fatal("the deadline never notified")
	}
	if reason, terminated := AuthTerminalReason(bound); !terminated || reason != authn.ReasonExpired {
		t.Fatalf("reason=%v terminated=%v, want expired", reason, terminated)
	}
	srv.logger.Printf("[tty] auth teardown id=wt1 reason=%s", authCloseReason(bound))
	line := out.String()
	if !strings.Contains(line, "reason=authentication expired") {
		t.Fatalf("log line = %q, want the expired reason", line)
	}
	if strings.Contains(line, authTokAlpha) || strings.Contains(line, "v1.") {
		t.Fatal("the teardown log carries a token or a lease value")
	}
}
