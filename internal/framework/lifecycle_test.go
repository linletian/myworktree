package framework

import (
	"encoding/json"
	"testing"

	"myworktree/internal/store"
)

func TestLifecycleStartStopMatrix(t *testing.T) {
	for _, s := range []Status{StatusStopped, StatusFailed, StatusExited} {
		if !CanStart(s) {
			t.Errorf("CanStart(%v) = false, want true", s)
		}
	}
	for _, s := range []Status{StatusStarting, StatusRunning, StatusUnhealthy, StatusStopping} {
		if CanStart(s) {
			t.Errorf("CanStart(%v) = true, want false", s)
		}
	}
	for _, s := range []Status{StatusStarting, StatusRunning, StatusUnhealthy} {
		if !CanStop(s) {
			t.Errorf("CanStop(%v) = false, want true", s)
		}
	}
	for _, s := range []Status{StatusStopping, StatusStopped, StatusFailed, StatusExited} {
		if CanStop(s) {
			t.Errorf("CanStop(%v) = true, want false", s)
		}
	}
}

func TestLifecycleTransitionTable(t *testing.T) {
	legal := [][2]Status{
		{StatusStarting, StatusRunning}, {StatusStarting, StatusStopping},
		{StatusStarting, StatusFailed}, {StatusStarting, StatusExited},
		{StatusRunning, StatusUnhealthy}, {StatusRunning, StatusStopping}, {StatusRunning, StatusExited},
		{StatusUnhealthy, StatusRunning}, {StatusUnhealthy, StatusStopping}, {StatusUnhealthy, StatusExited},
		{StatusStopping, StatusStopped}, {StatusStopping, StatusFailed},
	}
	for _, p := range legal {
		if !CanTransition(p[0], p[1]) {
			t.Errorf("CanTransition(%v→%v) = false, want true", p[0], p[1])
		}
	}
	illegal := [][2]Status{
		{StatusRunning, StatusRunning}, {StatusRunning, StatusFailed}, {StatusUnhealthy, StatusFailed},
		{StatusStopping, StatusExited}, {StatusStopping, StatusRunning},
		{StatusStopped, StatusStarting}, {StatusFailed, StatusStarting}, {StatusExited, StatusRunning},
		{StatusStopped, StatusStopped}, {StatusStarting, StatusStarting},
	}
	for _, p := range illegal {
		if CanTransition(p[0], p[1]) {
			t.Errorf("CanTransition(%v→%v) = true, want false", p[0], p[1])
		}
	}
	if !CanMarkRunning(StatusStarting) || CanMarkRunning(StatusRunning) || CanMarkRunning(StatusStopped) {
		t.Error("CanMarkRunning must accept only starting")
	}
}

func TestLifecycleStoppingExitArbitration(t *testing.T) {
	cases := map[TerminationIntent]Status{
		TerminationIntentUserStop:        StatusStopped,
		TerminationIntentStartCancel:     StatusStopped,
		TerminationIntentFailureTeardown: StatusFailed,
	}
	for intent, want := range cases {
		got, err := ResolveStoppingExit(intent)
		if err != nil || got != want {
			t.Errorf("ResolveStoppingExit(%q) = %v,%v want %v", intent, got, err, want)
		}
		got, err = ResolveExitTarget(StatusStopping, intent)
		if err != nil || got != want {
			t.Errorf("ResolveExitTarget(stopping,%q) = %v,%v want %v", intent, got, err, want)
		}
	}
	for _, bad := range []TerminationIntent{"", "bogus", "user"} {
		if _, err := ResolveStoppingExit(bad); err == nil {
			t.Errorf("ResolveStoppingExit(%q) expected error", bad)
		}
		if _, err := ParseTerminationIntent(string(bad)); err == nil {
			t.Errorf("ParseTerminationIntent(%q) expected error", bad)
		}
	}
	for _, s := range []Status{StatusStarting, StatusRunning, StatusUnhealthy} {
		if got, err := ResolveExitTarget(s, ""); err != nil || got != StatusExited {
			t.Errorf("ResolveExitTarget(%v,\"\") = %v,%v want exited", s, got, err)
		}
	}
	if _, err := ResolveExitTarget(StatusStopped, ""); err == nil {
		t.Error("ResolveExitTarget from terminal expected error")
	}
}

func TestLifecycleFailureClassification(t *testing.T) {
	if st, intent := FailureTarget(false); st != StatusFailed || intent != "" {
		t.Errorf("FailureTarget(never created) = %v,%q want failed,\"\"", st, intent)
	}
	if st, intent := FailureTarget(true); st != StatusStopping || intent != TerminationIntentFailureTeardown {
		t.Errorf("FailureTarget(may exist) = %v,%q want stopping/failure_teardown", st, intent)
	}
}

func TestLifecyclePersistenceFields(t *testing.T) {
	// Old state JSON without the new fields loads with zero values.
	var inst store.ManagedInstance
	if err := json.Unmarshal([]byte(`{"id":"x","status":"stopped","created_at":"2026-01-01T00:00:00Z"}`), &inst); err != nil {
		t.Fatalf("old JSON load: %v", err)
	}
	if inst.TerminationIntent != "" || inst.RecoveryUnconfirmed {
		t.Errorf("missing fields decoded to %+v, want zero values", inst)
	}
	inst.TerminationIntent = "failure_teardown"
	inst.RecoveryUnconfirmed = true
	b, err := json.Marshal(inst)
	if err != nil {
		t.Fatal(err)
	}
	var back store.ManagedInstance
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.TerminationIntent != "failure_teardown" || !back.RecoveryUnconfirmed {
		t.Errorf("round-trip = %+v", back)
	}
	// Empty intent / false flag are omitted, keeping old files clean.
	plain := store.ManagedInstance{ID: "y", Status: "running"}
	b, _ = json.Marshal(plain)
	var fields map[string]any
	_ = json.Unmarshal(b, &fields)
	if _, ok := fields["termination_intent"]; ok {
		t.Error("empty termination_intent should be omitempty")
	}
	if _, ok := fields["recovery_unconfirmed"]; ok {
		t.Error("false recovery_unconfirmed should be omitempty")
	}
}
