package integrations

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

var healthTransitions, _ = otel.Meter("github.com/iykeevans/konduite/backend/internal/integrations").Int64Counter(
	"integration_health_transitions_total", metric.WithDescription("Integration status changes, by the status they moved to"))

// updateHealth applies change to the health of integration id inside q's
// transaction. The row is locked for the whole change. When the derived
// status moves, integration.health_changed goes into the same transaction's
// outbox. An integration that no longer exists has nothing to record and
// is not an error.
func updateHealth(ctx context.Context, q *store.Queries, integrationID uuid.UUID, change func(*Health)) error {
	if err := q.EnsureIntegrationHealth(ctx, integrationID); err != nil {
		return err
	}
	row, err := q.LockIntegrationHealth(ctx, integrationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	h := Health{RevokedAt: row.RevokedAt, LastEventAt: row.LastEventAt, LastErrorAt: row.LastErrorAt}
	if row.LastErrorCode != nil {
		h.LastErrorCode = *row.LastErrorCode
	}
	before := h.Status()
	change(&h)
	after := h.Status()

	if err := q.SaveIntegrationHealth(ctx, store.SaveIntegrationHealthParams{
		IntegrationID: integrationID, RevokedAt: h.RevokedAt, LastEventAt: h.LastEventAt,
		LastErrorAt: h.LastErrorAt, LastErrorCode: optionalString(h.LastErrorCode),
	}); err != nil {
		return err
	}
	if after == before {
		return nil
	}
	healthTransitions.Add(ctx, 1, metric.WithAttributes(attribute.String("status", string(after))))
	_, err = events.Enqueue(ctx, q, HealthChangedEvent(row.WorkspaceID, integrationID, after))
	return err
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// recordHealth runs updateHealth in its own transaction, for writers that
// have no transaction of their own (the inbound processor).
func recordHealth(ctx context.Context, pool *pgxpool.Pool, integrationID uuid.UUID, change func(*Health)) error {
	return db.WithTx(ctx, pool, func(ctx context.Context, tx pgx.Tx) error {
		return updateHealth(ctx, store.New(tx), integrationID, change)
	})
}

func (r postgresRepository) ListWithHealth(ctx context.Context, workspaceID uuid.UUID) ([]IntegrationStatus, error) {
	rows, err := store.New(r.pool).ListIntegrationsWithHealth(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]IntegrationStatus, 0, len(rows))
	for _, row := range rows {
		s := IntegrationStatus{
			Integration: Integration{
				ID: row.ID, WorkspaceID: workspaceID, Provider: row.Provider, ExternalID: row.ExternalID,
				ExternalName: row.ExternalName, CreatedAt: row.CreatedAt,
			},
			Health: Health{RevokedAt: row.RevokedAt, LastEventAt: row.LastEventAt, LastErrorAt: row.LastErrorAt},
		}
		if row.LastErrorCode != nil {
			s.Health.LastErrorCode = *row.LastErrorCode
		}
		out = append(out, s)
	}
	return out, nil
}
