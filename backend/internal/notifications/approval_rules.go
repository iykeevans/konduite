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

// KindApprovalRequested is the notification kind for a pending approval
// request that an owner or admin may decide.
const KindApprovalRequested = "approval_requested"

// resolveApprovalRequested tells the workspace's owners and admins, the same
// people who may decide, about a new request. A user who made the request is
// not told about it. The rows hold the approval id only; the payload is read
// from the request, never copied.
func resolveApprovalRequested(ctx context.Context, q *store.Queries, env contracts.Envelope) ([]Draft, error) {
	var ev contracts.ApprovalRequested
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return nil, nats.Permanent(fmt.Errorf("decode approval.requested: %w", err))
	}
	approvalID, err := uuid.Parse(ev.ApprovalID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("approval id: %w", err))
	}
	workspaceID, err := uuid.Parse(env.WorkspaceID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("workspace id: %w", err))
	}
	if _, err := q.GetApprovalRequest(ctx, approvalID); errors.Is(err, pgx.ErrNoRows) {
		return nil, nats.Permanent(fmt.Errorf("approval request %s not found", approvalID))
	} else if err != nil {
		return nil, fmt.Errorf("load approval request: %w", err)
	}
	managers, err := q.ListWorkspaceManagers(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list workspace managers: %w", err)
	}
	drafts := make([]Draft, 0, len(managers))
	for _, userID := range managers {
		if ev.RequestedByType == contracts.ApprovalRequestedRequestedByTypeUser && userID.String() == ev.RequestedByID {
			continue
		}
		drafts = append(drafts, Draft{UserID: userID, Kind: KindApprovalRequested, ResourceType: "approval", ResourceID: approvalID})
	}
	return drafts, nil
}
