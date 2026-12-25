package dsh_web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"myworktree/internal/framework"
)

type revPublisher struct {
	mu         sync.Mutex
	exited     []int
	failed     []string
	blockExit  chan struct{}
	enteredBlk chan struct{}
	blkOnce    sync.Once
}

func (p *revPublisher) InstanceID() string { return "rev-1" }
func (p *revPublisher) MarkRunning() error { return nil }
func (p *revPublisher) MarkFailed(r string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failed = append(p.failed, r)
	return nil
}
func (p *revPublisher) MarkExited(code int) error {
	if p.blockExit != nil {
		p.blkOnce.Do(func() { close(p.enteredBlk) })
		<-p.blockExit
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exited = append(p.exited, code)
	return nil
}
func (p *revPublisher) SetPID(int) error                     { return nil }
func (p *revPublisher) UpdateKindBlob(json.RawMessage) error { return nil }

func revHandle167(t *testing.T, args ...string) (*Handle, *sync.WaitGroup, context.CancelFunc) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg, instanceID: "rev-1"}
	go (&Driver{}).wait(runCtx, h)
	return h, wg, cancel
}

func waitExited167(t *testing.T, h *Handle) {
	t.Helper()
	select {
	case <-h.exited:
	case <-time.After(3 * time.Second):
		t.Fatal("h.exited did not close")
	}
}

// F01: exit before publisher binding is cached and reported exactly
// once at SetPublishers (old code dropped it entirely).
func TestIssue167RevExitFactReportedOnBinding(t *testing.T) {
	h, _, _ := revHandle167(t, "sh", "-c", "exit 7")
	waitExited167(t, h)
	p := &revPublisher{}
	(&Driver{}).SetPublishers(framework.NewHandle(kindName, h), p)
	if len(p.exited) != 1 || p.exited[0] != 7 {
		t.Fatalf("MarkExited calls = %v, want [7]", p.exited)
	}
	if st, _ := (&Driver{}).Status(framework.NewHandle(kindName, h)); st != framework.StatusExited {
		t.Fatalf("Status = %v, want exited", st)
	}
	if len(p.exited) != 1 {
		t.Fatalf("duplicate MarkExited: %v", p.exited)
	}
}

// F02: h.exited closes on reap, not after Publisher persistence.
func TestIssue167RevBlockingPublisherDoesNotBlockExited(t *testing.T) {
	h, wg, _ := revHandle167(t, "sh", "-c", "exit 3")
	p := &revPublisher{blockExit: make(chan struct{}), enteredBlk: make(chan struct{})}
	(&Driver{}).SetPublishers(framework.NewHandle(kindName, h), p)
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
	if len(p.exited) != 1 || p.exited[0] != 3 {
		t.Fatalf("MarkExited = %v, want [3]", p.exited)
	}
}

// F05: first Stop fails (no reaper yet, reap bound), second Stop
// after reaper starts succeeds and reaps.
func TestIssue167RevStopRetryAfterFailure(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	h := &Handle{cmd: cmd, exited: make(chan struct{}), instanceID: "rev-retry"}
	if err := (&Driver{}).Stop(framework.NewHandle(kindName, h), 1); err == nil {
		t.Fatal("first Stop without reaper: want reap-bound error, got nil")
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h.cancel, h.wg = cancel, wg
	go (&Driver{}).wait(runCtx, h)
	if err := (&Driver{}).Stop(framework.NewHandle(kindName, h), 1); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if processAlive167(pid) {
		t.Fatalf("pid %d still alive after retry Stop", pid)
	}
}

// F06: markProxyDead reports MarkFailed only — no signal/cancel.
func TestIssue167RevMarkProxyDeadSendsNoSignal(t *testing.T) {
	h, _, _ := revHandle167(t, "sh", "-c", "sleep 30")
	p := &revPublisher{}
	(&Driver{}).SetPublishers(framework.NewHandle(kindName, h), p)
	h.markProxyDead("proxy died boom")
	if len(p.failed) != 1 || p.failed[0] != "proxy died boom" {
		t.Fatalf("MarkFailed = %v", p.failed)
	}
	// D-01: bounded polling — the process must still be alive a
	// full second after markProxyDead returned (no signal at all).
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !processAlive167(h.cmd.Process.Pid) {
			t.Fatal("process died within 1s of markProxyDead; only stopOperation may signal")
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = (&Driver{}).Stop(framework.NewHandle(kindName, h), 1)
}

// F03: close requested while starter is blocked closes the late
// starter result exactly once and ready is not published.
func TestIssue167RevPumpCancelClosesLateProxy(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{instanceID: "rev-pump", cwd: "/wt", ready: framework.NewReadySignal(), exited: make(chan struct{}), cancel: cancel, wg: wg}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var closeMu sync.Mutex
	closes := 0
	d := &Driver{ProxyStarter: func(h *Handle, host, port string) (string, string, func(), error) {
		once.Do(func() { close(entered) })
		<-release
		return "127.0.0.1", "1", func() {
			closeMu.Lock()
			closes++
			closeMu.Unlock()
		}, nil
	}}
	go d.pumpAndWatch(runCtx, h, pr)
	if _, err := io.WriteString(pw, "dsh web: http://127.0.0.1:41143\n"); err != nil {
		t.Fatal(err)
	}
	<-entered
	cancel()
	close(release)
	wg.Wait()
	select {
	case <-h.ready.Channel():
		t.Fatal("ready published after cancellation")
	default:
	}
	closeMu.Lock()
	defer closeMu.Unlock()
	if closes != 1 {
		t.Fatalf("proxy close calls = %d, want 1", closes)
	}
}

var _ = syscall.Kill
var _ = errors.New
