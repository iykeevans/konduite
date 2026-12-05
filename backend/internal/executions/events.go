package executions

import (
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// CreatedEvent is agent_execution.created for e, enqueued in the transaction
// that stored it. The conversation id in the payload is what the conversation
// stream filters on.
func CreatedEvent(e Execution, requestedBy uuid.UUID) events.Event {
	return events.Event{
		Type:        "agent_execution.created",
		Version:     1,
		WorkspaceID: e.WorkspaceID,
		ProjectID:   e.ProjectID,
		AggregateID: e.ID,
		Data: contracts.AgentExecutionCreated{
			ExecutionID:    e.ID.String(),
			ConversationID: e.ConversationID.String(),
			MessageID:      e.MessageID.String(),
			AgentID:        e.AgentID.String(),
			CorrelationID:  e.CorrelationID.String(),
			Status:         contracts.AgentExecutionCreatedStatus(e.Status),
			RequestedBy:    requestedBy.String(),
		},
	}
}

// UpdatedEvent is agent_execution.updated for e after a move from previous.
func UpdatedEvent(e Execution, previous Status) events.Event {
	return UpdatedEventWithReason(e, previous, "")
}

// UpdatedEventWithReason is UpdatedEvent carrying the reason the run failed.
func UpdatedEventWithReason(e Execution, previous Status, reason FailureReason) events.Event {
	var why *contracts.AgentExecutionUpdatedReason
	if reason != "" {
		r := contracts.AgentExecutionUpdatedReason(reason)
		why = &r
	}
	return events.Event{
		Type:        "agent_execution.updated",
		Version:     1,
		WorkspaceID: e.WorkspaceID,
		ProjectID:   e.ProjectID,
		AggregateID: e.ID,
		Data: contracts.AgentExecutionUpdated{
			ExecutionID:    e.ID.String(),
			ConversationID: e.ConversationID.String(),
			MessageID:      e.MessageID.String(),
			AgentID:        e.AgentID.String(),
			CorrelationID:  e.CorrelationID.String(),
			PreviousStatus: contracts.AgentExecutionUpdatedPreviousStatus(previous),
			Status:         contracts.AgentExecutionUpdatedStatus(e.Status),
			Reason:         why,
		},
	}
}
