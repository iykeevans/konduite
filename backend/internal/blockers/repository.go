package blockers

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

const (
	actionRaised   = "blocker.raised"
	actionResolved = "blocker.resolved"
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) Create(ctx context.Context, n NewBlocker) (Blocker, error) {
	var b Blocker
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		project, err := q.GetProject(ctx, n.ProjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrProjectNotFound
		}
		if err != nil {
			return err
		}
		if n.ConversationID != nil {
			ok, err := q.ConversationInProject(ctx, store.ConversationInProjectParams{
				ConversationID: *n.ConversationID, ProjectID: &n.ProjectID,
			})
			if err != nil {
				return err
			}
			if !ok {
				return ErrConversationNotInProject
			}
		}
		row, err := q.InsertBlocker(ctx, store.InsertBlockerParams{
			WorkspaceID: project.WorkspaceID, ProjectID: n.ProjectID, ConversationID: n.ConversationID,
			Title: n.Title, Description: n.Description,
			RaisedByType: string(n.RaisedBy.Kind), RaisedByID: n.RaisedBy.ID,
		})
		if err != nil {
			return err
		}
		b = fromRow(row)
		if err := audit(ctx, q, b, n.RaisedBy, actionRaised); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, CreatedEvent(b))
		return err
	})
	if err != nil {
		return Blocker{}, err
	}
	return b, nil
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Blocker, error) {
	row, err := store.New(r.pool).GetBlocker(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Blocker{}, ErrNotFound
	}
	if err != nil {
		return Blocker{}, err
	}
	return fromRow(row), nil
}

func (r postgresRepository) List(ctx context.Context, f ListFilter) ([]Blocker, error) {
	p := store.ListProjectBlockersParams{
		ProjectID: f.ProjectID, Status: f.Status,
		RowLimit: int32(min(f.Limit, 1000)), //nolint:gosec // bounded just above
	}
	if f.After != nil {
		p.AfterID, p.AfterCreatedAt = f.After.ID, f.After.CreatedAt
	}
	rows, err := store.New(r.pool).ListProjectBlockers(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]Blocker, len(rows))
	for i, row := range rows {
		out[i] = fromRow(row)
	}
	return out, nil
}

func (r postgresRepository) Resolve(ctx context.Context, id uuid.UUID, by Actor, resolution string) (Blocker, bool, error) {
	var (
		b        Blocker
		resolved bool
	)
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		// The row lock makes two racing resolves emit one event: the second
		// sees the first's result and returns it unchanged.
		row, err := q.GetBlockerForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.Status == StatusResolved {
			b = fromRow(row)
			return nil
		}
		row, err = q.ResolveBlocker(ctx, store.ResolveBlockerParams{
			ID: id, Resolution: resolution, ResolvedByType: ptr(string(by.Kind)), ResolvedByID: &by.ID,
		})
		if err != nil {
			return err
		}
		b, resolved = fromRow(row), true
		if err := audit(ctx, q, b, by, actionResolved); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, ResolvedEvent(b))
		return err
	})
	if err != nil {
		return Blocker{}, false, err
	}
	return b, resolved, nil
}

func audit(ctx context.Context, q *store.Queries, b Blocker, actor Actor, action string) error {
	meta, err := json.Marshal(map[string]string{"project_id": b.ProjectID.String()})
	if err != nil {
		return err
	}
	return q.InsertAuditLog(ctx, store.InsertAuditLogParams{
		WorkspaceID:  &b.WorkspaceID,
		ActorType:    string(actor.Kind),
		ActorID:      &actor.ID,
		Action:       action,
		ResourceType: "blocker",
		ResourceID:   &b.ID,
		Metadata:     meta,
	})
}

func ptr(s string) *string { return &s }

func fromRow(r store.Blocker) Blocker {
	b := Blocker{
		ID: r.ID, WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID, ConversationID: r.ConversationID,
		Title: r.Title, Description: r.Description, Status: r.Status, Resolution: r.Resolution,
		RaisedBy:   Actor{Kind: ActorKind(r.RaisedByType), ID: r.RaisedByID},
		ResolvedAt: r.ResolvedAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.ResolvedByType != nil && r.ResolvedByID != nil {
		b.ResolvedBy = &Actor{Kind: ActorKind(*r.ResolvedByType), ID: *r.ResolvedByID}
	}
	return b
}
