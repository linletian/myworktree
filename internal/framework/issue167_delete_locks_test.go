package framework

import (
	"errors"
	"testing"
	"time"

	"myworktree/internal/store"
)

// deleteWithin runs fn and fails the test if it does not return
// within budget — the deadlock detector for R1 (a Delete early
// return that leaks lockInstance/stateMu wedges every later op).
func deleteWithin(t *testing.T, what string, budget time.Duration, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(budget):
		t.Fatalf("%s did not return within %s (lock leak?)", what, budget)
		return nil
	}
}

func assertInvalidState(t *testing.T, what string, err error, wantStatus string) {
	t.Helper()
	var invalid *InvalidInstanceStateError
	if !errors.As(err, &invalid) {
		t.Fatalf("%s: err=%v, want *InvalidInstanceStateError", what, err)
	}
	if invalid.Status != wantStatus {
		t.Fatalf("%s: status=%q, want %q", what, invalid.Status, wantStatus)
	}
}

// TestIssue167DeleteNonTerminalReleasesLocks covers R1: a Delete
// refused for a non-terminal (visible starting, no running handle)
// record must release lockInstance and stateMu before returning,
// so a second Delete, a Stop and a Restart can all proceed at once.
func TestIssue167DeleteNonTerminalReleasesLocks(t *testing.T) {
	f := newIssue167Fixture(t)
	const id = "delete-lock-old"
	issue167rSeedStore(t, f, issue167rState(f,
		[]store.ManagedInstance{issue167rInstance(f, id, "wt-1", StatusStarting.String())},
		map[string][]string{"wt-1": {id}}))

	assertInvalidState(t, "first Delete(starting)", deleteWithin(t, "first Delete", 2*time.Second, func() error {
		return f.mgr.Delete(id)
	}), "starting")
	assertInvalidState(t, "second Delete(starting)", deleteWithin(t, "second Delete", 2*time.Second, func() error {
		return f.mgr.Delete(id)
	}), "starting")
	assertInvalidState(t, "Stop(starting, no handle)", deleteWithin(t, "Stop", 2*time.Second, func() error {
		return f.mgr.Stop(id)
	}), "starting")
	rerr := deleteWithin(t, "Restart(starting)", 2*time.Second, func() error {
		_, err := f.mgr.Restart(id)
		return err
	})
	assertInvalidState(t, "Restart(starting)", rerr, "starting")
	if inst, ok := f.store.currentInstance(id); !ok || inst.Status != StatusStarting.String() {
		t.Fatalf("record after refused Deletes = %v/%v, want starting preserved", inst, ok)
	}
}

// TestIssue167StopTerminalReturnsNil covers R3 gate (a): the
// framework-level Stop on stopped/failed/exited is idempotent nil;
// the 409 lives in the HTTP/MCP gates, not here.
func TestIssue167StopTerminalReturnsNil(t *testing.T) {
	for _, st := range []string{"stopped", "failed", "exited"} {
		f := newIssue167Fixture(t)
		id := "stop-term-" + st
		issue167rSeedStore(t, f, issue167rState(f,
			[]store.ManagedInstance{issue167rInstance(f, id, "wt-1", st)},
			map[string][]string{"wt-1": {id}}))
		if err := f.mgr.Stop(id); err != nil {
			t.Fatalf("Stop(%s): err=%v, want idempotent nil", st, err)
		}
	}
}

// TestIssue167DeleteCleanupOnlyAfterCommit covers R2: buffer,
// subscribers and connections survive every refused/failed Delete
// and are reclaimed only by a successful terminal Delete.
func TestIssue167DeleteCleanupOnlyAfterCommit(t *testing.T) {
	f := newIssue167Fixture(t)
	seed := func(id, status string, replacements map[string]string) {
		t.Helper()
		st := issue167rState(f, []store.ManagedInstance{issue167rInstance(f, id, "wt-1", status)},
			map[string][]string{"wt-1": {id}})
		st.Replacements = replacements
		issue167rSeedStore(t, f, st)
	}
	arm := func(id string) {
		t.Helper()
		if f.mgr.AllocateBuffer(id, 1024) == nil {
			t.Fatal("AllocateBuffer returned nil")
		}
		f.mgr.SetConnectionType(id, "ws")
		f.mgr.mu.Lock()
		if f.mgr.subscribers == nil {
			f.mgr.subscribers = map[string]map[chan string]struct{}{}
		}
		f.mgr.subscribers[id] = map[chan string]struct{}{make(chan string, 1): {}}
		f.mgr.mu.Unlock()
	}
	retained := func(what, id string) {
		t.Helper()
		if f.mgr.BufferCapBytesFor(id) == 0 {
			t.Errorf("%s: buffer dropped before commit", what)
		}
		if f.mgr.ConnectionType(id) != "ws" {
			t.Errorf("%s: connection dropped before commit", what)
		}
		f.mgr.mu.Lock()
		_, hasSub := f.mgr.subscribers[id]
		f.mgr.mu.Unlock()
		if !hasSub {
			t.Errorf("%s: subscribers dropped before commit", what)
		}
	}
	reclaimed := func(what, id string) {
		t.Helper()
		if f.mgr.BufferCapBytesFor(id) != 0 || f.mgr.ConnectionType(id) != "" {
			t.Errorf("%s: buffer/connection retained after committed Delete", what)
		}
		f.mgr.mu.Lock()
		_, hasSub := f.mgr.subscribers[id]
		f.mgr.mu.Unlock()
		if hasSub {
			t.Errorf("%s: subscribers retained after committed Delete", what)
		}
	}

	// Non-terminal refusal.
	seed("del-starting", StatusStarting.String(), nil)
	arm("del-starting")
	assertInvalidState(t, "Delete(starting)", f.mgr.Delete("del-starting"), "starting")
	retained("Delete(starting)", "del-starting")

	// Alias refusal.
	seed("del-cur", StatusStopped.String(), map[string]string{"del-alias": "del-cur"})
	arm("del-cur")
	var replaced *InstanceReplacedError
	if err := f.mgr.Delete("del-alias"); !errors.As(err, &replaced) || replaced.NewID != "del-cur" {
		t.Fatalf("Delete(alias) err=%v, want *InstanceReplacedError → del-cur", err)
	}
	retained("Delete(alias)", "del-cur")

	// Load failure.
	f.store.setLoadErrors(errors.New("injected load failure"))
	if err := f.mgr.Delete("del-cur"); err == nil {
		t.Fatal("Delete with load failure: err=nil, want propagated error")
	}
	f.store.setLoadErrors(nil)
	retained("Delete(load failure)", "del-cur")

	// Save failure.
	f.store.setSaveFailureRule(func(_ int, _ store.State, _ int64) error {
		return errors.New("injected save failure")
	})
	if err := f.mgr.Delete("del-cur"); err == nil {
		t.Fatal("Delete with save failure: err=nil, want propagated error")
	}
	f.store.setSaveFailureRule(nil)
	retained("Delete(save failure)", "del-cur")

	// Committed terminal Delete reclaims everything.
	if err := f.mgr.Delete("del-cur"); err != nil {
		t.Fatalf("Delete(stopped): %v", err)
	}
	reclaimed("Delete(stopped)", "del-cur")
}
