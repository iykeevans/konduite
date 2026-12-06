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
// acknowledged, and an execution decision with that id as acked, and enqueues
// one message.acknowledged event per delivery row that changed, in the same
// transaction. The runtime id comes from the verified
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
		// Frame ids are unique, so a decision or cancel frame matches no delivery
		// and the reverse, and at most one of the writes changes anything.
		if _, err := q.AcknowledgeExecutionDecision(ctx, store.AcknowledgeExecutionDecisionParams{ID: frameID, RuntimeID: runtimeID}); err != nil {
			return fmt.Errorf("acknowledge decision: %w", err)
		}
		if _, err := q.AcknowledgeExecutionCancel(ctx, store.AcknowledgeExecutionCancelParams{ID: frameID, RuntimeID: runtimeID}); err != nil {
			return fmt.Errorf("acknowledge cancel: %w", err)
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

// ReconcileInFlight treats each frame a runtime reports as held or running as
// received, so the sweeper stops resending or failing it. A runtime holds a
// frame only after recording it, so this is the same mark as an ack and goes
// through Acknowledge. It returns the number of deliveries that changed. A
// frame that is already acked, or belongs to another runtime, changes nothing.
func (a *Acknowledger) ReconcileInFlight(ctx context.Context, runtimeID uuid.UUID, frameIDs []uuid.UUID) (int, error) {
	total := 0
	for _, frameID := range frameIDs {
		n, err := a.Acknowledge(ctx, runtimeID, frameID)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

// HandleReconcile is the gateway.FrameHandler for runtime.reconcile. The
// runtime id comes from the verified connection, as for acks.
func (a *Acknowledger) HandleReconcile(ctx context.Context, c *gateway.Conn, f contracts.Frame) error {
	var rec contracts.RuntimeReconcile
	if err := json.Unmarshal(f.Data, &rec); err != nil {
		a.metrics.fail(ctx, stageAck)
		return fmt.Errorf("decode %s: %w", FrameReconcile, err)
	}
	ids := make([]uuid.UUID, 0, len(rec.InFlight))
	for _, s := range rec.InFlight {
		id, err := uuid.Parse(s)
		if err != nil {
			a.metrics.fail(ctx, stageAck)
			return fmt.Errorf("%s frame id: %w", FrameReconcile, err)
		}
		ids = append(ids, id)
	}
	_, err := a.ReconcileInFlight(ctx, c.RuntimeID, ids)
	return err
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
