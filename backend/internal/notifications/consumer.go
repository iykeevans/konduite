package notifications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/log"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

const durable = "notifications"

// ConsumerSpec is the durable consumer the notifications consumer runs on. It
// subscribes to every event type that has a rule. A nil logger uses
// slog.Default().
func ConsumerSpec(logger *slog.Logger) nats.ConsumerSpec {
	return nats.ConsumerSpec{Durable: durable, FilterSubjects: ruleSubjects(), Logger: logger}
}

// Consumer writes notifications for the events that have a rule.
type Consumer struct {
	pool   db.Beginner
	logger *slog.Logger
}

// NewConsumer returns a consumer writing through pool. A nil logger uses
// slog.Default().
func NewConsumer(pool db.Beginner, logger *slog.Logger) *Consumer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Consumer{pool: pool, logger: logger}
}

// Handle writes the notifications one event causes. It is a nats.Handler.
//
// The dedupe is UNIQUE (user_id, event_id) on the envelope id, which a replay
// keeps, so a redelivered event inserts nothing. An event that fails its
// schema, has no rule, or points at a missing resource is permanent and goes
// to the DLQ.
func (c *Consumer) Handle(ctx context.Context, d nats.Delivery) error {
	env, err := validate.Event(d.Data)
	if err != nil {
		return nats.Permanent(err)
	}
	rule, ok := rules[env.Type]
	if !ok || env.Version != 1 {
		return nats.Permanent(fmt.Errorf("no notification rule for %s v%d", env.Type, env.Version))
	}
	eventID, err := uuid.Parse(env.ID)
	if err != nil {
		return nats.Permanent(fmt.Errorf("event id: %w", err))
	}
	workspaceID, err := uuid.Parse(env.WorkspaceID)
	if err != nil {
		return nats.Permanent(fmt.Errorf("workspace id: %w", err))
	}
	ctx = log.WithCorrelationID(ctx, env.CorrelationID)

	created := 0
	err = db.WithTx(ctx, c.pool, func(ctx context.Context, tx pgx.Tx) error {
		created = 0
		q := store.New(tx)
		drafts, err := rule.Resolve(ctx, q, env)
		if err != nil {
			return err
		}
		for _, dr := range drafts {
			n, err := q.InsertNotification(ctx, store.InsertNotificationParams{
				WorkspaceID: workspaceID, UserID: dr.UserID, EventID: eventID, EventType: env.Type,
				Kind: dr.Kind, ResourceType: dr.ResourceType, ResourceID: dr.ResourceID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("insert notification: %w", err)
			}
			if _, err := events.Enqueue(ctx, q, events.Event{
				Type: "notification.created", Version: 1, WorkspaceID: workspaceID, AggregateID: n.ID, CausationID: &eventID,
				Data: contracts.NotificationCreated{NotificationID: n.ID.String(), UserID: dr.UserID.String()},
			}); err != nil {
				return err
			}
			created++
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.logger.InfoContext(ctx, "notifications written", "event_id", d.EventID, "event_type", env.Type, "new_notifications", created)
	return nil
}
