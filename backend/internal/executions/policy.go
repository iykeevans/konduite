package executions

import "github.com/iykeevans/konduite/backend/internal/audit"

// Mode says whether a run waits for an owner's approval before it runs.
type Mode string

// Approval modes. required is the default (ADR-009).
const (
	ModeRequired Mode = "required"
	ModeAuto     Mode = "auto"
)

// Effective is the stricter of the workspace policy and the runtime's local
// mode: a run is automatic only when both allow it. An empty or unknown value
// counts as required, so a missing setting never loosens the gate.
func Effective(workspace, runtime Mode) Mode {
	if workspace == ModeAuto && runtime == ModeAuto {
		return ModeAuto
	}
	return ModeRequired
}

// InitialStatus is the status a new run starts in for an effective mode.
func InitialStatus(m Mode) Status {
	if m == ModeAuto {
		return StatusQueued
	}
	return StatusAwaitingApproval
}

// Decision is an owner's answer to a waiting run.
type Decision struct {
	// To is the status the decision moves the run to.
	To Status
	// Action is the audit kind written with the change.
	Action string
}

// ApproveDecision releases a waiting run to the runtime.
var ApproveDecision = Decision{To: StatusQueued, Action: audit.ApprovalGranted}

// DenyDecision cancels a waiting run.
var DenyDecision = Decision{To: StatusCancelled, Action: audit.ApprovalDenied}

// Allows reports whether the decision may apply to a run in status from. A
// run already in the target status is a no-op, so a repeated decision is
// safe; any other status is refused.
func (d Decision) Allows(from Status) bool {
	return from == d.To || from == StatusAwaitingApproval
}
