package app

import (
	"testing"

	"myworktree/internal/store"
)

// Issue167 T13: instanceView exposes termination_intent and
// recovery_unconfirmed only when set, and exited always reports
// exit_code including 0.
func TestIssue167InstanceViewTerminationAndRecoveryFields(t *testing.T) {
	s := &Server{}
	v := s.instanceView(store.ManagedInstance{
		ID: "x1", WorktreeID: "wt1", TagID: "t", Name: "n", Status: "stopping",
		TerminationIntent: "failure_teardown", RecoveryUnconfirmed: true,
	})
	if v["termination_intent"] != "failure_teardown" {
		t.Errorf("termination_intent = %v", v["termination_intent"])
	}
	if v["recovery_unconfirmed"] != true {
		t.Errorf("recovery_unconfirmed = %v", v["recovery_unconfirmed"])
	}
	plain := s.instanceView(store.ManagedInstance{ID: "x2", Status: "running"})
	if _, ok := plain["termination_intent"]; ok {
		t.Error("termination_intent present on non-stopping record")
	}
	if _, ok := plain["recovery_unconfirmed"]; ok {
		t.Error("recovery_unconfirmed present when false")
	}
	exited0 := s.instanceView(store.ManagedInstance{ID: "x3", Status: "exited", ExitCode: 0})
	if code, ok := exited0["exit_code"]; !ok || code != 0 {
		t.Errorf("exited exit_code = %v present=%v, want 0 present", code, ok)
	}
	stopped := s.instanceView(store.ManagedInstance{ID: "x4", Status: "stopped"})
	if _, ok := stopped["exit_code"]; ok {
		t.Error("exit_code present on stopped record")
	}
}
