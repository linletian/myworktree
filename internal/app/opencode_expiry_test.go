package app

// T26 — opencode cookie 到期与原实例恢复集成验收 (TASK.md T26, PLAN §2.3,
// §2.5 第 6 条, §5.F.4).
//
// The same production-shaped stack as T33, but the client credential is the
// browser COOKIE session instead of an explicit master token, and nothing is
// rotated to end a session:
//
//	raw client socket → real front http.Server (NON-loopback) → Server.withAuth
//	(the cookie branch: VerifyLease → AuthContext{expiry} → RegisterExpiring →
//	the registry's ONE real timer) → /__opencode/ → opencode_web.ProxyHandler
//	(T32/T27) → REAL mock opencode upstream on its own single TCP listener.
//
// What is proven, in the order the T26 card asks for it:
//
//	① expiry, both ends — a genuinely short main lease minted through the
//	   production primitive (authn.IssueLease, second precision, TTL 3 s so the
//	   armed deadline lands (2 s, 3 s] ahead) lets an SSE channel and a real 101
//	   upgrade tunnel run, and the registry's own timer ends BOTH of them on the
//	   client side AND on the upstream side with nothing closed by this test.
//	② no auto renewal — after the deadline the SAME cookie is refused (401 to an
//	   API/SSE client, 302 /login to a browser navigation) and no Set-Cookie
//	   appears on any of those answers: the expired session never re-mints
//	   itself, every replay after the deadline stays refused.
//	③ recovery — a NEW POST /login (the production login path, same master
//	   token) mints a NEW lease; on it new channels come up and read the
//	   ORIGINAL fixture session byte-for-byte, from the SAME single upstream.
//	④ identity — instance ID, PID, upstream host:port and worktree are read
//	   before the expiry and re-read after the recovery: the same values. The
//	   mock upstream never went away, and the round introduced no child process
//	   (delta judgement, the T33 F3 correction) and no second upstream listener.
//	⑤ reasons apart — the revoked baseline (a token rotation, authGen bumps) and
//	   the expired increment (no rotation, the deadline fires) are told apart by
//	   the authoritative reason read through app.AuthTerminalReason plus the
//	   ledger's own Expired/Published counters: an expiry never borrows revoked
//	   (§2.5 第 6 条) and never bumps authGen (T19 禁止项, T26 禁止项).
//	⑥ the upstream credential plane never moved: every Authorization the upstream
//	   ever saw is the instance credential, and no mw_ Cookie ever reaches it.
//
// Deliberately NOT claimed (T26 禁止项): nothing about a real Agent task
// surviving the teardown — that is T83. PID here is the test process itself,
// because the "opencode process" is an in-process mock (AGENTS.md §4).
//
// Tokens and leases never appear in a failure message: comparisons report
// lengths, booleans, generations and reasons only (§2.2 第 8 条). Every
// credential below is synthetic and no auth.json is read or written: authLoader
// is injected (§8).

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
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
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/store"
)

const (
	// t26UpstreamSecret is the opencode-web INSTANCE credential (the Server's resolved opencodeAuthToken since T12a)
	// that ProxyHandler injects as the upstream Basic Auth password. It is a
	// different secret from the client master token, so the two credential planes
	// cannot be confused by a passing test (§2.3 第 2 条).
	t26UpstreamSecret = "t26-opencode-instance-credential"
	// t26MasterToken is the client-side master token the gate compares and the
	// lease is signed with. It NEVER changes in the expiry test: the whole point
	// is that the session ends while the token stays the same.
	t26MasterToken = "t26-master-token-alpha"
	t26RotatedTok  = "t26-master-token-bravo"

	t26InstanceID    = "t26-inst-1"
	t26FixturePath   = "/session"
	t26FixtureMarker = "t26-original-fixture-session"
	t26SuiteFile     = "opencode_expiry_test.go"

	// t26LeaseTTL is the short lease of the acceptance. authn stamps expiry at
	// whole-second precision (wholeSecond floors), so a 3 s TTL yields a real
	// absolute deadline strictly inside (2 s, 3 s]: long enough to bring two live
	// channels up and short enough that the registry's single armed timer bites
	// within three seconds. This is the lease-clock analogue of T27's 300 ms
	// RegisterExpiring arm, driven through the production mint primitive.
	t26LeaseTTL = 3 * time.Second

	// t26ChannelDeadline bounds every wait for a channel to end: the lease
	// deadline is at most 3 s away, so a live channel must be gone well inside it.
	t26ChannelDeadline = 6 * time.Second

	t26AcceptMagic = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

// t26FixtureSession is the ORIGINAL session record the upstream holds. Written
// once and never rewritten, so any byte difference served after the expiry
// would mean the caller is looking at a different upstream, i.e. a second
// instance.
var t26FixtureSession = []byte(`{"id":"ses_t26","title":"` + t26FixtureMarker + `","turns":3,"body":"t26-fixture-payload"}`)

// t26UpstreamCount counts every mock upstream listener this suite ever
// constructs; the acceptance is about the ORIGINAL instance surviving, so the
// delta across a round must stay 0.
var t26UpstreamCount atomic.Int32

// ---------------------------------------------------------------------------
// the single real mock upstream
// ---------------------------------------------------------------------------

type t26Upstream struct {
	t       *testing.T
	ln      net.Listener
	addr    string
	accepts atomic.Int32
	streams atomic.Int32 // streaming connections still live on the upstream side

	mu       sync.Mutex
	auths    []string
	cookies  []string
	targets  []string
	teardown []string
}

// startT26Upstream is net.Listen site #1: the mock opencode server on its own
// real TCP listener.
func startT26Upstream(t *testing.T) *t26Upstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &t26Upstream{t: t, ln: ln, addr: ln.Addr().String()}
	t26UpstreamCount.Add(1)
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

func (u *t26Upstream) serve(c net.Conn) {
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
	target := ""
	if f := strings.Fields(line); len(f) > 1 {
		target = f[1]
	}
	// issue159 (cc3a11b) drift alignment (T12a round, per lead): since
	// cc3a11b the proxy carries the default directory for directory-less
	// API GETs on the x-opencode-directory HEADER, not on the legacy plain
	// ?directory= query. The mock folds that header value into the recorded
	// target so the fixture's "upstream saw the configured worktree"
	// assertion observes the channel the PROXY actually uses. Observation
	// only — no product behaviour changes here.
	if d := h.Get("X-Opencode-Directory"); d != "" {
		target += "?x-opencode-directory=" + d
	}
	u.mu.Lock()
	u.auths = append(u.auths, h.Get("Authorization"))
	u.cookies = append(u.cookies, h.Get("Cookie"))
	u.targets = append(u.targets, target)
	u.mu.Unlock()

	if h.Get("Upgrade") != "" && strings.Contains(strings.ToLower(h.Get("Connection")), "upgrade") {
		acc := ""
		if k := h.Get("Sec-WebSocket-Key"); k != "" {
			sum := sha1.Sum([]byte(k + t26AcceptMagic))
			acc = base64.StdEncoding.EncodeToString(sum[:])
		}
		fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: %s\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", h.Get("Upgrade"), acc)
		u.pump(c, false)
		return
	}
	if strings.Contains(h.Get("Accept"), "text/event-stream") || strings.HasPrefix(target, "/event") {
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-store\r\nTransfer-Encoding: chunked\r\n\r\n")
		u.pump(c, true)
		return
	}
	if strings.HasPrefix(target, "/session") {
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(t26FixtureSession), t26FixtureSession)
		return
	}
	body := `{"ok":true}`
	fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
}

// pump holds a streaming connection open until one side goes away and records
// HOW it died: that record plus the stream counter release is the upstream-side
// half of the double-ended teardown evidence.
func (u *t26Upstream) pump(c net.Conn, chunked bool) {
	u.streams.Add(1)
	defer u.streams.Add(-1)
	var rd sync.WaitGroup
	rd.Add(1)
	go func() {
		defer rd.Done()
		b := make([]byte, 4096)
		for {
			if _, err := c.Read(b); err != nil {
				u.record("read: " + err.Error())
				return
			}
		}
	}()
	for i := 0; ; i++ {
		frame := fmt.Sprintf("data: tick-%d\n\n", i)
		if chunked {
			frame = fmt.Sprintf("%x\r\n%s\r\n", len(frame), frame)
		}
		if _, err := io.WriteString(c, frame); err != nil {
			u.record("write: " + err.Error())
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = c.Close()
	rd.Wait()
	u.record("stream loop ended")
}

func (u *t26Upstream) record(s string) {
	u.mu.Lock()
	u.teardown = append(u.teardown, s)
	u.mu.Unlock()
}

func (u *t26Upstream) snapshot() (auths, cookies, targets, teardown []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.auths...), append([]string(nil), u.cookies...),
		append([]string(nil), u.targets...), append([]string(nil), u.teardown...)
}

// t26DirHeaderEsc mirrors the proxy's SDK wire spelling for the
// x-opencode-directory header value (QueryEscape + "%20" fix ==
// encodeURIComponent; issue159/cc3a11b moved this off the plain ?directory=
// query — the fixtures assert the header channel).
func t26DirHeaderEsc(wt string) string {
	return strings.ReplaceAll(url.QueryEscape(wt), "+", "%20")
}

func t26BasicFor(secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("opencode:"+secret))
}

// ---------------------------------------------------------------------------
// real sockets: the remote front (net.Listen site #2) and raw clients
// ---------------------------------------------------------------------------

// t26RemoteListener binds a real TCP listener on a NON-loopback IPv4 of this
// host: withAuth answers its gate only for non-loopback peers, so a
// loopback-bound front would make every 401/302 assertion vacuous.
func t26RemoteListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skipf("no interface list, cannot build a non-loopback remote front: %v", err)
	}
	var tried []string
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() == nil || ipn.IP.IsLoopback() {
			continue
		}
		ip := ipn.IP.String()
		tried = append(tried, ip)
		ln, err := net.Listen("tcp", net.JoinHostPort(ip, "0"))
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = ln.Close() })
		return ln, ip
	}
	t.Skipf("no bindable non-loopback IPv4 (tried %d candidate(s)); the remote gate cannot be reached over loopback", len(tried))
	return nil, ""
}

type t26Raw struct {
	c    net.Conn
	head string
}

// t26Dial writes a raw HTTP/1.1 request over a real socket. cookie is the
// Cookie header value ("" for none); extra carries further literal headers.
// No ResponseRecorder is used anywhere in this suite, so an Upgrade or a
// stalled write behaves exactly as in production (T30 §方法学).
func t26Dial(t *testing.T, addr, method, path, accept, host, cookie string, extra ...string) *t26Raw {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: %s\r\n", method, path, host)
	if accept != "" {
		fmt.Fprintf(&b, "Accept: %s\r\n", accept)
	}
	fmt.Fprintf(&b, "Origin: http://%s\r\n", host)
	if cookie != "" {
		fmt.Fprintf(&b, "Cookie: %s\r\n", cookie)
	}
	for _, x := range extra {
		b.WriteString(x + "\r\n")
	}
	b.WriteString("\r\n")
	if _, err := c.Write([]byte(b.String())); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return &t26Raw{c: c}
}

func (r *t26Raw) readSome(t *testing.T, within time.Duration) string {
	t.Helper()
	buf := make([]byte, 4096)
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		r.c.SetReadDeadline(deadline)
		n, err := r.c.Read(buf)
		r.head += string(buf[:n])
		if err != nil && !isTimeout(err) {
			break
		}
		if strings.Contains(r.head, "\r\n\r\n") {
			break
		}
	}
	return r.head
}

func (r *t26Raw) readHeadStatus(t *testing.T) int {
	t.Helper()
	// A head that is already complete is parsed straight off the buffer:
	// reading more here would park for the full channel deadline on a response
	// that is already fully in hand (a 401/302 answer whose body the caller has
	// drained). This fast path is deliberately NOT in readSome/openStream/
	// openUpgrade, which must keep waiting for their first live frame.
	head := r.head
	if !strings.Contains(head, "\r\n\r\n") {
		head = r.readSome(t, t26ChannelDeadline)
	}
	line := head
	if i := strings.Index(head, "\r\n"); i >= 0 {
		line = head[:i]
	}
	f := strings.Fields(line)
	if len(f) < 2 {
		t.Fatalf("no status line on the wire, got %q", head)
	}
	code, err := strconv.Atoi(f[1])
	if err != nil {
		t.Fatalf("unparsable status %q: %v", f[1], err)
	}
	return code
}

// readAll drains to EOF or the deadline: the shape a Content-Length JSON answer
// takes on a Connection: close request.
func (r *t26Raw) readAll(t *testing.T, within time.Duration) string {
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

// ended reads until the socket reports a real end; a merely expired deadline
// means the channel is still OPEN, which is what the caller asserts against.
func (r *t26Raw) ended(t *testing.T, label string, within time.Duration) {
	t.Helper()
	buf := make([]byte, 4096)
	deadline := time.Now().Add(within)
	var drained int
	for time.Now().Before(deadline) {
		r.c.SetReadDeadline(deadline)
		n, err := r.c.Read(buf)
		drained += n
		if err == nil {
			continue
		}
		if isTimeout(err) {
			t.Fatalf("%s: channel still open after the authority decision (%d bytes drained)", label, drained)
		}
		t.Logf("%s: channel ended with %v after %d bytes", label, err, drained)
		return
	}
	t.Fatalf("%s: channel never ended within %v (%d bytes drained)", label, within, drained)
}

func t26Close(t *testing.T, r *t26Raw) {
	t.Helper()
	_ = r.c.Close()
}

// t26SetCookies returns every Set-Cookie header of a response head, verbatim.
func t26SetCookies(head string) []string {
	var out []string
	for _, l := range strings.Split(head, "\r\n") {
		if len(l) >= 11 && strings.EqualFold(l[:11], "Set-Cookie:") {
			out = append(out, strings.TrimSpace(l[11:]))
		}
	}
	return out
}

// t26CookieValue picks the lease value out of a Set-Cookie header list for the
// given cookie name, and reports its Max-Age and whether HttpOnly is present.
func t26CookieValue(setCookies []string, name string) (value string, maxAge int, httpOnly, ok bool) {
	maxAge = -2
	for _, sc := range setCookies {
		parts := strings.Split(sc, ";")
		kv := strings.SplitN(strings.TrimSpace(parts[0]), "=", 2)
		if len(kv) != 2 || kv[0] != name {
			continue
		}
		value, ok, httpOnly = kv[1], true, false
		for _, at := range parts[1:] {
			at = strings.TrimSpace(at)
			if len(at) >= 8 && strings.EqualFold(at[:8], "Max-Age=") {
				maxAge, _ = strconv.Atoi(at[8:])
			}
			if strings.EqualFold(at, "HttpOnly") {
				httpOnly = true
			}
		}
	}
	return value, maxAge, httpOnly, ok
}

func t26WaitFor(t *testing.T, within time.Duration, what string, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// ---------------------------------------------------------------------------
// the harness
// ---------------------------------------------------------------------------

// t26Observation is ONE authoritative terminal reason read off the bound request
// when that request unwound, tagged with the CHANNEL path it belongs to: the
// harness counts per channel, so "both channels ended as expired" is a count of
// two distinct paths and never a set eyeballed for any single hit.
type t26Observation struct {
	path   string
	reason string
}

func (o t26Observation) String() string { return o.reason + "@" + o.path }

// t26Observer is a PASS-THROUGH wrapper, not a recorder: it hands the very
// ResponseWriter and request to the production mux and reads the authoritative
// terminal reason off that same bound request. It buffers nothing and owns no
// channel of its own — the reason it reports is the ledger's, read through the
// production accessor.
//
// The capture is a DEFER installed BEFORE next.ServeHTTP, not a statement after
// it: net/http aborts a broken copy with panic(http.ErrAbortHandler), and a
// post-call statement is skipped on that path, which would silently lose the
// channel's reason and leave the observation set short (one record instead of
// two, or empty). The defer runs on the panic path too, so every channel that
// reached the proxy contributes exactly one record.
type t26Observer struct {
	next http.Handler
	mu   sync.Mutex
	seen []t26Observation
}

func (o *t26Observer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if reason, terminated := AuthTerminalReason(r); terminated {
			o.mu.Lock()
			o.seen = append(o.seen, t26Observation{path: r.URL.Path, reason: reason.String()})
			o.mu.Unlock()
		}
	}()
	o.next.ServeHTTP(w, r)
}

func (o *t26Observer) taken() []t26Observation {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]t26Observation(nil), o.seen...)
}

// mark returns the observation watermark, so a phase counts only what came after
// it and never borrows the other phase's records.
func (o *t26Observer) mark() int { return len(o.taken()) }

type t26Env struct {
	t     *testing.T
	srv   *Server
	up    *t26Upstream
	front *http.Server
	obs   *t26Observer
	addr  string
	host  string
	// leaseName is mw_main_<daemonID>_lease, resolved through authn.CookieName.
	leaseName string
	// leaseExpiry is the absolute deadline of the lease last minted by this
	// harness, so a phase can state that its own action happened INSIDE the
	// lease and is therefore attributable to that action and not to ②.
	leaseExpiry   time.Time
	upstreamBirth int32
}

// newT26Env assembles the production mount on real sockets with the master
// token held CONSTANT by the injected loader: the session must end because its
// lease expired, not because anybody rotated a credential.
func newT26Env(t *testing.T, loader func() (string, error)) *t26Env {
	t.Helper()
	up := startT26Upstream(t)
	host, port, err := net.SplitHostPort(up.addr)
	if err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	blob, err := json.Marshal(opencode_web.Blob{Host: host, Port: port, WorktreeAbs: wt, IframeURL: "/__opencode/" + t26InstanceID + "/"})
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := newIsolatedTestServer(t, store.State{
		Instances: []store.ManagedInstance{{
			ID: t26InstanceID, Kind: "opencode-web", Status: "running", KindBlob: blob, Name: "t26",
		}},
	})
	srv.opencodeAuthToken = t26UpstreamSecret
	srv.ocScope = opencode_web.NewScopeTracker()
	srv.daemonID = testDaemonInstanceID(t)
	srv.authRev = authn.New()
	srv.authLoader = loader
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline auth initialise: ok=%v initialized=%v", res.OK, res.Initialized)
	}
	name, err := authn.CookieName(authn.PurposeMain, srv.daemonID)
	if err != nil {
		t.Fatalf("main lease cookie name: %v", err)
	}

	// The production mount step: installs the T32 bridge and /__opencode/.
	srv.registerAPIs(srv.mux)
	t.Cleanup(func() { opencode_web.SetAuthBridge(nil) })

	obs := &t26Observer{next: srv.mux}
	ln, _ := t26RemoteListener(t)
	e := &t26Env{t: t, srv: srv, up: up, addr: ln.Addr().String(), leaseName: name, upstreamBirth: t26UpstreamCount.Load()}
	e.host = e.addr
	front := &http.Server{Handler: srv.withAuth(obs)}
	e.front = front
	e.obs = obs
	go func() { _ = front.Serve(ln) }()
	t.Cleanup(func() { _ = front.Close() })
	for i := 0; i < 100; i++ {
		c, err := net.Dial("tcp", e.addr)
		if err == nil {
			_ = c.Close()
			return e
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("front listener never came up on %s", e.addr)
	return nil
}

func newT26EnvStable(t *testing.T) *t26Env {
	return newT26Env(t, func() (string, error) { return t26MasterToken, nil })
}

// mintShortLease seals a REAL short main lease through the production mint
// primitive and hands back the cookie header value to plant. Only the TTL
// differs from what POST /login mints (24 h): a browser cannot ask for a
// shorter lease, and this acceptance is precisely about a real short deadline.
func (e *t26Env) mintShortLease(t *testing.T, masterToken string) string {
	t.Helper()
	lease, err := authn.IssueLease(masterToken, authn.PurposeMain, e.srv.daemonID, t26LeaseTTL, nil)
	if err != nil {
		t.Fatalf("mint short main lease: %v", err)
	}
	claims, err := authn.VerifyLease(masterToken, lease, authn.PurposeMain, e.srv.daemonID, nil)
	if err != nil {
		t.Fatalf("the minted lease must verify against the current token: %v", err)
	}
	if rem := time.Until(claims.Expiry); rem <= 1*time.Second || rem > t26LeaseTTL+time.Second {
		t.Fatalf("short lease deadline out of the intended window: %v", rem)
	}
	e.leaseExpiry = claims.Expiry
	return e.leaseName + "=" + lease
}

// login is the production re-login: POST /login carrying the master token in
// the form, which mints a fresh mw_main_<daemonID>_lease and never a token
// cookie. It returns the new cookie header value.
func (e *t26Env) login(t *testing.T, masterToken string) string {
	t.Helper()
	body := "token=" + url.QueryEscape(masterToken)
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	r := &t26Raw{c: c}
	fmt.Fprintf(c, "POST /login HTTP/1.1\r\nHost: %s\r\nOrigin: http://%s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		e.host, e.host, len(body), body)
	head := r.readSome(t, t26ChannelDeadline)
	if !strings.HasPrefix(head, "HTTP/1.1 302") {
		t.Fatalf("a correct re-login must redirect, got %q", firstLine(head))
	}
	sc := t26SetCookies(head)
	val, maxAge, httpOnly, ok := t26CookieValue(sc, e.leaseName)
	if !ok {
		t.Fatalf("POST /login must plant the per-daemon main lease cookie %s, Set-Cookie header(s)=%d", e.leaseName, len(sc))
	}
	if !httpOnly {
		t.Fatal("the main lease cookie must be HttpOnly")
	}
	if maxAge < 80000 {
		t.Fatalf("a fresh login mints the fixed 24 h lease, Max-Age=%d", maxAge)
	}
	t.Cleanup(func() { t26Close(t, r) })
	return e.leaseName + "=" + val
}

// openStream opens a cookie-session SSE channel and waits for the first tick,
// so every round starts from a channel that is provably live.
func (e *t26Env) openStream(t *testing.T, label, cookie string) *t26Raw {
	t.Helper()
	r := t26Dial(t, e.addr, http.MethodGet, "/__opencode/"+t26InstanceID+"/event", "text/event-stream", e.host, cookie)
	deadline := time.Now().Add(t26ChannelDeadline)
	for time.Now().Before(deadline) {
		if strings.Contains(r.readSome(t, time.Second), "data: tick-") {
			return r
		}
	}
	t26Close(t, r)
	t.Fatalf("%s: the proxy must serve a live SSE stream to the cookie session", label)
	return nil
}

// openUpgrade opens a real 101 tunnel through the proxy and waits for the
// upstream's first frame.
func (e *t26Env) openUpgrade(t *testing.T, label, cookie string) *t26Raw {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	r := &t26Raw{c: c}
	key := base64.StdEncoding.EncodeToString([]byte("t26-ws-key-000"))
	req := strings.Join([]string{
		fmt.Sprintf("GET /__opencode/%s/pubsub HTTP/1.1", t26InstanceID),
		"Host: " + e.host,
		"Origin: http://" + e.host,
		"Cookie: " + cookie,
		"Upgrade: websocket",
		"Connection: Upgrade",
		"Sec-WebSocket-Key: " + key,
		"Sec-WebSocket-Version: 13",
		"", "",
	}, "\r\n")
	if _, err := c.Write([]byte(req)); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	deadline := time.Now().Add(t26ChannelDeadline)
	for time.Now().Before(deadline) {
		if strings.Contains(r.readSome(t, time.Second), "data: tick-") {
			return r
		}
	}
	t26Close(t, r)
	t.Fatalf("%s: no live upgrade tunnel, got %q", label, r.head)
	return nil
}

// readFixture reads the fixture session through the proxy on this cookie and
// returns the JSON body the upstream holds.
func (e *t26Env) readFixture(t *testing.T, label, cookie string) string {
	t.Helper()
	r := t26Dial(t, e.addr, http.MethodGet, "/__opencode/"+t26InstanceID+t26FixturePath, "application/json", e.host, cookie)
	t.Cleanup(func() { t26Close(t, r) })
	if code := r.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("%s: fixture read over the proxy: got %d", label, code)
	}
	body := r.readAll(t, 2*time.Second)
	t26Close(t, r)
	if !strings.Contains(body, t26FixtureMarker) {
		t.Fatalf("%s: the proxy did not serve the original fixture session", label)
	}
	return body
}

// ---------------------------------------------------------------------------
// identity sources (same 口径 as T33)
// ---------------------------------------------------------------------------

type t26Identity struct {
	daemonID string
	pid      int
	upAddr   string
	host     string
	port     string
	worktree string
	instID   string
	status   string
}

func (i t26Identity) line() string {
	return fmt.Sprintf("daemonID=%s pid=%d upstream=%s:%s worktree=%s id=%s status=%s",
		srvPrefixOf(i.daemonID), i.pid, i.host, i.port, i.worktree, i.instID, i.status)
}

func readT26Identity(t *testing.T, srv *Server, up *t26Upstream) t26Identity {
	t.Helper()
	inst, err := srv.instanceMgr.Get(t26InstanceID)
	if err != nil {
		t.Fatalf("instance record: %v", err)
	}
	var b opencode_web.Blob
	if err := json.Unmarshal(inst.KindBlob, &b); err != nil {
		t.Fatalf("kind blob: %v", err)
	}
	return t26Identity{
		daemonID: srv.DaemonInstanceID(),
		// PID is the process this harness lives in: the mock upstream is
		// in-process, so this is the test process itself, not a real opencode
		// child (AGENTS.md §4, T33 登记口径).
		pid:      os.Getpid(),
		upAddr:   up.addr,
		host:     b.Host,
		port:     b.Port,
		worktree: b.WorktreeAbs,
		instID:   inst.ID,
		status:   inst.Status,
	}
}

// ---------------------------------------------------------------------------
// ①②③④⑥ the expiry round: short lease → both ends out → re-login → original
// ---------------------------------------------------------------------------

func TestT26OpenCodeCookieExpiryEndsStreamsThenReloginRestoresOriginalFixture(t *testing.T) {
	e := newT26EnvStable(t)
	rev := e.srv.AuthnCenter()
	gen0 := rev.Snapshot().AuthGen
	st0 := rev.RegistryStats()

	// Ground truth straight from the upstream, so "the original session" is
	// anchored on the bytes the instance itself holds.
	direct := t33RequestWithBasic(t, e.up.addr, http.MethodGet, t26FixturePath, "application/json", e.up.addr, "", t26BasicFor(t26UpstreamSecret))
	t.Cleanup(func() { t33Close(t, direct) })
	if code := direct.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("the fixture must be readable straight from the upstream, got %d", code)
	}
	direct.readAll(t, time.Second)
	t33Close(t, direct)

	before := readT26Identity(t, e.srv, e.up)
	kidsBefore := t26ChildPIDs(t)
	t.Logf("T26 identity BEFORE expiry: %s (children %v)", before.line(), kidsBefore)

	// The observation watermark of this round: every conclusion below counts
	// inside this window only, so no other phase can lend it a record.
	obsMark := e.obs.mark()

	// THE SHORT LEASE: same master token, real mint, deadline (2 s, 3 s] away.
	cookie := e.mintShortLease(t, t26MasterToken)

	sse := e.openStream(t, "short-lease", cookie)
	ws := e.openUpgrade(t, "short-lease", cookie)
	bodyBefore := e.readFixture(t, "short-lease", cookie)

	// The session entered the ledger through RegisterExpiring: two expiring
	// registrations are armed and nothing has expired yet.
	// Armed, judged as NOT-YET-FIRED pending PLUS already-fired counted against
	// this round's baseline, covering both channels: a real deadline can bite
	// between two reads of this loop, and a timer that armed and already fired is
	// still proof that it armed. Pending >= 2 alone would read a genuine expiry
	// that beat the poll as "never armed" (仲裁 F4).
	if !t26WaitFor(t, 2*time.Second, "two expiring registrations armed", func() bool {
		st := rev.RegistryStats()
		return st.TimersPending+(st.Expired-st0.Expired) >= 2
	}) {
		st := rev.RegistryStats()
		t.Fatalf("the cookie session armed no expiry timer: pending=%d expired-this-round=%d", st.TimersPending, st.Expired-st0.Expired)
	}
	if got := rev.Snapshot().AuthGen; got != gen0 {
		t.Fatalf("arming a cookie lease must not bump authGen: %d -> %d", gen0, got)
	}

	auths, _, targets, _ := e.up.snapshot()
	if len(auths) == 0 {
		t.Fatal("the upstream never saw a forwarded request")
	}
	if !hasTarget(targets, t26FixturePath) || !hasTarget(targets, "/event") {
		t.Fatal("the pre-expiry round must have reached the fixture session and the event stream upstream")
	}
	if !hasTargetWith(targets, t26FixturePath, "x-opencode-directory="+t26DirHeaderEsc(before.worktree)) {
		t.Fatal("the upstream never saw the configured worktree on the fixture read")
	}
	if !strings.HasPrefix(cookie, e.leaseName+"=") {
		t.Fatalf("the planted cookie must be the per-daemon main lease %s", e.leaseName)
	}

	// NOTHING is closed by the test and NO token is rotated: only the armed
	// real timer can end these channels.
	sse.ended(t, "short-lease SSE", t26ChannelDeadline)
	t26Close(t, sse)
	ws.ended(t, "short-lease upgrade tunnel", t26ChannelDeadline)
	t26Close(t, ws)
	if !t26WaitFor(t, t26ChannelDeadline, "both upstream streams to end", func() bool {
		return e.up.streams.Load() == 0
	}) {
		_, _, _, td := e.up.snapshot()
		t.Fatalf("%d upstream stream(s) survived the cookie expiry: teardown=%q", e.up.streams.Load(), td)
	}
	_, _, _, td := e.up.snapshot()
	if len(td) < 2 {
		t.Fatalf("the upstream recorded no teardown for its ends: %d record(s)", len(td))
	}

	// ⑤ the ledger says EXPIRED, never revoked, and stopped every timer it
	// armed; authGen never moved (T26 禁止项: 到期不 bump).
	if !t26WaitFor(t, 2*time.Second, "ledger to settle with no live entry", func() bool {
		st := rev.RegistryStats()
		return st.Live == 0 && st.TimersPending == 0
	}) {
		st := rev.RegistryStats()
		t.Fatalf("registrations or timers survived the expiry: live=%d pending=%d", st.Live, st.TimersPending)
	}
	stExp := rev.RegistryStats()
	if stExp.Expired-st0.Expired < 2 {
		t.Fatalf("the two cookie channels did not expire: expired delta=%d (pending=%d)", stExp.Expired-st0.Expired, stExp.TimersPending)
	}
	if got := rev.Snapshot().AuthGen; got != gen0 {
		t.Fatalf("a cookie expiry must never bump authGen: %d -> %d (expired=%d)", gen0, got, stExp.Expired-st0.Expired)
	}
	// ⑤ the SYNC POINT is the observation itself, not the ledger: this round
	// opened two channels and must observe ONE expired record on EACH of them,
	// 2 of 2, before any conclusion is drawn (仲裁 F2). The capture sits in a
	// defer inside t26Observer, so a stdlib copy abort cannot drop a channel out
	// of this view; the ledger counters below corroborate, they do not gate it.
	if !t26WaitFor(t, t26ChannelDeadline, "both channels to report their terminal reason", func() bool {
		rs := e.obs.taken()
		return t26CountChannel(rs, obsMark, "/event", "expired") == 1 &&
			t26CountChannel(rs, obsMark, "/pubsub", "expired") == 1
	}) {
		rs := e.obs.taken()
		t.Fatalf("of the 2 channels this round opened, the ledger view shows %d expired SSE and %d expired tunnel: %v",
			t26CountChannel(rs, obsMark, "/event", "expired"), t26CountChannel(rs, obsMark, "/pubsub", "expired"), rs[obsMark:])
	}
	rs := e.obs.taken()[obsMark:]
	if got := t26Count(rs, 0, "expired"); got != 2 {
		t.Fatalf("this round must report exactly 2 terminal reasons, one per channel, got %d: %v", got, rs)
	}
	if got := t26Count(rs, 0, "revoked"); got != 0 {
		t.Fatalf("an expiry must never borrow the revoked reason, got %d: %v", got, rs)
	}

	// ② no auto renewal: the expired cookie stays refused, every time, and no
	// answer ever plants a fresh cookie.
	replay := t26Dial(t, e.addr, http.MethodGet, "/__opencode/"+t26InstanceID+t26FixturePath, "application/json", e.host, cookie)
	head401 := replay.readSome(t, t26ChannelDeadline)
	if code := replay.readHeadStatus(t); code != http.StatusUnauthorized {
		t.Fatalf("an expired cookie must be 401 to an API client, got %d", code)
	}
	if sc := t26SetCookies(head401); len(sc) != 0 {
		t.Fatalf("an expired session must not be re-minted, got %d Set-Cookie header(s)", len(sc))
	}
	t26Close(t, replay)

	browser := t26Dial(t, e.addr, http.MethodGet, "/__opencode/"+t26InstanceID+"/", "text/html", e.host, cookie, "Sec-Fetch-Mode: navigate")
	bhead := browser.readSome(t, t26ChannelDeadline)
	if sc := t26SetCookies(bhead); len(sc) != 0 {
		t.Fatalf("the re-login redirect must not hand out a fresh lease, got %d Set-Cookie header(s)", len(sc))
	}
	if !strings.HasPrefix(bhead, "HTTP/1.1 302") || !strings.Contains(bhead, "Location: /login") {
		t.Fatalf("an expired browser navigation must take the existing re-login redirect, got %q", firstLine(bhead))
	}
	t26Close(t, browser)

	again := t26Dial(t, e.addr, http.MethodGet, "/__opencode/"+t26InstanceID+t26FixturePath, "application/json", e.host, cookie)
	if code := again.readHeadStatus(t); code != http.StatusUnauthorized {
		t.Fatalf("a second replay of the expired cookie must still be 401, got %d", code)
	}
	t26Close(t, again)
	if st := rev.RegistryStats(); st.TimersPending != 0 || st.Live != 0 {
		t.Fatalf("a refused replay armed or kept a session: %+v", st)
	}

	// ③ recovery: the production POST /login, SAME master token, fresh lease.
	fresh := e.login(t, t26MasterToken)
	if fresh == cookie {
		t.Fatal("the re-login planted the very same cookie value — nothing was renewed")
	}
	bodyAfter := e.readFixture(t, "after re-login", fresh)
	i := strings.Index(bodyBefore, "{")
	j := strings.Index(bodyAfter, "{")
	if i < 0 || j < 0 || bodyBefore[i:] != bodyAfter[j:] {
		t.Fatal("the session served after re-login differs from the one served before the expiry — not the original fixture")
	}
	newSSE := e.openStream(t, "after re-login", fresh)
	newWS := e.openUpgrade(t, "after re-login", fresh)

	// ④ the identity matrix, re-read once the new cookie session is live.
	after := readT26Identity(t, e.srv, e.up)
	t.Logf("T26 identity AFTER recovery: %s", after.line())
	if after != before {
		t.Fatalf("the instance identity moved across the expiry:\n before: %s\n  after: %s", before.line(), after.line())
	}
	if after.worktree == "" || after.port == "" || after.daemonID == "" {
		t.Fatalf("identity fields must come from real sources, got %s", after.line())
	}
	list, err := e.srv.instanceMgr.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != t26InstanceID || list[0].Status != "running" {
		t.Fatalf("the instance list changed: %d record(s)", len(list))
	}

	// ⑥ one upstream, one credential, no second process, no second listener.
	authsAfter, cookiesAfter, targetsAfter, _ := e.up.snapshot()
	if len(authsAfter) <= len(auths) {
		t.Fatal("no request reached the upstream after the expiry")
	}
	want := t26BasicFor(t26UpstreamSecret)
	for k, got := range authsAfter {
		if got != want {
			t.Fatalf("upstream request %d carries a different credential (len=%d want len=%d) — the client cookie must never replace the instance credential", k, len(got), len(want))
		}
	}
	for k, ck := range cookiesAfter {
		if strings.Contains(ck, "mw_") {
			t.Fatalf("upstream request %d still carries a myworktree cookie", k)
		}
	}
	for k, tgt := range targetsAfter {
		if strings.Contains(tgt, "token=") {
			t.Fatalf("upstream request %d still carries an auth query parameter", k)
		}
	}
	if !hasTargetWith(targetsAfter, t26FixturePath, "x-opencode-directory="+t26DirHeaderEsc(after.worktree)) {
		t.Fatal("after the recovery the upstream stopped seeing the configured worktree")
	}
	if e.up.accepts.Load() < 3 {
		t.Fatalf("the single upstream listener served only %d connection(s)", e.up.accepts.Load())
	}
	if got := t26UpstreamCount.Load(); got != e.upstreamBirth {
		t.Fatalf("a second upstream listener appeared across the round: %d at birth, %d after", e.upstreamBirth, got)
	}
	t26Close(t, newSSE)
	t26Close(t, newWS)
	if !t26WaitFor(t, 3*time.Second, "the recovered session to release its timers", func() bool {
		st := rev.RegistryStats()
		return st.TimersPending == 0 && st.Live == 0
	}) {
		st := rev.RegistryStats()
		t.Fatalf("the recovered session leaked ledger entries or timers: %+v", st)
	}
	t.Logf("T26 terminal reasons seen by the harness at the end of the round: %v", e.obs.taken())
	kidsAfter := t26ChildPIDs(t)
	if spawned := t26NewPIDs(kidsBefore, kidsAfter); len(spawned) != 0 {
		t.Fatalf("the round introduced %d new process(es) %v (was %v): the original instance must survive untouched, no second opencode may be brought up",
			len(spawned), spawned, kidsBefore)
	}
}

// ---------------------------------------------------------------------------
// ⑤ the revoked baseline first, then the expired increment: two different
// authority decisions, told apart by the reason the ledger itself reports
// ---------------------------------------------------------------------------

func TestT26RevokedBaselineAndCookieExpiryAreDistinguishable(t *testing.T) {
	var current atomic.Value // string: the master token the injected loader reports
	current.Store(t26MasterToken)
	e := newT26Env(t, func() (string, error) { return current.Load().(string), nil })
	rev := e.srv.AuthnCenter()

	// ---- PHASE A, revoked baseline (T33 semantics): the token ROTATES. ----
	genA0 := rev.Snapshot().AuthGen
	stA0 := rev.RegistryStats()
	markA := e.obs.mark()
	cookieA := e.mintShortLease(t, t26MasterToken)
	sseA := e.openStream(t, "revoked baseline", cookieA)
	wsA := e.openUpgrade(t, "revoked baseline", cookieA)
	if !t26WaitFor(t, 2*time.Second, "the baseline armed its expiry timer", func() bool {
		st := rev.RegistryStats()
		return st.TimersPending+(st.Expired-stA0.Expired) >= 2
	}) {
		st := rev.RegistryStats()
		t.Fatalf("the baseline cookie session armed no timer: pending=%d expired-in-window=%d", st.TimersPending, st.Expired-stA0.Expired)
	}
	// The revocation has to land while the lease is still ahead, otherwise the
	// teardown below could not be attributed to the rotation instead of ②.
	if !time.Now().Before(e.leaseExpiry) {
		t.Fatal("phase A: the lease deadline passed before the rotation was issued, the teardown would not be attributable")
	}

	current.Store(t26RotatedTok)
	if res := rev.Refresh(e.srv.tokenLoader()); !res.Bumped {
		t.Fatalf("the rotation must bump authGen: ok=%v gen=%d", res.OK, res.Gen)
	}
	sseA.ended(t, "baseline SSE (revoked)", t26ChannelDeadline)
	t26Close(t, sseA)
	wsA.ended(t, "baseline tunnel (revoked)", t26ChannelDeadline)
	t26Close(t, wsA)
	if !t26WaitFor(t, 2*time.Second, "the ledger to settle after the revocation", func() bool {
		st := rev.RegistryStats()
		return st.Live == 0 && st.TimersPending == 0
	}) {
		t.Fatalf("the revocation left live registrations or armed timers: %+v", rev.RegistryStats())
	}
	genA1 := rev.Snapshot().AuthGen
	stA1 := rev.RegistryStats()
	revokedDelta := stA1.Published - stA0.Published
	expiredDeltaA := stA1.Expired - stA0.Expired
	if genA1 != genA0+1 {
		t.Fatalf("a token rotation must move authGen by exactly one: %d -> %d", genA0, genA1)
	}
	if revokedDelta < 2 {
		t.Fatalf("the revocation published %d notification(s), want >= 2", revokedDelta)
	}
	if expiredDeltaA != 0 {
		t.Fatalf("the revoked baseline must report zero expiries, got %d", expiredDeltaA)
	}
	if !t26WaitFor(t, t26ChannelDeadline, "both baseline channels to report revoked", func() bool {
		rs := e.obs.taken()
		return t26CountChannel(rs, markA, "/event", "revoked") == 1 &&
			t26CountChannel(rs, markA, "/pubsub", "revoked") == 1
	}) {
		rs := e.obs.taken()
		t.Fatalf("phase A observed %d revoked SSE and %d revoked tunnel of 2: %v",
			t26CountChannel(rs, markA, "/event", "revoked"), t26CountChannel(rs, markA, "/pubsub", "revoked"), rs[markA:])
	}
	reasonsA := e.obs.taken()[markA:]
	if got := t26Count(reasonsA, 0, "revoked"); got != 2 {
		t.Fatalf("phase A must report exactly 2 revoked reasons, one per channel, got %d: %v", got, reasonsA)
	}
	if got := t26Count(reasonsA, 0, "expired"); got != 0 {
		t.Fatalf("the revoked baseline must report zero expiries in its own window, got %d: %v", got, reasonsA)
	}
	// The pre-rotation cookie is dead after the rotation, signature-wise: this
	// is the revoked baseline, an entirely different cause of death than ②.
	stale := t26Dial(t, e.addr, http.MethodGet, "/__opencode/"+t26InstanceID+t26FixturePath, "application/json", e.host, cookieA)
	if code := stale.readHeadStatus(t); code != http.StatusUnauthorized {
		t.Fatalf("the pre-rotation cookie must be 401 after the rotation, got %d", code)
	}
	t26Close(t, stale)
	t.Logf("T26 phase A (revoked baseline): gen %d->%d published=%d expired=0 reasons=%v", genA0, genA1, revokedDelta, reasonsA)

	// ---- PHASE B, expired increment: same token, short lease, NO bump. ----
	stB0 := rev.RegistryStats()
	markB := e.obs.mark()
	cookieB := e.mintShortLease(t, t26RotatedTok)
	sseB := e.openStream(t, "expired increment", cookieB)
	wsB := e.openUpgrade(t, "expired increment", cookieB)
	if !t26WaitFor(t, 2*time.Second, "both channels live inside the lease", func() bool {
		return e.up.streams.Load() >= 2
	}) {
		t.Fatal("the expired-increment round never brought both channels up")
	}

	sseB.ended(t, "expired SSE", t26ChannelDeadline)
	t26Close(t, sseB)
	wsB.ended(t, "expired tunnel", t26ChannelDeadline)
	t26Close(t, wsB)
	if !t26WaitFor(t, 2*time.Second, "the ledger to settle after the expiry", func() bool {
		st := rev.RegistryStats()
		return st.Live == 0 && st.TimersPending == 0
	}) {
		t.Fatalf("the expiry left live registrations or armed timers: %+v", rev.RegistryStats())
	}
	stB1 := rev.RegistryStats()
	expiredDeltaB := stB1.Expired - stB0.Expired
	publishedDeltaB := stB1.Published - stB0.Published
	if expiredDeltaB < 2 {
		t.Fatalf("the two cookie channels did not expire: expired delta=%d", expiredDeltaB)
	}
	if publishedDeltaB != expiredDeltaB {
		t.Fatalf("phase B published %d but expired %d — an expiry must not be counted as a revocation", publishedDeltaB, expiredDeltaB)
	}
	if got := rev.Snapshot().AuthGen; got != genA1 {
		t.Fatalf("phase B must not bump authGen at all: %d -> %d", genA1, got)
	}
	if !t26WaitFor(t, t26ChannelDeadline, "both expired channels to report expired", func() bool {
		rs := e.obs.taken()
		return t26CountChannel(rs, markB, "/event", "expired") == 1 &&
			t26CountChannel(rs, markB, "/pubsub", "expired") == 1
	}) {
		rs := e.obs.taken()
		t.Fatalf("phase B observed %d expired SSE and %d expired tunnel of 2: %v",
			t26CountChannel(rs, markB, "/event", "expired"), t26CountChannel(rs, markB, "/pubsub", "expired"), rs[markB:])
	}
	reasonsB := e.obs.taken()[markB:]
	// Two distinct authority decisions over the same two channels: phase A's
	// window is revoked-only, phase B's window is expired-only, and neither
	// absorbed the other (§2.5 第 6 条).
	if got := t26Count(reasonsB, 0, "expired"); got != 2 {
		t.Fatalf("phase B must report exactly 2 expired reasons, one per channel, got %d: %v", got, reasonsB)
	}
	if got := t26Count(reasonsB, 0, "revoked"); got != 0 {
		t.Fatalf("phase B must report zero revocations in its own window, got %d: %v", got, reasonsB)
	}
	all := e.obs.taken()
	if t26Count(all, 0, "revoked") != 2 || t26Count(all, 0, "expired") != 2 {
		t.Fatalf("across the run revoked and expired must each stand at 2, one per channel: %v", all)
	}
	fresh := e.login(t, t26RotatedTok)
	if body := e.readFixture(t, "recovered", fresh); !strings.Contains(body, t26FixtureMarker) {
		t.Fatal("the recovered session did not read the original fixture")
	}
	t.Logf("T26 phase B (expired increment): gen held at %d published=%d expired=%d reasons=%v (whole run %v)",
		genA1, publishedDeltaB, expiredDeltaB, reasonsB, e.obs.taken())
}

// ---------------------------------------------------------------------------
// no second process / no second listener, read off /proc as a DELTA (T33 F3)
// ---------------------------------------------------------------------------

// t26ChildPIDs lists the live child processes of the test process, which is the
// process the mock upstream and the proxy both live in.
func t26ChildPIDs(t *testing.T) []int {
	t.Helper()
	tasks, err := os.ReadDir("/proc/self/task")
	if err != nil {
		t.Skipf("/proc/self/task is not readable, the child-process count cannot be taken: %v", err)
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

// t26NewPIDs is the DIFFERENCE of two child snapshots — deliberately not
// "after == 0" (T33 F3): the test process may already own children when a round
// starts, and only a PID new in `after` is evidence that THIS round brought up
// a process.
func t26NewPIDs(before, after []int) []int {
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

func TestT26SuiteCarriesNoRecorderAndNoProcessControl(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, t26SuiteFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", t26SuiteFile, err)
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
		t.Fatalf("httptest.NewRecorder is forbidden in %s (T30 ⑩): %d site(s)", t26SuiteFile, recorder)
	}
	if spawns != 0 {
		t.Fatalf("%s spawns or stops a process at %d site(s); T26 may never launch or restart an instance", t26SuiteFile, spawns)
	}
	if lifecycle != 0 {
		t.Fatalf("%s touches instance shutdown/delete at %d site(s)", t26SuiteFile, lifecycle)
	}
	if listens < 2 {
		t.Fatalf("%s lost its real TCP sockets (%d net.Listen site(s)): the front and the upstream must both be real listeners", t26SuiteFile, listens)
	}
	t.Logf("%s: %d real net.Listen site(s), 0 recorder, 0 process control", t26SuiteFile, listens)
}

// ---------------------------------------------------------------------------
// small set helpers
// ---------------------------------------------------------------------------

// t26Count counts, inside the window xs[from:], the observations carrying the
// given reason: the revoked baseline and the expired increment are counted per
// window, not eyeballed over the whole run.
func t26Count(xs []t26Observation, from int, reason string) int {
	var n int
	for _, x := range xs[from:] {
		if x.reason == reason {
			n++
		}
	}
	return n
}

// t26CountChannel counts the window's observations for ONE channel path
// (matched by path suffix) carrying the given reason — the per-channel form.
func t26CountChannel(xs []t26Observation, from int, pathSuffix, reason string) int {
	var n int
	for _, x := range xs[from:] {
		if x.reason == reason && strings.HasSuffix(x.path, pathSuffix) {
			n++
		}
	}
	return n
}
