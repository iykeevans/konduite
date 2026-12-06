package approvals

import (
	"context"
	"encoding/json"
	"errors"
	"time"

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

func (r postgresRepository) ProjectWorkspace(ctx context.Context, projectID uuid.UUID) (uuid.UUID, error) {
	ws, err := store.New(r.pool).GetApprovalProjectWorkspace(ctx, projectID)
	return ws, translate(err)
}

func (r postgresRepository) Create(ctx context.Context, n NewRequest) (Request, error) {
	payload := n.Payload
	if payload == nil {
		payload = map[string]string{}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Request{}, err
	}
	var out Request
	err = db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.InsertApprovalRequest(ctx, store.InsertApprovalRequestParams{
			WorkspaceID:     n.WorkspaceID,
			ProjectID:       n.ProjectID,
			Kind:            n.Kind,
			Payload:         raw,
			RequestedByType: n.Requester.Type,
			RequestedByID:   n.Requester.ID,
			ExpiresAt:       n.ExpiresAt,
		})
		if err != nil {
			return err
		}
		out, err = fromRow(row)
		if err != nil {
			return err
		}
		if err := audit(ctx, q, out, n.Requester, auditlog.ApprovalRequested); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, requestedEvent(out))
		return err
	})
	return out, translate(err)
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Request, error) {
	row, err := store.New(r.pool).GetApprovalRequest(ctx, id)
	if err != nil {
		return Request{}, translate(err)
	}
	return fromRow(row)
}

func (r postgresRepository) List(ctx context.Context, projectID uuid.UUID, status Status, limit int, now time.Time) ([]Request, error) {
	rows, err := store.New(r.pool).ListApprovalRequests(ctx, store.ListApprovalRequestsParams{
		ProjectID: projectID, Status: string(status), Now: now,
		RowLimit: int32(min(limit, MaxListLimit)), //nolint:gosec // capped just above
	})
	if err != nil {
		return nil, err
	}
	out := make([]Request, len(rows))
	for i, row := range rows {
		if out[i], err = fromRow(row); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r postgresRepository) Transition(ctx context.Context, t Transition) (Request, bool, error) {
	var out Request
	expired, applied := false, false
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.LockApprovalRequest(ctx, t.ID)
		if err != nil {
			return err
		}
		cur, err := fromRow(row)
		if err != nil {
			return err
		}
		changed, err := Settle(cur.Status, t.To)
		if err != nil {
			return err
		}
		if !changed {
			out = cur
			return nil
		}
		if !t.Now.Before(cur.ExpiresAt) {
			// The expiry is recorded and committed; the caller gets ErrExpired
			// after the transaction, so the write is not rolled back.
			expired, applied = true, true
			return settleRow(ctx, q, &out, cur, StatusExpired, Actor{Type: auditlog.ActorSystem})
		}
		applied = true
		return settleRow(ctx, q, &out, cur, t.To, t.Actor)
	})
	if err != nil {
		return Request{}, false, translate(err)
	}
	if expired {
		return out, true, ErrExpired
	}
	return out, applied, nil
}

// settleRow stores the new status, then writes its audit row and its
// approval.decided event in the same transaction.
func settleRow(ctx context.Context, q *store.Queries, out *Request, cur Request, to Status, actor Actor) error {
	var decidedBy *uuid.UUID
	if to != StatusExpired {
		id := actor.ID
		decidedBy = &id
	}
	row, err := q.DecideApprovalRequest(ctx, store.DecideApprovalRequestParams{
		ID: cur.ID, Status: string(to), DecidedBy: decidedBy,
	})
	if err != nil {
		return err
	}
	*out, err = fromRow(row)
	if err != nil {
		return err
	}
	if err := audit(ctx, q, *out, actor, actionFor(to)); err != nil {
		return err
	}
	_, err = events.Enqueue(ctx, q, decidedEvent(*out))
	return err
}

// actionFor is the audit kind written for a request that reached to.
func actionFor(to Status) string {
	switch to {
	case StatusApproved:
		return auditlog.ApprovalGranted
	case StatusDenied:
		return auditlog.ApprovalDenied
	case StatusCancelled:
		return auditlog.ApprovalCancelled
	}
	return auditlog.ApprovalExpired
}

func audit(ctx context.Context, q *store.Queries, r Request, a Actor, action string) error {
	return auditlog.Write(ctx, q, auditlog.Entry{
		WorkspaceID: r.WorkspaceID,
		Actor:       auditlog.Actor{Type: a.Type, ID: a.ID},
		Action:      action,
		Resource:    auditlog.Resource{Type: "approval", ID: r.ID},
		Metadata:    map[string]any{"project_id": r.ProjectID, "kind": r.Kind, "status": string(r.Status)},
	})
}

func fromRow(row store.ApprovalRequest) (Request, error) {
	payload := map[string]string{}
	if err := json.Unmarshal(row.Payload, &payload); err != nil {
		return Request{}, err
	}
	return Request{
		ID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: row.ProjectID, Kind: row.Kind,
		Status: Status(row.Status), Payload: payload, RequestedByType: row.RequestedByType,
		RequestedByID: row.RequestedByID, DecidedBy: row.DecidedBy, DecidedAt: row.DecidedAt,
		ExpiresAt: row.ExpiresAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

func translate(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}
