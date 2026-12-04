package tasks

import (
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// CreatedEvent is the task.created event for t, to enqueue in the
// transaction that stored it. It carries ids and status, not the title or
// description: consumers load the task by id.
func CreatedEvent(t Task) events.Event {
	data := contracts.TaskCreated{
		TaskID:         t.ID.String(),
		ProjectID:      t.ProjectID.String(),
		ConversationID: conversationID(t),
		Status:         contracts.TaskCreatedStatus(t.Status),
		CreatedBy:      t.CreatedBy.String(),
	}
	return event("task.created", t, data)
}

// UpdatedEvent is the task.updated event for t after changing the named
// fields.
func UpdatedEvent(t Task, changed []string) events.Event {
	elems := make([]contracts.TaskUpdatedChangedElem, len(changed))
	for i, c := range changed {
		elems[i] = contracts.TaskUpdatedChangedElem(c)
	}
	data := contracts.TaskUpdated{
		TaskID:         t.ID.String(),
		ProjectID:      t.ProjectID.String(),
		ConversationID: conversationID(t),
		Status:         contracts.TaskUpdatedStatus(t.Status),
		Changed:        elems,
	}
	return event("task.updated", t, data)
}

// AssignedEvent is the task.assigned event for t, which must have an
// assignee, set by assignedBy.
func AssignedEvent(t Task, assignedBy uuid.UUID) events.Event {
	data := contracts.TaskAssigned{
		TaskID:       t.ID.String(),
		ProjectID:    t.ProjectID.String(),
		AssigneeType: contracts.TaskAssignedAssigneeType(t.Assignee.Type),
		AssigneeID:   t.Assignee.ID.String(),
		AssignedBy:   assignedBy.String(),
	}
	return event("task.assigned", t, data)
}

func event(typ string, t Task, data any) events.Event {
	project := t.ProjectID
	return events.Event{
		Type:        typ,
		Version:     1,
		WorkspaceID: t.WorkspaceID,
		ProjectID:   &project,
		AggregateID: t.ID,
		Data:        data,
	}
}

func conversationID(t Task) *string {
	if t.ConversationID == nil {
		return nil
	}
	s := t.ConversationID.String()
	return &s
}
