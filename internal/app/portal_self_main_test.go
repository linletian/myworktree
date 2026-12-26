package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/authq"
	"myworktree/internal/instance/dsh_web"
)

const (
	i189MasterA    = "9f8e7d6c5b4a39281706f5e4d3c2b1a0"
	i189MasterB    = "0f1e2d3c4b5a69788796a5b4c3d2e1f0"
	i189RotatedA   = "4a5b6c7d8e9f00112233445566778899"
	i189RotatedB   = "99aabbccddeeff001122334455667788"
	i189OpencodeUp = "i189-opencode-only-decoy-not-a-client-token"
)

type i189Daemon struct {
	name       string
	srv        *Server
	id         string
	mainPort   int
	mainAddr   string
	portalAddr string
	proxyAddr  string
	mainName   string
	dshName    string
	portalName string
	clock      *t52Clock
	upstream   []byte
}

type i189Env struct {
	lanIP string
	a     *i189Daemon
	b     *i189Daemon
}

func i189StartDaemon(t *testing.T, name, lanIP, master string) *i189Daemon {
	t.Helper()
	mainPort := t52ReservePort(t, name+"-main")
	portalPort := t52ReservePort(t, name+"-portal")
	srv, err := New(Config{
		ListenAddr:         net.JoinHostPort("0.0.0.0", strconv.Itoa(mainPort)),
		ClientAuthToken:    master,
		ClientAuthTokenSet: true,
		OpencodeAuthToken:  i189OpencodeUp,
		PortalPort:         portalPort,
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("%s New: %v", name, err)
	}
	t.Cleanup(srv.Shutdown)

	clock := &t52Clock{now: time.Now().UTC().Truncate(time.Second)}
	srv.authLeaseClock = clock.fn
	d := &i189Daemon{
		name:       name,
		srv:        srv,
		id:         srv.DaemonInstanceID(),
		mainPort:   mainPort,
		mainAddr:   net.JoinHostPort(lanIP, strconv.Itoa(mainPort)),
		portalAddr: net.JoinHostPort(lanIP, strconv.Itoa(portalPort)),
		mainName:   t52CookieName(t, authn.PurposeMain, srv.DaemonInstanceID()),
		dshName:    t52CookieName(t, authn.PurposeDsh, srv.DaemonInstanceID()),
		portalName: t52CookieName(t, authn.PurposePortal, srv.DaemonInstanceID()),
		clock:      clock,
		upstream:   []byte("i189-upstream-payload-" + name),
	}
	if srv.authRev.Snapshot().Token != master {
		t.Fatalf("%s initial auth centre token mismatch", name)
	}

	if _, err := srv.Start(); err != nil {
		t.Fatalf("%s Start: %v", name, err)
	}
	if srv.portal == nil {
		t.Fatalf("%s Start brought up no Portal", name)
	}
	if !srv.dshDrv.Proxy.RequireToken {
		t.Fatalf("%s dsh proxy must enforce remote token gate", name)
	}
	if err := t52WaitTCP(d.mainAddr, 10*time.Second); err != nil {
		t.Fatalf("%s main listener: %v", name, err)
	}

	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("%s upstream listen: %v", name, err)
	}
	t.Cleanup(func() { _ = upLn.Close() })
	upHost, upPort, _ := net.SplitHostPort(upLn.Addr().String())
	body := d.upstream
	go func() {
		_ = http.Serve(upLn, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write(body)
		}))
	}()

	_, proxyPort, closeFn, err := srv.dshDrv.ProxyStarter(&dsh_web.Handle{}, upHost, upPort)
	if err != nil || closeFn == nil {
		t.Fatalf("%s ProxyStarter failed: errNil=%v closeNil=%v", name, err == nil, closeFn == nil)
	}
	t.Cleanup(closeFn)
	d.proxyAddr = net.JoinHostPort(lanIP, proxyPort)

	if err := t52WaitPortal("http://"+d.portalAddr+"/api/portal-status", 25*time.Second); err != nil {
		t.Fatalf("%s portal readiness: %v", name, err)
	}
	return d
}

func i189NewEnv(t *testing.T) *i189Env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	lanIP := t52BindIP(t)
	a := i189StartDaemon(t, "A", lanIP, i189MasterA)
	b := i189StartDaemon(t, "B", lanIP, i189MasterB)
	return &i189Env{lanIP: lanIP, a: a, b: b}
}

func (e *i189Env) mainBase(d *i189Daemon) string   { return "http://" + d.mainAddr }
func (e *i189Env) portalBase(d *i189Daemon) string { return "http://" + d.portalAddr }
func (e *i189Env) proxyBase(d *i189Daemon) string  { return "http://" + d.proxyAddr }

type i189Result struct {
	status       int
	header       http.Header
	body         []byte
	cookies      []*http.Cookie
	rawSetCookie []string
}

func (r i189Result) cookie(name string) *http.Cookie {
	for _, c := range r.cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func i189NewClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar: %v", err)
	}
	c := &http.Client{
		Jar:           jar,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func i189NoJarClient() *http.Client {
	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func i189Request(t *testing.T, method, target string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatalf("build %s request failed", method)
	}
	return req
}

func i189Do(t *testing.T, c *http.Client, req *http.Request) i189Result {
	t.Helper()
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			t.Fatalf("%s %s transport error: %v", req.Method, req.URL.Path, ue.Err)
		}
		t.Fatalf("%s %s transport error", req.Method, req.URL.Path)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s response: %v", req.URL.Path, err)
	}
	return i189Result{
		status:       resp.StatusCode,
		header:       resp.Header.Clone(),
		body:         b,
		cookies:      resp.Cookies(),
		rawSetCookie: append([]string(nil), resp.Header.Values("Set-Cookie")...),
	}
}

func i189Get(t *testing.T, c *http.Client, target, accept, cookieHeader string) i189Result {
	t.Helper()
	req := i189Request(t, http.MethodGet, target, nil)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if cookieHeader != "" {
		req.Header.Set("Cookie", cookieHeader)
	}
	return i189Do(t, c, req)
}

func i189CSRF(t *testing.T, c *http.Client, portalBase string) string {
	t.Helper()
	target := portalBase + "/api/csrf-token"
	for i := 0; i < 8; i++ {
		res := i189Get(t, c, target, "application/json", "")
		if res.status == http.StatusTooManyRequests {
			time.Sleep(1100 * time.Millisecond)
			continue
		}
		if res.status != http.StatusOK {
			t.Fatalf("csrf-token status=%d want 200", res.status)
		}
		var out struct {
			CSRFToken string `json:"csrf_token"`
		}
		if err := json.Unmarshal(res.body, &out); err != nil || out.CSRFToken == "" {
			t.Fatalf("csrf-token body decode failed: %v", err)
		}
		return out.CSRFToken
	}
	t.Fatal("csrf-token stayed rate-limited after 8 attempts")
	return ""
}

func i189PortalLogin(t *testing.T, c *http.Client, portalBase, master string) i189Result {
	t.Helper()
	csrf := i189CSRF(t, c, portalBase)
	payload, err := json.Marshal(map[string]string{"token": master, "csrf_token": csrf})
	if err != nil {
		t.Fatalf("marshal login body: %v", err)
	}
	req := i189Request(t, http.MethodPost, portalBase+"/api/auth", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return i189Do(t, c, req)
}

func i189PortalLogout(t *testing.T, c *http.Client, portalBase string) i189Result {
	t.Helper()
	csrf := i189CSRF(t, c, portalBase)
	payload, err := json.Marshal(map[string]string{"csrf_token": csrf})
	if err != nil {
		t.Fatalf("marshal logout body: %v", err)
	}
	req := i189Request(t, http.MethodPost, portalBase+"/api/logout", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return i189Do(t, c, req)
}

func i189MainLogin(t *testing.T, c *http.Client, mainBase, master string) i189Result {
	t.Helper()
	form := url.Values{"token": {master}, "next": {"/"}}.Encode()
	req := i189Request(t, http.MethodPost, mainBase+"/login", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", mainBase)
	return i189Do(t, c, req)
}

func i189JarValue(t *testing.T, c *http.Client, rawURL, name string) string {
	t.Helper()
	if c.Jar == nil {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse cookie URL failed")
	}
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == name {
			return ck.Value
		}
	}
	return ""
}

func i189OpenURL(portalBase string, openPort int) string {
	u, err := url.Parse(portalBase)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Hostname() + ":" + strconv.Itoa(openPort) + "/"
}

func i189AssertBareOpenURL(t *testing.T, raw string) {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("Open URL did not parse")
	}
	if u.Path != "/" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil || u.Hostname() == "" || u.Port() == "" {
		t.Fatalf("Open URL is not a bare / root URL (path=%q hasQuery=%v hasFrag=%v)", u.Path, u.RawQuery != "", u.Fragment != "")
	}
}

func i189AssertMainOnlyAmongLeases(t *testing.T, res i189Result, allowed map[string]bool) {
	t.Helper()
	seen := map[string]bool{}
	for _, c := range res.cookies {
		if strings.HasPrefix(c.Name, "mw_main_") || strings.HasPrefix(c.Name, "mw_dsh_") || strings.HasPrefix(c.Name, "mw_portal_") {
			if !allowed[c.Name] {
				t.Fatalf("response planted unexpected lease cookie %s", c.Name)
			}
			seen[c.Name] = true
		} else if c.Name != "mw_token" {
			t.Fatalf("response planted unexpected cookie %s", c.Name)
		}
	}
	for name := range allowed {
		if !seen[name] {
			t.Fatalf("response missing expected lease cookie %s", name)
		}
	}
}

func i189BootstrapDsh(t *testing.T, c *http.Client, e *i189Env, d *i189Daemon, master string) {
	t.Helper()
	mainVal := i189JarValue(t, c, e.mainBase(d), d.mainName)
	if mainVal == "" {
		t.Fatalf("%s jar has no main lease for dsh bootstrap", d.name)
	}
	mintReq := i189Request(t, http.MethodGet, e.mainBase(d)+"/", nil)
	mintReq.AddCookie(&http.Cookie{Name: d.mainName, Value: mainVal})
	oneShot, ok := d.srv.dshBootstrapLease(mintReq, master)
	if !ok || oneShot == "" {
		t.Fatalf("%s dshBootstrapLease refused a Portal-minted main lease", d.name)
	}
	mc, err := authn.VerifyLease(master, mainVal, authn.PurposeMain, d.id, d.clock.fn)
	if err != nil {
		t.Fatalf("%s main lease failed VerifyLease: %v", d.name, err)
	}
	dc, err := authn.VerifyLease(master, oneShot, authn.PurposeDsh, d.id, d.clock.fn)
	if err != nil || !dc.Expiry.Equal(mc.Expiry) {
		t.Fatalf("%s one-shot dsh lease must inherit exact main expiry: err=%v", d.name, err)
	}

	navReq := i189Request(t, http.MethodGet, e.proxyBase(d)+"/?"+authq.LeaseQueryParam+"="+url.QueryEscape(oneShot), nil)
	navReq.Header.Set("Accept", "text/html")
	nav := i189Do(t, c, navReq)
	if nav.status != http.StatusFound {
		t.Fatalf("%s one-shot dsh navigation status=%d want 302", d.name, nav.status)
	}
	loc, err := url.Parse(nav.header.Get("Location"))
	if err != nil || loc.RawQuery != "" || loc.Fragment != "" {
		t.Fatalf("%s dsh strip redirect kept query/fragment", d.name)
	}
	if dcCookie := nav.cookie(d.dshName); dcCookie == nil || !dcCookie.HttpOnly || dcCookie.MaxAge <= 0 {
		t.Fatalf("%s dsh gate did not plant its dsh lease cookie", d.name)
	}

	after := i189Get(t, c, e.proxyBase(d)+"/", "text/html", "")
	if after.status != http.StatusOK || !bytes.Equal(after.body, d.upstream) {
		t.Fatalf("%s dsh proxy after one-shot bootstrap: status=%d bodyMatch=%v want 200/true", d.name, after.status, bytes.Equal(after.body, d.upstream))
	}
	if i189JarValue(t, c, e.mainBase(d), d.mainName) != mainVal {
		t.Fatalf("%s dsh bootstrap replaced the main lease", d.name)
	}
}

type i189ListDecode struct {
	rows []struct {
		Scope      string `json:"scope"`
		RepoName   string `json:"repo_name"`
		OpenPort   int    `json:"open_port"`
		InstanceID string `json:"instance_id"`
		Alive      bool   `json:"alive"`
	}
	raw []map[string]json.RawMessage
}

func i189ReadList(t *testing.T, res i189Result) i189ListDecode {
	t.Helper()
	if res.status != http.StatusOK || res.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("portal list: status=%d cacheControl=%q", res.status, res.header.Get("Cache-Control"))
	}
	var out i189ListDecode
	var env struct {
		Processes json.RawMessage `json:"processes"`
	}
	if err := json.Unmarshal(res.body, &env); err != nil {
		t.Fatalf("decode list envelope: %v", err)
	}
	if err := json.Unmarshal(env.Processes, &out.rows); err != nil {
		t.Fatalf("decode list rows: %v", err)
	}
	if err := json.Unmarshal(env.Processes, &out.raw); err != nil {
		t.Fatalf("decode raw list rows: %v", err)
	}
	return out
}

func TestPortalSelfMainSingleLoginAndExternalAuth(t *testing.T) {
	e := i189NewEnv(t)
	a, b := e.a, e.b

	pcfgA, err := a.srv.portalConfig(a.mainPort)
	if err != nil || pcfgA.IssueSelfMainLease == nil || pcfgA.InstanceID != a.id {
		t.Fatalf("portalConfig self-main wiring invalid: err=%v", err)
	}

	c := i189NewClient(t)

	// Before Portal login, A's non-loopback main gate is genuinely closed.
	preAPI := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", "")
	if preAPI.status != http.StatusUnauthorized {
		t.Fatalf("A main API before Portal login: status=%d want 401", preAPI.status)
	}
	preNav := i189Get(t, c, e.mainBase(a)+"/", "text/html", "")
	if preNav.status != http.StatusFound || preNav.header.Get("Location") != "/login" {
		t.Fatalf("A main page before Portal login: status=%d location=%q want 302 /login", preNav.status, preNav.header.Get("Location"))
	}

	// Served Open link source is unchanged: bare URL, _blank, noopener noreferrer, no-referrer.
	dash := i189Get(t, c, e.portalBase(a)+"/", "text/html", "")
	if dash.status != http.StatusOK || len(dash.rawSetCookie) != 0 {
		t.Fatalf("Portal root page status/cookies changed: status=%d cookies=%d", dash.status, len(dash.rawSetCookie))
	}
	for _, line := range []string{
		`a.href = window.location.protocol + '//' + window.location.hostname + ':' + p.open_port + '/';`,
		`a.target = '_blank';`,
		`a.rel = 'noopener noreferrer';`,
		`a.referrerPolicy = 'no-referrer';`,
	} {
		if !strings.Contains(string(dash.body), line) {
			t.Fatalf("served dashboard Open source lost %q", line)
		}
	}

	// 1. Portal login plants holder portal lease AND holder fixed main lease, no dsh lease.
	login := i189PortalLogin(t, c, e.portalBase(a), i189MasterA)
	if login.status != http.StatusOK {
		t.Fatalf("A Portal login status=%d", login.status)
	}
	var loginBody map[string]string
	if err := json.Unmarshal(login.body, &loginBody); err != nil || loginBody["status"] != "ok" {
		t.Fatalf("A Portal login body changed: err=%v", err)
	}
	i189AssertMainOnlyAmongLeases(t, login, map[string]bool{a.mainName: true, a.portalName: true})
	for _, raw := range login.rawSetCookie {
		if strings.Contains(raw, i189MasterA) || strings.Contains(raw, i189OpencodeUp) {
			t.Fatal("login Set-Cookie contains a master/upstream credential")
		}
		if strings.HasPrefix(raw, "mw_token=") && !strings.Contains(raw, "Max-Age=0") {
			t.Fatal("login mw_token header is not a Max-Age=0 clear")
		}
	}
	mainC := login.cookie(a.mainName)
	portalC := login.cookie(a.portalName)
	for _, ck := range []*http.Cookie{mainC, portalC} {
		if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Path != "/" || ck.MaxAge != 86400 || ck.Secure {
			t.Fatal("login lease cookie attributes mismatch (HttpOnly/Lax/Path=/ /Max-Age=86400/non-Secure)")
		}
	}

	mainVal := i189JarValue(t, c, e.mainBase(a), a.mainName)
	portalVal := i189JarValue(t, c, e.portalBase(a), a.portalName)
	if mainVal == "" || portalVal == "" || mainVal == portalVal {
		t.Fatal("host jar must hold two distinct A lease values")
	}
	mc, err := authn.VerifyLease(i189MasterA, mainVal, authn.PurposeMain, a.id, a.clock.fn)
	if err != nil || !mc.Expiry.Equal(a.clock.fn().Add(24*time.Hour)) {
		t.Fatalf("Portal-minted main lease claims mismatch: err=%v", err)
	}
	pc, err := authn.VerifyLease(i189MasterA, portalVal, authn.PurposePortal, a.id, nil)
	if err != nil || pc.Expiry.Sub(time.Now()) < 23*time.Hour || pc.Expiry.Sub(time.Now()) > 24*time.Hour+time.Minute {
		t.Fatalf("Portal login portal lease claims mismatch: err=%v", err)
	}
	for _, bad := range []struct {
		tok     string
		purpose authn.Purpose
		aud     string
		key     string
	}{
		{mainVal, authn.PurposeDsh, a.id, i189MasterA},
		{mainVal, authn.PurposePortal, a.id, i189MasterA},
		{mainVal, authn.PurposeMain, b.id, i189MasterA},
		{mainVal, authn.PurposeMain, a.id, i189MasterB},
		{mainVal, authn.PurposeMain, a.id, i189OpencodeUp},
		{portalVal, authn.PurposeMain, a.id, i189MasterA},
	} {
		if _, err := authn.VerifyLease(bad.key, bad.tok, bad.purpose, bad.aud, a.clock.fn); err == nil {
			t.Fatal("lease cross-verified under wrong purpose/audience/token")
		}
	}
	if i189JarValue(t, c, e.mainBase(a), a.dshName) != "" {
		t.Fatal("Portal login planted a dsh cookie in the jar")
	}

	// 3. Purpose isolation on main and dsh gates; A credentials never open B.
	bare := i189NoJarClient()
	portalOnlyMain := i189Get(t, bare, e.mainBase(a)+"/api/worktrees", "application/json", a.portalName+"="+portalVal)
	if portalOnlyMain.status != http.StatusUnauthorized || portalOnlyMain.cookie(a.mainName) != nil {
		t.Fatalf("portal-only lease at A main API: status=%d want 401 with no mint", portalOnlyMain.status)
	}
	portalOnlyNav := i189Get(t, bare, e.mainBase(a)+"/", "text/html", a.portalName+"="+portalVal)
	if portalOnlyNav.status != http.StatusFound || portalOnlyNav.header.Get("Location") != "/login" {
		t.Fatalf("portal-only lease at A main page: status=%d want 302 /login", portalOnlyNav.status)
	}
	for _, ck := range []string{a.portalName + "=" + portalVal, a.mainName + "=" + mainVal} {
		res := i189Get(t, bare, e.proxyBase(a)+"/", "application/json", ck)
		if res.status != http.StatusUnauthorized {
			t.Fatalf("portal/main cookie presented directly at A dsh gate: status=%d want 401 (cookie %s)", res.status, ck[:strings.IndexByte(ck, '=')])
		}
	}
	crossBVal := i189Get(t, bare, e.mainBase(b)+"/api/worktrees", "application/json", b.mainName+"="+mainVal)
	if crossBVal.status != http.StatusUnauthorized {
		t.Fatalf("A main lease value under B cookie name at B: status=%d want 401", crossBVal.status)
	}

	// List DTO whitelist and open_port are real and non-zero on both rows.
	listRes := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", "")
	if listRes.cookie(a.mainName) != nil || listRes.cookie(a.dshName) != nil {
		t.Fatal("ordinary Portal list request emitted a main/dsh lease cookie")
	}
	listed := i189ReadList(t, listRes)
	if len(listed.rows) != 2 || len(listed.raw) != 2 {
		t.Fatalf("list row count=%d want 2 (A self + B external)", len(listed.rows))
	}
	var selfPort, extPort int
	selfRows, extRows := 0, 0
	for i, row := range listed.rows {
		switch row.Scope {
		case "self":
			selfRows++
			selfPort = row.OpenPort
			if row.InstanceID != a.id || !row.Alive || len(listed.raw[i]) != 9 {
				t.Fatalf("self row shape mismatch: keys=%d instanceMatch=%v alive=%v", len(listed.raw[i]), row.InstanceID == a.id, row.Alive)
			}
		case "external":
			extRows++
			extPort = row.OpenPort
			keys := make([]string, 0, len(listed.raw[i]))
			for k := range listed.raw[i] {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if strings.Join(keys, ",") != "open_port,repo_name,scope" || row.RepoName == "" {
				t.Fatalf("external row keys not the 3-field whitelist: %v", keys)
			}
		default:
			t.Fatalf("unexpected row scope %q", row.Scope)
		}
	}
	if selfRows != 1 || extRows != 1 || selfPort != a.mainPort || extPort != b.mainPort {
		t.Fatalf("list open_port/scope mismatch: self=%d(port %d want %d) ext=%d(port %d want %d)", selfRows, selfPort, a.mainPort, extRows, extPort, b.mainPort)
	}

	// 2. Self Open is a bare URL and enters A's main site directly with the shared jar.
	selfOpen := i189OpenURL(e.portalBase(a), selfPort)
	i189AssertBareOpenURL(t, selfOpen)
	if selfOpen != e.mainBase(a)+"/" {
		t.Fatalf("self Open URL mismatch with holder main root")
	}
	selfNav := i189Get(t, c, selfOpen, "text/html", "")
	if selfNav.status != http.StatusOK || selfNav.cookie(a.mainName) != nil {
		t.Fatalf("self Open after Portal login: status=%d want 200 with no main re-mint", selfNav.status)
	}

	// 4/5. External Open before B login -> B login wall; after B credential login -> direct, A untouched.
	extOpen := i189OpenURL(e.portalBase(a), extPort)
	i189AssertBareOpenURL(t, extOpen)
	if extOpen != e.mainBase(b)+"/" {
		t.Fatalf("external Open URL mismatch with B main root")
	}
	extBefore := i189Get(t, c, extOpen, "text/html", "")
	if extBefore.status != http.StatusFound || extBefore.header.Get("Location") != "/login" || extBefore.cookie(b.mainName) != nil {
		t.Fatalf("external B Open before B login: status=%d location=%q want 302 /login and no B lease", extBefore.status, extBefore.header.Get("Location"))
	}

	bLogin := i189MainLogin(t, c, e.mainBase(b), i189MasterB)
	if bLogin.status != http.StatusFound || bLogin.cookie(b.mainName) == nil {
		t.Fatalf("B main login with B token: status=%d want 302 with B main lease", bLogin.status)
	}
	for _, ck := range bLogin.cookies {
		if strings.HasPrefix(ck.Name, "mw_main_") && ck.Name != b.mainName {
			t.Fatalf("B main login planted another main cookie: %s", ck.Name)
		}
		if strings.HasPrefix(ck.Name, "mw_dsh_") || strings.HasPrefix(ck.Name, "mw_portal_") {
			t.Fatalf("B main login planted unexpected cookie %s", ck.Name)
		}
	}
	bMainAfterLogin := i189JarValue(t, c, e.mainBase(b), b.mainName)
	if bMainAfterLogin == "" {
		t.Fatal("B main lease missing from jar after B login")
	}
	extAfter := i189Get(t, c, extOpen, "text/html", "")
	if extAfter.status != http.StatusOK {
		t.Fatalf("external B Open with B's own valid main lease: status=%d want 200", extAfter.status)
	}
	aSelfAfterB := i189Get(t, c, selfOpen, "text/html", "")
	if aSelfAfterB.status != http.StatusOK {
		t.Fatalf("A self Open after B login: status=%d want 200", aSelfAfterB.status)
	}
	aPortalAfterB := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", "")
	if aPortalAfterB.status != http.StatusOK {
		t.Fatalf("A Portal session after B login: status=%d want 200", aPortalAfterB.status)
	}
	if i189JarValue(t, c, e.mainBase(b), b.mainName) != bMainAfterLogin {
		t.Fatal("B main cookie changed across A self/Portal requests")
	}

	// Existing dsh flow: Portal-minted main lease bootstraps one-shot dsh lease, no fresh dsh at login.
	i189BootstrapDsh(t, c, e, a, i189MasterA)

	// New holder / other holder login signs ONLY its own daemon's audience even with A cookies present.
	cB := i189NewClient(t)
	uHost, _ := url.Parse(e.portalBase(b))
	cB.Jar.SetCookies(uHost, []*http.Cookie{
		{Name: a.portalName, Value: i189JarValue(t, c, e.portalBase(a), a.portalName)},
		{Name: a.mainName, Value: i189JarValue(t, c, e.mainBase(a), a.mainName)},
	})
	loginBPortal := i189PortalLogin(t, cB, e.portalBase(b), i189MasterB)
	if loginBPortal.status != http.StatusOK {
		t.Fatalf("B Portal login status=%d want 200", loginBPortal.status)
	}
	i189AssertMainOnlyAmongLeases(t, loginBPortal, map[string]bool{b.mainName: true, b.portalName: true})
	bMainFromPortal := loginBPortal.cookie(b.mainName).Value
	if _, err := authn.VerifyLease(i189MasterB, bMainFromPortal, authn.PurposeMain, b.id, b.clock.fn); err != nil {
		t.Fatalf("B Portal-minted main lease does not verify under B: %v", err)
	}
	if _, err := authn.VerifyLease(i189MasterB, bMainFromPortal, authn.PurposeMain, a.id, b.clock.fn); err == nil {
		t.Fatal("B Portal-minted main lease verified under A's audience")
	}
	oldAPortalAtB := i189Get(t, bare, e.portalBase(b)+"/api/list", "application/json", a.portalName+"="+portalVal)
	if oldAPortalAtB.status != http.StatusUnauthorized {
		t.Fatalf("A portal lease at B Portal: status=%d want 401", oldAPortalAtB.status)
	}
}

func TestPortalSelfMainLifetimeLogoutRotationAndRestart(t *testing.T) {
	e := i189NewEnv(t)
	a, b := e.a, e.b
	c := i189NewClient(t)
	bare := i189NoJarClient()

	// 6. Lifetime independence on a jar that ONLY ever logged into Portal (plus B/dsh later as noted).
	login0 := i189PortalLogin(t, c, e.portalBase(a), i189MasterA)
	if login0.status != http.StatusOK {
		t.Fatalf("initial A Portal login status=%d", login0.status)
	}
	if i189JarValue(t, c, e.mainBase(a), a.dshName) != "" {
		t.Fatal("Portal-only login planted dsh cookie before bootstrap")
	}
	main0 := i189JarValue(t, c, e.mainBase(a), a.mainName)
	restartPortal0 := i189JarValue(t, c, e.portalBase(a), a.portalName)
	if main0 == "" || restartPortal0 == "" {
		t.Fatal("Portal-only login missing main or portal cookie")
	}
	claims0, err := authn.VerifyLease(i189MasterA, main0, authn.PurposeMain, a.id, a.clock.fn)
	if err != nil {
		t.Fatalf("initial Portal-minted main lease verify: %v", err)
	}

	// Bootstrap A's real dsh session while the fake main clock still matches
	// wall time (the dsh gate verifies on the real clock and caps its horizon).
	i189BootstrapDsh(t, c, e, a, i189MasterA)

	a.clock.advance(2 * time.Hour)
	listAt2h := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", "")
	if listAt2h.status != http.StatusOK || listAt2h.cookie(a.mainName) != nil || listAt2h.cookie(a.portalName) == nil {
		t.Fatalf("Portal renewal at +2h: status=%d want 200 sliding portal only (no main cookie)", listAt2h.status)
	}
	if got := i189JarValue(t, c, e.mainBase(a), a.mainName); got != main0 {
		t.Fatal("Portal renewal replaced the main cookie value")
	}
	if cAt2h, err := authn.VerifyLease(i189MasterA, main0, authn.PurposeMain, a.id, a.clock.fn); err != nil || !cAt2h.Expiry.Equal(claims0.Expiry) {
		t.Fatalf("main expiry moved after Portal renewal: err=%v", err)
	}
	if mainAPI := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", ""); mainAPI.status != http.StatusOK || mainAPI.cookie(a.mainName) != nil {
		t.Fatalf("main API at +2h: status=%d want 200 non-sliding", mainAPI.status)
	}

	a.clock.advance(22*time.Hour + time.Second) // now past fixed main expiry
	if r := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", ""); r.status != http.StatusUnauthorized {
		t.Fatalf("main API after fixed 24h expiry: status=%d want 401", r.status)
	}
	if r := i189Get(t, c, e.mainBase(a)+"/", "text/html", ""); r.status != http.StatusFound || r.header.Get("Location") != "/login" {
		t.Fatalf("self Open after main expiry: status=%d want 302 /login", r.status)
	}
	portalAfterMainExpiry := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", "")
	if portalAfterMainExpiry.status != http.StatusOK || portalAfterMainExpiry.cookie(a.mainName) != nil {
		t.Fatalf("Portal list after main expiry: status=%d want 200 and still no main re-mint", portalAfterMainExpiry.status)
	}
	if got := i189JarValue(t, c, e.mainBase(a), a.mainName); got != main0 {
		t.Fatal("Portal request after main expiry rewrote main cookie")
	}
	if r := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", ""); r.status != http.StatusUnauthorized {
		t.Fatalf("main API still 401 after Portal slide: status=%d want 401", r.status)
	}

	relogin := i189PortalLogin(t, c, e.portalBase(a), i189MasterA)
	if relogin.status != http.StatusOK {
		t.Fatalf("A Portal re-login after main expiry status=%d", relogin.status)
	}
	main1 := i189JarValue(t, c, e.mainBase(a), a.mainName)
	if main1 == "" || main1 == main0 {
		t.Fatal("Portal re-login after main expiry did not mint a fresh main lease")
	}
	if claims1, err := authn.VerifyLease(i189MasterA, main1, authn.PurposeMain, a.id, a.clock.fn); err != nil || !claims1.Expiry.Equal(a.clock.fn().Add(24*time.Hour)) {
		t.Fatalf("re-login main expiry mismatch: err=%v", err)
	}
	if r := i189Get(t, c, e.mainBase(a)+"/", "text/html", ""); r.status != http.StatusOK {
		t.Fatalf("self Open after fresh Portal login: status=%d want 200", r.status)
	}

	// 9. Logout boundary: the jar already holds A main and A dsh; add B main, then log out of A Portal only.
	if bl := i189MainLogin(t, c, e.mainBase(b), i189MasterB); bl.status != http.StatusFound {
		t.Fatalf("B main login before logout matrix: status=%d", bl.status)
	}
	keepNames := []string{a.mainName, a.dshName, b.mainName}
	beforeLogout := map[string]string{}
	for _, n := range keepNames {
		beforeLogout[n] = i189JarValue(t, c, e.mainBase(a), n)
		if beforeLogout[n] == "" {
			t.Fatalf("pre-logout jar missing %s", n)
		}
	}
	lo := i189PortalLogout(t, c, e.portalBase(a))
	if lo.status != http.StatusOK || lo.cookie(a.portalName) == nil || lo.cookie("mw_token") == nil {
		t.Fatalf("Portal logout status/clears mismatch: status=%d", lo.status)
	}
	for _, ck := range lo.cookies {
		if ck.Name != a.portalName && ck.Name != "mw_token" {
			t.Fatalf("Portal logout touched unexpected cookie %s", ck.Name)
		}
	}
	if i189JarValue(t, c, e.portalBase(a), a.portalName) != "" {
		t.Fatal("A Portal cookie survived A Portal logout in jar")
	}
	for _, n := range keepNames {
		if got := i189JarValue(t, c, e.mainBase(a), n); got != beforeLogout[n] {
			t.Fatalf("logout changed jar cookie %s (len %d -> %d)", n, len(beforeLogout[n]), len(got))
		}
	}
	if r := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", ""); r.status != http.StatusUnauthorized {
		t.Fatalf("A Portal list via logged-out jar: status=%d want 401", r.status)
	}
	if r := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("A main API after Portal logout: status=%d want 200", r.status)
	}
	if r := i189Get(t, c, e.mainBase(a)+"/", "text/html", ""); r.status != http.StatusOK {
		t.Fatalf("A self Open after Portal logout: status=%d want 200 (main session independent)", r.status)
	}
	if r := i189Get(t, c, e.proxyBase(a)+"/", "text/html", ""); r.status != http.StatusOK || !bytes.Equal(r.body, a.upstream) {
		t.Fatalf("A dsh proxy after Portal logout: status=%d want 200 upstream", r.status)
	}
	if r := i189Get(t, c, e.mainBase(b)+"/api/worktrees", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("B main API after A Portal logout: status=%d want 200", r.status)
	}

	// 7. A token rotation revokes only A's old sessions; failed logins mint nothing; B rotation spares A.
	if r := i189PortalLogin(t, c, e.portalBase(a), i189MasterA); r.status != http.StatusOK {
		t.Fatalf("A Portal re-login before rotation: status=%d", r.status)
	}
	aMainOld := i189JarValue(t, c, e.mainBase(a), a.mainName)
	aPortalOld := i189JarValue(t, c, e.portalBase(a), a.portalName)
	bMainKeep := i189JarValue(t, c, e.mainBase(b), b.mainName)

	rotateProcessToken(t, a.id, i189RotatedA)
	a.srv.AuthnCenter().Refresh(a.srv.tokenLoader())
	if snap := a.srv.AuthnCenter().Snapshot(); !snap.LastLoadOK || snap.Token != i189RotatedA {
		t.Fatal("A auth centre did not load rotated token")
	}
	if r := i189Get(t, bare, e.mainBase(a)+"/api/worktrees", "application/json", a.mainName+"="+aMainOld); r.status != http.StatusUnauthorized {
		t.Fatalf("old A main lease after A rotation: status=%d want 401", r.status)
	}
	if r := i189Get(t, bare, e.portalBase(a)+"/api/list", "application/json", a.portalName+"="+aPortalOld); r.status != http.StatusUnauthorized {
		t.Fatalf("old A portal lease after A rotation: status=%d want 401", r.status)
	}
	if r := i189Get(t, bare, e.mainBase(b)+"/api/worktrees", "application/json", b.mainName+"="+bMainKeep); r.status != http.StatusOK {
		t.Fatalf("B main lease after A rotation: status=%d want 200 (B untouched)", r.status)
	}

	cOld := i189NewClient(t)
	oldLogin := i189PortalLogin(t, cOld, e.portalBase(a), i189MasterA)
	if oldLogin.status != http.StatusUnauthorized || len(oldLogin.rawSetCookie) != 0 || i189JarValue(t, cOld, e.mainBase(a), a.mainName) != "" || i189JarValue(t, cOld, e.portalBase(a), a.portalName) != "" {
		t.Fatalf("old token Portal login after rotation: status=%d want 401 with zero Set-Cookie/leases", oldLogin.status)
	}

	if r := i189PortalLogin(t, c, e.portalBase(a), i189RotatedA); r.status != http.StatusOK {
		t.Fatalf("A Portal login with rotated token: status=%d want 200", r.status)
	}
	aMainNew := i189JarValue(t, c, e.mainBase(a), a.mainName)
	aPortalNew := i189JarValue(t, c, e.portalBase(a), a.portalName)
	if aMainNew == "" || aMainNew == aMainOld || aPortalNew == "" || aPortalNew == aPortalOld {
		t.Fatal("rotated-token Portal login did not replace A leases")
	}
	if r := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("A main with rotated Portal-minted lease: status=%d want 200", r.status)
	}
	if r := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("A Portal with rotated lease: status=%d want 200", r.status)
	}
	if i189JarValue(t, c, e.mainBase(b), b.mainName) != bMainKeep {
		t.Fatal("A rotation/login changed B main cookie in jar")
	}

	rotateProcessToken(t, b.id, i189RotatedB)
	b.srv.AuthnCenter().Refresh(b.srv.tokenLoader())
	if snap := b.srv.AuthnCenter().Snapshot(); !snap.LastLoadOK || snap.Token != i189RotatedB {
		t.Fatal("B auth centre did not load rotated token")
	}
	if r := i189Get(t, bare, e.mainBase(b)+"/api/worktrees", "application/json", b.mainName+"="+bMainKeep); r.status != http.StatusUnauthorized {
		t.Fatalf("old B main lease after B rotation: status=%d want 401", r.status)
	}
	if r := i189Get(t, c, e.mainBase(a)+"/api/worktrees", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("A main after B rotation: status=%d want 200", r.status)
	}
	if r := i189Get(t, c, e.portalBase(a)+"/api/list", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("A Portal after B rotation: status=%d want 200", r.status)
	}

	// Restart and new-holder identity: main0 and restartPortal0 were signed at t0
	// under i189MasterA and remain inside their lifetime at real-clock restarted
	// gates, so restarting with the SAME master token isolates audience change.
	bStableClient := i189NewClient(t)
	if r := i189MainLogin(t, bStableClient, e.mainBase(b), i189RotatedB); r.status != http.StatusFound {
		t.Fatalf("B fresh login before A restart: status=%d", r.status)
	}
	bStableMain := i189JarValue(t, bStableClient, e.mainBase(b), b.mainName)

	oldAID := a.id
	a.srv.Shutdown()
	restarted := i189StartDaemon(t, "A-restarted", e.lanIP, i189MasterA)
	if restarted.id == oldAID {
		t.Fatal("restarted daemon reused old audience")
	}
	if r := i189Get(t, bare, e.mainBase(restarted)+"/api/worktrees", "application/json", restarted.mainName+"="+main0); r.status != http.StatusUnauthorized {
		t.Fatalf("same-master old main lease (old audience value) at restarted main: status=%d want 401", r.status)
	}
	if r := i189Get(t, bare, e.portalBase(restarted)+"/api/list", "application/json", restarted.portalName+"="+restartPortal0); r.status != http.StatusUnauthorized {
		t.Fatalf("same-master old portal lease at restarted Portal: status=%d want 401", r.status)
	}
	// Positive control on the restarted daemon itself: its own fresh Portal
	// login signs ONLY the new audience's lease names and opens its main site.
	cNew := i189NewClient(t)
	newLogin := i189PortalLogin(t, cNew, e.portalBase(restarted), i189MasterA)
	if newLogin.status != http.StatusOK {
		t.Fatalf("restarted holder Portal login: status=%d want 200", newLogin.status)
	}
	i189AssertMainOnlyAmongLeases(t, newLogin, map[string]bool{restarted.mainName: true, restarted.portalName: true})
	if r := i189Get(t, cNew, e.mainBase(restarted)+"/api/worktrees", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("new holder main API with Portal-minted main lease: status=%d want 200", r.status)
	}
	newList := i189ReadList(t, i189Get(t, cNew, e.portalBase(restarted)+"/api/list", "application/json", ""))
	selfCount := 0
	for _, row := range newList.rows {
		if row.Scope == "self" {
			selfCount++
			if row.InstanceID != restarted.id {
				t.Fatal("restarted Portal self row does not name restarted daemon")
			}
		}
	}
	if selfCount != 1 {
		t.Fatalf("restarted Portal self row count=%d want 1", selfCount)
	}
	if got := i189JarValue(t, bStableClient, e.mainBase(b), b.mainName); got != bStableMain {
		t.Fatal("B main cookie changed across A restart and re-login")
	}
	if r := i189Get(t, bStableClient, e.mainBase(b)+"/api/worktrees", "application/json", ""); r.status != http.StatusOK {
		t.Fatalf("B main session across A restart: status=%d want 200", r.status)
	}
}

func TestPortalConfigSelfMainIssuerBindingAndSourcePin(t *testing.T) {
	srv := newTestDaemonServer(t)
	fixedNow := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	srv.authLeaseClock = func() time.Time { return fixedNow }

	pcfg, err := srv.portalConfig(54321)
	if err != nil {
		t.Fatalf("portalConfig: %v", err)
	}
	if pcfg.IssueSelfMainLease == nil {
		t.Fatal("portalConfig left IssueSelfMainLease nil")
	}
	if pcfg.InstanceID != srv.daemonID {
		t.Fatal("portalConfig InstanceID is not the owning daemon audience")
	}

	master := "i189-bind-master-0123456789"
	req := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	if !pcfg.IssueSelfMainLease(rec, req, master) {
		t.Fatal("wired self main issuer returned false for valid master and audience")
	}
	mainCookieName := t52CookieName(t, authn.PurposeMain, srv.daemonID)
	dshCookieName := t52CookieName(t, authn.PurposeDsh, srv.daemonID)
	var mc *http.Cookie
	legacyClear := false
	for _, ck := range rec.Result().Cookies() {
		switch ck.Name {
		case mainCookieName:
			mc = ck
		case "mw_token":
			legacyClear = ck.Value == "" && ck.MaxAge <= 0 && ck.Path == "/"
		}
		if ck.Name == dshCookieName {
			t.Fatal("wired self main issuer planted a dsh cookie")
		}
	}
	if mc == nil || !mc.HttpOnly || mc.SameSite != http.SameSiteLaxMode || mc.Path != "/" || mc.MaxAge != 86400 || !mc.Secure || !legacyClear {
		t.Fatal("wired self main issuer cookie attributes mismatch")
	}
	claims, err := authn.VerifyLease(master, mc.Value, authn.PurposeMain, srv.daemonID, srv.authLeaseClock)
	if err != nil || claims.Purpose != authn.PurposeMain || claims.Audience != srv.daemonID || !claims.Expiry.Equal(fixedNow.Add(24*time.Hour)) {
		t.Fatalf("wired self main issuer lease claims mismatch: err=%v", err)
	}

	emptyRec := httptest.NewRecorder()
	if pcfg.IssueSelfMainLease(emptyRec, httptest.NewRequest(http.MethodGet, "/", nil), "") || len(emptyRec.Result().Cookies()) != 0 {
		t.Fatal("wired self main issuer must refuse an empty master token with zero cookies")
	}

	src, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	pin := regexp.MustCompile(`(?s)func \(s \*Server\) portalConfig.*?IssueSelfMainLease:\s*s\.authIssueMainLease`)
	if !pin.Match(src) {
		t.Fatal("portalConfig does not wire IssueSelfMainLease: s.authIssueMainLease verbatim")
	}
}
