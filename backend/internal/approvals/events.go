package approvals

import (
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// requestedEvent is approval.requested for r, enqueued in the transaction that
// stored it. It carries ids and the kind only.
func requestedEvent(r Request) events.Event {
	return events.Event{
		Type:        "approval.requested",
		Version:     1,
		WorkspaceID: r.WorkspaceID,
		ProjectID:   &r.ProjectID,
		AggregateID: r.ID,
		Data: contracts.ApprovalRequested{
			ApprovalID:      r.ID.String(),
			ProjectID:       r.ProjectID.String(),
			Kind:            r.Kind,
			RequestedByType: contracts.ApprovalRequestedRequestedByType(r.RequestedByType),
			RequestedByID:   r.RequestedByID.String(),
		},
	}
}

// decidedEvent is approval.decided for r after it reached a final status.
func decidedEvent(r Request) events.Event {
	data := contracts.ApprovalDecided{
		ApprovalID: r.ID.String(),
		ProjectID:  r.ProjectID.String(),
		Kind:       r.Kind,
		Status:     contracts.ApprovalDecidedStatus(r.Status),
	}
	if r.DecidedBy != nil {
		id := r.DecidedBy.String()
		data.DecidedBy = &id
	}
	return events.Event{
		Type:        "approval.decided",
		Version:     1,
		WorkspaceID: r.WorkspaceID,
		ProjectID:   &r.ProjectID,
		AggregateID: r.ID,
		Data:        data,
	}
}
