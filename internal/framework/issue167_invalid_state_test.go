package framework

import (
	"errors"
	"fmt"
	"testing"
)

// REG-05: InvalidInstanceStateError must survive wrapping —
// errors.Is finds the sentinel and errors.As recovers ID/Status
// from both the direct and the wrapped form.
func TestIssue167InvalidInstanceStateErrorWrapping(t *testing.T) {
	direct := &InvalidInstanceStateError{ID: "reg-05", Status: "starting"}
	if !errors.Is(direct, ErrInvalidInstanceState) {
		t.Fatal("direct error: errors.Is(ErrInvalidInstanceState) = false")
	}
	wrapped := fmt.Errorf("outer: %w", direct)
	if !errors.Is(wrapped, ErrInvalidInstanceState) {
		t.Fatal("wrapped error: errors.Is(ErrInvalidInstanceState) = false")
	}
	var invalid *InvalidInstanceStateError
	if !errors.As(wrapped, &invalid) {
		t.Fatal("wrapped error: errors.As(*InvalidInstanceStateError) = false")
	}
	if invalid.ID != "reg-05" || invalid.Status != "starting" {
		t.Fatalf("wrapped error fields = %q/%q, want reg-05/starting", invalid.ID, invalid.Status)
	}
}

// REG-06: Error() keeps the legacy "instance is running" phrasing
// for starting/running/unhealthy and the generic state form for
// other statuses — not one collapsed message.
func TestIssue167InvalidInstanceStateErrorMessage(t *testing.T) {
	for _, status := range []string{"starting", "running", "unhealthy"} {
		err := &InvalidInstanceStateError{ID: "reg-06", Status: status}
		if got, want := err.Error(), "instance is running: reg-06"; got != want {
			t.Errorf("%s: Error()=%q, want %q", status, got, want)
		}
	}
	for _, status := range []string{"stopping", "stopped", "failed", "exited"} {
		err := &InvalidInstanceStateError{ID: "reg-06", Status: status}
		if got, want := err.Error(), "instance reg-06 is in state "+status; got != want {
			t.Errorf("%s: Error()=%q, want %q", status, got, want)
		}
	}
}
