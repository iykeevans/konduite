package deliveries

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const (
	messageDeliveryFailed = "message.delivery_failed"

	reasonMaxAttempts = "max_attempts"
	reasonExpired     = "expired"
)

// SweepConfig sets what the sweeper treats as overdue. All times are
// measured on the database clock.
type SweepConfig struct {
	Interval    time.Duration
	AckTimeout  time.Duration
	MaxAttempts int
	PendingTTL  time.Duration
	BatchSize   int
}

// SweepResult counts what one sweep changed.
type SweepResult struct {
	Requeued int
	Failed   int
}

type outcome int

const (
	outcomeRequeue outcome = iota
	outcomeFail
)

// decide says what to do with a delivery the claim query returned. A sent
// row whose ack is overdue gets another push until it has had maxAttempts;
// a pending row can only have been claimed for waiting past the TTL.
func decide(ackOverdue bool, attempts int32, maxAttempts int) (outcome, string) {
	if !ackOverdue {
		return outcomeFail, reasonExpired
	}
	if int(attempts) >= maxAttempts {
		return outcomeFail, reasonMaxAttempts
	}
	return outcomeRequeue, ""
}

// Sweeper retries sent deliveries that were never acknowledged and fails
// the ones that have run out of attempts or waited too long. A runtime that
// is offline is not pushed to, so its pending rows only age toward the TTL;
// they are sent when it reconnects.
type Sweeper struct {
	pool    db.Beginner
	cfg     SweepConfig
	logger  *slog.Logger
	metrics *metrics
}

// NewSweeper returns a sweeper writing through pool. A nil logger uses
// slog.Default().
func NewSweeper(pool db.Beginner, cfg SweepConfig, logger *slog.Logger, opts ...Option) *Sweeper {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = batchSize
	}
	return &Sweeper{pool: pool, cfg: cfg, logger: logger, metrics: newMetrics(newOptions(opts...).meterProvider)}
}

// SweepOnce handles every overdue delivery, one locked batch per
// transaction. A requeued row goes back to pending under its recorded frame
// id and a runtime.deliver wake-up is enqueued; a failed row gets a
// message.delivery_failed event. Each row's change and its event commit
// together. Concurrent sweeps skip each other's locked rows.
func (s *Sweeper) SweepOnce(ctx context.Context) (SweepResult, error) {
	var total SweepResult
	for {
		var res SweepResult
		var failedByReason map[string]int64
		var claimed int
		err := db.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
			res, failedByReason = SweepResult{}, map[string]int64{}
			q := store.New(tx)
			rows, err := q.ClaimStaleDeliveries(ctx, store.ClaimStaleDeliveriesParams{
				AckTimeoutSecs: s.cfg.AckTimeout.Seconds(),
				PendingTtlSecs: s.cfg.PendingTTL.Seconds(),
				RowLimit:       int32(min(s.cfg.BatchSize, batchSize)), //nolint:gosec // capped at batchSize, far below MaxInt32
			})
			if err != nil {
				return fmt.Errorf("claim stale deliveries: %w", err)
			}
			claimed = len(rows)
			var requeued []store.ClaimStaleDeliveriesRow
			for _, r := range rows {
				act, reason := decide(r.AckOverdue, r.Attempts, s.cfg.MaxAttempts)
				if act == outcomeRequeue {
					if err := q.RequeueDelivery(ctx, r.ID); err != nil {
						return fmt.Errorf("requeue delivery: %w", err)
					}
					requeued = append(requeued, r)
					continue
				}
				if err := q.FailDelivery(ctx, store.FailDeliveryParams{ID: r.ID, Reason: &reason}); err != nil {
					return fmt.Errorf("fail delivery: %w", err)
				}
				if err := enqueueFailed(ctx, q, r, reason); err != nil {
					return err
				}
				res.Failed++
				failedByReason[reason]++
			}
			if err := enqueueWakeUps(ctx, q, requeued); err != nil {
				return err
			}
			res.Requeued = len(requeued)
			return nil
		})
		if err != nil {
			s.metrics.fail(ctx, stageSweep)
			return total, err
		}
		s.metrics.observeSweep(ctx, int64(res.Requeued), failedByReason)
		total.Requeued += res.Requeued
		total.Failed += res.Failed
		if claimed < min(s.cfg.BatchSize, batchSize) {
			return total, nil
		}
	}
}

func enqueueFailed(ctx context.Context, q *store.Queries, r store.ClaimStaleDeliveriesRow, reason string) error {
	_, err := events.Enqueue(ctx, q, events.Event{
		Type:        messageDeliveryFailed,
		Version:     1,
		WorkspaceID: r.WorkspaceID,
		ProjectID:   r.ProjectID,
		AggregateID: r.MessageID,
		Data: contracts.MessageDeliveryFailed{
			DeliveryID:     r.ID.String(),
			MessageID:      r.MessageID.String(),
			ConversationID: r.ConversationID.String(),
			RuntimeID:      r.RuntimeID.String(),
			RecipientType:  contracts.MessageDeliveryFailedRecipientType(r.RecipientType),
			RecipientID:    r.RecipientID.String(),
			Reason:         contracts.MessageDeliveryFailedReason(reason),
			Attempts:       int(r.Attempts),
		},
	})
	return err
}

func enqueueWakeUps(ctx context.Context, q *store.Queries, requeued []store.ClaimStaleDeliveriesRow) error {
	type key struct{ runtime, message uuid.UUID }
	var order []key
	groups := map[key][]store.ClaimStaleDeliveriesRow{}
	for _, r := range requeued {
		k := key{*r.RuntimeID, r.MessageID}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	for _, k := range order {
		g := groups[k]
		ids := make([]string, len(g))
		for i, r := range g {
			ids[i] = r.ID.String()
		}
		if _, err := events.Enqueue(ctx, q, events.Event{
			Type:        runtimeDeliver,
			Version:     1,
			WorkspaceID: g[0].WorkspaceID,
			ProjectID:   g[0].ProjectID,
			AggregateID: g[0].MessageID,
			Subject:     NotifySubject(k.runtime),
			Data: contracts.RuntimeDeliver{
				RuntimeID:      k.runtime.String(),
				MessageID:      g[0].MessageID.String(),
				ConversationID: g[0].ConversationID.String(),
				SequenceNumber: int(g[0].SequenceNumber),
				DeliveryIds:    ids,
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

// Run sweeps on every tick until ctx ends. A failed sweep is logged and
// retried on the next tick; Run returns nil when ctx ends.
func (s *Sweeper) Run(ctx context.Context, ticks <-chan time.Time) error {
	return runLoop(ctx, ticks, s.SweepOnce, s.logger)
}

// RunEvery is Run on a ticker of the configured interval.
func (s *Sweeper) RunEvery(ctx context.Context) error {
	t := time.NewTicker(s.cfg.Interval)
	defer t.Stop()
	return s.Run(ctx, t.C)
}

func runLoop(ctx context.Context, ticks <-chan time.Time, sweep func(context.Context) (SweepResult, error), logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
			res, err := sweep(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				logger.ErrorContext(ctx, "delivery sweep failed", "error", err)
				continue
			}
			if res.Requeued > 0 || res.Failed > 0 {
				logger.InfoContext(ctx, "deliveries swept", "requeued", res.Requeued, "failed", res.Failed)
			}
		}
	}
}
