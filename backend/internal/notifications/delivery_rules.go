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

// KindDeliveryFailed is the notification kind for a message the delivery
// sweeper gave up on.
const KindDeliveryFailed = "delivery_failed"

// resolveDeliveryFailed tells the sender: a user sender directly, an agent or
// runtime sender through the owner of its runtime. A sender with nobody left
// to tell (the agent or runtime was deleted) gets no notification.
func resolveDeliveryFailed(ctx context.Context, q *store.Queries, env contracts.Envelope) ([]Draft, error) {
	var ev contracts.MessageDeliveryFailed
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return nil, nats.Permanent(fmt.Errorf("decode message.delivery_failed: %w", err))
	}
	messageID, err := uuid.Parse(ev.MessageID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("message id: %w", err))
	}
	if _, err := q.GetMessageForRouting(ctx, messageID); errors.Is(err, pgx.ErrNoRows) {
		return nil, nats.Permanent(fmt.Errorf("message %s not found", messageID))
	} else if err != nil {
		return nil, fmt.Errorf("load message: %w", err)
	}
	user, err := q.GetMessageSenderUser(ctx, messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load message sender: %w", err)
	}
	return []Draft{{UserID: user, Kind: KindDeliveryFailed, ResourceType: "message", ResourceID: messageID}}, nil
}
