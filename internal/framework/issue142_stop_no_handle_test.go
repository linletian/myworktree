package framework

import (
	"errors"
	"testing"

	"myworktree/internal/store"
)

// Issue #142 §3: a live (running/unhealthy) record with no in-memory
// handle must not report Stop success — nothing was signalled, and a
// silent nil would mask a lost handle. Terminal records stay
// idempotently nil (the HTTP/MCP gates own the 409 for those).

func seedNoHandleRecordWithStatus(f *issue167Fixture, id, status string) {
	f.store.mu.Lock()
	f.store.current.Instances = append(f.store.current.Instances, store.ManagedInstance{
		ID: id, WorktreeID: "wt-1", Kind: f.kind.name, Status: status,
		CreatedAt: "2026-01-01T00:00:00Z",
	})
	f.store.current.Version++
	f.store.mu.Unlock()
}

func TestIssue142StopNoHandleRunningErrors(t *testing.T) {
	f := newIssue167Fixture(t)
	seedNoHandleRecordWithStatus(f, "nh-running", StatusRunning.String())
	if err := f.mgr.Stop("nh-running"); !errors.Is(err, ErrInstanceNotRunning) {
		t.Fatalf("Stop(running, no handle) = %v, want ErrInstanceNotRunning", err)
	}
	if got := f.kind.stopCount(); got != 0 {
		t.Fatalf("Kind.Stop calls = %d, want 0 (nothing was signalled)", got)
	}
}

func TestIssue142StopNoHandleUnhealthyErrors(t *testing.T) {
	f := newIssue167Fixture(t)
	seedNoHandleRecordWithStatus(f, "nh-unhealthy", StatusUnhealthy.String())
	if err := f.mgr.Stop("nh-unhealthy"); !errors.Is(err, ErrInstanceNotRunning) {
		t.Fatalf("Stop(unhealthy, no handle) = %v, want ErrInstanceNotRunning", err)
	}
}

func TestIssue142StopNoHandleTerminalStaysIdempotent(t *testing.T) {
	f := newIssue167Fixture(t)
	for _, st := range []Status{StatusStopped, StatusFailed, StatusExited} {
		id := "nh-" + st.String()
		seedNoHandleRecordWithStatus(f, id, st.String())
		if err := f.mgr.Stop(id); err != nil {
			t.Fatalf("Stop(%s, no handle) = %v, want idempotent nil", st, err)
		}
	}
}
