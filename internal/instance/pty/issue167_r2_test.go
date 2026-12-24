package pty

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"myworktree/internal/framework"
)

func processAliveR2(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || !errors.Is(err, syscall.ESRCH)
}

// D-03①: SIGTERM-ignoring shell escalates to SIGKILL within the
// grace bound, is reaped, and Stop is re-entrant.
func TestIssue167R2StopEscalatesFromIgnoredSIGTERM(t *testing.T) {
	cmd := exec.Command("sh", "-c", "trap '' TERM; while true; do sleep 0.2; done")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{id: "r2-term", cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg}
	go h.wait(runCtx)
	time.Sleep(300 * time.Millisecond) // let the trap install
	start := time.Now()
	if err := (Driver{}).Stop(framework.NewHandle("pty", h), 1); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Fatalf("Stop returned in %s, SIGKILL escalation not observed", elapsed)
	}
	if processAliveR2(pid) {
		t.Fatalf("pid %d still alive after escalation", pid)
	}
	if err := (Driver{}).Stop(framework.NewHandle("pty", h), 1); err != nil {
		t.Fatalf("second Stop (re-entrant): %v", err)
	}
}

// D-03②: without a reaper, Stop returns a bounded
// "still alive after SIGKILL bound" error; a later Stop reaps.
func TestIssue167R2StopStillAliveBoundedError(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &Handle{id: "r2-bound", cmd: cmd, exited: make(chan struct{})}
	err := (Driver{}).Stop(framework.NewHandle("pty", h), 1)
	if err == nil || !strings.Contains(err.Error(), "still alive after SIGKILL bound") {
		t.Fatalf("Stop error = %v, want bounded still-alive error", err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h.cancel, h.wg = cancel, wg
	go h.wait(runCtx)
	if err := (Driver{}).Stop(framework.NewHandle("pty", h), 1); err != nil {
		t.Fatalf("retry Stop after reaper: %v", err)
	}
}

// R2-F01R: fallback signals a still-alive pid for real (TERM
// ignored, KILL delivered) and returns nil for a reaped pid.
func TestIssue167R2SignalGroupAliveAndReaped(t *testing.T) {
	cmd := exec.Command("sh", "-c", "trap '' TERM; while true; do sleep 0.2; done")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{id: "r2-signalgroup", cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg}
	go h.wait(runCtx)
	time.Sleep(300 * time.Millisecond) // let the trap install
	if err := signalGroup(pid, syscall.SIGTERM); err != nil {
		t.Fatalf("signalGroup SIGTERM (alive): %v", err)
	}
	if !processAliveR2(pid) {
		t.Fatal("alive pid died on SIGTERM despite trap")
	}
	if err := signalGroup(pid, syscall.SIGKILL); err != nil {
		t.Fatalf("signalGroup SIGKILL (alive): %v", err)
	}
	wg.Wait()
	if processAliveR2(pid) {
		t.Fatal("pid still alive after SIGKILL")
	}
	// Reaped pid: probe reports ESRCH, must return nil, not error.
	if err := signalGroup(pid, syscall.SIGTERM); err != nil {
		t.Fatalf("signalGroup on reaped pid: %v, want nil", err)
	}
}

// R2-01/R5-01/R5-01R: probe errno branches pinned via
// signalGroupWith, judged by DELIVERY (a TERM trap touching a
// marker file), never by kill(pid,0) — a zombie still answers
// kill(0) as alive. Each branch gets its OWN shell and marker;
// negative branches assert the marker stays absent for a full
// ≥500ms window (trap latency is ~130ms, so an immediate check
// would be vacuous).
func TestIssue167R2SignalGroupProbeErrnoBranches(t *testing.T) {
	probeErr := func(e error) func(int) error { return func(int) error { return e } }
	type markerShell struct {
		pid    int
		marker string
	}
	startMarkerShell := func() markerShell {
		marker := filepath.Join(t.TempDir(), "delivered")
		cmd := exec.Command("sh", "-c", `trap 'touch "$MARKER"' TERM; while true; do sleep 0.2; done`)
		cmd.Env = append(os.Environ(), "MARKER="+marker)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(300 * time.Millisecond) // let the trap install
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		})
		return markerShell{pid: cmd.Process.Pid, marker: marker}
	}
	marked := func(ms markerShell) bool {
		_, err := os.Stat(ms.marker)
		return err == nil
	}
	// Negative branches: marker must stay absent for ≥500ms.
	assertNoDelivery := func(ms markerShell) {
		t.Helper()
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if marked(ms) {
				t.Fatal("signal delivered during a no-delivery branch")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	// ESRCH probe → nil and NO delivery.
	ms := startMarkerShell()
	if err := signalGroupWith(probeErr(syscall.ESRCH), ms.pid, syscall.SIGTERM); err != nil {
		t.Fatalf("ESRCH probe: %v, want nil", err)
	}
	assertNoDelivery(ms)
	// Other errno → returned verbatim and NO delivery.
	ms = startMarkerShell()
	if err := signalGroupWith(probeErr(syscall.EINVAL), ms.pid, syscall.SIGTERM); !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("EINVAL probe: %v, want EINVAL", err)
	}
	assertNoDelivery(ms)
	// EPERM probe → fallback delivery on a FRESH marker (only
	// this branch can produce it).
	ms = startMarkerShell()
	if err := signalGroupWith(probeErr(syscall.EPERM), ms.pid, syscall.SIGTERM); err != nil {
		t.Fatalf("EPERM probe: %v, want nil", err)
	}
	deadline := time.Now().Add(time.Second)
	for !marked(ms) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !marked(ms) {
		t.Fatal("EPERM probe did not deliver via fallback")
	}
	// EPERM probe on a just-reaped pid: Signal ESRCH tolerated.
	reaped := exec.Command("sh", "-c", "exit 0")
	if err := reaped.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := reaped.Process.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := signalGroupWith(probeErr(syscall.EPERM), reaped.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatalf("EPERM probe, reaped pid: %v, want nil", err)
	}
}

type r2BlockingPublisher struct {
	mu         sync.Mutex
	exited     []int
	blockExit  chan struct{}
	enteredBlk chan struct{}
	blkOnce    sync.Once
}

func (p *r2BlockingPublisher) InstanceID() string      { return "r2-pty-block" }
func (p *r2BlockingPublisher) MarkRunning() error      { return nil }
func (p *r2BlockingPublisher) MarkFailed(string) error { return nil }
func (p *r2BlockingPublisher) MarkExited(code int) error {
	p.blkOnce.Do(func() { close(p.enteredBlk) })
	<-p.blockExit
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exited = append(p.exited, code)
	return nil
}
func (p *r2BlockingPublisher) SetPID(int) error                     { return nil }
func (p *r2BlockingPublisher) UpdateKindBlob(json.RawMessage) error { return nil }

// D-03③: blocking Publisher must not block h.exited (F02 order).
func TestIssue167R2BlockingPublisherDoesNotBlockExited(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 9")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{id: "r2-pty-block", cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg}
	go h.wait(runCtx)
	p := &r2BlockingPublisher{blockExit: make(chan struct{}), enteredBlk: make(chan struct{})}
	(Driver{}).SetPublishers(framework.NewHandle("pty", h), p)
	select {
	case <-p.enteredBlk:
	case <-time.After(3 * time.Second):
		t.Fatal("publisher MarkExited not entered")
	}
	select {
	case <-h.exited:
	default:
		t.Fatal("h.exited not closed while Publisher blocked")
	}
	close(p.blockExit)
	wg.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.exited) != 1 || p.exited[0] != 9 {
		t.Fatalf("MarkExited = %v, want [9]", p.exited)
	}
}
