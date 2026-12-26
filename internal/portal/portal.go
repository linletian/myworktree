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
	"html"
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

	"github.com/shirou/gopsutil/v4/process"

	"myworktree/internal/authn"
	"myworktree/internal/config"
	"myworktree/internal/redact"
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
	// ClientToken is the portal's ONLY client-token source (T50, PLAN §5.C.4
	// 第 1 条, §2.2 第 1/2/4 条; T20b retired the last startup-snapshot field,
	// so there is nothing else on this struct a -auth value or a boot-time
	// copy could ever mask): the SAME narrow bridge shape T40 installed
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
	// LeaseClock is the T51 injectable clock seam over the T15 authn.Clock
	// (PLAN §5.F 第 1/8 条, the same shape as the main site's Server field
	// authLeaseClock in T16): production leaves it nil and every portal lease
	// mint, verify and Max-Age read the real clock, a test injects a fake to
	// pin the sliding 24h renewal, the remaining Max-Age and the natural
	// expiry of a session nobody refreshed (§2.5 第 2 条). No TTL is read
	// from the environment and no debug route consults it (§5.F 第 8 条).
	LeaseClock authn.Clock
	// IssueSelfMainLease is the narrow bridge to the owning daemon's existing
	// main-lease issuer (app.Server.authIssueMainLease, wired by portalConfig).
	// After handleAuth verifies the current holder token and CSRF, it plants
	// THAT daemon's fixed 24h main lease alongside the portal lease so self
	// Open enters the main site through the ordinary same-host Cookie. The
	// audience is fixed by the issuer's Server, never by a registry row, port
	// or browser input; ordinary portal renewal never calls it. Production
	// always wires it; nil leaves unwired hand-built fixtures on the portal
	// lease alone. masterToken is the verified raw holder master token: an
	// implementation must use it only to mint this daemon's main lease and
	// must never log, persist, echo or otherwise expose it or the minted lease.
	// A false return never blocks the 200 login response or changes its body;
	// handleAuth logs one static token-free warning when it sees false.
	IssueSelfMainLease func(w http.ResponseWriter, r *http.Request, masterToken string) bool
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
	// shutdownTimeout is how long Stop waits for in-flight Portal requests
	// before giving up (T12b). It is WRITTEN ONLY in New(), seeded from
	// defaultPortalShutdownTimeout so production keeps the pre-T12b 5 s bound;
	// a test may override it on its own instance before Start(). Stop reports
	// the resulting error to its caller — the daemon needs it to decide whether
	// its per-process token file may be removed (PLAN §2.1 第 6 条).
	shutdownTimeout time.Duration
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
	// wrapHandler is an optional pre-Start test seam wrapping the portal mux in
	// newServer (issue #194). Production leaves it nil. It obeys the same
	// discipline as shutdownTimeout: a test writes it only before Start, and
	// newServer reads it once on the claimer goroutine spawned by Start (so
	// Start happens-before the read) before srv.Serve begins.
	wrapHandler func(http.Handler) http.Handler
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
	// defaultPortalShutdownTimeout is the PRODUCTION bound Stop gives in-flight
	// Portal requests before it gives up (the pre-T12b literal, kept verbatim).
	// T12b: the resulting error is no longer swallowed here — Stop returns it so
	// the owning daemon can retain its per-process token file instead of
	// manufacturing authentication 503s (PLAN §2.1 第 6 条).
	defaultPortalShutdownTimeout = 5 * time.Second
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
	// pidReuseStartTolerance absorbs RFC3339 second truncation (<1 s) and OS
	// process-start rounding (~1 s on Linux btime+jiffies, ms on Darwin) when
	// comparing a process start time against a written heartbeat stamp.
	pidReuseStartTolerance = 10 * time.Second
)

// tcpProbe is injectable for tests, mirroring the tsStatus seam above.
var tcpProbe = func(port int, timeout time.Duration) error {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), timeout)
	if err != nil {
		return err
	}
	return conn.Close()
}

var errProcessStartTimeUnavailable = errors.New("portal: process start time unavailable")

// processStartTime is injectable for tests, mirroring tcpProbe. Production
// opens a FRESH gopsutil handle per lookup because Process caches CreateTime
// on the struct — reusing a handle across sweeps would answer a dead owner's
// cached start time after its PID was recycled.
var processStartTime = func(pid int) (time.Time, error) {
	if pid <= 0 || int64(int32(pid)) != int64(pid) {
		return time.Time{}, errProcessStartTimeUnavailable
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return time.Time{}, err
	}
	ms, err := p.CreateTime()
	if err != nil {
		return time.Time{}, err
	}
	if ms <= 0 {
		return time.Time{}, errProcessStartTimeUnavailable
	}
	return time.UnixMilli(ms), nil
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
		// Same discipline for the shutdown bound (T12b): production always
		// gets the pre-T12b 5 s, and Stop's error now reaches the caller.
		shutdownTimeout: defaultPortalShutdownTimeout,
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

// Stop ends the Portal: its background loops, its listener and its in-flight
// requests. It returns the shutdown error of the HTTP server it held — nil when
// the Portal closed cleanly (T12b, PLAN §2.1 第 6 条): the owning daemon must
// know that a Portal request outlived the bound, because deleting its own
// per-process token file in that state would manufacture authentication 503s
// for a request that is still running. The bound itself is unchanged (5 s), and
// a second Stop is the same no-op it always was, reporting the clean nil it
// already reported rather than repeating the warning.
func (p *Portal) Stop() error {
	var shutdownErr error
	p.closeOnce.Do(func() {
		close(p.done)
		p.mu.Lock()
		wasHolder := p.ln != nil
		if p.srv != nil {
			timeout := p.shutdownTimeout
			if timeout <= 0 {
				timeout = defaultPortalShutdownTimeout
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			if err := p.srv.Shutdown(ctx); err != nil {
				shutdownErr = err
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
	return shutdownErr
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

func (p *Portal) logAccessBanner() {
	log.Printf("[portal] Portal dashboard at: http://0.0.0.0:%d/", p.cfg.PortalPort)
	if p.cfg.ClientToken == nil {
		return
	}
	token, _, loadOK := p.cfg.ClientToken()
	if loadOK && token != "" {
		log.Printf("[portal] Remote access token: %s", token)
	}
}

func (p *Portal) newServer() *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/", p.handleDashboard)
	mux.HandleFunc("/api/csrf-token", p.handleCSRFToken)
	mux.HandleFunc("/api/auth", p.handleAuth)
	mux.HandleFunc("/api/list", p.listHandler())
	mux.HandleFunc("/api/portal-status", p.handlePortalStatus)
	mux.HandleFunc("/api/logout", p.handleLogout)

	var handler http.Handler = mux
	if p.wrapHandler != nil {
		handler = p.wrapHandler(handler)
	}
	return &http.Server{
		Handler: handler,
	}
}

// withAuth guards a portal route and slides the holder's own lease cookie —
// the portal-side counterpart of the daemon's lease gate (T16 main site, T45
// dsh): an explicit Bearer/query master token authenticates STATELESS and
// never mints or refreshes a cookie, so /api/*?token= cannot bootstrap a
// browser session any more and the dashboard requires an explicit login
// (§5.F 第 6 条, T51 第 3 条); a request carrying this holder's
// mw_portal_<instance_id>_lease authenticates against purpose=portal +
// audience=this instance_id and refreshes THAT cookie to a fresh 24h (§2.5
// 第 2/4 条, §4.3.1 第 3 条). Kept in exactly one place per side so auth
// tightening cannot drift between the daemon and the portal.
//
// The verdict comes from checkAuthStatus, i.e. the shared authn centre's
// CURRENT snapshot (§5.C.4 第 1 条): a mismatch is 401, an unknown (nil
// bridge / failed refresh) is 503, and the refreshed cookie replants from
// the VERIFIED credential itself, never a startup snapshot. Route scope,
// CSRF and the 400/401/503 matrix are untouched (T50 禁止); the legacy
// mw_token cookie is neither consulted nor planted (T51 第 1 条).
func (p *Portal) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res := p.checkAuthStatus(r)
		if res.status != http.StatusOK {
			if res.status == http.StatusServiceUnavailable {
				http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
			} else {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			}
			return
		}
		if res.viaLease {
			p.refreshAuthCookie(w, r, res.master)
		}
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

// decideRegistrationCleanup is the decision matrix cleanupStaleRegistrations
// applies to an EXTERNAL registration file (issue #131, extended for PID reuse
// by issue #171). The owner daemon rewrites its file with a fresh HeartbeatAt
// every heartbeat interval (defaultHeartbeatInterval = 60 s in production), so:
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
// Inside the expired-lease branch, BEFORE the Port/TCP checks of cells 4/5, a
// PID-reuse gate runs: if processStartTime(reg.PID) is strictly after
// heartbeat + pidReuseStartTolerance AND not after now, the process now holding
// reg.PID started after HeartbeatAt was written, so on an unstepped wall clock
// it cannot be the process that wrote that heartbeat (the original PID exited
// and was recycled). That verdict removes with reason "pid-reused" without a
// TCP dial, because reg.Port may now be listened by a DIFFERENT daemon on a
// persisted repo port — previously cell 4 kept such files forever (issue #171).
// A large forward wall-clock step can also shift a Linux btime-derived start
// time past this threshold and trip a false positive; as in cell 5, recovery
// is then the owner's NEXT SUCCESSFUL heartbeat within one interval, not an
// unconditional guarantee. A lookup error, a start within tolerance, or a
// start after now (backward clock-step guard) falls through to cells 4/5.
//
// THIS MATRIX IS THE ONLY AUTHORITY on the cleanup side: nothing else in the
// cleanup path may re-judge liveness, and cleanup never deletes on a verdict
// it does not return here.
//
// Cell 5 (and a false-positive "pid-reused" verdict) is bounded by the same
// self-heal: the list is a display judgement, cleanup is a file removal, and a
// still-live owner's next successful heartbeat rebuilds the file whole within
// one heartbeat interval. "pid-reused" can also differ from the list's PID-only
// alive display, for the same reason as cell 5.
//
// A port-less registration (Port <= 0) of a PID that is NOT proven reused
// cannot be TCP-probed, so it is kept.
// Residual risk (accepted, see plan): a daemon SIGSTOPped for longer than
// registrationLease with a full listen backlog could be deleted — and even
// then the owner's next heartbeat rewrite self-heals it within one heartbeat
// interval after it resumes. tcpProbe and processStartTime are package vars so
// tests can inject results; now is a parameter so tests stay fast.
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
	if processStartedAfterHeartbeat(reg.PID, heartbeat, now) {
		return true, "pid-reused"
	}
	if reg.Port <= 0 {
		return false, ""
	}
	if tcpProbe(reg.Port, tcpProbeTimeout) == nil {
		return false, ""
	}
	return true, "lease-expired-tcp-unreachable"
}

// processStartedAfterHeartbeat reports PID reuse for an expired heartbeat: on
// an unstepped wall clock a live owner that wrote HeartbeatAt itself started
// no later than that write (allowing pidReuseStartTolerance for RFC3339 second
// truncation and OS start rounding), so a strictly later start — not dated
// after now — belongs to a different, newer process holding the recycled PID.
// A large forward clock step that also shifts the OS start-time base can trip
// this gate falsely (self-healed by the next successful heartbeat). Lookup
// failures fail safe to false (the existing TCP/lease cells decide).
func processStartedAfterHeartbeat(pid int, heartbeat, now time.Time) bool {
	start, err := processStartTime(pid)
	if err != nil {
		return false
	}
	return start.After(heartbeat.Add(pidReuseStartTolerance)) && !start.After(now)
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
	// The login page carries the holder's masked project hint; never let a
	// browser or intermediary reuse a cached page across a holder migration.
	w.Header().Set("Cache-Control", "no-store")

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

	page := strings.ReplaceAll(string(DashboardHTML), "{{PORTAL_PROJECT}}",
		html.EscapeString(redact.ProjectLabel(p.cfg.RepoName)))
	w.Write([]byte(page))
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
	// value is gone: no AuthToken snapshot field remains after T20b and the
	// bridge is the only source, so no flag value can mask the live centre
	// token (第 1 条).
	if subtle.ConstantTimeCompare([]byte(req.Token), []byte(master)) != 1 {
		http.Error(w, "Invalid token", http.StatusUnauthorized)
		return
	}

	// Issue #189 revises the self half of the #139/#143 rule: after the current
	// holder's token and CSRF pass, plant BOTH this holder's sliding portal
	// lease (purpose=portal, which alone still opens no main/dsh session) and,
	// through the app-wired issuer bound to this Server's daemonID, the same
	// daemon's fixed 24h main lease so self Open needs no second token prompt.
	// Neither cookie carries the master token, neither issuer runs on failed
	// logins, and no dsh or external-daemon lease is minted here. The main lease
	// is fixed at mint and is NOT renewed by refreshAuthCookie below. Both
	// issuers receive the SAME verified non-empty master and authn.MaxLeaseTTL,
	// and portalConfig binds p.instanceID == s.daemonID, so their token and
	// audience guards pass or fail together in production (never-blocks rule:
	// a mint failure changes neither the 200 nor the JSON body). On a false
	// self-main callback return, log one static warning so even a callback
	// implementation that logs nothing itself cannot fail silently.
	p.issuePortalLease(w, r, master)
	if p.cfg.IssueSelfMainLease != nil && !p.cfg.IssueSelfMainLease(w, r, master) {
		log.Printf("[portal] warning: self main lease not issued")
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// === T20 (PLAN §2.4): the /api/list response is a typed, whitelisted DTO ===
//
// Exactly two row shapes exist, and the Go type IS the whitelist: an
// external row cannot grow a PID, path, repo hash, instance_id, started_at
// or alive field because there is no field to grow it on. Nothing here is a
// map of interface{} that a future edit could widen by one key, and nothing
// is a null / "" / masked stand-in for a withheld value — encoding/json
// emits an external row with precisely scope, repo_name and open_port.
//
// The top level carries no `port` field any more: the entry port a row may
// be clicked on is `open_port`, a server-side judgement (valid registered
// port AND live PID AND a successful 1 s TCP probe), never the raw registry
// value.

// listSelfRow is the holder's own process: every detail the Dashboard needs,
// including for a stale (dead-PID) row.
type listSelfRow struct {
	Scope      string `json:"scope"`
	RepoName   string `json:"repo_name"`
	OpenPort   int    `json:"open_port"`
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid"`
	RepoHash   string `json:"repo_hash"`
	StartedAt  string `json:"started_at"`
	Path       string `json:"path"`
	Alive      bool   `json:"alive"`
}

// listExternalRow is every OTHER process. Name, entry port and scope are the
// ONLY fields shared (§2.4 table); everything else stays inside the registry
// file on this machine.
type listExternalRow struct {
	Scope    string `json:"scope"`
	RepoName string `json:"repo_name"`
	OpenPort int    `json:"open_port"`
}

// listResponse is the typed envelope. Processes is []any only because the
// two row types are different structs; it is always allocated, so an empty
// registry encodes as [] and never as null.
type listResponse struct {
	IsPortal   bool  `json:"is_portal"`
	PortalPort int   `json:"portal_port"`
	Processes  []any `json:"processes"`
}

// scope values of PLAN §2.4. The page reads them as data and never decides
// self-ness itself.
const (
	listScopeSelf     = "self"
	listScopeExternal = "external"
)

// listRow is one registration file AFTER the strict parse of §2.4 — parse
// every field first, judge afterwards, so a malformed value can never be
// half-used. fileName is kept for the filename-vs-content cross-check, and
// the liveness fields are filled by the single-pass probe loop.
type listRow struct {
	fileName   string
	instanceID string
	repoName   string
	repoHash   string
	startedAt  string
	path       string
	pid        int
	port       int // already normalised: 0 means "no usable entry port"
	alive      bool
	openPort   int
}

// parseListRegistration applies the parse order of PLAN §2.4 to one file's
// bytes and reports whether the row may participate in the list at all.
// Every field is decoded as raw JSON first so a TYPE error can be told apart
// from a missing key:
//
//   - JSON parse failure (including a non-object root or trailing garbage) → skip;
//   - instance_id absent, not a string, or rejected by config.ValidateDaemonID
//     (the same 64-lowercase-hex rule that mints real daemon IDs) → skip;
//   - repo_name absent, not a string, or blank after TrimSpace → skip;
//   - port PRESENT but not a JSON integer — null, string, float, bool,
//     object, array — → skip the whole row; a MISSING port or an integer
//     outside 1..65535 keeps the row with an unusable entry (open_port 0);
//   - pid of a non-integer JSON type → skip the whole row; absent or null
//     reads as pid 0, which pidAlive reports as dead.
//
// repo_hash/started_at/path are not part of the skip matrix (§2.4 names only
// the fields above); a non-string there yields "" rather than dropping a
// otherwise-valid row, and they are never sent for external rows anyway.
func parseListRegistration(data []byte) (listRow, bool) {
	var fields struct {
		InstanceID json.RawMessage `json:"instance_id"`
		PID        json.RawMessage `json:"pid"`
		Port       json.RawMessage `json:"port"`
		RepoName   json.RawMessage `json:"repo_name"`
		RepoHash   json.RawMessage `json:"repo_hash"`
		StartedAt  json.RawMessage `json:"started_at"`
		Path       json.RawMessage `json:"path"`
	}
	if json.Unmarshal(data, &fields) != nil {
		return listRow{}, false
	}

	id, ok := listJSONString(fields.InstanceID)
	if !ok || config.ValidateDaemonID(id) != nil {
		return listRow{}, false
	}
	name, ok := listJSONString(fields.RepoName)
	if !ok || strings.TrimSpace(name) == "" {
		return listRow{}, false
	}

	row := listRow{instanceID: id, repoName: name}

	if len(fields.PID) > 0 && !listJSONNull(fields.PID) {
		if json.Unmarshal(fields.PID, &row.pid) != nil {
			return listRow{}, false
		}
	}
	if len(fields.Port) > 0 {
		if listJSONNull(fields.Port) || json.Unmarshal(fields.Port, &row.port) != nil {
			return listRow{}, false
		}
		if row.port < 1 || row.port > 65535 {
			row.port = 0
		}
	}

	row.repoHash, _ = listJSONString(fields.RepoHash)
	row.startedAt, _ = listJSONString(fields.StartedAt)
	row.path, _ = listJSONString(fields.Path)
	return row, true
}

// listJSONString decodes a raw value that must be a JSON string. An absent
// key (nil RawMessage), a null and any other JSON type all answer !ok, so a
// caller can tell "not a string" from "the empty string".
func listJSONString(raw json.RawMessage) (string, bool) {
	if len(raw) == 0 || listJSONNull(raw) {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// listJSONNull reports a literal JSON null (the one value encoding/json
// decodes into an int or string without an error, which is exactly why the
// parse above checks it before unmarshalling into a typed field).
func listJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// readListRows reads the registry and applies the §2.4 judgement in its
// pinned order: skip malformed rows, then count content instance_ids across
// EVERY surviving row (including the ones whose file name disagrees), then
// drop filename mismatches. holderDuplicate is true when the duplicated ID
// is this Portal's own — the one state that refuses the whole list, because
// answering it would either pick several self rows or hide one.
//
// The count is deliberately over the CONTENT id, not the file name: two
// files naming the same process are the ambiguity, whichever way the names
// lie. A malformed row never reaches the count, so a malformed twin cannot
// turn an otherwise unique process into a duplicate.
func (p *Portal) readListRows() (rows []listRow, holderDuplicate bool) {
	if p.cfg.RegistryDir == "" {
		return nil, false
	}
	entries, err := os.ReadDir(p.cfg.RegistryDir)
	if err != nil {
		return nil, false
	}

	var parsed []listRow
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || name == "portal.json" || filepath.Ext(name) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(p.cfg.RegistryDir, name))
		if err != nil {
			continue
		}
		row, ok := parseListRegistration(data)
		if !ok {
			continue
		}
		row.fileName = name
		parsed = append(parsed, row)
	}

	count := make(map[string]int, len(parsed))
	for _, row := range parsed {
		count[row.instanceID]++
	}

	rows = make([]listRow, 0, len(parsed))
	for _, row := range parsed {
		if count[row.instanceID] > 1 {
			if row.instanceID == p.instanceID {
				return nil, true
			}
			continue
		}
		if row.fileName != row.instanceID+".json" {
			continue
		}
		rows = append(rows, row)
	}
	return rows, false
}

// listHandler is the /api/list route entry. Cache-Control: no-store is set
// BEFORE withAuth — before any authentication decision or early return — so
// every answer this route can give (200, 401, the unknown-token 503, and the
// duplicate-holder 503) is covered by one line, and a cached list can never
// outlive the session or rotation that produced it (PLAN §2.4).
func (p *Portal) listHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		p.withAuth(p.handleList)(w, r)
	}
}

// handleList answers the typed list. It is reached only through listHandler
// (which owns the no-store header) behind withAuth (which owns the 401/503
// refusals); the bodies it writes on its own carry no registration name,
// detail or credential — the duplicate-holder 503 is static text.
func (p *Portal) handleList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	// Auth + cookie sync happen in listHandler → p.withAuth (registered on the route).

	rows, holderDuplicate := p.readListRows()
	if holderDuplicate {
		// PLAN §2.4: never select more than one self row. The answer is the
		// same static 503 the auth layer uses — no ID, no name, no count.
		http.Error(w, "Service unavailable", http.StatusServiceUnavailable)
		return
	}

	// Liveness and entry reachability are SEPARATE judgements (§2.4), and
	// each row costs at most one TCP probe: a dead PID, a missing port or an
	// out-of-range port is answered with open_port 0 without dialling, and
	// self and external share the single result instead of each dialling.
	for i := range rows {
		row := &rows[i]
		row.alive = pidAlive(row.pid)
		if row.alive && row.port >= 1 && row.port <= 65535 && tcpProbe(row.port, tcpProbeTimeout) == nil {
			row.openPort = row.port
		}
	}

	// Deterministic order: repo_name, then self before external, then the
	// content instance_id (internal only — external rows never carry it).
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.repoName != b.repoName {
			return a.repoName < b.repoName
		}
		aSelf, bSelf := a.instanceID == p.instanceID, b.instanceID == p.instanceID
		if aSelf != bSelf {
			return aSelf
		}
		if a.instanceID != b.instanceID {
			return a.instanceID < b.instanceID
		}
		return a.openPort > b.openPort
	})

	processes := make([]any, 0, len(rows))
	for _, row := range rows {
		if row.instanceID == p.instanceID {
			// The unique self row, kept even when the process is stale.
			processes = append(processes, listSelfRow{
				Scope:      listScopeSelf,
				RepoName:   row.repoName,
				OpenPort:   row.openPort,
				InstanceID: row.instanceID,
				PID:        row.pid,
				RepoHash:   row.repoHash,
				StartedAt:  row.startedAt,
				Path:       row.path,
				Alive:      row.alive,
			})
			continue
		}
		// External: three fields, because this struct has no fourth. A dead
		// external process still appears — its name is shared metadata, its
		// PID, path and hash are not — with open_port 0.
		processes = append(processes, listExternalRow{
			Scope:    listScopeExternal,
			RepoName: row.repoName,
			OpenPort: row.openPort,
		})
	}

	json.NewEncoder(w).Encode(listResponse{
		IsPortal:   p.isPortalHolder(),
		PortalPort: p.cfg.PortalPort,
		Processes:  processes,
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

	// T51 §5.F 第 6 条 / §2.5 第 9 条: logout clears the legacy mw_token AND
	// this holder's own portal lease cookie, nothing else — no main/dsh cookie
	// of this or any other daemon, and no server-side revocation at all (the
	// Portal registers no connections, so existing long-lived channels and
	// other daemons are untouched, §4.3.1 第 3 条). The CSRF gate above is
	// unchanged.
	p.clearPortalCookies(w, r)

	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// legacyTokenCookie is the pre-T51 browser cookie that carried the raw
// master token (§2.5 第 3 条). T51 never sets it again: the dashboard
// session lives in the per-daemon mw_portal_<instance_id>_lease instead,
// every successful portal login clears the legacy cookie on the matching Path
// as a best-effort cleanup, and that cleanup can never block the new session
// because it is a plain header write with no state behind it — the same shape
// as the main site's T16 authIssueMainLease and the dsh gate's T45.
const legacyTokenCookie = "mw_token"

// cookieIsSecure mirrors the pre-existing Secure rule of this package's
// cookies verbatim: TLS in-process, or the reverse proxy said https.
func cookieIsSecure(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}

// leaseNow reads the injected lease clock behind the T51 Config.LeaseClock
// seam (authn.Clock, the T15/T16 precedent): production leaves the seam nil
// and stays on the real clock, a test injects a fake to pin the sliding 24h
// window and its exact boundary (§5.F 第 8 条). ONE read per mint so the
// lease expiry and its Max-Age are computed against the same instant.
func (p *Portal) leaseNow() time.Time {
	if p.cfg.LeaseClock != nil {
		return p.cfg.LeaseClock()
	}
	return time.Now()
}

// portalLeaseCookieName resolves mw_portal_<instance_id>_lease for THIS
// holder audience (authn.CookieName, §2.5 第 3/11 条). ok=false means the
// Portal has no cookie-name-safe audience — a hand-assembled fixture the
// fail-closed New normally refuses — so it can neither mint nor look up a
// portal lease, and the caller then writes no cookie at all.
func (p *Portal) portalLeaseCookieName() (string, bool) {
	name, err := authn.CookieName(authn.PurposePortal, p.instanceID)
	if err != nil {
		return "", false
	}
	return name, true
}

// issuePortalLease mints the holder's portal lease of PLAN §5.F 第 6 条 and
// writes exactly two Set-Cookie headers: the per-daemon lease cookie (HttpOnly,
// SameSite=Lax, Secure per the existing rule, Path=/, MaxAge = remaining
// lifetime) and the Max-Age=0 clear of the legacy mw_token on the same Path.
// The master token itself never enters a cookie again (§2.5 第 3 条), so a
// stolen cookie jar expires with the lease instead of outliving every rotation.
//
// Refusal branches, none of which touches the caller's status:
//   - empty master token — no lease is minted and no cookie is written at
//     all (authn refuses both mint and verify on an empty key, §5.F 第 1 条;
//     the reachable caller already answered its 400 before this point);
//   - no cookie-name-safe audience — logged once with static text: no token,
//     no cookie.
//
// A mint failure never echoes the token or the lease (§2.2 第 8 条).
func (p *Portal) issuePortalLease(w http.ResponseWriter, r *http.Request, masterToken string) bool {
	if authn.IsTokenEmpty(masterToken) {
		return false
	}
	name, ok := p.portalLeaseCookieName()
	if !ok {
		log.Printf("[portal] warning: portal lease mint refused: audience is not cookie-name safe")
		return false
	}
	now := p.leaseNow()
	lease, err := authn.IssueLease(masterToken, authn.PurposePortal, p.instanceID, authn.MaxLeaseTTL, func() time.Time { return now })
	if err != nil {
		log.Printf("[portal] warning: portal lease mint refused: %v", err)
		return false
	}
	// MaxAge = remaining lifetime. The lease expiry is wholeSecond(now+24h),
	// so against the same whole-second floor of now the remainder is exact
	// (86400). This is the Portal's SLIDING window — every cookie-authenticated
	// request re-mints a fresh 24h (§2.5 第 2 条, §4.3.1 第 3 条) — while the
	// main/dsh lease stays fixed and is never refreshed by ordinary traffic;
	// the sliding stops the moment the holder stops presenting a valid lease,
	// which is what makes the natural expiry observable (§5.F 第 6 条).
	maxAge := int(now.Add(authn.MaxLeaseTTL).Unix() - now.Unix())
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    lease,
		Path:     "/",
		MaxAge:   maxAge,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   cookieIsSecure(r),
	})
	// Best-effort legacy clear (§5.F 第 6 条): same host, same Path,
	// Max-Age=0. Go renders MaxAge<0 on the wire as Max-Age=0.
	http.SetCookie(w, &http.Cookie{
		Name:     legacyTokenCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   cookieIsSecure(r),
	})
	return true
}

// clearPortalCookies writes the Max-Age=0 pair logout owes: the legacy
// mw_token kept by pre-T51 browsers and THIS holder's portal lease cookie
// (§5.F 第 6 条, §2.5 第 9 条, §4.3.1 第 3 条). It clears nothing else — no
// mw_main_*/mw_dsh_* of this or any other daemon, and no server-side state at
// all: the Portal owns no connection registry, so logout ends this browser's
// dashboard session and triggers no global revocation.
func (p *Portal) clearPortalCookies(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     legacyTokenCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   cookieIsSecure(r),
	})
	name, ok := p.portalLeaseCookieName()
	if !ok {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		HttpOnly: true,
		Secure:   cookieIsSecure(r),
	})
}

// authOutcome is the verdict of checkAuthStatus. viaLease marks the ONE
// credential class that may slide the session — this holder's own portal
// lease (§2.5 第 2 条); a master-token match stays stateless and carries the
// zero session (§5.F 第 6 条, §2.5 第 4 条), so no cookie is written for it
// and its lifetime is the authGen revocation alone. master is the centre
// token the request was JUST verified against: the refresh replants from it
// without a second bridge read, so a mid-request rotation can never land in
// a cookie the client was not checked against (T50 review F4).
type authOutcome struct {
	status   int
	viaLease bool
	master   string
}

// checkAuthStatus classifies a presented credential against the SHARED
// dynamic token (T50, PLAN §5.C.4 第 1 条): the authn centre's CURRENT
// in-memory snapshot through cfg.ClientToken — the ONLY token source this
// Config has, T20b having removed the retired startup-snapshot field so no
// -auth value or boot-time copy can exist to mask the shared state — and no
// file I/O on this hot path (§2.2 第 4 条). The classification is the same
// as the main site's and the dsh gate's (§2.1 状态矩阵) except for the
// empty-token row, which the T50 card pins for the portal:
//
//   - nil bridge, or loadOK=false (refresh failed) → 503: the current
//     token is UNKNOWN — never answered as 401, never bypassed with the
//     last successfully loaded token (§5.C.4 第 1 条);
//   - loadOK=true + empty centre token → 401 for every protected route,
//     whatever was presented: fail-closed, an empty token state never turns
//     the remote portal into an unauthenticated surface (T50 第 2/4 条);
//   - an explicit Bearer/query master token → exact constant-time
//     comparison against the centre, 200 STATELESS: no cookie is minted or
//     refreshed, so /api/*?token= never builds a browser session and the
//     dashboard needs an explicit login (§5.F 第 6 条, T51 第 3 条). A
//     rotation makes the new token pass and the old one 401 without any
//     restart, exactly like the main site (完成证据);
//   - with no explicit credential → the ONLY browser credential is this
//     holder's mw_portal_<instance_id>_lease, verified through
//     authn.VerifyLease with purpose=portal and audience=p.instanceID on the
//     injected clock (§2.5 第 4 条): expired, tampered, wrong purpose, wrong
//     audience, another daemon's lease, a lease signed before a token
//     rotation and the legacy mw_token-only cookie all answer 401, and a
//     natural expiry is never resurrected by a later request (§5.F 第 6 条).
//     A pass here is the sole trigger of the sliding renewal.
//
// http.StatusOK is the only passing answer. The token and the lease never
// leave this function: not logged, not echoed (§2.2 第 8 条).
func (p *Portal) checkAuthStatus(r *http.Request) authOutcome {
	if p.cfg.ClientToken == nil {
		return authOutcome{status: http.StatusServiceUnavailable} // unknown, not unauthorized
	}
	master, _, loadOK := p.cfg.ClientToken()
	if !loadOK {
		return authOutcome{status: http.StatusServiceUnavailable} // refresh failed, not invalid
	}
	if strings.TrimSpace(master) == "" {
		return authOutcome{status: http.StatusUnauthorized} // empty centre verifies nothing
	}
	if token, explicit := extractExplicitToken(r); explicit {
		if subtle.ConstantTimeCompare([]byte(token), []byte(master)) != 1 {
			return authOutcome{status: http.StatusUnauthorized}
		}
		return authOutcome{status: http.StatusOK} // master-token API: stateless, no cookie
	}
	name, ok := p.portalLeaseCookieName()
	if !ok {
		return authOutcome{status: http.StatusUnauthorized}
	}
	c, err := r.Cookie(name)
	if err != nil || c.Value == "" {
		return authOutcome{status: http.StatusUnauthorized}
	}
	if _, err := authn.VerifyLease(master, c.Value, authn.PurposePortal, p.instanceID, p.cfg.LeaseClock); err != nil {
		return authOutcome{status: http.StatusUnauthorized}
	}
	return authOutcome{status: http.StatusOK, viaLease: true, master: master}
}

// refreshAuthCookie slides the holder's portal lease: it replants
// mw_portal_<instance_id>_lease with a FRESH now+24h lease minted from the
// credential JUST VERIFIED by checkAuthStatus against the shared centre
// (§2.5 第 2 条, §5.F 第 6 条). The verified value equals the centre's
// current master at check time, so the renewal is anchored to the shared
// source by construction, can never plant a startup snapshot, and never
// re-reads the bridge to swap a mid-request rotation into a cookie the
// client was not verified against (T50 review F4). The fixed cookie name
// means the browser keeps exactly ONE portal session cookie per daemon and
// the renewal replaces it instead of accumulating a second one (§2.5 第 13
// 条). It is called ONLY on the cookie-session branch of withAuth: the
// master-token branch mints nothing, so a Bearer/query API call stays
// stateless until revoked. Cookie attributes are unchanged from the pre-T51
// sliding cookie.
func (p *Portal) refreshAuthCookie(w http.ResponseWriter, r *http.Request, verifiedMaster string) {
	p.issuePortalLease(w, r, verifiedMaster)
}

// extractExplicitToken returns the master token an API client presented
// EXPLICITLY — the Authorization Bearer header or the address-bar/query
// token — and whether either was presented at all (an empty `Bearer ` still
// counts as presented, so it verifies as a mismatch instead of reading as
// "no credential"). Since T51 it reads NO cookie: the browser credential is
// the portal lease alone, and the legacy mw_token neither authenticates nor
// is refreshed any more (§2.5 第 3/4 条, §5.F 第 6 条 — the same shape as
// the main site's extractAuthToken after T16).
func extractExplicitToken(r *http.Request) (string, bool) {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return auth[7:], true
	}
	if token := r.URL.Query().Get("token"); token != "" {
		return token, true
	}
	return "", false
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

// isProcessAlive is the pre-T20 combined liveness answer (PID AND, when a
// port is present, a TCP probe that may fail harmlessly). T20 moved the
// /api/list side off it: the list now judges PID (pidAlive) and entry
// reachability (open_port via tcpProbe) separately, so this function stays
// for the existing matrix tests and any caller that wants the old combined
// verdict — the list itself no longer calls it, and no probe here is shared
// with the list's single probe per row.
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
