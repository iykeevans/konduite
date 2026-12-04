package blockers

import (
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// CreatedEvent is the blocker.created event for b, to enqueue in the
// transaction that stored it. It leaves out the text: consumers load the
// blocker by id.
func CreatedEvent(b Blocker) events.Event {
	data := contracts.BlockerCreated{
		BlockerID: b.ID.String(),
		ProjectID: b.ProjectID.String(),
		RaisedBy:  contracts.BlockerActor{Type: contracts.BlockerCreatedRaisedByType(b.RaisedBy.Kind), ID: b.RaisedBy.ID.String()},
	}
	if b.ConversationID != nil {
		c := b.ConversationID.String()
		data.ConversationID = &c
	}
	return events.Event{
		Type:        "blocker.created",
		Version:     1,
		WorkspaceID: b.WorkspaceID,
		ProjectID:   &b.ProjectID,
		AggregateID: b.ID,
		Data:        data,
	}
}

// ResolvedEvent is the blocker.resolved event for a resolved b. It panics if b
// has no ResolvedBy.
func ResolvedEvent(b Blocker) events.Event {
	data := contracts.BlockerResolved{
		BlockerID:  b.ID.String(),
		ProjectID:  b.ProjectID.String(),
		ResolvedBy: contracts.BlockerResolver{Type: contracts.BlockerResolvedResolvedByType(b.ResolvedBy.Kind), ID: b.ResolvedBy.ID.String()},
	}
	if b.ConversationID != nil {
		c := b.ConversationID.String()
		data.ConversationID = &c
	}
	return events.Event{
		Type:        "blocker.resolved",
		Version:     1,
		WorkspaceID: b.WorkspaceID,
		ProjectID:   &b.ProjectID,
		AggregateID: b.ID,
		Data:        data,
	}
}
