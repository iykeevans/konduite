package activity

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/store"
)

// KindMessageCreated is the kind of a message posted in a project conversation.
const KindMessageCreated = "message.created"

const maxRows = 1000

type messageSource struct {
	pool *pgxpool.Pool
}

func (messageSource) Name() string { return "messages" }

func (s messageSource) List(ctx context.Context, projectID uuid.UUID, before Position, limit int) ([]Item, error) {
	rows, err := store.New(s.pool).ListProjectMessageActivity(ctx, store.ListProjectMessageActivityParams{
		ProjectID: &projectID, BeforeCreatedAt: before.OccurredAt, BeforeID: before.ID,
		RowLimit: int32(min(limit, maxRows)), //nolint:gosec // bounded by maxRows
	})
	if err != nil {
		return nil, err
	}
	items := make([]Item, len(rows))
	for i, r := range rows {
		details := map[string]any{"conversation_id": r.ConversationID, "message_type": r.MessageType}
		if r.ParentID != nil {
			details["parent_id"] = *r.ParentID
		}
		items[i] = Item{
			ID: r.ID, Kind: KindMessageCreated, OccurredAt: r.CreatedAt,
			ActorType: r.SenderType, ActorID: r.SenderID,
			ResourceType: "message", ResourceID: r.ID, Details: details,
		}
	}
	return items, nil
}
