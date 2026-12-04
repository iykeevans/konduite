// Package presence tracks whether each runtime is online. The gateway calls
// Connected and Disconnected, heartbeat frames call Heartbeat, and the worker
// calls Sweep to catch runtimes that went quiet without closing. Every state
// change enqueues its runtime.connected or runtime.disconnected event in the
// same transaction.
package presence

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const (
	// DefaultTimeout is how long a runtime may go without a heartbeat. The
	// runtime sends one every 15s.
	DefaultTimeout = 45 * time.Second

	eventConnected    = "runtime.connected"
	eventDisconnected = "runtime.disconnected"
)

// Service records runtime presence.
type Service struct {
	pool    db.Beginner
	timeout time.Duration
}

// NewService returns a Service writing through pool. timeout is how stale a
// heartbeat may be before Sweep marks the runtime offline.
func NewService(pool db.Beginner, timeout time.Duration) *Service {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Service{pool: pool, timeout: timeout}
}

// Connected marks the runtime online and emits runtime.connected, even when
// it was already online: a reconnect is worth announcing.
func (s *Service) Connected(ctx context.Context, runtimeID uuid.UUID) error {
	return db.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := lockRuntime(ctx, q, runtimeID)
		if err != nil {
			return err
		}
		if err := q.MarkRuntimeOnline(ctx, runtimeID); err != nil {
			return fmt.Errorf("mark runtime online: %w", err)
		}
		return enqueueConnected(ctx, q, row.WorkspaceID, runtimeID)
	})
}

// Heartbeat refreshes the runtime's heartbeat time. It emits nothing while
// the runtime is online. A heartbeat from a runtime marked offline, by a
// sweep or by an old connection closing after a newer one took over on
// another API instance, brings it back online with a runtime.connected event.
func (s *Service) Heartbeat(ctx context.Context, runtimeID uuid.UUID) error {
	return db.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := lockRuntime(ctx, q, runtimeID)
		if err != nil {
			return err
		}
		if row.Status == "online" {
			if err := q.TouchRuntimeHeartbeat(ctx, runtimeID); err != nil {
				return fmt.Errorf("touch heartbeat: %w", err)
			}
			return nil
		}
		if err := q.MarkRuntimeOnline(ctx, runtimeID); err != nil {
			return fmt.Errorf("mark runtime online: %w", err)
		}
		return enqueueConnected(ctx, q, row.WorkspaceID, runtimeID)
	})
}

// Disconnected marks the runtime offline and emits runtime.disconnected with
// reason closed. It does nothing when the runtime is already offline, so a
// repeat call emits no second event.
func (s *Service) Disconnected(ctx context.Context, runtimeID uuid.UUID) error {
	return db.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		workspaceID, err := q.MarkRuntimeOffline(ctx, runtimeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("mark runtime offline: %w", err)
		}
		return offline(ctx, q, workspaceID, runtimeID, contracts.RuntimeDisconnectedReasonClosed)
	})
}

// Sweep marks every online runtime whose last heartbeat is older than the
// timeout offline, emitting runtime.disconnected with reason
// heartbeat_timeout for each, and returns how many it marked. Staleness is
// judged on the database clock, so API and worker clock skew does not matter.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	var n int
	err := db.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		rows, err := q.MarkStaleRuntimesOffline(ctx, s.timeout.Seconds())
		if err != nil {
			return fmt.Errorf("mark stale runtimes offline: %w", err)
		}
		for _, r := range rows {
			if err := offline(ctx, q, r.WorkspaceID, r.ID, contracts.RuntimeDisconnectedReasonHeartbeatTimeout); err != nil {
				return err
			}
		}
		n = len(rows)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func lockRuntime(ctx context.Context, q *store.Queries, runtimeID uuid.UUID) (store.LockRuntimePresenceRow, error) {
	row, err := q.LockRuntimePresence(ctx, runtimeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return row, errs.NotFound("runtime not found")
	}
	if err != nil {
		return row, fmt.Errorf("lock runtime: %w", err)
	}
	return row, nil
}

func offline(ctx context.Context, q *store.Queries, workspaceID, runtimeID uuid.UUID, reason contracts.RuntimeDisconnectedReason) error {
	if err := q.MarkRuntimeAgentsOffline(ctx, runtimeID); err != nil {
		return fmt.Errorf("mark runtime agents offline: %w", err)
	}
	_, err := events.Enqueue(ctx, q, events.Event{
		Type:        eventDisconnected,
		Version:     1,
		WorkspaceID: workspaceID,
		AggregateID: runtimeID,
		Data:        contracts.RuntimeDisconnected{RuntimeID: runtimeID.String(), Reason: reason},
	})
	return err
}

func enqueueConnected(ctx context.Context, q *store.Queries, workspaceID, runtimeID uuid.UUID) error {
	_, err := events.Enqueue(ctx, q, events.Event{
		Type:        eventConnected,
		Version:     1,
		WorkspaceID: workspaceID,
		AggregateID: runtimeID,
		Data:        contracts.RuntimeConnected{RuntimeID: runtimeID.String()},
	})
	return err
}
