package app

// t12b_shutdown_test.go — direct tests for the graceful Shutdown contract
// (PLAN §2.1 第 6/7 条, §6.B 第 2 条, §7.1 行「关闭清理顺序」; TASK T12b/T31):
//
//   1. New→Shutdown without Start removes ONLY this daemon's own token file;
//      another daemon's file and the legacy global auth.json stay byte-identical
//      with unchanged mtime, and a second Shutdown repeats nothing.
//   2. A clean shutdown with ESTABLISHED long streams (log SSE, /__opencode/
//      proxy stream) returns far below the 5-second ordinary-request bound,
//      ends the streams, deletes the file, and leaves no loader user behind —
//      no tick, no gate call, and no new connection is even accepted.
//   3. An ORDINARY in-flight request inside the grace is waited for; one that
//      outruns the grace keeps the 0600 file, logs a token-free warning, and is
//      refused afterwards. The production bound is MEASURED at ~5 s.
//   4. A Portal shutdown error, an HTTP shutdown timeout and a failing remove
//      all retain the file with a warning instead of manufacturing 503s.
//   5. A failed Start rolls the poller back and removes this daemon's own file.
//
// Fixtures use synthetic tokens and the package-pinned temp process-auth root
// (TestMain in t12a_process_auth_test.go); t12bNewServer also redirects
// HOME/XDG_CONFIG_HOME to a temp dir so os.UserConfigDir()-derived project data
// dirs stay off the real user config dir. Failure reports print lengths or
// abbreviations, never token values (AGENTS.md §9).
//
// The servers that need a stream to shut down against are assembled the way
// Start() assembles them — the production mux from registerAPIs, the production
// middleware chain, a real http.Server on a real 127.0.0.1 listener, the real
// poller over this daemon's real per-process file — and then run the PRODUCTION
// Shutdown. Only the kind behind the instance and the opencode upstream are
// test fakes: that is what keeps a long connection observable without spawning
// a PTY or an upstream process (AGENTS.md §4/§8).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"myworktree/internal/authn"
	"myworktree/internal/config"
	"myworktree/internal/framework"
	"myworktree/internal/instance/opencode_web"
	"myworktree/internal/portal"
	"myworktree/internal/store"
)

// t12bWarnRetained is the fixed marker of the retention warning, written as a
// LITERAL: dropping the warning, or rewriting it so it no longer states that the
// file is retained, breaks this file.
const t12bWarnRetained = "per-process token file is RETAINED"

// t12bForeignDaemonID is another daemon's file: a valid 64-hex name in the SAME
// auth/ directory, so "only deletes its own file" is a fact about the delete.
const t12bForeignDaemonID = "0f1e2d3c4b5a69780f1e2d3c4b5a69780f1e2d3c4b5a69780f1e2d3c4b5a6978"

const t12bClientToken = "t12b-synthetic-client-token"
const t12bForeignToken = "foreign-token-do-not-touch"
const t12bLegacyCanary = "legacy-global-canary-9e2f"

// ---------------------------------------------------------------------------
// fixtures
// ---------------------------------------------------------------------------

// t12bSeedNeighbours writes another daemon's token file and a legacy global
// auth.json canary, returning their paths.
func t12bSeedNeighbours(t *testing.T) (foreign, legacy string) {
	t.Helper()
	if err := config.SaveProcessAuth(t12bForeignDaemonID, t12bForeignToken); err != nil {
		t.Fatalf("seed foreign daemon token file: %v", err)
	}
	foreign = processAuthPathOfTest(t, t12bForeignDaemonID)
	legacy = t.TempDir() + "/auth.json"
	if err := os.WriteFile(legacy, []byte(`{"auth_token":"`+t12bLegacyCanary+`"}`), 0o600); err != nil {
		t.Fatalf("seed legacy auth.json: %v", err)
	}
	return foreign, legacy
}

type t12bSnap struct {
	size int64
	mod  time.Time
	body string
}

func t12bSnapshot(t *testing.T, path string) t12bSnap {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat neighbour file: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read neighbour file: %v", err)
	}
	return t12bSnap{size: info.Size(), mod: info.ModTime(), body: string(raw)}
}

// t12bAssertSame pins that a file this daemon does not own is byte-identical,
// same size and same mtime — the only mtime rule that matters, since a rewrite
// (even of identical bytes) would move it.
func t12bAssertSame(t *testing.T, before, after t12bSnap, label string) {
	t.Helper()
	if before.body != after.body || before.size != after.size || !before.mod.Equal(after.mod) {
		t.Fatalf("%s changed during shutdown (size %d→%d, mtime %v→%v)", label, before.size, after.size, before.mod, after.mod)
	}
}

// t12bNewServer is the production entry point with a recording logger.
func t12bNewServer(t *testing.T, cfg Config) (*Server, *lockedLogBuffer) {
	t.Helper()
	// os.UserConfigDir() reads HOME on darwin (ignoring XDG_CONFIG_HOME), while
	// TestMain pins only token paths; isolate HOME/XDG_* before New/Start so
	// dataDir (state.json/server.json) never lands in the real config root.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg-config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))
	base, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("UserConfigDir: %v", err)
	}
	if !strings.HasPrefix(base, home+string(os.PathSeparator)) {
		t.Fatalf("user config dir %q is outside temp HOME %q", base, home)
	}
	out := &lockedLogBuffer{}
	srv, err := New(cfg, log.New(out, "", 0))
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
	return srv, out
}

func t12bFileExists(t *testing.T, daemonID string) bool {
	t.Helper()
	_, err := os.Lstat(processAuthPathOfTest(t, daemonID))
	return err == nil
}

// t12bHarness is an assembled-but-production-shaped daemon: real per-process
// token file, real poller, real mux from registerAPIs behind the real withAuth
// chain, real http.Server and listener, and a counting loader so "no loader user
// survives the delete" is an observed number rather than an inference.
type t12bHarness struct {
	srv         *Server
	out         *lockedLogBuffer
	id          string
	mgr         *framework.Manager
	fs          store.FileStore
	loaderCalls *atomic.Int64
	port        int
}

func t12bAssembledServer(t *testing.T, kinds ...framework.Kind) *t12bHarness {
	t.Helper()
	id, err := newDaemonInstanceID()
	if err != nil {
		t.Fatalf("mint daemon id: %v", err)
	}
	if err := config.SaveProcessAuth(id, t12bClientToken); err != nil {
		t.Fatalf("seed per-process token: %v", err)
	}

	reg := framework.NewRegistry()
	for _, k := range kinds {
		reg.Register(k)
	}
	dataDir := t.TempDir()
	fs := store.FileStore{Path: filepath.Join(dataDir, "state.json")}
	if err := fs.Save(store.State{
		Worktrees: []store.ManagedWorktree{{ID: "wt1", Name: "wt1", Path: t.TempDir()}},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	m := framework.NewManager(reg, fs, log.New(io.Discard, "", 0))
	m.DataDir = dataDir
	m.Root = dataDir

	out := &lockedLogBuffer{}
	srv := &Server{
		instanceMgr:          m,
		logger:               log.New(out, "", 0),
		mux:                  http.NewServeMux(),
		daemonID:             id,
		dataDir:              dataDir,
		ocScope:              opencode_web.NewScopeTracker(),
		opencodeAuthToken:    "t12b-synthetic-upstream-token",
		processAuthFileReady: true,
		authRev:              authn.New(),
		authPollInterval:     20 * time.Millisecond,
	}
	var loaderCalls atomic.Int64
	srv.authLoader = func() (string, error) {
		loaderCalls.Add(1)
		return config.LoadProcessAuth(id)
	}
	if res := srv.authInitialize(); !res.OK {
		t.Fatalf("baseline auth initialise: ok=%v", res.OK)
	}
	if err := srv.startAuthPoller(); err != nil {
		t.Fatalf("startAuthPoller: %v", err)
	}
	srv.registerAPIs(srv.mux)

	// Same handler chain Start() mounts, so the gate is the production one.
	srv.httpSrv = &http.Server{Handler: srv.withAuth(srv.mux)}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv.ln = ln
	go func() { _ = srv.httpSrv.Serve(ln) }()
	h := &t12bHarness{srv: srv, out: out, id: id, mgr: m, fs: fs, loaderCalls: &loaderCalls,
		port: ln.Addr().(*net.TCPAddr).Port}
	// Idempotent, so the tests that shut the daemon down deliberately are
	// unaffected and a failing assertion still leaves no listener or poller.
	t.Cleanup(srv.Shutdown)
	return h
}

// t12bStartProxyUpstream runs a fake opencode upstream that streams forever and
// registers a matching opencode-web instance in this Server's own store, so the
// production /__opencode/ mount has a real upstream to hold open.
func t12bStartProxyUpstream(t *testing.T, m *framework.Manager, fs store.FileStore) int {
	t.Helper()
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("upstream listen: %v", err)
	}
	port := upLn.Addr().(*net.TCPAddr).Port
	up := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for {
			if _, err := io.WriteString(w, ": upstream-ping\n\n"); err != nil {
				return
			}
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	})}
	go func() { _ = up.Serve(upLn) }()
	t.Cleanup(func() { _ = up.Close() })

	blob, err := json.Marshal(map[string]string{"host": "127.0.0.1", "port": fmt.Sprint(port)})
	if err != nil {
		t.Fatalf("encode kind blob: %v", err)
	}
	st, err := fs.Load()
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	st.Instances = append(st.Instances, store.ManagedInstance{
		ID: "t12b-oc1", WorktreeID: "wt1", Name: "t12b-oc1", Kind: "opencode-web",
		Status: "running", KindBlob: blob,
	})
	if err := fs.Save(st); err != nil {
		t.Fatalf("seed opencode-web instance: %v", err)
	}
	// The proxy resolves this instance through the Manager, so prove it is
	// visible there before opening a stream against it.
	if got, err := m.Get("t12b-oc1"); err != nil || got.Kind != "opencode-web" {
		t.Fatalf("seeded opencode-web instance not visible to the Manager: %v", err)
	}
	return port
}

// t12bOpenStream opens a live stream and waits for its first line, proving the
// connection is ESTABLISHED before Shutdown is asked to stop the daemon.
func t12bOpenStream(t *testing.T, url string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", resp.StatusCode)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("first frame of stream: %v", err)
	}
	if line == "" {
		t.Fatal("stream produced an empty first frame")
	}
	return resp
}

// t12bDrain ends a stream body: "eof:…" once the peer finished, "read-error:…"
// if it errored, "stalled" if neither happened within the bound. A proxy stream
// torn down mid-stream ends as "unexpected EOF" (the upstream response had no
// terminator to close cleanly); what the contract cares about is that it ENDS.
func t12bDrain(resp *http.Response, bound time.Duration) string {
	type res struct{ s string }
	ch := make(chan res, 1)
	go func() {
		br := bufio.NewReader(resp.Body)
		var sb strings.Builder
		for {
			line, err := br.ReadString('\n')
			sb.WriteString(line)
			if err != nil {
				if errors.Is(err, io.EOF) {
					ch <- res{"eof:" + sb.String()}
				} else {
					ch <- res{"read-error:" + err.Error()}
				}
				return
			}
		}
	}()
	select {
	case r := <-ch:
		return r.s
	case <-time.After(bound):
		return "stalled"
	}
}

func t12bAbbrev(s string) string {
	s = strings.ReplaceAll(s, "\n", " | ")
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

// t12bRefused reports whether a fresh connection to this port is refused —
// the observable form of "no new request can reach the gate".
func t12bRefused(t *testing.T, port int) bool {
	t.Helper()
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	if err != nil {
		return true
	}
	_ = conn.Close()
	return false
}

// ---------------------------------------------------------------------------
// 1. New → Shutdown, never started
// ---------------------------------------------------------------------------

func TestT12bShutdownWithoutStartRemovesOwnFileOnly(t *testing.T) {
	foreign, legacy := t12bSeedNeighbours(t)
	beforeForeign := t12bSnapshot(t, foreign)
	beforeLegacy := t12bSnapshot(t, legacy)

	srv, out := t12bNewServer(t, Config{ListenAddr: "127.0.0.1:0"})
	id := srv.DaemonInstanceID()
	if !t12bFileExists(t, id) {
		t.Fatal("New() must have created this daemon's own token file")
	}
	if srv.authPollerRunning() {
		t.Fatal("New() alone must not run the poller")
	}

	srv.Shutdown()
	if t12bFileExists(t, id) {
		t.Fatal("Shutdown of a never-started Server must remove this daemon's own token file")
	}
	t12bAssertSame(t, beforeForeign, t12bSnapshot(t, foreign), "another daemon's token file")
	t12bAssertSame(t, beforeLegacy, t12bSnapshot(t, legacy), "legacy global auth.json")
	if got := out.String(); strings.Contains(got, "warning") {
		t.Fatalf("a clean shutdown must warn about nothing, got: %s", t12bAbbrev(got))
	}
	if srv.shutdownErr != nil || !srv.shutdownTokenRemoved {
		t.Fatalf("recorded outcome must be clean+removed: err=%v removed=%v", srv.shutdownErr, srv.shutdownTokenRemoved)
	}

	// A second Shutdown repeats nothing: no warning, no remove, no panic.
	srv.Shutdown()
	if got := out.String(); strings.Contains(got, "warning") {
		t.Fatalf("the second Shutdown must warn about nothing, got: %s", t12bAbbrev(got))
	}
	if !srv.shutdownTokenRemoved {
		t.Fatal("a second Shutdown must not undo the recorded outcome")
	}
}

// ---------------------------------------------------------------------------
// 2. live long streams do not gate the delete
// ---------------------------------------------------------------------------

func TestT12bShutdownDoesNotWaitForEstablishedLongStreams(t *testing.T) {
	srv := t12bAssembledServer(t, &sseAuthKind{})
	kindID := startKindInstance(t, srv.mgr, "sse-auth")
	t12bStartProxyUpstream(t, srv.mgr, srv.fs)
	base := fmt.Sprintf("http://127.0.0.1:%d", srv.port)

	sse := t12bOpenStream(t, base+"/api/instances/log/stream?id="+kindID)
	proxy := t12bOpenStream(t, base+"/__opencode/t12b-oc1/api/events")

	before := srv.loaderCalls.Load()
	if before == 0 {
		t.Fatal("the poller must have loaded the per-process token by now")
	}

	t0 := time.Now()
	srv.srv.Shutdown()
	elapsed := time.Since(t0)

	if elapsed >= 2*time.Second {
		t.Fatalf("Shutdown waited %v for established long streams; the 5 s bound belongs to ORDINARY requests", elapsed)
	}
	if got := t12bDrain(sse, 3*time.Second); !strings.HasPrefix(got, "eof:") {
		t.Fatalf("log SSE stream did not end on shutdown: %s", t12bAbbrev(got))
	} else if strings.Contains(got, "auth_expired") {
		t.Fatal("a shutdown exit must not be dressed up as an authentication revocation frame")
	}
	// The proxy stream ends abruptly by construction (the abort cancels an
	// upstream response that has no terminator), so "ended" is the contract —
	// anything but a stalled, still-open stream.
	if got := t12bDrain(proxy, 3*time.Second); got == "stalled" {
		t.Fatalf("opencode proxy stream did not end on shutdown: %s", t12bAbbrev(got))
	}
	if t12bFileExists(t, srv.id) {
		t.Fatal("a clean shutdown must remove this daemon's own token file")
	}
	if srv.srv.shutdownErr != nil || !srv.srv.shutdownTokenRemoved {
		t.Fatalf("recorded outcome must be clean+removed: err=%v removed=%v", srv.srv.shutdownErr, srv.srv.shutdownTokenRemoved)
	}
	if srv.srv.authPollerRunning() {
		t.Fatal("Shutdown must stop and join the poller")
	}
	// No loader user survives the delete: no tick, no gate call any more.
	after := srv.loaderCalls.Load()
	time.Sleep(5 * srv.srv.authPollInterval)
	if got := srv.loaderCalls.Load(); got != after {
		t.Fatalf("loader calls after Shutdown: %d → %d, want unchanged", after, got)
	}
	if !t12bRefused(t, srv.port) {
		t.Fatal("a new connection must be refused after Shutdown (the delete must not manufacture a 503 path)")
	}
	if got := srv.out.String(); strings.Contains(got, "warning") {
		t.Fatalf("a clean shutdown must warn about nothing, got: %s", t12bAbbrev(got))
	}
}

// ---------------------------------------------------------------------------
// 3. ordinary in-flight requests
// ---------------------------------------------------------------------------

// t12bBlockingRoute registers a route that signals when the handler has begun
// and returns only when the returned release func is called.
func t12bBlockingRoute(mux *http.ServeMux, path string) (<-chan struct{}, func()) {
	started := make(chan struct{})
	var once sync.Once
	release := make(chan struct{})
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	})
	return started, func() { once.Do(func() { close(release) }) }
}

func TestT12bOrdinaryRequestInsideGraceIsWaitedFor(t *testing.T) {
	h := t12bAssembledServer(t)
	started, release := t12bBlockingRoute(h.srv.mux, "/t12b-inflight")
	base := fmt.Sprintf("http://127.0.0.1:%d", h.port)

	code := make(chan int, 1)
	go func() {
		resp, err := http.Post(base+"/t12b-inflight", "text/plain", nil)
		if err != nil {
			code <- 0
			return
		}
		code <- resp.StatusCode
	}()
	<-started

	done := make(chan time.Duration, 1)
	go func() {
		t0 := time.Now()
		h.srv.Shutdown()
		done <- time.Since(t0)
	}()

	// Mid-flight: the grace is still open, so the file must still be there.
	time.Sleep(300 * time.Millisecond)
	if !t12bFileExists(t, h.id) {
		t.Fatal("the token file must survive while an ordinary request is still in flight")
	}
	select {
	case d := <-done:
		t.Fatalf("Shutdown returned after only %v while an ordinary request was still running", d)
	default:
	}

	release()
	elapsed := <-done
	if got := <-code; got != http.StatusOK {
		t.Fatalf("the in-flight request must complete normally, got status %d", got)
	}
	if elapsed < 300*time.Millisecond {
		t.Fatalf("Shutdown did not wait for the in-flight request (elapsed %v)", elapsed)
	}
	if t12bFileExists(t, h.id) {
		t.Fatal("once the in-flight request completed, the clean shutdown must remove the file")
	}
	if h.srv.shutdownErr != nil {
		t.Fatalf("a completed in-flight request is a clean shutdown, got err=%v", h.srv.shutdownErr)
	}
}

func TestT12bOrdinaryRequestOverGraceKeepsFileAndWarns(t *testing.T) {
	h := t12bAssembledServer(t)
	// A per-Server grace shortens ONLY this test; the production 5 s default is
	// measured separately by TestT12bDefaultGraceIsFiveSeconds.
	h.srv.httpShutdownGrace = 200 * time.Millisecond
	started, release := t12bBlockingRoute(h.srv.mux, "/t12b-stalled")
	defer release()

	go func() {
		_, _ = http.Post(fmt.Sprintf("http://127.0.0.1:%d/t12b-stalled", h.port), "text/plain", nil)
	}()
	<-started

	t0 := time.Now()
	h.srv.Shutdown()
	elapsed := time.Since(t0)

	if elapsed > 2*time.Second {
		t.Fatalf("the grace bound is not honoured: Shutdown took %v", elapsed)
	}
	if !t12bFileExists(t, h.id) {
		t.Fatal("an ordinary request that outran the grace must keep the 0600 file")
	}
	if h.srv.shutdownErr == nil || h.srv.shutdownTokenRemoved {
		t.Fatalf("the timeout must be recorded as a failure with no delete: err=%v removed=%v", h.srv.shutdownErr, h.srv.shutdownTokenRemoved)
	}
	if !errors.Is(h.srv.shutdownErr, context.DeadlineExceeded) {
		t.Fatalf("the recorded shutdown error must be the grace timeout, got %v", h.srv.shutdownErr)
	}
	logged := h.out.String()
	if !strings.Contains(logged, t12bWarnRetained) {
		t.Fatalf("the retention warning is missing from the log: %s", t12bAbbrev(logged))
	}
	t12bAssertWarningIsClean(t, logged)
	if !t12bRefused(t, h.port) {
		t.Fatal("new requests must be refused after a timed-out Shutdown")
	}
}

func TestT12bDefaultGraceIsFiveSeconds(t *testing.T) {
	// The production bound, MEASURED through the real httpSrv.Shutdown: no test
	// seam is set, so the constant is the one under test (T20 lesson: never
	// compare a constant against itself).
	h := t12bAssembledServer(t)
	started, release := t12bBlockingRoute(h.srv.mux, "/t12b-stalled-default")
	defer release()
	go func() {
		_, _ = http.Post(fmt.Sprintf("http://127.0.0.1:%d/t12b-stalled-default", h.port), "text/plain", nil)
	}()
	<-started

	t0 := time.Now()
	h.srv.Shutdown()
	elapsed := time.Since(t0)

	if elapsed < 4500*time.Millisecond || elapsed > 8*time.Second {
		t.Fatalf("the ordinary-request grace must be ~5 s, measured %v", elapsed)
	}
	if !t12bFileExists(t, h.id) {
		t.Fatal("the default-grace timeout must retain the 0600 file")
	}
	logged := h.out.String()
	if !strings.Contains(logged, t12bWarnRetained) {
		t.Fatalf("the retention warning is missing from the log: %s", t12bAbbrev(logged))
	}
	t12bAssertWarningIsClean(t, logged)
}

// t12bAssertWarningIsClean checks the §9 shape of every shutdown warning: no
// token value, no resolved path of this test's fixtures, no account name.
func t12bAssertWarningIsClean(t *testing.T, logged string) {
	t.Helper()
	for _, banned := range []string{t12bClientToken, t12bForeignToken, t12bLegacyCanary, t12bForeignDaemonID} {
		if strings.Contains(logged, banned) {
			t.Fatalf("shutdown log leaked a credential/identity fragment")
		}
	}
	if strings.Contains(logged, t12bHomeFragment(t)) {
		t.Fatalf("shutdown log printed a resolved local path: %s", t12bAbbrev(logged))
	}
}

// t12bHomeFragment is the most likely accidental path fragment (the config dir
// the token files live under, and the user's home).
func t12bHomeFragment(t *testing.T) string {
	t.Helper()
	base, err := os.UserConfigDir()
	if err != nil {
		return "\x00no-config-dir\x00"
	}
	return base
}

// ---------------------------------------------------------------------------
// 4. error paths keep the file
// ---------------------------------------------------------------------------

func TestT12bPortalStopErrorKeepsFileAndWarns(t *testing.T) {
	h := t12bAssembledServer(t)
	pcfg := portal.Config{
		PortalPort:  freeTCPPortForTest(t),
		InstanceID:  h.id,
		RegistryDir: t.TempDir(),
		DataDir:     h.srv.dataDir,
		RepoName:    "t12b",
	}
	p, err := portal.New(pcfg)
	if err != nil {
		t.Fatalf("portal.New: %v", err)
	}
	if err := p.Start(); err != nil {
		t.Fatalf("portal.Start: %v", err)
	}
	h.srv.portal = p
	// The seam only ADDS an error on top of the real Stop, so the Portal really
	// is stopped and the daemon still sees its failure.
	h.srv.portalStopFn = func() error {
		if err := p.Stop(); err != nil {
			return err
		}
		return errors.New("injected portal shutdown failure")
	}

	h.srv.Shutdown()
	if !t12bFileExists(t, h.id) {
		t.Fatal("a Portal shutdown error must keep this daemon's token file")
	}
	if h.srv.shutdownErr == nil || h.srv.shutdownTokenRemoved {
		t.Fatalf("the Portal error must be recorded with no delete: err=%v removed=%v", h.srv.shutdownErr, h.srv.shutdownTokenRemoved)
	}
	logged := h.out.String()
	if !strings.Contains(logged, t12bWarnRetained) {
		t.Fatalf("the retention warning is missing from the log: %s", t12bAbbrev(logged))
	}
	t12bAssertWarningIsClean(t, logged)
	// The poller and the listener are still gone: retaining the file must not
	// turn into "keep serving".
	if h.srv.authPollerRunning() || !t12bRefused(t, h.port) {
		t.Fatal("retaining the token file must not keep the poller or the listener alive")
	}
}

func TestT12bFailedRemoveWarnsAndKeepsFile(t *testing.T) {
	// A read-only auth/ directory makes the own-file remove fail. The store base
	// is redirected to this test's own temp root, so no other test's directory
	// is touched and the real config dir is never read (AGENTS.md §8).
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "myworktree", "auth"), 0o700); err != nil {
		t.Fatalf("seed auth dir: %v", err)
	}
	restore := config.SetProcessAuthConfigDirForTest(func() (string, error) { return base, nil })
	defer restore()

	id, err := newDaemonInstanceID()
	if err != nil {
		t.Fatalf("mint daemon id: %v", err)
	}
	if err := config.SaveProcessAuth(id, t12bClientToken); err != nil {
		t.Fatalf("seed own token file: %v", err)
	}
	if err := os.Chmod(filepath.Join(base, "myworktree", "auth"), 0o500); err != nil {
		t.Fatalf("make the auth dir read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(base, "myworktree", "auth"), 0o700) })

	out := &lockedLogBuffer{}
	srv := &Server{logger: log.New(out, "", 0), daemonID: id, processAuthFileReady: true}
	srv.Shutdown()

	if !t12bFileExistsIn(t, base, id) {
		t.Fatal("a failed remove must leave the file in place (it never happened)")
	}
	logged := out.String()
	if !strings.Contains(logged, "could not be removed") {
		t.Fatalf("the remove-failure warning is missing: %s", t12bAbbrev(logged))
	}
	if srv.shutdownTokenRemoved {
		t.Fatal("a failed remove must not be recorded as removed")
	}
	t12bAssertWarningIsClean(t, logged)
}

func t12bFileExistsIn(t *testing.T, base, daemonID string) bool {
	t.Helper()
	_, err := os.Lstat(filepath.Join(base, "myworktree", "auth", daemonID+".json"))
	return err == nil
}

// ---------------------------------------------------------------------------
// 5. Start failure
// ---------------------------------------------------------------------------

func TestT12bStartFailureRemovesOwnFileAndRollsBackPoller(t *testing.T) {
	foreign, legacy := t12bSeedNeighbours(t)
	beforeForeign := t12bSnapshot(t, foreign)
	beforeLegacy := t12bSnapshot(t, legacy)

	t.Run("non-loopback with an empty token is refused before binding", func(t *testing.T) {
		srv, out := t12bNewServer(t, Config{
			ListenAddr: "0.0.0.0:0", ClientAuthToken: "", ClientAuthTokenSet: true,
		})
		if _, err := srv.Start(); err == nil {
			srv.Shutdown()
			t.Fatal("Start must refuse a non-loopback listener with an empty token")
		}
		if srv.authPollerRunning() {
			t.Fatal("a refused Start must not leave the poller running")
		}
		if srv.ln != nil {
			t.Fatal("a refused Start must not bind a listener")
		}
		if t12bFileExists(t, srv.DaemonInstanceID()) {
			t.Fatal("a refused Start must remove this daemon's own token file")
		}
		if got := out.String(); strings.Contains(got, "warning") {
			t.Fatalf("a successful cleanup must warn about nothing, got: %s", t12bAbbrev(got))
		}
		// Shutdown after a failed Start is still safe and must not re-delete.
		srv.Shutdown()
		t12bAssertSame(t, beforeForeign, t12bSnapshot(t, foreign), "another daemon's token file")
		t12bAssertSame(t, beforeLegacy, t12bSnapshot(t, legacy), "legacy global auth.json")
	})

	t.Run("a bind failure rolls the poller back and cleans the file", func(t *testing.T) {
		// An unbindable port fails net.Listen with a plain bind error (not
		// EADDRINUSE, which production answers by allocating another port), so
		// this is exactly the "failure between the poller start and the bound
		// listener" shape whose rollback Start guarantees.
		srv, _ := t12bNewServer(t, Config{ListenAddr: "127.0.0.1:99999"})
		if _, err := srv.Start(); err == nil {
			srv.Shutdown()
			t.Fatal("Start must fail when the address cannot be bound")
		}
		if srv.authPollerRunning() {
			t.Fatal("the poller rollback must have joined the poller")
		}
		if t12bFileExists(t, srv.DaemonInstanceID()) {
			t.Fatal("a Start that failed at bind must remove this daemon's own token file")
		}
		t12bAssertSame(t, beforeForeign, t12bSnapshot(t, foreign), "another daemon's token file")
		t12bAssertSame(t, beforeLegacy, t12bSnapshot(t, legacy), "legacy global auth.json")
	})
}

// TestT12bSecondStartFailureKeepsRunningDaemonsFile: a Start that fails on a
// server whose earlier Start succeeded must never delete the token file the
// live listener is authenticating with.
func TestT12bSecondStartFailureKeepsRunningDaemonsFile(t *testing.T) {
	srv, _ := t12bNewServer(t, Config{ListenAddr: "127.0.0.1:0"})
	if _, err := srv.Start(); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	id := srv.DaemonInstanceID()
	if !t12bFileExists(t, id) {
		t.Fatal("a running daemon needs its own token file")
	}
	firstPort := srv.ln.Addr().(*net.TCPAddr).Port

	// Point the SAME server at an unbindable address: this Start fails.
	srv.cfg.ListenAddr = "127.0.0.1:99999"
	if _, err := srv.Start(); err == nil {
		t.Fatal("the second Start must fail when the address cannot be bound")
	}
	if !t12bFileExists(t, id) {
		t.Fatal("a failing second Start must not delete the token file of the running listener")
	}
	// And the live listener is still the one from the first Start.
	if srv.ln.Addr().(*net.TCPAddr).Port != firstPort {
		t.Fatal("the failing Start must not have replaced the live listener")
	}
	srv.Shutdown()
	if t12bFileExists(t, id) {
		t.Fatal("the clean Shutdown of the first Start must still remove the file")
	}
}

// Issue #142 §6: graceful Shutdown must stop opencode-web instances
// too, not only dsh-web. The opencode `serve` child is a plain
// exec.Command with no parent-death link, so without an explicit
// StopAllKind it outlives the daemon as an orphan.
func TestT12bShutdownStopsOpencodeAndDshInstances(t *testing.T) {
	dshKind := &gateStubKind{name: store.KindDsh}
	ocKind := &gateStubKind{name: store.KindOpencode}
	h := t12bAssembledServer(t, dshKind, ocKind)

	dshID := startKindInstance(t, h.mgr, store.KindDsh)
	ocID := startKindInstance(t, h.mgr, store.KindOpencode)

	h.srv.Shutdown()

	if got := dshKind.stops(); got == 0 {
		t.Fatal("Shutdown made no Kind.Stop call for the dsh-web instance")
	}
	if got := ocKind.stops(); got == 0 {
		t.Fatal("Shutdown made no Kind.Stop call for the opencode-web instance")
	}
	for _, id := range []string{dshID, ocID} {
		got, err := h.mgr.Get(id)
		if err != nil {
			t.Fatalf("Get(%s) after Shutdown: %v", id, err)
		}
		if got.Status != framework.StatusStopped.String() {
			t.Fatalf("instance %s status=%q after Shutdown, want stopped", id, got.Status)
		}
	}
}
