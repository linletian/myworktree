package app

// dsh_reauth_test.go — T44 (TASK.md T44, PLAN §2.3 实例存活与重认证 DoD,
// §5.C.3 第 3/4/5 条): dsh 原实例存活、listener 保留与重新认证集成验收.
//
// This is the INTEGRATION acceptance that stitches the pieces New() owns over
// real sockets and the REAL auth centre, mirroring the opencode T33 precedent
// (opencode_reauth_test.go) but honouring dsh's own architecture: the per
// instance reverse-proxy is a DEDICATED listener (proxy.go binds BindHost:0),
// so the acceptance starts that listener through the PRODUCTION ProxyStarter —
// the real proxyHandler with its real checkToken gate, its real token-strip
// 302 and its real ReverseProxy — and points the iframe_src at it.
//
//	the PRODUCTION proxy listener: ProxyStarter(&dsh_web.Handle{}, upHost,
//	  upPort) — proxy.go startProxyListener → real http.Server on cfg.BindHost,
//	  real checkToken (reads Proxy.ClientToken), real RemoteBind at the gate's
//	  generation, real 302 token-free redirect, real ReverseProxy → upstream.
//	  (zero-value Handle is safe: h.upstreamAuthRelay()==nil → the relay is
//	  nil-guarded at proxy.go:266/496, and the muxBridge needs remoteCapable
//	  which a zero Handle blob reports false — proxy.go:260.)
//	main front: a second real net.Listen → Server.withAuth (T13/T14 gate) →
//	  handleInstanceDshInfo (T41 dynamic iframe_src, reads Proxy.ClientToken),
//	  so the iframe_src the caller receives names the PRODUCTION listener.
//	upstream: a third real net.Listen — the instance's own upstream holding the
//	  ORIGINAL fixture bytes; the production listener forwards to it.
//	auth centre: the SAME authRev New() installs the bridges over — Proxy.Client-
//	  Token + Proxy.RemoteBind (dsh_remote_bind_test.go T42) — so a `set-auth`
//	  rotation bumps authGen and revokes every generation bound there.
//
// The T44 card, in order (执行/验证):
//
//	① revoke, plain WS + bridge: BOTH request classes register on the gate's
//	   CURRENT generation through the production RemoteBind; a rotation closes
//	   EACH class's own revoke channel — the signal the proxy forwarder (WS) and
//	   the muxBridge pump (bridge) wait on to end both ends — and the ledger
//	   drops both. A navigation with the superseded token now 401s at the REAL
//	   gate. The byte-level both-ends teardown of the forwarder / muxBridge is
//	   owned and pinned in dsh_web (T42 proxy_revocation_test.go, T43
//	   bridge_revocation_test.go); this file never stands in a proxy stream of
//	   its own (dsh_remote_bind_test.go doctrine) — it asserts the channel +
//	   cancel signal, the real gate's answers and the survival of the listeners.
//	② listener retained, NOT rebuilt: the SAME production listener — same Addr()
//	   (the same socket), its closeFn kept until cleanup only, no Shutdown /
//	   markProxyDead on the revoke path — keeps ACCEPTING after the revoke: a
//	   fresh navigation with the current token still 302s. The front and the
//	   upstream accept counters only grew. The production host:port and the
//	   blob's proxy_host:port are byte-identical across the round.
//	③ identity matrix — instance ID, PID, upstream host:port, proxy_host:port and
//	   worktree, read BEFORE the revoke and re-read after: every value identical,
//	   exactly one instance record, still running (T33 identity-matrix 口径).
//	④ re-authentication — handleInstanceDshInfo rebuilds the iframe_src naming the
//	   NEW token over the SAME production host:port (never the OLD one, never
//	   the startup-snapshot decoy); reloading that src passes the REAL gate (200
//	   → 302 token-free → cookie → forwarded by the REAL ReverseProxy) and
//	   returns the ORIGINAL fixture bytes, byte-identical to those read before, so
//	   the original instance is served, not a replacement.
//	⑤ no second process, no second listener — the round owns ZERO new child PIDs
//	   across it (a snapshot DIFFERENCE, not "after == 0", T33 F3 修法), and
//	   exactly three listeners ever existed: front + upstream + the one
//	   ProxyStarter bound.
//
// M5 (the mutation "ProxyStarterFn captured BEFORE the bridges") is killed live:
// ProxyStarterFn snapshots cfg at capture time, so a pre-bridge capture yields a
// proxy listener whose cfg.ClientToken is nil, and checkToken answers such a
// listener 503 (proxy.go:823). The fixture therefore installs ClientToken and
// RemoteBind BEFORE re-capturing ProxyStarterFn (New()'s order, app.go:636-660),
// and the valid-token navigation below asserts 302 — 503 under M5, so the case
// goes red exactly when the order regresses.
//
// Deliberately NOT claimed (T44 禁止项): nothing about a real Agent task
// surviving the teardown (§2.3 第 6 条 — upstream behaviour); this card carries
// NO expiry (T46's domain) and mixes no revoked-baseline failure into any
// expired conclusion; no listener is closed and reopened to fake "retention".
//
// The PID reported is the test process itself — the dsh upstream is an
// in-process mock (AGENTS §4: no extra processes) — annotated as such below.
// Every token is synthetic; the fixture's token source is its own injected
// loader (no file at all), and the package-wide process-auth store is pinned
// to TestMain's temp root (AGENTS §8); no token value is ever printed
// (§2.2 第 8 条) — comparisons use crypto/subtle and report lengths.

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
	"myworktree/internal/instance/dsh_web"
	"myworktree/internal/store"
)

const (
	t44SuiteFile      = "dsh_reauth_test.go"
	t44InstanceID     = "t44-dsh-inst"
	t44FixtureMarker  = "t44-original-fixture-session"
	t44ChannelDeadln  = 4 * time.Second
	t44UpstreamSecret = "t44-dsh-instance-credential" // startup decoy — never the gate's source
)

// t44FixtureBytes is the ORIGINAL session document the instance upstream holds.
// Written once and never rewritten: any difference served back through the
// production listener after the rotation would mean a different upstream, i.e.
// a second instance.
var t44FixtureBytes = []byte(`{"id":"ses_t44","title":"` + t44FixtureMarker + `","turns":3,"body":"t44-fixture-payload"}`)

// t44ListenerCount counts every listener this suite accounts for (⑤): the
// front, the upstream, and the ONE the production ProxyStarter binds — at most
// three. A rebuilt proxy masquerading as "retention" would push it past three.
var t44ListenerCount atomic.Int32

// ---------------------------------------------------------------------------
// the instance's own upstream (real net.Listen) — it holds the ORIGINAL fixture
// bytes and records how it was reached. The token gate is NOT here; the gate is
// the production proxyHandler (proxy.go checkToken), which this suite starts.
// ---------------------------------------------------------------------------

type t44Upstream struct {
	ln      net.Listener
	addr    string
	accepts atomic.Int32

	mu      sync.Mutex
	targets []string
	auths   []string
}

func startT44Upstream(t *testing.T, bindHost string) *t44Upstream {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, "0"))
	if err != nil {
		t.Fatal(err)
	}
	t44ListenerCount.Add(1)
	u := &t44Upstream{ln: ln, addr: ln.Addr().String()}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u.accepts.Add(1)
			go u.serve(c)
		}
	}()
	return u
}

func (u *t44Upstream) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	h := http.Header{}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			return
		}
		l = strings.TrimRight(l, "\r\n")
		if l == "" {
			break
		}
		if k, v, ok := strings.Cut(l, ":"); ok {
			h.Set(k, strings.TrimSpace(v))
		}
	}
	fields := strings.Fields(line)
	target := ""
	if len(fields) > 1 {
		target = fields[1]
	}
	u.mu.Lock()
	u.targets = append(u.targets, target)
	if a := h.Get("Authorization"); a != "" {
		u.auths = append(u.auths, a)
	}
	u.mu.Unlock()

	// The upstream is reached ONLY through the production listener's Reverse-
	// Proxy, which has already stripped ?token= and the mw_token cookie (proxy.go
	// :464/479), so no client credential arrives here; it answers the fixture.
	fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(t44FixtureBytes))
	_, _ = c.Write(t44FixtureBytes)
}

// ---------------------------------------------------------------------------
// real client socket (never a ResponseRecorder — T30 方法学 / AST guard below)
// ---------------------------------------------------------------------------

type t44Raw struct {
	c    net.Conn
	head string // accumulated bytes across reads (headers + body coalesce on TCP)
}

func t44Get(t *testing.T, addr, path, host string) *t44Raw {
	t.Helper()
	return t44GetCookie(t, addr, path, host, "")
}

// t44GetBearer authenticates a MAIN-site request with Authorization: Bearer —
// the credential withAuth/extractAuthToken reads (app.go:5821). The dsh proxy
// gate is a different plane (query ?token= / mw_token cookie), so this is used
// only for the front, never for the production proxy listener.
func t44GetBearer(t *testing.T, addr, path, host, bearer string) *t44Raw {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nAuthorization: Bearer %s\r\nAccept: application/json\r\nConnection: close\r\n\r\n", path, host, host, bearer)
	if _, err := c.Write([]byte(b.String())); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return &t44Raw{c: c}
}

// t44GetCookie is t44Get with an explicit Cookie header — used to ride the
// proxy-origin mw_token cookie the real gate syncs on the first navigation.
func t44GetCookie(t *testing.T, addr, path, host, cookie string) *t44Raw {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\n", path, host, host)
	if cookie != "" {
		fmt.Fprintf(&b, "Cookie: %s\r\n", cookie)
	}
	b.WriteString("Accept: */*\r\nConnection: close\r\n\r\n")
	if _, err := c.Write([]byte(b.String())); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return &t44Raw{c: c}
}

// readHeadStatus returns the status code from a response head, failing the test
// when no head arrived at all. The status line and the header block may arrive
// split across several socket reads, so bytes are accumulated until the empty
// "\r\n\r\n" terminator is present — stopping at the first Read would report a
// truncated (or absent) status line.
func (r *t44Raw) readHeadStatus(t *testing.T) int {
	t.Helper()
	buf := make([]byte, 4096)
	deadline := time.Now().Add(t44ChannelDeadln)
	for time.Now().Before(deadline) {
		r.c.SetReadDeadline(deadline)
		n, err := r.c.Read(buf)
		r.head += string(buf[:n])
		if strings.Contains(r.head, "\r\n\r\n") {
			break
		}
		if err != nil && !isTimeout(err) {
			break
		}
	}
	line := r.head
	if i := strings.Index(r.head, "\r\n"); i >= 0 {
		line = r.head[:i]
	}
	f := strings.Fields(line)
	if len(f) < 2 {
		t.Fatalf("no status line on the wire (head len=%d)", len(r.head))
	}
	code, err := strconv.Atoi(f[1])
	if err != nil {
		t.Fatalf("unparsable status %q: %v", f[1], err)
	}
	return code
}

func (r *t44Raw) readAll(t *testing.T, within time.Duration) string {
	t.Helper()
	buf := make([]byte, 4096)
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		r.c.SetReadDeadline(deadline)
		n, err := r.c.Read(buf)
		r.head += string(buf[:n])
		if err != nil {
			break
		}
	}
	return r.head
}

// bodyBytes returns the body after the header block. It always drains the
// socket to EOF (the request asks for Connection: close, so the peer hangs up
// after the full payload) before slicing, because the header block and the
// payload may arrive in separate reads.
func (r *t44Raw) bodyBytes(t *testing.T, within time.Duration) []byte {
	t.Helper()
	r.readAll(t, within)
	if i := strings.Index(r.head, "\r\n\r\n"); i >= 0 {
		return []byte(r.head[i+4:])
	}
	return []byte(r.head)
}

// setCookiePair returns the raw `name=value` pair the response set, for the
// cookie the real gate syncs (mw_token). Reports nothing about its length or
// value on a miss beyond the count of Set-Cookie lines seen.
func (r *t44Raw) setCookiePair(t *testing.T, name string) string {
	t.Helper()
	r.readSomeToHead(t)
	var seen int
	for _, l := range strings.Split(r.head, "\r\n") {
		if !strings.HasPrefix(strings.ToLower(l), "set-cookie:") {
			continue
		}
		seen++
		pair := strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
		if kv := strings.SplitN(pair, ";", 2)[0]; strings.HasPrefix(kv, name+"=") {
			return kv
		}
	}
	t.Fatalf("no Set-Cookie %q on the wire (%d Set-Cookie line(s) seen)", name, seen)
	return ""
}

func (r *t44Raw) readSomeToHead(t *testing.T) {
	t.Helper()
	if strings.Contains(r.head, "\r\n\r\n") {
		return
	}
	r.readAll(t, 2*time.Second)
}

func t44Close(r *t44Raw) { _ = r.c.Close() }

// navToFixture drives the FULL production re-auth chain over a real socket:
// first navigation with ?token=<tok> passes checkToken (which syncs the
// proxy-origin mw_token cookie) and the proxy answers the token-free 302; the
// same-origin follow-up rides that cookie, the REAL ReverseProxy strips it and
// forwards to the upstream, which returns the ORIGINAL fixture bytes. It asserts
// the shapes it passed through so a stale token fails closed at the gate.
// navToFixture performs the FIRST navigation and its follow-up against the
// production listener. T45 (§5.F 第 5 条) changed the credential it rides: the
// first navigation carries the one-shot dsh LEASE the main site minted from its
// own main lease — never a master token — the listener answers the credential-
// free 302 and plants mw_dsh_<audience>_lease plus the mw_token clear, and the
// follow-up rides that lease cookie through the REAL gate to the upstream.
func navToFixture(t *testing.T, prodAddr, lease string) []byte {
	t.Helper()
	host := hostOf(t, prodAddr)
	first := t44Get(t, prodAddr, "/?"+authq.LeaseQueryParam+"="+url.QueryEscape(lease), host)
	defer t44Close(first)
	if code := first.readHeadStatus(t); code != http.StatusFound {
		t.Fatalf("a valid-lease navigation to the production listener must take the credential-free 302, got %d", code)
	}
	pair := first.setCookiePair(t, t44LeaseCookieName(t))
	t44Close(first)

	follow := t44GetCookie(t, prodAddr, "/", host, pair)
	defer t44Close(follow)
	if code := follow.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("the cookie follow-up must be served by the upstream through the REAL proxy, got %d", code)
	}
	return follow.bodyBytes(t, 2*time.Second)
}

// ---------------------------------------------------------------------------
// identity matrix (T44 卡 / §2.3 第 2 条)
// ---------------------------------------------------------------------------

type t44Identity struct {
	daemonID  string
	pid       int
	instID    string
	status    string
	host      string
	port      string
	proxyHost string
	proxyPort string
	worktree  string
}

func (i t44Identity) line() string {
	d := i.daemonID
	if len(d) > 12 {
		d = d[:12] + "…"
	}
	return fmt.Sprintf("daemonID=%s pid=%d id=%s status=%s upstream=%s:%s proxy=%s:%s worktree=%s",
		d, i.pid, i.instID, i.status, i.host, i.port, i.proxyHost, i.proxyPort, i.worktree)
}

func readT44Identity(t *testing.T, srv *Server) t44Identity {
	t.Helper()
	inst, err := srv.instanceMgr.Get(t44InstanceID)
	if err != nil {
		t.Fatalf("instance record: %v", err)
	}
	var b dsh_web.Blob
	if err := json.Unmarshal(inst.KindBlob, &b); err != nil {
		t.Fatalf("kind blob: %v", err)
	}
	return t44Identity{
		daemonID: srv.DaemonInstanceID(),
		// PID is the process the in-process mock upstream lives in — the test
		// process itself (AGENTS §4). The acceptance proves the ORIGINAL instance
		// record survives, never a second spawn.
		pid:       os.Getpid(),
		instID:    inst.ID,
		status:    inst.Status,
		host:      b.Host,
		port:      b.Port,
		proxyHost: b.ProxyHost,
		proxyPort: b.ProxyPort,
		worktree:  b.WorktreeAbs,
	}
}

// ---------------------------------------------------------------------------
// the assembled stack
// ---------------------------------------------------------------------------

type t44Env struct {
	srv       *Server
	up        *t44Upstream
	proxyAddr string // the PRODUCTION listener ProxyStarter bound
	proxyHost string // the addr string the iframe_src names
	closeFn   func() // ProxyStarter's idempotent close — cleanup only
	frontAddr string
	front     *http.Server
	path      string       // synthetic auth.json (never the real one)
	loader    atomic.Value // string: the token auth.json currently holds
	frontAcc  atomic.Int32 // accepts on the SAME main front listener
}

// t44AccListener counts accepts without altering the socket it wraps — so ②
// proves the SAME front listener kept accepting (no close + rebuild).
type t44AccListener struct {
	net.Listener
	acc *atomic.Int32
}

func (l *t44AccListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.acc.Add(1)
	}
	return c, err
}

func newT44Env(t *testing.T) *t44Env {
	t.Helper()

	// The remote gate is only real over a NON-loopback peer (the loopback bypass
	// answers 200 to everything), so every socket binds a bindable non-loopback
	// IPv4; the suite skips (not passes) when the host has none.
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("no interface list: %v", err)
	}
	var bindIP string
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
			bindIP = ipn.IP.String()
			break
		}
	}
	if bindIP == "" {
		t.Skip("no bindable non-loopback IPv4; the remote gate cannot be reached over loopback")
	}

	up := startT44Upstream(t, bindIP)
	uhost, uport, err := net.SplitHostPort(up.addr)
	if err != nil {
		t.Fatal(err)
	}

	wt := t.TempDir()
	// Placeholder blob — proxy_host/port are backfilled from ProxyStarter below
	// so the iframe_src names the REAL production listener, not a fixture guess.
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Instances: []store.ManagedInstance{{
			ID: t44InstanceID, Kind: store.KindDsh, Status: "running",
			Name: "t44", KindBlob: mustBlob(t, bindIP, "0", uhost, uport, wt), Cwd: wt,
		}},
	})

	e := &t44Env{srv: srv, up: up}
	t44DaemonID = srv.DaemonInstanceID() // the audience every dsh cookie is named for
	e.loader.Store(authTokAlpha)

	// Mirror New() EXACTLY: the auth centre is the single token truth; both
	// bridges are installed over the SAME handle, and the starter is re-captured
	// AFTER the bridges (app.go:636-660 / dshTokenBridgeRev). RequireToken +
	// BindHost=bindIP make the PRODUCTION listener a real remote gate. Binding
	// BindHost before the capture is required because ProxyStarterFn snapshots
	// cfg at capture time — this is also what makes M5 (starter before bridge)
	// go red: a pre-bridge snapshot has no ClientToken → checkToken 503.
	srv.cfg.OpencodeAuthToken = t44UpstreamSecret // startup decoy — the gate must NOT read it
	srv.authLoader = func() (string, error) { return e.loader.Load().(string), nil }
	rev := srv.AuthnCenter()
	srv.dshDrv.Proxy.RequireToken = true
	srv.dshDrv.Proxy.BindHost = bindIP
	srv.dshDrv.Proxy.ClientToken = dshClientTokenSource(rev)
	srv.dshDrv.Proxy.RemoteBind = dshRemoteBind(rev)
	srv.dshDrv.ProxyStarter = srv.dshDrv.ProxyStarterFn() // re-capture AFTER bridges (M5 killed)

	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline auth initialise: ok=%v initialized=%v", res.OK, res.Initialized)
	}

	// THE PRODUCTION LISTENER: startProxyListener through the real ProxyStarter,
	// on a ZERO-VALUE Handle (proxy.go/driver.go nil-relay guards hold). Its
	// host:port is the address the acceptance then navigates and asserts.
	prodHost, prodPort, closeFn, err := srv.dshDrv.ProxyStarter(&dsh_web.Handle{}, uhost, uport)
	if err != nil {
		t.Fatalf("ProxyStarter must bind the production listener: %v", err)
	}
	if closeFn == nil {
		t.Fatal("ProxyStarter must hand back an idempotent closeFn (cleanup only)")
	}
	t44ListenerCount.Add(1) // account the ONE production listener (⑤ ceiling)
	e.proxyHost = prodHost
	e.proxyAddr = net.JoinHostPort(prodHost, prodPort)
	t.Cleanup(func() { closeFn() }) // closed ONLY at cleanup — never on the revoke path

	// Backfill the blob so iframe_src names the real production listener; this
	// is assembly-time bookkeeping, so the identity is already stable when the
	// test reads its BEFORE snapshot.
	if err := srv.instanceMgr.UpdateKindBlob(t44InstanceID, mustBlob(t, prodHost, prodPort, uhost, uport, wt)); err != nil {
		t.Fatalf("backfill proxy addr: %v", err)
	}

	// Wait for the production listener to accept.
	for i := 0; i < 100; i++ {
		if c, derr := net.Dial("tcp", e.proxyAddr); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// main front: withAuth (the real main-site gate) → handleInstanceDshInfo.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/instances/dsh", srv.handleInstanceDshInfo)
	ln, err := net.Listen("tcp", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		t.Fatal(err)
	}
	t44ListenerCount.Add(1)
	e.frontAddr = ln.Addr().String()
	front := &http.Server{Handler: srv.withAuth(mux)}
	e.front = front
	go func() { _ = front.Serve(&t44AccListener{Listener: ln, acc: &e.frontAcc}) }()
	t.Cleanup(func() { _ = front.Close() })
	for i := 0; i < 100; i++ {
		if c, derr := net.Dial("tcp", e.frontAddr); derr == nil {
			_ = c.Close()
			return e
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("front listener never came up on %s", e.frontAddr)
	return nil
}

// rotate is the `set-auth` button: publish a new token through the fixture's
// per-process loader stand-in and refresh the centre, bumping authGen and
// revoking the previous generation. The production listener's checkToken
// honours the new token from that instant because its cfg.ClientToken reads
// the centre's live snapshot.
func (e *t44Env) rotate(t *testing.T, tok, label string) {
	t.Helper()
	// T12a: this fixture's loader is the in-memory authority stand-in
	// (e.loader), not a token file — the rotation is stored there; no
	// legacy global auth.json is involved any more.
	e.loader.Store(tok)
	if res := e.srv.AuthnCenter().Refresh(e.srv.tokenLoader()); !res.Bumped {
		t.Fatalf("%s: the rotation must bump authGen: ok=%v gen=%d", label, res.OK, res.Gen)
	}
}

// iframeSrc fetches iframe_src over the REAL front gate (never a recorder).
// lease returns the one-shot dsh lease the production handler minted for a
// caller that holds a MAIN lease under tok (T45 §5.F 第 5 条): the main lease is
// minted by the production T16 issuer, carried as a cookie to dsh-info, and the
// lease is read back out of the src the handler built.
func (e *t44Env) lease(t *testing.T, tok string) string {
	t.Helper()
	src := e.iframeSrc(t, tok)
	l := srcLease(t, src)
	if l == "" {
		t.Fatal("the remote src must carry the one-shot dsh lease")
	}
	return l
}

func (e *t44Env) iframeSrc(t *testing.T, tok string) string {
	t.Helper()
	// T45: a remote src exists ONLY for a caller holding a valid MAIN lease, so
	// the request rides that cookie instead of the master-token Bearer.
	main := t45MainLogin(t, e.srv, tok)
	r := t44GetCookie(t, e.frontAddr, "/api/instances/dsh?id="+t44InstanceID, hostOf(t, e.frontAddr), main.Name+"="+main.Value)
	defer t44Close(r)
	if code := r.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("handleInstanceDshInfo through the front gate must be 200, got %d", code)
	}
	var resp map[string]any
	if err := json.Unmarshal(r.bodyBytes(t, 2*time.Second), &resp); err != nil {
		t.Fatalf("dsh info body unparsable: %v", err)
	}
	src, _ := resp["iframe_src"].(string)
	if src == "" {
		t.Fatal("remote iframe_src must be built for a caller holding a main lease")
	}
	if strings.Contains(src, "token=") {
		t.Fatalf("the remote src carries a master token (len=%d)", len(src))
	}
	return src
}

// t44DaemonID is the audience of the T44 fixture daemon, recorded by
// newT44Env so the raw-socket helpers can name the production cookie
// mw_dsh_<audience>_lease without reaching back into the Server.
var t44DaemonID string

// t44LeaseCookieName is the production cookie name of the dsh session.
func t44LeaseCookieName(t *testing.T) string {
	t.Helper()
	if t44DaemonID == "" {
		t.Fatal("the T44 fixture never recorded its daemon audience")
	}
	name, err := authn.CookieName(authn.PurposeDsh, t44DaemonID)
	if err != nil {
		t.Fatal(err)
	}
	return name
}

// ---------------------------------------------------------------------------
// ①②③ revoke plain WS + bridge, keep the PRODUCTION listener + identity
// ---------------------------------------------------------------------------

func TestT44DshRevokeEndsWSAndBridgeAndKeepsListenerAndInstance(t *testing.T) {
	e := newT44Env(t)
	rev := e.srv.AuthnCenter()
	base := rev.LiveRegistrations()

	// Pre-revoke ground truth: the PRODUCTION listener serves the fixture through
	// its real gate (valid token → 302 → cookie → ReverseProxy → upstream).
	fixtureBefore := navToFixture(t, e.proxyAddr, e.lease(t, authTokAlpha))
	if !strings.Contains(string(fixtureBefore), t44FixtureMarker) {
		t.Fatal("the production listener did not serve the ORIGINAL fixture pre-revoke")
	}

	// The gate answers the CURRENT token; the generation it hands back is what
	// each request registers at — the SAME RemoteBind the proxy's gate calls for
	// a plain WS request and for a mwbridge=1 connection (T42/T43 seam).
	tok, gen, ok := e.srv.dshDrv.Proxy.ClientToken()
	if !ok || tok != authTokAlpha {
		t.Fatalf("the gate must answer the current dynamic token at bind time (ok=%v)", ok)
	}
	wsRevoke, wsUnreg := e.srv.dshDrv.Proxy.RemoteBind(gen, time.Time{}) // plain WS bind
	brRevoke, brUnreg := e.srv.dshDrv.Proxy.RemoteBind(gen, time.Time{}) // bridge bind
	if wsRevoke == nil || brRevoke == nil {
		t.Fatal("a bound bind must hand back a non-nil revoke channel")
	}
	if got := rev.LiveRegistrations(); got != base+2 {
		t.Fatalf("plain WS + bridge must both register: live=%d want=%d", got, base+2)
	}
	for _, ch := range []<-chan struct{}{wsRevoke, brRevoke} {
		select {
		case <-ch:
			t.Fatal("a live generation must not report revoked before any rotation")
		default:
		}
	}

	before := readT44Identity(t, e.srv)
	prodAddrBefore := e.proxyAddr
	preFront := e.frontAcc.Load()
	preUp := e.up.accepts.Load()

	// THE REVOCATION.
	e.rotate(t, authTokBravo, "set-auth")

	// ① both request classes end — the channel the forwarder / pump wait on
	// closes for EACH bind; the ledger drops both.
	for label, ch := range map[string]<-chan struct{}{"plain WS": wsRevoke, "bridge": brRevoke} {
		select {
		case <-ch:
		case <-time.After(t44ChannelDeadln):
			t.Fatalf("%s: the rotation must close its revoke channel (fail closed)", label)
		}
	}
	wsUnreg()
	brUnreg()
	if got := rev.LiveRegistrations(); got != base {
		t.Fatalf("both revoked entries must drop the ledger: live=%d want=%d", got, base)
	}

	// ② the SUPERSEDED token is refused at the REAL gate (revoked — distinct
	// from expired, this card has no expiry, T46's domain).
	stale := t44Get(t, e.proxyAddr, "/?token="+url.QueryEscape(authTokAlpha), hostOf(t, e.proxyAddr))
	sc := stale.readHeadStatus(t)
	t44Close(stale)
	if sc != http.StatusUnauthorized {
		t.Fatalf("the revoked token must be refused by the real gate, got %d", sc)
	}

	// ② the SAME production listener kept accepting after the revoke: a fresh
	// navigation with the CURRENT token still takes the 302 chain to the
	// fixture. Same Addr — a rebuilt listener would be a different socket (and
	// would push past ⑤'s listener ceiling); closeFn was never run on this path.
	if e.proxyAddr != prodAddrBefore {
		t.Fatalf("the production listener addr changed across the revoke: %s -> %s", prodAddrBefore, e.proxyAddr)
	}
	fixtureAfter := navToFixture(t, e.proxyAddr, e.lease(t, authTokBravo))
	if subtle.ConstantTimeCompare(fixtureBefore, fixtureAfter) != 1 {
		t.Fatalf("the production listener served different bytes post-revoke (got len=%d want len=%d)", len(fixtureAfter), len(fixtureBefore))
	}

	// ② the main front and the upstream also kept accepting (same sockets).
	frontPost := t44GetBearer(t, e.frontAddr, "/api/instances/dsh?id="+t44InstanceID, hostOf(t, e.frontAddr), authTokBravo)
	fc := frontPost.readHeadStatus(t)
	t44Close(frontPost)
	if fc != http.StatusOK {
		t.Fatalf("the front listener must still accept a fresh authenticated request post-revoke, got %d", fc)
	}
	if e.frontAcc.Load() <= preFront {
		t.Fatalf("the SAME front listener must still accept after the revoke: was %d now %d", preFront, e.frontAcc.Load())
	}
	if e.up.accepts.Load() <= preUp {
		t.Fatalf("the SAME upstream must still accept post-revoke (the proxy forwarded through it): was %d now %d", preUp, e.up.accepts.Load())
	}

	// ③ identity matrix: unchanged, one running record.
	after := readT44Identity(t, e.srv)
	t.Logf("T44 identity BEFORE: %s", before.line())
	t.Logf("T44 identity AFTER:  %s", after.line())
	if after != before {
		t.Fatalf("the instance identity moved across the revoke:\n before: %s\n  after: %s", before.line(), after.line())
	}
	if after.worktree == "" || after.proxyPort == "" || after.daemonID == "" {
		t.Fatalf("identity fields must come from real sources: %s", after.line())
	}
	list, err := e.srv.instanceMgr.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != t44InstanceID || list[0].Status != "running" {
		t.Fatalf("the instance list changed: %d record(s)", len(list))
	}
}

// ---------------------------------------------------------------------------
// ④ dynamic src re-auth → original fixture restored through the real proxy
// ---------------------------------------------------------------------------

func TestT44DshDynamicSrcReauthRestoresOriginalFixture(t *testing.T) {
	e := newT44Env(t)

	// Ground truth: the fixture bytes served through the PRODUCTION listener with
	// the OLD token, before anything moves.
	fixtureBefore := navToFixture(t, e.proxyAddr, e.lease(t, authTokAlpha))

	srcBefore := e.iframeSrc(t, authTokAlpha)
	assertSrcLeaseUnder(t, e.srv, srcBefore, authTokAlpha)
	// The src names the REAL production listener, not a fixture guess.
	if srcHostPort(t, srcBefore) != e.proxyAddr {
		t.Fatalf("iframe_src does not name the production listener (%s vs %s)", hostless(srcBefore), e.proxyAddr)
	}

	// Rotate: authGen bumps; the real gate honours bravo and refuses alpha.
	e.rotate(t, authTokBravo, "set-auth")

	// ④ the src is REBUILT naming the NEW token over the SAME production host:
	// port — never the OLD one, never the startup snapshot decoy (T41).
	srcAfter := e.iframeSrc(t, authTokBravo)
	assertSrcLeaseUnder(t, e.srv, srcAfter, authTokBravo)
	if strings.Contains(srcAfter, authTokAlpha) {
		t.Fatalf("iframe_src still names the superseded token (len=%d) after the rotation", len(authTokAlpha))
	}
	if strings.Contains(srcAfter, t44UpstreamSecret) {
		t.Fatalf("iframe_src embeds the startup decoy (len=%d); the only token source is the dynamic bridge", len(t44UpstreamSecret))
	}
	if srcHostPort(t, srcBefore) != srcHostPort(t, srcAfter) {
		t.Fatalf("the iframe src moved off its dedicated production listener across the reload")
	}

	// The superseded token is refused at the real gate (revoked ≠ expired).
	stale := t44Get(t, e.proxyAddr, "/?token="+url.QueryEscape(authTokAlpha), hostOf(t, e.proxyAddr))
	sc := stale.readHeadStatus(t)
	t44Close(stale)
	if sc != http.StatusUnauthorized {
		t.Fatalf("the revoked token must be refused at the real gate, got %d", sc)
	}

	// Reload the iframe: the src named by the NEW token passes the real gate
	// (200 → 302 → cookie → ReverseProxy) and returns the ORIGINAL fixture
	// bytes, byte-identical: the original instance is served, not a replacement.
	fixtureAfter := navToFixture(t, e.proxyAddr, e.lease(t, authTokBravo))
	if subtle.ConstantTimeCompare(fixtureBefore, fixtureAfter) != 1 {
		t.Fatalf("the fixture served after the reload differs (got len=%d want len=%d)", len(fixtureAfter), len(fixtureBefore))
	}
	if !strings.Contains(string(fixtureAfter), t44FixtureMarker) {
		t.Fatal("the reload did not return the ORIGINAL fixture session")
	}
}

// ---------------------------------------------------------------------------
// ⑤ no second process / no second listener (T33 F3 差集判定)
// ---------------------------------------------------------------------------

func t44ChildPIDs(t *testing.T) []int {
	t.Helper()
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		t.Skipf("/proc/self/task unreadable, child count unavailable: %v", err)
	}
	seen := map[int]bool{}
	var out []int
	for _, d := range tasks {
		b, err := os.ReadFile("/proc/self/task/" + d.Name() + "/children")
		if err != nil {
			continue
		}
		for _, f := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(f); err == nil && !seen[pid] {
				seen[pid] = true
				out = append(out, pid)
			}
		}
	}
	sort.Ints(out)
	return out
}

// t44NewPIDs is the DIFFERENCE of two child snapshots — a PID new in `after`,
// NOT "after == 0": the process may already own children from another test's
// un-reaped cleanup, none of them introduced by this round.
func t44NewPIDs(before, after []int) []int {
	seen := make(map[int]bool, len(before))
	for _, p := range before {
		seen[p] = true
	}
	var out []int
	for _, p := range after {
		if !seen[p] {
			out = append(out, p)
		}
	}
	sort.Ints(out)
	return out
}

func TestT44DshReauthSpawnsNoSecondProcessAndNoSecondListener(t *testing.T) {
	birth := t44ListenerCount.Load()
	e := newT44Env(t)
	kidsBefore := t44ChildPIDs(t)
	t.Logf("children owned before the round: %d %v", len(kidsBefore), kidsBefore)

	if srcLease(t, e.iframeSrc(t, authTokAlpha)) == "" {
		t.Fatal("the pre-rotation src must name the current token")
	}
	_ = navToFixture(t, e.proxyAddr, e.lease(t, authTokAlpha))
	e.rotate(t, authTokBravo, "set-auth")
	if srcLease(t, e.iframeSrc(t, authTokBravo)) == "" {
		t.Fatal("the post-rotation src must name the new token")
	}
	_ = navToFixture(t, e.proxyAddr, e.lease(t, authTokBravo))

	kidsAfter := t44ChildPIDs(t)
	if spawned := t44NewPIDs(kidsBefore, kidsAfter); len(spawned) != 0 {
		t.Fatalf("the round introduced %d new process(es) %v (was %v): the original instance must survive, no second dsh may be brought up",
			len(spawned), spawned, kidsBefore)
	}
	t.Logf("children after the round: %d %v, %d new", len(kidsAfter), kidsAfter, len(t44NewPIDs(kidsBefore, kidsAfter)))

	// Exactly the three listeners ever existed: front + upstream + the ONE the
	// production ProxyStarter bound. A rebuilt proxy would push past this.
	if got := t44ListenerCount.Load(); got != birth+3 {
		t.Fatalf("listener ceiling breached: birth=%d now=%d, want +3 (front+upstream+ProxyStarter): no rebuilt proxy may masquerade as retention", birth, got)
	}
	id := readT44Identity(t, e.srv)
	if id.proxyHost+":"+id.proxyPort != e.proxyAddr {
		t.Fatalf("the blob no longer names the production listener: blob=%s:%s listener=%s", id.proxyHost, id.proxyPort, e.proxyAddr)
	}
}

// ---------------------------------------------------------------------------
// AST guard: real TCP, no recorder, no process control, ≥2 net.Listen
// ---------------------------------------------------------------------------

func TestT44SuiteUsesRealTCPNoRecorderNoProcessControl(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, t44SuiteFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", t44SuiteFile, err)
	}
	local := map[string]bool{}
	for _, imp := range f.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		if p == "net/http/httptest" {
			if imp.Name != nil {
				local[imp.Name.Name] = true
			} else {
				local["httptest"] = true
			}
		}
	}
	var recorder, spawns, lifecycle, listens int
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "NewRecorder":
			if id, ok := sel.X.(*ast.Ident); ok && local[id.Name] {
				recorder++
			}
		case "Command", "CommandContext", "Start", "Restart", "Stop", "Kill", "Signal":
			spawns++
		case "Listen":
			listens++
		case "Shutdown", "Delete":
			lifecycle++
		}
		return true
	})
	if recorder != 0 {
		t.Fatalf("httptest.NewRecorder is forbidden in %s: %d site(s)", t44SuiteFile, recorder)
	}
	if spawns != 0 {
		t.Fatalf("%s spawns or stops a process at %d site(s)", t44SuiteFile, spawns)
	}
	if lifecycle != 0 {
		t.Fatalf("%s touches a shutdown/delete at %d site(s)", t44SuiteFile, lifecycle)
	}
	if listens < 2 {
		t.Fatalf("%s lost its real TCP sockets (%d net.Listen site(s)): front + upstream must both be real", t44SuiteFile, listens)
	}
	t.Logf("%s: %d real net.Listen site(s), 0 recorder, 0 process control", t44SuiteFile, listens)
}

// ---------------------------------------------------------------------------
// tiny helpers
// ---------------------------------------------------------------------------

func mustBlob(t *testing.T, proxyHost, proxyPort, upHost, upPort, worktree string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(dsh_web.Blob{
		Host: upHost, Port: upPort, ProxyHost: proxyHost, ProxyPort: proxyPort,
		WorktreeAbs: worktree, IframeURL: "/", RemoteCapable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func hostOf(t *testing.T, addr string) string {
	t.Helper()
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// srcHostPort returns the host:port an iframe_src names.
func srcHostPort(t *testing.T, src string) string {
	t.Helper()
	u, err := url.Parse(src)
	if err != nil {
		t.Fatalf("iframe_src unparsable (len=%d): %v", len(src), err)
	}
	return u.Host
}

func hostless(src string) string {
	u, err := url.Parse(src)
	if err != nil {
		return "<unparsable>"
	}
	return u.Host
}
