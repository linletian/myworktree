package app

// dsh_expiry_test.go — T46 (TASK.md T46, PLAN §2.3, §2.5 第 6/8 条): dsh
// cookie 到期与原实例恢复集成验收.
//
// T44 proved the ORIGINAL instance and its PRODUCTION listener survive a
// REVOCATION and that a re-authentication restores the original fixture. This
// file is the same assembled stack driven by the OTHER termination cause: the
// lease's own absolute deadline, with the master token NEVER touched. It is the
// integration half of §2.5 第 6 条 — "长连接建连时记录 lease expiry，并由服务端
// 计时器在到期时走与撤销相同的清理路径" — over real sockets:
//
//	the short main lease  the sandbox mints a short-lived MAIN lease directly
//	                    through the production mint authn.IssueLease (§2.5 第 8 条
//	                    "测试使用注入时钟和沙盒专用短寿命 lease"), because a browser
//	                    acceptance cannot wait 24 h; the master token is unchanged;
//	the mint of dsh   handleInstanceDshInfo inherits audience AND expiry from that
//	                    main lease (T45) → the one-shot dsh lease dies with it;
//	the real gate     the PRODUCTION listener's checkToken verifies it and hands
//	                    (gen, expiry) verbatim to RemoteBind → RegisterExpiring →
//	                    ONE real server-side timer on the SAME authn centre (T19);
//	the both-ends end at that instant the forwarder cancels (plain SSE) and the
//	                    T31 capture closes the hijacked conn (WS), so the client
//	                    socket hits EOF and the upstream socket's write fails —
//	                    observed on BOTH ends, on the wire, not inferred.
//
// What every case additionally pins, per the T46 card:
//
//	① plain SSE and plain WS (upgrade) each end at the deadline with no rotation
//	   involved; the frame counters prove both channels were genuinely live first;
//	② the instance ID / PID / upstream port / proxy listener are unchanged across
//	   the expiry — the SAME production listener socket, its closeFn kept until
//	   cleanup only, and it is still ACCEPTING afterwards (a re-login navigates
//	   through it and the accept counter grew);
//	③ the page cannot renew itself: the credential-free cookie navigation plants
//	   no Set-Cookie, and after the deadline the SAME cookie replays 401 with no
//	   Set-Cookie at all; recovery only happens through POST /login → a fresh
//	   MAIN lease → a reloaded iframe → a fresh dsh lease → the ORIGINAL fixture
//	   bytes, on the same listener, with ZERO new child processes (difference of
//	   two snapshots, T33 修法);
//	④ expired and revoked stay distinguishable (the T26 dual-phase precedent): the
//	   expired phase leaves authGen untouched and is accounted by the registry's
//	   own Expired counter, the revoked phase bumps authGen and leaves Expired
//	   untouched — one baseline failure can never be read as the other;
//	⑤ main/dsh expiry is inherited 等值 (claims compared, plus the planted
//	   cookie's remaining MaxAge) and authGen never moves on an expiry.
//
// Deliberately NOT claimed (禁止项): no listener or instance is restarted to
// "recover" — the same Addr and the same socket are asserted, and the listener
// ceiling (front + upstream + the ONE ProxyStarter bind) makes a rebuild red;
// nothing about a real Agent task continuing across the teardown (§2.3 第 6 条);
// and NO muxBridge coverage is claimed here (the T44 weak-calibre precedent).
// A zero-value Handle reports RemoteCapable=false at proxy.go:260, so app cannot
// construct ph.bridge at all: on the `mwbridge=1` URL the gate still performs
// its bind and the dispatch condition at proxy.go:468 IS evaluated, but
// p.bridge == nil so that branch is NOT entered and the request is answered by
// the generic ReverseProxy below it. The real muxBridge byte-level both-ends
// teardown is carried by T43 in dsh_web (bridge_revocation_test.go), and this
// suite makes no claim to have run it — it pins only what the gate itself does
// with a bridge-shaped URL: the gate's bind at the lease expiry, the ledger's
// EXPIRY accounting, and both raw sockets falling on that instant.
//
// The PID reported is the test process itself — the dsh upstream is an
// in-process mock (AGENTS §4: no extra processes). Every token and lease is
// synthetic; the fixture's token source is its own injected loader (no
// file at all), and the package-wide process-auth store is pinned to
// TestMain's temp root (AGENTS §8); no token or lease value is ever printed —
// comparisons are done on parsed claims, lengths and booleans (§2.2 第 8 条).

import (
	"bufio"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/url"
	"os"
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
	t46SuiteFile     = "dsh_expiry_test.go"
	t46InstanceID    = "t46-dsh-inst"
	t46FixtureMarker = "t46-original-fixture-session"
	t46DecoySecret   = "t46-dsh-startup-decoy" // never the gate's source
	t46SSEPath       = "/t46/events"
	t46WSPath        = "/t46/stream"
	t46BridgePath    = "/api/remote.mux?mwbridge=1"

	// t46ShortLeaseTTL is the SANDBOX short life of the MAIN lease (§2.5 第 8
	// 条). 5 s leaves room for the whole navigation chain and still expires on a
	// real timer inside the acceptance.
	t46ShortLeaseTTL = 5 * time.Second
	// t46FrameEvery keeps both streams talking so an EOF means "it was live".
	t46FrameEvery = 40 * time.Millisecond
	// t46LiveFloor is the minimum number of frames each side must have moved
	// BEFORE the deadline; below it an EOF would prove nothing.
	t46LiveFloor = 2
	// t46EndSlack bounds how long after the deadline a teardown may still be
	// observed (scheduler + flush granularity).
	t46EndSlack = 4 * time.Second
	t46WireWait = 6 * time.Second
)

// t46FixtureBytes is the ORIGINAL session document the instance upstream holds.
// Written once, never rewritten: different bytes served after the expiry would
// mean a different upstream, i.e. a second instance.
var t46FixtureBytes = []byte(`{"id":"ses_t46","title":"` + t46FixtureMarker + `","turns":7,"body":"t46-fixture-payload"}`)

// t46ListenerCount accounts every listener this suite owns (②/③ ceiling): the
// front, the upstream, and the ONE the production ProxyStarter binds.
var t46ListenerCount atomic.Int32

// ---------------------------------------------------------------------------
// the instance's own upstream (real net.Listen, three live shapes)
// ---------------------------------------------------------------------------

type t46UpConn struct {
	c       net.Conn
	endedAt atomic.Int64 // unixNano of the moment the write failed (0 = still live)
	endedBy atomic.Value // string: why it ended
	frames  atomic.Int32
}

func (u *t46UpConn) ended() bool { return u.endedAt.Load() != 0 }

func (u *t46UpConn) end(reason string) {
	if u.endedAt.CompareAndSwap(0, time.Now().UnixNano()) {
		u.endedBy.Store(reason)
	}
}

type t46Upstream struct {
	ln    net.Listener
	addr  string
	acc   atomic.Int32
	conns atomic.Int32

	mu      sync.Mutex
	seen    []string
	pending []*t46UpConn // live streaming/upgrade conns
}

func startT46Upstream(t *testing.T, bindHost string) *t46Upstream {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(bindHost, "0"))
	if err != nil {
		t.Fatal(err)
	}
	t46ListenerCount.Add(1)
	u := &t46Upstream{ln: ln, addr: ln.Addr().String()}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u.acc.Add(1)
			go u.serve(c)
		}
	}()
	return u
}

func (u *t46Upstream) serve(c net.Conn) {
	br := bufio.NewReader(c)
	line, err := br.ReadString('\n')
	if err != nil {
		_ = c.Close()
		return
	}
	h := http.Header{}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			_ = c.Close()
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
	target := ""
	if f := strings.Fields(line); len(f) > 1 {
		target = f[1]
	}
	u.mu.Lock()
	u.seen = append(u.seen, target)
	u.mu.Unlock()

	switch {
	case strings.HasPrefix(target, t46SSEPath):
		u.serveStream(c, target, "text/event-stream", true)
	case strings.HasPrefix(target, t46WSPath), strings.HasPrefix(target, "/api/remote.mux"):
		// A 101 for the hijacked shapes: the plain WS upgrade and the bridge
		// tunnel's upstream leg. The proxy copies bytes both ways verbatim after
		// the hijack, so no framing beyond the handshake is required here.
		fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: t46-upstream-accept\r\n\r\n")
		u.serveStream(c, target, "", false)
	default:
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(t46FixtureBytes))
		_, _ = c.Write(t46FixtureBytes)
		_ = c.Close()
	}
}

// serveStream keeps a connection talking until the proxy tears it down. The
// write error IS the observation that THIS end closed: nothing in this fixture
// closes a streaming conn by itself.
func (u *t46Upstream) serveStream(c net.Conn, target, contentType string, sse bool) {
	if contentType != "" {
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: %s\r\nCache-Control: no-cache\r\nConnection: keep-alive\r\n\r\n", contentType)
	}
	u.conns.Add(1)
	uc := &t46UpConn{c: c}
	u.mu.Lock()
	u.pending = append(u.pending, uc)
	u.mu.Unlock()
	defer func() {
		_ = c.Close()
	}()
	for i := 0; ; i++ {
		var b []byte
		if sse {
			b = []byte(fmt.Sprintf("data: t46-frame-%d\n\n", i))
		} else {
			b = []byte(fmt.Sprintf("t46-frame-%d\n", i))
		}
		if _, err := c.Write(b); err != nil {
			uc.end(fmt.Sprintf("write-error after %d frame(s)", i))
			return
		}
		uc.frames.Add(1)
		time.Sleep(t46FrameEvery)
	}
}

// liveUpstream returns the upstream conns still open (never a snapshot of a
// closing one) so a case can wait for each end to fall.
func (u *t46Upstream) liveConns() []*t46UpConn {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]*t46UpConn, 0, len(u.pending))
	for _, c := range u.pending {
		if !c.ended() {
			out = append(out, c)
		}
	}
	return out
}

func (u *t46Upstream) saw(target string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, s := range u.seen {
		if strings.HasPrefix(s, target) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// raw client socket (no recorder anywhere — T30 method / AST guard below)
// ---------------------------------------------------------------------------

type t46Raw struct {
	c       net.Conn
	endedAt atomic.Int64
	frames  atomic.Int32
	head    string
}

// t46Send writes a raw request. cookie may be empty; extra headers are literal
// lines. upgrade=true asks for a protocol upgrade instead of a plain close.
func t46Send(t *testing.T, addr, method, path, host, cookie string, extra ...string) *t46Raw {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\n", method, path, host, host)
	if cookie != "" {
		fmt.Fprintf(&b, "Cookie: %s\r\n", cookie)
	}
	for _, e := range extra {
		b.WriteString(e + "\r\n")
	}
	b.WriteString("\r\n")
	if _, err := c.Write([]byte(b.String())); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return &t46Raw{c: c}
}

func (r *t46Raw) close() { _ = r.c.Close() }

// readHead accumulates until the header block terminates (a single Read can
// return a fragment of the status line).
func (r *t46Raw) readHead(t *testing.T, within time.Duration) int {
	t.Helper()
	buf := make([]byte, 4096)
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		_ = r.c.SetReadDeadline(deadline)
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

// pump reads until the socket ends, counting frames, and records the instant of
// EOF. It returns the number of frames seen after the header block.
func (r *t46Raw) pump(t *testing.T, within time.Duration) int {
	t.Helper()
	if !strings.Contains(r.head, "\r\n\r\n") {
		r.readHead(t, within)
	}
	body := ""
	buf := make([]byte, 4096)
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		_ = r.c.SetReadDeadline(deadline)
		n, err := r.c.Read(buf)
		body += string(buf[:n])
		if err != nil {
			r.endedAt.CompareAndSwap(0, time.Now().UnixNano())
			break
		}
	}
	r.frames.Store(int32(strings.Count(body, "t46-frame-")))
	return int(r.frames.Load())
}

// bodyAfterHead returns the body after the header block. A response that
// declares Content-Length is read to EXACTLY that many bytes and returns the
// instant it is complete: the fixture and the JSON answers are keep-alive, so
// the body is finished long before any EOF and a deadline-based drain would
// burn the whole window for nothing (that cost ate all but ~0.1 s of the short
// lease's liveness window). A response with NO Content-Length is streaming and
// keeps the existing read-till-EOF deadline untouched — that is exactly what
// the SSE and upgrade legs must still wait on.
func (r *t46Raw) bodyAfterHead(t *testing.T, within time.Duration) string {
	t.Helper()
	if !strings.Contains(r.head, "\r\n\r\n") {
		r.readHead(t, within)
	}
	i := strings.Index(r.head, "\r\n\r\n")
	if i < 0 {
		return ""
	}
	deadline := time.Now().Add(within)
	if cl, ok := contentLengthOf(r.head[:i]); ok {
		for int64(len(r.head)-i-4) < cl && time.Now().Before(deadline) {
			buf := make([]byte, 4096)
			_ = r.c.SetReadDeadline(deadline)
			n, err := r.c.Read(buf)
			r.head += string(buf[:n])
			if err != nil && !isTimeout(err) {
				break
			}
		}
		return r.head[i+4:]
	}
	buf := make([]byte, 4096)
	for time.Now().Before(deadline) {
		_ = r.c.SetReadDeadline(deadline)
		n, err := r.c.Read(buf)
		r.head += string(buf[:n])
		if err != nil {
			break
		}
	}
	return r.head[i+4:]
}

// contentLengthOf reads the Content-Length of a header block (首个匹配 wins,
// 与 http.Header.Get 一致 — Get returns v[0] of a repeated header).
func contentLengthOf(head string) (int64, bool) {
	for _, l := range strings.Split(head, "\r\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return 0, false
		}
		return n, true
	}
	return 0, false
}

func (r *t46Raw) setCookieNames(t *testing.T) []string {
	t.Helper()
	if !strings.Contains(r.head, "\r\n\r\n") {
		r.readHead(t, 2*time.Second)
	}
	var out []string
	for _, l := range strings.Split(r.head, "\r\n") {
		if !strings.HasPrefix(strings.ToLower(l), "set-cookie:") {
			continue
		}
		pair := strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
		out = append(out, strings.SplitN(pair, ";", 2)[0])
	}
	return out
}

// ---------------------------------------------------------------------------
// the assembled stack: production listener + main front + upstream + auth centre
// ---------------------------------------------------------------------------

type t46Env struct {
	srv       *Server
	rev       *authn.Revocation
	up        *t46Upstream
	proxyAddr string
	frontAddr string
	front     *http.Server
	loader    atomic.Value
	frontAcc  atomic.Int32
	closeFn   func()
}

func newT46Env(t *testing.T) *t46Env {
	t.Helper()

	// The remote gate is only real over a NON-loopback peer, so every socket
	// binds a bindable non-loopback IPv4; the suite SKIPS (never silently
	// passes) when the host has none.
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

	up := startT46Upstream(t, bindIP)
	uhost, uport, err := net.SplitHostPort(up.addr)
	if err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()

	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Instances: []store.ManagedInstance{{
			ID: t46InstanceID, Kind: store.KindDsh, Status: "running",
			Name: "t46", KindBlob: mustBlob(t, bindIP, "0", uhost, uport, wt), Cwd: wt,
		}},
	})

	e := &t46Env{srv: srv, up: up}
	e.loader.Store(authTokAlpha)

	// New()'s order verbatim (R2-F5): the bridges first, ProxyStarterFn
	// re-captured AFTER them, because ProxyStarterFn snapshots ProxyConfig for
	// every per-instance listener. RequireToken + BindHost make the production
	// listener a real remote gate; the lease clock stays NIL, so verification and
	// the armed timer run on the real clock ("真 timer").
	srv.cfg.OpencodeAuthToken = t46DecoySecret
	srv.authLoader = func() (string, error) { return e.loader.Load().(string), nil }
	rev := srv.AuthnCenter()
	srv.dshDrv.Proxy.RequireToken = true
	srv.dshDrv.Proxy.BindHost = bindIP
	srv.dshDrv.Proxy.ClientToken = dshClientTokenSource(rev)
	srv.dshDrv.Proxy.RemoteBind = dshRemoteBind(rev)
	srv.dshDrv.ProxyStarter = srv.dshDrv.ProxyStarterFn()

	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline auth initialise: ok=%v initialized=%v", res.OK, res.Initialized)
	}

	// THE PRODUCTION LISTENER (zero-value Handle: the relay is nil-guarded at
	// proxy.go:266/496 and a zero blob reports remoteCapable=false at
	// proxy.go:260, so the muxBridge is not built here — see the header note).
	prodHost, prodPort, closeFn, err := srv.dshDrv.ProxyStarter(&dsh_web.Handle{}, uhost, uport)
	if err != nil {
		t.Fatalf("ProxyStarter must bind the production listener: %v", err)
	}
	if closeFn == nil {
		t.Fatal("ProxyStarter must hand back an idempotent closeFn (cleanup only)")
	}
	t46ListenerCount.Add(1)
	e.rev = rev
	e.proxyAddr = net.JoinHostPort(prodHost, prodPort)
	e.closeFn = closeFn
	t.Cleanup(func() { closeFn() }) // cleanup ONLY — never on the expiry path

	if err := srv.instanceMgr.UpdateKindBlob(t46InstanceID, mustBlob(t, prodHost, prodPort, uhost, uport, wt)); err != nil {
		t.Fatalf("backfill proxy addr: %v", err)
	}

	for i := 0; i < 100; i++ {
		if c, derr := net.Dial("tcp", e.proxyAddr); derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// main front: withAuth → handleInstanceDshInfo + the production /login.
	mux := http.NewServeMux()
	mux.HandleFunc("/api/instances/dsh", srv.handleInstanceDshInfo)
	mux.HandleFunc("/login", srv.handleLogin)
	ln, err := net.Listen("tcp", net.JoinHostPort(bindIP, "0"))
	if err != nil {
		t.Fatal(err)
	}
	t46ListenerCount.Add(1)
	e.frontAddr = ln.Addr().String()
	front := &http.Server{Handler: srv.withAuth(mux)}
	e.front = front
	acc := &t44AccListener{Listener: ln, acc: &e.frontAcc}
	go func() { _ = front.Serve(acc) }()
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

// ---------------------------------------------------------------------------
// the credential chain
// ---------------------------------------------------------------------------

// t46ShortMainLease mints the SANDBOX short-lived MAIN lease (§2.5 第 8 条) on
// the real clock through the production mint used by authIssueMainLease, so the
// whole chain below inherits a real, short, absolute deadline.
func (e *t46Env) shortMainLease(t *testing.T, master string) (value, cookie string, expiry time.Time) {
	t.Helper()
	v, err := authn.IssueLease(master, authn.PurposeMain, e.srv.DaemonInstanceID(), t46ShortLeaseTTL, nil)
	if err != nil {
		t.Fatalf("sandbox main lease mint: %v", err)
	}
	name, err := authn.CookieName(authn.PurposeMain, e.srv.DaemonInstanceID())
	if err != nil {
		t.Fatal(err)
	}
	c, err := authn.VerifyLease(master, v, authn.PurposeMain, e.srv.DaemonInstanceID(), nil)
	if err != nil {
		t.Fatalf("the sandbox main lease must verify against the UNCHANGED token: %v", err)
	}
	return v, name + "=" + v, c.Expiry
}

// iframeSrc asks the production dsh-info over the REAL front gate.
func (e *t46Env) iframeSrc(t *testing.T, mainCookie string) string {
	t.Helper()
	host := hostOf(t, e.frontAddr)
	r := t46Send(t, e.frontAddr, http.MethodGet, "/api/instances/dsh?id="+t46InstanceID, host, mainCookie, "Accept: application/json")
	defer r.close()
	if code := r.readHead(t, t46WireWait); code != http.StatusOK {
		t.Fatalf("handleInstanceDshInfo through the front gate must be 200, got %d", code)
	}
	var resp map[string]any
	body := r.bodyAfterHead(t, 2*time.Second)
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatalf("dsh info body unparsable: %v", err)
	}
	src, _ := resp["iframe_src"].(string)
	if src == "" {
		t.Fatal("a caller holding a valid main lease must get a remote src")
	}
	if strings.Contains(src, "token=") {
		t.Fatalf("the remote src carries a master token (len=%d)", len(src))
	}
	return src
}

// dshLease pulls the one-shot dsh lease out of the src and verifies it under
// the SAME (unchanged) master token.
func (e *t46Env) dshLease(t *testing.T, src, master string) (string, time.Time) {
	t.Helper()
	l := srcLease(t, src)
	if l == "" {
		t.Fatal("the remote src must carry the one-shot dsh lease")
	}
	c, err := authn.VerifyLease(master, l, authn.PurposeDsh, e.srv.DaemonInstanceID(), nil)
	if err != nil {
		t.Fatalf("the src lease must verify as dsh / this audience: %v", err)
	}
	return l, c.Expiry
}

// firstNavigation performs the bootstrap navigation over the REAL production
// listener: the one-shot lease passes checkToken, the proxy answers the
// credential-free 302 and plants mw_dsh_<audience>_lease. Returns the cookie
// pair plus the planted MaxAge in seconds.
func (e *t46Env) firstNavigation(t *testing.T, lease string) (cookie string, maxAge int) {
	t.Helper()
	host := hostOf(t, e.proxyAddr)
	r := t46Send(t, e.proxyAddr, http.MethodGet, "/?"+authq.LeaseQueryParam+"="+url.QueryEscape(lease), host, "")
	defer r.close()
	if code := r.readHead(t, t46WireWait); code != http.StatusFound {
		t.Fatalf("the first navigation must take the credential-free 302, got %d", code)
	}
	names := r.setCookieNames(t)
	dshName, err := authn.CookieName(authn.PurposeDsh, e.srv.DaemonInstanceID())
	if err != nil {
		t.Fatal(err)
	}
	pair := ""
	for _, kv := range names {
		if strings.HasPrefix(kv, dshName+"=") {
			pair = kv
		}
	}
	if pair == "" {
		t.Fatalf("the gate planted no %s cookie (%d Set-Cookie line(s))", dshName, len(names))
	}
	// MaxAge from the same Set-Cookie line, parsed, never printed.
	for _, l := range strings.Split(r.head, "\r\n") {
		if !strings.Contains(l, dshName+"=") || !strings.HasPrefix(strings.ToLower(l), "set-cookie:") {
			continue
		}
		for _, attr := range strings.Split(strings.TrimSpace(strings.SplitN(l, ":", 2)[1]), ";") {
			attr = strings.TrimSpace(strings.ToLower(attr))
			if v, ok := strings.CutPrefix(attr, "max-age="); ok {
				n, err := strconv.Atoi(v)
				if err != nil {
					t.Fatalf("planted MaxAge unparsable: %v", err)
				}
				return pair, n
			}
		}
	}
	t.Fatal("the planted cookie carries no MaxAge")
	return "", 0
}

// openLive dials a live shape (SSE / upgrade) through the production listener on
// the session cookie and waits until the UPSTREAM confirms it was reached.
func (e *t46Env) openLive(t *testing.T, path, cookie string, upgrade bool) *t46Raw {
	t.Helper()
	host := hostOf(t, e.proxyAddr)
	var extra []string
	if upgrade {
		extra = []string{"Connection: Upgrade", "Upgrade: websocket", "Sec-WebSocket-Version: 13", "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ=="}
	} else {
		extra = []string{"Accept: text/event-stream", "Connection: keep-alive"}
	}
	before := e.up.acc.Load()
	r := t46Send(t, e.proxyAddr, http.MethodGet, path, host, cookie, extra...)
	if code := r.readHead(t, t46WireWait); code != http.StatusOK && code != http.StatusSwitchingProtocols {
		t.Fatalf("%s through the real gate must be live, got %d", path, code)
	}
	for i := 0; i < 100 && e.up.acc.Load() <= before; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if e.up.acc.Load() <= before {
		t.Fatalf("%s never reached the upstream through the real proxy", path)
	}
	return r
}

// ---------------------------------------------------------------------------
// ① the deadline ends plain SSE and plain WS on BOTH ends, token untouched
// ---------------------------------------------------------------------------

func TestT46ShortLeaseExpiryEndsPlainSSEAndWSBothEndsOnTheProductionListener(t *testing.T) {
	e := newT46Env(t)
	rev := e.rev
	base := rev.LiveRegistrations()
	genBefore := rev.Snapshot().AuthGen

	_, mainCookie, mainExpiry := e.shortMainLease(t, authTokAlpha)
	src := e.iframeSrc(t, mainCookie)
	lease, dshExpiry := e.dshLease(t, src, authTokAlpha)

	// ⑤ the dsh lease inherits the MAIN lease's expiry 等值 (never a fresh 24 h).
	if !dshExpiry.Equal(mainExpiry) {
		t.Fatalf("dsh lease expiry %v != main lease expiry %v (inheritance broken)", dshExpiry, mainExpiry)
	}
	cookiePair, maxAge := e.firstNavigation(t, lease)
	if rem := time.Until(mainExpiry); maxAge <= 0 || time.Duration(maxAge)*time.Second > rem+2*time.Second {
		t.Fatalf("planted MaxAge %d is not the remaining lifetime (<= %v)", maxAge, rem)
	}
	// The bootstrap lease is one-shot: the credential-free cookie navigation must
	// answer 200 and plant NOTHING (no renewal, §2.5 第 2/6 条).
	fresh := e.openLive(t, "/", cookiePair, false)
	if got := len(fresh.setCookieNames(t)); got != 0 {
		t.Fatalf("an ordinary cookie navigation planted %d cookie(s) — the page must not renew itself", got)
	}
	if body := fresh.bodyAfterHead(t, 2*time.Second); !strings.Contains(body, t46FixtureMarker) {
		t.Fatal("the session did not serve the ORIGINAL fixture before the deadline")
	}
	fresh.close()
	// The liveness evidence: the seconds still ahead of the deadline at the
	// moment the live legs are opened. With a Content-Length-blind body read
	// this window collapsed to well under a second and the frame floor below
	// became a coin toss; it must stay in the seconds range.
	t.Logf("T46 liveness window before the streams open: %v of a %v lease", time.Until(mainExpiry).Truncate(time.Millisecond), t46ShortLeaseTTL)

	// The live shapes, opened on the session cookie.
	sse := e.openLive(t, t46SSEPath, cookiePair, false)
	ws := e.openLive(t, t46WSPath, cookiePair, true)
	upLive := e.up.liveConns()
	if len(upLive) < 2 {
		t.Fatalf("the upstream must hold both live legs, saw %d", len(upLive))
	}

	// The registrations the gate made for these two connections are expiring
	// ones: the ledger grew, no timer of them is a revoke, and the token has not
	// moved at all.
	if got := rev.LiveRegistrations(); got <= base {
		t.Fatalf("the two proxied connections must be in the ledger: live=%d base=%d", got, base)
	}
	statsBefore := rev.RegistryStats()

	// No rotation, no unregister, no traffic other than the streams themselves:
	// ONLY the server-side timer can end these connections.
	deadline := time.Until(mainExpiry) + t46EndSlack
	sseFrames := sse.pump(t, deadline)
	wsFrames := ws.pump(t, t46EndSlack)

	if sseFrames < t46LiveFloor || wsFrames < t46LiveFloor {
		t.Fatalf("both channels must have been LIVE first: sse=%d ws=%d frames (floor %d)", sseFrames, wsFrames, t46LiveFloor)
	}
	endAt := time.Unix(0, sse.endedAt.Load())
	if endAt.Before(mainExpiry.Add(-2 * time.Second)) {
		t.Fatalf("the SSE client socket ended %v BEFORE the lease deadline %v", mainExpiry.Sub(endAt), mainExpiry)
	}
	if time.Now().After(mainExpiry.Add(t46EndSlack)) {
		t.Fatalf("the SSE client socket never ended on the deadline (now %v deadline %v)", time.Now(), mainExpiry)
	}
	wsEnd := time.Unix(0, ws.endedAt.Load())
	if wsEnd.Before(mainExpiry.Add(-2 * time.Second)) {
		t.Fatalf("the WS client socket ended %v before the deadline", mainExpiry.Sub(wsEnd))
	}
	if time.Now().After(mainExpiry.Add(t46EndSlack)) {
		t.Fatalf("the WS client socket never ended on the deadline (now %v deadline %v)", time.Now(), mainExpiry)
	}

	// The UPSTREAM end of both legs fell too — the same teardown, observed on
	// the other side of the proxy, with no upstream-side close of its own.
	for _, uc := range upLive {
		for i := 0; i < 200 && !uc.ended(); i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if !uc.ended() {
			t.Fatalf("the upstream leg stayed open after the deadline (frames=%d)", uc.frames.Load())
		}
		if uc.frames.Load() < t46LiveFloor {
			t.Fatalf("the upstream leg never streamed (%d frame(s)) — the end would prove nothing", uc.frames.Load())
		}
		if by, _ := uc.endedBy.Load().(string); !strings.Contains(by, "write-error") {
			t.Fatalf("the upstream leg must end because the proxy closed it, ended=%q", by)
		}
	}

	// ④ expired, not revoked: the registry accounts the deadline on its own
	// counter, the generation never moved, and no traffic or rotation happened.
	stats := rev.RegistryStats()
	if grew := stats.Expired - statsBefore.Expired; grew < 2 {
		t.Fatalf("the deadline must be accounted as EXPIRED on both legs: expired %d -> %d", statsBefore.Expired, stats.Expired)
	}
	if rev.Snapshot().AuthGen != genBefore {
		t.Fatalf("a lease expiry must NOT bump authGen (§2.5 第 6 条): %d -> %d", genBefore, rev.Snapshot().AuthGen)
	}
	sse.close()
	ws.close()

	// ② the listener is the SAME socket and still accepting afterwards.
	if addr := e.proxyAddr; addr == "" {
		t.Fatal("no production listener address")
	}
	c, derr := net.Dial("tcp", e.proxyAddr)
	if derr != nil {
		t.Fatalf("the SAME production listener must still accept after the expiry: %v", derr)
	}
	_ = c.Close()
}

// ---------------------------------------------------------------------------
// ①/bridge a BRIDGE-SHAPED URL (mwbridge=1) is bound by the gate and dies on
// the same channel — NOT a claim about the muxBridge object, which app cannot
// build (see the header's T44-calibre note); the real byte-level bridge
// teardown is T43's in dsh_web.
// ---------------------------------------------------------------------------

func TestT46LeaseExpiryEndsTheGateBoundBridgeShapedRequest(t *testing.T) {
	e := newT46Env(t)
	rev := e.rev
	base := rev.LiveRegistrations()
	genBefore := rev.Snapshot().AuthGen

	_, mainCookie, mainExpiry := e.shortMainLease(t, authTokAlpha)
	lease, dshExpiry := e.dshLease(t, e.iframeSrc(t, mainCookie), authTokAlpha)
	if !dshExpiry.Equal(mainExpiry) {
		t.Fatalf("the bridge-shaped session's lease expiry %v must equal the main lease's %v", dshExpiry, mainExpiry)
	}
	cookiePair, _ := e.firstNavigation(t, lease)

	// The gate's bind happens above ServeHTTP's dispatch, so a `mwbridge=1` URL
	// is bound at the lease expiry exactly like a plain one. The dispatch
	// condition at proxy.go:468 is then EVALUATED and NOT taken — p.bridge is nil
	// on a zero-value Handle — so the request is served by the generic
	// ReverseProxy: the upstream seeing /api/remote.mux below is precisely that
	// fact, and nothing here exercises the real muxBridge (T43's, in dsh_web).
	br := e.openLive(t, t46BridgePath, cookiePair, true)
	if !e.up.saw("/api/remote.mux") {
		t.Fatal("the mwbridge=1 URL never reached the upstream through the production gate")
	}
	var upBr *t46UpConn
	for _, uc := range e.up.liveConns() {
		upBr = uc
	}
	if upBr == nil {
		t.Fatal("the bridge upstream leg must be live")
	}
	liveAtBind := rev.LiveRegistrations()
	if liveAtBind <= base {
		t.Fatalf("the mwbridge=1 connection must sit in the ledger: live=%d base=%d", liveAtBind, base)
	}
	statsBefore := rev.RegistryStats()

	frames := br.pump(t, time.Until(mainExpiry)+t46EndSlack)
	if frames < t46LiveFloor {
		t.Fatalf("the bridge downlink must be live before it can end: %d frame(s)", frames)
	}
	endAt := time.Unix(0, br.endedAt.Load())
	if endAt.Before(mainExpiry.Add(-2*time.Second)) || time.Now().After(mainExpiry.Add(t46EndSlack)) {
		t.Fatalf("the bridge downlink did not end on the deadline (ended %v deadline %v)", endAt, mainExpiry)
	}
	for i := 0; i < 200 && !upBr.ended(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !upBr.ended() {
		t.Fatalf("the bridge upstream leg stayed open after the deadline")
	}
	// The registration left the ledger through the EXPIRY counter, and the
	// generation is untouched (④: expired ≠ revoked).
	if stats := rev.RegistryStats(); stats.Expired-statsBefore.Expired < 1 {
		t.Fatalf("the bridge registration must expire, not be revoked: expired %d -> %d", statsBefore.Expired, stats.Expired)
	}
	if rev.Snapshot().AuthGen != genBefore {
		t.Fatalf("authGen moved on an expiry: %d -> %d", genBefore, rev.Snapshot().AuthGen)
	}
	br.close()
}

// ---------------------------------------------------------------------------
// ③④ no self-renewal, re-login recovery on the SAME listener, no 2nd process
// ---------------------------------------------------------------------------

func TestT46ExpiryEndsTheSessionAndReLoginRestoresTheOriginalFixtureOnTheSameListener(t *testing.T) {
	birth := t46ListenerCount.Load()
	kidsBefore := t44ChildPIDs(t)
	e := newT46Env(t)
	rev := e.rev
	genBefore := rev.Snapshot().AuthGen
	liveBase := rev.LiveRegistrations()

	_, mainCookie, mainExpiry := e.shortMainLease(t, authTokAlpha)
	src := e.iframeSrc(t, mainCookie)
	lease, _ := e.dshLease(t, src, authTokAlpha)
	cookiePair, _ := e.firstNavigation(t, lease)
	prodAddrBefore := e.proxyAddr

	before := e.openLive(t, "/", cookiePair, false)
	fixtureBefore := before.bodyAfterHead(t, 2*time.Second)
	before.close()
	if !strings.Contains(fixtureBefore, t46FixtureMarker) {
		t.Fatal("the session did not serve the original fixture before the deadline")
	}

	// Wait out the deadline with NO rotation and NO traffic of its own.
	time.Sleep(time.Until(mainExpiry) + 600*time.Millisecond)

	// ③ no automatic renewal: the expired lease replays 401 with NOTHING planted.
	// The one-shot query credential is gone as well — the same 401 shape.
	expired := e.t46Get(t, "/", cookiePair)
	code := expired.readHead(t, t46WireWait)
	sc := len(expired.setCookieNames(t))
	expired.close()
	if code != http.StatusUnauthorized {
		t.Fatalf("the expired lease must be refused at the real gate, got %d", code)
	}
	if sc != 0 {
		t.Fatalf("an expired navigation planted %d Set-Cookie(s) — no renewal is allowed", sc)
	}
	staleQuery := e.t46Get(t, "/?"+authq.LeaseQueryParam+"="+url.QueryEscape(lease), "")
	qc := staleQuery.readHead(t, t46WireWait)
	qsc := len(staleQuery.setCookieNames(t))
	staleQuery.close()
	if qc == http.StatusOK || qc == http.StatusFound {
		t.Fatalf("the replayed one-shot lease must not re-establish a session, got %d", qc)
	}
	if qsc != 0 {
		t.Fatalf("the replayed one-shot lease planted %d Set-Cookie(s)", qsc)
	}

	// ③ RE-LOGIN: POST /login mints a NEW main lease through the production
	// handler; reloading the iframe then mints a fresh dsh lease whose deadline
	// is strictly later than the expired one.
	loginCookie := e.login(t, authTokAlpha)
	src2 := e.iframeSrc(t, loginCookie)
	lease2, expiry2 := e.dshLease(t, src2, authTokAlpha)
	if !expiry2.After(mainExpiry) {
		t.Fatalf("the re-minted lease must carry a NEW later deadline: %v vs %v", expiry2, mainExpiry)
	}
	if srcHostPort(t, src2) != prodAddrBefore {
		t.Fatalf("re-login moved the iframe off its production listener: %s vs %s", srcHostPort(t, src2), prodAddrBefore)
	}
	cookiePair2, _ := e.firstNavigation(t, lease2)
	after := e.openLive(t, "/", cookiePair2, false)
	fixtureAfter := after.bodyAfterHead(t, 2*time.Second)
	after.close()
	if fixtureAfter != fixtureBefore {
		t.Fatalf("the restored session served different bytes (len=%d want=%d)", len(fixtureAfter), len(fixtureBefore))
	}
	if !strings.Contains(fixtureAfter, t46FixtureMarker) {
		t.Fatal("the restored session is not the ORIGINAL fixture session")
	}

	// ② / ③ the SAME listener and instance serve the recovery: same socket, same
	// blob, one running record, and no second process was introduced anywhere in
	// the round (difference of two snapshots, T33 修法).
	if e.proxyAddr != prodAddrBefore {
		t.Fatalf("the production listener addr changed across the expiry: %s -> %s", prodAddrBefore, e.proxyAddr)
	}
	if got := t46ListenerCount.Load(); got != birth+3 {
		t.Fatalf("listener ceiling breached: birth=%d now=%d want +3 (front+upstream+ProxyStarter): no rebuilt listener may masquerade as retention", birth, got)
	}
	kidsAfter := t44ChildPIDs(t)
	if spawned := t44NewPIDs(kidsBefore, kidsAfter); len(spawned) != 0 {
		t.Fatalf("the recovery introduced %d new process(es) %v (was %v): no second dsh may be brought up", len(spawned), spawned, kidsBefore)
	}
	id := readT46Identity(t, e.srv)
	if id.proxyHost+":"+id.proxyPort != prodAddrBefore {
		t.Fatalf("the blob no longer names the production listener: %s:%s vs %s", id.proxyHost, id.proxyPort, prodAddrBefore)
	}
	list, err := e.srv.instanceMgr.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != t46InstanceID || list[0].Status != "running" {
		t.Fatalf("the instance list changed: %d record(s)", len(list))
	}
	t.Logf("T46 identity across expiry+re-login: %s (PID is the test process itself)", id.line())

	// The whole round used no rotation at all, so the generation never moved,
	// and every connection the round opened has left the ledger — no residue.
	if rev.Snapshot().AuthGen != genBefore {
		t.Fatalf("the expiry round must not bump authGen: %d -> %d", genBefore, rev.Snapshot().AuthGen)
	}
	if got := rev.LiveRegistrations(); got != liveBase {
		// The proxied handlers unregister when their request returns, so give
		// the last one a bounded moment before calling it residue.
		waitRemoteLedger(t, 3*time.Second, "the ledger back to its baseline", func() bool {
			return rev.LiveRegistrations() == liveBase
		})
	}
}

// t46Get is a plain GET with an optional cookie, headers-only semantics.
func (e *t46Env) t46Get(t *testing.T, pathWithQuery, cookie string) *t46Raw {
	t.Helper()
	return t46Send(t, e.proxyAddr, http.MethodGet, pathWithQuery, hostOf(t, e.proxyAddr), cookie, "Accept: text/html")
}

// login drives the production POST /login and returns the NEW main-lease cookie
// pair it planted (the master token itself is never echoed back).
func (e *t46Env) login(t *testing.T, master string) string {
	t.Helper()
	host := hostOf(t, e.frontAddr)
	body := "token=" + url.QueryEscape(master) + "&next=/"
	c, err := net.Dial("tcp", e.frontAddr)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "POST /login HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", host, host, len(body), body)
	if _, err := c.Write([]byte(b.String())); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	r := &t46Raw{c: c}
	defer r.close()
	code := r.readHead(t, t46WireWait)
	if code != http.StatusFound {
		t.Fatalf("POST /login with the current token must 302, got %d", code)
	}
	r.bodyAfterHead(t, time.Second)
	names := r.setCookieNames(t)
	mainName, err := authn.CookieName(authn.PurposeMain, e.srv.DaemonInstanceID())
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range names {
		if strings.HasPrefix(kv, mainName+"=") {
			return kv
		}
	}
	t.Fatalf("POST /login planted no main lease (%d Set-Cookie line(s))", len(names))
	return ""
}

// ---------------------------------------------------------------------------
// ④ expired and revoked stay distinguishable (T26 dual-phase precedent)
// ---------------------------------------------------------------------------

func TestT46ExpiredAndRevokedPhasesAreDistinguishable(t *testing.T) {
	e := newT46Env(t)
	rev := e.rev

	// PHASE 1 — EXPIRED: nothing is rotated, the deadline does the work.
	_, mainCookie, mainExpiry := e.shortMainLease(t, authTokAlpha)
	genBefore := rev.Snapshot().AuthGen
	lease, _ := e.dshLease(t, e.iframeSrc(t, mainCookie), authTokAlpha)
	cookiePair, _ := e.firstNavigation(t, lease)
	r1 := e.openLive(t, t46SSEPath, cookiePair, false)
	stats0 := rev.RegistryStats()
	if f := r1.pump(t, time.Until(mainExpiry)+t46EndSlack); f < t46LiveFloor {
		t.Fatalf("the expired-phase stream must be live first: %d frame(s)", f)
	}
	r1.close()
	stats1 := rev.RegistryStats()
	if stats1.Expired == stats0.Expired {
		t.Fatal("phase 1 must be accounted as EXPIRED")
	}
	if rev.Snapshot().AuthGen != genBefore {
		t.Fatalf("phase 1 moved authGen — an expiry is not a revocation: %d -> %d", genBefore, rev.Snapshot().AuthGen)
	}

	// PHASE 2 — REVOKED: a live lease, then a real rotation. The registry
	// accounts it on Published only, the generation bumps, and the SAME lease is
	// refused for its signature no longer matching — a different failure with a
	// different cause, never read as the phase-1 expiry.
	e.rotate(t, authTokBravo)
	genRotated := rev.Snapshot().AuthGen
	if genRotated == genBefore {
		t.Fatal("the rotation must bump authGen")
	}
	stats2 := rev.RegistryStats()
	_, liveMainCookie, _ := e.shortMainLease(t, authTokBravo)
	lease2, exp2 := e.dshLease(t, e.iframeSrc(t, liveMainCookie), authTokBravo)
	cookiePair2, _ := e.firstNavigation(t, lease2)
	r2 := e.openLive(t, t46SSEPath, cookiePair2, false)
	if code := r2.readHead(t, t46WireWait); code != http.StatusOK {
		t.Fatalf("phase 2 must start live, got %d", code)
	}
	e.rotate(t, authTokCharlie)
	// The revoked leg falls immediately — long before its own inherited deadline,
	// which is the observable difference from phase 1.
	r2.pump(t, t46EndSlack)
	if r2.endedAt.Load() == 0 {
		t.Fatalf("the revoked-phase stream never ended")
	}
	if at := time.Unix(0, r2.endedAt.Load()); at.After(exp2.Add(-2 * time.Second)) {
		t.Fatalf("the revoked leg ended at %v, i.e. on its OWN deadline %v rather than on the rotation", at, exp2)
	}
	r2.close()
	stats3 := rev.RegistryStats()
	if stats3.Expired != stats2.Expired {
		t.Fatalf("phase 2 must NOT be accounted as EXPIRED: %d -> %d", stats2.Expired, stats3.Expired)
	}
	if stats3.Published <= stats2.Published {
		t.Fatalf("the revocation must publish its fan-out: published %d -> %d", stats2.Published, stats3.Published)
	}
	// And the two refusals are distinguishable on the wire: the expired lease of
	// phase 1 still 401s for its OWN expiry after the rotation, and the legacy
	// master-token cookie never authenticates at all (§5.F 第 5 条).
	expiredAgain := e.t46Get(t, "/", cookiePair)
	if c := expiredAgain.readHead(t, t46WireWait); c != http.StatusUnauthorized {
		t.Fatalf("the phase-1 expired lease must stay refused, got %d", c)
	}
	expiredAgain.close()
	legacy := e.t46Get(t, "/", "mw_token="+url.QueryEscape(authTokCharlie))
	if c := legacy.readHead(t, t46WireWait); c != http.StatusUnauthorized {
		t.Fatalf("the legacy mw_token cookie must never authenticate, got %d", c)
	}
	legacy.close()
}

// rotate is the `set-auth` button: a real rotation through the SAME centre the
// gate reads, bumping authGen and revoking the previous generation.
func (e *t46Env) rotate(t *testing.T, tok string) {
	t.Helper()
	// T12a: this fixture's loader is the in-memory authority stand-in
	// (e.loader), not a token file — the rotation is stored there; no
	// legacy global auth.json is involved any more.
	e.loader.Store(tok)
	if res := e.srv.AuthnCenter().Refresh(e.srv.tokenLoader()); !res.Bumped {
		t.Fatalf("the rotation must bump authGen: ok=%v gen=%d", res.OK, res.Gen)
	}
}

// ---------------------------------------------------------------------------
// ② identity across the expiry (instance ID / PID / port / listener unchanged)
// ---------------------------------------------------------------------------

type t46Identity struct {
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

func (i t46Identity) line() string {
	d := i.daemonID
	if len(d) > 12 {
		d = d[:12] + "…"
	}
	return fmt.Sprintf("daemonID=%s pid=%d id=%s status=%s upstream=%s:%s proxy=%s:%s worktree=%s",
		d, i.pid, i.instID, i.status, i.host, i.port, i.proxyHost, i.proxyPort, i.worktree)
}

func readT46Identity(t *testing.T, srv *Server) t46Identity {
	t.Helper()
	inst, err := srv.instanceMgr.Get(t46InstanceID)
	if err != nil {
		t.Fatalf("instance record: %v", err)
	}
	var b dsh_web.Blob
	if err := json.Unmarshal(inst.KindBlob, &b); err != nil {
		t.Fatalf("kind blob: %v", err)
	}
	return t46Identity{
		daemonID: srv.DaemonInstanceID(),
		// PID is the process the in-process mock upstream lives in — the test
		// process itself (AGENTS §4); the acceptance proves the ORIGINAL instance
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

func TestT46IdentityIsUnchangedAcrossTheExpiry(t *testing.T) {
	e := newT46Env(t)
	before := readT46Identity(t, e.srv)
	genBefore := e.rev.Snapshot().AuthGen

	_, mainCookie, mainExpiry := e.shortMainLease(t, authTokAlpha)
	lease, _ := e.dshLease(t, e.iframeSrc(t, mainCookie), authTokAlpha)
	cookiePair, _ := e.firstNavigation(t, lease)
	r := e.openLive(t, t46SSEPath, cookiePair, false)
	if f := r.pump(t, time.Until(mainExpiry)+t46EndSlack); f < t46LiveFloor {
		t.Fatalf("the stream must be live across the identity read: %d frame(s)", f)
	}
	r.close()

	after := readT46Identity(t, e.srv)
	t.Logf("T46 identity BEFORE: %s", before.line())
	t.Logf("T46 identity AFTER:  %s", after.line())
	if after != before {
		t.Fatalf("the instance identity moved across the expiry:\n before: %s\n  after: %s", before.line(), after.line())
	}
	if after.worktree == "" || after.proxyPort == "" || after.daemonID == "" {
		t.Fatalf("identity fields must come from real sources: %s", after.line())
	}
	if e.rev.Snapshot().AuthGen != genBefore {
		t.Fatalf("authGen must be unchanged across an expiry: %d -> %d", genBefore, e.rev.Snapshot().AuthGen)
	}
}

// ---------------------------------------------------------------------------
// AST guard: real TCP, no recorder, no process control
// ---------------------------------------------------------------------------

func TestT46SuiteUsesRealTCPNoRecorderNoProcessControl(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, t46SuiteFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", t46SuiteFile, err)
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
		t.Fatalf("httptest.NewRecorder is forbidden in %s: %d site(s)", t46SuiteFile, recorder)
	}
	if spawns != 0 {
		t.Fatalf("%s spawns or stops a process at %d site(s)", t46SuiteFile, spawns)
	}
	if lifecycle != 0 {
		t.Fatalf("%s touches a shutdown/delete at %d site(s)", t46SuiteFile, lifecycle)
	}
	if listens < 2 {
		t.Fatalf("%s lost its real TCP sockets (%d net.Listen site(s))", t46SuiteFile, listens)
	}
	t.Logf("%s: %d real net.Listen site(s), 0 recorder, 0 process control", t46SuiteFile, listens)
}
