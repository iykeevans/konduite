package deliveries

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type pgPushStore struct{ q *store.Queries }

func (s pgPushStore) ListUnacked(ctx context.Context, runtimeID uuid.UUID, statuses []string, after position, limit int) ([]store.ListUnackedDeliveriesRow, error) {
	return s.q.ListUnackedDeliveries(ctx, store.ListUnackedDeliveriesParams{
		RuntimeID:         &runtimeID,
		Statuses:          statuses,
		AfterConversation: after.conversation,
		AfterSequence:     after.sequence,
		AfterID:           after.id,
		RowLimit:          int32(min(limit, batchSize)), //nolint:gosec // limit is capped at batchSize, far below MaxInt32
	})
}

func (s pgPushStore) MarkSent(ctx context.Context, runtimeID uuid.UUID, ids []uuid.UUID, frameID uuid.UUID) error {
	return s.q.MarkDeliveriesSent(ctx, store.MarkDeliveriesSentParams{RuntimeID: &runtimeID, Ids: ids, FrameID: &frameID})
}

func (s pgPushStore) ListUnackedDecisions(ctx context.Context, runtimeID uuid.UUID, includeSent bool, after decisionPosition, limit int) ([]store.ExecutionDecision, error) {
	return s.q.ListUnackedExecutionDecisions(ctx, store.ListUnackedExecutionDecisionsParams{
		RuntimeID:      runtimeID,
		IncludeSent:    includeSent,
		AfterCreatedAt: after.created,
		AfterID:        after.id,
		RowLimit:       int32(min(limit, batchSize)), //nolint:gosec // limit is capped at batchSize, far below MaxInt32
	})
}

func (s pgPushStore) MarkDecisionSent(ctx context.Context, runtimeID uuid.UUID, id uuid.UUID) error {
	return s.q.MarkExecutionDecisionsSent(ctx, store.MarkExecutionDecisionsSentParams{RuntimeID: runtimeID, Ids: []uuid.UUID{id}})
}

// NewPusher returns the gateway Deliverer that pushes deliveries over each
// runtime connection. A nil logger uses slog.Default().
func NewPusher(db store.DBTX, logger *slog.Logger, opts ...Option) *Pusher {
	return newPusher(pgPushStore{store.New(db)}, logger, opts...)
}

// Connected implements gateway.ConnectionObserver: it starts the connection's
// push loop, whose first pass sends the runtime's unacknowledged backlog.
func (p *Pusher) Connected(ctx context.Context, c *gateway.Conn) {
	p.attach(ctx, c.RuntimeID, c)
}

// Notify implements gateway.Deliverer. The wake-up carries no data worth
// trusting; it only tells the loop to look at the database again.
func (p *Pusher) Notify(_ context.Context, c *gateway.Conn, _ nats.Msg) {
	if s := p.session(c); s != nil {
		s.kick()
	}
}

func (s pgPushStore) ListUnackedCancels(ctx context.Context, runtimeID uuid.UUID, includeSent bool, after decisionPosition, limit int) ([]store.ExecutionCancel, error) {
	return s.q.ListUnackedExecutionCancels(ctx, store.ListUnackedExecutionCancelsParams{
		RuntimeID:      runtimeID,
		IncludeSent:    includeSent,
		AfterCreatedAt: after.created,
		AfterID:        after.id,
		RowLimit:       int32(min(limit, batchSize)), //nolint:gosec // limit is capped at batchSize, far below MaxInt32
	})
}

func (s pgPushStore) MarkCancelSent(ctx context.Context, runtimeID uuid.UUID, id uuid.UUID) error {
	return s.q.MarkExecutionCancelsSent(ctx, store.MarkExecutionCancelsSentParams{RuntimeID: runtimeID, Ids: []uuid.UUID{id}})
}
