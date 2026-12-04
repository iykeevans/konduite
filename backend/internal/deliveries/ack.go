package deliveries

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const messageAcknowledged = "message.acknowledged"

// Acknowledger records a runtime's receipt of a pushed frame.
type Acknowledger struct {
	pool    db.Beginner
	metrics *metrics
}

// NewAcknowledger returns an Acknowledger writing through pool.
func NewAcknowledger(pool db.Beginner, opts ...Option) *Acknowledger {
	return &Acknowledger{pool: pool, metrics: newMetrics(newOptions(opts...).meterProvider)}
}

// Acknowledge marks the runtime's deliveries sent under frameID as
// acknowledged and enqueues one message.acknowledged event per row that
// changed, in the same transaction. The runtime id comes from the verified
// connection, so a runtime can only acknowledge its own rows. A repeat ack,
// or an unknown frame id, changes nothing and returns 0.
func (a *Acknowledger) Acknowledge(ctx context.Context, runtimeID, frameID uuid.UUID) (int, error) {
	var n int
	var acked []store.MessageDelivery
	err := db.WithTx(ctx, a.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		rows, err := q.AcknowledgeDeliveries(ctx, store.AcknowledgeDeliveriesParams{RuntimeID: &runtimeID, FrameID: &frameID})
		if err != nil {
			return fmt.Errorf("acknowledge deliveries: %w", err)
		}
		for _, r := range rows {
			if _, err := events.Enqueue(ctx, q, events.Event{
				Type:        messageAcknowledged,
				Version:     1,
				WorkspaceID: r.WorkspaceID,
				AggregateID: r.MessageID,
				Data: contracts.MessageAcknowledged{
					DeliveryID:     r.ID.String(),
					MessageID:      r.MessageID.String(),
					ConversationID: r.ConversationID.String(),
					RuntimeID:      runtimeID.String(),
					RecipientType:  contracts.MessageAcknowledgedRecipientType(r.RecipientType),
					RecipientID:    r.RecipientID.String(),
				},
			}); err != nil {
				return err
			}
		}
		n = len(rows)
		acked = rows
		return nil
	})
	if err != nil {
		a.metrics.fail(ctx, stageAck)
		return 0, err
	}
	a.metrics.observeAcked(acked)
	return n, nil
}

// HandleEventAck is the gateway.FrameHandler for runtime.event_ack. A bad
// payload or a database error closes the connection; an ack for a frame that
// matches nothing is harmless and ignored.
func (a *Acknowledger) HandleEventAck(ctx context.Context, c *gateway.Conn, f contracts.Frame) error {
	var ack contracts.RuntimeEventAck
	if err := json.Unmarshal(f.Data, &ack); err != nil {
		a.metrics.fail(ctx, stageAck)
		return fmt.Errorf("decode %s: %w", FrameEventAck, err)
	}
	frameID, err := uuid.Parse(ack.EventID)
	if err != nil {
		a.metrics.fail(ctx, stageAck)
		return fmt.Errorf("%s event id: %w", FrameEventAck, err)
	}
	_, err = a.Acknowledge(ctx, c.RuntimeID, frameID)
	return err
}
