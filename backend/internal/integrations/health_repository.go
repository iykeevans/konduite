package integrations

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

var healthTransitions, _ = otel.Meter("github.com/iykeevans/konduite/backend/internal/integrations").Int64Counter(
	"integration_health_transitions_total", metric.WithDescription("Integration status changes, by the status they moved to"))

// updateHealth applies change to the health of integration id inside q's
// transaction. The row is locked for the whole change and its health column
// is kept equal to the derived status. Moving into revoked also writes the
// integration.revoked audit row, whichever signal caused it. When the derived
// status moves, integration.health_changed goes into the same transaction's
// outbox. An integration that no longer exists has nothing to record and
// is not an error.
func updateHealth(ctx context.Context, q *store.Queries, integrationID uuid.UUID, change func(*Health)) error {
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
		IntegrationID: integrationID, Health: string(after), RevokedAt: h.RevokedAt, LastEventAt: h.LastEventAt,
		LastErrorAt: h.LastErrorAt, LastErrorCode: optionalString(h.LastErrorCode),
	}); err != nil {
		return err
	}
	if after == before {
		return nil
	}
	healthTransitions.Add(ctx, 1, metric.WithAttributes(attribute.String("status", string(after))))
	if after == StatusRevoked {
		if err := auditlog.Write(ctx, q, auditlog.Entry{
			WorkspaceID: row.WorkspaceID, Actor: auditlog.Actor{Type: auditlog.ActorIntegration, ID: integrationID},
			Action: auditlog.IntegrationRevoked, Resource: auditlog.Resource{Type: "integration", ID: integrationID},
			Metadata: map[string]string{"provider": row.Provider, "external_id": row.ExternalID},
		}); err != nil {
			return err
		}
	}
	_, err = events.Enqueue(ctx, q, HealthChangedEvent(row.WorkspaceID, integrationID, after))
	return err
}

// MarkRevoked revokes integration id from the outbound path. An integration
// that is already revoked, or gone, is left alone.
func (r postgresRepository) MarkRevoked(ctx context.Context, id uuid.UUID) error {
	return recordHealth(ctx, r.pool, id, func(h *Health) { h.Revoke(time.Now().UTC()) })
}

// MarkDegraded records a permanent outbound refusal. Revoked integrations
// stay revoked: the derived status ranks revoked above degraded.
func (r postgresRepository) MarkDegraded(ctx context.Context, id uuid.UUID, code string) error {
	at := time.Now().UTC()
	return recordHealth(ctx, r.pool, id, func(h *Health) { h.RecordFailure(at, code) })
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
