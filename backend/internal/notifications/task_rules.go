package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

// KindTaskAssigned is the notification kind for a task assigned to a user.
const KindTaskAssigned = "task_assigned"

// taskAssignedRecipient is the user to tell about ev: the assignee when it
// is a user other than the person who assigned it. Agents have no inbox.
func taskAssignedRecipient(ev contracts.TaskAssigned) (uuid.UUID, bool, error) {
	assignee, err := uuid.Parse(ev.AssigneeID)
	if err != nil {
		return uuid.Nil, false, fmt.Errorf("assignee id: %w", err)
	}
	if ev.AssigneeType != contracts.TaskAssignedAssigneeTypeUser {
		return uuid.Nil, false, nil
	}
	if ev.AssignedBy == ev.AssigneeID {
		return uuid.Nil, false, nil
	}
	return assignee, true, nil
}

func resolveTaskAssigned(ctx context.Context, q *store.Queries, env contracts.Envelope) ([]Draft, error) {
	var ev contracts.TaskAssigned
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return nil, nats.Permanent(fmt.Errorf("decode task.assigned: %w", err))
	}
	taskID, err := uuid.Parse(ev.TaskID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("task id: %w", err))
	}
	recipient, ok, err := taskAssignedRecipient(ev)
	if err != nil {
		return nil, nats.Permanent(err)
	}
	if !ok {
		return nil, nil
	}
	if _, err := q.GetTask(ctx, taskID); errors.Is(err, pgx.ErrNoRows) {
		return nil, nats.Permanent(fmt.Errorf("task %s not found", taskID))
	} else if err != nil {
		return nil, fmt.Errorf("load task: %w", err)
	}
	return []Draft{{UserID: recipient, Kind: KindTaskAssigned, ResourceType: "task", ResourceID: taskID}}, nil
}
