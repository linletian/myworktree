// Package opencode_web implements the framework.Kind interface for
// opencode-web instances (the opencode AI coding agent's HTTP /
// browser UI, packaged as a managed background service).
//
// The package is intentionally standalone. It owns:
//
//   - the hardcoded `opencode serve` invocation
//   - env construction (forced OPENCODE_SERVER_PASSWORD = authToken,
//     forced OPENCODE_CLIENT = "myworktree")
//   - stdout scanning for the "listening on http://..." line that
//     signals the upstream port is ready
//   - the reverse proxy at /__opencode/<id>/... that injects Basic
//     auth and the x-opencode-directory=<worktree> header
//   - the periodic JSON health probe (/api/info on v2, /global/health on
//     v1) that surfaces transient failures as StatusUnhealthy
//
// This package does NOT import the pty kind, the framework manager,
// or any other kind. The framework treats this as an opaque Kind
// registered under "opencode-web".
package opencode_web

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"myworktree/internal/framework"
	"myworktree/internal/redact"
)

// Tunables. Same values the pre-refactor manager used.
const (
	healthInterval      = 5 * time.Second
	healthFailThreshold = 3
	healthTimeout       = 3 * time.Second
	scanMaxLineBytes    = 1 << 20 // 1 MiB
	stopGrace           = 5 * time.Second
	reapBound           = 5 * time.Second // bound on the post-SIGKILL wait
	preStartTimeout     = 2 * time.Minute
	readyTimeout        = 60 * time.Second
)

// Driver is the opencode-web kind implementation. Registered with
// framework.Registry under "opencode-web".
type Driver struct{}

// Manifest returns the static KindInfo for the opencode-web kind.
func (Driver) Manifest() framework.KindInfo {
	return framework.KindInfo{
		Name:        "opencode-web",
		Label:       "OpenCode-Web",
		Description: "Opencode AI agent with embedded web UI. Managed by myworktree; command and port are fixed.",
		Interactive: false,
	}
}

// Blob is the kind-private state persisted alongside the instance
// record. Opencode-web needs the listening address, the worktree
// path, and the iframe URL path so the frontend can build the
// reverse-proxy URL.
type Blob struct {
	Host        string `json:"host,omitempty"`
	Port        string `json:"port,omitempty"`
	WorktreeAbs string `json:"worktree_abs,omitempty"`
	IframeURL   string `json:"url_path,omitempty"`
	// Version is the installed opencode CLI version probed at spawn time;
	// VersionSupported reports whether it is within the range the injected
	// hide script targets. Advisory only — the instance still starts either
	// way (WORKTREE-ISOLATION.md §4.7 L1).
	Version          string `json:"version,omitempty"`
	VersionSupported bool   `json:"version_supported,omitempty"`
}

// Handle is the per-instance runtime state owned by the opencode-web
// kind.
type Handle struct {
	cmd       *exec.Cmd
	stdoutR   io.Reader
	cwd       string
	authToken string

	ready  *framework.ReadySignal
	cancel context.CancelFunc
	wg     *sync.WaitGroup

	// exited closes as soon as the serve process has been reaped
	// (F02: before any Publisher report). Final persistence is the
	// framework arbitrator's unique retry owner.
	exited chan struct{}

	mu         sync.Mutex
	host       string
	port       string
	blob       Blob
	instanceID string
	failCount  atomic.Int32

	// healthPath is the health endpoint pinned by the last probe round
	// (issue #159). Empty until the first round. It only drives rounds
	// while the probed version is unknown; a definite 404 on the default
	// /api/info switches it to /global/health exactly once (bounded,
	// sticky — never a second fallback, never two endpoints per round).
	healthPath string

	// publisher set by SetPublishers, called by kind to push state
	// changes back to the framework. atomic.Pointer so SetPublishers
	// (called once after Spawn) and the readers in pumpAndWatch /
	// healthLoop / wait don't race on the bare field.
	publisher atomic.Pointer[framework.Publisher]
	// Cached OS exit fact (F01): wait records it under exitMu before
	// closing exited; SetPublishers/wait claim exactly one
	// MarkExited report for it, whenever the publisher binds.
	exitMu       sync.Mutex
	exitSet      bool
	exitCode     int
	reapErr      error
	exitReported bool
}

func (h *Handle) recordExitFact(code int, err error) {
	h.exitMu.Lock()
	h.exitSet, h.exitCode, h.reapErr = true, code, err
	h.exitMu.Unlock()
}

func (h *Handle) exitFactSnapshot() (int, error, bool) {
	h.exitMu.Lock()
	defer h.exitMu.Unlock()
	return h.exitCode, h.reapErr, h.exitSet
}

// reportExitIfReady claims and performs the single MarkExited for a
// cached exit fact once a Publisher is bound.
func (h *Handle) reportExitIfReady() {
	h.exitMu.Lock()
	if !h.exitSet || h.exitReported {
		h.exitMu.Unlock()
		return
	}
	p := h.loadPublisher()
	if p == nil {
		// Publisher not bound yet: leave unreported for
		// SetPublishers to claim exactly once.
		h.exitMu.Unlock()
		return
	}
	h.exitReported = true
	code := h.exitCode
	h.exitMu.Unlock()
	_ = p.MarkExited(code)
}

// unexpectedReapErr reports a cmd.Wait error that is not a normal
// process exit (*exec.ExitError carries the exit code).
func (h *Handle) unexpectedReapErr() error {
	_, err, ok := h.exitFactSnapshot()
	if !ok || err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return nil
	}
	return err
}

// Spawn launches opencode serve and parses its stdout for the
// listening address.
// NeedsOutputBuffer reports that this kind never captures PTY-style
// output into the framework ring buffer, so Start skips the 16–256 MB
// pre-allocation (framework.BufferConsumer).
func (d Driver) NeedsOutputBuffer() bool { return false }

func (d Driver) Spawn(ctx context.Context, params framework.SpawnParams) (framework.Handle, *framework.ReadySignal, error) {
	// ctx is the startOperation-owned startup context (PLAN §2.1):
	// preStart derives from it. The child itself is started with a
	// plain exec.Command on a separate runCtx so startup cancellation
	// does not implicitly kill a handed-off process — the framework's
	// reclaim owner owns late handles.
	if err := ctx.Err(); err != nil {
		return framework.Handle{}, nil, err
	}
	cmd := exec.Command("opencode", "serve", "--hostname", "127.0.0.1", "--port", "0")
	cmd.Dir = params.WorktreePath
	cmd.Env = buildEnv(params.ExtraEnv, params.AuthToken)

	// Tag preStart runs with the same environment the serve process
	// will get (buildEnv output incl. the forced auth token).
	if strings.TrimSpace(params.PreStart) != "" {
		preCtx, cancel := context.WithTimeout(ctx, preStartTimeout)
		pre := exec.CommandContext(preCtx, "zsh", "-lc", params.PreStart)
		pre.Dir = cmd.Dir
		pre.Env = cmd.Env
		out, err := pre.CombinedOutput()
		cancel()
		if ctx.Err() != nil {
			return framework.Handle{}, nil, ctx.Err()
		}
		if preCtx.Err() == context.DeadlineExceeded {
			return framework.Handle{}, nil, fmt.Errorf("preStart timed out after %s", preStartTimeout)
		}
		if err != nil {
			return framework.Handle{}, nil, fmt.Errorf("preStart failed: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}

	stdoutR, stdoutW := io.Pipe()
	cmd.Stdout = stdoutW
	cmd.Stderr = stdoutW

	if err := cmd.Start(); err != nil {
		stdoutW.Close()
		stdoutR.Close()
		return framework.Handle{}, nil, fmt.Errorf("opencode start: %w", err)
	}

	ready := framework.NewReadySignal()
	runCtx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	wg.Add(3) // pumpAndWatch + healthLoop + wait (probeVersion is fire-and-forget: it exits via runCtx cancel, not the WaitGroup)

	h := &Handle{
		cmd:       cmd,
		stdoutR:   stdoutR,
		cwd:       params.WorktreePath,
		authToken: params.AuthToken,
		ready:     ready,
		cancel:    cancel,
		wg:        wg,
		exited:    make(chan struct{}),
		blob:      Blob{WorktreeAbs: params.WorktreePath},
	}

	go d.pumpAndWatch(runCtx, h, stdoutR)
	go d.healthLoop(runCtx, h)
	go d.wait(runCtx, h)
	go d.probeVersion(runCtx, h)

	return framework.NewHandle("opencode-web", h), ready, nil
}

// AttachInstanceID is called by the framework Manager immediately
// after Spawn, before any HTTP routes are registered. The instance
// ID is needed to build the iframe URL.
func (h *Handle) AttachInstanceID(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.instanceID = id
}

// SetPublishers wires the framework Publisher the kind uses to push
// state transitions. Required because opencode-web's internal
// goroutines (pumpAndWatch, healthLoop, wait) learn about state
// transitions before the Manager's periodic Status() poll would
// notice — pushing inline keeps the state.json consistent.
//
// The Publisher is stored in an atomic.Pointer so the readers
// (pumpAndWatch, healthLoop, wait) don't have to take h.mu on every
// state transition; the data race detector would otherwise flag the
// bare-field read in those hot paths.
// SetPublishers must be called exactly once between Spawn returning and
// any goroutine starting (see framework/kind.go SetPublishers doc). A
// second call is a framework bug — surface it loudly.
func (Driver) SetPublishers(handle framework.Handle, p framework.Publisher) {
	h := mustHandle(handle)
	// atomic.Pointer[T].CompareAndSwap compares the stored *T (here
	// *framework.Publisher), so pass nil for the zero value, not a
	// pointer to a local interface variable.
	if !h.publisher.CompareAndSwap(nil, &p) {
		panic("opencode-web: SetPublishers called twice on the same handle (framework bug)")
	}
	h.AttachInstanceID(p.InstanceID())
	if h.cmd != nil && h.cmd.Process != nil {
		_ = p.SetPID(h.cmd.Process.Pid)
	}
	// F01: pre-binding exit fact reported exactly once, here.
	h.reportExitIfReady()
}

// loadPublisher returns the Publisher (if any) for this handle.
func (h *Handle) loadPublisher() framework.Publisher {
	if p := h.publisher.Load(); p != nil {
		return *p
	}
	return nil
}

// Stop terminates the opencode serve process. graceSeconds is the
// time allowed between SIGTERM and SIGKILL; values <= 0 fall back to
// the package default (stopGrace). The framework passes its
// configured stopGraceSeconds through (see framework.Manager.Stop),
// so a user-configured shorter grace period actually shortens the
// wait — previously this was hardcoded and the parameter was dead.
//
// Stop blocks until the process has been reaped and the kind's final
// MarkExited store write has landed. Returning early (the previous
// behaviour: SIGKILL escalation was fire-and-forget) let the wait
// goroutine's state.json write race with whatever tears the instance
// down next — tests that remove the data dir right after Stop hit
// "directory not empty" on macOS.
func (h *Handle) isExited() bool {
	select {
	case <-h.exited:
		return true
	default:
		return false
	}
}

// Stop terminates the opencode serve process. graceSeconds is the
// time allowed between SIGTERM and SIGKILL; values <= 0 fall back to
// the package default (stopGrace). Re-entrant and duplicate-signal
// safe; signal/reap errors are returned, and the post-SIGKILL wait
// is bounded by reapBound — SIGKILL alone is not proof of reap.
func (d Driver) finishStop(h *Handle, errs []error) error {
	if err := h.unexpectedReapErr(); err != nil {
		errs = append(errs, fmt.Errorf("opencode: reap: %w", err))
	}
	return errors.Join(errs...)
}

func (d Driver) Stop(handle framework.Handle, graceSeconds int) error {
	h := mustHandle(handle)
	if h.cmd == nil || h.cmd.Process == nil || h.isExited() {
		return d.finishStop(h, nil)
	}
	pid := h.cmd.Process.Pid
	grace := time.Duration(graceSeconds) * time.Second
	if grace <= 0 {
		grace = stopGrace
	}
	var errs []error
	if err := terminatePID(pid, syscall.SIGTERM); err != nil {
		errs = append(errs, fmt.Errorf("opencode: SIGTERM pid %d: %w", pid, err))
	}
	select {
	case <-h.exited:
		return d.finishStop(h, errs)
	case <-time.After(grace):
	}
	if err := terminatePID(pid, syscall.SIGKILL); err != nil {
		errs = append(errs, fmt.Errorf("opencode: SIGKILL pid %d: %w", pid, err))
	}
	select {
	case <-h.exited:
		return d.finishStop(h, errs)
	case <-time.After(reapBound):
		return d.finishStop(h, append(errs, fmt.Errorf("opencode: process %d still alive after SIGKILL reap bound %s", pid, reapBound)))
	}
}

// Status reports the opencode-web instance's current state.
func (d Driver) Status(handle framework.Handle) (framework.Status, string) {
	h := mustHandle(handle)
	// Cached exit fact short-circuit; the exit CODE travels via the
	// claimed MarkExited report, not via this plain StatusExited.
	if _, _, ok := h.exitFactSnapshot(); ok {
		h.reportExitIfReady()
		return framework.StatusExited, ""
	}
	if h.cmd == nil || h.cmd.Process == nil {
		return framework.StatusExited, ""
	}
	h.mu.Lock()
	host, port := h.host, h.port
	h.mu.Unlock()
	if host == "" || port == "" {
		return framework.StatusStarting, ""
	}
	if h.failCount.Load() >= int32(healthFailThreshold) {
		// The process is still alive and stoppable; a failed probe is a
		// degraded state, not a terminal one. Reporting Failed here makes
		// runLifecycle drop the only handle to a live process (issue #136:
		// Stop then becomes a 200 no-op and the process leaks).
		return framework.StatusUnhealthy, "opencode health probe failed"
	}
	return framework.StatusRunning, ""
}

// ReadLogs: opencode-web does not buffer stdout for the log endpoint.
func (d Driver) ReadLogs(handle framework.Handle, since int64, maxBytes int64) (string, int64, error) {
	return "", since, nil
}

// KindBlob returns the persisted blob.
func (d Driver) KindBlob(handle framework.Handle) (json.RawMessage, error) {
	h := mustHandle(handle)
	h.mu.Lock()
	defer h.mu.Unlock()
	return json.Marshal(h.blob)
}

// HTTPHint returns the prefix where the proxy should be mounted. The
// opencode-web reverse proxy is registered globally in app.go (one handler
// for ALL instances at /__opencode/), not per-instance here, so this kind
// declares no per-instance HTTP surface and returns "".
func (d Driver) HTTPHint(instanceID string) string {
	return ""
}

// RegisterHTTP is a no-op: the opencode-web reverse proxy is registered
// globally in app.go, so no per-instance routes are wired here.
func (d Driver) RegisterHTTP(mux *http.ServeMux, instanceID string, handle framework.Handle) {}

// --- helpers ---

func buildEnv(tagEnv map[string]string, authToken string) []string {
	seen := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		seen[k] = v
	}
	for k, v := range tagEnv {
		seen[k] = v
	}
	seen["OPENCODE_SERVER_PASSWORD"] = authToken
	seen["OPENCODE_CLIENT"] = "myworktree"
	withLoopbackNoProxy(seen)

	out := make([]string, 0, len(seen))
	for k, v := range seen {
		out = append(out, k+"="+v)
	}
	return out
}

// loopbackNoProxyHosts are the loopback entries myworktree guarantees
// in NO_PROXY/no_proxy for the opencode child process, spelled out
// literally.
//
// Why: opencode embeds the Bun runtime, whose fetch honors
// HTTP(S)_PROXY but does NOT match CIDR ranges in no_proxy (the
// widespread "127.0.0.0/8" entry is ignored). With a LAN proxy
// configured, the in-process plugin SDK calls to the loopback server
// (http://127.0.0.1:<port>) are then routed through the proxy and
// fail (HTTP 502), which surfaces in plugins as hard crashes such as
// "messages.map is not a function" (myworktree issue #75). Explicit
// host entries make every no_proxy matcher bypass loopback.
var loopbackNoProxyHosts = []string{"localhost", "127.0.0.1", "::1"}

// proxyConfigured reports whether any outbound proxy env var is set
// (either letter case), i.e. whether no_proxy matters at all.
func proxyConfigured(seen map[string]string) bool {
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		if seen[k] != "" {
			return true
		}
	}
	return false
}

// withLoopbackNoProxy rewrites the NO_PROXY/no_proxy pair in seen so
// loopback hosts are always listed explicitly. It is a no-op when no
// proxy is configured (nothing to bypass) or when a "*" wildcard
// already covers everything. Existing entries — including CIDR ranges
// such as 127.0.0.0/8 — are preserved; the literal loopback hosts are
// appended alongside them because Bun's matcher ignores CIDR.
func withLoopbackNoProxy(seen map[string]string) {
	if !proxyConfigured(seen) {
		return
	}
	var entries []string
	present := make(map[string]bool)
	collect := func(v string) {
		for _, e := range strings.Split(v, ",") {
			e = strings.TrimSpace(e)
			if e == "" || present[e] {
				continue
			}
			present[e] = true
			entries = append(entries, e)
		}
	}
	collect(seen["NO_PROXY"])
	collect(seen["no_proxy"])
	if present["*"] {
		return
	}
	for _, h := range loopbackNoProxyHosts {
		if !present[h] {
			entries = append(entries, h)
		}
	}
	merged := strings.Join(entries, ",")
	seen["NO_PROXY"] = merged
	seen["no_proxy"] = merged
}

// listeningAddrRe matches the ready line `opencode serve` prints. The
// `opencode ` prefix is OPTIONAL because the upstream output changed:
// <= v2.2 printed "opencode server listening on http://HOST:PORT", while
// opencode v2.4.4 (non-TTY pipe output) prints exactly
// "server listening on http://127.0.0.1:41241\n" (measured 2026-12-13).
// Both are accepted; anything
// else (e.g. a bare "listening on ..." line from another tool) is not —
// do not loosen this to a generic "listening" match.
var listeningAddrRe = regexp.MustCompile(`^(?:opencode )?server listening on http://([^:\s]+):(\d+)`)

func extractListeningAddress(line string) (host, port string, ok bool) {
	clean := stripANSI(line)
	m := listeningAddrRe.FindStringSubmatch(clean)
	if len(m) != 3 {
		return "", "", false
	}
	return m[1], m[2], true
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripANSI(s string) string {
	return strings.TrimSpace(ansiRe.ReplaceAllString(s, ""))
}

func isAPIPath(p string) bool {
	p = strings.TrimRight(p, "/")
	if p == "" {
		p = "/"
	}
	if strings.HasPrefix(p, "/api") || strings.HasPrefix(p, "/global") {
		return true
	}
	switch p {
	case "/", "/doc", "/config", "/session", "/agent", "/command", "/skill",
		"/lsp", "/formatter", "/mcp", "/provider", "/project",
		"/experimental", "/tui", "/vcs", "/path", "/instance",
		"/file", "/find", "/event", "/log", "/auth":
		return true
	}
	return false
}

func basicAuth(user, pass string) string {
	auth := user + ":" + pass
	return base64.StdEncoding.EncodeToString([]byte(auth))
}

func terminatePID(pid int, sig syscall.Signal) error {
	if pid <= 0 {
		return errors.New("invalid pid")
	}
	if err := syscall.Kill(pid, sig); err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	if p, perr := os.FindProcess(pid); perr == nil {
		if err := p.Signal(sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return err
		}
	}
	return nil
}

// --- lifecycle goroutines ---

// probeVersion runs `opencode --version` and records the result (advisory
// only) so the frontend can warn when the installed version is outside the
// range the injected hide script targets. A failed or unparseable probe is
// tolerated (Version stays empty → treated as supported).
func (d Driver) probeVersion(ctx context.Context, h *Handle) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "opencode", "--version").Output()
	if err != nil {
		return
	}
	v, _ := parseVersion(string(out))
	if v == "" {
		return
	}
	h.mu.Lock()
	h.blob.Version = v
	h.blob.VersionSupported = isSupportedVersion(v)
	blob, err := json.Marshal(h.blob)
	h.mu.Unlock()
	if err == nil {
		if p := h.loadPublisher(); p != nil {
			_ = p.UpdateKindBlob(blob)
		}
	}
}

func (d Driver) pumpAndWatch(ctx context.Context, h *Handle, r io.Reader) {
	defer h.wg.Done()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), scanMaxLineBytes)
	for sc.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := redact.Text(sc.Text())

		host, port, ok := extractListeningAddress(line)
		if ok {
			h.mu.Lock()
			h.host = host
			h.port = port
			h.blob.Host = host
			h.blob.Port = port
			if h.instanceID != "" {
				// Full-page embed (WORKTREE-ISOLATION.md §0.4): load the
				// SPA root, not the /:dir/session/:id deep link. The SPA
				// Router matches HomeRoute when the shim strips the proxy
				// prefix; deep-linking a session page has repeatedly failed
				// (blank screen — see DEBUG.md).
				h.blob.IframeURL = "/__opencode/" + h.instanceID + "/"
			}
			// Marshal inside the lock so it never races with probeVersion,
			// which writes h.blob.Version under the same mutex.
			blob, err := json.Marshal(h.blob)
			h.mu.Unlock()
			if err == nil {
				if p := h.loadPublisher(); p != nil {
					_ = p.UpdateKindBlob(blob)
				}
			}
			h.ready.Close()
			if p := h.loadPublisher(); p != nil {
				_ = p.MarkRunning()
			}
			// Drain remaining stdout: the scanner stops reading once we
			// return, and stdoutR is an io.PipeReader (OS pipe under the
			// hood, ~64 KiB on Linux). If the child process keeps writing
			// after we've parsed the listening line, the pipe fills and
			// opencode blocks on its next write(2) — leaving the UI
			// "stuck" with no obvious cause. Discard until EOF / ctx cancel.
			_, _ = io.Copy(io.Discard, r)
			return
		}
	}
}

func (d Driver) healthLoop(ctx context.Context, h *Handle) {
	defer h.wg.Done()
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.mu.Lock()
			host, port := h.host, h.port
			h.mu.Unlock()
			if host == "" || port == "" {
				continue
			}
			// Endpoint selection (issue #159): one endpoint per round,
			// decided by healthProbePath — the probed major version is
			// authoritative, unknown versions default to /api/info with a
			// single bounded switch on a definite 404.
			path, pinnedByMajor := h.healthProbePath()
			res := probeHealth(ctx, host, port, h.authToken, path)
			h.recordHealthProbe(path, pinnedByMajor, res)
			if res == probeOK {
				h.failCount.Store(0)
				continue
			}
			// Keep probing after the threshold: the process is alive and
			// Stop must stay effective. Status() reports Unhealthy while
			// the counter stays at/above the threshold.
			h.failCount.Add(1)
		}
	}
}

func (d Driver) wait(ctx context.Context, h *Handle) {
	defer h.wg.Done()
	waitErr := h.cmd.Wait()
	h.cancel()
	// F02 order: record the OS reap fact, close exited, then report
	// once through the generation-bound Publisher.
	exitCode := -1
	if h.cmd.ProcessState != nil {
		exitCode = h.cmd.ProcessState.ExitCode()
	}
	h.recordExitFact(exitCode, waitErr)
	close(h.exited)
	h.reportExitIfReady()
}

// Health endpoints (issue #159): v2 answers /api/info with JSON, while its
// /global/health falls back to the SPA HTML shell; v1 keeps /global/health.
const (
	healthPathV2 = "/api/info"
	healthPathV1 = "/global/health"
)

// probeResult is the outcome of one health request.
type probeResult uint8

const (
	probeOK probeResult = iota
	probeFail
	// probeNotFound is a definite HTTP 404, reported separately so the
	// caller can apply its bounded unknown-version endpoint fallback.
	probeNotFound
)

// healthProbePath decides which single endpoint the current health round
// probes (issue #159). A known major version from probeVersion is
// authoritative (major >= 2 → /api/info, major == 1 → /global/health).
// While the version is unknown the round uses the endpoint pinned on the
// handle (default /api/info); recordHealthProbe keeps that choice sticky
// so rounds never oscillate or hit both endpoints.
func (h *Handle) healthProbePath() (path string, pinnedByMajor bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if parts, ok := splitVersion(h.blob.Version); ok {
		if parts[0] >= 2 {
			return healthPathV2, true
		}
		return healthPathV1, true
	}
	if h.healthPath != "" {
		return h.healthPath, false
	}
	return healthPathV2, false
}

// recordHealthProbe persists the endpoint used by a round (issue #159).
// While the major version is unknown, a definite 404 on the default
// /api/info pins /global/health — exactly once, because every later
// unknown-version round then probes /global/health and can no longer
// match this switch condition. Once a major version is known it stays
// authoritative and this is just a record of the last endpoint used.
func (h *Handle) recordHealthProbe(path string, pinnedByMajor bool, res probeResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if res == probeNotFound && !pinnedByMajor && path == healthPathV2 {
		h.healthPath = healthPathV1
		return
	}
	h.healthPath = path
}

// probeHealth issues one health request against path. Success requires
// HTTP 2xx AND an expected JSON payload (Content-Type application/json
// with a parseable JSON object body, or — when no such type is declared —
// a body that parses as a JSON object). A 200 text/html SPA fallback is
// never healthy (issue #159); 401/403, 5xx, transport errors/timeouts and
// unexpected payloads all fail. A definite 404 is reported as probeNotFound
// for the caller's bounded fallback.
func probeHealth(ctx context.Context, host, port, authToken, path string) probeResult {
	addr := "http://" + host + ":" + port + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return probeFail
	}
	req.SetBasicAuth("opencode", authToken)
	client := &http.Client{Timeout: healthTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return probeFail
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return probeNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return probeFail
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, scanMaxLineBytes))
	if err != nil {
		return probeFail
	}
	ct := resp.Header.Get("Content-Type")
	if strings.Contains(ct, "text/html") {
		return probeFail
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		// `null` unmarshals into a nil map without error — it is not a
		// JSON object, so it is not healthy.
		return probeFail
	}
	// 2xx, not HTML, and the body parses as a JSON object — healthy. An
	// explicit application/json Content-Type satisfies the plan's first
	// success branch; without it the parsed JSON object above is the
	// accepted fallback (text/html was rejected earlier either way).
	return probeOK
}

func mustHandle(h framework.Handle) *Handle {
	if hh, ok := h.Unwrap().(*Handle); ok {
		return hh
	}
	panic("opencode-web: framework.Handle inner is not *Handle")
}

// init registers the opencode-web kind with the framework registry.
func init() {
	framework.Register(Driver{})
}
