package integrations

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

const (
	actionConnected    = "integration.connected"
	actionDisconnected = "integration.disconnected"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) CreateState(ctx context.Context, hash []byte, workspaceID, userID uuid.UUID, expiresAt time.Time) error {
	q := store.New(r.pool)
	if err := q.PurgeExpiredOAuthStates(ctx); err != nil {
		return err
	}
	return q.InsertOAuthState(ctx, store.InsertOAuthStateParams{
		StateHash: hash, WorkspaceID: workspaceID, UserID: userID, Provider: ProviderSlack, ExpiresAt: expiresAt,
	})
}

func (r postgresRepository) ConsumeState(ctx context.Context, hash []byte) (uuid.UUID, uuid.UUID, error) {
	row, err := store.New(r.pool).ConsumeOAuthState(ctx, store.ConsumeOAuthStateParams{StateHash: hash, Provider: ProviderSlack})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, ErrInvalidState
	}
	return row.WorkspaceID, row.UserID, err
}

func (r postgresRepository) Save(ctx context.Context, n NewIntegration) (Integration, error) {
	var out Integration
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.UpsertIntegration(ctx, store.UpsertIntegrationParams{
			WorkspaceID: n.WorkspaceID, Provider: n.Provider, ExternalID: n.ExternalID, ExternalName: n.ExternalName,
			BotUserID: n.BotUserID, Scopes: n.Scopes, TokenCiphertext: n.TokenCiphertext, InstalledBy: n.InstalledBy,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTeamTaken
		}
		if err != nil {
			return err
		}
		out = fromRow(row)
		return audit(ctx, q, row.WorkspaceID, n.InstalledBy, actionConnected, row.ID,
			map[string]string{"provider": row.Provider, "external_id": row.ExternalID, "external_name": row.ExternalName})
	})
	return out, err
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Stored, error) {
	row, err := store.New(r.pool).GetIntegration(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{}, ErrNotFound
	}
	if err != nil {
		return Stored{}, err
	}
	return Stored{Integration: fromRow(row), TokenCiphertext: row.TokenCiphertext}, nil
}

func (r postgresRepository) Delete(ctx context.Context, id, actorID uuid.UUID) error {
	return db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.DeleteIntegration(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return audit(ctx, q, row.WorkspaceID, actorID, actionDisconnected, id,
			map[string]string{"provider": row.Provider, "external_id": row.ExternalID, "external_name": row.ExternalName})
	})
}

func (r postgresRepository) MarkRevoked(ctx context.Context, id uuid.UUID) error {
	return db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.MarkIntegrationRevoked(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return auditlog.Write(ctx, q, auditlog.Entry{
			WorkspaceID: row.WorkspaceID, Actor: auditlog.Actor{Type: auditlog.ActorIntegration, ID: id},
			Action: auditlog.IntegrationRevoked, Resource: auditlog.Resource{Type: "integration", ID: id},
			Metadata: map[string]string{"provider": row.Provider, "external_id": row.ExternalID},
		})
	})
}

func audit(ctx context.Context, q *store.Queries, workspaceID, actorID uuid.UUID, action string, integrationID uuid.UUID, metadata any) error {
	return auditlog.Write(ctx, q, auditlog.Entry{
		WorkspaceID: workspaceID, Actor: auditlog.Actor{Type: auditlog.ActorUser, ID: actorID},
		Action: action, Resource: auditlog.Resource{Type: "integration", ID: integrationID}, Metadata: metadata,
	})
}

func fromRow(row store.Integration) Integration {
	return Integration{
		ID: row.ID, WorkspaceID: row.WorkspaceID, Provider: row.Provider, ExternalID: row.ExternalID,
		ExternalName: row.ExternalName, BotUserID: row.BotUserID, Scopes: row.Scopes, Health: row.Health,
		InstalledBy: row.InstalledBy, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
