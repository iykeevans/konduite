package runtimes

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) Create(ctx context.Context, n NewRuntime) (Runtime, uuid.UUID, error) {
	var (
		rt     store.AgentRuntimeInstance
		credID uuid.UUID
	)
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		var err error
		rt, err = q.InsertRuntime(ctx, store.InsertRuntimeParams{WorkspaceID: n.WorkspaceID, OwnerID: n.OwnerID, Name: n.Name})
		if err != nil {
			return err
		}
		cred, err := q.InsertRuntimeCredential(ctx, store.InsertRuntimeCredentialParams{RuntimeID: rt.ID, SecretHash: n.SecretHash})
		if err != nil {
			return err
		}
		credID = cred.ID
		return auditlog.Write(ctx, q, auditlog.Entry{
			WorkspaceID: rt.WorkspaceID, Actor: auditlog.Actor{Type: auditlog.ActorUser, ID: n.OwnerID},
			Action: auditlog.RuntimeRegistered, Resource: auditlog.Resource{Type: "runtime", ID: rt.ID},
		})
	})
	if err != nil {
		return Runtime{}, uuid.Nil, err
	}
	return Runtime{
		ID: rt.ID, WorkspaceID: rt.WorkspaceID, OwnerID: rt.OwnerID, Name: rt.Name, CreatedAt: rt.CreatedAt, UpdatedAt: rt.UpdatedAt,
	}, credID, nil
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Runtime, error) {
	row, err := store.New(r.pool).GetRuntime(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Runtime{}, ErrNotFound
	}
	if err != nil {
		return Runtime{}, err
	}
	return Runtime(row), nil
}

func (r postgresRepository) List(ctx context.Context, f ListFilter) ([]Runtime, error) {
	params := store.ListRuntimesParams{WorkspaceID: f.WorkspaceID, RowLimit: int32(f.Limit)} //nolint:gosec // Limit is at most 101, set by the service.
	if f.After != nil {
		params.AfterCreatedAt, params.AfterID = &f.After.CreatedAt, &f.After.ID
	}
	rows, err := store.New(r.pool).ListRuntimes(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Runtime, 0, len(rows))
	for _, row := range rows {
		out = append(out, Runtime(row))
	}
	return out, nil
}

func (r postgresRepository) Credential(ctx context.Context, id uuid.UUID) (Credential, error) {
	row, err := store.New(r.pool).GetRuntimeCredential(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Credential{}, ErrCredentialNotFound
	}
	if err != nil {
		return Credential{}, err
	}
	return Credential{
		ID: row.ID, RuntimeID: row.RuntimeID, WorkspaceID: row.WorkspaceID, OwnerID: row.OwnerID, SecretHash: row.SecretHash,
	}, nil
}

func (r postgresRepository) TouchCredential(ctx context.Context, id uuid.UUID) error {
	return store.New(r.pool).TouchRuntimeCredential(ctx, id)
}

func (r postgresRepository) Revoke(ctx context.Context, rev Revocation) (bool, error) {
	var revoked bool
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		n, err := q.DeleteRuntimeCredentials(ctx, rev.RuntimeID)
		if err != nil || n == 0 {
			return err
		}
		revoked = true
		if err := auditlog.Write(ctx, q, auditlog.Entry{
			WorkspaceID: rev.WorkspaceID, Actor: auditlog.Actor{Type: rev.ActorType, ID: rev.ActorID},
			Action: auditlog.RuntimeRevoked, Resource: auditlog.Resource{Type: "runtime", ID: rev.RuntimeID},
			Metadata: map[string]string{"runtime_id": rev.RuntimeID.String()},
		}); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, RevokedEvent(rev))
		return err
	})
	return revoked && err == nil, err
}
