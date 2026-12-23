package portal

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
)

// === T28: the ONLY empty-config identity fallback in this package ===
//
// Production portal.New REFUSES an empty Config.InstanceID: the audience of
// mw_portal_<audience>_lease is minted once per myworktree process in
// app.New (PLAN §2.5 第 1/3 条, §4.3.1 第 1/8 条), and a Portal that invented
// its own identity would register a Dashboard row no main/dsh lease could
// ever agree with. These helpers are the documented, test-only fallback that
// TASK T28 allows — they live in a _test.go file on purpose, so no production
// path lazily generates an identity.

// fixturePortalID mints one opaque fixture audience in the same shape
// production uses (crypto/rand, hex-encoded, Cookie-name safe). Every call
// returns a different value, which is what lets the pre-existing cleanup and
// heartbeat tests keep running many Portals against one registry directory.
func fixturePortalID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// Test fixture only: a failing crypto/rand is a broken machine here,
		// and the honest reaction in a test is to stop, not to substitute an
		// identity — substituting one is exactly what production refuses to
		// do (see TestNewRefusesMissingInstanceID).
		panic("portal test fixture: crypto/rand failed")
	}
	return hex.EncodeToString(b)
}

// staticTokenBridge is the fixture form of the production ClientToken bridge
// (T40/T50 shape: token, generation, loadOK): one fixed token, always loaded
// successfully. Since T20b removed the retired portal.Config.AuthToken
// snapshot field, this helper IS the way a fixture states "this daemon has a
// stable client token" — the same credential meaning the old
// `AuthToken: "tok"` fixtures had, now on the one source any gate reads.
// An empty argument keeps the other old meaning: a CONFIRMED empty centre,
// which fails every protected route closed (401) while POST /api/auth keeps
// its "not configured" 400.
func staticTokenBridge(tok string) func() (string, uint64, bool) {
	return func() (string, uint64, bool) { return tok, 1, true }
}

// newTestPortal builds a fixture Portal, injecting a fresh fixture audience
// when the fixture did not name one. It calls the production New, so the
// fail-closed rule below is exercised by every one of these fixtures too.
func newTestPortal(cfg Config) *Portal {
	if cfg.InstanceID == "" {
		cfg.InstanceID = fixturePortalID()
	}
	// A fixture that names no bridge gets a CONFIRMED EMPTY centre, which is
	// fail-closed (protected routes 401, /api/auth 400) rather than an
	// unauthenticated surface. Fixtures that want a stable token pass
	// ClientToken: staticTokenBridge("tok"); tests that pin rotation, load
	// failure (503) or the empty centre assign cfg.ClientToken themselves —
	// the helper never overrides an installed bridge.
	if cfg.ClientToken == nil {
		cfg.ClientToken = staticTokenBridge("")
	}
	p, err := New(cfg)
	if err != nil {
		panic("portal test fixture: " + err.Error())
	}
	return p
}

// TestNewRefusesMissingInstanceID pins the production fail-closed entry of
// T28: no audience, no Portal — and no registration file, no heartbeat loop,
// no Dashboard row.
func TestNewRefusesMissingInstanceID(t *testing.T) {
	for name, cfg := range map[string]Config{
		"empty":       {PortalPort: 12345, RegistryDir: t.TempDir()},
		"blank":       {PortalPort: 12345, RegistryDir: t.TempDir(), InstanceID: "   "},
		"only spaces": {PortalPort: 12345, RegistryDir: t.TempDir(), InstanceID: "\t \n"},
	} {
		p, err := New(cfg)
		if !errors.Is(err, errMissingInstanceID) {
			t.Fatalf("%s: New err = %v, want errMissingInstanceID", name, err)
		}
		if p != nil {
			t.Fatalf("%s: New returned a non-nil Portal with an empty instance id", name)
		}
	}

	// A hand-assembled Portal (no New, so no validation happened) must still
	// refuse to Start under an empty audience: the guard is on the entry that
	// actually touches the registry.
	bare := &Portal{cfg: Config{PortalPort: 12345, RegistryDir: t.TempDir()}, done: make(chan struct{}), ready: make(chan struct{}), csrfState: newCSRFState()}
	if err := bare.Start(); !errors.Is(err, errMissingInstanceID) {
		t.Fatalf("bare Portal Start err = %v, want errMissingInstanceID", err)
	}
}

// TestRegistrationInstanceIDIsTheDaemonAudience pins the T28 requirement that
// the Dashboard registration names the OWNING DAEMON: the injected ID is the
// registration file name and the registration's instance_id, unchanged.
func TestRegistrationInstanceIDIsTheDaemonAudience(t *testing.T) {
	tmpDir := t.TempDir()
	audience := fixturePortalID()

	p := newTestPortal(Config{
		PortalPort:   12345,
		InstancePort: 54321,
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  tmpDir,
		RepoName:     "test-repo",
		RepoHash:     "abc123",
		WorktreePath: "/path/to/test-worktree",
		InstanceID:   audience,
	})
	if p.instanceID != audience {
		t.Fatalf("Portal identity = %q, want the injected daemon audience", p.instanceID)
	}
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration: %v", err)
	}

	regFile := filepath.Join(tmpDir, audience+".json")
	data, err := os.ReadFile(regFile)
	if err != nil {
		t.Fatalf("read %s: %v", filepath.Base(regFile), err)
	}
	var reg registration
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatalf("unmarshal registration: %v", err)
	}
	if reg.InstanceID != audience {
		t.Fatalf("registration instance_id = %q, want the daemon audience", reg.InstanceID)
	}
	// The audience must stay Cookie-name safe, or mw_portal_<audience>_lease
	// could not be minted for it (§2.5 第 3 条).
	name, err := authn.CookieName(authn.PurposePortal, audience)
	if err != nil {
		t.Fatalf("authn.CookieName(portal, daemon audience): %v", err)
	}
	if want := "mw_portal_" + audience + "_lease"; name != want {
		t.Fatalf("portal cookie name = %q, want %q", name, want)
	}
}

func TestRegistrationFileWriteRead(t *testing.T) {
	tmpDir := t.TempDir()

	cfg := Config{
		PortalPort:   12345,
		InstancePort: 54321,
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  tmpDir,
		RepoName:     "test-repo",
		RepoHash:     "abc123",
		WorktreePath: "/path/to/test-worktree",
	}

	p := newTestPortal(cfg)
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration: %v", err)
	}

	regFile := filepath.Join(tmpDir, p.instanceID+".json")
	data, err := os.ReadFile(regFile)
	if err != nil {
		t.Fatalf("failed to read registration file: %v", err)
	}

	var reg registration
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatalf("registration file is not valid JSON: %v", err)
	}

	if reg.InstanceID != p.instanceID {
		t.Fatalf("expected instanceID %q, got %q", p.instanceID, reg.InstanceID)
	}
	if reg.PID != os.Getpid() {
		t.Fatalf("expected PID %d, got %d", os.Getpid(), reg.PID)
	}
	if reg.Port != 54321 {
		t.Fatalf("expected port %d, got %d", 54321, reg.Port)
	}
	if reg.RepoName != "test-repo" {
		t.Fatalf("expected RepoName %q, got %q", "test-repo", reg.RepoName)
	}
	if reg.RepoHash != "abc123" {
		t.Fatalf("expected RepoHash %q, got %q", "abc123", reg.RepoHash)
	}
	if reg.StartedAt == "" {
		t.Fatal("expected StartedAt to be set")
	}
	if reg.Path != "/path/to/test-worktree" {
		t.Fatalf("expected Path %q, got %q", "/path/to/test-worktree", reg.Path)
	}
}

func TestIsPortalHolder(t *testing.T) {
	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	if p.isPortalHolder() {
		t.Fatal("new Portal should not be a portal holder")
	}
}

func TestIsProcessAlive_PIDNotExist(t *testing.T) {
	alive := isProcessAlive(999999, 0)
	if alive {
		t.Fatal("process with non-existent PID should not be alive")
	}
}

func TestIsProcessAlive_PIDExistsNoPort(t *testing.T) {
	alive := isProcessAlive(os.Getpid(), 0)
	if !alive {
		t.Fatal("current process should be alive even without port")
	}
}

func TestIsProcessAlive_InvalidPID(t *testing.T) {
	alive := isProcessAlive(-1, 0)
	if alive {
		t.Fatal("negative PID should not be considered alive")
	}
}

func TestCSRFGenerate(t *testing.T) {
	state := newCSRFState()
	token := state.generate()

	if len(token) != 64 {
		t.Fatalf("expected 64 char hex token, got %d", len(token))
	}

	token2 := state.generate()
	if token == token2 {
		t.Fatal("two generated tokens should be different")
	}
}

func TestCSRFVerifyAndConsume_Success(t *testing.T) {
	state := newCSRFState()
	token := state.generate()

	if !state.verifyAndConsume(token, token) {
		t.Fatal("verifyAndConsume should succeed with matching token")
	}

	if state.verifyAndConsume(token, token) {
		t.Fatal("second verification should fail (token already used)")
	}
}

func TestCSRFVerifyAndConsume_Mismatch(t *testing.T) {
	state := newCSRFState()
	token := state.generate()

	if state.verifyAndConsume(token, "different") {
		t.Fatal("verifyAndConsume should fail with mismatched token")
	}
}

func TestCSRFVerifyAndConsume_Reuse(t *testing.T) {
	state := newCSRFState()
	token := state.generate()

	if !state.verifyAndConsume(token, token) {
		t.Fatal("first verification should succeed")
	}
	if state.verifyAndConsume(token, token) {
		t.Fatal("second verification should fail (token already used)")
	}
}

func TestCSRFVerifyAndConsume_Expired(t *testing.T) {
	state := newCSRFState()
	state.used["old-token"] = time.Now().Add(-6 * time.Minute)

	if !state.verifyAndConsume("old-token", "old-token") {
		t.Fatal("expired token should be accepted (spec: not in used OR in used but > 5min TTL)")
	}
}

func TestCSRFAllowCSRFRequest_FirstRequest(t *testing.T) {
	state := newCSRFState()

	if !state.allowCSRFRequest("192.168.1.1") {
		t.Fatal("first request from IP should be allowed")
	}
}

func TestCSRFAllowCSRFRequest_RateLimit(t *testing.T) {
	state := newCSRFState()
	ip := "192.168.1.2"

	if !state.allowCSRFRequest(ip) {
		t.Fatal("first request should be allowed")
	}
	if state.allowCSRFRequest(ip) {
		t.Fatal("second request within 1 second should be rate limited")
	}
}

func TestCSRFAllowCSRFRequest_DifferentIPs(t *testing.T) {
	state := newCSRFState()

	if !state.allowCSRFRequest("192.168.1.1") {
		t.Fatal("first IP should be allowed")
	}
	if !state.allowCSRFRequest("192.168.1.2") {
		t.Fatal("different IP should be allowed")
	}
}

func TestCSRFCleanup(t *testing.T) {
	state := newCSRFState()

	state.used["old-token"] = time.Now().Add(-6 * time.Minute)
	state.rateLimits["old-ip"] = time.Now().Add(-6 * time.Minute)

	state.cleanup()

	if _, exists := state.used["old-token"]; exists {
		t.Fatal("old token should have been cleaned up")
	}
	if _, exists := state.rateLimits["old-ip"]; exists {
		t.Fatal("old IP rate limit should have been cleaned up")
	}
}

func TestPortalStructFields(t *testing.T) {
	cfg := Config{
		PortalPort:  12345,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: "/tmp/portal",
		RepoName:    "test-repo",
		RepoHash:    "abc123",
	}

	p := newTestPortal(cfg)

	if p.cfg.PortalPort != 12345 {
		t.Fatalf("expected PortalPort 12345, got %d", p.cfg.PortalPort)
	}
	if p.instanceID == "" {
		t.Fatal("instanceID should not be empty")
	}
	if p.done == nil {
		t.Fatal("done channel should be initialized")
	}
	if p.csrfState == nil {
		t.Fatal("csrfState should be initialized")
	}
}

func TestPortalCloseOnce(t *testing.T) {
	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	p.Stop()
	p.Stop()
	p.Stop()
	p.Stop()
	p.Stop()
}

func TestGetIP(t *testing.T) {
	tests := []struct {
		remoteAddr string
		xff        string
		expected   string
	}{
		{"192.168.1.1:12345", "", "192.168.1.1"},
		{"192.168.1.1:12345", "10.0.0.1", "10.0.0.1"},
		{"192.168.1.1:12345", "10.0.0.1, 10.0.0.2", "10.0.0.1"},
	}

	for _, tt := range tests {
		req := &http.Request{
			RemoteAddr: tt.remoteAddr,
			Header:     http.Header{},
		}
		if tt.xff != "" {
			req.Header.Set("X-Forwarded-For", tt.xff)
		}

		ip := getIP(req)
		if ip != tt.expected {
			t.Errorf("getIP(remoteAddr=%q, XFF=%q) = %q, expected %q",
				tt.remoteAddr, tt.xff, ip, tt.expected)
		}
	}
}

func TestRegistration_NoAuthTokenInFile(t *testing.T) {
	tmpDir := t.TempDir()

	cfg := Config{
		PortalPort:  12345,
		ClientToken: staticTokenBridge("secret-token-should-not-be-in-file"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "abc123",
	}

	p := newTestPortal(cfg)
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration: %v", err)
	}

	regFile := filepath.Join(tmpDir, p.instanceID+".json")
	// The read is checked too: an unreadable file here would leave reg nil and
	// make the absence of auth_token pass without ever having looked.
	data, err := os.ReadFile(regFile)
	if err != nil {
		t.Fatalf("read registration file: %v", err)
	}

	var reg map[string]interface{}
	json.Unmarshal(data, &reg)

	if _, exists := reg["auth_token"]; exists {
		t.Fatal("registration file should not contain auth_token")
	}
	// The value, not just the retired key: the registration file is read by
	// every Portal on this machine, so the live client token must never ride
	// into it (PLAN §2.2 第 8 条, §2.4 “Portal 不成为凭据代理”).
	if strings.Contains(string(data), "secret-token-should-not-be-in-file") {
		t.Fatal("registration file carries the fixture client token value")
	}
}

func TestCSRFState_MaxCapacity(t *testing.T) {
	state := &csrfState{
		used:       make(map[string]time.Time),
		rateLimits: make(map[string]time.Time),
	}

	for i := 0; i < 9999; i++ {
		state.rateLimits[string(rune('0'+i%10))+string(rune('0'+(i/10)%10))] = time.Now()
	}

	if !state.allowCSRFRequest("new-ip") {
		t.Fatal("should allow request when map is at capacity (10000 limit is check before update)")
	}
}

func TestPortalMuConcurrentAccess(t *testing.T) {
	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = p.isPortalHolder()
			}
		}()
	}

	wg.Wait()
}

func fakeExitError() error {
	cmd := exec.Command("false")
	return cmd.Run()
}

func TestGetTailscaleServeStatus_AlreadyConfigured(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`{"TCP":{":443":"http://127.0.0.1:12345"}}`), nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	status, err := p.getTailscaleServeStatus()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.currentPort != 12345 {
		t.Fatalf("expected currentPort 12345, got %d", status.currentPort)
	}
}

func TestGetTailscaleServeStatus_WrongPort(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`{"TCP":{":443":"http://127.0.0.1:9999"}}`), nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	status, err := p.getTailscaleServeStatus()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.currentPort != 9999 {
		t.Fatalf("expected currentPort 9999, got %d", status.currentPort)
	}
}

func TestGetTailscaleServeStatus_NotConfigured(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`{"TCP":{}}`), nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	status, err := p.getTailscaleServeStatus()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.currentPort != 0 {
		t.Fatalf("expected currentPort 0 (not configured), got %d", status.currentPort)
	}
}

func TestGetTailscaleServeStatus_NoTCPKey(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`{"Other":"value"}`), nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	status, err := p.getTailscaleServeStatus()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if status.currentPort != 0 {
		t.Fatalf("expected currentPort 0, got %d", status.currentPort)
	}
}

func TestGetTailscaleServeStatus_JSONParseFailure(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`not json`), nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	_, err := p.getTailscaleServeStatus()
	if err == nil {
		t.Fatal("expected error for unparseable JSON")
	}
	if !p.stoppedTailscaleServe {
		t.Fatal("expected stoppedTailscaleServe to be true after JSON parse failure")
	}

	_, err = p.getTailscaleServeStatus()
	if err == nil {
		t.Fatal("expected error when stoppedTailscaleServe is true")
	}
}

func TestGetTailscaleServeStatus_TailscaleNotFound(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return nil, &exec.Error{Name: "tailscale", Err: exec.ErrNotFound}
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	_, err := p.getTailscaleServeStatus()
	if err == nil {
		t.Fatal("expected error for tailscale not found")
	}
	if !p.stoppedTailscaleServe {
		t.Fatal("expected stoppedTailscaleServe to be true after tailscale not found")
	}

	_, err = p.getTailscaleServeStatus()
	if err == nil {
		t.Fatal("expected error when stoppedTailscaleServe is true")
	}
}

func TestGetTailscaleServeStatus_ExitError(t *testing.T) {
	origStatus := tsStatus
	defer func() { tsStatus = origStatus }()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return nil, fakeExitError()
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	status, err := p.getTailscaleServeStatus()
	if err != nil {
		t.Fatalf("exit error should return status with currentPort 0, got error: %v", err)
	}
	if status.currentPort != 0 {
		t.Fatalf("expected currentPort 0 for non-zero exit, got %d", status.currentPort)
	}
	if p.stoppedTailscaleServe {
		t.Fatal("stoppedTailscaleServe should NOT be set for non-zero exit code")
	}
}

func TestRepairTailscaleServe_AlreadyCorrect(t *testing.T) {
	origAction := tsServeAction
	defer func() { tsServeAction = origAction }()

	var actionCalled bool
	tsServeAction = func(ctx context.Context, args ...string) error {
		actionCalled = true
		return nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)
	p.repairTailscaleServe(12345)

	if actionCalled {
		t.Fatal("expected no action when currentPort matches portal port")
	}
}

func TestRepairTailscaleServe_PointsToWrongPort(t *testing.T) {
	origAction := tsServeAction
	defer func() { tsServeAction = origAction }()

	var actions []string
	tsServeAction = func(ctx context.Context, args ...string) error {
		actions = append(actions, strings.Join(args, " "))
		return nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)
	p.repairTailscaleServe(9999)

	if len(actions) != 2 {
		t.Fatalf("expected 2 actions (stop + start), got %d: %v", len(actions), actions)
	}
	if actions[0] != "serve stop" {
		t.Fatalf("expected first action 'serve stop', got %q", actions[0])
	}
	if actions[1] != "serve --bg 12345" {
		t.Fatalf("expected second action 'serve --bg 12345', got %q", actions[1])
	}
}

func TestRepairTailscaleServe_NotConfigured(t *testing.T) {
	origAction := tsServeAction
	defer func() { tsServeAction = origAction }()

	var actions []string
	tsServeAction = func(ctx context.Context, args ...string) error {
		actions = append(actions, strings.Join(args, " "))
		return nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)
	p.repairTailscaleServe(0)

	if len(actions) != 1 {
		t.Fatalf("expected 1 action (start only), got %d: %v", len(actions), actions)
	}
	if actions[0] != "serve --bg 12345" {
		t.Fatalf("expected 'serve --bg 12345', got %q", actions[0])
	}
}

func TestRepairTailscaleServe_StopFailsDoesNotStart(t *testing.T) {
	origAction := tsServeAction
	defer func() { tsServeAction = origAction }()

	var actions []string
	tsServeAction = func(ctx context.Context, args ...string) error {
		actions = append(actions, strings.Join(args, " "))
		if strings.Join(args, " ") == "serve stop" {
			return errors.New("stop failed")
		}
		return nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)
	p.repairTailscaleServe(9999)

	if len(actions) != 1 {
		t.Fatalf("expected only 1 action (stop, which fails), got %d: %v", len(actions), actions)
	}
	if actions[0] != "serve stop" {
		t.Fatalf("expected 'serve stop', got %q", actions[0])
	}
}

func TestEnsureTailscaleServe_AllowsRepairWhenCalled(t *testing.T) {
	origStatus := tsStatus
	origAction := tsServeAction
	defer func() {
		tsStatus = origStatus
		tsServeAction = origAction
	}()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`{"TCP":{":443":"http://127.0.0.1:9999"}}`), nil
	}

	var actions []string
	tsServeAction = func(ctx context.Context, args ...string) error {
		actions = append(actions, strings.Join(args, " "))
		return nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	p.mu.Lock()
	p.ln = &net.TCPListener{}
	p.mu.Unlock()

	p.ensureTailscaleServe()

	if len(actions) != 2 {
		t.Fatalf("expected 2 actions (stop + start), got %d", len(actions))
	}
	if actions[0] != "serve stop" {
		t.Fatalf("expected first action 'serve stop', got %q", actions[0])
	}
}

func TestCleanupStaleTailscaleServe_AlreadyCorrect(t *testing.T) {
	origStatus := tsStatus
	origAction := tsServeAction
	defer func() {
		tsStatus = origStatus
		tsServeAction = origAction
	}()

	tsStatus = func(ctx context.Context) ([]byte, error) {
		return []byte(`{"TCP":{":443":"http://127.0.0.1:12345"}}`), nil
	}

	var actionCalled bool
	tsServeAction = func(ctx context.Context, args ...string) error {
		actionCalled = true
		return nil
	}

	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)
	p.cleanupStaleTailscaleServe()

	if actionCalled {
		t.Fatal("expected no action when already correctly configured")
	}
}

func TestTailscaleServeLoop_IgnoresNonHolder(t *testing.T) {
	cfg := Config{PortalPort: 12345}
	p := newTestPortal(cfg)

	p.wg.Add(1)
	go func() {
		p.tailscaleServeLoop()
	}()
	time.Sleep(10 * time.Millisecond)
	close(p.done)
	p.wg.Wait()
}

func TestCSPHashes_MatchesDashboardHTML(t *testing.T) {
	content := string(DashboardHTML)

	scriptRe := regexp.MustCompile(`(?s)<script>(.+?)</script>`)
	styleRe := regexp.MustCompile(`(?s)<style>(.+?)</style>`)

	scriptMatches := scriptRe.FindAllStringSubmatch(content, -1)
	styleMatches := styleRe.FindAllStringSubmatch(content, -1)

	if len(scriptMatches)+len(styleMatches) == 0 {
		t.Fatal("no <script> or <style> blocks found in dashboard.html")
	}

	if len(CSPHashes) == 0 {
		t.Fatal("CSPHashes is empty, run go generate")
	}

	if len(CSPHashes) != len(scriptMatches)+len(styleMatches) {
		t.Fatalf("CSPHashes has %d entries, but dashboard.html has %d script/style blocks — run go generate",
			len(CSPHashes), len(scriptMatches)+len(styleMatches))
	}

	seen := make(map[string]int)
	for i, entry := range CSPHashes {
		seen[entry[1]]++
		if seen[entry[1]] > 1 {
			t.Errorf("duplicate hash value %q in CSPHashes (index %d)", entry[1], i)
		}
	}

	scriptCount, styleCount := 0, 0
	for _, entry := range CSPHashes {
		switch entry[0] {
		case "script":
			scriptCount++
		case "style":
			styleCount++
		default:
			t.Errorf("unknown CSPHashes type %q", entry[0])
		}
	}
	if scriptCount != len(scriptMatches) {
		t.Errorf("CSPHashes has %d script entries, expected %d", scriptCount, len(scriptMatches))
	}
	if styleCount != len(styleMatches) {
		t.Errorf("CSPHashes has %d style entries, expected %d", styleCount, len(styleMatches))
	}

	var cspScripts, cspStyles []string
	for _, entry := range CSPHashes {
		switch entry[0] {
		case "script":
			cspScripts = append(cspScripts, entry[1])
		case "style":
			cspStyles = append(cspStyles, entry[1])
		}
	}

	for i, m := range scriptMatches {
		h := sha256.Sum256([]byte(m[1]))
		exp := "sha256-" + base64.StdEncoding.EncodeToString(h[:])
		found := false
		for _, csp := range cspScripts {
			if strings.Trim(csp, "'") == exp {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("script block #%d hash %q not found in CSPHashes scripts", i+1, exp)
		}
	}

	for i, m := range styleMatches {
		h := sha256.Sum256([]byte(m[1]))
		exp := "sha256-" + base64.StdEncoding.EncodeToString(h[:])
		found := false
		for _, csp := range cspStyles {
			if strings.Trim(csp, "'") == exp {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("style block #%d hash %q not found in CSPHashes styles", i+1, exp)
		}
	}
}

func TestCSPHashes_NotEmpty(t *testing.T) {
	if len(CSPHashes) == 0 {
		t.Fatal("CSPHashes is empty — run go generate ./internal/portal/")
	}
}

func TestCSPHashes_NoDuplicateTypes(t *testing.T) {
	seen := make(map[string]string)
	for _, entry := range CSPHashes {
		tag := entry[0]
		hashVal := entry[1]
		if prev, ok := seen[tag]; ok && prev == hashVal {
			t.Errorf("duplicate CSP hash entry: %s %s", tag, hashVal)
		}
		seen[tag] = hashVal
	}
}

// stripCSSComments removes /* */ blocks so an anchor never passes because a
// comment merely mentions the declaration it is supposed to police.
func stripCSSComments(css string) string {
	var b strings.Builder
	for {
		i := strings.Index(css, "/*")
		if i < 0 {
			b.WriteString(css)
			return b.String()
		}
		j := strings.Index(css[i:], "*/")
		if j < 0 {
			b.WriteString(css[:i])
			return b.String()
		}
		b.WriteString(css[:i])
		css = css[i+j+2:]
	}
}

// cssRuleBody returns the declarations of the first rule with exactly this
// selector. Anchoring inside a rule is the point: a bare whole-file Contains
// would pass while the declaration sat somewhere irrelevant and the real rule
// stayed broken.
func cssRuleBody(t *testing.T, css, selector string) string {
	t.Helper()
	i := -1
	for off := 0; ; {
		j := strings.Index(css[off:], selector+" {")
		if j < 0 {
			t.Fatalf("CSS rule %q not found", selector)
		}
		j += off
		// Boundary check: "th" must not match inside ".col-path".
		prev := byte('\n')
		if j > 0 {
			prev = css[j-1]
		}
		switch prev {
		case 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm',
			'n', 'o', 'p', 'q', 'r', 's', 't', 'u', 'v', 'w', 'x', 'y', 'z',
			'A', 'B', 'C', 'D', 'E', 'F', 'G', 'H', 'I', 'J', 'K', 'L', 'M',
			'N', 'O', 'P', 'Q', 'R', 'S', 'T', 'U', 'V', 'W', 'X', 'Y', 'Z',
			'0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '-', '.', ':', '>', '~', '+', '*':
			off = j + 1
			continue
		}
		i = j
		break
	}
	open := i + len(selector)
	depth, end := 0, -1
	for j := open; j < len(css); j++ {
		switch css[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = j
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		t.Fatalf("CSS rule %q is not closed", selector)
	}
	return strings.TrimSpace(css[open+1 : end])
}

// tokenPx reads a px value out of the :root text of the type scale. It is how
// the ordinal rules (path below its label, path below body) stay checkable
// without a browser: the tokens ARE the computed sizes.
func tokenPx(t *testing.T, root, token string) float64 {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(token) + `:\s*([0-9.]+)px;`).FindStringSubmatch(root)
	if m == nil {
		t.Fatalf("%s is not declared as px in :root, got %q", token, root)
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Fatalf("%s: cannot parse %q: %v", token, m[1], err)
	}
	return v
}

// mediaBlockRanges returns [start,end) byte ranges of every @media block whose
// prelude is exactly cond.
func mediaBlockRanges(css, cond string) [][2]int {
	var out [][2]int
	needle := "@media " + cond + " {"
	off := 0
	for {
		i := strings.Index(css[off:], needle)
		if i < 0 {
			return out
		}
		start := off + i
		depth, end := 0, -1
		for j := start + len(needle) - 1; j < len(css); j++ {
			switch css[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = j + 1
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return out
		}
		out = append(out, [2]int{start, end})
		off = end
	}
}

// TestDashboardResponsiveAnchors anchors the issue #118 fix on the shipped
// dashboard: the path column must be able to wrap (never elide), the table's
// width must come from the container rather than its content, the narrow tier
// must stack rows into cards, and one text role must not carry two font sizes.
// The overflow arithmetic that motivated it is measured in
// docs/plans/fix-issue118-portal-narrow-path/ (plan.md and the probes).
func TestDashboardResponsiveAnchors(t *testing.T) {
	content := string(DashboardHTML)

	styleStart := strings.Index(content, "<style>")
	styleEnd := strings.Index(content, "</style>")
	if styleStart < 0 || styleEnd < 0 {
		t.Fatal("dashboard.html lost its single inline <style> block")
	}
	css := stripCSSComments(content[styleStart+len("<style>") : styleEnd])
	markup := content[styleEnd+len("</style>"):]
	markup = stripHTMLComments(markup)

	t.Run("viewport meta opts into cover", func(t *testing.T) {
		i := strings.Index(content, `<meta name="viewport" content="`)
		if i < 0 {
			t.Fatal("dashboard.html lost the viewport meta tag")
		}
		meta := content[i : i+strings.IndexByte(content[i:], '>')]
		for _, want := range []string{"width=device-width", "initial-scale=1", "viewport-fit=cover"} {
			if !strings.Contains(meta, want) {
				t.Fatalf("viewport meta should carry %q (without cover, env(safe-area-inset-*) is always 0)", want)
			}
		}
	})

	t.Run("table width comes from the container", func(t *testing.T) {
		if got := cssRuleBody(t, css, "table"); !strings.Contains(got, "table-layout: fixed;") {
			t.Fatalf("table rule should declare table-layout: fixed, got %q", got)
		}
		var sum float64
		for _, pair := range [][2]string{{".instances-table col.c-repo", "20%"}, {".instances-table col.c-port", "10%"}, {".instances-table col.c-path", "42%"}, {".instances-table col.c-status", "14%"}, {".instances-table col.c-link", "14%"}} {
			body := cssRuleBody(t, css, pair[0])
			if !strings.Contains(body, "width: "+pair[1]+";") {
				t.Errorf("%s should be width: %s, got %q", pair[0], pair[1], body)
			}
			var w float64
			if _, err := fmt.Sscanf(pair[1], "%g%%", &w); err != nil {
				t.Fatalf("bad anchor %q: %v", pair[1], err)
			}
			sum += w
		}
		if sum != 100 {
			t.Errorf("column widths sum to %v, want 100", sum)
		}
		// The widths live in CSS, not in <col style="">: the CSP is
		// `style-src 'self' <hash>` and hashes do not cover style ATTRIBUTES.
		if strings.Contains(markup, "<col style=") {
			t.Error("colgroup widths must not be inline style attributes (blocked by the page's own CSP)")
		}
	})

	t.Run("path wraps and is never elided", func(t *testing.T) {
		body := cssRuleBody(t, css, ".col-path")
		for _, want := range []string{"overflow-wrap: anywhere", "word-break: break-all"} {
			if !strings.Contains(body, want+";") {
				t.Errorf(".col-path should declare %q (overflow-wrap: break-word does NOT shrink min-content — measured, plan.md)", want)
			}
		}
		for _, banned := range []string{"text-overflow", "line-clamp", "white-space: nowrap"} {
			if strings.Contains(body, banned) {
				t.Errorf(".col-path must not contain %q — the full path has to stay readable (issue #118 requirement)", banned)
			}
		}
		for _, banned := range []string{"text-overflow", "line-clamp"} {
			if strings.Contains(css, banned) {
				t.Errorf("%q appears in the stylesheet at all — nothing on this page may elide text", banned)
			}
		}
		if got := cssRuleBody(t, css, ".col-repo"); !strings.Contains(got, "overflow-wrap: anywhere;") {
			t.Errorf(".col-repo should wrap too (a long repository name lifts the same floor), got %q", got)
		}
	})

	t.Run("type scale is a single source", func(t *testing.T) {
		root := cssRuleBody(t, css, ":root")
		// One declaration per role, and every role present: the ramp is the
		// contract, so a missing token cannot silently fall back to a UA default.
		tokens := []string{
			"--fs-h1", "--fs-h2", "--fs-body", "--fs-meta", "--fs-label",
			"--fs-path", "--fs-badge", "--fs-action", "--fs-input-coarse",
		}
		for _, tok := range tokens {
			if n := strings.Count(root, tok+":"); n != 1 {
				t.Errorf("%s declared %d times in :root, want exactly 1", tok, n)
			}
		}
		// Every font-size in the stylesheet resolves to a token — no literal px, no
		// em, anywhere (the title brand used to be the one em exception; the title
		// is now one uniform run of text).
		for i := 0; ; {
			j := strings.Index(css[i:], "font-size:")
			if j < 0 {
				break
			}
			j += i
			value := css[j+len("font-size:"):]
			if k := strings.IndexByte(value, ';'); k >= 0 {
				value = value[:k]
			}
			value = strings.TrimSpace(strings.ReplaceAll(value, "\n", " "))
			if !strings.HasPrefix(value, "var(--fs-") {
				t.Errorf("font-size: %s is outside the type scale — every size must be a var(--fs-*) token", value)
			}
			i = j + len("font-size:")
		}
		// The path value sits one step BELOW its own label (11 vs 12): at equal
		// px the monospaced value read larger than the uppercase label, which is
		// the inverted hierarchy the user reported.
		labelPx := tokenPx(t, root, "--fs-label")
		pathPx := tokenPx(t, root, "--fs-path")
		if pathPx > labelPx {
			t.Errorf("path (%gpx) must not exceed its label (%gpx) — the value would out-shout its own field name", pathPx, labelPx)
		}
		if pathPx > tokenPx(t, root, "--fs-body") {
			t.Errorf("path (%gpx) must stay below body text (%gpx) — it is secondary data", pathPx, tokenPx(t, root, "--fs-body"))
		}
		// Each rule resolves through its role token, never a literal px.
		if got := cssRuleBody(t, css, ".col-path"); !strings.Contains(got, "font-size: var(--fs-path);") {
			t.Errorf(".col-path font-size should resolve through var(--fs-path), got %q", got)
		}
		if got := cssRuleBody(t, css, "th"); !strings.Contains(got, "font-size: var(--fs-label);") {
			t.Errorf("th font-size should be var(--fs-label), got %q", got)
		}
		if got := cssRuleBody(t, css, ".instances-table td::before"); !strings.Contains(got, "font-size: var(--fs-label);") {
			t.Errorf("card label should reuse var(--fs-label), got %q", got)
		}
		// Port keeps the plain td size; a bespoke per-column size is exactly what
		// made one row render at three sizes.
		if got := cssRuleBody(t, css, ".col-port"); strings.Contains(got, "font-size") {
			t.Errorf(".col-port must not declare font-size (inherits --fs-body), got %q", got)
		}
		// The card tier changes a size by overriding the token, never by adding a
		// second font-size to the same selector.
		blocks := mediaBlockRanges(css, "(max-width: 768px)")
		if len(blocks) == 0 {
			t.Fatal("no @media (max-width: 768px) block")
		}
		tier := css[blocks[0][0]:blocks[0][1]]
		if strings.Contains(tier, "--fs-path") {
			t.Error("narrow tier re-picks the path size — the path would carry two sizes; override --fs-path in :root instead")
		}
		if !strings.Contains(tier, "--fs-h1: 22px;") {
			t.Error("narrow tier should raise the title to 22px via --fs-h1 (it read too small in portrait)")
		}
	})

	t.Run("title reads myworktree Portal Dashboard, one uniform style", func(t *testing.T) {
		// One heading, one run of text, one style: no span-based branding.
		for _, want := range []string{
			"<h1>myworktree Portal Dashboard</h1>",
			"<h2>myworktree Portal Dashboard</h2>",
		} {
			if !strings.Contains(markup, want) {
				t.Errorf("markup should carry %s", want)
			}
		}
		if strings.Contains(markup, "class=\"brand\"") || strings.Contains(css, ".brand {") {
			t.Error("the title must not special-case \"myworktree\" — same font, size and colour as the rest")
		}
	})

	t.Run("orientation differences cannot resize text", func(t *testing.T) {
		// Measured: --fs-path computes to 11px in EVERY tier (320/390/430 card,
		// 810/1440 table). iOS Safari's text autosizing was the remaining way the
		// same 11px could render larger in portrait than in landscape, so the page
		// opts out of it explicitly.
		body := cssRuleBody(t, css, "html")
		if !strings.Contains(body, "-webkit-text-size-adjust: 100%;") || !strings.Contains(body, "text-size-adjust: 100%;") {
			t.Errorf("html should pin text-size-adjust to 100%% (iOS auto-inflation is orientation-dependent), got %q", body)
		}
	})

	t.Run("dvh fallback pair keeps its order", func(t *testing.T) {
		body := cssRuleBody(t, css, "body")
		if !strings.Contains(body, "min-height: 100vh;") {
			t.Errorf("body should keep the 100vh baseline, got %q", body)
		}
		if !strings.Contains(body, "overscroll-behavior: none;") {
			t.Errorf("body should lock rubber-band overscroll, got %q", body)
		}
		for _, inset := range []string{"safe-area-inset-top", "safe-area-inset-right", "safe-area-inset-bottom", "safe-area-inset-left"} {
			if !strings.Contains(body, inset) {
				t.Errorf("body should consume %s, got %q", inset, body)
			}
		}
		base := strings.Index(css, "min-height: 100vh;")
		rise := strings.Index(css, "@supports (height: 100dvh)")
		if rise < 0 {
			t.Fatal("no @supports (height: 100dvh) block — the vh/dvh fallback pair is half a fix")
		}
		if rise < base {
			t.Error("the @supports dvh block must come AFTER the 100vh baseline or the upgrade never applies")
		}
		if !strings.Contains(css[rise:], "min-height: 100dvh;") {
			t.Error("@supports block should raise min-height to 100dvh")
		}
	})

	t.Run("narrow tier stacks rows into cards", func(t *testing.T) {
		blocks := mediaBlockRanges(css, "(max-width: 768px)")
		if len(blocks) != 1 {
			t.Fatalf("found %d @media (max-width: 768px) blocks, want exactly 1", len(blocks))
		}
		block := css[blocks[0][0]:blocks[0][1]]
		for _, want := range []string{"display: grid", "attr(data-label)", "minmax(0, 1fr) auto", "grid-column: 1 / -1"} {
			if !strings.Contains(block, want) {
				t.Errorf("narrow tier should contain %q", want)
			}
		}
		// Cascade: the tier has to come after the desktop table rules.
		if strings.Index(css, "@media (max-width: 768px)") < strings.Index(css, ".col-path {") {
			t.Error("narrow tier appears before the desktop rules")
		}
	})

	t.Run("hover is desktop-only and touch targets are 44pt", func(t *testing.T) {
		gated := mediaBlockRanges(css, "(hover: hover)")
		if len(gated) == 0 {
			t.Fatal("no @media (hover: hover) block")
		}
		for _, m := range regexp.MustCompile(":hover").FindAllStringIndex(css, -1) {
			inside := false
			for _, b := range gated {
				if m[0] >= b[0] && m[0] < b[1] {
					inside = true
				}
			}
			if !inside {
				t.Errorf(":hover at offset %d sits outside any @media (hover: hover) block — on iOS a tap would leave the highlight stuck", m[0])
			}
		}
		coarse := mediaBlockRanges(css, "(pointer: coarse)")
		if len(coarse) == 0 {
			t.Fatal("no @media (pointer: coarse) block")
		}
		block := css[coarse[0][0]:coarse[0][1]]
		for _, want := range []string{"min-width: 44px", "min-height: 44px", "font-size: var(--fs-input-coarse)"} {
			if !strings.Contains(block, want+";") {
				t.Errorf("coarse pointer tier should declare %q (44pt hit target / no iOS focus zoom), got %q", want, block)
			}
		}
		// The 16px that prevents iOS focus zoom still has to be 16px.
		if got := tokenPx(t, cssRuleBody(t, css, ":root"), "--fs-input-coarse"); got != 16 {
			t.Errorf("--fs-input-coarse = %gpx, want 16px (the only value that stops iOS auto-zoom)", got)
		}
	})

	t.Run("visibility toggles are classes, not style attributes", func(t *testing.T) {
		if strings.Contains(markup, `style="`) {
			t.Error("markup carries inline style attributes; the page CSP (style-src without unsafe-inline) can drop them")
		}
		if strings.Contains(markup, ".style.") {
			t.Error("script should toggle classes instead of element.style")
		}
		if !strings.Contains(markup, `class="instances-table hidden"`) {
			t.Error("the table should start hidden through the .hidden class")
		}
		// The narrow tier turns the table itself into `display: block`
		// (.instances-table) — same specificity as `.hidden` and later in the
		// file, so `.hidden` alone loses the cascade at <=768px and the table
		// stays visible while "hidden" (e.g. stale rows behind the login
		// overlay after a 401). The hide rule needs the extra class.
		if got := cssRuleBody(t, css, ".instances-table.hidden"); !strings.Contains(got, "display: none;") {
			t.Errorf(".instances-table.hidden must declare display: none (it has to outrank the card tier's display: block), got %q", got)
		}
		if !strings.Contains(markup, `id="empty-hint"`) {
			t.Error("missing empty state element")
		}
		for _, label := range []string{"'Repository'", "'Port'", "'Path'", "'Status'", "'Link'"} {
			if !strings.Contains(markup, label) {
				t.Errorf("cell %s has no data-label for the card tier", label)
			}
		}
		// Nothing here may reach outside this page: the polling and auth flow are
		// unchanged, and the main UI's frozen shell must not leak in.
		if strings.Contains(css, "overflow: clip") || strings.Contains(markup, `id="app"`) {
			t.Error("the portal page must stay a scrollable document — main UI's clip/fixed shell is out of scope (issue #116 contract)")
		}
	})
}

func stripHTMLComments(s string) string {
	for {
		i := strings.Index(s, "<!--")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "-->")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+3:]
	}
}

func TestPortalPortContention(t *testing.T) {
	tmpDir := t.TempDir()
	portalPort := 0
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no available port for contention test")
	}
	portalPort = ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	const goroutines = 5
	var holders int32
	var wg sync.WaitGroup
	ready := make(chan struct{}, goroutines)

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cfg := Config{
				PortalPort:  portalPort,
				Host:        "127.0.0.1",
				ClientToken: staticTokenBridge("test-token"),
				RegistryDir: filepath.Join(tmpDir, fmt.Sprintf("client%d", idx)),
				RepoName:    "test-repo",
				RepoHash:    fmt.Sprintf("hash%d", idx),
			}
			p := newTestPortal(cfg)
			p.Start()
			ready <- struct{}{}

			deadline := time.Now().Add(8 * time.Second)
			for time.Now().Before(deadline) {
				if p.isPortalHolder() {
					atomic.AddInt32(&holders, 1)
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			p.Stop()
		}(i)
	}

	for i := 0; i < goroutines; i++ {
		<-ready
	}
	wg.Wait()

	if holders == 0 {
		t.Errorf("expected at least 1 holder, got %d", holders)
	}
}

func TestConcurrentRegistryReadWrite(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := Config{
		PortalPort:  12345,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "abc123",
	}
	p := newTestPortal(cfg)
	p.writeRegistration()

	var wg sync.WaitGroup
	const readers = 10
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				os.ReadDir(tmpDir)
			}
		}()
	}

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			cfg := Config{
				PortalPort:  12345,
				Host:        "localhost",
				ClientToken: staticTokenBridge("test-token"),
				RegistryDir: tmpDir,
				RepoName:    "test-repo",
				RepoHash:    fmt.Sprintf("concurrent%d", id),
			}
			p := newTestPortal(cfg)
			p.writeRegistration()
		}(i)
	}

	wg.Wait()
}

func TestCleanupDuringGoroutines(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := Config{
		PortalPort:  12345,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "xyz789",
	}
	p := newTestPortal(cfg)
	p.writeRegistration()

	deadInstanceIDs := make([]string, 10)
	for i := 0; i < 10; i++ {
		cfg := Config{
			PortalPort:  12345,
			Host:        "localhost",
			ClientToken: staticTokenBridge("test-token"),
			RegistryDir: tmpDir,
			RepoName:    "test-repo",
			RepoHash:    fmt.Sprintf("dead%d", i),
		}
		pp := newTestPortal(cfg)
		deadInstanceIDs[i] = pp.instanceID
		reg := registration{
			InstanceID: pp.instanceID,
			PID:        999999,
			Port:       54321,
			RepoHash:   fmt.Sprintf("dead%d", i),
			Path:       fmt.Sprintf("/path/to/dead%d", i),
		}
		data, _ := json.Marshal(reg)
		os.WriteFile(filepath.Join(tmpDir, pp.instanceID+".json"), data, 0o600)
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				os.ReadDir(tmpDir)
			}
		}()
	}

	p.cleanupStaleRegistrations()
	wg.Wait()

	for _, instanceID := range deadInstanceIDs {
		if _, err := os.Stat(filepath.Join(tmpDir, instanceID+".json")); !os.IsNotExist(err) {
			t.Errorf("stale registration file %s.json should have been cleaned up", instanceID)
		}
	}
}

func TestStopAndClaimerLoopConcurrent(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := Config{
		PortalPort:  12346,
		Host:        "127.0.0.1",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "stop123",
	}
	p := newTestPortal(cfg)
	p.Start()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p.Stop()
	}()

	time.Sleep(100 * time.Millisecond)
	wg.Wait()
}

func TestRegistryDirDeletionRecovery(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := Config{
		PortalPort:  12347,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "recovery123",
	}
	p := newTestPortal(cfg)
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration: %v", err)
	}

	os.RemoveAll(tmpDir)
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatal("expected registry dir to be removed before test")
	}

	p.cleanupStaleRegistrations()

	// Recreating a deleted registry directory is part of what writeRegistration
	// owes the self-heal, so its error is the assertion here.
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration after the registry dir was removed: %v", err)
	}
	if _, err := os.Stat(tmpDir); os.IsNotExist(err) {
		t.Fatal("registry dir was not recreated by writeRegistration()")
	}

	regFile := filepath.Join(tmpDir, p.instanceID+".json")
	if _, err := os.Stat(regFile); os.IsNotExist(err) {
		t.Fatal("registration file was not recreated after writeRegistration()")
	}
}

func TestHandleAuth_EmptyTokenReturns400(t *testing.T) {
	cfg := Config{
		PortalPort:  12348,
		ClientToken: staticTokenBridge(""),
		RegistryDir: t.TempDir(),
	}
	p := newTestPortal(cfg)

	req := httptest.NewRequest("POST", "/api/auth", strings.NewReader(`{"token":"","csrf_token":"test"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	p.handleAuth(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}

	var resp map[string]string
	json.NewDecoder(w.Body).Decode(&resp)
	if resp["error"] != "auth token not configured on server" {
		t.Fatalf("unexpected error message: %q", resp["error"])
	}
}

func TestHandleLogout_CSRFValidation(t *testing.T) {
	cfg := Config{
		PortalPort:  12349,
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: t.TempDir(),
	}
	p := newTestPortal(cfg)

	csrfRec := httptest.NewRecorder()
	p.handleCSRFToken(csrfRec, httptest.NewRequest("GET", "/api/csrf-token", nil))
	if csrfRec.Code != http.StatusOK {
		t.Fatalf("CSRF token request failed: %d", csrfRec.Code)
	}
	csrfCookies := csrfRec.Result().Cookies()
	var csrfCookie *http.Cookie
	for _, c := range csrfCookies {
		if c.Name == "mw_csrf" {
			csrfCookie = c
			break
		}
	}
	if csrfCookie == nil {
		t.Fatal("no mw_csrf cookie")
	}
	validToken := csrfCookie.Value

	tests := []struct {
		name       string
		csrfCookie *http.Cookie
		csrfBody   string
		wantStatus int
	}{
		{
			name:       "valid CSRF token",
			csrfCookie: csrfCookie,
			csrfBody:   validToken,
			wantStatus: http.StatusOK,
		},
		{
			name:       "missing CSRF token",
			csrfCookie: nil,
			csrfBody:   "",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "CSRF token mismatch",
			csrfCookie: &http.Cookie{Name: "mw_csrf", Value: "cookie-token"},
			csrfBody:   "body-token",
			wantStatus: http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"csrf_token":"` + tt.csrfBody + `"}`
			if tt.csrfBody == "" {
				body = `{}`
			}
			req := httptest.NewRequest("POST", "/api/logout", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if tt.csrfCookie != nil {
				req.AddCookie(tt.csrfCookie)
			}
			w := httptest.NewRecorder()
			p.handleLogout(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("expected %d, got %d", tt.wantStatus, w.Code)
			}
		})
	}
}

func TestEndToEndAuthFlow(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := Config{
		PortalPort:  12350,
		Host:        "localhost",
		ClientToken: staticTokenBridge("e2e-test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "e2e123",
	}
	p := newTestPortal(cfg)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("port not available")
	}
	defer ln.Close()
	instancePort := ln.Addr().(*net.TCPAddr).Port

	reg := registration{
		InstanceID: p.instanceID,
		PID:        os.Getpid(),
		Port:       instancePort,
		RepoHash:   "e2e123",
		Path:       "/path/to/e2e123",
	}
	data, _ := json.Marshal(reg)
	os.WriteFile(filepath.Join(tmpDir, p.instanceID+".json"), data, 0o600)

	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	csrfReq := httptest.NewRequest("GET", "/api/csrf-token", nil)
	csrfRec := httptest.NewRecorder()
	p.handleCSRFToken(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusOK {
		t.Fatalf("CSRF token request failed: %d", csrfRec.Code)
	}

	var csrfResp map[string]string
	json.NewDecoder(csrfRec.Body).Decode(&csrfResp)
	authCSRFToken := csrfResp["csrf_token"]
	if authCSRFToken == "" {
		t.Fatal("no CSRF token in response")
	}

	cookies := csrfRec.Result().Cookies()
	var csrfCookieValue string
	for _, c := range cookies {
		if c.Name == "mw_csrf" {
			csrfCookieValue = c.Value
			break
		}
	}
	if csrfCookieValue == "" {
		t.Fatal("no mw_csrf cookie set")
	}

	authReq := httptest.NewRequest("POST", "/api/auth", strings.NewReader(
		`{"token":"e2e-test-token","csrf_token":"`+authCSRFToken+`"}`))
	authReq.Header.Set("Content-Type", "application/json")
	authReq.AddCookie(&http.Cookie{Name: "mw_csrf", Value: csrfCookieValue})
	authRec := httptest.NewRecorder()
	p.handleAuth(authRec, authReq)
	if authRec.Code != http.StatusOK {
		t.Fatalf("auth request failed: %d - %s", authRec.Code, authRec.Body.String())
	}

	// T51 §5.F 第 6 条: login plants ONLY the sliding portal lease and the
	// Max-Age=0 legacy clear — never the master token in a cookie.
	authCookies := authRec.Result().Cookies()
	var tokenCookieValue string
	var legacyCleared bool
	for _, c := range authCookies {
		if c.Name == "mw_token" {
			if c.Value == "" && c.MaxAge <= 0 {
				legacyCleared = true
			}
			continue
		}
		if strings.HasPrefix(c.Name, "mw_portal_") && strings.HasSuffix(c.Name, "_lease") {
			tokenCookieValue = c.Value
		}
	}
	if tokenCookieValue == "" {
		t.Fatalf("no mw_portal_<instance_id>_lease cookie set after auth: %v", cookieDigest(authRec))
	}
	if !legacyCleared {
		t.Fatalf("auth must clear the legacy mw_token cookie: %v", cookieDigest(authRec))
	}

	listReq := httptest.NewRequest("GET", "/api/list", nil)
	listReq.AddCookie(&http.Cookie{Name: "mw_portal_" + p.instanceID + "_lease", Value: tokenCookieValue})
	listRec := httptest.NewRecorder()
	p.listHandler()(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list request failed: %d", listRec.Code)
	}

	listCookies := listRec.Result().Cookies()
	var slidingCookieFound bool
	for _, c := range listCookies {
		if c.Name == "mw_portal_"+p.instanceID+"_lease" && c.MaxAge == 86400 {
			slidingCookieFound = true
			tokenCookieValue = c.Value
			break
		}
	}
	if !slidingCookieFound {
		t.Fatal("sliding portal lease cookie not refreshed on /api/list response")
	}
	for _, c := range listCookies {
		if c.Name == "mw_token" && c.Value != "" {
			t.Fatalf("the master token must never re-enter a cookie: %v", cookieDigest(listRec))
		}
	}

	var listResp map[string]interface{}
	json.NewDecoder(listRec.Body).Decode(&listResp)
	if listResp["is_portal"] == nil {
		t.Fatal("is_portal missing from list response")
	}

	time.Sleep(time.Second)
	logoutCSRFReq := httptest.NewRequest("GET", "/api/csrf-token", nil)
	logoutCSRFRec := httptest.NewRecorder()
	p.handleCSRFToken(logoutCSRFRec, logoutCSRFReq)
	if logoutCSRFRec.Code != http.StatusOK {
		t.Fatalf("logout CSRF token request failed: %d", logoutCSRFRec.Code)
	}
	var logoutCSRFCookie *http.Cookie
	for _, c := range logoutCSRFRec.Result().Cookies() {
		if c.Name == "mw_csrf" {
			logoutCSRFCookie = c
			break
		}
	}
	if logoutCSRFCookie == nil {
		t.Fatal("no mw_csrf cookie for logout")
	}

	logoutReq := httptest.NewRequest("POST", "/api/logout", strings.NewReader(
		`{"csrf_token":"`+logoutCSRFCookie.Value+`"}`))
	logoutReq.Header.Set("Content-Type", "application/json")
	logoutReq.AddCookie(logoutCSRFCookie)
	logoutReq.AddCookie(&http.Cookie{Name: "mw_portal_" + p.instanceID + "_lease", Value: tokenCookieValue})
	logoutRec := httptest.NewRecorder()
	p.handleLogout(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", logoutRec.Code)
	}

	// T51 §5.F 第 6 条 / §2.5 第 9 条: logout clears the legacy mw_token AND
	// this holder's portal lease, and nothing belonging to main/dsh.
	logoutClearedLegacy, logoutClearedLease := false, false
	for _, c := range logoutRec.Result().Cookies() {
		switch {
		case c.Name == "mw_token" && c.Value == "" && c.MaxAge <= 0:
			logoutClearedLegacy = true
		case c.Name == "mw_portal_"+p.instanceID+"_lease" && c.Value == "" && c.MaxAge <= 0:
			logoutClearedLease = true
		case strings.HasPrefix(c.Name, "mw_main_"), strings.HasPrefix(c.Name, "mw_dsh_"):
			t.Fatalf("logout must never clear another subsystem's cookie: %s", c.Name)
		}
	}
	if !logoutClearedLegacy || !logoutClearedLease {
		t.Fatalf("logout must clear mw_token and the portal lease with MaxAge<=0: %v", cookieDigest(logoutRec))
	}

	afterLogoutReq := httptest.NewRequest("GET", "/api/list", nil)
	afterLogoutRec := httptest.NewRecorder()
	p.listHandler()(afterLogoutRec, afterLogoutReq)
	if afterLogoutRec.Code != http.StatusUnauthorized {
		t.Fatalf("after logout without cookie: expected 401, got %d", afterLogoutRec.Code)
	}
}

func TestLogPrefixVerification(t *testing.T) {
	var logBuf bytes.Buffer
	origOutput := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOutput)

	tmpDir := t.TempDir()
	cfg := Config{
		PortalPort:  12351,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "log123",
	}
	p := newTestPortal(cfg)
	p.writeRegistration()
	p.writePortalStatus()
	p.cleanupStaleTailscaleServe()
	p.cleanupStaleRegistrations()

	output := logBuf.String()
	if !strings.Contains(output, "[portal]") {
		t.Errorf("expected log output to contain [portal] prefix, got: %s", output)
	}
}

// TestPortalWithAuthQueryTokenStaysStateless pins T51 §5.F 第 6 条 on the
// portal route: an address-bar/query master token still authenticates a
// master-token API call until revoked, but it NO LONGER establishes a
// browser session — the response plants neither mw_token nor a portal lease.
// The dashboard session comes from an explicit login, which plants the
// sliding mw_portal_<instance_id>_lease and nothing else.
func TestPortalWithAuthQueryTokenStaysStateless(t *testing.T) {
	p := newTestPortal(Config{
		PortalPort:  12345,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
	})

	// Unauthenticated → 401.
	req := httptest.NewRequest(http.MethodGet, "/api/list", nil)
	rec := httptest.NewRecorder()
	p.listHandler()(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/list: status=%d, want 401", rec.Code)
	}

	// Address-bar token authenticates, plants NO cookie of any kind.
	req2 := httptest.NewRequest(http.MethodGet, "/api/list?token=test-token", nil)
	rec2 := httptest.NewRecorder()
	p.listHandler()(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("authed /api/list: status=%d, want 200", rec2.Code)
	}
	if cookies := rec2.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("a master-token API call must plant no cookie (no /api/*?token= session): %v", cookieDigest(rec2))
	}
	// Bearer is the same stateless surface.
	req3 := httptest.NewRequest(http.MethodGet, "/api/list", nil)
	req3.Header.Set("Authorization", "Bearer test-token")
	rec3 := httptest.NewRecorder()
	p.listHandler()(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("bearer /api/list: status=%d, want 200", rec3.Code)
	}
	if cookies := rec3.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("bearer API call must plant no cookie: %v", cookieDigest(rec3))
	}

	// The legacy mw_token cookie authenticates nothing any more.
	req4 := httptest.NewRequest(http.MethodGet, "/api/list", nil)
	req4.AddCookie(&http.Cookie{Name: "mw_token", Value: "test-token"})
	rec4 := httptest.NewRecorder()
	p.listHandler()(rec4, req4)
	if rec4.Code != http.StatusUnauthorized {
		t.Fatalf("legacy mw_token cookie: status=%d, want 401 (cookie auth is lease-only)", rec4.Code)
	}

	// Explicit login is the only browser session: it lands the portal lease,
	// and the cookie it plants authenticates the next request (and slides).
	loginRec := portalLogin(t, p, "test-token")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login: status=%d want 200 (%s)", loginRec.Code, loginRec.Body.String())
	}
	lc := leaseFromRec(t, p, loginRec)
	if lc == nil || !lc.HttpOnly || lc.SameSite != http.SameSiteLaxMode || lc.Path != "/" {
		t.Fatalf("login lease cookie (digest, no values) must be HttpOnly, SameSite=Lax, Path=/, MaxAge>0: %v", cookieDigest(loginRec))
	}
	req5 := httptest.NewRequest(http.MethodGet, "/api/list", nil)
	req5.AddCookie(lc)
	rec5 := httptest.NewRecorder()
	p.listHandler()(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("lease cookie: status=%d, want 200", rec5.Code)
	}
	if slid := leaseFromRec(t, p, rec5); slid == nil || slid.MaxAge <= 0 {
		t.Fatalf("cookie-session request must replant the sliding lease: %v", cookieDigest(rec5))
	}
}

// === issue #131: registration cleanup matrix, heartbeat self-heal ===

// openPort returns a live TCP listener port; the listener stays open until
// the test ends (dial succeeds without accept — the kernel answers SYN from
// the listen backlog).
func openPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no available port: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().(*net.TCPAddr).Port
}

// closedPort returns a port with no listener: dialing it fails fast with
// connection refused.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("no available port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// syncLogWriter is a mutex-guarded log sink. The heartbeat failure tests have to
// POLL the log while the goroutine under test is still writing to it — the
// warning line appears on a tick the test does not control — and a bare
// bytes.Buffer polled from the test goroutine is a data race under -race. The
// mutex is what lets those tests observe the real goroutine instead of working
// around it; the tests that call the logger synchronously keep using a plain
// bytes.Buffer.
type syncLogWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *syncLogWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// captureLog installs w as the global log output and returns the restore func.
// Callers that spawn goroutines must stop them before reading the result if
// they want a settled view; the mutex keeps any read race-free either way.
func captureLog(w io.Writer) func() {
	orig := log.Writer()
	log.SetOutput(w)
	return func() { log.SetOutput(orig) }
}

// The three mutually exclusive D3 log branches, anchored on their PREFIX ONLY and
// spelled exactly once here. The tails are deliberately NOT part of the anchor:
// an assertion of the form "this branch logged nothing" must keep matching even
// after the wording after the prefix changes, otherwise a future rewording makes
// it match nothing and pass vacuously. The three anchors cannot match each other —
// after "[portal] cleanup: " the success branch says "removed", the failure
// branch says "failed", the benign branch says "stale". The exact wording is
// still pinned, by the fragment checks inside
// TestCleanupStaleRegistrations_MatrixAndRemovalLogs and
// TestRemoveStaleRegistration_MissingFileLogsBenignAlreadyGone.
//
// The benign anchor exists because ENOENT is NOT a failure: two daemons sweeping
// on the same cadence with a fixed phase offset race on the same entry, the
// owner's own Stop() unlink races a peer's sweep too, and a hand-run `rm` or an
// external cleanup tool empties the path from outside the daemon. Those are the
// outcomes cleanup wanted, so they must not be tallied on the failure channel — an
// assertion of "no failure line" only means something if the benign branch has its
// own line to be counted on instead. The benign line's enumerated tail ("— removed
// by a peer sweep, its own Stop, or manual removal") still cannot collide with the
// success anchor, which requires "removed " immediately after "[portal] cleanup: ".
const (
	cleanupSuccessLogPrefix  = "[portal] cleanup: removed "
	cleanupFailureLogPrefix  = "[portal] cleanup: failed to remove "
	cleanupBenignGonePrefix  = "[portal] cleanup: stale registration "
	benignGoneFragment       = "already gone"
	heartbeatWriteFailPrefix = "[portal] warning: heartbeat registration write failed: "
	initialWriteFailPrefix   = "[portal] warning: initial registration write failed: "
	writeRecoveredInfix      = "registration write recovered after "
)

// staleHeartbeat returns a heartbeat stamp that is EXPIRED by any sane lease.
// The age is a FIXED 2 h and deliberately does NOT reference registrationLease:
// a fixture built as -registrationLease-1m moves in lockstep with the constant
// under test, so shortening the lease (down to less than one heartbeat
// interval, which silently voids matrix cell 3's protection — the original
// issue #131 bug) would keep every behavioural test here green. The lease
// floors are nailed separately by TestRegistrationLivenessConstantsPinned.
func staleHeartbeat() string {
	return time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
}

func freshHeartbeat() string {
	return time.Now().Format(time.RFC3339)
}

// TestRegistrationLivenessConstantsPinned nails the VALUES plan §四 wrote down,
// not just the behaviour they currently produce. The behavioural matrix tests
// cannot cover this on their own: they construct staleness relative to the
// lease (see staleHeartbeat above) or in absolute terms that stay stale for any
// lease, so shrinking registrationLease below defaultHeartbeatInterval — which
// makes a LIVE daemon's fresh heartbeat look expired and restores the exact
// issue #131 deletion — passes every one of them. The floors below are the two
// lower bounds the plan states for the lease, plus the 1 s probe timeout the
// plan and CHANGELOG promise and that keeps the cleanup side's observation
// window identical to the list side's. The sweep floor reads cleanupInterval —
// the SAME symbol cleanupRegistrationLoop builds its ticker from — so the
// invariant is bound to the real cadence instead of to a copy of it that can
// drift. defaultHeartbeatInterval == 60 s is
// already pinned by TestHeartbeatLoopPeriodicallyRewritesRegistrationFile, so
// it is not restated here; it only appears in the first floor as a multiplier.
func TestRegistrationLivenessConstantsPinned(t *testing.T) {
	hbFloor := 10 * defaultHeartbeatInterval
	if registrationLease < hbFloor {
		t.Fatalf("registrationLease = %v, want >= 10*defaultHeartbeatInterval (%v): a lease shorter than ten heartbeats lets one GC pause, RFC3339 second-truncation or scheduler stall expire a LIVE daemon's lease, re-opening issue #131 (matrix cell 3 must keep it)", registrationLease, hbFloor)
	}
	twoSweeps := 2 * cleanupInterval
	if registrationLease < twoSweeps {
		t.Fatalf("registrationLease = %v, want >= 2 * cleanupInterval (%v): the cleaner must not expire a foreign lease inside its own sweep gap", registrationLease, twoSweeps)
	}
	if tcpProbeTimeout != 1*time.Second {
		t.Fatalf("tcpProbeTimeout = %v, want the 1 s both plan §四 and the CHANGELOG promise, and the same dial timeout the list side uses in isProcessAlive so the two sides' observations stay cross-comparable", tcpProbeTimeout)
	}
}

// Matrix cell 1: PID not alive → remove, reason pid-exited — regardless of
// heartbeat freshness or TCP reachability.
func TestDecideRegistrationCleanup_PidExitedRemoved(t *testing.T) {
	port := openPort(t)
	for _, pid := range []int{999999, 0, -1} {
		remove, reason := decideRegistrationCleanup(registration{
			InstanceID:  "dead",
			PID:         pid,
			Port:        port,
			HeartbeatAt: freshHeartbeat(),
		}, time.Now())
		if !remove || reason != "pid-exited" {
			t.Errorf("pid=%d: remove=%v reason=%q, want true/pid-exited", pid, remove, reason)
		}
	}
}

// Matrix cell 2: PID alive + legacy file (missing or unparseable heartbeat)
// → keep. During the upgrade-coexistence window cleanup never deletes on
// TCP/lease grounds; the owner upgrades the file on its next restart.
func TestDecideRegistrationCleanup_LegacyHeartbeatKept(t *testing.T) {
	for _, hb := range []string{"", "not-a-timestamp", "2026-13-45T99:99:99Z"} {
		remove, reason := decideRegistrationCleanup(registration{
			InstanceID:  "legacy",
			PID:         os.Getpid(),
			Port:        closedPort(t),
			HeartbeatAt: hb,
		}, time.Now())
		if remove {
			t.Errorf("heartbeat=%q: legacy registration was removed (reason=%q), want kept", hb, reason)
		}
	}
}

// Matrix cell 3 — THE issue #131 regression test: PID alive + fresh
// heartbeat + TCP probe target unreachable → MUST stay alive and be kept.
// The old cleanup deleted exactly here (PID alive, 1s loopback dial failed),
// making the project vanish from the Dashboard permanently.
func TestDecideRegistrationCleanup_FreshHeartbeatSurvivesTcpFailure(t *testing.T) {
	remove, reason := decideRegistrationCleanup(registration{
		InstanceID:  "alive-fresh-hb",
		PID:         os.Getpid(),
		Port:        closedPort(t),
		HeartbeatAt: freshHeartbeat(),
	}, time.Now())
	if remove {
		t.Fatalf("issue #131 regression: live daemon with fresh heartbeat was marked for removal (reason=%q)", reason)
	}
}

// Matrix cell 4: PID alive (not reused) + lease expired + TCP reachable → keep.
func TestDecideRegistrationCleanup_LeaseExpiredTcpReachableKept(t *testing.T) {
	installProcessStartTimeStub(t, genuineOwnerProcessStart)
	remove, reason := decideRegistrationCleanup(registration{
		InstanceID:  "expired-reachable",
		PID:         os.Getpid(),
		Port:        openPort(t),
		HeartbeatAt: staleHeartbeat(),
	}, time.Now())
	if remove {
		t.Fatalf("registration with reachable port was marked for removal (reason=%q), want kept", reason)
	}
}

// Matrix cell 5: PID alive + lease expired + TCP unreachable → remove.
// Safe because the owner's heartbeat rewrites the file whole within one
// heartbeatInterval if the verdict was wrong.
func TestDecideRegistrationCleanup_LeaseExpiredTcpUnreachableRemoved(t *testing.T) {
	installProcessStartTimeStub(t, genuineOwnerProcessStart)
	remove, reason := decideRegistrationCleanup(registration{
		InstanceID:  "expired-unreachable",
		PID:         os.Getpid(),
		Port:        closedPort(t),
		HeartbeatAt: staleHeartbeat(),
	}, time.Now())
	if !remove || reason != "lease-expired-tcp-unreachable" {
		t.Fatalf("remove=%v reason=%q, want true/lease-expired-tcp-unreachable", remove, reason)
	}
}

// A port-less registration of a non-reused PID cannot be TCP-probed, so it
// cannot be disproved — kept even with an expired lease.
func TestDecideRegistrationCleanup_NoPortNeverRemoved(t *testing.T) {
	installProcessStartTimeStub(t, genuineOwnerProcessStart)
	remove, reason := decideRegistrationCleanup(registration{
		InstanceID:  "no-port",
		PID:         os.Getpid(),
		Port:        0,
		HeartbeatAt: staleHeartbeat(),
	}, time.Now())
	if remove {
		t.Fatalf("port-less registration was marked for removal (reason=%q), want kept", reason)
	}
}

func TestCleanupStaleRegistrations_MatrixAndRemovalLogs(t *testing.T) {
	installProcessStartTimeStub(t, genuineOwnerProcessStart)
	tmpDir := t.TempDir()
	p := newTestPortal(Config{
		PortalPort:  12352,
		Host:        "localhost",
		ClientToken: staticTokenBridge("test-token"),
		RegistryDir: tmpDir,
		RepoName:    "test-repo",
		RepoHash:    "matrix131",
	})

	writeRegFile := func(name string, reg registration) {
		t.Helper()
		data, err := json.Marshal(reg)
		if err != nil {
			t.Fatalf("marshal %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, name), data, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	// Own entry: written by the portal itself, then sabotaged with a dead
	// PID and an expired lease — cleanup must skip it by instance ID alone.
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration: %v", err)
	}
	writeRegFile(p.instanceID+".json", registration{
		InstanceID:  p.instanceID,
		PID:         999999,
		Port:        closedPort(t),
		RepoName:    "self",
		HeartbeatAt: staleHeartbeat(),
	})

	// Non-registration files in the registry dir must never be touched.
	if err := os.WriteFile(filepath.Join(tmpDir, "portal.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "notes.txt"), []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "broken.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Matrix cells as external files: cells 2-5 one file each, cell 1 twice —
	// the plain victim below and the mislabeled fixture further down.
	writeRegFile("dead-pid.json", registration{
		InstanceID: "dead-pid", PID: 999999, Port: closedPort(t),
		RepoName: "dead-repo", HeartbeatAt: freshHeartbeat(),
	})
	writeRegFile("fresh-hb.json", registration{
		InstanceID: "fresh-hb", PID: os.Getpid(), Port: closedPort(t),
		RepoName: "alive-repo", HeartbeatAt: freshHeartbeat(),
	})
	// True legacy file: raw JSON with NO heartbeat_at key at all.
	if err := os.WriteFile(filepath.Join(tmpDir, "legacy.json"),
		[]byte(`{"instance_id":"legacy","pid":`+strconv.Itoa(os.Getpid())+`,"port":`+strconv.Itoa(closedPort(t))+`,"repo_name":"legacy-repo","started_at":"2026-10-25T00:00:00Z","path":"/tmp/legacy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeRegFile("expired-reachable.json", registration{
		InstanceID: "expired-reachable", PID: os.Getpid(), Port: openPort(t),
		RepoName: "reachable-repo", HeartbeatAt: staleHeartbeat(),
	})
	writeRegFile("expired-unreachable.json", registration{
		InstanceID: "expired-unreachable", PID: os.Getpid(), Port: closedPort(t),
		RepoName: "unreachable-repo", HeartbeatAt: staleHeartbeat(),
	})
	// MISLABELED fixture (matrix cell 1, removable): the DIRECTORY ENTRY NAME
	// deliberately disagrees with the instance_id inside the file. Every other
	// REMOVABLE fixture here is named <its own instance_id>.json, so a log line
	// that derived file= from the parsed content instead of from the directory
	// entry would still match this test's expectations verbatim for all of them.
	// This fixture is the only one that separates the two identity fields, and it
	// makes both halves of the D3 contract observable on the SAME line: file= must
	// be mislabeled.json (the entry actually unlinked) while the positional id
	// must stay content-id-mislabeled (the content that was parsed).
	writeRegFile("mislabeled.json", registration{
		InstanceID: "content-id-mislabeled", PID: 999999, Port: closedPort(t),
		RepoName: "mislabeled-repo", HeartbeatAt: freshHeartbeat(),
	})

	var logBuf bytes.Buffer
	origOutput := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOutput)

	p.cleanupStaleRegistrations()

	for _, kept := range []string{
		p.instanceID + ".json", "portal.json", "notes.txt", "broken.json",
		"fresh-hb.json", "legacy.json", "expired-reachable.json",
	} {
		if _, err := os.Stat(filepath.Join(tmpDir, kept)); err != nil {
			t.Errorf("%s should have been kept: %v", kept, err)
		}
	}
	for _, removed := range []string{"dead-pid.json", "expired-unreachable.json", "mislabeled.json"} {
		if _, err := os.Stat(filepath.Join(tmpDir, removed)); !os.IsNotExist(err) {
			t.Errorf("%s should have been removed", removed)
		}
	}

	// D3: every removal is logged with instance id, the actual directory entry
	// name (file=) and reason; kept files never appear in a removal line. The
	// two branches are tallied by cleanupSuccessLogPrefix / cleanupFailureLogPrefix
	// — prefix-only anchors that survive a rewording of the tail — while the
	// exact wording below is pinned by the "removed stale registration <id> ("
	// fragments.
	output := logBuf.String()
	var removalLines []string
	for _, line := range strings.Split(output, "\n") {
		if strings.Contains(line, cleanupSuccessLogPrefix) {
			removalLines = append(removalLines, line)
		}
	}
	if len(removalLines) != 3 {
		t.Fatalf("expected exactly 3 removal log lines, got %d:\n%s", len(removalLines), output)
	}
	joined := strings.Join(removalLines, "\n")
	if n := strings.Count(output, cleanupFailureLogPrefix); n != 0 {
		t.Errorf("all three deletions succeeded, so no failure line may be logged (found %d):\n%s", n, output)
	}
	// Every victim existed when the sweep reached it, so the benign ENOENT
	// branch stays empty here too — it has its own line and its own tally, and
	// neither can be folded into the two above.
	if n := strings.Count(output, cleanupBenignGonePrefix); n != 0 {
		t.Errorf("every victim was present before the sweep, so no benign already-gone line may be logged (found %d):\n%s", n, output)
	}
	// ARB-4: file= carries the REAL directory entry name, side by side with
	// the instance_id read from the file's content. Each fixture is located by
	// its file= name — the identifier unique per removal now that two cells
	// share reason=pid-exited.
	for _, want := range []struct{ file, id, reason string }{
		{"file=dead-pid.json", "dead-pid", "reason=pid-exited"},
		{"file=expired-unreachable.json", "expired-unreachable", "reason=lease-expired-tcp-unreachable"},
		{"file=mislabeled.json", "content-id-mislabeled", "reason=pid-exited"},
	} {
		var line string
		for _, l := range removalLines {
			if strings.Contains(l, want.file) {
				line = l
			}
		}
		if line == "" {
			t.Errorf("no removal line carries %s:\n%s", want.file, joined)
			continue
		}
		for _, frag := range []string{"removed stale registration " + want.id + " (", want.file, want.reason} {
			if !strings.Contains(line, frag) {
				t.Errorf("removal line for %s must contain %q:\n%s", want.file, frag, line)
			}
		}
	}
	// The mislabeled fixture is what gives file= its discriminating power: the
	// content-derived name must NEVER show up as a file= value.
	if strings.Contains(output, "file=content-id-mislabeled.json") {
		t.Errorf("file= must be the directory entry name, never instance_id+\".json\" of the parsed content:\n%s", output)
	}
	for _, line := range removalLines {
		for _, keptID := range []string{"fresh-hb", "legacy", "expired-reachable", p.instanceID} {
			if strings.Contains(line, "registration "+keptID+" ") {
				t.Errorf("kept registration %s appeared in a removal log line: %s", keptID, line)
			}
		}
	}
}

// D2 self-heal, UNIT level: a single writeRegistration() call is the whole
// rebuild primitive — after any deletion (cleanup false positive, manual rm,
// tmp cleaner) it recreates the file whole with a refreshed heartbeat and a
// non-drifted started_at. It does NOT on its own prove the PERIODIC wiring
// (ticker + Start); that is TestHeartbeatLoopPeriodicallyRewritesRegistrationFile.
func TestHeartbeatSelfHealsRegistrationFile(t *testing.T) {
	tmpDir := t.TempDir()
	p := newTestPortal(Config{
		PortalPort:   12353,
		InstancePort: 54321,
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  tmpDir,
		RepoName:     "selfheal-repo",
		RepoHash:     "heal131",
		WorktreePath: "/path/to/heal131",
	})

	if err := p.writeRegistration(); err != nil {
		t.Fatalf("writeRegistration: %v", err)
	}
	regFile := filepath.Join(tmpDir, p.instanceID+".json")

	if _, err := os.Stat(regFile); err != nil {
		t.Fatalf("registration file missing after first write: %v", err)
	}
	first, err := os.ReadFile(regFile)
	if err != nil {
		t.Fatal(err)
	}
	var reg1 registration
	if err := json.Unmarshal(first, &reg1); err != nil {
		t.Fatal(err)
	}
	if reg1.HeartbeatAt == "" {
		t.Fatal("writeRegistration must stamp heartbeat_at")
	}
	hb1, err := time.Parse(time.RFC3339, reg1.HeartbeatAt)
	if err != nil {
		t.Fatalf("heartbeat_at %q is not RFC3339: %v", reg1.HeartbeatAt, err)
	}

	// Simulate the issue #131 failure: the registration file disappears.
	if err := os.Remove(regFile); err != nil {
		t.Fatal(err)
	}

	// RFC3339 has second granularity — wait past it to see the refresh.
	time.Sleep(1100 * time.Millisecond)

	// The heartbeat tick calls exactly this: the file comes back whole, and the
	// error it now returns is nil on that path.
	if err := p.writeRegistration(); err != nil {
		t.Fatalf("heartbeat write after the file vanished: %v", err)
	}

	second, err := os.ReadFile(regFile)
	if err != nil {
		t.Fatalf("registration file not recreated by heartbeat write: %v", err)
	}
	var reg2 registration
	if err := json.Unmarshal(second, &reg2); err != nil {
		t.Fatal(err)
	}
	hb2, err := time.Parse(time.RFC3339, reg2.HeartbeatAt)
	if err != nil {
		t.Fatalf("refreshed heartbeat_at %q is not RFC3339: %v", reg2.HeartbeatAt, err)
	}
	if !hb2.After(hb1) {
		t.Fatalf("heartbeat_at not refreshed: %v -> %v", hb1, hb2)
	}
	if reg2.InstanceID != p.instanceID || reg2.PID != os.Getpid() || reg2.Port != 54321 ||
		reg2.RepoName != "selfheal-repo" || reg2.RepoHash != "heal131" || reg2.Path != "/path/to/heal131" {
		t.Fatalf("recreated registration lost fields: %+v", reg2)
	}
	// started_at reports the process start, never the last heartbeat.
	if reg2.StartedAt != p.startedAt.Format(time.RFC3339) {
		t.Fatalf("started_at drifted to the heartbeat time: %q, want %q", reg2.StartedAt, p.startedAt.Format(time.RFC3339))
	}
}

// The heartbeat goroutine must exit promptly when the portal stops, so
// Stop() never blocks on a dangling writer.
func TestHeartbeatLoopExitsOnDone(t *testing.T) {
	p := newTestPortal(Config{PortalPort: 12354, RegistryDir: t.TempDir()})

	p.wg.Add(1)
	// The interval is passed in, exactly as Start() does: the value is read in
	// this (test) goroutine before the spawn, so the loop itself never reads
	// mutable Portal state.
	go p.heartbeatLoop(p.heartbeatInterval)
	close(p.done)

	done := make(chan struct{})
	go func() { p.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeatLoop did not exit after p.done was closed")
	}
}

// ARB-1 / D2: the PERIODIC heartbeat wiring end to end. This drives the real
// p.Start(), so it pins both ends of the chain at once — Start actually
// spawns heartbeatLoop, and heartbeatLoop's ticker actually rewrites the file
// on Portal.heartbeatInterval (injected before Start; defaultHeartbeatInterval
// in production). A hand-called second writeRegistration() would pin neither;
// TestHeartbeatSelfHealsRegistrationFile is the unit-level counterpart that
// covers the rebuild primitive and the field integrity only.
func TestHeartbeatLoopPeriodicallyRewritesRegistrationFile(t *testing.T) {
	tmpDir := t.TempDir()

	// Take PortalPort first so claimerLoop USUALLY cannot bind it and no real
	// HTTP server starts; the heartbeat does not depend on holding the portal
	// port. Not a guarantee: on a dual-stack host "localhost" can resolve to
	// ::1 while this listener sits on 127.0.0.1, so claimerLoop may still bind
	// successfully. That is harmless for what this test asserts — the heartbeat
	// rebuild, a strictly newer heartbeat_at and an unchanged started_at are all
	// independent of who holds the portal port — and the deferred Stop()
	// cleans up both branches (holder: srv/ln shutdown plus the portal.json
	// unlink; non-holder: registration unlink only).
	portalPort := openPort(t)

	p := newTestPortal(Config{
		PortalPort:   portalPort,
		InstancePort: 54321,
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  tmpDir,
		RepoName:     "period131",
		RepoHash:     "period131",
		WorktreePath: "/path/to/period131",
	})
	if defaultHeartbeatInterval != 60*time.Second {
		t.Fatalf("defaultHeartbeatInterval = %v, want the 60 s production default", defaultHeartbeatInterval)
	}
	if p.heartbeatInterval != defaultHeartbeatInterval {
		t.Fatalf("New() must seed heartbeatInterval from defaultHeartbeatInterval (%v), got %v", defaultHeartbeatInterval, p.heartbeatInterval)
	}
	// The only legal override point: BEFORE the heartbeat goroutine exists.
	p.heartbeatInterval = 20 * time.Millisecond

	if err := p.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer p.Stop()

	regFile := filepath.Join(tmpDir, p.instanceID+".json")
	data, err := os.ReadFile(regFile)
	if err != nil {
		t.Fatalf("Start() must write the registration file: %v", err)
	}
	var initial registration
	if err := json.Unmarshal(data, &initial); err != nil {
		t.Fatalf("initial registration is not valid JSON: %v", err)
	}
	hb1, err := time.Parse(time.RFC3339, initial.HeartbeatAt)
	if err != nil {
		t.Fatalf("initial heartbeat_at %q is not RFC3339: %v", initial.HeartbeatAt, err)
	}
	if initial.StartedAt == "" {
		t.Fatal("initial started_at must be stamped")
	}

	// The issue #131 failure, verbatim: the file disappears under a live daemon.
	if err := os.Remove(regFile); err != nil {
		t.Fatalf("remove registration file: %v", err)
	}

	// RFC3339 has second granularity, so "the file came back" and "the file
	// came back AGAIN with a newer stamp" are two different observations:
	// waiting for a STRICTLY newer heartbeat_at is what proves the rewrite was
	// periodic (a second tick after the rebuild), not a single rebuild.
	var healed registration
	deadline := time.Now().Add(3 * time.Second)
	for {
		if raw, rerr := os.ReadFile(regFile); rerr == nil {
			var reg registration
			if jerr := json.Unmarshal(raw, &reg); jerr == nil {
				if hb2, perr := time.Parse(time.RFC3339, reg.HeartbeatAt); perr == nil && hb2.After(hb1) {
					healed = reg
					break
				}
			}
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("heartbeat never rewrote %s with a newer heartbeat_at within %v (initial heartbeat_at %q): the Start/ticker wiring is broken",
				regFile, 3*time.Second, initial.HeartbeatAt)
		}
		time.Sleep(5 * time.Millisecond)
	}

	hb2, err := time.Parse(time.RFC3339, healed.HeartbeatAt)
	if err != nil {
		t.Fatalf("refreshed heartbeat_at %q is not RFC3339: %v", healed.HeartbeatAt, err)
	}
	if !hb2.After(hb1) {
		t.Fatalf("heartbeat_at not refreshed by the ticker: %v -> %v", hb1, hb2)
	}
	if healed.StartedAt != initial.StartedAt {
		t.Fatalf("started_at drifted across heartbeats: %q -> %q", initial.StartedAt, healed.StartedAt)
	}
	if healed.InstanceID != p.instanceID || healed.PID != os.Getpid() || healed.Port != 54321 ||
		healed.RepoName != "period131" || healed.RepoHash != "period131" || healed.Path != "/path/to/period131" {
		t.Fatalf("heartbeat rebuild lost fields: %+v", healed)
	}
}

// ARB-3: Stop() unlinks the registration only AFTER the heartbeat goroutine
// has exited (wg.Wait moved up), so a tick landing between the delete and the
// writer's exit can no longer resurrect a stopped daemon's registration. This
// is a lost race, not a deterministic bug, so it runs 200 independent rounds:
// fresh Portal, fresh RegistryDir, heartbeatInterval pinned to 1 ns so a
// writer is provably hot throughout the Stop window.
func TestStopRemovesRegistrationAfterHeartbeatExit(t *testing.T) {
	for round := 0; round < 200; round++ {
		tmpDir := t.TempDir()
		p := newTestPortal(Config{
			PortalPort:   12360,
			InstancePort: 54321,
			Host:         "localhost",
			ClientToken:  staticTokenBridge("test-token"),
			RegistryDir:  tmpDir,
			RepoName:     "stoporder131",
			RepoHash:     "stoporder131",
			WorktreePath: "/path/to/stoporder131",
		})
		// Before the goroutine starts — the only legal override point.
		p.heartbeatInterval = time.Nanosecond

		if err := p.writeRegistration(); err != nil {
			t.Fatalf("round %d: writeRegistration: %v", round, err)
		}
		regFile := filepath.Join(tmpDir, p.instanceID+".json")
		if _, err := os.Stat(regFile); err != nil {
			t.Fatalf("round %d: writeRegistration did not create %s: %v", round, regFile, err)
		}

		p.wg.Add(1)
		// The overridden interval is handed to the loop as a value, the same
		// shape Start() uses (issue #131).
		go p.heartbeatLoop(p.heartbeatInterval)

		time.Sleep(100 * time.Microsecond)
		p.Stop()

		if _, err := os.Stat(regFile); !os.IsNotExist(err) {
			t.Fatalf("round %d: registration survived Stop (stat err=%v) — the unlink must follow wg.Wait()", round, err)
		}
	}
}

// ARB-4 / D3: the log line is emitted FROM the unlink's result, so a failed
// deletion is reported as a failure and never as a success. The victim is a
// NON-EMPTY DIRECTORY sitting at the .json path, which makes os.Remove fail
// deterministically (ENOTEMPTY) instead of simulating the failure.
func TestRemoveStaleRegistration_RemoveFailureLogsFailure(t *testing.T) {
	tmpDir := t.TempDir()
	victim := filepath.Join(tmpDir, "victim.json")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatalf("mkdir victim: %v", err)
	}
	if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("not empty"), 0o600); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	origOutput := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOutput)

	// instance_id comes from the file's CONTENT ("content-id") while file=
	// must carry the actual directory entry name ("victim.json"): both stay.
	removeStaleRegistration(victim, registration{
		InstanceID: "content-id",
		PID:        4242,
		Port:       4545,
		RepoName:   "victim-repo",
	}, "pid-exited")

	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("a failed removal must leave the target in place: %v", err)
	}

	out := logBuf.String()
	if !strings.Contains(out, cleanupFailureLogPrefix) {
		t.Fatalf("expected a failure log line, got:\n%s", out)
	}
	// The "no success line" check counts the success branch by its PREFIX
	// (cleanupSuccessLogPrefix) instead of the loose substring
	// "removed stale registration": a loose substring stops matching the moment
	// the success wording changes, and the assertion would then pass without ever
	// having looked at a real success line. A prefix-only anchor stays live, and
	// the failure line cannot be mistaken for it ("[portal] cleanup: failed …").
	if n := strings.Count(out, cleanupSuccessLogPrefix); n != 0 {
		t.Fatalf("os.Remove failed, so the success line must never be logged (found %d):\n%s", n, out)
	}
	for _, frag := range []string{
		"failed to remove stale registration",
		"content-id", "file=victim.json", "pid=4242", "port=4545",
		"repo=victim-repo", "reason=pid-exited",
	} {
		if !strings.Contains(out, frag) {
			t.Errorf("failure log line must contain %q:\n%s", frag, out)
		}
	}
	// The unlink error itself must be visible, not just the reason.
	if !strings.Contains(out, "reason=pid-exited): ") || !strings.Contains(out, "not empty") {
		t.Errorf("failure log line must append the unlink error after the reason:\n%s", out)
	}
	if n := strings.Count(out, "[portal] cleanup:"); n != 1 {
		t.Errorf("exactly one cleanup log line expected, got %d:\n%s", n, out)
	}
}

// D3's third branch: an unlink that finds the entry ALREADY GONE is the outcome
// cleanup wanted, not a failure. Every daemon runs this sweep on the same
// cleanupInterval with a fixed phase offset, so two daemons race on the same
// entry and the loser gets ENOENT; the owner's own graceful Stop() unlinks its
// file against a peer's sweep the same way, and a hand-run `rm` (or an external
// cleanup tool) empties the same path from outside the daemon. All three stay OFF
// the failure channel — routing them there would dilute the failures D3 exists to
// surface (ENOTEMPTY, permissions, a full disk) into noise a reader learns to
// ignore, and it would make "no failure line" unassertable in exactly the
// situation where the entry really is gone.
func TestRemoveStaleRegistration_MissingFileLogsBenignAlreadyGone(t *testing.T) {
	tmpDir := t.TempDir()
	victim := filepath.Join(tmpDir, "gone.json")

	// The race staged: the entry is created and then unlinked before this
	// sweep reaches it. From here a peer's sweep, the owner's Stop() and a
	// manual `rm` are the same observable state, which is precisely why the
	// line enumerates all three instead of asserting one cause.
	if err := os.WriteFile(victim, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(victim); err != nil {
		t.Fatal(err)
	}

	var logBuf bytes.Buffer
	restore := captureLog(&logBuf)
	defer restore()

	removeStaleRegistration(victim, registration{
		InstanceID: "gone-id",
		PID:        4242,
		Port:       4545,
		RepoName:   "gone-repo",
	}, "lease-expired-tcp-unreachable")

	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatalf("a benign already-gone must not conjure the target back: %v", err)
	}

	out := logBuf.String()
	if n := strings.Count(out, cleanupFailureLogPrefix); n != 0 {
		t.Errorf("ENOENT is a benign outcome, so the failure channel must stay empty (found %d):\n%s", n, out)
	}
	if n := strings.Count(out, cleanupSuccessLogPrefix); n != 0 {
		t.Errorf("this call unlinked nothing, so the success line must never be logged (found %d):\n%s", n, out)
	}
	if n := strings.Count(out, cleanupBenignGonePrefix); n != 1 {
		t.Fatalf("expected exactly one benign already-gone line, got %d:\n%s", n, out)
	}
	if n := strings.Count(out, "[portal] cleanup:"); n != 1 {
		t.Errorf("exactly one cleanup log line expected, got %d:\n%s", n, out)
	}
	for _, frag := range []string{
		"stale registration gone-id ", benignGoneFragment, "file=gone.json",
		"reason=lease-expired-tcp-unreachable", "peer sweep", "its own Stop",
		"manual removal",
	} {
		if !strings.Contains(out, frag) {
			t.Errorf("benign already-gone line must contain %q:\n%s", frag, out)
		}
	}
}

// D2's precondition made visible, as a pure counter: no clock, no goroutine, no
// filesystem — one pass over the rule. The rate limit has to be this small and
// this explicit because it is the only thing standing between a dropped
// writeRegistration error (the old code discarded every one) and "this daemon has
// been unable to re-register for hours, and the log says nothing".
func TestRegistrationWriteLoggerRateLimitsFailureStreaks(t *testing.T) {
	var l registrationWriteLogger
	boom := errors.New("mkdir registry dir: not a directory")

	// Steady state: a healthy daemon never writes to this channel, which is
	// what keeps the warning line trustworthy when it does appear.
	if line := l.record(nil); line != "" {
		t.Fatalf("a success before any failure must stay silent, got %q", line)
	}

	// #1 of a streak: reported at once, with the error kept verbatim.
	if line := l.record(boom); !strings.HasPrefix(line, heartbeatWriteFailPrefix) || !strings.HasSuffix(line, boom.Error()) {
		t.Fatalf("the first failure must be reported immediately with its error, got %q", line)
	}
	// #2..#9: silent, so a stall does not emit one line per tick.
	for i := 2; i <= 9; i++ {
		if line := l.record(boom); line != "" {
			t.Fatalf("failure #%d of a streak must stay silent, got %q", i, line)
		}
	}
	// #10: reported again — a streak that outlives its first line must not go
	// quiet, or the rate limit would read as a recovery.
	if line := l.record(boom); !strings.HasPrefix(line, heartbeatWriteFailPrefix) {
		t.Fatalf("the 10th consecutive failure must be reported again, got %q", line)
	}
	for i := 11; i <= 19; i++ {
		if line := l.record(boom); line != "" {
			t.Fatalf("failure #%d of a streak must stay silent, got %q", i, line)
		}
	}
	if line := l.record(boom); !strings.HasPrefix(line, heartbeatWriteFailPrefix) {
		t.Fatalf("the 20th consecutive failure must be reported again, got %q", line)
	}

	// Success ends the streak and names its LENGTH: "it failed for 20 ticks" is
	// the fact a diagnosis needs, and it is unrecoverable after a reset.
	line := l.record(nil)
	if !strings.Contains(line, writeRecoveredInfix+"20 ") {
		t.Fatalf("recovery must report the streak length 20, got %q", line)
	}
	// The counter is really reset: the next failure is a FIRST failure again
	// (immediate line), and the success that ends that one-tick streak reports
	// 1 — not 11, not 21.
	if line := l.record(boom); !strings.HasPrefix(line, heartbeatWriteFailPrefix) {
		t.Fatalf("after a recovery the next failure is a first failure again and must be reported, got %q", line)
	}
	if line := l.record(nil); !strings.Contains(line, writeRecoveredInfix+"1 ") {
		t.Fatalf("a streak of one failed attempt must recover reporting length 1, got %q", line)
	}
	if line := l.record(nil); line != "" {
		t.Fatalf("back in the steady state, silence again, got %q", line)
	}
	// A brand-new streak restarts the THRESHOLD from one as well — #1 at once,
	// #2..#9 silent, #10 again — which is what proves the reset reached the
	// counter and not just the "already logged" flag.
	if line := l.record(boom); !strings.HasPrefix(line, heartbeatWriteFailPrefix) {
		t.Fatalf("the first failure of a brand-new streak must be reported at once, got %q", line)
	}
	for i := 2; i <= 9; i++ {
		if line := l.record(boom); line != "" {
			t.Fatalf("failure #%d of the NEW streak must stay silent, got %q", i, line)
		}
	}
	if line := l.record(boom); !strings.HasPrefix(line, heartbeatWriteFailPrefix) {
		t.Fatalf("the 10th failure of the new streak must be reported again, got %q", line)
	}
	if line := l.record(nil); !strings.Contains(line, writeRecoveredInfix+"10 ") {
		t.Fatalf("the new streak's recovery must report ITS length (10), not carry over the old one, got %q", line)
	}
	if line := l.record(nil); line != "" {
		t.Fatalf("silence again after the second recovery, got %q", line)
	}
}

// D2's precondition through the REAL goroutine: registry dir is a plain FILE,
// so os.MkdirAll fails deterministically with ENOTDIR — no chmod, no root, no
// filesystem-specific permission semantics to lean on, and no injected seam to
// argue about. The heartbeat runs for real on an injected 20 ms tick and the log
// is polled concurrently (syncLogWriter), because the warning lands on a tick the
// test does not control.
func TestHeartbeatLoopLogsRegistrationWriteFailures(t *testing.T) {
	tmpDir := t.TempDir()
	blocker := filepath.Join(tmpDir, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := &syncLogWriter{}
	restore := captureLog(w)
	defer restore()

	p := newTestPortal(Config{
		PortalPort:   openPort(t),
		InstancePort: closedPort(t),
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  blocker,
		RepoName:     "wfail131",
		RepoHash:     "wfail131",
		WorktreePath: "/path/to/wfail131",
	})
	// Before the goroutine starts — the only legal override point.
	p.heartbeatInterval = 20 * time.Millisecond

	p.wg.Add(1)
	started := time.Now()
	go p.heartbeatLoop(p.heartbeatInterval)

	// Poll for the FIRST failure line within 3 s; at 20 ms it lands in ~1 tick,
	// so the deadline only absorbs scheduling noise, not a missing feature.
	deadline := time.Now().Add(3 * time.Second)
	for {
		if strings.Contains(w.String(), heartbeatWriteFailPrefix) {
			break
		}
		if !time.Now().Before(deadline) {
			close(p.done)
			p.wg.Wait()
			t.Fatalf("heartbeat never logged a write failure within 3s against an unwritable registry dir:\n%s", w.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Stay in the streak past its tenth tick so the SECOND line is observed too:
	// a rate limit that goes silent forever is indistinguishable from a healed
	// daemon. ~25 ticks expected at 20 ms, so #1/#10/#20 may all appear; the
	// lower bound still only demands #1 and #10 — pinning it at 3 would need
	// ≥20 ticks of real progress (400 ms) inside this 500 ms window, a 1.25×
	// margin that only replaces one tight assumption with a tighter one.
	for time.Since(started) < 500*time.Millisecond {
		time.Sleep(10 * time.Millisecond)
	}
	close(p.done)
	p.wg.Wait()

	out := w.String()
	lines := strings.Count(out, heartbeatWriteFailPrefix)
	if lines < 2 {
		t.Errorf("a streak of ~25 failed ticks must have produced at least the #1 and #10 lines, got %d:\n%s", lines, out)
	}
	if lines > 8 {
		t.Errorf("the failure channel is rate-limited (every 10th tick), got %d lines for ~25 ticks:\n%s", lines, out)
	}
	for _, frag := range []string{"mkdir registry dir", "not a directory", blocker} {
		if !strings.Contains(out, frag) {
			t.Errorf("the failure line must carry %q (operation context + OS error + which dir):\n%s", frag, out)
		}
	}
	// Nothing ever succeeded, so no recovery line may exist — the recovery line
	// is only ever emitted by a success that ends a streak.
	if n := strings.Count(out, writeRecoveredInfix); n != 0 {
		t.Errorf("no write ever succeeded, so no recovery line may be logged (found %d):\n%s", n, out)
	}
}

// The other half of the same wiring: a healthy heartbeat says NOTHING here. Without
// this, "the warning channel got a line" would be uninteresting because the channel
// was always noisy.
func TestHeartbeatLoopStaysSilentWhileWritesSucceed(t *testing.T) {
	w := &syncLogWriter{}
	restore := captureLog(w)
	defer restore()

	p := newTestPortal(Config{
		PortalPort:   openPort(t),
		InstancePort: closedPort(t),
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  t.TempDir(),
		RepoName:     "wsilent131",
		RepoHash:     "wsilent131",
		WorktreePath: "/path/to/wsilent131",
	})
	p.heartbeatInterval = 20 * time.Millisecond

	p.wg.Add(1)
	go p.heartbeatLoop(p.heartbeatInterval)
	time.Sleep(350 * time.Millisecond) // ≥15 successful ticks
	close(p.done)
	p.wg.Wait()

	out := w.String()
	if n := strings.Count(out, heartbeatWriteFailPrefix); n != 0 {
		t.Errorf("every write succeeded, so no failure line may be logged (found %d):\n%s", n, out)
	}
	if n := strings.Count(out, writeRecoveredInfix); n != 0 {
		t.Errorf("no streak ever opened, so no recovery line may be logged (found %d):\n%s", n, out)
	}
	if _, err := os.Stat(filepath.Join(p.cfg.RegistryDir, p.instanceID+".json")); err != nil {
		t.Fatalf("the silent ticks must still have written the registration: %v", err)
	}
}

// Start()'s FIRST write gets its own line. This is beyond the review's literal
// ask, and it closes the same hole one step earlier: at that point the heartbeat
// loop does not exist yet, so a dropped error would leave a running daemon
// invisible to the Dashboard with nothing in the log at all.
func TestStartLogsInitialRegistrationWriteFailure(t *testing.T) {
	tmpDir := t.TempDir()
	blocker := filepath.Join(tmpDir, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := &syncLogWriter{}
	restore := captureLog(w)
	defer restore()

	p := newTestPortal(Config{
		PortalPort:   openPort(t),
		InstancePort: closedPort(t),
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  blocker,
		RepoName:     "startfail131",
		RepoHash:     "startfail131",
		WorktreePath: "/path/to/startfail131",
	})
	if err := p.Start(); err != nil {
		t.Fatalf("Start must still come up and wire its loops despite the failed write: %v", err)
	}
	defer p.Stop()

	out := w.String()
	if n := strings.Count(out, initialWriteFailPrefix); n != 1 {
		t.Fatalf("expected exactly one initial-write warning, got %d:\n%s", n, out)
	}
	for _, frag := range []string{"mkdir registry dir", "not a directory", blocker} {
		if !strings.Contains(out, frag) {
			t.Errorf("the initial-write warning must carry %q:\n%s", frag, out)
		}
	}
	// The two channels stay distinct: the heartbeat never ticked (default
	// 60 s, this test lasts milliseconds), so its line cannot be this one.
	if n := strings.Count(out, heartbeatWriteFailPrefix); n != 0 {
		t.Errorf("no heartbeat tick has happened yet, so only the initial-write line may appear (found %d):\n%s", n, out)
	}
}

// TestCell5DeletionThenHeartbeatRestores nails the END-TO-END combination the
// CHANGELOG promises for matrix cell 5 — the one intentional exception to the
// list side's semantics — and D2's self-heal: a peer deletes a live owner's
// registration because its heartbeat looks expired and its port is unreachable,
// and the owner's own next heartbeat puts the file back whole. Both halves run
// for real over one shared RegistryDir: owner B through Start()/heartbeatLoop,
// cleaner A through cleanupStaleRegistrations. No hand-called primitive stands in
// for the wiring — a hand-called writeRegistration would prove neither the tick
// nor the sweep (issue #131).
func TestCell5DeletionThenHeartbeatRestores(t *testing.T) {
	installProcessStartTimeStub(t, genuineOwnerProcessStart)
	tmpDir := t.TempDir()

	// PortalPort is held by a live listener so claimerLoop USUALLY cannot bind
	// it and no real HTTP server starts. Not a guarantee: on a dual-stack host
	// "localhost" can resolve to ::1 while this listener sits on 127.0.0.1, in
	// which case B does serve HTTP — harmless for every assertion below, and
	// the deferred Stop() cleans up both branches. InstancePort is a CLOSED
	// port: cell 5's TCP half must fail.
	portalPort := openPort(t)
	instancePort := closedPort(t)

	b := newTestPortal(Config{
		PortalPort:   portalPort,
		InstancePort: instancePort,
		Host:         "localhost",
		ClientToken:  staticTokenBridge("test-token"),
		RegistryDir:  tmpDir,
		RepoName:     "cell5-repo",
		RepoHash:     "cell5",
		WorktreePath: "/path/to/cell5",
	})
	// Before Start() — the only legal override point. LONGER than the other
	// heartbeat tests on purpose: the tamper→peer-sweep pair below has to land
	// inside one tick, and at 1 s that window is generous rather than tight.
	b.heartbeatInterval = time.Second

	if err := b.Start(); err != nil {
		t.Fatalf("owner Start: %v", err)
	}
	defer b.Stop()

	regFile := filepath.Join(tmpDir, b.instanceID+".json")

	// Wait for B's first write, and take started_at from the FILE: the
	// post-restore comparison must be against what the cleaner saw, not against
	// a value this test happens to hold in memory.
	var startedAt string
	firstDeadline := time.Now().Add(3 * time.Second)
	for {
		if raw, err := os.ReadFile(regFile); err == nil {
			var reg registration
			if json.Unmarshal(raw, &reg) == nil && reg.InstanceID == b.instanceID && reg.HeartbeatAt != "" {
				startedAt = reg.StartedAt
				break
			}
		}
		if !time.Now().Before(firstDeadline) {
			t.Fatalf("owner never wrote %s within 3s: Start()'s initial write is missing", regFile)
		}
		time.Sleep(5 * time.Millisecond)
	}

	stale := staleHeartbeat()
	tampered, err := json.Marshal(registration{
		InstanceID:  b.instanceID,
		PID:         os.Getpid(),
		Port:        instancePort,
		Host:        "localhost",
		RepoName:    "cell5-repo",
		RepoHash:    "cell5",
		StartedAt:   startedAt,
		Path:        "/path/to/cell5",
		HeartbeatAt: stale,
	})
	if err != nil {
		t.Fatal(err)
	}

	// The peer cleaner: never started, so it contributes a sweep and nothing
	// else — no heartbeat of its own, no portal port, no registration of its own
	// in this directory.
	a := newTestPortal(Config{RegistryDir: tmpDir})

	// Sabotage, then sweep. The tampered file stands for a clock step forward or
	// a skipped tick landing the live owner in cell 5: PID alive (this test
	// process), heartbeat expired (a fixed 2 h), TCP unreachable. The pair is
	// retried because the tamper has to survive until the sweep reaches it — if a
	// tick rewrote the file first, cell 3 correctly refuses to delete and the
	// next attempt is the one that counts.
	var tamperAt time.Time
	sweepDeadline := time.Now().Add(3 * time.Second)
	for {
		tamperAt = time.Now()
		if err := os.WriteFile(regFile, tampered, 0o600); err != nil {
			t.Fatalf("tamper: %v", err)
		}
		a.cleanupStaleRegistrations()
		if _, err := os.Stat(regFile); os.IsNotExist(err) {
			break
		}
		if !time.Now().Before(sweepDeadline) {
			t.Fatalf("the peer sweep never removed the tampered cell-5 registration (PID alive, heartbeat %q, port %d closed):\n%s",
				stale, instancePort, mustRead(t, regFile))
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The self-heal: B's own next tick rebuilds the file, whole.
	var restored registration
	healDeadline := time.Now().Add(3 * time.Second)
	for {
		if raw, err := os.ReadFile(regFile); err == nil {
			var reg registration
			if json.Unmarshal(raw, &reg) == nil && reg.InstanceID == b.instanceID && reg.HeartbeatAt != stale {
				restored = reg
				break
			}
		}
		if !time.Now().Before(healDeadline) {
			t.Fatalf("owner heartbeat never rebuilt %s within 3s of its 1s tick: cell 5 deletion is not self-healing:\n%s",
				regFile, mustRead(t, regFile))
		}
		time.Sleep(5 * time.Millisecond)
	}

	if restored.PID != os.Getpid() || restored.Port != instancePort || restored.Host != "localhost" ||
		restored.RepoName != "cell5-repo" || restored.RepoHash != "cell5" || restored.Path != "/path/to/cell5" {
		t.Fatalf("the rebuilt registration lost fields: %+v", restored)
	}
	// started_at never drifts across the delete/rebuild cycle.
	if restored.StartedAt != startedAt {
		t.Fatalf("started_at drifted across the self-heal: %q -> %q", startedAt, restored.StartedAt)
	}
	hb, err := time.Parse(time.RFC3339, restored.HeartbeatAt)
	if err != nil {
		t.Fatalf("rebuilt heartbeat_at %q is not RFC3339: %v", restored.HeartbeatAt, err)
	}
	// RFC3339 has second granularity, so the tightest honest statement is that
	// the stamp is not older than the second the tamper landed in — and since
	// the file was observed DELETED after that instant, a stamp from that second
	// or later can only come from a write after the deletion.
	if hb.Before(tamperAt.Truncate(time.Second)) {
		t.Fatalf("rebuilt heartbeat_at %v predates the tamper at %v — the file was never rewritten", hb, tamperAt)
	}
	if time.Since(hb) > registrationLease {
		t.Fatalf("rebuilt heartbeat_at %v is already past the lease: the restored file is not a live lease", hb)
	}

	// The loop closes: the rebuilt file is now protected by cell 3, so the same
	// cleaner that deleted it must leave it alone.
	a.cleanupStaleRegistrations()
	if _, err := os.Stat(regFile); err != nil {
		t.Fatalf("the peer sweep deleted a registration whose heartbeat is fresh (cell 3 must keep it): %v", err)
	}
}

// mustRead is a failure-path helper: it dumps a file's content into a Fatalf
// message, and only ever runs on a path that is about to fail the test.
func mustRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("<unreadable: %v>", err)
	}
	return string(raw)
}
