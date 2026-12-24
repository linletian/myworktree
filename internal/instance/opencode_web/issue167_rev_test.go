package opencode_web

import (
	"context"
	"encoding/json"
	"os/exec"
	"sync"
	"testing"
	"time"

	"myworktree/internal/framework"
)

type revPublisher struct {
	mu         sync.Mutex
	exited     []int
	blockExit  chan struct{}
	enteredBlk chan struct{}
	blkOnce    sync.Once
}

func (p *revPublisher) InstanceID() string      { return "rev-oc-1" }
func (p *revPublisher) MarkRunning() error      { return nil }
func (p *revPublisher) MarkFailed(string) error { return nil }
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
	h := &Handle{cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg, instanceID: "rev-oc-1"}
	go (Driver{}).wait(runCtx, h)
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

// F01: exit before binding is cached and reported exactly once.
func TestIssue167RevExitFactReportedOnBinding(t *testing.T) {
	h, _, _ := revHandle167(t, "sh", "-c", "exit 7")
	waitExited167(t, h)
	p := &revPublisher{}
	(Driver{}).SetPublishers(framework.NewHandle("opencode-web", h), p)
	if len(p.exited) != 1 || p.exited[0] != 7 {
		t.Fatalf("MarkExited = %v, want [7]", p.exited)
	}
	if st, _ := (Driver{}).Status(framework.NewHandle("opencode-web", h)); st != framework.StatusExited {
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
	(Driver{}).SetPublishers(framework.NewHandle("opencode-web", h), p)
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

// F05: first Stop fails (no reaper, reap bound); second succeeds.
func TestIssue167RevStopRetryAfterFailure(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	h := &Handle{cmd: cmd, exited: make(chan struct{}), instanceID: "rev-oc-retry"}
	if err := (Driver{}).Stop(framework.NewHandle("opencode-web", h), 1); err == nil {
		t.Fatal("first Stop without reaper: want reap-bound error, got nil")
	}
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h.cancel, h.wg = cancel, wg
	go (Driver{}).wait(runCtx, h)
	if err := (Driver{}).Stop(framework.NewHandle("opencode-web", h), 1); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if processAlive167(pid) {
		t.Fatalf("pid %d still alive after retry Stop", pid)
	}
}
