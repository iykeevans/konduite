package notifications

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/store"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func fromRow(r store.Notification) Notification {
	return Notification{
		ID: r.ID, WorkspaceID: r.WorkspaceID, UserID: r.UserID, EventID: r.EventID, EventType: r.EventType,
		Kind: r.Kind, ResourceType: r.ResourceType, ResourceID: r.ResourceID, CreatedAt: r.CreatedAt, ReadAt: r.ReadAt,
	}
}

func (r postgresRepository) List(ctx context.Context, f ListFilter) ([]Notification, error) {
	params := store.ListNotificationsParams{
		UserID: f.UserID, WorkspaceID: f.WorkspaceID, UnreadOnly: f.UnreadOnly, RowLimit: int32(f.Limit), //nolint:gosec // Limit is at most 101, set by the service.
	}
	if f.After != nil {
		params.AfterCreatedAt = &f.After.CreatedAt
		params.AfterID = &f.After.ID
	}
	rows, err := store.New(r.pool).ListNotifications(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Notification, 0, len(rows))
	for _, row := range rows {
		out = append(out, fromRow(row))
	}
	return out, nil
}

func (r postgresRepository) Get(ctx context.Context, userID, id uuid.UUID) (Notification, error) {
	row, err := store.New(r.pool).GetNotification(ctx, store.GetNotificationParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Notification{}, ErrNotFound
	}
	if err != nil {
		return Notification{}, err
	}
	return fromRow(row), nil
}

func (r postgresRepository) MarkRead(ctx context.Context, userID, id uuid.UUID) (Notification, error) {
	row, err := store.New(r.pool).MarkNotificationRead(ctx, store.MarkNotificationReadParams{ID: id, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Notification{}, ErrNotFound
	}
	if err != nil {
		return Notification{}, err
	}
	return fromRow(row), nil
}

func (r postgresRepository) MarkAllRead(ctx context.Context, userID, workspaceID uuid.UUID) (int64, error) {
	return store.New(r.pool).MarkAllNotificationsRead(ctx, store.MarkAllNotificationsReadParams{UserID: userID, WorkspaceID: workspaceID})
}
