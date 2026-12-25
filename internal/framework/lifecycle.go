package framework

import (
	"errors"
	"fmt"
)

// TerminationIntent is the persisted final intent of a stopping
// transition (PLAN §1.1 rule 5). It is written together with the
// stopping status before any process signal, and is the only source
// for deciding whether a stopping exit lands as stopped or failed.
// It must never be inferred from LastError.
type TerminationIntent string

const (
	// TerminationIntentUserStop: user Stop of a starting/running/unhealthy instance.
	TerminationIntentUserStop TerminationIntent = "user_stop"
	// TerminationIntentStartCancel: Stop cancelling an in-flight Start.
	TerminationIntentStartCancel TerminationIntent = "start_cancel"
	// TerminationIntentFailureTeardown: automatic failure recovery; the
	// process may still be alive and must be reaped before failed.
	TerminationIntentFailureTeardown TerminationIntent = "failure_teardown"
)

// IsValid reports whether the intent is one of the three persisted values.
func (i TerminationIntent) IsValid() bool {
	switch i {
	case TerminationIntentUserStop, TerminationIntentStartCancel, TerminationIntentFailureTeardown:
		return true
	default:
		return false
	}
}

// String returns the persisted wire form.
func (i TerminationIntent) String() string { return string(i) }

// ParseTerminationIntent validates a persisted intent value. Empty and
// unknown values are errors: reconcile must not guess intent from
// LastError for historical or damaged records.
func ParseTerminationIntent(s string) (TerminationIntent, error) {
	i := TerminationIntent(s)
	if !i.IsValid() {
		return "", fmt.Errorf("unknown termination_intent: %q", s)
	}
	return i, nil
}

// IsTerminal reports whether s is a terminal status.
func IsTerminal(s Status) bool {
	return s == StatusStopped || s == StatusFailed || s == StatusExited
}

// CanStart reports whether a Start (Restart capability) may be invoked
// from s: only the terminal statuses stopped/failed/exited.
func CanStart(s Status) bool {
	return s == StatusStopped || s == StatusFailed || s == StatusExited
}

// CanStop reports whether Stop may be invoked from s: starting (cancel
// the start), running and unhealthy. stopping is a retry-only state
// handled by the stop operation, not a fresh Stop claim.
func CanStop(s Status) bool {
	return s == StatusStarting || s == StatusRunning || s == StatusUnhealthy
}

// CanTransition is the pure seven-state transition table (PLAN §1.1).
// It describes status-to-status legality only; intent-dependent
// stopping exits use ResolveStoppingExit, and process-existence
// classification uses FailureTarget. Terminal states have no outgoing
// transitions, so late ready/health writes from them are rejected.
func CanTransition(from, to Status) bool {
	switch from {
	case StatusStarting:
		return to == StatusRunning || to == StatusStopping || to == StatusFailed || to == StatusExited
	case StatusRunning:
		return to == StatusUnhealthy || to == StatusStopping || to == StatusExited
	case StatusUnhealthy:
		return to == StatusRunning || to == StatusStopping || to == StatusExited
	case StatusStopping:
		return to == StatusStopped || to == StatusFailed
	default: // terminal or unknown
		return false
	}
}

// CanMarkRunning reports whether a ready/MarkRunning write is legal
// from s: only the current generation's starting → running.
func CanMarkRunning(from Status) bool { return from == StatusStarting }

// ResolveStoppingExit maps a stopping exit to its final status by the
// persisted intent: user_stop/start_cancel → stopped,
// failure_teardown → failed. Empty or unknown intent is an error —
// the caller must use the conservative reconcile path, not guess.
func ResolveStoppingExit(intent TerminationIntent) (Status, error) {
	switch intent {
	case TerminationIntentUserStop, TerminationIntentStartCancel:
		return StatusStopped, nil
	case TerminationIntentFailureTeardown:
		return StatusFailed, nil
	default:
		return StatusStarting, fmt.Errorf("cannot resolve stopping exit with intent %q", string(intent))
	}
}

// ResolveExitTarget maps a process-exit fact observed in state s to
// its final status. While stopping, the persisted intent decides; in
// starting/running/unhealthy an exit with no stopping intent is a
// spontaneous exit. Terminal states reject late exit facts.
func ResolveExitTarget(s Status, intent TerminationIntent) (Status, error) {
	switch s {
	case StatusStopping:
		return ResolveStoppingExit(intent)
	case StatusStarting, StatusRunning, StatusUnhealthy:
		// Only an empty intent can represent a spontaneous exit. Any
		// non-empty intent (valid or unknown) means the exit fact is
		// not a plain spontaneous exit and must not be guessed.
		if intent != "" {
			return StatusExited, errors.New("exit fact with non-empty termination_intent observed outside stopping")
		}
		return StatusExited, nil
	default:
		return StatusExited, fmt.Errorf("exit fact rejected from terminal/unknown status %v", s)
	}
}

// FailureTarget classifies a startup/runtime failure by whether the
// process may have been created. A failure provably before process
// creation may land directly on failed. Any failure where the process
// may already exist must first enter stopping with
// failure_teardown — it must never become a directly Start-able
// failed record while a process could still be alive.
func FailureTarget(processMayExist bool) (Status, TerminationIntent) {
	if processMayExist {
		return StatusStopping, TerminationIntentFailureTeardown
	}
	return StatusFailed, ""
}
