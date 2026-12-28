package framework

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Issue #142 review item 1: StopAllKind runs on daemon shutdown and
// must not inherit the public Stop wait bound (1s). A driver teardown
// that outlives the bound (grace + post-SIGKILL reap) must still be
// awaited to a terminal state, or the daemon exits and kills the
// stopOperation owner before SIGKILL is ever sent.
func TestIssue142StopAllKindWaitsForSlowKindStop(t *testing.T) {
	f := newIssue167Fixture(t)
	f.mgr.stopWaitBound = 200 * time.Millisecond

	gate := make(chan struct{})
	f.kind.setStopGate(gate)

	res := issue167Receive(t, f.startAsync(context.Background()), "start")
	if res.Err != nil {
		t.Fatalf("start: %v", res.Err)
	}
	id := res.Instance.ID
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	spawn.Ready.Close()
	waitStoreStatus(t, f.mgr, id, StatusRunning.String())

	done := make(chan struct{})
	go func() {
		defer close(done)
		f.mgr.StopAllKind(f.kind.name)
	}()

	// The public wait bound (200ms) expires long before the gate
	// opens; StopAllKind must still be waiting.
	select {
	case <-done:
		t.Fatal("StopAllKind returned while Kind.Stop was still gated")
	case <-time.After(600 * time.Millisecond):
	}
	close(gate)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAllKind did not return after Kind.Stop completed")
	}
	if got := f.kind.stopCount(); got != 1 {
		t.Fatalf("Kind.Stop calls = %d, want exactly 1", got)
	}
	waitStoreStatus(t, f.mgr, id, StatusStopped.String())
	if spawn.State.isAlive() {
		t.Fatal("process still alive after StopAllKind returned")
	}
}

// R2-A: a Kind.Stop that fails after the public wait bound must
// trigger one explicit retry instead of idling until the shutdown
// bound expires with the owner parked on retryCh.
func TestIssue142StopAllKindRetriesFailedSlowAttempt(t *testing.T) {
	f := newIssue167Fixture(t)
	f.mgr.stopWaitBound = 200 * time.Millisecond

	gate := make(chan struct{})
	f.kind.setStopGateForCall(1, gate)
	f.kind.setStopErrors(errors.New("simulated SIGKILL reap timeout"))

	res := issue167Receive(t, f.startAsync(context.Background()), "start")
	if res.Err != nil {
		t.Fatalf("start: %v", res.Err)
	}
	id := res.Instance.ID
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	spawn.Ready.Close()
	waitStoreStatus(t, f.mgr, id, StatusRunning.String())

	done := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(done)
		f.mgr.StopAllKind(f.kind.name)
	}()
	// First attempt is gated; releasing it fails the attempt, and
	// the second attempt (ungated, no error) must succeed.
	time.Sleep(400 * time.Millisecond)
	close(gate)
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("StopAllKind idled on a failed attempt until the shutdown bound")
	}
	if elapsed := time.Since(started); elapsed > 6*time.Second {
		t.Fatalf("StopAllKind took %s, want well under the 15s shutdown bound", elapsed)
	}
	if got := f.kind.stopCount(); got != 2 {
		t.Fatalf("Kind.Stop calls = %d, want 2 (initial + one shutdown retry)", got)
	}
	waitStoreStatus(t, f.mgr, id, StatusStopped.String())
	if spawn.State.isAlive() {
		t.Fatal("process still alive after StopAllKind returned")
	}
}

// R2-B: every instance's Kind.Stop must be entered before any of
// them completes — stops are issued concurrently, not serialized
// behind each other's wait.
func TestIssue142StopAllKindStopsConcurrently(t *testing.T) {
	f := newIssue167Fixture(t)
	f.mgr.stopWaitBound = 200 * time.Millisecond

	gate := make(chan struct{})
	f.kind.setStopGate(gate)

	var ids []string
	for i := 0; i < 3; i++ {
		res := issue167Receive(t, f.startAsync(context.Background()), "start")
		if res.Err != nil {
			t.Fatalf("start %d: %v", i, res.Err)
		}
		spawn, ok := f.kind.spawnCall(i + 1)
		if !ok {
			t.Fatalf("fixture Spawn call %d missing", i+1)
		}
		spawn.Ready.Close()
		waitStoreStatus(t, f.mgr, res.Instance.ID, StatusRunning.String())
		ids = append(ids, res.Instance.ID)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		f.mgr.StopAllKind(f.kind.name)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for f.kind.stopCount() < len(ids) {
		if time.Now().After(deadline) {
			t.Fatalf("only %d/%d Kind.Stop calls entered while gated (serialized stops?)", f.kind.stopCount(), len(ids))
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(gate)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAllKind did not return after the gate opened")
	}
	for _, id := range ids {
		waitStoreStatus(t, f.mgr, id, StatusStopped.String())
	}
}

// R3-1: the retry attempt itself may outlive the public wait
// bound. StopAllKind must await the second Kind.Stop to done
// (or the shared deadline), not break out just because the
// second m.Stop call timed out.
func TestIssue142StopAllKindWaitsForSlowRetryAttempt(t *testing.T) {
	f := newIssue167Fixture(t)
	f.mgr.stopWaitBound = 200 * time.Millisecond

	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	f.kind.setStopGateForCall(1, gate1)
	f.kind.setStopGateForCall(2, gate2)
	f.kind.setStopErrors(errors.New("simulated first-attempt failure"))

	res := issue167Receive(t, f.startAsync(context.Background()), "start")
	if res.Err != nil {
		t.Fatalf("start: %v", res.Err)
	}
	id := res.Instance.ID
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	spawn.Ready.Close()
	waitStoreStatus(t, f.mgr, id, StatusRunning.String())

	done := make(chan struct{})
	go func() {
		defer close(done)
		f.mgr.StopAllKind(f.kind.name)
	}()
	waitStopCount(t, f, 1)
	close(gate1) // first attempt fails; retry enters Kind.Stop #2 and gates
	waitStopCount(t, f, 2)
	// Well past stopWaitBound: StopAllKind must still be waiting
	// on the retry attempt.
	select {
	case <-done:
		t.Fatal("StopAllKind returned while the retry attempt was still gated")
	case <-time.After(600 * time.Millisecond):
	}
	close(gate2)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("StopAllKind did not return after the retry attempt completed")
	}
	if got := f.kind.stopCount(); got != 2 {
		t.Fatalf("Kind.Stop calls = %d, want exactly 2", got)
	}
	waitStoreStatus(t, f.mgr, id, StatusStopped.String())
	if spawn.State.isAlive() {
		t.Fatal("process still alive after StopAllKind returned")
	}
}

func waitStopCount(t *testing.T, f *issue167Fixture, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for f.kind.stopCount() < want {
		if time.Now().After(deadline) {
			t.Fatalf("Kind.Stop entered %d times, want %d", f.kind.stopCount(), want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Fast first-attempt failure, retry succeeds: exactly two
// Kind.Stop calls, no third sequence from a join boundary race.
func TestIssue142StopAllKindFastFailRetriesExactlyOnce(t *testing.T) {
	f := newIssue167Fixture(t)
	f.kind.setStopErrors(errors.New("simulated first-attempt failure"))

	res := issue167Receive(t, f.startAsync(context.Background()), "start")
	if res.Err != nil {
		t.Fatalf("start: %v", res.Err)
	}
	id := res.Instance.ID
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	spawn.Ready.Close()
	waitStoreStatus(t, f.mgr, id, StatusRunning.String())

	f.mgr.StopAllKind(f.kind.name)

	if got := f.kind.stopCount(); got != 2 {
		t.Fatalf("Kind.Stop calls = %d, want exactly 2", got)
	}
	waitStoreStatus(t, f.mgr, id, StatusStopped.String())
	if spawn.State.isAlive() {
		t.Fatal("process still alive after StopAllKind returned")
	}
}

// PR #202 review item 1: a driver whose Stop always fails must
// not be re-signalled once per bound expiry. The sweep issues at
// most two Kind.Stop calls (initial + one retry) per instance.
func TestIssue142StopAllKindAlwaysFailingKindStopsAtMostTwice(t *testing.T) {
	f := newIssue167Fixture(t)
	f.kind.setStopErrors(
		errors.New("simulated failure 1"),
		errors.New("simulated failure 2"),
		errors.New("simulated failure 3"),
		errors.New("simulated failure 4"),
	)

	res := issue167Receive(t, f.startAsync(context.Background()), "start")
	if res.Err != nil {
		t.Fatalf("start: %v", res.Err)
	}
	id := res.Instance.ID
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	spawn.Ready.Close()
	waitStoreStatus(t, f.mgr, id, StatusRunning.String())

	f.mgr.StopAllKind(f.kind.name)

	if got := f.kind.stopCount(); got > 2 {
		t.Fatalf("Kind.Stop calls = %d, want at most 2 (initial + one retry)", got)
	}
}

// PR #202 second review, item 1 (residue case): a failed
// stopOperation already exists when the sweep starts. The sweep
// must add at most one more Kind.Stop call, not loop until its
// bound expires.
func TestIssue142StopAllKindResidueFailedAttemptAddsAtMostOne(t *testing.T) {
	f := newIssue167Fixture(t)
	f.kind.setStopErrors(
		errors.New("simulated failure 1"),
		errors.New("simulated failure 2"),
		errors.New("simulated failure 3"),
		errors.New("simulated failure 4"),
	)

	res := issue167Receive(t, f.startAsync(context.Background()), "start")
	if res.Err != nil {
		t.Fatalf("start: %v", res.Err)
	}
	id := res.Instance.ID
	spawn, ok := f.kind.spawnCall(1)
	if !ok {
		t.Fatal("fixture Spawn call missing")
	}
	spawn.Ready.Close()
	waitStoreStatus(t, f.mgr, id, StatusRunning.String())

	// First Stop fails fast: a failed stopOperation now exists and
	// the owner is parked on retryCh.
	if err := f.mgr.Stop(id); err == nil {
		t.Fatal("first Stop unexpectedly succeeded")
	}
	if got := f.kind.stopCount(); got != 1 {
		t.Fatalf("Kind.Stop calls after first Stop = %d, want 1", got)
	}

	f.mgr.StopAllKind(f.kind.name)

	if got := f.kind.stopCount(); got > 2 {
		t.Fatalf("Kind.Stop calls after sweep = %d, want at most 2 (residue attempt + one retry)", got)
	}
	_ = spawn // process legitimately stays alive: every attempt failed
}
