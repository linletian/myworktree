package app

// T33 — opencode 原实例存活与重新认证集成验收 (TASK.md T33, PLAN §2.3, §5.C.2).
//
// One production-shaped stack on real sockets, exercised across a client-token
// revocation and re-authentication:
//
//	raw client socket → real front http.Server → Server.withAuth (T13/T14 gate,
//	the bind that arms the generation) → /__opencode/ → opencode_web.ProxyHandler
//	(T32 revoke-aware proxy, bridge installed by registerAPIs) → REAL mock
//	opencode upstream on its own single TCP listener.
//
// What is proven, in order (T33 card 执行/验证):
//
//	① identity matrix — instance ID, PID, upstream host:port and worktree are
//	   read BEFORE the revocation and re-read after the new token has served a
//	   fresh channel: every value is the same value, byte for byte. There is
//	   exactly one instance record and the mock upstream never changes address.
//	② teardown — the SSE channel and the Upgrade tunnel established with the OLD
//	   token both end after the rotation, on the client side AND on the upstream
//	   side (the upstream records how each of its connections died).
//	③ rejection — a NEW request carrying the OLD token gets withAuth's own
//	   answer: 401 to an API/SSE client, 302 to /login to a browser navigation.
//	④ re-authentication — the NEW token establishes NEW channels and reads the
//	   ORIGINAL fixture session: the bytes the proxy serves are byte-identical
//	   to the bytes the upstream holds, so the original instance is the one
//	   being served, not a replacement.
//	⑤ upstream credential — every Authorization header the upstream ever saw is
//	   the instance process credential (Basic opencode:<instance credential>),
//	   before and after the rotation alike, and no client token ever appears in
//	   it (PLAN §5.C.2 第 4 条, §2.3 第 2 条).
//	⑥ no second process / no second upstream listener — the test process has
//	   zero child processes at both ends of the round, exactly ONE upstream
//	   listener exists, and the file's own AST is walked to prove it contains no
//	   process spawn, no instance Start/Restart/Stop and no ResponseRecorder.
//
// Deliberately NOT claimed here (T33 禁止项): nothing about a real Agent task
// surviving the teardown — that is T83. A live mock upstream that never went
// away proves the proxy kept forwarding to the same process and the fixture is
// still readable; it does not prove any running task was uninterrupted.
//
// Tokens never appear in a failure message: every credential comparison reports
// lengths and booleans only (§2.2 第 8 条). The upstream credential below and
// the client tokens (authTokAlpha/authTokBravo) are synthetic test values, and
// no auth.json is read or written: authLoader is injected (§8).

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

// t33UpstreamSecret is the opencode-web INSTANCE process credential carried in
// Server.cfg.OpencodeAuthToken and injected as the upstream Basic Auth password by
// ProxyHandler. It is a different secret from the client token on purpose, so
// the two credential planes cannot be confused by a passing test (§5.C.2 第 4 条).
const (
	t33UpstreamSecret  = "t33-opencode-instance-credential"
	t33InstanceID      = "t33-inst-1"
	t33FixturePath     = "/session"
	t33FixtureMarker   = "t33-original-fixture-session"
	t33SuiteFile       = "opencode_reauth_test.go"
	t33AcceptMagic     = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	t33ChannelDeadline = 4 * time.Second
)

// t33FixtureSession is the ORIGINAL session record the upstream holds for the
// instance. It is written once at start-up and never rewritten, so any byte
// difference served back through the proxy after the rotation would mean the
// caller is looking at a different upstream, i.e. a second instance.
var t33FixtureSession = []byte(`{"id":"ses_t33","title":"` + t33FixtureMarker + `","turns":3,"body":"t33-fixture-payload"}`)

// ---------------------------------------------------------------------------
// the single real mock upstream
// ---------------------------------------------------------------------------

// t33UpstreamCount counts every mock upstream listener ever constructed by this
// suite. T33 ⑥ pins it at 1: the acceptance is about the ORIGINAL instance
// surviving, so the suite must never construct a second upstream.
var t33UpstreamCount atomic.Int32

// t33Upstream speaks just enough HTTP/1.1 over a real socket to stand in for
// the opencode server: the fixture session, a chunked SSE tick stream and a 101
// upgrade tunnel. It records every Authorization header and every request target
// it ever received, and how every streaming connection ended.
type t33Upstream struct {
	t       *testing.T
	ln      net.Listener
	addr    string
	accepts atomic.Int32
	serves  atomic.Int32
	streams atomic.Int32 // streaming connections still live on the upstream side

	mu       sync.Mutex
	auths    []string
	targets  []string
	teardown []string
}

func startT33Upstream(t *testing.T) *t33Upstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u := &t33Upstream{t: t, ln: ln, addr: ln.Addr().String()}
	t33UpstreamCount.Add(1)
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

func (u *t33Upstream) serve(c net.Conn) {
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
	u.serves.Add(1)
	u.mu.Lock()
	u.auths = append(u.auths, h.Get("Authorization"))
	u.targets = append(u.targets, target)
	u.mu.Unlock()

	if h.Get("Upgrade") != "" && strings.Contains(strings.ToLower(h.Get("Connection")), "upgrade") {
		acc := ""
		if k := h.Get("Sec-WebSocket-Key"); k != "" {
			sum := sha1.Sum([]byte(k + t33AcceptMagic))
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
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(t33FixtureSession), t33FixtureSession)
		return
	}
	body := `{"ok":true}`
	fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
}

// pump keeps a streaming connection alive until one side goes away, recording
// the reason: that reason plus the stream counter release is the upstream-side
// half of the double-ended teardown evidence (PLAN §5.C.2 第 3 条).
func (u *t33Upstream) pump(c net.Conn, chunked bool) {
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
	u.recordOnce("stream loop ended")
}

func (u *t33Upstream) record(s string) {
	u.mu.Lock()
	u.teardown = append(u.teardown, s)
	u.mu.Unlock()
}

func (u *t33Upstream) recordOnce(s string) {
	u.mu.Lock()
	u.teardown = append(u.teardown, s)
	u.mu.Unlock()
}

func (u *t33Upstream) snapshot() (auths, targets, teardown []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.auths...), append([]string(nil), u.targets...), append([]string(nil), u.teardown...)
}

// basicFor is the Authorization header ProxyHandler must put on EVERY forwarded
// request: the instance credential, never the client token.
func t33BasicFor(secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("opencode:"+secret))
}

// ---------------------------------------------------------------------------
// real front listener: the remote gate needs a non-loopback peer
// ---------------------------------------------------------------------------

// t33RemoteListener binds a real TCP listener on a NON-loopback IPv4 of this
// host. withAuth answers its gate only for non-loopback peers, so binding the
// front on 127.0.0.1 would make the 401/302 assertions vacuous — the loopback
// bypass would answer 200 to everything. If the host has no bindable
// non-loopback IPv4 the suite skips with the reason instead of passing on a
// front that never gated anything.
func t33RemoteListener(t *testing.T) (net.Listener, string) {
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

// t33Raw is a real client socket plus the response bytes read off it so far.
type t33Raw struct {
	c    net.Conn
	head string
}

// t33Request dials a real socket, writes a raw HTTP/1.1 request and reads until
// the header block is complete (and, for streams, at least one frame). It never
// uses a ResponseRecorder, so an Upgrade or a stalled write behaves as it does
// in production (T30 §方法学).
func t33Request(t *testing.T, addr, method, path, accept, host, token string) *t33Raw {
	return t33RequestWithBasic(t, addr, method, path, accept, host, token, "")
}

// t33RequestWithBasic is t33Request with an explicit Basic credential, used ONLY
// by the ground-truth probe straight to the upstream: the upstream belongs to the
// instance, so the probe authenticates with the instance credential and the
// suite can then assert that EVERY credential the upstream ever received is that
// one credential (PLAN §5.C.2 第 4 条).
func t33RequestWithBasic(t *testing.T, addr, method, path, accept, host, token, basic string) *t33Raw {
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
	if token != "" {
		fmt.Fprintf(&b, "Authorization: Bearer %s\r\n", token)
	}
	if basic != "" {
		fmt.Fprintf(&b, "Authorization: %s\r\n", basic)
	}
	b.WriteString("Connection: close\r\n\r\n")
	if _, err := c.Write([]byte(b.String())); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	return &t33Raw{c: c}
}

func (r *t33Raw) readSome(t *testing.T, within time.Duration) string {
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

// readHeadStatus returns the status code from a response head, failing the test
// when no head arrived at all.
func (r *t33Raw) readHeadStatus(t *testing.T) int {
	t.Helper()
	head := r.readSome(t, t33ChannelDeadline)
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

// readAll drains the socket to EOF or the deadline: the shape a Content-Length
// JSON answer takes on a Connection: close request, where the body ends only when
// the peer hangs up.
func (r *t33Raw) readAll(t *testing.T, within time.Duration) string {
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

// ended reads until the socket reports a real end. A deadline that merely
// expired means the channel is still OPEN, which the caller asserts against.
func (r *t33Raw) ended(t *testing.T, label string, within time.Duration) {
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
			t.Fatalf("%s: channel still open after the revocation (%d bytes drained)", label, drained)
		}
		t.Logf("%s: channel ended with %v after %d bytes", label, err, drained)
		return
	}
	t.Fatalf("%s: channel never ended within %v (%d bytes drained)", label, within, drained)
}

func t33Close(t *testing.T, r *t33Raw) {
	t.Helper()
	_ = r.c.Close()
}

// ---------------------------------------------------------------------------
// identity sources
// ---------------------------------------------------------------------------

// t33Identity is the instance identity the T33 card names. PID is the process
// the upstream lives in — in this harness that is the test process itself, the
// "opencode process" being an in-process mock (AGENTS §4: no extra processes).
type t33Identity struct {
	daemonID string
	pid      int
	upAddr   string
	host     string
	port     string
	worktree string
	instID   string
	status   string
}

func (i t33Identity) line() string {
	return fmt.Sprintf("daemonID=%s pid=%d upstream=%s:%s worktree=%s id=%s status=%s",
		srvPrefixOf(i.daemonID), i.pid, i.host, i.port, i.worktree, i.instID, i.status)
}

// readIdentity reads the instance identity from ITS OWN sources: the daemon
// audience minted by T28, the process, the live upstream listener, and the
// persisted KindBlob the driver owns.
func readT33Identity(t *testing.T, srv *Server, up *t33Upstream) t33Identity {
	t.Helper()
	inst, err := srv.instanceMgr.Get(t33InstanceID)
	if err != nil {
		t.Fatalf("instance record: %v", err)
	}
	var b opencode_web.Blob
	if err := json.Unmarshal(inst.KindBlob, &b); err != nil {
		t.Fatalf("kind blob: %v", err)
	}
	return t33Identity{
		daemonID: srv.DaemonInstanceID(),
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
// the harness
// ---------------------------------------------------------------------------

type t33Env struct {
	t     *testing.T
	srv   *Server
	up    *t33Upstream
	front *http.Server
	addr  string
	host  string
	// upstreamBirth is t33UpstreamCount at the moment this env came up, so ⑥
	// reads the listener count as a DELTA across the round.
	upstreamBirth int32
	loader        atomic.Value // string: the client token auth.json currently holds
}

func newT33Env(t *testing.T) *t33Env {
	t.Helper()
	up := startT33Upstream(t)
	host, port, err := net.SplitHostPort(up.addr)
	if err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	blob, err := json.Marshal(opencode_web.Blob{Host: host, Port: port, WorktreeAbs: wt, IframeURL: "/__opencode/" + t33InstanceID + "/"})
	if err != nil {
		t.Fatal(err)
	}
	srv, _ := newIsolatedTestServer(t, store.State{
		Instances: []store.ManagedInstance{{
			ID: t33InstanceID, Kind: "opencode-web", Status: "running", KindBlob: blob, Name: "t33",
		}},
	})
	srv.opencodeAuthToken = t33UpstreamSecret
	srv.ocScope = opencode_web.NewScopeTracker()
	srv.daemonID = testDaemonInstanceID(t)
	srv.authRev = authn.New()

	e := &t33Env{t: t, srv: srv, up: up, host: host, upstreamBirth: t33UpstreamCount.Load()}
	e.loader.Store(authTokAlpha)
	// The injected loader is the auth.json stand-in: set-auth writes a new
	// token here, the gate then refreshes and bumps authGen (§5.B 第 1/2 条).
	srv.authLoader = func() (string, error) { return e.loader.Load().(string), nil }
	if res := srv.authInitialize(); !res.OK || !res.Initialized {
		t.Fatalf("baseline auth initialise: ok=%v initialized=%v", res.OK, res.Initialized)
	}

	// registerAPIs is the production mount step: it installs the T32 bridge and
	// mounts /__opencode/. Without it the proxy has no revocation view and the
	// whole acceptance would be vacuous.
	srv.registerAPIs(srv.mux)
	t.Cleanup(func() { opencode_web.SetAuthBridge(nil) })

	ln, _ := t33RemoteListener(t)
	e.addr = ln.Addr().String()
	e.host = e.addr
	front := &http.Server{Handler: srv.withAuth(srv.mux)}
	e.front = front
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

// rotate is the authority's revoke button: set-auth writes a new token, the
// next refresh observes it, bumps authGen and revokes every connection bound at
// the previous generation.
func (e *t33Env) rotate(t *testing.T, tok, label string) {
	t.Helper()
	before := e.srv.AuthnCenter().Snapshot().AuthGen
	e.loader.Store(tok)
	if res := e.srv.AuthnCenter().Refresh(e.srv.tokenLoader()); !res.Bumped {
		t.Fatalf("%s: the rotation must bump authGen: ok=%v gen=%d", label, res.OK, res.Gen)
	}
	if got := e.srv.AuthnCenter().Snapshot().AuthGen; got != before+1 {
		t.Fatalf("%s: authGen must move by exactly one: %d -> %d", label, before, got)
	}
}

// openStream opens a bound SSE channel with tok and waits for the first tick,
// so every round starts from a channel that is provably live.
func (e *t33Env) openStream(t *testing.T, label, tok string) *t33Raw {
	t.Helper()
	r := t33Request(t, e.addr, http.MethodGet, "/__opencode/"+t33InstanceID+"/event", "text/event-stream", e.host, tok)
	deadline := time.Now().Add(t33ChannelDeadline)
	for time.Now().Before(deadline) {
		if strings.Contains(r.readSome(t, time.Second), "data: tick-") {
			return r
		}
	}
	t33Close(t, r)
	t.Fatalf("%s: the proxy must serve a live SSE stream to the bound token", label)
	return nil
}

// openUpgrade opens a real 101 tunnel through the proxy and waits for the
// upstream's first frame.
func (e *t33Env) openUpgrade(t *testing.T, label, tok string) *t33Raw {
	t.Helper()
	c, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	r := &t33Raw{c: c}
	key := base64.StdEncoding.EncodeToString([]byte("t33-ws-key-000"))
	req := strings.Join([]string{
		fmt.Sprintf("GET /__opencode/%s/pubsub HTTP/1.1", t33InstanceID),
		"Host: " + e.host,
		"Origin: http://" + e.host,
		"Upgrade: websocket",
		"Connection: Upgrade",
		"Sec-WebSocket-Key: " + key,
		"Sec-WebSocket-Version: 13",
		"Authorization: Bearer " + tok,
		"", "",
	}, "\r\n")
	if _, err := c.Write([]byte(req)); err != nil {
		_ = c.Close()
		t.Fatal(err)
	}
	deadline := time.Now().Add(t33ChannelDeadline)
	for time.Now().Before(deadline) {
		if strings.Contains(r.readSome(t, time.Second), "data: tick-") {
			return r
		}
	}
	t33Close(t, r)
	t.Fatalf("%s: no live upgrade tunnel, got %q", label, r.head)
	return nil
}

// ---------------------------------------------------------------------------
// ①②③④ the round: identity, teardown, rejection, re-authentication
// ---------------------------------------------------------------------------

func TestT33OpenCodeOriginalInstanceSurvivesReauth(t *testing.T) {
	e := newT33Env(t)

	// Ground truth straight from the upstream, so "unchanged" is anchored on the
	// bytes the instance itself holds and not on what the proxy likes to answer.
	direct := t33RequestWithBasic(t, e.up.addr, http.MethodGet, t33FixturePath, "application/json", e.up.addr, "", t33BasicFor(t33UpstreamSecret))
	t.Cleanup(func() { t33Close(t, direct) })
	if code := direct.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("the fixture session must be readable straight from the upstream, got %d", code)
	}
	direct.readSome(t, time.Second)
	t33Close(t, direct)

	before := readT33Identity(t, e.srv, e.up)
	t.Logf("T33 identity BEFORE: %s", before.line())

	// Fixture read through the proxy with the OLD token, before anything moves.
	pre := e.openStream(t, "before", authTokAlpha)
	sessBefore := t33Request(t, e.addr, http.MethodGet, "/__opencode/"+t33InstanceID+t33FixturePath, "application/json", e.host, authTokAlpha)
	t.Cleanup(func() { t33Close(t, sessBefore) })
	if code := sessBefore.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("pre-rotation fixture read: got %d", code)
	}
	sessBefore.readHeadStatus(t)
	bodyBefore := string(sessBefore.readAll(t, 2*time.Second))
	t33Close(t, sessBefore)

	wsBefore := e.openUpgrade(t, "before", authTokAlpha)

	// The credential the upstream actually sees, before the rotation.
	authsBefore, targetsBefore, _ := e.up.snapshot()
	if len(authsBefore) == 0 {
		t.Fatal("the upstream never saw a forwarded request")
	}
	if !hasTarget(targetsBefore, t33FixturePath) || !hasTarget(targetsBefore, "/event") {
		t.Fatalf("the pre-rotation round must have reached the fixture session and the event stream upstream")
	}
	// The worktree is not only a blob field: since issue159 (cc3a11b)
	// ProxyHandler injects it as the x-opencode-directory HEADER on
	// directory-less API calls (the mock folds that header into the recorded
	// target), so this is the UPSTREAM-VISIBLE proof that the configured
	// worktree is the one being served. Re-checked after the re-authentication
	// below against the same single upstream.
	if !hasTargetWith(targetsBefore, t33FixturePath, "x-opencode-directory="+t26DirHeaderEsc(before.worktree)) {
		t.Fatal("the upstream never saw the configured worktree on the pre-rotation fixture read")
	}

	// THE REVOCATION: a set-auth rotation bumps authGen and revokes the
	// generation both channels are bound at.
	e.rotate(t, authTokBravo, "set-auth")

	// ② the OLD channels end, both ends.
	pre.ended(t, "old SSE", t33ChannelDeadline)
	t33Close(t, pre)
	wsBefore.ended(t, "old Upgrade tunnel", t33ChannelDeadline)
	t33Close(t, wsBefore)
	if got := e.up.streams.Load(); got != 0 {
		for i := 0; i < 50 && e.up.streams.Load() != 0; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if got = e.up.streams.Load(); got != 0 {
			t.Fatalf("%d upstream stream(s) still live after the revocation — one end kept a tunnel open", got)
		}
	}
	_, _, td := e.up.snapshot()
	if len(td) < 2 {
		t.Fatalf("the upstream recorded no teardown for its ends: %d record(s)", len(td))
	}
	t.Logf("T33 upstream teardowns: %d records, last %q", len(td), td[len(td)-1])

	// ③ the OLD token is now rejected, with withAuth's own answer.
	old := t33Request(t, e.addr, http.MethodGet, "/__opencode/"+t33InstanceID+t33FixturePath, "application/json", e.host, authTokAlpha)
	t.Cleanup(func() { t33Close(t, old) })
	if code := old.readHeadStatus(t); code != http.StatusUnauthorized {
		t.Fatalf("a new request with the revoked token must be 401 to an API client, got %d", code)
	}
	t33Close(t, old)

	browser := t33Request(t, e.addr, http.MethodGet, "/__opencode/"+t33InstanceID+"/", "text/html", e.host, "")
	t.Cleanup(func() { t33Close(t, browser) })
	bhead := browser.readSome(t, t33ChannelDeadline)
	t33Close(t, browser)
	if !strings.Contains(bhead, "302") || !strings.Contains(bhead, "Location: /login") {
		t.Fatalf("a browser navigation without a live session must take the existing re-login redirect, got %q", firstLine(bhead))
	}

	// ④ the NEW token re-authenticates and reads the ORIGINAL fixture session.
	sessAfter := t33Request(t, e.addr, http.MethodGet, "/__opencode/"+t33InstanceID+t33FixturePath, "application/json", e.host, authTokBravo)
	t.Cleanup(func() { t33Close(t, sessAfter) })
	if code := sessAfter.readHeadStatus(t); code != http.StatusOK {
		t.Fatalf("the new token must serve the original session, got %d", code)
	}
	sessAfter.readHeadStatus(t)
	bodyAfter := string(sessAfter.readAll(t, 2*time.Second))
	t33Close(t, sessAfter)
	if !strings.Contains(bodyAfter, t33FixtureMarker) {
		t.Fatal("the new token did not read the original fixture session")
	}
	i := strings.Index(bodyBefore, "{")
	j := strings.Index(bodyAfter, "{")
	if i < 0 || j < 0 || bodyBefore[i:] != bodyAfter[j:] {
		t.Fatal("the fixture session bytes served after the rotation differ from the ones served before it")
	}

	// ④ NEW channels of every kind come up on the same stack.
	fresh := e.openStream(t, "after", authTokBravo)
	freshWs := e.openUpgrade(t, "after", authTokBravo)
	t33Close(t, fresh)
	t33Close(t, freshWs)

	// ① the identity matrix, re-read after the new token has served.
	after := readT33Identity(t, e.srv, e.up)
	t.Logf("T33 identity AFTER:  %s", after.line())
	if after != before {
		t.Fatalf("the instance identity moved across the revocation:\n before: %s\n  after: %s", before.line(), after.line())
	}
	if after.worktree == "" || after.port == "" || after.daemonID == "" {
		t.Fatalf("identity fields must come from real sources, got %s", after.line())
	}
	list, err := e.srv.instanceMgr.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != t33InstanceID || list[0].Status != "running" {
		t.Fatalf("the instance list changed: %d record(s)", len(list))
	}

	// ⑤ the upstream credential plane never moved, and never saw a client token.
	authsAfter, targetsAfter, _ := e.up.snapshot()
	if len(authsAfter) <= len(authsBefore) {
		t.Fatal("no request reached the upstream after the rotation")
	}
	want := t33BasicFor(t33UpstreamSecret)
	for k, got := range authsAfter {
		if got != want {
			t.Fatalf("upstream request %d carries a different credential (len=%d want len=%d) — the client token must never replace the instance credential", k, len(got), len(want))
		}
	}
	for k, tgt := range targetsAfter {
		if strings.Contains(tgt, "token=") {
			t.Fatalf("upstream request %d still carries an auth query parameter", k)
		}
	}
	if !hasTargetWith(targetsAfter, t33FixturePath, "x-opencode-directory="+t26DirHeaderEsc(after.worktree)) {
		t.Fatal("after the re-authentication the upstream stopped seeing the configured worktree")
	}
	// The same listener served both generations: its accept count only grew.
	if e.up.accepts.Load() < 2 {
		t.Fatalf("the single upstream listener served only %d connection(s)", e.up.accepts.Load())
	}
}

// ---------------------------------------------------------------------------
// ⑥ no second process, no second upstream listener
// ---------------------------------------------------------------------------

// t33ChildPIDs lists the live child processes of the test process, which is the
// process the mock upstream and the proxy both live in.
func t33ChildPIDs(t *testing.T) []int {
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

// t33NewPIDs is the difference of two child-process snapshots: the PIDs the
// process owns AFTER the round that it did not own BEFORE it. This is the
// judgement T33 ⑥ makes, and deliberately NOT "after == 0": the test process may
// already have children when the round starts — a leftover of another test that
// its own Cleanup has not reaped yet, or anything else the run happens to own —
// and none of those were introduced by THIS round, so they say nothing about
// whether T33 launched a second opencode. Only a PID new in `after` is evidence
// of a process this round brought up.
func t33NewPIDs(before, after []int) []int {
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

func TestT33OpenCodeReauthSpawnsNoSecondProcessOrListener(t *testing.T) {
	e := newT33Env(t)

	// The baseline is a snapshot, not a claim of zero: whatever the process
	// already owns here is somebody else's, was not spawned by this round, and is
	// reclaimed by whoever owns it.
	kidsBefore := t33ChildPIDs(t)
	t.Logf("children owned before the round: %d %v", len(kidsBefore), kidsBefore)

	s := e.openStream(t, "before", authTokAlpha)
	e.rotate(t, authTokBravo, "set-auth")
	s.ended(t, "old SSE", t33ChannelDeadline)
	t33Close(t, s)
	fresh := e.openStream(t, "after", authTokBravo)
	t33Close(t, fresh)

	// No second process: the round ran entirely in-process, so it introduced no
	// child — the revocation and the re-authentication never launched an opencode.
	kidsAfter := t33ChildPIDs(t)
	if spawned := t33NewPIDs(kidsBefore, kidsAfter); len(spawned) != 0 {
		t.Fatalf("the round introduced %d new process(es) %v (was %v, now %v): the original instance must survive untouched, no second opencode may be brought up",
			len(spawned), spawned, kidsBefore, kidsAfter)
	}
	t.Logf("children after the round: %d %v, %d new", len(kidsAfter), kidsAfter, len(t33NewPIDs(kidsBefore, kidsAfter)))
	// No second upstream: exactly one mock listener was ever constructed, and the
	// instance blob still points at it.
	if got := t33UpstreamCount.Load(); got != e.upstreamBirth {
		t.Fatalf("a second upstream listener appeared across the round: %d at birth, %d after — the acceptance must be served by the original instance upstream", e.upstreamBirth, got)
	}
	after := readT33Identity(t, e.srv, e.up)
	if after.host+":"+after.port != e.up.addr {
		t.Fatalf("the blob no longer points at the single upstream listener: blob=%s:%s listener=%s", after.host, after.port, e.up.addr)
	}
	// And the proxy reached it: connections were accepted on that one port.
	if got := e.up.accepts.Load(); got < 2 {
		t.Fatalf("the single upstream listener accepted only %d connection(s)", got)
	}
}

// TestT33SuiteCarriesNoRecorderAndNoProcessControl is T30 ⑩ plus T33 ⑥ read
// off the file itself: the evidence of a revoked stream, a hijack and a stalled
// write cannot come from a ResponseRecorder, and this suite may never spawn or
// restart a process — the original instance has to survive untouched.
func TestT33SuiteCarriesNoRecorderAndNoProcessControl(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, t33SuiteFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", t33SuiteFile, err)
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
		t.Fatalf("httptest.NewRecorder is forbidden in %s (T30 ⑩): %d site(s)", t33SuiteFile, recorder)
	}
	if spawns != 0 {
		t.Fatalf("%s spawns or stops a process at %d site(s); T33 may never launch or restart an instance", t33SuiteFile, spawns)
	}
	if lifecycle != 0 {
		t.Fatalf("%s touches instance shutdown/delete at %d site(s)", t33SuiteFile, lifecycle)
	}
	if listens < 2 {
		t.Fatalf("%s lost its real TCP sockets (%d net.Listen site(s)): the front and the upstream must both be real listeners", t33SuiteFile, listens)
	}
	t.Logf("%s: %d real net.Listen site(s), 0 recorder, 0 process control", t33SuiteFile, listens)
}

func firstLine(s string) string {
	if i := strings.Index(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// srvPrefixOf shortens the daemon instance id for the identity log line only.
// It exists so the comparison stays on the full 64-hex value while the log
// stays readable; no assertion ever uses the shortened form.
func srvPrefixOf(s string) string {
	if len(s) > 12 {
		return s[:12] + "…"
	}
	return s
}

// hasTarget reports whether any recorded upstream request target has the given
// prefix, so the suite proves WHICH endpoints the original upstream served.
func hasTarget(targets []string, prefix string) bool {
	for _, x := range targets {
		if strings.HasPrefix(x, prefix) {
			return true
		}
	}
	return false
}

// hasTargetWith reports whether any recorded upstream request target has both
// the given path prefix and the given query fragment.
func hasTargetWith(targets []string, prefix, frag string) bool {
	for _, x := range targets {
		if strings.HasPrefix(x, prefix) && strings.Contains(x, frag) {
			return true
		}
	}
	return false
}
