package portal

import (
	"context"
	cryptorand "crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:generate go run gen.go

//go:embed dashboard.html
var DashboardHTML []byte

// === Tailscale serve integration (currently disabled) ===
//
// tailscale serve on macOS + tailscale 1.98 CLI returns success but does not
// actually configure the proxy. tailscale serve status always reports "No serve
// config". The tailscaleServeLoop goroutine and the cleanupStaleTailscaleServe()
// call in claimerLoop are NOT wired into Start/Stop/claimerLoop prod code paths.
//
// All tailscale serve functions below are kept for reference and tests, but are
// not invoked in production. To re-enable when tailscale fixes the issue:
//   1. Restore go p.tailscaleServeLoop() in Start() and bump wg counter +1
//   2. Restore p.cleanupStaleTailscaleServe() after writePortalStatus() in claimerLoop
//   3. Restore p.stopTailscaleServe() in Stop()

var tsStatus = func(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "tailscale", "serve", "status", "--json")
	return cmd.Output()
}

var tsServeAction = func(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, "tailscale", args...)
	return cmd.Run()
}

type Config struct {
	PortalPort   int
	InstancePort int
	Host         string
	// AuthToken is RETAINED FOR COMPATIBILITY ONLY (T50, PLAN §5.C.4 第 1 条,
	// §2.1 显式 -auth 新语义): internal/app's portalConfig still assigns it
	// and the field must keep compiling until that assignment is retired on
	// the app side. NO auth path reads it any more — login (handleAuth),
	// route checks (checkAuthStatus) and the cookie refresh
	// (refreshAuthCookie) answer from the ClientToken bridge below, so
	// neither the startup snapshot nor an explicit -auth can mask the shared
	// auth.json state any more.
	AuthToken string
	// ClientToken is the portal's ONLY client-token source (T50, PLAN §5.C.4
	// 第 1 条, §2.2 第 1/2/4 条): the SAME narrow bridge shape T40 installed
	// for the dsh gate (internal/app.dshClientTokenSource), so ONE app-side
	// helper wires both surfaces to the daemon-wide authn centre's CURRENT
	// in-memory snapshot. The gate performs no file I/O here — freshness comes
	// from the centre's single 1-second poller, which is what makes a token
	// rotated by any process visible on the Portal without a restart, and
	// what removes the startup snapshot the T50 card forbids.
	//
	// The answers map onto the same classification as the main site and the
	// dsh gate (§2.1 状态矩阵):
	//   - nil bridge or loadOK=false — the current token is UNKNOWN: login and
	//     every protected route answer 503, never 401 for a "unknown", and
	//     the last successfully loaded token is deliberately NOT reused to
	//     let anything through (§5.C.4 第 1 条);
	//   - loadOK=true + empty token — fail-closed on every protected route
	//     (401); POST /api/auth keeps its existing "not configured" 400 —
	//     the intentional status difference pinned by its own test (T50 第 2
	//     条); an empty token NEVER means unauthenticated pass-through;
	//   - loadOK=true + non-empty token — exact raw comparison against the
	//     presented credential, identical to the main site (完成证据).
	//
	// The generation field mirrors the T40/R2-F1 bridge verbatim so the same
	// function can be assigned here; the Portal consumes only token and
	// loadOK — it owns no connection ledger and registers nothing (T50 禁止:
	// no long-connection registry).
	ClientToken  func() (token string, gen uint64, loadOK bool)
	RegistryDir  string
	DataDir      string
	RepoName     string
	RepoHash     string
	WorktreePath string
	// InstanceID is the opaque instance_id of the daemon that owns this
	// Portal — the process identity T28 mints in app.New and the lease
	// audience of PLAN §2.5 第 1/3/11 条 and §4.3.1 第 8 条. It is the name
	// of this Portal's registration file, the instance_id the Dashboard
	// shows, and the audience of the holder's `mw_portal_<InstanceID>_lease`
	// Cookie, so the Dashboard entry and the dashboard session name the same
	// process: a Portal that migrated to another daemon has a different ID
	// and must log in again. It is NOT generated here — the owning daemon is
	// the single producer of that identity (§4.3.1 第 1 条: no per-subsystem
	// identity), and an empty value is refused by New rather than invented
	// (a generated fallback would let a Portal register under an audience no
	// main/dsh lease can ever match).
	InstanceID string
}

type Portal struct {
	cfg Config
	// instanceID is cfg.InstanceID verbatim (T28): the owning daemon's opaque
	// audience. New refuses an empty one, so every registration file, every
	// Dashboard row and every portal lease of this holder are named by the
	// same process identity the daemon minted. Nothing here generates or
	// rewrites it — the previous generator baked the PID, a nanosecond
	// timestamp and a random suffix into the ID, which made the Portal's
	// identity a per-subsystem secret no lease audience could agree with;
	// the audience must come from the process that owns the leases.
	instanceID string
	mu         sync.Mutex
	srv        *http.Server
	ln         net.Listener
	done       chan struct{}
	ready      chan struct{}
	wg         sync.WaitGroup
	closeOnce  sync.Once
	readyOnce  sync.Once
	// stoppedTailscaleServe is a one-way latch set when tailscale management
	// is permanently unavailable (binary not installed, JSON parse failures).
	// Once true, tailscale serve management is disabled for the lifetime of this instance.
	stoppedTailscaleServe bool
	// tailscaleServeOK tracks whether tailscale serve is believed to be
	// correctly configured. Once true, the 30s periodic check skips
	// re-evaluation to avoid log spam when status returns empty.
	tailscaleServeOK bool

	csrfState *csrfState
	// startedAt is captured once at construction so heartbeat rewrites of the
	// registration file keep reporting the true process start time instead of
	// the last heartbeat time (issue #131).
	startedAt time.Time
	// heartbeatInterval is the period heartbeatLoop ticks on. It is WRITTEN
	// ONLY in New(), where it is seeded from defaultHeartbeatInterval so
	// production keeps the 60 s cadence. A test may override it on its own
	// instance ONLY before the heartbeat goroutine starts (before Start(), or
	// before it spawns heartbeatLoop itself). The read happens in the CALLER's
	// goroutine — Start() reads this field and hands the value to
	// heartbeatLoop(interval) as a parameter, so the goroutine itself never
	// touches the field and an override that lands after the spawn is not
	// merely unlikely to be observed but structurally invisible, which is what
	// makes the pre-spawn override a knob instead of a race (issue #131).
	heartbeatInterval time.Duration
}

type registration struct {
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid"`
	Port       int    `json:"port"`
	Host       string `json:"host"`
	RepoName   string `json:"repo_name"`
	RepoHash   string `json:"repo_hash"`
	StartedAt  string `json:"started_at"`
	Path       string `json:"path"`
	// HeartbeatAt is stamped by every heartbeat rewrite of the registration
	// file (issue #131). Empty string means a legacy pre-heartbeat file,
	// which cleanup must never delete on TCP/lease grounds.
	HeartbeatAt string `json:"heartbeat_at,omitempty"`
}

// Registration liveness constants (issue #131).
const (
	// defaultHeartbeatInterval is the PRODUCTION default period at which the
	// owner daemon rewrites its own registration file; New() seeds
	// Portal.heartbeatInterval from it. Any accidental deletion by a peer's
	// cleanup self-heals within one interval because writeRegistration()
	// recreates the file whole.
	defaultHeartbeatInterval = 60 * time.Second
	// registrationLease is how long an external registration may go without a
	// heartbeat before a failed TCP probe may delete it. Sized >= 2 *
	// cleanupInterval and >= 10 heartbeat intervals, so GC pauses, clock
	// granularity and transient scheduler stalls cannot expire the lease of a
	// live daemon.
	registrationLease = 10 * time.Minute
	// cleanupInterval is the period at which EVERY daemon sweeps the registry
	// directory for stale foreign registrations (cleanupRegistrationLoop). It is
	// a named constant rather than a literal at the one NewTicker call so the
	// lease floor above and the sweep cadence stay the same fact in one place:
	// the test that pins registrationLease >= 2 sweeps reads this symbol, so
	// retuning the ticker can no longer silently invalidate the lease
	// invariant (issue #131).
	cleanupInterval = 5 * time.Minute
	// tcpProbeTimeout matches the list-side dial timeout in isProcessAlive.
	tcpProbeTimeout = 1 * time.Second
)

// tcpProbe is injectable for tests, mirroring the tsStatus seam above.
var tcpProbe = func(port int, timeout time.Duration) error {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), timeout)
	if err != nil {
		return err
	}
	return conn.Close()
}

type portalStatus struct {
	InstanceID string `json:"instance_id"`
	Port       int    `json:"port"`
	UpdatedAt  string `json:"updated_at"`
}

// errMissingInstanceID is the fail-closed answer of New when the caller does
// not inject the owning daemon's instance_id (T28). A Portal with no audience
// would register a file named ".json", show up on the Dashboard under an empty
// ID and mint an `mw_portal__lease` Cookie that belongs to no process — i.e.
// the exact cross-process ambiguity PLAN §4.3.1 第 8 条 closes. The message is
// static: it echoes no token, no path and no PID.
var errMissingInstanceID = errors.New("portal: instance id is required (inject the owning daemon's instance_id)")

func New(cfg Config) (*Portal, error) {
	// The blank check, not just the empty one: a whitespace ID would pass a
	// `!= ""` test and then fail every authn audience validation, so the
	// caller would get a 500 far from the wiring mistake this guards.
	if strings.TrimSpace(cfg.InstanceID) == "" {
		return nil, errMissingInstanceID
	}
	p := &Portal{
		cfg:        cfg,
		instanceID: cfg.InstanceID,
		done:       make(chan struct{}),
		ready:      make(chan struct{}),
		csrfState:  newCSRFState(),
		startedAt:  time.Now(),
		// The ONLY write of heartbeatInterval outside a pre-Start test
		// override: production always gets defaultHeartbeatInterval.
		heartbeatInterval: defaultHeartbeatInterval,
	}
	return p, nil
}

func (p *Portal) Start() error {
	// Fail-closed on a missing audience even for a hand-assembled Portal
	// (New above is the normal entry and already refuses it): registration,
	// heartbeat and cleanup semantics are unchanged by T28, but none of them
	// may run under an empty instance_id, because an empty one would name a
	// registration file no lease can ever be addressed to.
	if p.instanceID == "" {
		return errMissingInstanceID
	}
	// The registration file is this daemon's only claim on the Dashboard list,
	// so the FIRST write reports its own failure: the heartbeat self-heal that
	// is supposed to recover a vanished registration does not exist yet at this
	// point, so a dropped error here would leave the process running and
	// invisible with nothing in the log to explain it (issue #131).
	if err := p.writeRegistration(); err != nil {
		log.Printf("[portal] warning: initial registration write failed: %v", err)
	}
	p.wg.Add(4)
	go p.claimerLoop()
	go p.csrfState.cleanupLoop(p.done, &p.wg)
	go p.cleanupRegistrationLoop()
	// The interval is read HERE, in the calling goroutine, and passed in as a
	// value: heartbeatLoop never reads Portal state it could race with.
	go p.heartbeatLoop(p.heartbeatInterval)
	return nil
}

func (p *Portal) Stop() {
	p.closeOnce.Do(func() {
		close(p.done)
		p.mu.Lock()
		wasHolder := p.ln != nil
		if p.srv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := p.srv.Shutdown(ctx); err != nil {
				log.Printf("[portal] warning: srv.Shutdown failed: %v", err)
			}
			p.srv = nil
			p.ln = nil
		}
		p.mu.Unlock()
		// stopTailscaleServe() not called here — disabled, see top of file
		//
		// Ordering matters (issue #131): close(done) stays FIRST (moving it
		// later would deadlock — every loop exits through it), and the
		// registration unlink moves AFTER wg.Wait(). The heartbeat goroutine
		// rewrites the file on every tick, so deleting before the writer has
		// exited let a tick land between the delete and the goroutine's exit
		// and resurrect a dead daemon's registration. Waiting first makes the
		// unlink the last write, so it sticks.
		p.wg.Wait()
		p.deleteRegistration(wasHolder)
	})
}

func (p *Portal) isPortalHolder() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ln != nil
}

func (p *Portal) claimerLoop() {
	defer p.wg.Done()

	initialDelay := time.Duration(rand.Intn(5000)) * time.Millisecond

	select {
	case <-time.After(initialDelay):
	case <-p.done:
		return
	}

	failCount := 0

	for {
		select {
		case <-p.done:
			return
		default:
		}

		addr := fmt.Sprintf("%s:%d", p.cfg.Host, p.cfg.PortalPort)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			if failCount == 0 {
				log.Printf("[portal] portal port %d is already in use, waiting for it to become available...", p.cfg.PortalPort)
			}
			failCount++
			backoff := 10*time.Second + time.Duration(rand.Intn(5000))*time.Millisecond
			select {
			case <-time.After(backoff):
				continue
			case <-p.done:
				return
			}
		}

		isTakeover := failCount > 0
		failCount = 0

		p.mu.Lock()
		p.ln = ln
		srv := p.newServer()
		p.srv = srv
		p.mu.Unlock()

		p.readyOnce.Do(func() { close(p.ready) })

		if isTakeover {
			log.Printf("[portal] Took over portal port %d (previous holder exited)", p.cfg.PortalPort)
		}
		p.logAccessBanner()

		p.writePortalStatus()

		err = srv.Serve(ln)
		if err != nil && err != http.ErrServerClosed {
			log.Printf("[portal] HTTP serve exited unexpectedly: %v", err)
		}

		p.mu.Lock()
		p.ln = nil
		p.srv = nil
		p.mu.Unlock()

		select {
		case <-time.After(10*time.Second + time.Duration(rand.Intn(5000))*time.Millisecond):
			continue
		case <-p.done:
			return
		}
	}
}

// logAccessBanner prints the holder banner of the portal server. T50
// removed the plaintext remote access token it used to print (PLAN §4.2.1
// owner 裁定: 彻底移除 token 值输出, and §2.2 第 8 条: the full value AND
// any fragment must never reach a log). A removal, not an equal-length
// placeholder, is the deliberate choice here: a placeholder would still leak
// the token LENGTH, and the whole point of the owner ruling is to drop the
// "copy the token out of the banner" affordance entirely — the line now
// points the operator at auth.json and carries zero token bytes. Banner
// structure is pinned by TestPortalStartupBannerCarriesNoToken, which scans
// both this output and the whole source file for token-printf regressions.
func (p *Portal) logAccessBanner() {
	log.Printf("[portal] Portal dashboard at: http://0.0.0.0:%d/", p.cfg.PortalPort)
	log.Printf("[portal] remote access token: read it from auth.json (value not logged)")
}

func (p *Portal) newServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.handleDashboard)
	mux.HandleFunc("/api/csrf-token", p.handleCSRFToken)
	mux.HandleFunc("/api/auth", p.handleAuth)
	mux.HandleFunc("/api/list", p.withAuth(p.handleList))
	mux.HandleFunc("/api/portal-status", p.handlePortalStatus)
	mux.HandleFunc("/api/logout", p.handleLogout)

	return &http.Server{
		Handler: mux,
	}
}

// withAuth guards a portal route and syncs the credential into the
// HttpOnly mw_token cookie — the portal-side mirror of the daemon's
// withAuth: the address-bar ?token= (portal jump / remote access) is
// accepted AND written to the cookie, so same-origin embeds and any
// future portal route authenticate via the cookie alone. The cookie is
// refreshed on every authenticated request (24h sliding expiration).
// Kept in exactly one place per side so auth tightening cannot drift
// between the daemon and the portal: when one side's token handling
// changes, update the other's withAuth in the same change.
//
// T50 changes only WHAT the credential is verified against and how an
// unavailable state is answered: the verdict comes from checkAuthStatus,
// i.e. the shared authn centre's CURRENT snapshot (§5.C.4 第 1 条) — a
// mismatch is 401, an unknown (nil bridge / failed refresh) is 503 — and
// the refreshed cookie replants the VERIFIED credential itself, never a
// startup snapshot. Route scope, CSRF, logout and the sliding 24h cookie
// semantics are untouched (T50 禁止, lease protocol is T51's domain).
func (p *Portal) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if status := p.checkAuthStatus(r); status != http.StatusOK {
			if status == http.StatusServiceUnavailable {
				http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
			} else {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			}
			return
		}
		p.refreshAuthCookie(w, r)
		next(w, r)
	}
}

func (p *Portal) cleanupRegistrationLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			p.cleanupStaleRegistrations()
		case <-p.done:
			return
		}
	}
}

// registrationWriteLogger turns a stream of heartbeat registration-write
// outcomes into a bounded set of log lines, on a pure counter — no clock, no
// state outside the struct, nothing to wait for — so the rule is testable in a
// single pass (issue #131).
//
// heartbeatLoop owns exactly one of these as a local variable and is its only
// caller, which is why it needs no lock: the counter lives and dies inside one
// goroutine. Attaching it to Portal instead would turn a goroutine-local
// counter into shared mutable state for no gain.
type registrationWriteLogger struct {
	// consecutiveFailures counts failed writes since the last success.
	consecutiveFailures int
	// failureLogged records whether the streak in progress already has a line
	// in the log, so the FIRST failure is reported at once instead of only
	// when the streak reaches its tenth member.
	failureLogged bool
}

// record folds one round's write error into the streak and returns the line to
// log for that round, or "" when the round stays silent:
//
//   - first failure of a streak → report immediately (a daemon that cannot
//     rewrite its registration is the one state that turns into a permanently
//     invisible project, so it must not wait for a threshold);
//   - every 10th consecutive failure after that → report again, so a stall that
//     lasts hours stays visible without emitting one line per tick;
//   - a success that ends a streak → report the recovery WITH the streak
//     length, because "it failed for N ticks" is the fact a diagnosis needs,
//     and then reset the counter;
//   - a success in the steady state → silence. A healthy daemon writes this
//     line never, which is what keeps the warning channel trustworthy.
func (l *registrationWriteLogger) record(err error) string {
	if err == nil {
		if l.consecutiveFailures == 0 {
			return ""
		}
		recovered := l.consecutiveFailures
		l.consecutiveFailures = 0
		l.failureLogged = false
		return fmt.Sprintf("[portal] registration write recovered after %d failed attempts", recovered)
	}
	l.consecutiveFailures++
	if !l.failureLogged || l.consecutiveFailures%10 == 0 {
		l.failureLogged = true
		return fmt.Sprintf("[portal] warning: heartbeat registration write failed: %v", err)
	}
	return ""
}

// heartbeatLoop rewrites this instance's registration file every interval —
// defaultHeartbeatInterval (60 s) in production, a shorter injected value in
// tests (issue #131). The registration file was previously a write-once artifact:
// one false "dead" verdict from a peer's cleanup (a transient TCP probe failure
// while the PID stayed alive) removed it from the Dashboard permanently. With
// the heartbeat, any such accidental removal self-heals within one interval,
// because writeRegistration() recreates the file whole. The self-heal is
// conditional on the owner being alive and its write succeeding — a daemon that
// cannot write does not heal, and that is now the point of the rate-limited
// failure line below: the precondition of the self-heal is the thing that has
// to be visible.
//
// interval is a PARAMETER, read by the caller before the goroutine is spawned,
// so this loop reads no mutable Portal state.
func (p *Portal) heartbeatLoop(interval time.Duration) {
	defer p.wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var writes registrationWriteLogger
	for {
		select {
		case <-ticker.C:
			// The error used to be dropped here, which made "this daemon cannot
			// re-register" indistinguishable from "this daemon never registered"
			// — the exact undiagnosable state issue #131 is about.
			if line := writes.record(p.writeRegistration()); line != "" {
				log.Print(line)
			}
		case <-p.done:
			return
		}
	}
}

func (p *Portal) tailscaleServeLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			p.mu.Lock()
			isHolder := p.ln != nil
			serveOK := p.tailscaleServeOK
			p.mu.Unlock()
			if !isHolder || serveOK {
				continue
			}
			p.ensureTailscaleServe()
		case <-p.done:
			return
		}
	}
}

func (p *Portal) ensureTailscaleServe() {
	status, err := p.getTailscaleServeStatus()
	if err != nil {
		return
	}

	p.repairTailscaleServe(status.currentPort)
}

func (p *Portal) repairTailscaleServe(currentPort int) {
	if currentPort == p.cfg.PortalPort {
		p.mu.Lock()
		p.tailscaleServeOK = true
		p.mu.Unlock()
		return
	}

	if currentPort > 0 {
		log.Printf("[portal] detaching stale tailscale serve at :443 → 127.0.0.1:%d", currentPort)
		p.mu.Lock()
		p.tailscaleServeOK = false
		p.mu.Unlock()
		if err := p.stopTailscaleServe(); err != nil {
			log.Printf("[portal] failed to stop stale tailscale serve: %v", err)
			return
		}
	}

	if err := p.startTailscaleServe(); err != nil {
		log.Printf("[portal] failed to start tailscale serve: %v", err)
	} else {
		p.mu.Lock()
		p.tailscaleServeOK = true
		p.mu.Unlock()
		log.Printf("[portal] tailscale serve started successfully on :443 → 127.0.0.1:%d", p.cfg.PortalPort)
	}
}

type tailscaleStatus struct {
	currentPort int
}

func (p *Portal) getTailscaleServeStatus() (*tailscaleStatus, error) {
	p.mu.Lock()
	if p.stoppedTailscaleServe {
		p.mu.Unlock()
		return nil, fmt.Errorf("tailscale serve management disabled")
	}
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	output, err := tsStatus(ctx)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			log.Printf("[portal] tailscale not installed, skipping tailscale serve management: %v", err)
			p.mu.Lock()
			p.stoppedTailscaleServe = true
			p.mu.Unlock()
		} else if _, ok := err.(*exec.ExitError); ok {
			log.Printf("[portal] tailscale serve status returned non-zero (likely not configured): %v", err)
			return &tailscaleStatus{currentPort: 0}, nil
		} else {
			log.Printf("[portal] tailscale serve status check failed: %v", err)
		}
		return nil, fmt.Errorf("tailscale serve status check failed: %w", err)
	}

	var status struct {
		TCP map[string]string `json:"TCP"`
	}
	if err := json.Unmarshal(output, &status); err != nil {
		log.Printf("[portal] failed to parse tailscale serve status: %v", err)
		p.mu.Lock()
		p.stoppedTailscaleServe = true
		p.mu.Unlock()
		return nil, fmt.Errorf("failed to parse tailscale serve status: %w", err)
	}

	if target, ok := status.TCP[":443"]; ok {
		parts := strings.Split(target, ":")
		if len(parts) >= 2 {
			port, err := strconv.Atoi(parts[len(parts)-1])
			if err != nil {
				log.Printf("[portal] failed to parse tailscale serve port: %v", err)
				p.mu.Lock()
				p.stoppedTailscaleServe = true
				p.mu.Unlock()
				return nil, fmt.Errorf("failed to parse tailscale serve port: %w", err)
			}
			return &tailscaleStatus{currentPort: port}, nil
		}
	}

	return &tailscaleStatus{currentPort: 0}, nil
}

func (p *Portal) startTailscaleServe() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	return tsServeAction(ctx, "serve", "--bg", strconv.Itoa(p.cfg.PortalPort))
}

func (p *Portal) stopTailscaleServe() error {
	p.mu.Lock()
	p.tailscaleServeOK = false
	p.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	return tsServeAction(ctx, "serve", "stop")
}

func (p *Portal) cleanupStaleTailscaleServe() {
	p.ensureTailscaleServe()
}

func (p *Portal) cleanupStaleRegistrations() {
	if p.cfg.RegistryDir == "" {
		return
	}

	entries, err := os.ReadDir(p.cfg.RegistryDir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == "portal.json" {
			continue
		}
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}

		data, err := os.ReadFile(filepath.Join(p.cfg.RegistryDir, entry.Name()))
		if err != nil {
			continue
		}
		var reg registration
		if json.Unmarshal(data, &reg) != nil {
			continue
		}

		if reg.InstanceID == p.instanceID {
			continue
		}

		remove, reason := decideRegistrationCleanup(reg, time.Now())
		if !remove {
			continue
		}

		removeStaleRegistration(filepath.Join(p.cfg.RegistryDir, entry.Name()), reg, reason)
	}
}

// removeStaleRegistration performs one cleanup deletion and makes it visible
// in the daemon log (issue #131). The unlink is attempted FIRST and the log
// line is emitted from its result, so a failure can never be reported as a
// success: an unlogged — or, worse, a falsely logged — removal made the
// "project vanished from the Dashboard" report undiagnosable.
//
// file= is filepath.Base(path) — the directory entry actually touched —
// while instance_id and the rest come from the file's CONTENT, because the
// two can disagree (hand-edited or half-written file) and the diagnosis needs
// both. The auth token is never logged.
//
// Three outcomes, mutually exclusive, and the third one is NOT a failure:
//
//   - unlinked → the success line;
//   - already gone (ENOENT) → its own benign line, NOT the failure channel.
//     Every daemon runs this sweep on the same cadence with a fixed phase
//     offset, so two daemons can race on the same entry and the loser sees
//     ENOENT; the same happens against the owner's own graceful Stop()
//     unlinking its file, and against a hand-run `rm` or an external cleanup
//     tool. All three are the outcome cleanup wanted — the entry is
//     gone — and routing them through the failure line would dilute the
//     failures this function exists to surface (ENOTEMPTY, permissions, a
//     full disk). errors.Is, not ==, because the sentinel arrives wrapped in
//     a *PathError;
//   - any other error → the failure line, with the OS error kept verbatim.
func removeStaleRegistration(path string, reg registration, reason string) {
	err := os.Remove(path)
	if err == nil {
		log.Printf("[portal] cleanup: removed stale registration %s (file=%s pid=%d port=%d repo=%s reason=%s)",
			reg.InstanceID, filepath.Base(path), reg.PID, reg.Port, reg.RepoName, reason)
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("[portal] cleanup: stale registration %s already gone (file=%s reason=%s) — removed by a peer sweep, its own Stop, or manual removal",
			reg.InstanceID, filepath.Base(path), reason)
		return
	}
	log.Printf("[portal] cleanup: failed to remove stale registration %s (file=%s pid=%d port=%d repo=%s reason=%s): %v",
		reg.InstanceID, filepath.Base(path), reg.PID, reg.Port, reg.RepoName, reason, err)
}

// decideRegistrationCleanup is the pure decision matrix cleanupStaleRegistrations
// applies to an EXTERNAL registration file (issue #131). The owner daemon
// rewrites its file with a fresh HeartbeatAt every heartbeat interval
// (defaultHeartbeatInterval = 60 s in production), so:
//
//  1. PID not alive                        → remove, reason "pid-exited"
//  2. PID alive, legacy/missing heartbeat → keep (no TCP-based deletion
//     during the upgrade-coexistence window; the owner upgrades the file on
//     its next restart)
//  3. PID alive, heartbeat fresh          → keep REGARDLESS of TCP result
//     (this is the exact issue #131 regression: a transient TCP probe failure
//     must never delete a live daemon's registration)
//  4. PID alive, lease expired, TCP OK    → keep
//  5. PID alive, lease expired, TCP fails → remove, reason
//     "lease-expired-tcp-unreachable"
//
// THIS MATRIX IS THE ONLY AUTHORITY on the cleanup side: nothing else in the
// cleanup path may re-judge liveness, and cleanup never deletes on a verdict
// it does not return here.
//
// Cell 5 is the ONE INTENTIONAL EXCEPTION to the semantics the /api/list side
// reports. The list side (isProcessAlive) still says alive=true for a live PID
// whose TCP probe fails, while cleanup may delete the same registration at
// cell 5 and log reason=lease-expired-tcp-unreachable. That asymmetry is
// deliberate and bounded: the list is a display judgement, the matrix is an
// irreversible one, and a still-live owner's next successful heartbeat rebuilds
// the file within one heartbeat interval.
//
// A port-less registration (Port <= 0) cannot be TCP-probed, so it can never
// be disproved and is kept (same precedence the list side gives it).
// Residual risk (accepted, see plan): a daemon SIGSTOPped for longer than
// registrationLease with a full listen backlog could be deleted — and even
// then the owner's next heartbeat rewrite self-heals it within one heartbeat
// interval after it resumes. tcpProbe is read as a package var so tests can
// inject results; now is a parameter so tests stay fast.
func decideRegistrationCleanup(reg registration, now time.Time) (remove bool, reason string) {
	if !pidAlive(reg.PID) {
		return true, "pid-exited"
	}
	if reg.HeartbeatAt == "" {
		return false, ""
	}
	heartbeat, err := time.Parse(time.RFC3339, reg.HeartbeatAt)
	if err != nil {
		// Unparseable heartbeat: treat as legacy and keep.
		return false, ""
	}
	if now.Sub(heartbeat) <= registrationLease {
		return false, ""
	}
	if reg.Port <= 0 {
		return false, ""
	}
	if tcpProbe(reg.Port, tcpProbeTimeout) == nil {
		return false, ""
	}
	return true, "lease-expired-tcp-unreachable"
}

// pidAlive is the single PID-existence check shared by both sides (cleanup's
// matrix and the list's isProcessAlive). The two sides still share the PID
// verdict, but NOT the final liveness conclusion: see the cell-5 exception
// documented on decideRegistrationCleanup.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

// writeRegistration atomically (re)creates this instance's registration file
// and returns the first error it hits, each one wrapped with the operation that
// failed (issue #131). Returning the error is the point: the heartbeat's
// self-heal promise is conditional on this write SUCCEEDING, and every error
// used to be dropped here, which made "this daemon cannot re-register" — disk
// full, registry dir revoked, a file sitting where the directory should be —
// indistinguishable from "this daemon never registered". The guard for an
// unconfigured instance returns nil, because that case is not applicable and
// not a failure; conflating the two would put a warning on every portal-less
// daemon.
func (p *Portal) writeRegistration() error {
	if p.cfg.RegistryDir == "" || p.cfg.PortalPort == 0 {
		return nil
	}

	if err := os.MkdirAll(p.cfg.RegistryDir, 0o755); err != nil {
		return fmt.Errorf("mkdir registry dir: %w", err)
	}

	reg := registration{
		InstanceID: p.instanceID,
		PID:        os.Getpid(),
		Port:       p.cfg.InstancePort,
		Host:       p.cfg.Host,
		RepoName:   p.cfg.RepoName,
		RepoHash:   p.cfg.RepoHash,
		// StartedAt stays the process start time captured at New(); a
		// heartbeat rewrite must not drift it (issue #131).
		StartedAt: p.startedAt.Format(time.RFC3339),
		Path:      p.cfg.WorktreePath,
		// HeartbeatAt is re-stamped on every write, including each heartbeat
		// tick (defaultHeartbeatInterval = 60 s in production), so the file
		// itself is the lease the cleanup matrix checks (issue #131).
		HeartbeatAt: time.Now().Format(time.RFC3339),
	}

	// Marshal of this struct cannot fail — every field is a string or an int —
	// but the error is taken rather than discarded so a future field that CAN
	// fail (a map, an interface) cannot smuggle a half-written registration
	// into the rename below.
	data, err := json.Marshal(reg)
	if err != nil {
		return fmt.Errorf("marshal registration: %w", err)
	}
	tmp := filepath.Join(p.cfg.RegistryDir, p.instanceID+".json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write registration temp file: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(p.cfg.RegistryDir, p.instanceID+".json")); err != nil {
		return fmt.Errorf("rename registration temp file into place: %w", err)
	}
	return nil
}

func (p *Portal) deleteRegistration(wasHolder bool) {
	if p.cfg.RegistryDir == "" {
		return
	}

	os.Remove(filepath.Join(p.cfg.RegistryDir, p.instanceID+".json"))

	if wasHolder {
		os.Remove(filepath.Join(p.cfg.RegistryDir, "portal.json"))
	}
}

func (p *Portal) writePortalStatus() {
	if p.cfg.RegistryDir == "" {
		return
	}

	status := portalStatus{
		InstanceID: p.instanceID,
		Port:       p.cfg.PortalPort,
		UpdatedAt:  time.Now().Format(time.RFC3339),
	}

	data, _ := json.Marshal(status)
	portalPath := filepath.Join(p.cfg.RegistryDir, "portal.json")
	tmp := portalPath + ".tmp"
	os.WriteFile(tmp, data, 0o600)
	os.Rename(tmp, portalPath)
}

func (p *Portal) handleDashboard(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	var scriptHashes []string
	var styleHashes []string
	for _, h := range CSPHashes {
		if h[0] == "script" {
			scriptHashes = append(scriptHashes, h[1])
		} else if h[0] == "style" {
			styleHashes = append(styleHashes, h[1])
		}
	}

	csp := "default-src 'self'; script-src"
	for _, h := range scriptHashes {
		csp += " " + h
	}
	csp += "; style-src 'self'"
	for _, h := range styleHashes {
		csp += " " + h
	}
	w.Header().Set("Content-Security-Policy", csp)

	w.Write(DashboardHTML)
}

func (p *Portal) handleCSRFToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "GET" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ip := getIP(r)
	if !p.csrfState.allowCSRFRequest(ip) {
		http.Error(w, "Rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	token := p.csrfState.generate()
	if token == "" {
		http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
		return
	}
	cookie := &http.Cookie{
		Name:     "mw_csrf",
		Value:    token,
		Path:     "/",
		SameSite: http.SameSiteStrictMode,
		HttpOnly: false,
	}
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		cookie.Secure = true
	}
	http.SetCookie(w, cookie)

	json.NewEncoder(w).Encode(map[string]string{"csrf_token": token})
}

func (p *Portal) handleAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// T50 resolves the SHARED dynamic token before anything else can consume
	// it (PLAN §5.C.4 第 1 条): a nil bridge or a failed refresh means the
	// current token is UNKNOWN and answers 503 — never 401, and the last
	// successfully loaded token is deliberately NOT reused to mint a session
	// (§2.1 状态矩阵读失败行, T01 勘误 401→503). A CONFIRMED empty token keeps
	// the pre-existing "not configured" 400 (T50 第 2 条) — the deliberate
	// status difference against the 401 a protected route answers in the
	// same state, pinned by TestPortalEmptyTokenStatusDifferenceIsIntentional.
	if p.cfg.ClientToken == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": "auth token state unavailable"})
		return
	}
	master, _, loadOK := p.cfg.ClientToken()
	if !loadOK {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": "auth token state unavailable"})
		return
	}
	if strings.TrimSpace(master) == "" {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "auth token not configured on server"})
		return
	}

	ip := getIP(r)
	if !p.csrfState.allowAuthAttempt(ip) {
		http.Error(w, "Rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	var req struct {
		Token     string `json:"token"`
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	csrfCookie, err := r.Cookie("mw_csrf")
	if err != nil {
		http.Error(w, "CSRF cookie missing", http.StatusForbidden)
		return
	}

	if !p.csrfState.verifyAndConsume(csrfCookie.Value, req.CSRFToken) {
		http.Error(w, "CSRF verification failed", http.StatusForbidden)
		return
	}

	// Mismatch against the CURRENT centre token is 401 (T50 第 2 条) — the
	// constant-time shape matches the dsh gate and the main site (完成证据);
	// the pre-T50 comparison against the startup snapshot / explicit -auth
	// value is gone, so a flag value can no longer mask auth.json (第 1 条).
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(master)) != 1 {
		http.Error(w, "Invalid token", http.StatusUnauthorized)
		return
	}

	cookie := &http.Cookie{
		Name:     "mw_token",
		Value:    master,
		Path:     "/",
		MaxAge:   86400,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
	}
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		cookie.Secure = true
	}
	http.SetCookie(w, cookie)

	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (p *Portal) handleList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	// Auth + cookie sync happen in p.withAuth (registered on the route).

	processes := []map[string]interface{}{}
	if p.cfg.RegistryDir != "" {
		entries, _ := os.ReadDir(p.cfg.RegistryDir)
		for _, entry := range entries {
			if entry.IsDir() || entry.Name() == "portal.json" {
				continue
			}
			if filepath.Ext(entry.Name()) != ".json" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(p.cfg.RegistryDir, entry.Name()))
			if err != nil {
				continue
			}
			var reg registration
			if json.Unmarshal(data, &reg) != nil {
				continue
			}
			alive := isProcessAlive(reg.PID, reg.Port)
			processes = append(processes, map[string]interface{}{
				"instance_id": reg.InstanceID,
				"pid":         reg.PID,
				"port":        reg.Port,
				"repo_name":   reg.RepoName,
				"repo_hash":   reg.RepoHash,
				"started_at":  reg.StartedAt,
				"path":        reg.Path,
				"alive":       alive,
			})
		}
	}

	sort.Slice(processes, func(i, j int) bool {
		return processes[i]["repo_name"].(string) < processes[j]["repo_name"].(string)
	})

	json.NewEncoder(w).Encode(map[string]interface{}{
		"is_portal":   p.isPortalHolder(),
		"portal_port": p.cfg.PortalPort,
		"processes":   processes,
	})
}

func (p *Portal) handlePortalStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	p.mu.Lock()
	isHolder := p.ln != nil
	p.mu.Unlock()

	json.NewEncoder(w).Encode(map[string]bool{"is_portal": isHolder})
}

func (p *Portal) handleLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != "POST" {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	csrfCookie, err := r.Cookie("mw_csrf")
	if err != nil || !p.csrfState.verifyAndConsume(csrfCookie.Value, req.CSRFToken) {
		http.Error(w, "CSRF verification failed", http.StatusForbidden)
		return
	}

	cookie := &http.Cookie{
		Name:     "mw_token",
		Value:    "",
		Path:     "/",
		MaxAge:   0,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
	}
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		cookie.Secure = true
	}
	http.SetCookie(w, cookie)

	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// checkAuthStatus classifies a presented credential against the SHARED
// dynamic token (T50, PLAN §5.C.4 第 1 条): the authn centre's CURRENT
// in-memory snapshot through cfg.ClientToken — never cfg.AuthToken, the
// startup snapshot / explicit -auth value this task disconnects, and no
// file I/O on this hot path (§2.2 第 4 条). The classification is the same
// as the main site's and the dsh gate's (§2.1 状态矩阵) except for the
// empty-token row, which the T50 card pins for the portal:
//
//   - nil bridge, or loadOK=false (refresh failed) → 503: the current
//     token is UNKNOWN — never answered as 401, never bypassed with the
//     last successfully loaded token (§5.C.4 第 1 条);
//   - loadOK=true + empty centre token → 401 for every protected route,
//     whatever was presented: fail-closed, an empty auth.json never turns
//     the remote portal into an unauthenticated surface (T50 第 2/4 条);
//   - both non-empty → exact constant-time comparison, so a rotation makes
//     the new token pass and the old one 401 without any restart, exactly
//     like the main site (完成证据).
//
// http.StatusOK is the only passing answer. The token never leaves this
// function: not logged, not echoed (§2.2 第 8 条).
func (p *Portal) checkAuthStatus(r *http.Request) int {
	if p.cfg.ClientToken == nil {
		return http.StatusServiceUnavailable // unknown, not unauthorized
	}
	master, _, loadOK := p.cfg.ClientToken()
	if !loadOK {
		return http.StatusServiceUnavailable // refresh failed, not invalid
	}
	if strings.TrimSpace(master) == "" {
		return http.StatusUnauthorized // empty centre verifies nothing
	}
	token := extractToken(r)
	if token == "" {
		return http.StatusUnauthorized
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(master)) != 1 {
		return http.StatusUnauthorized
	}
	return http.StatusOK
}

// refreshAuthCookie replants the mw_token cookie (24h sliding, T51 keeps
// the sliding lease protocol) with the credential JUST VERIFIED by
// checkAuthStatus against the shared centre: the verified value equals the
// centre's current master at check time, so the refresh is anchored to the
// shared source by construction, can never plant a startup snapshot, and
// never re-reads the bridge to swap a mid-request rotation into a cookie
// the client was not verified against. The cookie attributes are unchanged.
func (p *Portal) refreshAuthCookie(w http.ResponseWriter, r *http.Request) {
	cookie := &http.Cookie{
		Name:     "mw_token",
		Value:    extractToken(r),
		Path:     "/",
		MaxAge:   86400,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
	}
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		cookie.Secure = true
	}
	http.SetCookie(w, cookie)
}

func extractToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return auth[7:]
	}
	if token := r.URL.Query().Get("token"); token != "" {
		return token
	}
	if cookie, err := r.Cookie("mw_token"); err == nil {
		return cookie.Value
	}
	return ""
}

func getIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if idx := strings.Index(xff, ","); idx != -1 {
			return strings.TrimSpace(xff[:idx])
		}
		if idx := strings.Index(xff, " "); idx != -1 {
			return xff[:idx]
		}
		return xff
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isProcessAlive(pid int, port int) bool {
	if !pidAlive(pid) {
		return false
	}
	if port > 0 {
		if tcpProbe(port, tcpProbeTimeout) == nil {
			return true
		}
		// TCP failed — port may be wrong (upgrade scenario) or not yet bound.
		// Fall back to PID-only check: if process is alive, we're good.
	}
	return true
}

type csrfState struct {
	mu         sync.Mutex
	pending    map[string]time.Time
	used       map[string]time.Time
	rateLimits map[string]time.Time
	authLimits map[string][]time.Time
}

func newCSRFState() *csrfState {
	return &csrfState{
		pending:    make(map[string]time.Time),
		used:       make(map[string]time.Time),
		rateLimits: make(map[string]time.Time),
		authLimits: make(map[string][]time.Time),
	}
}

func (s *csrfState) generate() string {
	s.mu.Lock()
	if len(s.used) >= 10000 {
		s.mu.Unlock()
		return ""
	}
	s.mu.Unlock()

	b := make([]byte, 32)
	cryptorand.Read(b)
	token := hex.EncodeToString(b)

	s.mu.Lock()
	s.pending[token] = time.Now()
	s.mu.Unlock()
	return token
}

func (s *csrfState) verifyAndConsume(cookieValue, bodyValue string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if cookieValue != bodyValue {
		return false
	}

	if createdAt, exists := s.pending[cookieValue]; exists {
		if time.Since(createdAt) > 5*time.Minute {
			delete(s.pending, cookieValue)
			return false
		}
		delete(s.pending, cookieValue)
	} else if usedTime, exists := s.used[cookieValue]; exists {
		if time.Since(usedTime) <= 5*time.Minute {
			return false
		}
		delete(s.used, cookieValue)
	} else {
		return false
	}

	s.used[cookieValue] = time.Now()
	return true
}

func (s *csrfState) allowCSRFRequest(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.rateLimits) >= 10000 {
		return false
	}

	last, exists := s.rateLimits[ip]
	if exists && time.Since(last) < time.Second {
		return false
	}
	s.rateLimits[ip] = time.Now()
	return true
}

func (s *csrfState) cleanupLoop(done chan struct{}, wg *sync.WaitGroup) {
	defer wg.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.cleanup()
		case <-done:
			return
		}
	}
}

func (s *csrfState) cleanup() {
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().Add(-5 * time.Minute)
	for k, v := range s.pending {
		if v.Before(cutoff) {
			delete(s.pending, k)
		}
	}
	for k, v := range s.used {
		if v.Before(cutoff) {
			delete(s.used, k)
		}
	}
	for k, v := range s.rateLimits {
		if v.Before(cutoff) {
			delete(s.rateLimits, k)
		}
	}
	for k, times := range s.authLimits {
		var remaining []time.Time
		for _, t := range times {
			if t.After(cutoff) {
				remaining = append(remaining, t)
			}
		}
		if len(remaining) == 0 {
			delete(s.authLimits, k)
		} else {
			s.authLimits[k] = remaining
		}
	}
}

func (s *csrfState) allowAuthAttempt(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.authLimits) >= 10000 {
		return false
	}

	cutoff := time.Now().Add(-1 * time.Minute)
	var newTimes []time.Time
	for _, t := range s.authLimits[ip] {
		if t.After(cutoff) {
			newTimes = append(newTimes, t)
		}
	}
	if len(newTimes) >= 20 {
		return false
	}
	newTimes = append(newTimes, time.Now())
	s.authLimits[ip] = newTimes
	return true
}

var tsDNSNameCmd = func(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "tailscale", "status", "--json")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var status struct {
		Self struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return "", err
	}
	if status.Self.DNSName == "" {
		return "", fmt.Errorf("no DNS name")
	}
	return strings.TrimSuffix(status.Self.DNSName, "."), nil
}

func TailscaleDNSName() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name, err := tsDNSNameCmd(ctx)
	if err != nil {
		return ""
	}
	return name
}
