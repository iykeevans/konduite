package idempotency

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/store"
)

type postgresStore struct {
	q *store.Queries
}

// NewPostgresStore returns a Store backed by the idempotency_keys table.
func NewPostgresStore(pool *pgxpool.Pool) Store {
	return postgresStore{q: store.New(pool)}
}

func (s postgresStore) Claim(ctx context.Context, c Claim) (bool, error) {
	_, err := s.q.ClaimIdempotencyKey(ctx, store.ClaimIdempotencyKeyParams{
		PrincipalID: c.PrincipalID, Key: c.Key, ClaimID: c.ClaimID, Method: c.Method, Route: c.Route,
		RequestHash: c.RequestHash, ExpiresAt: c.ExpiresAt, Now: c.Now,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s postgresStore) Get(ctx context.Context, principalID uuid.UUID, key string) (Record, error) {
	row, err := s.q.GetIdempotencyKey(ctx, store.GetIdempotencyKeyParams{PrincipalID: principalID, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	rec := Record{Route: row.Route, RequestHash: row.RequestHash, Done: row.State == "done"}
	if rec.Done && row.ResponseStatus != nil {
		rec.Response = Response{Status: int(*row.ResponseStatus), Body: row.ResponseBody}
		if row.ResponseContentType != nil {
			rec.Response.ContentType = *row.ResponseContentType
		}
	}
	return rec, nil
}

func (s postgresStore) Complete(ctx context.Context, principalID uuid.UUID, key string, claimID uuid.UUID, r Response) error {
	status := int32(r.Status) //nolint:gosec // an HTTP status fits in int32
	_, err := s.q.CompleteIdempotencyKey(ctx, store.CompleteIdempotencyKeyParams{
		Status: &status, ContentType: &r.ContentType, Body: r.Body,
		PrincipalID: principalID, Key: key, ClaimID: claimID,
	})
	return err
}

func (s postgresStore) Release(ctx context.Context, principalID uuid.UUID, key string, claimID uuid.UUID) error {
	return s.q.ReleaseIdempotencyKey(ctx, store.ReleaseIdempotencyKeyParams{PrincipalID: principalID, Key: key, ClaimID: claimID})
}

func (s postgresStore) DeleteExpired(ctx context.Context, now time.Time) (int64, error) {
	return s.q.DeleteExpiredIdempotencyKeys(ctx, now)
}
