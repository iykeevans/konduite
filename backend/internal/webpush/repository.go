package webpush

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/store"
)

// Repository is the Postgres Subscriptions and Outbox.
type Repository struct{ q *store.Queries }

// NewPostgresRepository returns a Repository over db.
func NewPostgresRepository(db store.DBTX) *Repository { return &Repository{q: store.New(db)} }

// Upsert implements Subscriptions.
func (r *Repository) Upsert(ctx context.Context, userID uuid.UUID, s Subscription) (uuid.UUID, error) {
	return r.q.UpsertPushSubscription(ctx, store.UpsertPushSubscriptionParams{
		UserID: userID, Endpoint: s.Endpoint, P256dh: s.P256dh, Auth: s.Auth,
	})
}

// DeleteOwn implements Subscriptions.
func (r *Repository) DeleteOwn(ctx context.Context, userID, id uuid.UUID) (bool, error) {
	n, err := r.q.DeleteOwnPushSubscription(ctx, store.DeleteOwnPushSubscriptionParams{ID: id, UserID: userID})
	return n > 0, err
}

// Drop implements Outbox.
func (r *Repository) Drop(ctx context.Context, id uuid.UUID) error {
	return r.q.DropPushSubscription(ctx, id)
}

// Subscriptions implements Outbox.
func (r *Repository) Subscriptions(ctx context.Context, userID uuid.UUID) ([]Subscription, error) {
	rows, err := r.q.ListPushSubscriptions(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, 0, len(rows))
	for _, row := range rows {
		out = append(out, Subscription{ID: row.ID, Endpoint: row.Endpoint, P256dh: row.P256dh, Auth: row.Auth})
	}
	return out, nil
}

// Notification implements Outbox.
func (r *Repository) Notification(ctx context.Context, id uuid.UUID) (Notification, error) {
	row, err := r.q.GetPushNotification(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Notification{}, ErrNotFound
	}
	if err != nil {
		return Notification{}, err
	}
	n := Notification{WorkspaceID: row.WorkspaceID, UserID: row.UserID, CreatedAt: row.CreatedAt, ReadAt: row.ReadAt}
	if row.ConversationID != nil {
		n.ConversationID = *row.ConversationID
	}
	if row.ProjectID != nil {
		n.ProjectID = *row.ProjectID
	}
	if row.Title != nil {
		n.Title = *row.Title
	}
	if row.Content != nil {
		n.Content = *row.Content
	}
	return n, nil
}
