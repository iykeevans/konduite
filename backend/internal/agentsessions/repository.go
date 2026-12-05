package agentsessions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const (
	eventCreated = "agent_session.created"
	eventUpdated = "agent_session.updated"
)

// PostgresRepository stores sessions in Postgres. It is both the Recorder the
// gateway writes through and the Repository the service reads through.
type PostgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a PostgresRepository on pool.
func NewPostgresRepository(pool *pgxpool.Pool) *PostgresRepository {
	return &PostgresRepository{pool: pool}
}

// Record applies obs in one transaction. The agent is looked up and locked
// inside runtimeID, so a runtime can only touch its own agents; the lock also
// serializes concurrent frames for the same agent. A new session or a status
// change enqueues its agent_session event in the same transaction.
func (r *PostgresRepository) Record(ctx context.Context, runtimeID uuid.UUID, obs Observation) (Outcome, error) {
	outcome := OutcomeIgnored
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		agent, err := q.LockAnnouncedAgent(ctx, store.LockAnnouncedAgentParams{RuntimeID: runtimeID, Provider: obs.Provider, Name: obs.AgentName})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAgentNotFound
		}
		if err != nil {
			return fmt.Errorf("lock agent: %w", err)
		}

		var cur *Session
		row, err := q.GetAgentSessionForUpdate(ctx, store.GetAgentSessionForUpdateParams{AgentID: agent.ID, ProviderSessionID: obs.SessionID})
		switch {
		case err == nil:
			s := fromRow(row)
			cur = &s
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("get session: %w", err)
		}

		d := Decide(cur, obs)
		var saved store.AgentSession
		switch d.Action {
		case ActionNone:
			return nil
		case ActionInsert:
			saved, err = q.InsertAgentSession(ctx, store.InsertAgentSessionParams{
				WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, RuntimeID: runtimeID, ProviderSessionID: obs.SessionID,
				Status: string(d.Status), Title: d.Title, ObservedAt: d.ActivityAt,
			})
			outcome = OutcomeCreated
		case ActionUpdate:
			saved, err = q.UpdateAgentSession(ctx, store.UpdateAgentSessionParams{
				ID: cur.ID, Status: string(d.Status), Title: d.Title, ObservedAt: d.ActivityAt,
			})
			outcome = OutcomeUpdated
		}
		if err != nil {
			return fmt.Errorf("write session: %w", err)
		}
		if !d.StatusChanged {
			return nil
		}
		return enqueue(ctx, q, saved, d.Action == ActionInsert)
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}

func enqueue(ctx context.Context, q *store.Queries, s store.AgentSession, created bool) error {
	typ := eventUpdated
	if created {
		typ = eventCreated
	}
	var data any
	if created {
		data = contracts.AgentSessionCreated{
			SessionID: s.ID.String(), AgentID: s.AgentID.String(), RuntimeID: s.RuntimeID.String(),
			Status: contracts.AgentSessionCreatedStatus(s.Status),
		}
	} else {
		data = contracts.AgentSessionUpdated{
			SessionID: s.ID.String(), AgentID: s.AgentID.String(), RuntimeID: s.RuntimeID.String(),
			Status: contracts.AgentSessionUpdatedStatus(s.Status),
		}
	}
	_, err := events.Enqueue(ctx, q, events.Event{Type: typ, Version: 1, WorkspaceID: s.WorkspaceID, AggregateID: s.ID, Data: data})
	return err
}

// Agent implements Repository.
func (r *PostgresRepository) Agent(ctx context.Context, id uuid.UUID) (AgentRef, error) {
	a, err := store.New(r.pool).GetAgent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentRef{}, ErrNotFound
	}
	if err != nil {
		return AgentRef{}, err
	}
	return AgentRef{ID: a.ID, WorkspaceID: a.WorkspaceID}, nil
}

// ListByAgent implements Repository.
func (r *PostgresRepository) ListByAgent(ctx context.Context, agentID uuid.UUID, after *Position, limit int) ([]Session, error) {
	p := store.ListAgentSessionsParams{AgentID: agentID, RowLimit: int32(limit)} //nolint:gosec // limit is at most 101, set by the handler
	p.AfterActivityAt, p.AfterID = cursor(after)
	rows, err := store.New(r.pool).ListAgentSessions(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]Session, len(rows))
	for i, row := range rows {
		out[i] = fromRow(row)
	}
	return out, nil
}

// ListByRuntime implements Repository.
func (r *PostgresRepository) ListByRuntime(ctx context.Context, rt Runtime, after *Position, limit int) ([]Session, error) {
	p := store.ListRuntimeSessionsParams{RuntimeID: rt.ID, WorkspaceID: rt.WorkspaceID, RowLimit: int32(limit)} //nolint:gosec // limit is at most 101, set by the handler
	p.AfterActivityAt, p.AfterID = cursor(after)
	rows, err := store.New(r.pool).ListRuntimeSessions(ctx, p)
	if err != nil {
		return nil, err
	}
	out := make([]Session, len(rows))
	for i, row := range rows {
		s := fromRow(store.AgentSession{
			ID: row.ID, WorkspaceID: row.WorkspaceID, AgentID: row.AgentID, RuntimeID: row.RuntimeID,
			ProviderSessionID: row.ProviderSessionID, Status: row.Status, Title: row.Title, ProjectID: row.ProjectID,
			ConversationID: row.ConversationID, StartedAt: row.StartedAt, LastActivityAt: row.LastActivityAt,
			EndedAt: row.EndedAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		})
		s.AgentProvider, s.AgentName = row.AgentProvider, row.AgentName
		out[i] = s
	}
	return out, nil
}

func cursor(after *Position) (*time.Time, *uuid.UUID) {
	if after == nil {
		return nil, nil
	}
	return &after.ActivityAt, &after.ID
}

func fromRow(r store.AgentSession) Session {
	return Session{
		ID: r.ID, WorkspaceID: r.WorkspaceID, AgentID: r.AgentID, RuntimeID: r.RuntimeID,
		ProviderSessionID: r.ProviderSessionID, Status: Status(r.Status), Title: r.Title,
		ProjectID: r.ProjectID, ConversationID: r.ConversationID, StartedAt: r.StartedAt,
		LastActivityAt: r.LastActivityAt, EndedAt: r.EndedAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
}
