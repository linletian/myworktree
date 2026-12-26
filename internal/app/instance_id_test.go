package app

// T28 — the per-process lease audience (PLAN §2.5 第 1/3 条, §4.3.1 第 1 条,
// §5.F 第 1 条, TASK T28): every app.Server mints ONE opaque instance_id in
// New() from crypto/rand, and that single value is the audience main auth, the
// dsh reverse proxy and the Portal mint their `mw_<purpose>_<audience>_lease`
// Cookies for. Two Servers in one process get different IDs; a rebuilt Server
// gets a new one; nothing is read back from server.json; nothing is generated
// lazily on a production path — the only fallback mint lives in this _test.go
// file, which is where TASK T28 puts it.
//
// No credential, PID, hostname or absolute path is written by these tests: the
// logger is io.Discard and the assertions compare shapes, never values that
// identify the machine.

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"myworktree/internal/authn"
	"myworktree/internal/gitx"
	"myworktree/internal/portal"
)

// daemonIDPattern is the shape of the minted audience: 32 crypto/rand bytes
// hex-encoded, i.e. 64 characters from [0-9a-f] — inside authn's
// Cookie-name-safe set and well under its 128-byte cap, so the same string is
// legal in the Cookie name and in the signed lease value.
var daemonIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// testDaemonInstanceID is the package's test-only identity fixture (TASK T28:
// "空配置生成回退只允许测试 fixture 使用"). It mints through the production
// mint so a fixture can never drift in shape from what New() produces, and it
// lives here, in a _test.go file, because no production path may invent an
// identity lazily.
func testDaemonInstanceID(t *testing.T) string {
	t.Helper()
	id, err := newDaemonInstanceID()
	if err != nil {
		t.Fatalf("fixture daemon instance id: %v", err)
	}
	return id
}

// newTestDaemonServer builds a real Server through the production entry point
// without starting any listener, so the audience wiring can be read without
// spawning a daemon (AGENTS.md §4/§8: no long-running processes for a unit
// assertion). Shutdown is registered as cleanup: New() starts the dsh session
// watch, and Shutdown joins it (every component it stops is nil-safe or
// never-started-safe), so a fixture leaves no goroutine behind.
func newTestDaemonServer(t *testing.T) *Server {
	t.Helper()
	srv, err := New(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: "test-token", ClientAuthTokenSet: true}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	t.Cleanup(srv.Shutdown)
	return srv
}

// TestDaemonInstanceIDIsOneAudienceForThreeConsumers is the positive wiring
// test of T28: main (Server.daemonID / DaemonInstanceID), dsh (ProxyConfig
// .DaemonInstanceID, snapshotted into the proxy) and Portal
// (portal.Config.InstanceID via portalConfig) all carry the ONE value this
// process minted, and each subsystem derives its own Cookie name from it.
func TestDaemonInstanceIDIsOneAudienceForThreeConsumers(t *testing.T) {
	srv := newTestDaemonServer(t)

	id := srv.DaemonInstanceID()
	if !daemonIDPattern.MatchString(id) {
		t.Fatalf("daemon instance id %q does not match %s", id, daemonIDPattern)
	}
	if srv.daemonID != id {
		t.Fatal("DaemonInstanceID() is not the Server's own daemonID")
	}
	if again := srv.DaemonInstanceID(); again != id {
		t.Fatal("the audience changed between reads: it is minted once per Server")
	}

	// dsh: the proxy config built by New carries it, and the proxy snapshots
	// that same struct in ProxyStarterFn (proxy.go).
	if got := srv.dshDrv.Proxy.DaemonInstanceID; got != id {
		t.Fatalf("dsh proxy audience = %q, want the daemon audience", got)
	}

	// Portal: the registration identity of the owned Portal is the daemon's
	// audience (no listener is started by portalConfig).
	pcfg, err := srv.portalConfig(54321)
	if err != nil {
		t.Fatalf("portalConfig: %v", err)
	}
	if pcfg.InstanceID != id {
		t.Fatal("portal Config.InstanceID is not the daemon audience")
	}

	// Three purposes, one audience, three Cookie names (§2.5 第 3 条).
	names := map[authn.Purpose]string{}
	for _, purpose := range []authn.Purpose{authn.PurposeMain, authn.PurposeDsh, authn.PurposePortal} {
		name, err := authn.CookieName(purpose, id)
		if err != nil {
			t.Fatalf("authn.CookieName(%s): %v", purpose, err)
		}
		want := "mw_" + string(purpose) + "_" + id + "_lease"
		if name != want {
			t.Fatalf("cookie name for %s = %q, want %q", purpose, name, want)
		}
		if _, dup := names[purpose]; dup {
			t.Fatalf("purpose %s repeated in the table", purpose)
		}
		names[purpose] = name
	}
	if names[authn.PurposeMain] == names[authn.PurposeDsh] ||
		names[authn.PurposeDsh] == names[authn.PurposePortal] ||
		names[authn.PurposeMain] == names[authn.PurposePortal] {
		t.Fatal("main/dsh/portal cookie names must be distinct for one audience")
	}
}

// TestDaemonInstanceIDDiffersPerServerAndRebuild covers the isolation half of
// T28: two Servers in ONE process are two audiences, and a rebuilt Server is a
// third — so every lease minted by the old process or the old Server fails the
// audience check instead of silently working again (§2.5 第 8 条).
func TestDaemonInstanceIDDiffersPerServerAndRebuild(t *testing.T) {
	a := newTestDaemonServer(t)
	b := newTestDaemonServer(t)
	if a.DaemonInstanceID() == b.DaemonInstanceID() {
		t.Fatal("two Servers in one process share an audience")
	}
	if a.dshDrv.Proxy.DaemonInstanceID == b.dshDrv.Proxy.DaemonInstanceID {
		t.Fatal("two Servers handed the same audience to their dsh proxies")
	}

	// "Rebuild" is simply another New() in the same process: the audience is
	// not cached anywhere, so the rebuilt Server is a fresh one.
	rebuilt := newTestDaemonServer(t)
	if rebuilt.DaemonInstanceID() == a.DaemonInstanceID() {
		t.Fatal("a rebuilt Server kept the previous Server's audience")
	}

	// The audience is per-process randomness: it must not be the repo hash,
	// the PID, or anything a stable identifier could be confused with.
	if h := gitx.HashPath(a.root); rebuilt.DaemonInstanceID() == h {
		t.Fatal("the audience is the repo hash; §4.3.1 第 1 条 rejects a stable repo-level ID")
	}
	// F4, the strong form: the audience is NOT the PID, and it is not a
	// derived string of the kind this codebase used to produce — the removed
	// generator was "<pid>-<unixnano>-<hex8>", whose signature is the
	// separators. A plain 64-char hex audience cannot be that shape, so the
	// old substring check ("does the hex contain the decimal PID?") was
	// dropped: it was a probabilistic false alarm rather than a proof — 评审2
	// measured it firing 1.50% per run on a 3-digit PID and 0.093% on a
	// 4-digit one, ~98% only for a 1-digit PID — so small-PID environments
	// could fail this test without anything being wrong.
	if pid := strconv.Itoa(os.Getpid()); rebuilt.DaemonInstanceID() == pid {
		t.Fatal("the audience is the PID")
	}
	if strings.ContainsAny(rebuilt.DaemonInstanceID(), "-%") {
		t.Fatal("the audience carries a derived-format separator; it must be plain hex")
	}

	// server.json's persisted instance_id is a repo-level identifier and is
	// never the audience (read-only check: this test never writes to the real
	// data dir).
	if persisted, ok := persistedServerInstanceIDForTest(t, rebuilt.dataDir); ok {
		for i, srv := range []*Server{a, b, rebuilt} {
			if srv.DaemonInstanceID() == persisted {
				t.Fatalf("server %d presents the persisted server.json instance_id as its audience", i)
			}
		}
	}
}

// persistedServerInstanceIDForTest reads server.json if it exists. It never
// creates or rewrites the file, so the real data dir is untouched.
func persistedServerInstanceIDForTest(t *testing.T, dataDir string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dataDir, "server.json"))
	if err != nil {
		return "", false
	}
	// serverConfig is the production shape of that file.
	var cfg serverConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return "", false
	}
	return cfg.InstanceID, cfg.InstanceID != ""
}

// failingReader is the injected io.Reader that proves the mint is fail-closed.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("injected rand failure") }

// TestDaemonInstanceIDMintIsFailClosed pins the two halves of the mint:
//
//   - a reader that fails yields an error and NO id — New() turns exactly
//     that error into a refused start ("生产缺失 ID 启动失败");
//   - a deterministic reader shows the encoding is plain hex of the full
//     32 bytes, i.e. the whole entropy reaches the audience.
//
// The failure is injected through the reader seam instead of swapping
// crypto/rand's global Reader, which would break the package's parallel tests.
func TestDaemonInstanceIDMintIsFailClosed(t *testing.T) {
	id, err := newDaemonInstanceIDFrom(failingReader{})
	if err == nil {
		t.Fatal("mint succeeded with a failing reader; the entry would start identity-less")
	}
	if id != "" {
		t.Fatal("mint returned an id next to its error")
	}
	if !strings.Contains(err.Error(), "daemon instance id") {
		t.Fatalf("error text = %q, want it to name the daemon instance id", err)
	}
	if strings.ContainsAny(err.Error(), "/\\") || strings.Contains(err.Error(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("error text leaks a path or the PID: %q", err)
	}

	filled := bytes.Repeat([]byte{0xAB}, 32)
	id, err = newDaemonInstanceIDFrom(bytes.NewReader(filled))
	if err != nil {
		t.Fatalf("mint from a healthy reader: %v", err)
	}
	if want := hex.EncodeToString(filled); id != want || len(id) != 64 {
		t.Fatal("the audience is not the full hex-encoded 32 bytes")
	}

	// A short reader is a failure too: io.ReadFull must not accept a truncated
	// 8-byte "id".
	if _, err := newDaemonInstanceIDFrom(bytes.NewReader([]byte("short"))); err == nil {
		t.Fatal("mint accepted a truncated reader")
	}
}

// TestPortalConfigRefusesEmptyAudience covers the Portal seam in isolation:
// portalConfig is the only place Start gets a portal.Config from, and it must
// refuse to hand a nameless identity to portal.New (§2.5 第 11 条).
func TestPortalConfigRefusesEmptyAudience(t *testing.T) {
	bare := &Server{
		cfg:    Config{PortalPort: 12345},
		logger: log.New(io.Discard, "", 0),
		root:   t.TempDir(),
	}
	if _, err := bare.portalConfig(54321); !errors.Is(err, errDaemonInstanceIDMissing) {
		t.Fatalf("portalConfig with an empty audience = %v, want errDaemonInstanceIDMissing", err)
	}

	audience := testDaemonInstanceID(t)
	srv := &Server{
		cfg:      Config{PortalPort: 12345},
		logger:   log.New(io.Discard, "", 0),
		root:     t.TempDir(),
		daemonID: audience,
	}
	pcfg, err := srv.portalConfig(54321)
	if err != nil {
		t.Fatalf("portalConfig: %v", err)
	}
	if pcfg.InstanceID != audience {
		t.Fatal("portal Config.InstanceID is not the daemon audience")
	}
	// portal.New is fail-closed on the same rule, so the two packages cannot
	// disagree about what a valid registration identity is.
	if _, err := portal.New(pcfg); err != nil {
		t.Fatalf("portal.New rejected the daemon audience it was handed: %v", err)
	}
}

// TestNewFailsClosedWhenTheMintFails (F1) is the direct test of the entry
// point's fail-closed branch: New's mint is injected through newServerWithMint,
// so a mint that fails is asserted WITHOUT swapping crypto/rand's global
// Reader (which would break this package's parallel tests).
//
// Two halves:
//   - a failing mint ⇒ (nil, the mint's own error), minted exactly once and
//     before any other construction work, so no half-built Server exists;
//   - a healthy mint ⇒ the minted value is adopted verbatim as the audience
//     and reaches the dsh proxy too, i.e. the seam is not a parallel identity
//     path that production does not use.
func TestNewFailsClosedWhenTheMintFails(t *testing.T) {
	logger := log.New(io.Discard, "", 0)
	mintErr := errors.New("injected mint failure")
	calls := 0
	srv, err := newServerWithMint(Config{ListenAddr: "127.0.0.1:0"}, logger, func() (string, error) {
		calls++
		return "", mintErr
	})
	if !errors.Is(err, mintErr) {
		t.Fatalf("New-with-mint err = %v, want the injected mint error", err)
	}
	if srv != nil {
		t.Fatal("New-with-mint returned a Server next to the mint error")
	}
	if calls != 1 {
		t.Fatalf("mint called %d times, want exactly once", calls)
	}

	// The healthy seam: production New's value shape and the consumers.
	id := testDaemonInstanceID(t)
	ok, err := newServerWithMint(Config{ListenAddr: "127.0.0.1:0"}, logger, func() (string, error) {
		return id, nil
	})
	if err != nil {
		t.Fatalf("New-with-mint (healthy): %v", err)
	}
	t.Cleanup(ok.Shutdown)
	if ok.DaemonInstanceID() != id {
		t.Fatal("the minted value is not the Server's audience")
	}
	if ok.dshDrv.Proxy.DaemonInstanceID != id {
		t.Fatal("the minted value did not reach the dsh proxy")
	}
}

// TestStartRegistersPortalUnderDaemonAudience (F2) is the REAL chain: a real
// Server (New) is really started with PortalPort > 0, and the registration file
// the Portal writes on the registry under the isolated os.UserConfigDir() must
// carry the daemon's own audience. The negative half stops the same way the plan
// requires: with no audience there is no Portal and no registration file, while
// the main listener is not the thing being refused (§2.5 第 11 条).
//
// HOME and XDG_CONFIG_HOME are redirected to temp dirs (HOME is what darwin's
// os.UserConfigDir reads), which isolates BOTH the Portal registry
// (os.UserConfigDir()/myworktree/portal) and the daemon's project data dir
// (userProjectDataDir uses the same base), so no real daemon state, registry
// entry or auth token is read or written (AGENTS.md §8).
func TestStartRegistersPortalUnderDaemonAudience(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	registryDir := filepath.Join(base, "myworktree", "portal")
	if !strings.HasPrefix(registryDir, home+string(os.PathSeparator)) {
		t.Fatalf("registry dir %q is outside temp HOME %q", registryDir, home)
	}

	portalPort := freeTCPPortForTest(t)
	srv, err := New(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: "test-token", ClientAuthTokenSet: true, PortalPort: portalPort}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	if !strings.HasPrefix(srv.dataDir, home+string(os.PathSeparator)) {
		// Reap New()'s only goroutine (dsh session watch) without Shutdown,
		// which could write state to the unexpected dataDir above.
		if srv.dshWatch != nil {
			srv.dshWatch.Stop()
		}
		t.Fatalf("server data dir %q is outside temp HOME %q", srv.dataDir, home)
	}
	t.Cleanup(srv.Shutdown)

	if _, err := srv.Start(); err != nil {
		t.Fatalf("Start(): %v", err)
	}
	if srv.portal == nil {
		t.Fatal("Start() with PortalPort > 0 did not bring the Portal up")
	}

	data, err := os.ReadFile(filepath.Join(registryDir, srv.DaemonInstanceID()+".json"))
	if err != nil {
		t.Fatalf("registration file for the daemon audience: %v", err)
	}
	var reg struct {
		InstanceID string `json:"instance_id"`
	}
	if err := json.Unmarshal(data, &reg); err != nil {
		t.Fatalf("unmarshal registration: %v", err)
	}
	if reg.InstanceID != srv.DaemonInstanceID() {
		t.Fatal("the Portal registered a different identity than its owning daemon")
	}
	if name, err := authn.CookieName(authn.PurposePortal, reg.InstanceID); err != nil || name != "mw_portal_"+srv.DaemonInstanceID()+"_lease" {
		t.Fatalf("portal cookie name = %q (err %v)", name, err)
	}

	// Negative half: a Server with no audience must not bring the Portal up
	// and must not leave a registration behind. The registry already holds the
	// healthy daemon's row from the positive half above, so the assertion is a
	// set comparison around the bare start — plus the explicit rule that no
	// nameless ".json" row is ever written. The main listener is NOT refused:
	// Start still succeeds (§2.5 第 11 条, warn-and-drop shape).
	before, err := os.ReadDir(registryDir)
	if err != nil {
		t.Fatalf("read registry dir: %v", err)
	}
	bare, err := New(Config{ListenAddr: "127.0.0.1:0", ClientAuthToken: "test-token", ClientAuthTokenSet: true, PortalPort: freeTCPPortForTest(t)}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("New() (negative fixture): %v", err)
	}
	t.Cleanup(bare.Shutdown)
	bare.daemonID = "" // test fixture only: simulate the identity-less server
	if _, err := bare.Start(); err != nil {
		t.Fatalf("Start() must still serve the main listener without a Portal: %v", err)
	}
	if bare.portal != nil {
		t.Fatal("Portal started under an empty audience")
	}
	after, err := os.ReadDir(registryDir)
	if err != nil {
		t.Fatalf("read registry dir after the refused start: %v", err)
	}
	if len(after) != len(before) {
		t.Fatalf("the refused Portal wrote %d registry entries where %d existed", len(after), len(before))
	}
	for _, e := range after {
		if e.Name() == ".json" {
			t.Fatal("a nameless registration was written")
		}
	}
}

// freeTCPPortForTest reserves a port by binding and releasing it. The Portal
// binds 0.0.0.0:<port>, so the reservation is made on the wildcard address to
// match, and the tiny reuse window is accepted (a colliding bind simply fails
// the test loudly).
func freeTCPPortForTest(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("reserve a free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("release the reserved port: %v", err)
	}
	return port
}
