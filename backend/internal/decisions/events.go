package decisions

import (
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// createdEvent is the decision.created event for d, to enqueue in the
// transaction that stored it. It carries ids only: consumers read the
// decision by id.
func createdEvent(d Decision) events.Event {
	return events.Event{
		Type:        "decision.created",
		Version:     1,
		WorkspaceID: d.WorkspaceID,
		ProjectID:   &d.ProjectID,
		AggregateID: d.ID,
		Data: contracts.DecisionCreated{
			DecisionID: d.ID.String(), ProjectID: d.ProjectID.String(), CreatedBy: d.CreatedBy.String(),
		},
	}
}

// resolvedEvent is the decision.resolved event for the now-resolved d.
func resolvedEvent(d Decision) events.Event {
	data := contracts.DecisionResolved{
		DecisionID: d.ID.String(), ProjectID: d.ProjectID.String(),
		Status: contracts.DecisionResolvedStatus(d.Status), ResolvedBy: d.ResolvedBy.String(),
	}
	if d.AcceptedProposalID != nil {
		id := d.AcceptedProposalID.String()
		data.AcceptedProposalID = &id
	}
	return events.Event{
		Type:        "decision.resolved",
		Version:     1,
		WorkspaceID: d.WorkspaceID,
		ProjectID:   &d.ProjectID,
		AggregateID: d.ID,
		Data:        data,
	}
}
