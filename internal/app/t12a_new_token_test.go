package app

// t12a_new_token_test.go — direct tests for startup client-token initialization:
//
//   - no --auth with an existing global token: the daemon inherits it;
//   - no --auth with no global token: generate and persist the global token,
//     then initialize this daemon's process file with the same value;
//   - explicit --auth: the value lands verbatim in the process file and leaves
//     the global token untouched;
//   - explicit empty --auth: a LEGAL empty token file (not a missing file);
//   - the opencode upstream credential is independent, in-memory only, never
//     written to the client file, and never accepted by a client gate.
//
// Tokens are synthetic; mismatches report lengths only. The whole package
// already runs against TestMain's temp process-auth root (AGENTS.md §8).

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"myworktree/internal/config"
)

var t12aHexToken32 = regexp.MustCompile(`\A[0-9a-f]{32}\z`)

func t12aNew(t *testing.T, cfg Config) *Server {
	t.Helper()
	srv, err := New(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	t.Cleanup(srv.Shutdown)
	return srv
}

func t12aReadTokenFile(t *testing.T, daemonID string) (string, os.FileMode) {
	t.Helper()
	path := processAuthPathOfTest(t, daemonID)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("per-process token file missing: %v", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("per-process token file mode = %v, want -rw------- (0600 regular)", info.Mode())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read per-process token file: %v", err)
	}
	var doc struct {
		AuthToken string `json:"auth_token"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("per-process token file is not valid JSON: %v", err)
	}
	return doc.AuthToken, info.Mode()
}

func t12aSetGlobalConfigPath(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth.json")
	restore := config.SetPathForTest(func() (string, error) { return path, nil })
	t.Cleanup(restore)
	return path
}

// TestT12aGlobalTokenGeneratedWhenMissing: absent --auth and no global token
// generates one global value and initializes this daemon with the same value.
func TestT12aGlobalTokenGeneratedWhenMissing(t *testing.T) {
	t12aSetGlobalConfigPath(t)
	srv := t12aNew(t, Config{ListenAddr: "127.0.0.1:0"})

	tok, _ := t12aReadTokenFile(t, srv.DaemonInstanceID())
	if !t12aHexToken32.MatchString(tok) {
		t.Fatalf("generated client token is not 32-char lowercase hex (len=%d)", len(tok))
	}
	globalCfg, err := config.Load()
	if err != nil {
		t.Fatalf("load generated global token: %v", err)
	}
	assertToken(t, globalCfg.AuthToken, tok, "missing global token is generated once and inherited")
	srv2 := t12aNew(t, Config{ListenAddr: "127.0.0.1:0"})
	tok2, _ := t12aReadTokenFile(t, srv2.DaemonInstanceID())
	assertToken(t, tok2, tok, "another default daemon inherits the same global token")
	if tok == srv.opencodeAuthToken {
		t.Fatal("client and opencode credentials collided — they must be independent")
	}
	snap := srv.AuthnCenter().Snapshot()
	if !snap.LastLoadOK || snap.Token != tok {
		t.Fatalf("the authority must serve the just-written per-process token (len=%d)", len(snap.Token))
	}
	// The gate answers from the same value: a remote request presenting the
	// token authenticates, and the file is the ONLY source consulted.
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", tok))
	if rec.Code != http.StatusOK {
		t.Fatalf("generated token must authenticate the remote gate, got %d", rec.Code)
	}
}

// TestT12aClientTokenExplicitAndExplicitEmpty: --auth VALUE verbatim; an
// explicit --auth "" is a LEGAL empty token file (never a missing file), so
// the runtime "successfully loaded empty" row — not the startup-create row —
// applies.
func TestT12aClientTokenExplicitAndExplicitEmpty(t *testing.T) {
	globalPath := t12aSetGlobalConfigPath(t)
	const globalToken = "global-token-must-not-be-overwritten"
	if err := os.WriteFile(globalPath, []byte(`{"auth_token":"`+globalToken+`"}`), 0o600); err != nil {
		t.Fatalf("seed global token: %v", err)
	}
	before, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read seeded global token: %v", err)
	}

	srv := t12aNew(t, Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: authTokFlag, ClientAuthTokenSet: true})
	tok, _ := t12aReadTokenFile(t, srv.DaemonInstanceID())
	assertToken(t, tok, authTokFlag, "explicit --auth value is written verbatim")

	empty := t12aNew(t, Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: "", ClientAuthTokenSet: true})
	etok, _ := t12aReadTokenFile(t, empty.DaemonInstanceID())
	if etok != "" {
		t.Fatal("explicit empty --auth must produce an empty-token file")
	}
	if _, err := config.LoadProcessAuth(empty.DaemonInstanceID()); err != nil {
		t.Fatalf("explicit empty token must load as a SUCCESSFUL empty load: %v", err)
	}
	after, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("read global token after explicit startup: %v", err)
	}
	if string(after) != string(before) {
		t.Fatal("explicit --auth must leave the global token file unchanged")
	}
}

func TestT12aGlobalAuthTokenInheritedByDefault(t *testing.T) {
	path := t12aSetGlobalConfigPath(t)
	const canary = "legacy-global-canary-9e2f"
	if err := os.WriteFile(path, []byte(`{"auth_token":"`+canary+`"}`), 0o600); err != nil {
		t.Fatalf("seed legacy auth.json: %v", err)
	}
	before, _ := os.ReadFile(path)
	beforeInfo, _ := os.Stat(path)

	srv := t12aNew(t, Config{ListenAddr: "127.0.0.1:0"})

	after, _ := os.ReadFile(path)
	afterInfo, _ := os.Stat(path)
	if string(after) != string(before) {
		t.Fatal("inheriting a non-empty global token must not rewrite auth.json")
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatal("legacy auth.json mtime/size changed during startup")
	}
	if tok, _ := t12aReadTokenFile(t, srv.DaemonInstanceID()); tok != canary {
		t.Fatal("daemon must inherit the global token by default")
	}
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", canary))
	if rec.Code != http.StatusOK {
		t.Fatalf("the inherited global token must authenticate, got %d (want 200)", rec.Code)
	}

	rotateProcessToken(t, srv.DaemonInstanceID(), authTokBravo)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", canary))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the global token must stop working after a process rotation, got %d (want 401)", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", authTokBravo))
	if rec.Code != http.StatusOK {
		t.Fatalf("the explicitly rotated process token must authenticate, got %d (want 200)", rec.Code)
	}
	afterRotation, _ := os.ReadFile(path)
	if string(afterRotation) != string(before) {
		t.Fatal("process token rotation must leave the global token file unchanged")
	}
}

// TestT12aOpencodeTokenIndependentAndNeverGates: no --opencode-auth → an
// independent in-memory random credential; it never reaches the client token
// file, the client gate rejects it, and the per-instance manager sees exactly
// that upstream value.
func TestT12aOpencodeTokenIndependentAndNeverGates(t *testing.T) {
	srv := t12aNew(t, Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true})

	up := srv.opencodeAuthToken
	if up == "" || up == authTokAlpha {
		t.Fatal("opencode credential must be an independent generated value")
	}
	if !t12aHexToken32.MatchString(up) {
		t.Fatalf("generated opencode credential is not 32-char hex (len=%d)", len(up))
	}
	tok, _ := t12aReadTokenFile(t, srv.DaemonInstanceID())
	if tok != authTokAlpha {
		t.Fatal("the per-process client file must hold ONLY the client token")
	}
	if strings.Contains(up, tok) || strings.Contains(tok, up) {
		t.Fatal("client and upstream credentials must be unrelated")
	}
	if srv.instanceMgr.AuthToken != up {
		t.Fatal("the instance manager's upstream credential must be the resolved opencode token")
	}
	h := srv.withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, remoteRequest(http.MethodGet, "/test", up))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the opencode upstream credential passed a client gate: got %d, want 401", rec.Code)
	}
	// Explicit --opencode-auth is used verbatim (still never a client gate).
	srv2 := t12aNew(t, Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: authTokAlpha, ClientAuthTokenSet: true, OpencodeAuthToken: authTokFlag})
	if srv2.opencodeAuthToken != authTokFlag {
		t.Fatal("explicit --opencode-auth must be taken verbatim")
	}
	tok2, _ := t12aReadTokenFile(t, srv2.DaemonInstanceID())
	if tok2 != authTokAlpha {
		t.Fatal("an explicit opencode credential must never leak into the client token file")
	}
}
