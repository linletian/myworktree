package app

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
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

const issue188Master = "issue188-synthetic-master-token"

type issue188TokenState struct {
	token string
	fail  bool
}

type issue188Fixture struct {
	t      *testing.T
	srv    *Server
	rev    *authn.Revocation
	tokens *atomic.Value
}

func issue188Blob(t *testing.T, proxyHost, proxyPort string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(dsh_web.Blob{
		Host: "127.0.0.1", Port: "40000",
		ProxyHost: proxyHost, ProxyPort: proxyPort,
		IframeURL: "http://" + proxyHost + ":" + proxyPort + "/",
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func issue188Instance(t *testing.T, id, status, proxyHost, proxyPort string) store.ManagedInstance {
	t.Helper()
	return managedTestInstance(id, store.KindDsh, t.TempDir(), status, issue188Blob(t, proxyHost, proxyPort))
}

func newIssue188Fixture(t *testing.T, instances []store.ManagedInstance) *issue188Fixture {
	t.Helper()
	if instances == nil {
		instances = []store.ManagedInstance{
			issue188Instance(t, "inst-a", "running", "0.0.0.0", "41001"),
			issue188Instance(t, "inst-b", "running", "0.0.0.0", "41002"),
		}
	}
	srv, _ := newIsolatedTestServerWithDsh(t, store.State{
		Instances: instances,
	})
	srv.cfg.ListenAddr = "0.0.0.0:38801"
	tokens := &atomic.Value{}
	tokens.Store(issue188TokenState{token: issue188Master})
	srv.authLoader = func() (string, error) {
		st := tokens.Load().(issue188TokenState)
		if st.fail {
			return "", errors.New("issue188 synthetic token load failure")
		}
		return st.token, nil
	}
	rev := srv.AuthnCenter()
	srv.dshDrv.Proxy.RequireToken = true
	srv.dshDrv.Proxy.BindHost = "0.0.0.0"
	srv.dshDrv.Proxy.ClientToken = dshClientTokenSource(rev)
	srv.dshDrv.ProxyStarter = srv.dshDrv.ProxyStarterFn()
	f := &issue188Fixture{t: t, srv: srv, rev: rev, tokens: tokens}
	f.setToken(issue188Master)
	return f
}

func (f *issue188Fixture) setToken(token string) {
	f.t.Helper()
	f.tokens.Store(issue188TokenState{token: token})
	if res := f.rev.Refresh(f.srv.tokenLoader()); !res.OK {
		f.t.Fatalf("token refresh to %d-byte token failed", len(token))
	}
}

func (f *issue188Fixture) failTokenLoad() {
	f.t.Helper()
	f.tokens.Store(issue188TokenState{fail: true})
	if res := f.rev.Refresh(f.srv.tokenLoader()); res.OK {
		f.t.Fatal("token load failure was expected")
	}
}

func (f *issue188Fixture) info(id, remoteAddr, host, xff string, cookies ...*http.Cookie) (string, map[string]any) {
	f.t.Helper()
	return f.infoTarget("/api/instances/dsh?id="+url.QueryEscape(id), remoteAddr, host, xff, cookies...)
}

func (f *issue188Fixture) infoTarget(target, remoteAddr, host, xff string, cookies ...*http.Cookie) (string, map[string]any) {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.RemoteAddr = remoteAddr
	req.Host = host
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	f.srv.handleInstanceDshInfo(w, req)
	if w.Code != http.StatusOK {
		f.t.Fatalf("dsh info status = %d, want 200", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, issue188Master) {
		f.t.Fatal("dsh info response leaks the master token")
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		f.t.Fatal(err)
	}
	src, _ := resp["iframe_src"].(string)
	return src, resp
}

func assertNoCredentialQuery(t *testing.T, src string) {
	t.Helper()
	u, err := url.Parse(src)
	if err != nil {
		t.Fatalf("iframe_src is not a valid URL (len=%d)", len(src))
	}
	if u.RawQuery != "" || u.Query().Has("token") || u.Query().Has(authq.LeaseQueryParam) {
		t.Fatalf("loopback iframe_src must carry no query credential (len=%d)", len(src))
	}
}

func TestIssue188DshInfoLoopbackPeerSrc(t *testing.T) {
	f := newIssue188Fixture(t, nil)

	srcA, respA := f.info("inst-a", "127.0.0.1:51000", "127.0.0.1:38801", "")
	if srcA != "http://127.0.0.1:41001/" {
		t.Fatalf("loopback src A = %q, want credential-free loopback proxy URL", srcA)
	}
	assertNoCredentialQuery(t, srcA)
	if respA["proxy_host"] != "127.0.0.1" || respA["proxy_port"] != "41001" {
		t.Fatalf("loopback proxy A = %v:%v", respA["proxy_host"], respA["proxy_port"])
	}

	srcB, respB := f.info("inst-b", "127.0.0.1:51001", "127.0.0.1:38801", "")
	if srcB != "http://127.0.0.1:41002/" || srcB == srcA {
		t.Fatalf("loopback src B = %q, want its own proxy URL distinct from A (len=%d)", srcB, len(srcA))
	}
	assertNoCredentialQuery(t, srcB)
	if respB["proxy_port"] != "41002" {
		t.Fatalf("loopback proxy B port = %v", respB["proxy_port"])
	}

	// Another 127/8 address is still loopback; XFF must not reclassify it.
	srcLoop, _ := f.info("inst-a", "127.0.0.2:51002", "127.0.0.1:38801", "203.0.113.200")
	if srcLoop != srcA {
		t.Fatalf("127/8 peer with external XFF changed src (len=%d, want %d)", len(srcLoop), len(srcA))
	}

	// Host localhost keeps the existing local URL shape and stays credential-free.
	srcLocalhost, _ := f.info("inst-a", "127.0.0.1:51003", "localhost:38801", "")
	if srcLocalhost != "http://localhost:41001/" {
		t.Fatalf("localhost src = %q", srcLocalhost)
	}
	assertNoCredentialQuery(t, srcLocalhost)

	// Stale, forged or wrong-purpose cookies on a loopback peer do not suppress
	// the src and do not append a lease.
	foreignAud, err := authn.IssueLease(issue188Master, authn.PurposeMain, "issue188foreign", authn.MaxLeaseTTL, nil)
	if err != nil {
		t.Fatal(err)
	}
	portalLease, err := authn.IssueLease(issue188Master, authn.PurposePortal, f.srv.DaemonInstanceID(), authn.MaxLeaseTTL, nil)
	if err != nil {
		t.Fatal(err)
	}
	mainName := t45CookieName(t, authn.PurposeMain, f.srv.DaemonInstanceID())
	portalName := t45CookieName(t, authn.PurposePortal, f.srv.DaemonInstanceID())
	srcCookie, _ := f.info("inst-a", "127.0.0.1:51004", "127.0.0.1:38801", "",
		&http.Cookie{Name: mainName, Value: "forged-lease"},
		&http.Cookie{Name: portalName, Value: portalLease},
		&http.Cookie{Name: "mw_main_issue188foreign_lease", Value: foreignAud},
	)
	if srcCookie != srcA {
		t.Fatalf("cookies on loopback peer altered credential-free src (got len=%d)", len(srcCookie))
	}

	// A loopback peer holding a VALID main lease still gets the credential-free
	// src, byte-identical to the no-cookie src (no dsh lease is minted).
	validMain := t45MainLogin(t, f.srv, issue188Master)
	srcWithMain, _ := f.info("inst-a", "127.0.0.1:51005", "127.0.0.1:38801", "", validMain)
	if srcWithMain != srcA {
		t.Fatalf("valid main lease on loopback peer altered src (got len=%d, want len=%d)", len(srcWithMain), len(srcA))
	}
	assertNoCredentialQuery(t, srcWithMain)
}

func TestIssue188DshInfoNonLoopbackPeerFailClosedAndLeaseFlow(t *testing.T) {
	f := newIssue188Fixture(t, nil)
	mainCookie := t45MainLogin(t, f.srv, issue188Master)

	mainName := mainCookie.Name
	expiredValue, err := authn.IssueLease(issue188Master, authn.PurposeMain, f.srv.DaemonInstanceID(), time.Minute, func() time.Time {
		return time.Now().Add(-2 * time.Hour)
	})
	if err != nil {
		t.Fatal(err)
	}
	foreignLease, err := authn.IssueLease(issue188Master, authn.PurposeMain, "issue188foreign", authn.MaxLeaseTTL, nil)
	if err != nil {
		t.Fatal(err)
	}
	portalLease, err := authn.IssueLease(issue188Master, authn.PurposePortal, f.srv.DaemonInstanceID(), authn.MaxLeaseTTL, nil)
	if err != nil {
		t.Fatal(err)
	}
	portalName := t45CookieName(t, authn.PurposePortal, f.srv.DaemonInstanceID())

	rows := []struct {
		name       string
		remoteAddr string
		xff        string
		target     string
		cookies    []*http.Cookie
	}{
		{name: "no cookie", remoteAddr: "203.0.113.20:51000"},
		{name: "XFF loopback spoof", remoteAddr: "203.0.113.20:51000", xff: "127.0.0.1"},
		{name: "XFF chain spoof", remoteAddr: "203.0.113.20:51000", xff: "203.0.113.7, 127.0.0.1"},
		{name: "RemoteAddr without port", remoteAddr: "203.0.113.20"},
		{name: "empty RemoteAddr", remoteAddr: ""},
		{name: "IPv6 peer matches main withAuth non-loopback", remoteAddr: "[::1]:51000"},
		{name: "forged main lease", remoteAddr: "203.0.113.20:51000", cookies: []*http.Cookie{{Name: mainName, Value: "forged"}}},
		{name: "expired main lease", remoteAddr: "203.0.113.20:51000", cookies: []*http.Cookie{{Name: mainName, Value: expiredValue}}},
		{name: "portal purpose lease", remoteAddr: "203.0.113.20:51000", cookies: []*http.Cookie{{Name: portalName, Value: portalLease}}},
		{name: "foreign audience main lease", remoteAddr: "203.0.113.20:51000", cookies: []*http.Cookie{{Name: "mw_main_issue188foreign_lease", Value: foreignLease}}},
		{name: "legacy mw_token cookie", remoteAddr: "203.0.113.20:51000", cookies: []*http.Cookie{{Name: "mw_token", Value: issue188Master}}},
		{name: "query master token without main lease", remoteAddr: "203.0.113.20:51000", target: "/api/instances/dsh?id=inst-a&token=" + url.QueryEscape(issue188Master)},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			target := tc.target
			if target == "" {
				target = "/api/instances/dsh?id=inst-a"
			}
			src, _ := f.infoTarget(target, tc.remoteAddr, "203.0.113.20:38801", tc.xff, tc.cookies...)
			if src != "" {
				t.Errorf("remote iframe_src must be empty (len=%d)", len(src))
			}
		})
	}

	// Valid main lease: one-shot dsh lease, same audience, passes the real gate
	// and plants the dsh cookie (matrix #4), including with a loopback XFF header.
	src, _ := f.info("inst-a", "203.0.113.20:51000", "203.0.113.20:38801", "127.0.0.1", mainCookie)
	u, err := url.Parse(src)
	if err != nil || u.Scheme != "http" || u.Host != "203.0.113.20:41001" || u.Path != "/" {
		t.Fatalf("remote lease src URL shape invalid (len=%d, parse err=%v)", len(src), err)
	}
	assertSrcToken(t, src, "", false)
	lease := srcLease(t, src)
	if lease == "" {
		t.Fatal("valid main lease produced no dsh lease in remote src")
	}
	if _, err := authn.VerifyLease(issue188Master, lease, authn.PurposeDsh, f.srv.DaemonInstanceID(), nil); err != nil {
		t.Fatalf("remote src lease failed dsh/audience verification: %v", err)
	}

	gateReq := httptest.NewRequest(http.MethodGet, src, nil)
	gateReq.RemoteAddr = "203.0.113.20:51000"
	gateRec := httptest.NewRecorder()
	if status, _ := f.srv.dshDrv.Proxy.CheckTokenGate(gateRec, gateReq); status != http.StatusOK {
		t.Fatalf("real gate refused the minted src lease: status %d", status)
	}
	dshName := t45CookieName(t, authn.PurposeDsh, f.srv.DaemonInstanceID())
	foundDshCookie := false
	for _, c := range gateRec.Result().Cookies() {
		if c.Name == dshName && c.Value != "" {
			foundDshCookie = true
		}
	}
	if !foundDshCookie {
		t.Fatalf("gate did not plant %s", dshName)
	}
}

func TestIssue188DshInfoEmptyUnknownOrUnwiredToken(t *testing.T) {
	for _, mode := range []string{"empty token", "load failure", "unwired bridge"} {
		t.Run(mode, func(t *testing.T) {
			f := newIssue188Fixture(t, nil)
			mainCookie := t45MainLogin(t, f.srv, issue188Master)
			switch mode {
			case "empty token":
				f.setToken("")
			case "load failure":
				f.failTokenLoad()
			case "unwired bridge":
				f.srv.dshDrv.Proxy.ClientToken = nil
			}

			// Remote stays fail-closed, with or without a previously minted main lease.
			if src, _ := f.info("inst-a", "203.0.113.20:51000", "203.0.113.20:38801", ""); src != "" {
				t.Errorf("remote no-cookie src non-empty (len=%d) under %s", len(src), mode)
			}
			if src, _ := f.info("inst-a", "203.0.113.20:51000", "203.0.113.20:38801", "", mainCookie); src != "" {
				t.Errorf("remote main-cookie src non-empty (len=%d) under %s", len(src), mode)
			}

			// Loopback bypass does not consult the token bridge, just like the proxy.
			src, _ := f.info("inst-a", "127.0.0.1:51000", "127.0.0.1:38801", "")
			if src != "http://127.0.0.1:41001/" {
				t.Errorf("loopback src under %s = %q, want credential-free proxy URL", mode, src)
			}
			assertNoCredentialQuery(t, src)
		})
	}
}

func TestIssue188DshInfoLoopbackStillRequiresNavigableValidAddress(t *testing.T) {
	instances := []store.ManagedInstance{
		issue188Instance(t, "inst-starting", "starting", "0.0.0.0", "41001"),
		issue188Instance(t, "inst-stopped", "stopped", "0.0.0.0", "41002"),
		issue188Instance(t, "inst-noport", "running", "0.0.0.0", ""),
		issue188Instance(t, "inst-badproxy", "running", "bad host", "41004"),
		issue188Instance(t, "inst-wildcard", "running", "0.0.0.0", "41005"),
	}
	f := newIssue188Fixture(t, instances)
	for _, id := range []string{"inst-starting", "inst-stopped", "inst-noport"} {
		src, resp := f.info(id, "127.0.0.1:51000", "127.0.0.1:38801", "")
		if src != "" {
			t.Errorf("%s loopback src = %q, want empty", id, src)
		}
		if resp["proxy_host"] != "" || resp["proxy_port"] != "" {
			t.Errorf("%s non-navigable proxy fields not blanked", id)
		}
	}
	if src, _ := f.info("inst-badproxy", "127.0.0.1:51000", "127.0.0.1:38801", ""); src != "" {
		t.Errorf("invalid ProxyHost on loopback peer yielded src of len=%d", len(src))
	}
	if src, _ := f.info("inst-wildcard", "127.0.0.1:51000", "bad/host", ""); src != "" {
		t.Errorf("invalid r.Host on loopback peer yielded src of len=%d", len(src))
	}
}

func TestIssue188DshLoopbackRealFrontAndProxyChain(t *testing.T) {
	var lanIP string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("interface addrs: %v", err)
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok {
			if ip := ipn.IP.To4(); ip != nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() {
				lanIP = ip.String()
				break
			}
		}
	}
	if lanIP == "" {
		t.Skip("no bindable non-loopback IPv4 available for the remote gate")
	}

	type upstreamHit struct {
		rawQuery string
		mwCookie bool
	}
	newUpstream := func(marker string, mu *sync.Mutex, hits *[]upstreamHit) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mwCookie := false
			for _, c := range r.Cookies() {
				if strings.HasPrefix(c.Name, "mw_") {
					mwCookie = true
				}
			}
			mu.Lock()
			*hits = append(*hits, upstreamHit{rawQuery: r.URL.RawQuery, mwCookie: mwCookie})
			mu.Unlock()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, "<!doctype html><title>"+marker+"</title><body>"+marker+"</body>")
		}))
	}
	var mu sync.Mutex
	var hitsA, hitsB []upstreamHit
	upA := newUpstream("issue188-upstream-A", &mu, &hitsA)
	t.Cleanup(upA.Close)
	upB := newUpstream("issue188-upstream-B", &mu, &hitsB)
	t.Cleanup(upB.Close)

	uA, err := url.Parse(upA.URL)
	if err != nil {
		t.Fatal(err)
	}
	uB, err := url.Parse(upB.URL)
	if err != nil {
		t.Fatal(err)
	}

	f := newIssue188Fixture(t, []store.ManagedInstance{
		issue188Instance(t, "inst-a", "running", "0.0.0.0", "1"),
		issue188Instance(t, "inst-b", "running", "0.0.0.0", "2"),
	})
	srv := f.srv

	// Re-capture the production starter with RemoteBind too, mirroring New().
	srv.dshDrv.Proxy.RemoteBind = dshRemoteBind(srv.AuthnCenter())
	srv.dshDrv.ProxyStarter = srv.dshDrv.ProxyStarterFn()

	startProxy := func(id string, upURL *url.URL) string {
		t.Helper()
		_, port, closeFn, err := srv.dshDrv.ProxyStarter(&dsh_web.Handle{}, upURL.Hostname(), upURL.Port())
		if err != nil {
			t.Fatalf("ProxyStarter for %s: %v", id, err)
		}
		if closeFn == nil {
			t.Fatalf("ProxyStarter for %s returned nil closeFn", id)
		}
		t.Cleanup(func() { closeFn() })
		raw, merr := json.Marshal(dsh_web.Blob{
			Host: upURL.Hostname(), Port: upURL.Port(),
			ProxyHost: "0.0.0.0", ProxyPort: port,
			WorktreeAbs: srv.root, RemoteCapable: true,
		})
		if merr != nil {
			t.Fatal(merr)
		}
		if err := srv.instanceMgr.UpdateKindBlob(id, raw); err != nil {
			t.Fatalf("backfill blob %s: %v", id, err)
		}
		return port
	}
	proxyPortA := startProxy("inst-a", uA)
	proxyPortB := startProxy("inst-b", uB)
	if proxyPortA == proxyPortB {
		t.Fatal("two proxies got the same port")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/login", srv.handleLogin)
	mux.HandleFunc("/api/instances/dsh", srv.handleInstanceDshInfo)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "main-page-ok")
	})
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	_, frontPort, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	front := &http.Server{Handler: srv.withAuth(mux)}
	go func() { _ = front.Serve(ln) }()
	t.Cleanup(func() { _ = front.Close() })

	newClient := func() *http.Client {
		jar, jerr := cookiejar.New(nil)
		if jerr != nil {
			t.Fatal(jerr)
		}
		return &http.Client{
			Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
			Jar:       jar,
			Timeout:   5 * time.Second,
		}
	}
	getBody := func(c *http.Client, rawURL string, hdr map[string]string) (int, string, *url.URL, http.Header) {
		t.Helper()
		req, rerr := http.NewRequest(http.MethodGet, rawURL, nil)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, gerr := c.Do(req)
		if gerr != nil {
			t.Fatalf("GET %s failed: %v", rawURL, gerr)
		}
		defer resp.Body.Close()
		b, berr := io.ReadAll(resp.Body)
		if berr != nil {
			t.Fatal(berr)
		}
		return resp.StatusCode, string(b), resp.Request.URL, resp.Header
	}
	fetchInfoSrc := func(c *http.Client, frontBase, id string) (int, string) {
		t.Helper()
		code, body, _, _ := getBody(c, frontBase+"/api/instances/dsh?id="+id, map[string]string{"Accept": "application/json"})
		if code != http.StatusOK {
			return code, ""
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatal(err)
		}
		src, _ := m["iframe_src"].(string)
		return code, src
	}

	loopClient := newClient()
	loopBase := "http://127.0.0.1:" + frontPort
	code, body, _, _ := getBody(loopClient, loopBase+"/", nil)
	if code != http.StatusOK || body != "main-page-ok" {
		t.Fatalf("loopback main page without login = (%d, %q)", code, body)
	}
	codeA, srcA := fetchInfoSrc(loopClient, loopBase, "inst-a")
	codeB, srcB := fetchInfoSrc(loopClient, loopBase, "inst-b")
	if codeA != http.StatusOK || codeB != http.StatusOK || srcA == "" || srcB == "" || srcA == srcB {
		t.Fatalf("loopback srcs = (%d, len %d) / (%d, len %d), want two distinct non-empty srcs", codeA, len(srcA), codeB, len(srcB))
	}
	for _, item := range []struct{ src, port, marker string }{
		{srcA, proxyPortA, "issue188-upstream-A"},
		{srcB, proxyPortB, "issue188-upstream-B"},
	} {
		u, perr := url.Parse(item.src)
		if perr != nil || u.Hostname() != "127.0.0.1" || u.Port() != item.port {
			t.Fatalf("loopback src must name 127.0.0.1:%s (parse err=%v)", item.port, perr)
		}
		assertNoCredentialQuery(t, item.src)
		sc, body, finalURL, _ := getBody(loopClient, item.src, nil)
		if sc != http.StatusOK || !strings.Contains(body, item.marker) || finalURL.RawQuery != "" {
			t.Fatalf("loopback iframe navigation failed: status=%d marker=%v queryLen=%d", sc, strings.Contains(body, item.marker), len(finalURL.RawQuery))
		}
	}

	// Remote peer without login: main withAuth rejects the API before any src.
	remoteBase := "http://" + net.JoinHostPort(lanIP, frontPort)
	remoteClient := newClient()
	codeUnauth, bodyUnauth, _, _ := getBody(remoteClient, remoteBase+"/api/instances/dsh?id=inst-a", map[string]string{"Accept": "application/json"})
	if codeUnauth != http.StatusUnauthorized || strings.Contains(bodyUnauth, proxyPortA) {
		t.Fatalf("remote unauthenticated info = status %d, must be 401 without proxy address", codeUnauth)
	}

	// Real /login form login over the non-loopback address plants main lease.
	form := url.Values{"token": {issue188Master}, "next": {"/"}}
	loginReq, err := http.NewRequest(http.MethodPost, remoteBase+"/login", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	loginReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResp, err := remoteClient.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, loginResp.Body)
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("remote login final status = %d, want 200 after redirect", loginResp.StatusCode)
	}
	mainName := t45CookieName(t, authn.PurposeMain, srv.DaemonInstanceID())
	hasMainCookie := false
	for _, c := range remoteClient.Jar.Cookies(loginResp.Request.URL) {
		if c.Name == mainName && c.Value != "" {
			hasMainCookie = true
		}
	}
	if !hasMainCookie {
		t.Fatal("remote login did not leave a main lease cookie in the jar")
	}

	codeRemote, srcRemote := fetchInfoSrc(remoteClient, remoteBase, "inst-a")
	if codeRemote != http.StatusOK || srcLease(t, srcRemote) == "" {
		t.Fatalf("remote main-lease info = (status %d, src len %d), want lease-bearing src", codeRemote, len(srcRemote))
	}
	assertSrcToken(t, srcRemote, "", false)
	codeFirst, bodyFirst, finalURL, _ := getBody(remoteClient, srcRemote, nil)
	if codeFirst != http.StatusOK || !strings.Contains(bodyFirst, "issue188-upstream-A") {
		t.Fatalf("remote first navigation did not reach upstream A: status=%d", codeFirst)
	}
	if finalURL.RawQuery != "" || strings.Contains(finalURL.String(), authq.LeaseQueryParam) {
		t.Fatal("remote first navigation did not strip the lease query")
	}
	dshName := t45CookieName(t, authn.PurposeDsh, srv.DaemonInstanceID())
	hasDshCookie := false
	for _, c := range remoteClient.Jar.Cookies(finalURL) {
		if c.Name == dshName && c.Value != "" {
			hasDshCookie = true
		}
	}
	if !hasDshCookie {
		t.Fatalf("remote navigation did not plant %s in jar", dshName)
	}

	// Upstream saw neither query credentials nor mw_ cookies on any hit.
	mu.Lock()
	defer mu.Unlock()
	if len(hitsA) == 0 || len(hitsB) == 0 {
		t.Fatalf("upstreams were not hit: A=%d B=%d", len(hitsA), len(hitsB))
	}
	for i, h := range append(append([]upstreamHit{}, hitsA...), hitsB...) {
		if h.rawQuery != "" || h.mwCookie {
			t.Fatalf("upstream hit %d leaked query (len=%d) or mw_ cookie=%v", i, len(h.rawQuery), h.mwCookie)
		}
	}
}
