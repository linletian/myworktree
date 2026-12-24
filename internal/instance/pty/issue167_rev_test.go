package pty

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
	mu     sync.Mutex
	exited []int
}

func (p *revPublisher) InstanceID() string      { return "rev-pty-1" }
func (p *revPublisher) MarkRunning() error      { return nil }
func (p *revPublisher) MarkFailed(string) error { return nil }
func (p *revPublisher) MarkExited(code int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exited = append(p.exited, code)
	return nil
}
func (p *revPublisher) SetPID(int) error                     { return nil }
func (p *revPublisher) UpdateKindBlob(json.RawMessage) error { return nil }

func revHandle167(t *testing.T, args ...string) *Handle {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(context.Background())
	wg := &sync.WaitGroup{}
	wg.Add(1)
	h := &Handle{id: "rev-pty-1", cmd: cmd, exited: make(chan struct{}), cancel: cancel, wg: wg}
	go h.wait(runCtx)
	return h
}

// F01: exit before binding is cached and reported exactly once.
func TestIssue167RevExitFactReportedOnBinding(t *testing.T) {
	h := revHandle167(t, "sh", "-c", "exit 5")
	select {
	case <-h.exited:
	case <-time.After(3 * time.Second):
		t.Fatal("h.exited did not close")
	}
	p := &revPublisher{}
	(Driver{}).SetPublishers(framework.NewHandle("pty", h), p)
	if len(p.exited) != 1 || p.exited[0] != 5 {
		t.Fatalf("MarkExited = %v, want [5]", p.exited)
	}
}

// T14: preStart honours the startup ctx.
func TestIssue167RevPreStartCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := (Driver{}).Spawn(ctx, framework.SpawnParams{
			InstanceID: "rev-pty-pre", WorktreePath: t.TempDir(),
			PreStart: "sleep 30", Buffer: framework.NewRingBuffer(1024),
		})
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Spawn with cancelled ctx: want error, got nil")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Spawn did not return after ctx cancellation")
	}
}
