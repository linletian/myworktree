package app

// dsh_remote_bind_test.go — T42 (PLAN §5.C.3 第 1/3 条, §2.2 第 7 条): the
// app-side INSTALL POINT of the dsh generation bind.
//
// The dsh proxy consumes the seam (internal/instance/dsh_web/proxy.go calls
// ProxyConfig.RemoteBind inside its own token gate and owns the forwarder and
// the T31 writer); what is pinned HERE is the production wiring only — that
// New() installs the bridge beside ClientToken from the SAME centre handle,
// that one bind after a gate pass puts exactly one entry in that centre's
// ledger at the CURRENT generation, that a token rotation closes the channel
// and empties the entry again (the signal that ends the proxied stream), that
// the unregister is symmetric and idempotent, and that a loopback listener
// — whose proxy gate is switched off — never consults the bridge and so never
// enters the ledger.
//
// The both-ends termination of the real stream (SSE / hijacked upgrade) is
// pinned in dsh_web: TestProxyRevocationEndsPlainSSEBothEnds,
// TestProxyUpgradeRevocationEndsBothEndsWithoutResidue, and the loopback call
// site by TestProxyLoopbackIsNeverRegistered. This file therefore asserts the
// channel + cancel signal the proxy's forwarder waits on, and never a
// stand-in stream of its own.
//
// Every token here is synthetic and the per-process token store is pinned to
// the package TestMain temp root (AGENTS.md §8); no token value is ever
// reported (§2.2 第 8 条).

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// waitRemoteLedger polls until cond holds, mirroring the short waits the
// package's other gate tests use.
func waitRemoteLedger(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestDshRemoteBindRegistersRemoteGatePassAndRotationEndsStream proves the
// whole app-side half of T42 through a real Server and the real auth centre:
// New() installs the bridge; one bind — the call the proxy makes right after
// its gate passes a remote request (proxy.go:355) — adds exactly one live
// ledger entry; the rotation that an external `mw config set-auth` performs
// closes the notification channel and drops that entry again, which is the
// signal the proxy's forwarder turns into a cancelled stream; and the deferred
// unregister the proxy runs on return is symmetric (no second entry, no
// residue).
func TestDshRemoteBindRegistersRemoteGatePassAndRotationEndsStream(t *testing.T) {

	srv, err := New(Config{ListenAddr: "192.168.1.5:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	t.Cleanup(srv.Shutdown)

	if !srv.dshDrv.Proxy.RequireToken {
		t.Fatal("fixture must produce a remote (require-token) dsh proxy")
	}
	// R2-F1 ripple: the seam now carries the GENERATION. A bind is made at the
	// gate's own generation, exactly as the proxy does it — no second read here.
	bind := func() (<-chan struct{}, func()) {
		_, gen, ok := srv.dshDrv.Proxy.ClientToken()
		if !ok {
			t.Fatal("the gate bridge must answer a usable snapshot for a bind")
		}
		return srv.dshDrv.Proxy.RemoteBind(gen, time.Time{})
	}
	if bind == nil {
		t.Fatal("New() must install the dsh remote-bind bridge from the auth centre (T42)")
	}
	if srv.dshDrv.Proxy.ClientToken == nil {
		t.Fatal("the token bridge must stay installed beside the bind bridge (T40)")
	}

	rev := srv.AuthnCenter()
	base := rev.LiveRegistrations()

	// Exactly the proxy's post-gate bind (proxy.go:355-361): no argument, and
	// both answers must be usable without a nil check beyond the documented
	// contract.
	notified, unregister := bind()
	if notified == nil {
		t.Fatal("a bound bind must hand back a non-nil revoke channel")
	}
	if unregister == nil {
		t.Fatal("a bound bind must hand back a non-nil symmetric unregister")
	}
	if got := rev.LiveRegistrations(); got != base+1 {
		t.Fatalf("a remote request that passed the gate must enter the ledger: live=%d want=%d", got, base+1)
	}
	select {
	case <-notified:
		t.Fatal("a live generation must not report revoked before any rotation")
	default:
	}

	// The proxy's own forwarder shape (proxy.go:542-550) and T31 writer: the
	// channel is the only thing they wait on, so closing it is what ends the
	// stream.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	armed := make(chan struct{})
	go func() {
		select {
		case <-notified:
			cancel()
		case <-ctx.Done():
		}
		close(armed)
	}()
	rw := authn.NewRevocableResponseWriter(httptest.NewRecorder(), ctx, notified)
	if _, err := rw.Write([]byte("frame")); err != nil {
		t.Fatalf("a live connection must still write: %v", err)
	}

	// Rotation by another process, observed through the same centre the gate
	// reads: the entry bound above is revoked, its hook closes the channel, and
	// the ledger drops it (detach removes the entry, registry.go detachLocked).
	writeAuthToken(t, path, authTokBravo)
	srv.AuthnCenter().Refresh(srv.tokenLoader())

	select {
	case <-notified:
	case <-time.After(2 * time.Second):
		t.Fatal("a rotation must close the dsh bind's revoke channel (fail closed)")
	}
	waitRemoteLedger(t, 2*time.Second, "the ledger to drop the revoked entry", func() bool {
		return rev.LiveRegistrations() == base
	})
	<-armed
	if err := ctx.Err(); err != context.Canceled {
		t.Fatalf("the forwarder must cancel the stream context on revoke: %v", err)
	}

	// The proxy's deferred unregister now runs on a detached handle: nil-safe,
	// idempotent, and it never re-enters the ledger (proxy.go:357).
	unregister()
	unregister()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("unregister must leave no residue: live=%d want=%d", got, base)
	}

	// And the same remote path works again after the rotation — a client that
	// re-authenticated with the rotated token must get a live registration, not
	// an already-closed channel.
	fresh, freshUnregister := bind()
	select {
	case <-fresh:
		t.Fatal("a bind at the CURRENT generation must not be revoked at bind time")
	default:
	}
	if got := rev.LiveRegistrations(); got != base+1 {
		t.Fatalf("a post-rotation remote request must enter the ledger: live=%d want=%d", got, base+1)
	}
	freshUnregister()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("the second bind must unregister cleanly: live=%d want=%d", got, base)
	}
}

// TestDshRemoteBindRefusesTheGateStaleGeneration kills mutation MA on the
// app side: the bridge must Register the generation IT IS GIVEN and never
// re-read the centre. Over the production wiring: read the gate's generation,
// rotate the token (a real bump that revokes that generation), then bind at
// the STALE generation — authn must refuse, the channel must come back already
// closed (R2-F2's fail-closed datum) and the ledger must not grow.
//
// A bridge that re-reads Snapshot inside the bind (Register(rev.Snapshot().
// AuthGen, …)) binds the superseded credential at the NEW generation, stays
// live, and grows the ledger: both assertions below fail. Closing that window
// is the whole point of R2-F1 — the gate's read and the bind's generation are
// one read.
func TestDshRemoteBindRefusesTheGateStaleGeneration(t *testing.T) {
	srv, err := New(Config{ListenAddr: "192.168.1.9:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	path := processAuthPathOfTest(t, srv.DaemonInstanceID())
	t.Cleanup(srv.Shutdown)

	rev := srv.AuthnCenter()
	_, gen, ok := srv.dshDrv.Proxy.ClientToken()
	if !ok {
		t.Fatal("the gate bridge must answer a usable snapshot")
	}
	base := rev.LiveRegistrations()

	// Rotate: generation bumps, so `gen` above is now revoked.
	writeAuthToken(t, path, authTokBravo)
	srv.AuthnCenter().Refresh(srv.tokenLoader())

	revoke, unregister := srv.dshDrv.Proxy.RemoteBind(gen, time.Time{})
	if revoke == nil {
		t.Fatal("a bind must hand back a channel, never nil, so a refusal is visible")
	}
	select {
	case <-revoke:
	default:
		t.Fatal("bind at a REVOKED generation came back live: the bridge re-read the centre instead of binding the gate's generation (MA)")
	}
	unregister()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("a refused bind must not enter the ledger: live %d → %d", base, got)
	}

	// And the current generation still binds cleanly.
	_, cur, ok := srv.dshDrv.Proxy.ClientToken()
	if !ok {
		t.Fatal("post-rotation snapshot unavailable")
	}
	fresh, freshUnregister := srv.dshDrv.Proxy.RemoteBind(cur, time.Time{})
	select {
	case <-fresh:
		t.Fatal("a bind at the current generation must not be revoked at bind time")
	default:
	}
	freshUnregister()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("clean bind/unregister left the ledger at %d, want %d", got, base)
	}
}

// TestDshRemoteBindShapeNilAuthorityAndUnboundFailClosed pins the two edge
// shapes of the bridge: no authority means no bridge at all (the proxy then
// takes its untouched pre-T42 path — no ledger entry, no forwarder, no
// wrapper), and the bridge installed by New() never hands back a nil channel,
// so the proxy's `revoked != nil` test cannot silently un-arm the wrapper.
func TestDshRemoteBindShapeNilAuthorityAndUnboundFailClosed(t *testing.T) {
	if got := dshRemoteBind(nil); got != nil {
		t.Error("dshRemoteBind(nil) must hand back a nil bridge, not a fallback")
	}

	srv, err := New(Config{ListenAddr: "192.168.1.5:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	rev := srv.AuthnCenter()
	base := rev.LiveRegistrations()
	_, gen, ok := srv.dshDrv.Proxy.ClientToken()
	if !ok {
		t.Fatal("the gate bridge must answer a usable snapshot for a bind")
	}
	notified, unregister := srv.dshDrv.Proxy.RemoteBind(gen, time.Time{})
	if notified == nil || unregister == nil {
		t.Fatalf("the installed bridge must hand back both channels (channel nil=%v unregister nil=%v)", notified == nil, unregister == nil)
	}
	unregister()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("a bound/unregistered pair must return the ledger to its baseline: live=%d want=%d", got, base)
	}
}

// TestDshRemoteBindLoopbackListenerEntersNoLedger pins the loopback half of
// the T42 card on the app side: with a loopback listener the proxy gate is
// switched off (RequireToken=false), so the installed bridge is never
// consulted, and nothing else in the wiring registers a connection on its own.
// The call-site half — a loopback request that reaches a RequireToken=true
// proxy is still not registered — is pinned by
// dsh_web's TestProxyLoopbackIsNeverRegistered.
func TestDshRemoteBindLoopbackListenerEntersNoLedger(t *testing.T) {
	srv, err := New(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	if srv.dshDrv.Proxy.RequireToken {
		t.Fatal("a loopback dsh proxy must not require a token, hence never consult the bind")
	}
	if srv.dshDrv.Proxy.RemoteBind == nil {
		t.Fatal("the bridge is installed unconditionally; the loopback decision belongs to the gate, not to this side")
	}
	if got := srv.AuthnCenter().LiveRegistrations(); got != 0 {
		t.Fatalf("a loopback listener that never authenticates remotely must enter nothing in the ledger: live=%d", got)
	}
}

// TestDshRemoteBindLeaseExpiryArmsTimerMasterTokenDoesNot is the T45 收口
// proof of the bind's TWO branches (PLAN §5.F 第 3/4/5 条, T19 shape) against
// the REAL authn.Revocation and the bridge New() installs — the datum that
// deleting the RegisterExpiring branch would silently un-arm (mutation M4):
//
//   - a NON-zero expiry (the lease session the gate verified) enters through
//     RegisterExpiring: the ledger arms its own timer, and at that absolute
//     deadline the notification channel closes and the ledger entry is gone
//     again, with no traffic, no rotation and no unregister involved;
//   - the ZERO-expiry control (a master-token request) enters through plain
//     Register: it stays live past the first deadline — no timer is armed, so
//     authGen remains its only retirement — and only the unregister detaches
//     it.
//
// Real clock, short deadline: the registry owns the timer, so the assertion is
// on the observed close and the live count, never on a fake time.
func TestDshRemoteBindLeaseExpiryArmsTimerMasterTokenDoesNot(t *testing.T) {
	srv, err := New(Config{ListenAddr: "192.168.1.5:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	t.Cleanup(srv.Shutdown)

	rev := srv.AuthnCenter()
	_, gen, ok := srv.dshDrv.Proxy.ClientToken()
	if !ok {
		t.Fatal("the gate bridge must answer a usable snapshot for a bind")
	}
	base := rev.LiveRegistrations()

	// (1) The lease branch: an expiry 120 ms out.
	deadline := time.Now().Add(120 * time.Millisecond)
	revoke, unregister := srv.dshDrv.Proxy.RemoteBind(gen, deadline)
	if revoke == nil || unregister == nil {
		t.Fatalf("the lease bind must hand back both channels (revoke nil=%v unregister nil=%v)", revoke == nil, unregister == nil)
	}
	select {
	case <-revoke:
		t.Fatal("a lease bind was revoked at bind time")
	default:
	}
	if got := rev.LiveRegistrations(); got != base+1 {
		t.Fatalf("the lease bind did not enter the ledger: live=%d want=%d", got, base+1)
	}
	// The server-side timer is the only thing that can end this session.
	waitRemoteLedger(t, 3*time.Second, "the lease deadline to close the bind channel", func() bool {
		select {
		case <-revoke:
			return true
		default:
			return false
		}
	})
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("the lease expiry did not detach its ledger entry: live=%d want=%d (M4: RegisterExpiring branch missing)", got, base)
	}
	unregister() // idempotent on an already-expired registration
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("unregister after an expiry moved the ledger: live=%d want=%d", got, base)
	}

	// (2) The master-token control: zero expiry, plain Register, no timer.
	revoke2, unregister2 := srv.dshDrv.Proxy.RemoteBind(gen, time.Time{})
	if revoke2 == nil || unregister2 == nil {
		t.Fatal("the master-token bind must hand back both channels")
	}
	time.Sleep(400 * time.Millisecond) // well past the deadline of row (1)
	select {
	case <-revoke2:
		t.Fatal("a zero-expiry (master-token) bind ended on a timer — plain Register must arm no timer (§2.5 第 4 条)")
	default:
	}
	if got := rev.LiveRegistrations(); got != base+1 {
		t.Fatalf("the master-token bind must stay live until detached: live=%d want=%d", got, base+1)
	}
	unregister2()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("the control bind/unregister pair left the ledger at %d, want %d", got, base)
	}
}
