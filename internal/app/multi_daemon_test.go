package app

// T52 — multi-daemon and Portal session isolation integration acceptance
// (TASK.md T52, PLAN §2.5 第 3/9/11 条, §4.3.1 第 8 条; precedents T28 dual
// Server / T33 identity matrix / T44 production ProxyStarter listener / T45
// dsh lease shape / T51 portal lease + Cookie attributes).
//
// HONEST SCOPE (T52 禁止项 第 1 条): everything below runs in ONE process —
// two real app.Server instances (New + Start, real TCP listeners), two real
// dsh production ProxyStarter listeners, two real Portal instances owned by
// those Servers (Start with PortalPort > 0). NO extra OS process is spawned
// and none is claimed: the same-process two-Server shape is the sanctioned
// precedent of T28 (instance_id_test.go) and T44.
//
// The fixture binds the NON-LOOPBACK IPv4 of this host (T44's bindIP
// precedent) because withAuth bypasses loopback clients by production design
// (app.go:5732) — binding the loopback address would test nothing about the
// gate. That also makes the isolation real in the way §2.5 第 9 条 means:
// Cookies are shared by HOST, not by port, so ONE cookie jar on this host
// holds main/dsh/portal Cookies of BOTH daemons at once and they must not
// overwrite each other (six dimensions: mw_main_A/mw_main_B, mw_dsh_A/B,
// mw_portal_A/B).
//
// Credentials (T12a): ONE synthetic master token for both daemons, seeded
// via ClientAuthToken(+Set) so EACH daemon writes it into its OWN
// per-process token file (TestMain's temp root; AGENTS §8 — the real
// user config dir is never read or written; HOME and XDG_CONFIG_HOME /
// XDG_DATA_HOME are redirected to temp dirs, which on both macOS and Linux
// isolates the daemon data dir AND the Portal registry). OpencodeAuthToken
// is a DECOY that no client gate reads
// (§2.3 第 1 条). Neither Config credential nor the legacy global auth.json
// is a gate source any more.
// No cookie value, lease value or token ever reaches a failure message: names,
// booleans, segment counts and lengths only (T16/T51 digest discipline).
//
// Deliberately NOT claimed here: the WS 4401 / SSE auth_expired byte teardown
// of a cookie-expired long connection (T17/T19 own it — this file shows the
// gate refusing new requests on a severed session and a foreign daemon's live
// connection answering on the same socket); the real multi-process sandbox;
// anything about the frozen iPadOS UI.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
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
)

const (
	t52SuiteFile = "multi_daemon_test.go"
	t52Master    = "t52-shared-master-AAAA"  // ONE master token, TWO daemons
	t52Rotated   = "t52-rotated-master-BBBB" // the set-auth rotation
	t52Decoy     = "t52-startup-decoy-CCCC"  // OpencodeAuthToken: no client gate reads it
)

// ---------------------------------------------------------------------------
// fixtures
// ---------------------------------------------------------------------------

// t52Clock is the per-daemon hand-driven lease clock (T16/T45 shape; the
// daemon's own authLeaseClock seam). It starts at the real wall clock so the
// components that keep their own clock — the dsh proxy and the Portal, whose
// LeaseClock stays nil in production wiring — agree with it at assembly time.
type t52Clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *t52Clock) fn() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *t52Clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// t52Daemon is one REAL daemon of the acceptance: a Server built by New() and
// really started, its production dsh ProxyStarter listener really bound, and
// the Portal really started by Start() under the same audience.
type t52Daemon struct {
	name       string
	srv        *Server
	id         string
	mainAddr   string
	proxyAddr  string
	portalAddr string
	mainName   string
	dshName    string
	portalName string
	clock      *t52Clock
	upstream   []byte // the bytes only THIS daemon's upstream holds
	upAcc      atomic.Int32
}

// t52BindIP returns a bindable non-loopback IPv4 of this host (T44 precedent).
func t52BindIP(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("interface addrs: %v", err)
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.To4() == nil || ipn.IP.IsLoopback() {
			continue
		}
		return ipn.IP.String()
	}
	t.Skip("no bindable non-loopback IPv4; the remote gate cannot be reached over loopback (T44 precedent)")
	return ""
}

// t52CookieName resolves a production cookie name (never re-spelled here).
func t52CookieName(t *testing.T, purpose authn.Purpose, audience string) string {
	t.Helper()
	name, err := authn.CookieName(purpose, audience)
	if err != nil {
		t.Fatalf("authn.CookieName(%s): %v", purpose, err)
	}
	return name
}

// t52PortsOut is the suite's PORT LEDGER (仲裁 F1). freeTCPPortForTest frees
// its reservation the moment it closes, so two draws may name the same port
// again — and that collision is PERMANENT, not a race: a Portal binds
// 0.0.0.0:<p> while a LIVE main listener holds ip:<p>, so the Portal's
// claimerLoop would back off 10–15s forever and never win the port. No amount
// of waiting fixes a port another live socket owns, so every main and Portal
// port of this suite is drawn from one ledger that never re-issues.
var (
	t52PortsMu  sync.Mutex
	t52PortsOut = map[int]bool{}
)

func t52ReservePort(t *testing.T, what string) int {
	t.Helper()
	for i := 0; i < 300; i++ {
		ln, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatalf("reserve a free %s port: %v", what, err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		t52PortsMu.Lock()
		free := !t52PortsOut[port]
		if free {
			t52PortsOut[port] = true
		}
		t52PortsMu.Unlock()
		if free {
			return port
		}
	}
	t.Fatalf("no distinct free %s port after 300 draws", what)
	return 0
}

// t52StartDaemon assembles one daemon, ONCE, and on a Portal that cannot claim
// its port it tears the whole attempt down and rebuilds on FRESH ports
// (仲裁 F1: the first attempt's failure is not retried on the same collision).
func t52StartDaemon(t *testing.T, name, ip string) *t52Daemon {
	t.Helper()
	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		d, err := t52Assemble(t, name, ip)
		if err == nil {
			return d
		}
		lastErr = err
		t.Logf("%s: assembly attempt %d refused, rebuilding on fresh ports", name, attempt)
	}
	t.Fatalf("%s: assembly failed twice (last: %v)", name, lastErr)
	return nil
}

// t52Assemble is ONE assembly attempt: New (production entry, own minted
// audience) → Start (real listener + real Portal) → the production ProxyStarter
// listener over an in-process upstream holding unique bytes. Every resource it
// creates is registered for cleanup BEFORE any later step can fail, and a
// failed attempt shuts its own Server down so the retry starts clean.
func t52Assemble(t *testing.T, name, ip string) (*t52Daemon, error) {
	t.Helper()

	mainPort := t52ReservePort(t, "main")
	portalPort := t52ReservePort(t, "portal")
	if mainPort == portalPort {
		t.Fatalf("%s: the port ledger issued the same port twice", name)
	}

	srv, err := New(Config{
		ListenAddr: net.JoinHostPort(ip, strconv.Itoa(mainPort)),
		// T12a: both daemons are SEEDED with the same explicit client token,
		// but each writes it only to its OWN per-process file and loads it
		// only from there — shared file semantics are gone; cross-talk would
		// need to read the OTHER daemon's file. The opencode credential is a
		// decoy no client gate reads, so a cross-talk bug that fell back to a
		// config credential still cannot masquerade as correct here.
		ClientAuthToken:    t52Master,
		ClientAuthTokenSet: true,
		OpencodeAuthToken:  t52Decoy,
		PortalPort:         portalPort,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		return nil, fmt.Errorf("New(): %w", err)
	}
	t.Cleanup(srv.Shutdown)

	d := &t52Daemon{
		name:       name,
		srv:        srv,
		id:         srv.DaemonInstanceID(),
		mainName:   t52CookieName(t, authn.PurposeMain, srv.DaemonInstanceID()),
		dshName:    t52CookieName(t, authn.PurposeDsh, srv.DaemonInstanceID()),
		portalName: t52CookieName(t, authn.PurposePortal, srv.DaemonInstanceID()),
		clock:      &t52Clock{now: time.Now().UTC().Truncate(time.Second)},
		upstream:   []byte("t52-upstream-" + name + "-unique-payload"),
	}
	// The lease clock is armed BEFORE Start, so no served request races it.
	srv.authLeaseClock = d.clock.fn
	if res := srv.authInitialize(); !res.OK {
		return nil, fmt.Errorf("auth baseline: ok=%v", res.OK)
	}

	startedURL, err := srv.Start()
	if err != nil {
		return nil, fmt.Errorf("Start(): %w", err)
	}
	// Start() reports its address as 127.0.0.1 by design (app.go's URL line),
	// but THIS listener is bound on the non-loopback host — the address the
	// acceptance must dial, because the loopback address would never reach the
	// remote gate at all (§2.5 第 9 条 only bites across a shared host).
	if isLoopbackHost(ip) {
		t.Fatalf("%s: the acceptance must bind a non-loopback host, got %q", name, ip)
	}
	_, boundPort, err := net.SplitHostPort(srv.cfg.ListenAddr)
	if err != nil {
		return nil, fmt.Errorf("listen addr: %w", err)
	}
	if boundPort != strconv.Itoa(mainPort) {
		t.Fatalf("%s: the listener moved to port %s, the ledger asked for %d", name, boundPort, mainPort)
	}
	d.mainAddr = net.JoinHostPort(ip, boundPort)
	if err := t52WaitTCP(d.mainAddr, 10*time.Second); err != nil {
		return nil, fmt.Errorf("main listener on %s: %w", d.mainAddr, err)
	}
	_ = startedURL

	// The PRODUCTION dsh proxy listener (T44 shape): New already installed
	// Proxy.ClientToken and Proxy.RemoteBind over this daemon's centre BEFORE
	// capturing ProxyStarterFn (app.go:715), and dshProxyConfig already set
	// RequireToken + BindHost from the non-loopback ListenAddr — asserted,
	// not assumed.
	if !srv.dshDrv.Proxy.RequireToken {
		t.Fatalf("%s: the dsh proxy of a non-loopback listener must run the mandatory gate", name)
	}
	if srv.dshDrv.Proxy.BindHost != ip {
		t.Fatalf("%s: dsh proxy binds %q, want the listener host", name, srv.dshDrv.Proxy.BindHost)
	}
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("upstream listen: %w", err)
	}
	t.Cleanup(func() { _ = upLn.Close() })
	upHost, upPort, _ := net.SplitHostPort(upLn.Addr().String())
	body := d.upstream
	go func() {
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d.upAcc.Add(1)
			_, _ = w.Write(body)
		})
		_ = http.Serve(upLn, h)
	}()

	prodHost, prodPort, closeFn, err := srv.dshDrv.ProxyStarter(&dsh_web.Handle{}, upHost, upPort)
	if err != nil {
		return nil, fmt.Errorf("ProxyStarter: %w", err)
	}
	if closeFn == nil {
		return nil, fmt.Errorf("ProxyStarter handed back no closeFn")
	}
	t.Cleanup(closeFn) // closed ONLY at cleanup — never on an expiry path
	d.proxyAddr = net.JoinHostPort(prodHost, prodPort)

	// The Portal claims its port from a loop with a jittered FIRST bind (up to
	// 5s) and a 10–15s backoff after a lost round, so the acceptance window is
	// ≥25s — one full retry plus jitter (仲裁 F1). A window that expires is a
	// real collision, not slowness, so the CALLER rebuilds the daemon on fresh
	// ports instead of dialling a port a live socket owns forever.
	d.portalAddr = net.JoinHostPort(ip, strconv.Itoa(srv.cfg.PortalPort))
	if srv.portal == nil {
		return nil, fmt.Errorf("Start() with PortalPort > 0 did not bring the Portal up")
	}
	if err := t52WaitPortal("http://"+d.portalAddr+"/api/csrf-token", 25*time.Second); err != nil {
		srv.Shutdown() // release THIS attempt's sockets before the retry
		return nil, fmt.Errorf("portal on %s: %w", d.portalAddr, err)
	}
	return d, nil
}

// t52WaitPortal is the Portal's readiness probe, and it is a ROUTE probe, not
// a dial: M1 proved that when the Portal loses a port to a live main listener
// the dial still succeeds (the port is open — just not by the Portal) and only
// the first request exposes the collision as a 404. Waiting for the Portal's
// own /api/csrf-token to answer 200 turns that silent collision into a failed
// window, which is what makes the rebuild-on-fresh-port path reachable.
func t52WaitPortal(target string, window time.Duration) error {
	deadline := time.Now().Add(window)
	last := 0
	for time.Now().Before(deadline) {
		resp, err := http.Get(target)
		if err == nil {
			last = resp.StatusCode
			_ = resp.Body.Close()
			if last == http.StatusOK {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("the portal route never answered 200 within %v (last status %d)", window, last)
}

// t52WaitTCP dials until the listener accepts or the window runs out.
func t52WaitTCP(addr string, window time.Duration) error {
	deadline := time.Now().Add(window)
	var err error
	for time.Now().Before(deadline) {
		var c net.Conn
		c, err = net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("listener never came up within %v (%v)", window, err)
}

// t52Env is the whole acceptance fixture: the shared token file, ONE cookie
// jar for the whole host, and the two daemons A and B.
type t52Env struct {
	t      *testing.T
	ip     string
	jar    *cookiejar.Jar
	client *http.Client
	a      *t52Daemon
	b      *t52Daemon
}

func t52EnvFor(t *testing.T) *t52Env {
	t.Helper()
	ip := t52BindIP(t)
	// Isolate the daemon data dir AND the Portal registry on macOS
	// ($HOME/Library/Application Support) and Linux (XDG_CONFIG_HOME) alike
	// (AGENTS §8): the real user config dir is never touched.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	configBase, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	if !strings.HasPrefix(configBase, home+string(os.PathSeparator)) {
		t.Fatalf("user config dir %q is outside temp HOME %q", configBase, home)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	e := &t52Env{
		t:   t,
		ip:  ip,
		jar: jar,
		client: &http.Client{
			Jar:     jar,
			Timeout: 15 * time.Second,
			// Inspect every hop: the plant happens on the 302s too.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	e.a = t52StartDaemon(t, "A", ip)
	e.b = t52StartDaemon(t, "B", ip)
	for _, d := range []*t52Daemon{e.a, e.b} {
		if !strings.HasPrefix(d.srv.dataDir, home+string(os.PathSeparator)) {
			t.Fatalf("daemon %s data dir %q is outside temp HOME %q", d.name, d.srv.dataDir, home)
		}
	}
	if e.a.id == e.b.id {
		t.Fatal("two Servers in one process share an audience (T28 baseline broken)")
	}
	return e
}

// ---------------------------------------------------------------------------
// requests — every one over a REAL socket; the jar is the shared host jar.
// ---------------------------------------------------------------------------

// t52Resp is a compact response record that never carries a credential.
type t52Resp struct {
	code       int
	setCookies []string // raw Set-Cookie lines — CHECKED, never printed
	body       []byte
}

func (r t52Resp) digest() string {
	out := make([]string, 0, len(r.setCookies))
	for _, raw := range r.setCookies {
		head, attrs, _ := strings.Cut(raw, ";")
		name, value, _ := strings.Cut(head, "=")
		out = append(out, fmt.Sprintf("%s(v1=%t,segs=%d,len=%d,attrs=%q)", name, strings.HasPrefix(value, "v1."), strings.Count(value, ".")+1, len(value), strings.TrimSpace(attrs)))
	}
	return strings.Join(out, " | ")
}

// t52Do runs a request over the real socket and drains/closes it.
func t52Do(t *testing.T, c *http.Client, method, target, cookie string, body io.Reader, ctype string) t52Resp {
	t.Helper()
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatalf("new request %s: %v", target, err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	// Every row of this suite speaks like an API client, so a refusal is a
	// 401 and never a 302 login redirect; the browser-navigation ruling of
	// §5.F 第 2 条 is owned and pinned by T16, not re-tried here.
	req.Header.Set("Accept", "application/json")
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s: %v", target, err)
	}
	return t52Resp{code: resp.StatusCode, setCookies: resp.Header.Values("Set-Cookie"), body: b}
}

func (e *t52Env) url(d *t52Daemon, path string) string {
	return "http://" + d.mainAddr + path
}
func (e *t52Env) proxyURL(d *t52Daemon, rawQuery string) string {
	u := "http://" + d.proxyAddr + "/"
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	return u
}
func (e *t52Env) portalURL(d *t52Daemon, path string) string {
	return "http://" + d.portalAddr + path
}

// t52MainLogin posts the real login form and returns the response (302 + the
// per-daemon main lease cookie + the legacy clear).
func (e *t52Env) mainLogin(d *t52Daemon) t52Resp {
	e.t.Helper()
	form := url.Values{"token": {t52Master}, "next": {"/worktrees"}}.Encode()
	req, err := http.NewRequest(http.MethodPost, e.url(d, "/login"), strings.NewReader(form))
	if err != nil {
		e.t.Fatalf("login request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://"+d.mainAddr)
	req.Header.Set("Accept", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("login %s: %v", d.name, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return t52Resp{code: resp.StatusCode, setCookies: resp.Header.Values("Set-Cookie"), body: b}
}

// t52MainAPI is an authenticated API GET riding whichever cookies the jar
// holds for this host (the gate decides, over the real socket).
func (e *t52Env) mainAPI(d *t52Daemon, cookie string) t52Resp {
	e.t.Helper()
	return t52Do(e.t, e.client, http.MethodGet, e.url(d, "/api/worktrees"), cookie, nil, "")
}

// t52API is the same call on a CLIENT WITH NO JAR: only the explicit cookie
// authenticates, which is what a cross-daemon row of the matrix needs.
func (e *t52Env) apiNoJar(d *t52Daemon, cookie string) t52Resp {
	e.t.Helper()
	bare := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return t52Do(e.t, bare, http.MethodGet, e.url(d, "/api/worktrees"), cookie, nil, "")
}

// t52PortalCall hits a Portal route over the real socket; cookie == "" means
// the client's own jar decides.
func (e *t52Env) portalCall(d *t52Daemon, method, path, cookie string, body io.Reader, ctype string, jarless bool) t52Resp {
	e.t.Helper()
	c := e.client
	if jarless {
		c = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return t52Do(e.t, c, method, e.portalURL(d, path), cookie, body, ctype)
}

// t52PortalLogin runs the dashboard login (CSRF then /api/auth) and returns
// the response that plants this holder's portal lease.
func (e *t52Env) portalLogin(d *t52Daemon) t52Resp {
	e.t.Helper()
	csrf := t52PortalCsrf(e.t, e.client, e.portalURL(d, "/api/csrf-token"))
	body := `{"token":"` + t52Master + `","csrf_token":"` + csrf + `"}`
	return e.portalCall(d, http.MethodPost, "/api/auth", "", strings.NewReader(body), "application/json", false)
}

// t52PortalCsrf mints a CSRF token over the real socket (the jar keeps the
// matching mw_csrf cookie).
// The Portal's CSRF mint is one per second per client IP (production
// limiter); this fixture and its portals share one host, so the suite waits
// out the window instead of loosening the limiter.
func t52PortalCsrf(t *testing.T, c *http.Client, target string) string {
	t.Helper()
	var resp t52Resp
	for i := 0; i < 8; i++ {
		resp = t52Do(t, c, http.MethodGet, target, "", nil, "")
		if resp.code == http.StatusOK {
			break
		}
		if resp.code != http.StatusTooManyRequests {
			t.Fatalf("csrf-token: status=%d", resp.code)
		}
		time.Sleep(1100 * time.Millisecond)
	}
	if resp.code != http.StatusOK {
		t.Fatalf("csrf-token: status=%d after waiting out the one-per-second window", resp.code)
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(resp.body, &out); err != nil {
		t.Fatalf("csrf body: %v", err)
	}
	if out.CSRFToken == "" {
		t.Fatal("empty csrf token")
	}
	return out.CSRFToken
}

// t52ProxyNav navigates the PRODUCTION dsh listener; with a lease it is the
// first iframe navigation (plant + strip-302), without it the plain follow-up.
func (e *t52Env) proxyNav(d *t52Daemon, lease string, jarless bool) t52Resp {
	e.t.Helper()
	c := e.client
	if jarless {
		c = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	q := ""
	if lease != "" {
		q = authq.LeaseQueryParam + "=" + url.QueryEscape(lease)
	}
	return t52Do(e.t, c, http.MethodGet, e.proxyURL(d, q), "", nil, "")
}

// t52MintDshLease mints the one-shot dsh lease through the PRODUCTION mint
// the iframe bootstrap uses, riding this daemon's real main-lease cookie.
func (e *t52Env) mintDshLease(d *t52Daemon, mainLease string) string {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.url(d, "/"), nil)
	if err != nil {
		e.t.Fatalf("mint request: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: d.mainName, Value: mainLease})
	lease, ok := d.srv.dshBootstrapLease(req, t52Master)
	if !ok {
		e.t.Fatalf("%s: the production dsh mint refused a valid main lease", d.name)
	}
	return lease
}

// t52JarMap is the cookie jar of this host as a name → value map (values are
// held for comparison only; the helpers below never print them).
func (e *t52Env) jarMap() map[string]string {
	out := map[string]string{}
	for _, c := range e.jar.Cookies(&url.URL{Scheme: "http", Host: e.ip}) {
		out[c.Name] = c.Value
	}
	return out
}

// t52JarNames lists the myworktree cookie names the jar holds for the host.
func (e *t52Env) jarNames() []string {
	var names []string
	for name := range e.jarMap() {
		if strings.HasPrefix(name, "mw_") {
			names = append(names, name)
		}
	}
	return names
}

// t52RawNames lists the cookie names a response planted.
func t52RawNames(lines []string) []string {
	out := []string{}
	for _, raw := range lines {
		head, _, _ := strings.Cut(raw, ";")
		name, _, _ := strings.Cut(head, "=")
		out = append(out, name)
	}
	return out
}

// loginBoth logs the jar into both daemons' main sites and returns the two
// minted main leases.
func (e *t52Env) loginBoth() (string, string) {
	e.t.Helper()
	ra, rb := e.mainLogin(e.a), e.mainLogin(e.b)
	if ra.code != http.StatusFound || rb.code != http.StatusFound {
		e.t.Fatalf("main logins: A=%d B=%d, want 302/302", ra.code, rb.code)
	}
	ca, cb := e.jarMap()[e.a.mainName], e.jarMap()[e.b.mainName]
	if ca == "" || cb == "" {
		e.t.Fatalf("both main leases must be in the host jar: %v", e.jarNames())
	}
	return ca, cb
}

// loginAllFull logs both mains, navigates both production dsh listeners and
// logs into both Portals, so all SIX cookies live in the one host jar.
func (e *t52Env) loginAllFull() {
	e.t.Helper()
	ca, cb := e.loginBoth()
	for _, d := range []*t52Daemon{e.a, e.b} {
		lease := e.mintDshLease(d, map[*t52Daemon]string{e.a: ca, e.b: cb}[d])
		if nav := e.proxyNav(d, "", true); nav.code != http.StatusUnauthorized {
			e.t.Fatalf("%s proxy without a credential: status=%d want 401", d.name, nav.code)
		}
		nav := e.proxyNav(d, lease, false)
		if nav.code != http.StatusFound {
			e.t.Fatalf("%s proxy navigation with its dsh lease: status=%d want 302 (plant + strip): %s", d.name, nav.code, nav.digest())
		}
		if pl := e.portalLogin(d); pl.code != http.StatusOK {
			e.t.Fatalf("%s portal login: status=%d digest=%s", d.name, pl.code, pl.digest())
		}
	}
}

// ---------------------------------------------------------------------------
// ① six-dimension coexistence in ONE host cookie jar (§2.5 第 3/9 条)
// ---------------------------------------------------------------------------

func TestT52SixDaemonCookiesCoexistInOneHostJar(t *testing.T) {
	e := t52EnvFor(t)
	e.loginAllFull()

	jar := e.jarMap()
	want := []string{e.a.mainName, e.b.mainName, e.a.dshName, e.b.dshName, e.a.portalName, e.b.portalName}
	seen := map[string]bool{}
	for _, n := range want {
		if _, dup := seen[n]; dup {
			t.Fatalf("the expectation itself repeats %s", n)
		}
		seen[n] = true
		if v, ok := jar[n]; !ok || v == "" {
			t.Fatalf("cookie %s is missing from the shared host jar; jar holds %v", n, e.jarNames())
		}
	}
	// Six distinct names — no purpose/audience collision anywhere.
	if len(seen) != 6 {
		t.Fatalf("six distinct cookie names expected, got %v", want)
	}
	// Six distinct VALUES: B's mint never overwrote A's (§2.5 第 3 条).
	for i := 0; i < len(want); i++ {
		for j := i + 1; j < len(want); j++ {
			if jar[want[i]] == jar[want[j]] {
				t.Fatalf("cookies %s and %s carry the same value", want[i], want[j])
			}
		}
	}
	// Each cookie verifies ONLY under its own purpose + audience (§2.5 第 1 条).
	for _, d := range []*t52Daemon{e.a, e.b} {
		other := e.b
		if d == e.b {
			other = e.a
		}
		for purpose, name := range map[authn.Purpose]string{authn.PurposeMain: d.mainName, authn.PurposeDsh: d.dshName, authn.PurposePortal: d.portalName} {
			if _, err := authn.VerifyLease(t52Master, jar[name], purpose, d.id, nil); err != nil {
				t.Fatalf("%s %s lease must verify under its own audience: %v", d.name, purpose, err)
			}
			if _, err := authn.VerifyLease(t52Master, jar[name], purpose, other.id, nil); err == nil {
				t.Fatalf("%s %s lease verifies under ANOTHER daemon's audience", d.name, purpose)
			}
			if _, err := authn.VerifyLease(t52Master, jar[d.mainName], purpose, d.id, nil); purpose != authn.PurposeMain && err == nil {
				t.Fatalf("main lease accepted as purpose %s on %s", purpose, d.name)
			}
		}
	}
	// The master token never enters a cookie, and every legacy mw_token that
	// was touched is a Max-Age=0 clear on Path=/ (§2.5 第 3 条).
	ra, rb := e.mainLogin(e.a), e.mainLogin(e.b)
	for _, r := range []t52Resp{ra, rb} {
		for _, raw := range r.setCookies {
			if strings.Contains(raw, t52Master) {
				t.Fatal("a cookie carries the master token")
			}
			if strings.HasPrefix(raw, "mw_token=") && !(strings.Contains(raw, "Max-Age=0") && strings.Contains(raw, "Path=/")) {
				t.Fatalf("the legacy mw_token must be cleared on Path=/ with Max-Age=0; digest=%s", r.digest())
			}
		}
	}
	// The A/B cookie NAMES differ per daemon by construction of the same
	// production name function (§2.5 第 9 条).
	if e.a.mainName == e.b.mainName || e.a.dshName == e.b.dshName || e.a.portalName == e.b.portalName {
		t.Fatal("two daemons produced the same cookie name")
	}
}

// ---------------------------------------------------------------------------
// ② A expiring severs A only (§2.5 第 2/6/9 条, §4.3.1 第 2 条)
// ---------------------------------------------------------------------------

func TestT52ExpiredMainLeaseSeversOnlyDaemonA(t *testing.T) {
	e := t52EnvFor(t)
	e.loginAllFull()

	// Both daemons answer on the real socket, and each keeps an ESTABLISHED
	// keep-alive connection that stays open across the expiry below.
	rawA, err := net.Dial("tcp", e.a.mainAddr)
	if err != nil {
		t.Fatalf("dial A: %v", err)
	}
	defer rawA.Close()
	rawB, err := net.Dial("tcp", e.b.mainAddr)
	if err != nil {
		t.Fatalf("dial B: %v", err)
	}
	defer rawB.Close()
	bufA, bufB := bufio.NewReader(rawA), bufio.NewReader(rawB)
	if got := keepAliveGet(t, rawA, bufA, e.a.mainAddr, e.jarCookie(e.a.mainName)); got != http.StatusOK {
		t.Fatalf("A before expiry: status=%d want 200", got)
	}
	if got := keepAliveGet(t, rawB, bufB, e.b.mainAddr, e.jarCookie(e.b.mainName)); got != http.StatusOK {
		t.Fatalf("B before expiry: status=%d want 200", got)
	}

	// Only A's clock runs past the signed expiry (fixed 24h, never slid).
	e.a.clock.advance(24*time.Hour + time.Second)

	if got := e.mainAPI(e.a, "").code; got != http.StatusUnauthorized {
		t.Fatalf("A after its own expiry: status=%d want 401", got)
	}
	if got := e.mainAPI(e.b, "").code; got != http.StatusOK {
		t.Fatalf("B must be untouched by A's expiry: status=%d want 200", got)
	}
	// The EXISTING connection to B keeps working after A expired.
	if got := keepAliveGet(t, rawB, bufB, e.b.mainAddr, e.jarCookie(e.b.mainName)); got != http.StatusOK {
		t.Fatalf("B's next request on its existing connection: status=%d want 200", got)
	}
	// A's established socket is severed at the gate: the session ends, the
	// next request on the SAME connection is refused (the byte-level 4401/SSE
	// teardown of a long connection is T17/T19's, deliberately not claimed).
	if got := keepAliveGet(t, rawA, bufA, e.a.mainAddr, e.jarCookie(e.a.mainName)); got != http.StatusUnauthorized {
		t.Fatalf("A's next request on its existing connection: status=%d want 401", got)
	}
	// Every surface of B stays alive across A's expiry (§2.5 第 5/9 条). The
	// dsh listener and the Portal verify on their OWN real clocks (their
	// LeaseClock stays nil in production wiring), so the injected-clock rows
	// of the dsh lease expiry live in T45/T46, not here.
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusOK {
		t.Fatalf("B's portal session must survive A's expiry: status=%d want 200", got)
	}
	if got := e.proxyNav(e.b, "", false).code; got != http.StatusOK {
		t.Fatalf("B's dsh session must survive A's expiry: status=%d want 200 (upstream bytes below)", got)
	}
}

// jarCookie renders ONE named cookie from the jar as an explicit header, so
// a cross-daemon row cannot accidentally ride the jar.
func (e *t52Env) jarCookie(name string) string {
	v := e.jarMap()[name]
	if v == "" {
		e.t.Fatalf("the jar holds no %s yet", name)
	}
	return name + "=" + v
}

// keepAliveGet sends one GET over an ESTABLISHED connection, drains the body
// by Content-Length and reports the status — proving the socket itself is
// still serving the next request on the SAME connection.
func keepAliveGet(t *testing.T, c net.Conn, r *bufio.Reader, host, cookie string) int {
	t.Helper()
	req := "GET /api/worktrees HTTP/1.1\r\nHost: " + host + "\r\nAccept: application/json\r\nCookie: " + cookie + "\r\nConnection: keep-alive\r\n\r\n"
	if _, err := c.Write([]byte(req)); err != nil {
		t.Fatalf("write on the established connection: %v", err)
	}
	// Read the header block, remembering the body length to drain, so the next
	// request on this connection is not mis-framed.
	line, err := r.ReadString('\n')
	if err != nil {
		t.Fatalf("read the status line: %v", err)
	}
	body := -1
	for {
		h, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read headers: %v", err)
		}
		trimmed := strings.TrimRight(h, "\r\n")
		if trimmed == "" {
			break
		}
		if name, value, ok := strings.Cut(trimmed, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, cerr := strconv.Atoi(strings.TrimSpace(value))
			if cerr != nil {
				t.Fatalf("Content-Length %q: %v", value, cerr)
			}
			body = n
		}
	}
	if body > 0 {
		buf := make([]byte, body)
		if _, err := io.ReadFull(r, buf); err != nil {
			t.Fatalf("drain the body: %v", err)
		}
	}
	parts := strings.Fields(line)
	if len(parts) < 2 {
		t.Fatalf("malformed status line %q", line)
	}
	code, err := strconv.Atoi(parts[1])
	if err != nil {
		t.Fatalf("status %q: %v", parts[1], err)
	}
	return code
}

// ---------------------------------------------------------------------------
// ③ a restarted daemon refuses its own old leases; B is untouched (§2.5 第 8 条)
// ---------------------------------------------------------------------------

func TestT52RestartedDaemonRefusesItsOwnOldLease(t *testing.T) {
	e := t52EnvFor(t)
	ca, cb := e.loginBoth()
	leaseA := e.mintDshLease(e.a, ca)
	if nav := e.proxyNav(e.a, leaseA, false); nav.code != http.StatusFound {
		t.Fatalf("A proxy navigation before the restart: status=%d want 302", nav.code)
	}
	if nav := e.proxyNav(e.b, e.mintDshLease(e.b, cb), false); nav.code != http.StatusFound {
		t.Fatalf("B proxy navigation before the restart: status=%d want 302", nav.code)
	}
	if pl := e.portalLogin(e.a); pl.code != http.StatusOK {
		t.Fatalf("A portal login before the restart: status=%d", pl.code)
	}
	portalLeaseA := e.jarMap()[e.a.portalName]
	if portalLeaseA == "" {
		t.Fatalf("A portal lease missing: %v", e.jarNames())
	}
	if pl := e.portalLogin(e.b); pl.code != http.StatusOK {
		t.Fatalf("B portal login before the restart: status=%d digest=%s", pl.code, pl.digest())
	}
	portalLeaseB := e.jarMap()[e.b.portalName]
	if portalLeaseB == "" {
		t.Fatalf("B's portal lease is missing from the host jar: %v", e.jarNames())
	}

	_ = e.jarCookie(e.b.mainName)
	oldID := e.a.id
	e.a.srv.Shutdown() // the daemon exits: its listener, pollers and Portal go

	// The restart is another New()+Start() in this process (§2.5 第 8 条:
	// audience = process lifecycle ID, so a rebuild is a NEW audience).
	restarted := t52StartDaemon(t, "A-restarted", e.ip)
	if restarted.id == oldID {
		t.Fatal("the rebuilt daemon kept the previous audience")
	}

	if got := t52Do(t, noJar(), http.MethodGet, e.url(restarted, "/api/worktrees"), e.a.mainName+"="+ca, nil, "").code; got != http.StatusUnauthorized {
		t.Fatalf("the old audience's main lease at the restarted daemon: status=%d want 401", got)
	}
	if got := t52Do(t, noJar(), http.MethodGet, e.proxyURL(restarted, ""), restarted.dshName+"="+leaseA, nil, "").code; got != http.StatusUnauthorized {
		t.Fatalf("the old audience's dsh cookie at the restarted daemon's proxy: status=%d want 401", got)
	}
	if got := t52Do(t, noJar(), http.MethodGet, e.portalURL(restarted, "/api/list"), restarted.portalName+"="+portalLeaseA, nil, "").code; got != http.StatusUnauthorized {
		t.Fatalf("the old audience's portal lease at the restarted daemon's Portal: status=%d want 401", got)
	}
	// B is untouched across the restart: main, dsh and portal all still serve
	// on their own established credentials (§2.5 第 8/9 条).
	if got := e.mainAPI(e.b, "").code; got != http.StatusOK {
		t.Fatalf("B main across A's restart: status=%d want 200", got)
	}
	if got := e.proxyNav(e.b, "", false).code; got != http.StatusOK {
		t.Fatalf("B dsh across A's restart: status=%d want 200", got)
	}
	// B's dashboard is asserted UNCONDITIONALLY (仲裁 F5): the earlier fatal on
	// the login attempt and these two rows are what keep ③ from silently
	// dropping the portal dimension when the session was never minted.
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusOK {
		t.Fatalf("B's dashboard across A's restart: status=%d want 200", got)
	}
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", e.b.portalName+"="+portalLeaseB, nil, "", true).code; got != http.StatusOK {
		t.Fatalf("B's own holder lease after A's restart: status=%d want 200", got)
	}
	// The restarted daemon only accepts a FRESH login, and its new cookies
	// coexist with B's in the same host jar.
	if got := t52Do(t, noJar(), http.MethodGet, e.url(restarted, "/api/worktrees"), restarted.mainName+"="+ca, nil, "").code; got == http.StatusOK {
		t.Fatal("the old lease value presented under the new cookie name authenticated")
	}
	rn := e.mainLoginAt(restarted)
	if rn.code != http.StatusFound {
		t.Fatalf("fresh login at the restarted daemon: status=%d", rn.code)
	}
	if _, ok := e.jarMap()[restarted.mainName]; !ok {
		t.Fatalf("the restarted daemon minted no main lease: %v", e.jarNames())
	}
	if e.jarMap()[e.b.mainName] != cb {
		t.Fatal("B's main lease changed across A's restart")
	}
}

func noJar() *http.Client {
	return &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// mainLoginAt logs into a daemon that is not part of the fixture pair.
func (e *t52Env) mainLoginAt(d *t52Daemon) t52Resp {
	e.t.Helper()
	form := url.Values{"token": {t52Master}, "next": {"/worktrees"}}.Encode()
	return t52Do(e.t, e.client, http.MethodPost, e.url(d, "/login"), "", strings.NewReader(form), "application/x-www-form-urlencoded")
}

// ---------------------------------------------------------------------------
// ④ Portal: holder audience only, Open URL bare, migration needs login,
//    logout/expiry never cross (§2.5 第 11 条, §4.3.1 第 8 条)
// ---------------------------------------------------------------------------

func TestT52PortalRecognisesOnlyItsHoldersAudience(t *testing.T) {
	e := t52EnvFor(t)
	e.loginAllFull()
	portalLeaseA := e.jarMap()[e.a.portalName]
	portalLeaseB := e.jarMap()[e.b.portalName]
	if portalLeaseA == "" || portalLeaseB == "" {
		t.Fatalf("both portals must hold a session: %v", e.jarNames())
	}

	// B's Portal refuses A's holder lease, and A's Portal answers its own.
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", e.a.portalName+"="+portalLeaseA, nil, "", true).code; got != http.StatusUnauthorized {
		t.Fatalf("A's portal lease at B's Portal: status=%d want 401", got)
	}
	if got := e.portalCall(e.a, http.MethodGet, "/api/list", e.a.portalName+"="+portalLeaseA, nil, "", true).code; got != http.StatusOK {
		t.Fatalf("A's own holder lease at A's Portal: status=%d want 200", got)
	}
	// Purpose isolation on the Portal surface: neither a main nor a dsh lease
	// opens a dashboard, even for the SAME daemon (§2.5 第 4 条).
	for _, bad := range []string{e.a.mainName + "=" + e.jarMap()[e.a.mainName], e.a.dshName + "=" + e.jarMap()[e.a.dshName]} {
		if got := e.portalCall(e.a, http.MethodGet, "/api/list", bad, nil, "", true).code; got != http.StatusUnauthorized {
			t.Fatalf("a non-portal credential at A's Portal (%s): status=%d want 401", bad[:strings.Index(bad, "=")], got)
		}
	}
	// A portal lease opens no main/dsh session on either daemon.
	if got := e.apiNoJar(e.a, e.a.portalName+"="+portalLeaseA).code; got != http.StatusUnauthorized {
		t.Fatalf("A's portal lease at A's main gate: status=%d want 401", got)
	}
	if got := t52Do(t, noJar(), http.MethodGet, e.proxyURL(e.a, ""), e.a.portalName+"="+portalLeaseA, nil, "").code; got != http.StatusUnauthorized {
		t.Fatalf("A's portal lease at A's dsh listener: status=%d want 401", got)
	}

	// Open URL: the served dashboard is a plain target-daemon URL with no
	// token, no lease and no handoff (§2.5 第 11 条, §4.3.1 第 8 条) — sliced
	// out of what the REAL listener actually served.
	root := e.portalCall(e.a, http.MethodGet, "/", "", nil, "", true)
	if root.code != http.StatusOK {
		t.Fatalf("portal root: status=%d want 200", root.code)
	}
	if len(root.setCookies) != 0 {
		t.Fatalf("the root page must plant no cookie: %s", root.digest())
	}
	src := string(root.body)
	i := strings.Index(src, "a.href =")
	if i < 0 {
		t.Fatal("the served dashboard carries no Open link")
	}
	href := src[i : strings.Index(src[i:], "\n")+i]
	for _, forbidden := range []string{"token", "mw_", "lease", "handoff"} {
		if strings.Contains(strings.ToLower(href), forbidden) {
			t.Fatalf("the Open link must carry no %q: %q", forbidden, href)
		}
	}
	// The stateless master-token API still lists BOTH daemons and mints
	// nothing — the dashboard sees two separate processes (§2.5 第 9 条).
	// T20's typed DTO is what this decodes now: exactly one scope=self row
	// (the holder) keeps its details, and every other process arrives as
	// scope=external with ONLY scope, repo_name and open_port present. The
	// holder-migration matrix over this schema is T22's, so this stays the
	// minimal decode.
	list := e.portalCall(e.a, http.MethodGet, "/api/list?token="+url.QueryEscape(t52Master), "", nil, "", true)
	if list.code != http.StatusOK || len(list.setCookies) != 0 {
		t.Fatalf("stateless token list: status=%d cookies=%s", list.code, list.digest())
	}
	var listDTO struct {
		Processes []struct {
			Scope      string `json:"scope"`
			RepoName   string `json:"repo_name"`
			OpenPort   int    `json:"open_port"`
			InstanceID string `json:"instance_id"`
			PID        int    `json:"pid"`
			Alive      bool   `json:"alive"`
		} `json:"processes"`
	}
	if err := json.Unmarshal(list.body, &listDTO); err != nil {
		t.Fatalf("decode the portal list: %v", err)
	}
	// The same body decoded as KEY SETS: the whitelist claim is about which
	// fields exist, which a struct decode cannot see (a missing field and a
	// zero field look identical there).
	var rawList struct {
		Processes []map[string]json.RawMessage `json:"processes"`
	}
	if err := json.Unmarshal(list.body, &rawList); err != nil {
		t.Fatalf("decode the portal list keys: %v", err)
	}
	if len(listDTO.Processes) < 2 || len(rawList.Processes) != len(listDTO.Processes) {
		t.Fatalf("the dashboard must list both daemons as separate processes: rows=%d", len(listDTO.Processes))
	}
	selfRows, externalRows := 0, 0
	for i, shaped := range listDTO.Processes {
		row := rawList.Processes[i]
		if shaped.Scope == "self" {
			selfRows++
			// Exactly one self, and it is the HOLDER: the same process the
			// portal lease was addressed to, listed as live with its own
			// details still present.
			if shaped.InstanceID != e.a.id {
				t.Fatalf("a self row names a process other than the holder: rows=%d", len(listDTO.Processes))
			}
			if !shaped.Alive {
				t.Fatalf("the live holder is listed as dead")
			}
			if shaped.PID <= 0 {
				t.Fatalf("the self row lost its own pid detail: rows=%d", len(listDTO.Processes))
			}
			continue
		}
		if shaped.Scope != "external" {
			t.Fatalf("a row carries scope %q, want self or external", shaped.Scope)
		}
		externalRows++
		// The name is the ONE detail external rows are allowed to share, so
		// it must be there; the withheld fields must be absent, not empty —
		// no instance_id and no alive (§2.4 table), so nothing downstream
		// can be tricked into judging another process.
		if shaped.RepoName == "" {
			t.Fatalf("an external row carries no repo_name")
		}
		for _, withheld := range []string{"instance_id", "alive"} {
			if _, present := row[withheld]; present {
				t.Fatalf("an external row carries the withheld field %q", withheld)
			}
		}
	}
	if selfRows != 1 {
		t.Fatalf("self rows = %d, want exactly one", selfRows)
	}
	if externalRows == 0 {
		t.Fatalf("the other daemon never appeared as an external row: rows=%d", len(listDTO.Processes))
	}

	// Migration: a session that moves to the other daemon has to log in —
	// A's lease is refused at B (above) and B's own login plants B's cookie.
	// Migration is pinned by the CSRF gate FIRST and the credential verdict
	// SECOND (仲裁 F4): a well-formed login body without a valid CSRF token is
	// 403, and the SAME shape with a VALID CSRF but the other daemon's holder
	// lease as the token is 401 — the migrated holder has to log in, and the
	// answer is never the vague "not 200".
	migNoCSRF := `{"token":"` + t52Master + `","csrf_token":"no-such-csrf"}`
	if got := e.portalCall(e.b, http.MethodPost, "/api/auth", "mw_csrf=no-such-csrf", strings.NewReader(migNoCSRF), "application/json", true).code; got != http.StatusForbidden {
		t.Fatalf("a migrated login without a valid CSRF token: status=%d want 403", got)
	}
	csrfB := t52PortalCsrf(t, noJar(), e.portalURL(e.b, "/api/csrf-token"))
	migForeign := `{"token":"` + portalLeaseA + `","csrf_token":"` + csrfB + `"}`
	if got := e.portalCall(e.b, http.MethodPost, "/api/auth", "mw_csrf="+csrfB, strings.NewReader(migForeign), "application/json", true).code; got != http.StatusUnauthorized {
		t.Fatalf("a valid CSRF plus ANOTHER daemon's holder lease as the token: status=%d want 401", got)
	}
	// Neither failed row may plant a session: B's held lease is byte-identical
	// after them, so nothing slid and nothing was minted by the refusals.
	if e.jarMap()[e.b.portalName] != portalLeaseB {
		t.Fatalf("a refused migration planted a new dashboard cookie for B")
	}
	csrfOK := t52PortalCsrf(t, noJar(), e.portalURL(e.b, "/api/csrf-token"))
	goodBody := `{"token":"` + t52Master + `","csrf_token":"` + csrfOK + `"}`
	if got := e.portalCall(e.b, http.MethodPost, "/api/auth", "mw_csrf="+csrfOK, strings.NewReader(goodBody), "application/json", true).code; got != http.StatusOK {
		t.Fatalf("a valid CSRF plus the correct master token must log in: status=%d want 200", got)
	}
	if pl := e.portalLogin(e.b); pl.code != http.StatusOK {
		t.Fatalf("explicit login at B after the attempted migration: status=%d", pl.code)
	}
	if e.jarMap()[e.b.portalName] == portalLeaseB {
		// Sliding mint on the same clock can repeat a byte-identical lease; the
		// contract to pin is the NAME and the audience, not a fresh value.
		if _, err := authn.VerifyLease(t52Master, e.jarMap()[e.b.portalName], authn.PurposePortal, e.b.id, nil); err != nil {
			t.Fatalf("B's re-minted lease must verify under B's audience: %v", err)
		}
	}

	// Portal logout clears ONLY the legacy mw_token and A's own portal cookie.
	csrf := t52PortalCsrf(t, e.client, e.portalURL(e.a, "/api/csrf-token"))
	lo := e.portalCall(e.a, http.MethodPost, "/api/logout", "", strings.NewReader(`{"csrf_token":"`+csrf+`"}`), "application/json", false)
	if lo.code != http.StatusOK {
		t.Fatalf("portal logout: status=%d want 200", lo.code)
	}
	for _, name := range t52RawNames(lo.setCookies) {
		switch name {
		case "mw_token", e.a.portalName, "mw_csrf":
		default:
			t.Fatalf("portal logout cleared %q — another subsystem's or another daemon's cookie", name)
		}
	}
	// Nothing else is touched: both mains still serve, B's dashboard too, and
	// the expired-a-portal-lease case is pinned by the sandbox row below.
	if got := e.mainAPI(e.a, "").code; got != http.StatusOK {
		t.Fatalf("A's main session after A's portal logout: status=%d want 200", got)
	}
	if got := e.mainAPI(e.b, "").code; got != http.StatusOK {
		t.Fatalf("B's main session after A's portal logout: status=%d want 200", got)
	}
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusOK {
		t.Fatalf("B's dashboard after A's portal logout: status=%d want 200", got)
	}
	// Sandbox short-lived portal lease (§2.5 第 8 条: sandbox TTL is a test
	// fixture, never a production switch): minted by the production primitive,
	// it lapses while every other session lives.
	sandbox, err := authn.IssueLease(t52Master, authn.PurposePortal, e.a.id, 2*time.Second, nil)
	if err != nil {
		t.Fatalf("sandbox portal lease: %v", err)
	}
	if got := e.portalCall(e.a, http.MethodGet, "/api/list", e.a.portalName+"="+sandbox, nil, "", true).code; got != http.StatusOK {
		t.Fatalf("the sandbox portal lease before its expiry: status=%d want 200", got)
	}
	time.Sleep(3 * time.Second)
	if got := e.portalCall(e.a, http.MethodGet, "/api/list", e.a.portalName+"="+sandbox, nil, "", true).code; got != http.StatusUnauthorized {
		t.Fatalf("the expired sandbox portal lease: status=%d want 401", got)
	}
	if got := e.mainAPI(e.a, "").code; got != http.StatusOK {
		t.Fatalf("A's main session across a portal lease expiry: status=%d want 200", got)
	}
	if got := e.proxyNav(e.a, "", false).code; got != http.StatusOK {
		t.Fatalf("A's dsh session across a portal lease expiry: status=%d want 200", got)
	}
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusOK {
		t.Fatalf("B's dashboard across A's portal lease expiry: status=%d want 200", got)
	}
}

// ---------------------------------------------------------------------------
// ⑤ purpose × audience × cookie-name matrix + the revoked/expired baseline
// ---------------------------------------------------------------------------

func TestT52ThreeDimensionIsolationMatrixAndRevokedBaseline(t *testing.T) {
	e := t52EnvFor(t)
	e.loginAllFull()
	ca, cb := e.jarMap()[e.a.mainName], e.jarMap()[e.b.mainName]
	leaseA, leaseB := e.jarMap()[e.a.dshName], e.jarMap()[e.b.dshName]
	jar := e.jarMap()
	for _, name := range []string{e.a.mainName, e.b.mainName, e.a.dshName, e.b.dshName, e.a.portalName, e.b.portalName} {
		if jar[name] == "" {
			t.Fatalf("the matrix needs a planted %s in the host jar: %v", name, e.jarNames())
		}
	}

	type row struct {
		label    string
		endpoint func(d *t52Daemon) string
		target   *t52Daemon
		cookie   string
		want     int
	}
	rows := []row{}
	// Purpose rows on the MAIN gate: only this daemon's main lease passes.
	for _, d := range []*t52Daemon{e.a, e.b} {
		other := e.b
		if d == e.b {
			other = e.a
		}
		rows = append(rows,
			row{"own main", func(x *t52Daemon) string { return e.url(x, "/api/worktrees") }, d, d.mainName + "=" + jar[d.mainName], http.StatusOK},
			row{"foreign-audience main", func(x *t52Daemon) string { return e.url(x, "/api/worktrees") }, d, other.mainName + "=" + jar[other.mainName], http.StatusUnauthorized},
			row{"own dsh at main", func(x *t52Daemon) string { return e.url(x, "/api/worktrees") }, d, d.dshName + "=" + jar[d.dshName], http.StatusUnauthorized},
			row{"own portal at main", func(x *t52Daemon) string { return e.url(x, "/api/worktrees") }, d, d.portalName + "=" + jar[d.portalName], http.StatusUnauthorized},
			// The legacy row carries the REAL master token in the legacy cookie
			// name: the pre-T16 browser credential is not migrated, so even the
			// correct master token in mw_token authenticates nothing (仲裁 F3).
			row{"legacy mw_token=<master> at main", func(x *t52Daemon) string { return e.url(x, "/api/worktrees") }, d, "mw_token=" + t52Master, http.StatusUnauthorized},
			// Purpose rows on the PRODUCTION dsh listener.
			row{"own dsh at proxy", func(x *t52Daemon) string { return e.proxyURL(x, "") }, d, d.dshName + "=" + jar[d.dshName], http.StatusOK},
			row{"foreign-audience dsh at proxy", func(x *t52Daemon) string { return e.proxyURL(x, "") }, d, other.dshName + "=" + jar[other.dshName], http.StatusUnauthorized},
			row{"main at proxy", func(x *t52Daemon) string { return e.proxyURL(x, "") }, d, d.mainName + "=" + jar[d.mainName], http.StatusUnauthorized},
			// Purpose rows on the Portal.
			row{"own portal at portal", func(x *t52Daemon) string { return e.portalURL(x, "/api/list") }, d, d.portalName + "=" + jar[d.portalName], http.StatusOK},
			row{"foreign-audience portal at portal", func(x *t52Daemon) string { return e.portalURL(x, "/api/list") }, d, other.portalName + "=" + jar[other.portalName], http.StatusUnauthorized},
			row{"main at portal", func(x *t52Daemon) string { return e.portalURL(x, "/api/list") }, d, d.mainName + "=" + jar[d.mainName], http.StatusUnauthorized},
		)
	}
	// Positive control on the SAME client and URL (仲裁 F3 修后自证): the
	// explicit query master token still authenticates, so the legacy-cookie
	// row's 401 proves the CHANNEL changed and not that the token is dead.
	if got := t52Do(t, noJar(), http.MethodGet, e.url(e.a, "/api/worktrees?token="+url.QueryEscape(t52Master)), "", nil, "").code; got != http.StatusOK {
		t.Fatalf("the explicit query master token must still authenticate: status=%d want 200", got)
	}
	for _, r := range rows {
		res := t52Do(t, noJar(), http.MethodGet, r.endpoint(r.target), r.cookie, nil, "")
		if res.code != r.want {
			t.Fatalf("%s [%s on %s]: status=%d want %d", r.label, r.cookie[:strings.Index(r.cookie, "=")], r.target.name, res.code, r.want)
		}
	}
	// The dsh rows are REAL proxy traffic: a passing row returns THIS daemon's
	// upstream bytes and a foreign daemon's upstream was never touched.
	if got := t52Do(t, noJar(), http.MethodGet, e.proxyURL(e.a, ""), e.a.dshName+"="+leaseA, nil, ""); !bytesEqual(got.body, e.a.upstream) {
		t.Fatal("A's proxy did not serve A's upstream bytes")
	}
	if got := t52Do(t, noJar(), http.MethodGet, e.proxyURL(e.b, ""), e.a.dshName+"="+leaseA, nil, ""); bytesEqual(got.body, e.a.upstream) && got.code == http.StatusOK {
		t.Fatal("A's dsh lease reached B's upstream")
	}

	// Expired baseline (抽验, §2.5 第 4 条): A's main lease past its signed
	// expiry is refused everywhere on A, while B is untouched.
	e.a.clock.advance(24*time.Hour + time.Second)
	if got := e.apiNoJar(e.a, e.a.mainName+"="+ca).code; got != http.StatusUnauthorized {
		t.Fatalf("expired main lease at A: status=%d want 401", got)
	}
	if got := e.apiNoJar(e.b, e.b.mainName+"="+cb).code; got != http.StatusOK {
		t.Fatalf("B after A's expiry: status=%d want 200", got)
	}

	// Revoked baseline (抽验, §2.5 第 1 条): the set-auth rotation kills every
	// old credential on BOTH daemons — lease signatures included — and only a
	// fresh login under the rotated token restores service.
	// T12a: rotation is per-process — each daemon's own token file is
	// rewritten (the shape of two `mw config set-auth --instance` writes);
	// the legacy shared auth.json no longer exists as a source.
	rotateProcessToken(t, e.a.id, t52Rotated)
	rotateProcessToken(t, e.b.id, t52Rotated)
	for _, d := range []*t52Daemon{e.a, e.b} {
		if res := d.srv.AuthnCenter().Refresh(d.srv.tokenLoader()); !res.Bumped {
			t.Fatalf("%s: the rotation must bump authGen", d.name)
		}
	}
	for _, r := range []struct {
		label, target, cookie string
	}{
		{"A main", e.url(e.a, "/api/worktrees"), e.a.mainName + "=" + ca},
		{"B main", e.url(e.b, "/api/worktrees"), e.b.mainName + "=" + cb},
		{"A proxy", e.proxyURL(e.a, ""), e.a.dshName + "=" + leaseA},
		{"B proxy", e.proxyURL(e.b, ""), e.b.dshName + "=" + leaseB},
		{"A portal", e.portalURL(e.a, "/api/list"), e.a.portalName + "=" + jar[e.a.portalName]},
		{"B portal", e.portalURL(e.b, "/api/list"), e.b.portalName + "=" + jar[e.b.portalName]},
	} {
		if got := t52Do(t, noJar(), http.MethodGet, r.target, r.cookie, nil, "").code; got != http.StatusUnauthorized {
			t.Fatalf("%s after the rotation: status=%d want 401", r.label, got)
		}
	}
	// Fresh logins under the rotated token restore BOTH daemons independently.
	for _, d := range []*t52Daemon{e.a, e.b} {
		// The login rides the SHARED host jar, so the fresh lease it plants is
		// the one the next request presents.
		form := url.Values{"token": {t52Rotated}, "next": {"/worktrees"}}.Encode()
		if got := t52Do(t, e.client, http.MethodPost, e.url(d, "/login"), "", strings.NewReader(form), "application/x-www-form-urlencoded").code; got != http.StatusFound {
			t.Fatalf("%s login under the rotated token: status=%d want 302", d.name, got)
		}
		if got := e.mainAPI(d, "").code; got != http.StatusOK {
			t.Fatalf("%s restored after the rotation: status=%d want 200", d.name, got)
		}
	}
}

// bytesEqual compares payloads without ever printing them.
func bytesEqual(a, b []byte) bool { return string(a) == string(b) }

// ---------------------------------------------------------------------------
// AST guard (§2.2 第 8 条 + T52 禁止项 第 1/5 条, T44/T46 guard precedent)
// ---------------------------------------------------------------------------

// TestT52SuiteGuardPinsSingleProcessAndNoCredentialPrint proves the two
// self-restraints this suite writes into its own source: it spawns NO child
// process (so the same-process claim cannot be a lie), and no printf-family
// call in this file may hand a credential variable to the formatter — cookie
// and lease values stay in comparisons, digests and lengths.
func TestT52SuiteGuardPinsSingleProcessAndNoCredentialPrint(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, t52SuiteFile, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", t52SuiteFile, err)
	}
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path == "os/exec" || path == "syscall" || path == "os/signal" {
			t.Fatalf("%s imports %q: the suite may not spawn or signal a process", t52SuiteFile, path)
		}
	}
	for _, leak := range t52CredentialLeaks(fset, f) {
		t.Fatalf("%s", leak)
	}
	// Negative canary (仲裁 F2): the same walker run over source that DOES hand
	// a credential identifier to a formatter must report it. A guard that cannot
	// catch this canary has no teeth, and neither has the one above.
	canary := "package app\nimport \"testing\"\nfunc canary(t *testing.T) { t.Fatalf(\"%v\", t52Master) }\n"
	cf, err := parser.ParseFile(fset, "t52-canary.go", canary, 0)
	if err != nil {
		t.Fatalf("parse the canary: %v", err)
	}
	if hits := t52CredentialLeaks(fset, cf); len(hits) != 1 || !strings.Contains(hits[0], "t52Master") {
		t.Fatalf("the credential guard is blind to the canary leak: hits=%d", len(hits))
	}
}

// ---------------------------------------------------------------------------
// ⑥ T22 — per-holder self switch + the B-side logout matrix (§2.5 第 6/7/9
//    条): each Portal's typed view names EXACTLY its own holder as the one
//    self row, and a logout on B clears exactly B's own Portal cookie and the
//    legacy mw_token — the jar keeps every other daemon cookie untouched.
// ---------------------------------------------------------------------------

// t22PortalSelfView asserts one Portal's live list through the shared jar:
// exactly one scope=self row naming THAT daemon (alive, with its own pid),
// and every other process as scope=external with exactly the three shared
// keys — the ABSENCE of instance_id/pid/repo_hash/started_at/path/alive is
// the key-set claim a struct decode cannot see.
func t22PortalSelfView(t *testing.T, e *t52Env, d *t52Daemon) {
	t.Helper()
	list := e.portalCall(d, http.MethodGet, "/api/list", "", nil, "", false)
	if list.code != http.StatusOK {
		t.Fatalf("%s portal list: status=%d want 200", d.name, list.code)
	}
	var raw struct {
		Processes []map[string]json.RawMessage `json:"processes"`
	}
	if err := json.Unmarshal(list.body, &raw); err != nil {
		t.Fatalf("decode %s portal list: %v", d.name, err)
	}
	self, external := 0, 0
	for _, row := range raw.Processes {
		switch strings.Trim(string(row["scope"]), `"`) {
		case "self":
			self++
			var s struct {
				InstanceID string `json:"instance_id"`
				PID        int    `json:"pid"`
				Alive      bool   `json:"alive"`
			}
			rowBytes, err := json.Marshal(row)
			if err != nil {
				t.Fatalf("%s self row re-encode: %v", d.name, err)
			}
			if err := json.Unmarshal(rowBytes, &s); err != nil {
				t.Fatalf("%s self row: %v", d.name, err)
			}
			if s.InstanceID != d.id {
				t.Fatalf("%s portal names self=%q, want that holder", d.name, s.InstanceID)
			}
			if !s.Alive || s.PID <= 0 {
				t.Fatalf("%s portal lists its live holder as dead", d.name)
			}
		case "external":
			external++
			if got := t22RowKeys(row); got != "open_port,repo_name,scope" {
				t.Fatalf("%s portal external row keys = %s, want exactly open_port,repo_name,scope", d.name, got)
			}
			if strings.Trim(string(row["repo_name"]), `"`) == "" {
				t.Fatalf("%s portal external row lost repo_name", d.name)
			}
		default:
			t.Fatalf("%s portal row carries an unexpected scope", d.name)
		}
	}
	if self != 1 || external == 0 {
		t.Fatalf("%s portal: self=%d external=%d, want one self row and at least one external", d.name, self, external)
	}
}

// t22RowKeys sorts a decoded row's JSON keys into one printable string
// (field names only — never a value).
func t22RowKeys(row map[string]json.RawMessage) string {
	names := make([]string, 0, len(row))
	for k := range row {
		names = append(names, k)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// TestT22PortalSelfSwitchAndBLogoutMatrix is the app-level companion of the
// portal holder-migration test (portal_migration_test.go). It does NOT
// re-pin what ①/④ already pin (six-cookie coexistence, the A-side logout
// name whitelist, the A→B lease refusal): NEW here are (a) BOTH holders'
// self views against the typed key-set contract, (b) the B→A lease refusal,
// (c) a foreign session credential refused at B's /api/auth while B's own
// credential logs in, and (d) the logout matrix from the B side checked at
// the JAR VALUE level — a snapshot before/after proves logout removes ONLY
// B's portal cookie while A's main/dsh/portal and B's main/dsh values stay
// byte-identical (e.portalCall rides the jar, which applies the logout's
// Set-Cookie pair itself, so the jar — not just the header whitelist — is
// the fact that must hold). The post-logout replay of a lease a client kept
// staying valid is the stateless design pinned in the portal package (T51)
// and is deliberately neither re-pinned nor changed here: what logout owes
// this host is the cookie removals, nothing else.
func TestT22PortalSelfSwitchAndBLogoutMatrix(t *testing.T) {
	e := t52EnvFor(t)
	e.loginAllFull()
	portalLeaseA := e.jarMap()[e.a.portalName]
	portalLeaseB := e.jarMap()[e.b.portalName]
	if portalLeaseA == "" || portalLeaseB == "" {
		t.Fatalf("both portals must hold a session: %v", e.jarNames())
	}

	// (a) The self row switches with the holder: each Portal's live view
	// names exactly its own daemon, the other process only as external.
	t22PortalSelfView(t, e, e.a)
	t22PortalSelfView(t, e, e.b)

	// (b) The two holders refuse each other's portal session. The A→B row
	// lives in TestT52PortalRecognisesOnlyItsHoldersAudience; B→A is pinned
	// here, and both again with the values captured NOW.
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", e.a.portalName+"="+portalLeaseA, nil, "", true).code; got != http.StatusUnauthorized {
		t.Fatalf("A's portal lease at B's Portal: status=%d want 401", got)
	}
	if got := e.portalCall(e.a, http.MethodGet, "/api/list", e.b.portalName+"="+portalLeaseB, nil, "", true).code; got != http.StatusUnauthorized {
		t.Fatalf("B's portal lease at A's Portal: status=%d want 401", got)
	}

	// (c) A session migrating to B must re-login: the CSRF gate first (a
	// foreign token with no CSRF pair stays 403), then the credential
	// verdict — the OTHER daemon's session lease is 401 at B's /api/auth,
	// while B's own credential logs in. (The fixture's two daemons share ONE
	// synthetic master token, so the app-level "other daemon's credential"
	// this row presents is that daemon's session lease — the portal-level
	// foreign-master-token row is pinned in portal_migration_test.go.)
	noCSRF := `{"token":"` + t52Master + `","csrf_token":"no-such-csrf"}`
	if got := e.portalCall(e.b, http.MethodPost, "/api/auth", "mw_csrf=no-such-csrf", strings.NewReader(noCSRF), "application/json", true).code; got != http.StatusForbidden {
		t.Fatalf("migration login at B without a CSRF pair: status=%d want 403", got)
	}
	csrfForeign := t52PortalCsrf(t, noJar(), e.portalURL(e.b, "/api/csrf-token"))
	foreign := `{"token":"` + portalLeaseA + `","csrf_token":"` + csrfForeign + `"}`
	if got := e.portalCall(e.b, http.MethodPost, "/api/auth", "mw_csrf="+csrfForeign, strings.NewReader(foreign), "application/json", true).code; got != http.StatusUnauthorized {
		t.Fatalf("A's session credential at B's /api/auth: status=%d want 401", got)
	}
	csrfOwn := t52PortalCsrf(t, noJar(), e.portalURL(e.b, "/api/csrf-token"))
	own := `{"token":"` + t52Master + `","csrf_token":"` + csrfOwn + `"}`
	if got := e.portalCall(e.b, http.MethodPost, "/api/auth", "mw_csrf="+csrfOwn, strings.NewReader(own), "application/json", true).code; got != http.StatusOK {
		t.Fatalf("B's own credential at B's /api/auth: status=%d want 200", got)
	}

	// B logs in through the jar (the migrated browser's own login), and BOTH
	// views stay consistent: B still names B, and A's Portal is untouched
	// by B's login — still 200, still self=A.
	if pl := e.portalLogin(e.b); pl.code != http.StatusOK {
		t.Fatalf("B portal re-login: status=%d", pl.code)
	}
	t22PortalSelfView(t, e, e.b)
	t22PortalSelfView(t, e, e.a)
	// A's stale session stays stale at B across all of that.
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", e.a.portalName+"="+portalLeaseA, nil, "", true).code; got != http.StatusUnauthorized {
		t.Fatalf("A's captured portal lease at B after B's re-login: status=%d want 401", got)
	}

	// (d) The B-side logout matrix. Snapshot the jar's values FIRST: the
	// jar applies the logout's Set-Cookie pair itself, so "only B's own
	// Portal cookie dies" is checked at the jar, not only in the headers.
	before := e.jarMap()
	csrfOut := t52PortalCsrf(t, e.client, e.portalURL(e.b, "/api/csrf-token"))
	lo := e.portalCall(e.b, http.MethodPost, "/api/logout", "", strings.NewReader(`{"csrf_token":"`+csrfOut+`"}`), "application/json", false)
	if lo.code != http.StatusOK {
		t.Fatalf("B portal logout: status=%d want 200", lo.code)
	}
	for _, name := range t52RawNames(lo.setCookies) {
		switch name {
		case "mw_token", e.b.portalName, "mw_csrf":
		default:
			t.Fatalf("B portal logout cleared %q — another subsystem's or another daemon's cookie", name)
		}
	}
	after := e.jarMap()
	if after[e.b.portalName] != "" {
		t.Fatalf("B's portal cookie survived B's own logout")
	}
	for _, n := range []string{e.a.mainName, e.a.dshName, e.a.portalName, e.b.mainName, e.b.dshName} {
		if after[n] == "" || after[n] != before[n] {
			t.Fatalf("cookie %s changed (or vanished) across B's portal logout", n)
		}
	}

	// The dashboard wall is back for B ONLY: the jar presents no B portal
	// cookie, so B's list answers the 401 login wall, while A's dashboard,
	// both mains and both dsh navigations are untouched.
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusUnauthorized {
		t.Fatalf("B dashboard via the jar after B's logout: status=%d want 401 (cookie cleared → login wall)", got)
	}
	if got := e.portalCall(e.a, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusOK {
		t.Fatalf("A dashboard after B's logout: status=%d want 200", got)
	}
	for _, d := range []*t52Daemon{e.a, e.b} {
		if got := e.mainAPI(d, "").code; got != http.StatusOK {
			t.Fatalf("%s main API after B's logout: status=%d want 200", d.name, got)
		}
		if got := e.proxyNav(d, "", false).code; got != http.StatusOK {
			t.Fatalf("%s dsh navigation after B's logout: status=%d want 200", d.name, got)
		}
	}

	// B's dashboard is only reachable again by a fresh explicit login, and
	// the re-minted cookie verifies under B's own audience.
	if pl := e.portalLogin(e.b); pl.code != http.StatusOK {
		t.Fatalf("B re-login after logout: status=%d", pl.code)
	}
	replanted := e.jarMap()[e.b.portalName]
	if replanted == "" {
		t.Fatalf("B's re-login planted no portal cookie: %v", e.jarNames())
	}
	if _, err := authn.VerifyLease(t52Master, replanted, authn.PurposePortal, e.b.id, nil); err != nil {
		t.Fatalf("B's re-planted cookie must verify under B's audience: %v", err)
	}
	if got := e.portalCall(e.b, http.MethodGet, "/api/list", "", nil, "", false).code; got != http.StatusOK {
		t.Fatalf("B dashboard after the re-login: status=%d want 200", got)
	}
}

// t52CredentialLeaks lists every formatter call in f that passes a credential
// identifier straight through. The table names the suite's own tokens and the
// generic names a future edit is likely to introduce (仲裁 F2).
func t52CredentialLeaks(fset *token.FileSet, f *ast.File) []string {
	credential := map[string]bool{
		"master": true, "masterToken": true, "token": true, "tok": true,
		"lease": true, "leaseA": true, "leaseB": true, "leaseValue": true,
		"portalLease": true, "portalLeaseA": true, "portalLeaseB": true,
		"sandbox": true, "secret": true,
		"t52Master": true, "t52Rotated": true, "t52Decoy": true, "ca": true, "cb": true,
	}
	printers := map[string]bool{
		"Fatalf": true, "Errorf": true, "Logf": true, "Printf": true,
		"Sprintf": true, "Println": true, "Fatal": true, "Error": true, "Log": true,
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && printers[sel.Sel.Name] {
			for _, arg := range call.Args {
				if id, ok := arg.(*ast.Ident); ok && credential[id.Name] {
					out = append(out, fmt.Sprintf("%s:%d leaks %q to a formatter; use a digest, a length or a boolean",
						t52SuiteFile, fset.Position(call.Pos()).Line, id.Name))
				}
			}
		}
		return true
	})
	return out
}
