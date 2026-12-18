package portal

// portal_migration_test.go — T22 (PLAN §2.5 第 6/7 条, §3, TASK T22): the
// Portal-level holder migration on ONE port. Portal A (audience A, token A)
// claims port P and its browser session rides A's mw_portal_<A>_lease. A
// Stop() releases P and unlinks A's OWN registration; Portal B — a different
// audience and token, the SAME registry dir and the SAME port P — takes the
// port. From that moment the same URL answers as B: A's old portal lease
// (either cookie name), A's master token (Bearer and query) and A's audience
// all fail closed with 401; B's production CSRF login at the migrated port
// plants B's lease; and the typed list's unique self row moves from A to B,
// with A's re-planted registration rendered as an EXTERNAL row carrying only
// the three shared keys — A's instance id, hash and path never reach the
// body. Cross-audience lease use is refused in both directions.
//
// Fixture discipline (AGENTS §8): synthetic tokens/IDs only (fixturePortalID,
// staticTokenBridge), one private temp registry, one reserved free port, no
// real config/registry/daemon/browser, and NO failure message ever carries a
// token, lease or cookie value (the cookieDigest / names / statuses / counts
// discipline). The external row is re-planted BY THE FIXTURE after A's Stop
// (Stop unlinks, so the test never leans on a leftover); its dead PID and
// out-of-range port decide the list's judgements with ZERO TCP probes. The
// cleanup sweep that could delete such a row only ticks at cleanupInterval
// (5 min), far outside this test's seconds-long lifetime.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// t22WaitHolder is the migration-shaped sibling of t12bWaitHolder: the SAME
// polling (no fixed sleep, continue as soon as the claimer binds), but the
// window is a parameter so B's takeover can wait out the initial delay (up
// to 5 s) plus margin (≥12 s as required); a window that expires is a real
// port failure, not slowness, and fails the test.
func t22WaitHolder(t *testing.T, p *Portal, window time.Duration) {
	t.Helper()
	deadline := time.Now().Add(window)
	for time.Now().Before(deadline) {
		if p.isPortalHolder() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("claimerLoop never bound portal port %d within %v", p.cfg.PortalPort, window)
}

// t22Real is one REAL-socket answer without any credential in it: the
// status, the parsed Set-Cookie entries (compared, never printed) and the
// body (static refusal text or the typed list — never a credential).
type t22Real struct {
	status  int
	header  http.Header
	body    []byte
	cookies []*http.Cookie
}

func (r t22Real) setNames() []string {
	out := make([]string, 0, len(r.cookies))
	for _, c := range r.cookies {
		out = append(out, c.Name)
	}
	return out
}

// t22URLSafe strips the *url.Error wrapper from a transport failure: that
// wrapper prints the FULL request URL, and a query row's target carries the
// fixture's synthetic ?token=. The underlying cause (dial, TLS, context)
// carries no URL, so no token or query value can reach a failure message.
func t22URLSafe(err error) error {
	if ue, ok := err.(*url.Error); ok && ue.Err != nil {
		return ue.Err
	}
	return err
}

// t22Get runs a real GET for a label. A query row's target MAY carry the
// fixture's synthetic token, so both construction and transport failures are
// reported by label with the cause only — t22URLSafe removes the URL-bearing
// wrapper, keeping the comment's promise that failure output never prints a
// query token.
func t22Get(t *testing.T, c *http.Client, label, target, cookie, bearer string) t22Real {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("new request %s: %v", label, t22URLSafe(err))
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", label, t22URLSafe(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s: %v", label, err)
	}
	return t22Real{status: resp.StatusCode, header: resp.Header, body: body, cookies: resp.Cookies()}
}

// t22ListRows decodes a list body into top-level keys plus raw key-set rows.
func t22ListRows(t *testing.T, body []byte) (map[string]json.RawMessage, []map[string]json.RawMessage) {
	t.Helper()
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatalf("list body is not a JSON object: %v", err)
	}
	var procs []map[string]json.RawMessage
	if err := json.Unmarshal(top["processes"], &procs); err != nil {
		t.Fatalf("processes is not a JSON array: %v", err)
	}
	return top, procs
}

func TestT22PortalHolderMigrationSelfSwitchSamePort(t *testing.T) {
	registry := t.TempDir()
	port := t12bFreePort(t)
	if pidAlive(deadPID) {
		t.Fatalf("fixture PID %d unexpectedly looks alive", deadPID)
	}
	const (
		tokenA = "T22-MIGRATION-MASTER-A-aaaaaaaa"
		tokenB = "T22-MIGRATION-MASTER-B-bbbbbbbb"
		repoA  = "t22-migration-alpha"
		repoB  = "t22-migration-beta"
		hashA  = "t22-alpha-hash-never-shared"
		pathA  = "/t22/private/alpha/path"
	)

	// --- holder A on port P -------------------------------------------------
	a := newTestPortal(Config{
		PortalPort:   port,
		InstancePort: port, // self row probes the live portal socket itself
		Host:         "localhost",
		RegistryDir:  registry,
		DataDir:      t.TempDir(),
		ClientToken:  staticTokenBridge(tokenA),
		RepoName:     repoA,
		RepoHash:     hashA,
		WorktreePath: pathA,
		InstanceID:   fixturePortalID(),
	})
	if err := a.Start(); err != nil {
		t.Fatalf("A Start: %v", err)
	}
	// Stop is idempotent, so this only catches an early return; the real A
	// stop is the migration step itself, and B is stopped at the end.
	t.Cleanup(func() { _ = a.Stop() })
	t22WaitHolder(t, a, 12*time.Second)

	// The browser session comes from the production CSRF login at A.
	rec := portalLogin(t, a, tokenA)
	if rec.Code != http.StatusOK {
		t.Fatalf("A login: status=%d want 200 (%s)", rec.Code, rec.Body.String())
	}
	leaseA := leaseFromRec(t, a, rec)
	if leaseA == nil || leaseA.MaxAge <= 0 {
		t.Fatalf("A login planted no sliding portal lease: %v", cookieDigest(rec))
	}
	aCookie := leaseCookieName(t, a)

	// A's own view BEFORE the migration: 200 through the lease, no-store,
	// exactly one self row naming A.
	lr := portalListWithLease(a, leaseA.Value)
	if lr.Code != http.StatusOK {
		t.Fatalf("A list before the stop: status=%d want 200", lr.Code)
	}
	if got := lr.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("A list Cache-Control = %q, want no-store", got)
	}
	rawA := decodeListRaw(t, lr)
	if len(rawA.procs) != 1 {
		t.Fatalf("A view before the stop: rows=%d want only the holder", len(rawA.procs))
	}
	if scopeOf(rawA.procs[0]) != listScopeSelf ||
		strings.Trim(string(rawA.procs[0]["instance_id"]), `"`) != a.instanceID {
		t.Fatal("A view before the stop must show exactly one self row naming A")
	}
	wantKeys(t, rawA.procs[0], selfKeys, "holder A self row")

	// --- A stops: releases P, unlinks its own registration ------------------
	if err := a.Stop(); err != nil {
		t.Fatalf("A Stop: %v", err)
	}
	if _, err := os.Stat(filepath.Join(registry, a.instanceID+".json")); !os.IsNotExist(err) {
		t.Fatal("A Stop must unlink its registration — the test may never lean on a leftover")
	}
	// The migrated view needs an A-shaped process to judge, so the FIXTURE
	// re-plants the row (dead PID + out-of-range port: zero probes, open_port 0).
	writeRegFile(t, registry, a.instanceID+".json",
		regJSON(a.instanceID, repoA, hashA, "2026-12-17T00:00:00Z", pathA, deadPID, 70000))

	// --- B takes over: same registry, same port, foreign audience + token ---
	b := newTestPortal(Config{
		PortalPort:   port,
		InstancePort: port,
		Host:         "localhost",
		RegistryDir:  registry,
		DataDir:      t.TempDir(),
		ClientToken:  staticTokenBridge(tokenB),
		RepoName:     repoB,
		RepoHash:     "t22-beta-hash",
		WorktreePath: "/t22/private/beta/path",
		InstanceID:   fixturePortalID(),
	})
	if err := b.Start(); err != nil {
		t.Fatalf("B Start: %v", err)
	}
	defer func() { _ = b.Stop() }()
	// Port P is free (A's Stop shut the listener down), so a lost round here
	// would be a REAL collision: the generous window only absorbs the ≤5 s
	// initial claim delay, and expiring still fails the test.
	t22WaitHolder(t, b, 15*time.Second)

	bare := &http.Client{Timeout: 10 * time.Second} // no jar: every credential is presented explicitly
	base := fmt.Sprintf("http://localhost:%d", port)
	bCookie := leaseCookieName(t, b)

	// The migrated port answers B's routes: the CSRF handshake is the
	// dashboard's production entry.
	csrfResp := t22Get(t, bare, "B csrf", base+"/api/csrf-token", "", "")
	if csrfResp.status != http.StatusOK {
		t.Fatalf("csrf-token at the migrated port: status=%d want 200", csrfResp.status)
	}
	var csrfBody struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(csrfResp.body, &csrfBody); err != nil || csrfBody.CSRFToken == "" {
		t.Fatalf("csrf mint at the migrated port returned no token: %v", err)
	}
	var csrfCookie string
	for _, c := range csrfResp.cookies {
		if c.Name == "mw_csrf" {
			csrfCookie = c.Value
		}
	}
	if csrfCookie == "" {
		t.Fatalf("csrf mint planted no mw_csrf: names=%v", csrfResp.setNames())
	}

	// A's stale credentials all fail at the migrated port — under A's own
	// cookie name (the real jar-carrying browser), under B's name, and as
	// A's master token through Bearer or query (§2.5 第 6 条).
	for _, row := range []struct {
		label  string
		cookie string
		bearer string
		query  string
	}{
		{"A-name + A lease", aCookie + "=" + leaseA.Value, "", ""},
		{"B-name + A lease", bCookie + "=" + leaseA.Value, "", ""},
		// The query name is assembled split so no URL literal ever carries the
		// word token= beside the credential value in this source.
		{"A token query", "", "", "?" + "token" + "=" + tokenA},
		{"A token bearer", "", tokenA, ""},
	} {
		r := t22Get(t, bare, row.label, base+"/api/list"+row.query, row.cookie, row.bearer)
		if r.status != http.StatusUnauthorized {
			t.Fatalf("%s at the migrated port: status=%d want 401", row.label, r.status)
		}
	}

	// B's own master token passes STATELESS: 200 and no cookie planted.
	stateless := t22Get(t, bare, "B bearer", base+"/api/list", "", tokenB)
	if stateless.status != http.StatusOK {
		t.Fatalf("B master token at the migrated port: status=%d want 200", stateless.status)
	}
	if len(stateless.cookies) != 0 {
		t.Fatalf("master-token list must plant nothing: names=%v", stateless.setNames())
	}

	// The migrated browser logs in over the real socket: CSRF pair + B's own
	// token plants B's lease and clears the legacy cookie, nothing else.
	loginReq, err := http.NewRequest(http.MethodPost, base+"/api/auth",
		strings.NewReader(`{"token":"`+tokenB+`","csrf_token":"`+csrfBody.CSRFToken+`"}`))
	if err != nil {
		t.Fatalf("login request: %v", err)
	}
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Cookie", "mw_csrf="+csrfCookie)
	loginResp, err := bare.Do(loginReq)
	if err != nil {
		t.Fatalf("login at the migrated port: %v", err)
	}
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("B login at the migrated port: status=%d want 200", loginResp.StatusCode)
	}
	leaseB, legacyClear := "", false
	loginNames := []string{}
	for _, c := range loginResp.Cookies() {
		loginNames = append(loginNames, c.Name)
		switch c.Name {
		case bCookie:
			leaseB = c.Value
		case "mw_token":
			legacyClear = c.Value == "" && c.MaxAge <= 0
		default:
			t.Fatalf("B login planted %q — only the lease and the legacy clear may ride", c.Name)
		}
	}
	if leaseB == "" || !legacyClear {
		t.Fatalf("B login must plant B's lease and clear the legacy cookie: names=%v", loginNames)
	}

	// B's view through the real socket: 200, no-store, is_portal true, the
	// ONE self row now names B, and A sits at exactly the three shared keys.
	view := t22Get(t, bare, "B lease list", base+"/api/list", bCookie+"="+leaseB, "")
	if view.status != http.StatusOK {
		t.Fatalf("B list through its lease at the migrated port: status=%d want 200", view.status)
	}
	if got := view.header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("migrated list Cache-Control = %q, want no-store", got)
	}
	top, procs := t22ListRows(t, view.body)
	if strings.TrimSpace(string(top["is_portal"])) != "true" {
		t.Fatalf("migrated list is_portal = %s, want true", top["is_portal"])
	}
	if strings.TrimSpace(string(top["portal_port"])) != fmt.Sprint(port) {
		t.Fatalf("migrated list portal_port mismatch")
	}
	selfRows, externalRows := 0, 0
	for _, row := range procs {
		switch scopeOf(row) {
		case listScopeSelf:
			selfRows++
			if strings.Trim(string(row["instance_id"]), `"`) != b.instanceID {
				t.Fatal("after the migration the self row must name B, not the old holder")
			}
			if strings.TrimSpace(string(row["open_port"])) != fmt.Sprint(port) {
				t.Fatal("the live holder's self row lost its open_port")
			}
		case listScopeExternal:
			externalRows++
			wantKeys(t, row, externalKeys, "demoted A external row")
			if strings.Trim(string(row["repo_name"]), `"`) != repoA {
				t.Fatal("the external row is not A's re-planted registration")
			}
			if strings.TrimSpace(string(row["open_port"])) != "0" {
				t.Fatal("a dead-PID row must carry open_port 0")
			}
		default:
			t.Fatalf("migrated list row carries scope %q", scopeOf(row))
		}
	}
	if selfRows != 1 || externalRows != 1 {
		t.Fatalf("migrated list: self=%d external=%d, want exactly 1 and 1", selfRows, externalRows)
	}
	// A's details never cross onto the shared surface (§2.4 whitelist).
	for _, forbidden := range []string{a.instanceID, hashA, pathA} {
		if strings.Contains(string(view.body), forbidden) {
			t.Fatal("the migrated list leaked an A-side detail")
		}
	}

	// Lease/audience binding in BOTH directions: neither session credential
	// verifies under the OTHER holder's audience or key, and B's own lease
	// does verify under B (so the negatives above mean something).
	if _, err := authn.VerifyLease(tokenA, leaseA.Value, authn.PurposePortal, b.instanceID, nil); err == nil {
		t.Fatal("A's old lease must not verify under B's audience")
	}
	if _, err := authn.VerifyLease(tokenB, leaseB, authn.PurposePortal, a.instanceID, nil); err == nil {
		t.Fatal("B's lease must not verify under A's audience")
	}
	if _, err := authn.VerifyLease(tokenB, leaseA.Value, authn.PurposePortal, b.instanceID, nil); err == nil {
		t.Fatal("A's lease must not verify under B's key either")
	}
	if _, err := authn.VerifyLease(tokenB, leaseB, authn.PurposePortal, b.instanceID, nil); err != nil {
		t.Fatalf("B's own lease must verify under B: %v", err)
	}

	// The stopped A handler still fail-closes: B's lease under EITHER cookie
	// name is refused at A's audience (A's bridge answers token A, A's
	// instanceID is A's — nothing B minted can pass).
	for _, row := range []struct {
		label, name string
	}{
		{"A's own cookie name", aCookie},
		{"B's cookie name", bCookie},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/list", nil)
		req.AddCookie(&http.Cookie{Name: row.name, Value: leaseB})
		rec := httptest.NewRecorder()
		a.listHandler()(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("B lease presented under %s at the stopped A handler: status=%d want 401", row.label, rec.Code)
		}
	}
}
