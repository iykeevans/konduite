// Package executions tracks one agent's run on one task message: the state
// machine, the stored execution and its event history, and the API that
// starts and cancels runs.
package executions

import (
	"errors"
	"slices"
)

// Status is where an execution is in its lifecycle.
type Status string

// Execution statuses. awaiting_approval is part of the machine now; nothing
// enters it until SEC-006 adds approval enforcement.
const (
	StatusQueued           Status = "queued"
	StatusAwaitingApproval Status = "awaiting_approval"
	StatusRunning          Status = "running"
	StatusSucceeded        Status = "succeeded"
	StatusFailed           Status = "failed"
	StatusCancelled        Status = "cancelled"
)

// ErrInvalidTransition means the machine has no edge from one status to the
// other. Match it with errors.Is.
var ErrInvalidTransition = errors.New("executions: invalid status transition")

var transitions = map[Status][]Status{
	StatusQueued:           {StatusRunning, StatusAwaitingApproval, StatusCancelled, StatusFailed},
	StatusAwaitingApproval: {StatusQueued, StatusCancelled},
	StatusRunning:          {StatusSucceeded, StatusFailed, StatusCancelled},
}

// Transition returns nil if an execution may move from one status to another,
// and an error wrapping ErrInvalidTransition otherwise.
func Transition(from, to Status) error {
	if slices.Contains(transitions[from], to) {
		return nil
	}
	return ErrInvalidTransition
}

// IsTerminal reports whether no further transition leaves s.
func (s Status) IsTerminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCancelled
}

// Cancelable reports whether a cancel request may end an execution in s.
func Cancelable(s Status) bool {
	return !s.IsTerminal()
}
