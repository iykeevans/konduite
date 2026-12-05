package decisions

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	auditlog "github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
)

const acceptedProposalConstraint = "decisions_accepted_proposal_fkey"

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by Postgres.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) Create(ctx context.Context, n NewDecision) (Decision, error) {
	var d Decision
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.InsertDecision(ctx, store.InsertDecisionParams{
			ProjectID: n.ProjectID, Title: n.Title, Description: n.Description, CreatedBy: n.Actor.ID,
		})
		if err != nil {
			return err
		}
		d = fromRow(row)
		if err := record(ctx, q, d.ID, ActionCreated, n.Actor, nil); err != nil {
			return err
		}
		if err := auditDecision(ctx, q, d, n.Actor, auditlog.DecisionCreated); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, createdEvent(d))
		return err
	})
	return d, translate(err)
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Decision, error) {
	row, err := store.New(r.pool).GetDecision(ctx, id)
	if err != nil {
		return Decision{}, translate(err)
	}
	return fromRow(row), nil
}

func (r postgresRepository) Detail(ctx context.Context, id uuid.UUID) (Detail, error) {
	var out Detail
	// One snapshot, so a concurrent resolve can't show a status without its
	// history entry.
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY"); err != nil {
			return err
		}
		q := store.New(tx)
		row, err := q.GetDecision(ctx, id)
		if err != nil {
			return err
		}
		out.Decision = fromRow(row)
		proposals, err := q.ListDecisionProposals(ctx, id)
		if err != nil {
			return err
		}
		out.Proposals = make([]Proposal, len(proposals))
		for i, p := range proposals {
			out.Proposals[i] = proposalFromRow(p)
		}
		history, err := q.ListDecisionHistory(ctx, id)
		if err != nil {
			return err
		}
		out.History = make([]HistoryEntry, len(history))
		for i, h := range history {
			details := map[string]any{}
			if err := json.Unmarshal(h.Details, &details); err != nil {
				return err
			}
			out.History[i] = HistoryEntry{
				Seq: h.Seq, DecisionID: h.DecisionID, Action: h.Action, ActorType: h.ActorType,
				ActorID: h.ActorID, Details: details, CreatedAt: h.CreatedAt,
			}
		}
		return nil
	})
	return out, translate(err)
}

func (r postgresRepository) List(ctx context.Context, projectID uuid.UUID, status Status, after *Cursor, limit int) ([]Decision, error) {
	params := store.ListDecisionsParams{
		ProjectID: projectID, Status: string(status),
		RowLimit: int32(min(limit, 1000)), //nolint:gosec // bounded just above
	}
	if after != nil {
		params.AfterCreatedAt, params.AfterID = &after.CreatedAt, &after.ID
	}
	rows, err := store.New(r.pool).ListDecisions(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Decision, len(rows))
	for i, row := range rows {
		out[i] = fromRow(row)
	}
	return out, nil
}

func (r postgresRepository) AddProposal(ctx context.Context, n NewProposal) (Proposal, error) {
	var p Proposal
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.LockDecision(ctx, n.DecisionID)
		if err != nil {
			return err
		}
		if Status(row.Status) != StatusOpen {
			return ErrNotOpen
		}
		pr, err := q.InsertDecisionProposal(ctx, store.InsertDecisionProposalParams{
			DecisionID: n.DecisionID, Title: n.Title, Body: n.Body, ProposedBy: n.Actor.ID,
		})
		if err != nil {
			return err
		}
		p = proposalFromRow(pr)
		return record(ctx, q, n.DecisionID, ActionProposalAdded, n.Actor, map[string]string{"proposal_id": pr.ID.String()})
	})
	return p, translate(err)
}

func (r postgresRepository) Resolve(ctx context.Context, res Resolution) (Decision, error) {
	var d Decision
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		cur, err := q.LockDecision(ctx, res.DecisionID)
		if err != nil {
			return err
		}
		if Status(cur.Status) != StatusOpen {
			return ErrNotOpen
		}
		row, err := q.ResolveDecision(ctx, store.ResolveDecisionParams{
			ID: res.DecisionID, Status: string(res.Status), Outcome: res.Outcome,
			AcceptedProposalID: res.ProposalID, ResolvedBy: &res.Actor.ID,
		})
		if err != nil {
			return err
		}
		d = fromRow(row)
		var details map[string]string
		if res.ProposalID != nil {
			details = map[string]string{"proposal_id": res.ProposalID.String()}
		}
		if err := record(ctx, q, d.ID, string(res.Status), res.Actor, details); err != nil {
			return err
		}
		if err := auditDecision(ctx, q, d, res.Actor, auditlog.DecisionResolved); err != nil {
			return err
		}
		_, err = events.Enqueue(ctx, q, resolvedEvent(d))
		return err
	})
	return d, translate(err)
}

func auditDecision(ctx context.Context, q *store.Queries, d Decision, a Actor, action string) error {
	return auditlog.Write(ctx, q, auditlog.Entry{
		WorkspaceID: d.WorkspaceID, Actor: auditlog.Actor{Type: a.Type, ID: a.ID},
		Action: action, Resource: auditlog.Resource{Type: "decision", ID: d.ID},
		Metadata: map[string]any{"project_id": d.ProjectID, "status": d.Status},
	})
}

func record(ctx context.Context, q *store.Queries, decisionID uuid.UUID, action string, a Actor, details map[string]string) error {
	if details == nil {
		details = map[string]string{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return q.InsertDecisionHistory(ctx, store.InsertDecisionHistoryParams{
		DecisionID: decisionID, Action: action, ActorType: a.Type, ActorID: a.ID, Details: raw,
	})
}

func proposalFromRow(p store.DecisionProposal) Proposal {
	return Proposal{
		ID: p.ID, DecisionID: p.DecisionID, Title: p.Title, Body: p.Body,
		ProposedBy: p.ProposedBy, CreatedAt: p.CreatedAt,
	}
}

func fromRow(row store.Decision) Decision {
	return Decision{
		ID: row.ID, WorkspaceID: row.WorkspaceID, ProjectID: row.ProjectID, Title: row.Title,
		Description: row.Description, Status: Status(row.Status), Outcome: row.Outcome,
		AcceptedProposalID: row.AcceptedProposalID, CreatedBy: row.CreatedBy,
		ResolvedBy: row.ResolvedBy, ResolvedAt: row.ResolvedAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func translate(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == acceptedProposalConstraint {
		return ErrProposalNotFound
	}
	return err
}
