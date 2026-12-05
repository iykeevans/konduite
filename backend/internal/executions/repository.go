package executions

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
)

type postgresRepository struct {
	pool *pgxpool.Pool
}

// NewPostgresRepository returns a Repository backed by pool.
func NewPostgresRepository(pool *pgxpool.Pool) Repository {
	return postgresRepository{pool: pool}
}

func (r postgresRepository) Start(ctx context.Context, n NewExecution) (Execution, bool, error) {
	var out Execution
	var created bool
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.InsertAgentExecution(ctx, store.InsertAgentExecutionParams{
			WorkspaceID:    n.WorkspaceID,
			ProjectID:      n.ProjectID,
			ConversationID: n.ConversationID,
			MessageID:      n.MessageID,
			AgentID:        n.AgentID,
			CorrelationID:  n.CorrelationID,
			Status:         string(StatusQueued),
			RequestedBy:    n.RequestedBy,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// A run for this message and agent already exists: return it. The
			// conflict wrote nothing, so no history or event is added.
			existing, err := q.GetAgentExecutionByMessageAgent(ctx, store.GetAgentExecutionByMessageAgentParams{
				MessageID: n.MessageID, AgentID: n.AgentID,
			})
			if err != nil {
				return fmt.Errorf("load existing execution: %w", err)
			}
			out = fromRow(existing)
			return nil
		}
		if err != nil {
			return fmt.Errorf("insert execution: %w", err)
		}
		created = true
		out = fromRow(row)
		if err := q.InsertAgentExecutionEvent(ctx, store.InsertAgentExecutionEventParams{
			ExecutionID: out.ID, Seq: 1, FromStatus: nil, ToStatus: string(StatusQueued),
		}); err != nil {
			return fmt.Errorf("insert execution event: %w", err)
		}
		_, err = events.Enqueue(ctx, q, CreatedEvent(out, n.RequestedBy))
		return err
	})
	return out, created, err
}

func (r postgresRepository) Get(ctx context.Context, id uuid.UUID) (Execution, error) {
	row, err := store.New(r.pool).GetAgentExecution(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Execution{}, ErrNotFound
	}
	if err != nil {
		return Execution{}, err
	}
	return fromRow(row), nil
}

func (r postgresRepository) Transition(ctx context.Context, id uuid.UUID, to Status) (Execution, Status, bool, error) {
	var out Execution
	var from Status
	var changed bool
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := q.GetAgentExecutionForUpdate(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock execution: %w", err)
		}
		from = Status(row.Status)
		if from == to {
			out = fromRow(row)
			return nil
		}
		if err := Transition(from, to); err != nil {
			return err
		}
		now := time.Now()
		var started, finished *time.Time
		if to == StatusRunning {
			started = &now
		}
		if to.IsTerminal() {
			finished = &now
		}
		next, err := q.UpdateAgentExecutionStatus(ctx, store.UpdateAgentExecutionStatusParams{
			ID: id, Status: string(to), StartedAt: started, FinishedAt: finished,
		})
		if err != nil {
			return fmt.Errorf("update execution: %w", err)
		}
		seq, err := q.NextAgentExecutionSeq(ctx, id)
		if err != nil {
			return fmt.Errorf("next execution seq: %w", err)
		}
		fromStatus := string(from)
		if err := q.InsertAgentExecutionEvent(ctx, store.InsertAgentExecutionEventParams{
			ExecutionID: id, Seq: seq, FromStatus: &fromStatus, ToStatus: string(to),
		}); err != nil {
			return fmt.Errorf("insert execution event: %w", err)
		}
		out = fromRow(next)
		changed = true
		_, err = events.Enqueue(ctx, q, UpdatedEvent(out, from))
		return err
	})
	return out, from, changed, err
}

func (r postgresRepository) AgentProvider(ctx context.Context, agentID uuid.UUID) (string, error) {
	agent, err := store.New(r.pool).GetAgent(ctx, agentID)
	if err != nil {
		return "", err
	}
	return agent.Provider, nil
}

func (r postgresRepository) Events(ctx context.Context, id uuid.UUID, afterSeq int32, limit int) ([]Event, error) {
	rows, err := store.New(r.pool).ListAgentExecutionEvents(ctx, store.ListAgentExecutionEventsParams{
		ExecutionID: id, AfterSeq: afterSeq,
		RowLimit: int32(limit), //nolint:gosec // the handler caps limit at 201
	})
	if err != nil {
		return nil, err
	}
	out := make([]Event, len(rows))
	for i, row := range rows {
		out[i] = Event{Seq: row.Seq, To: Status(row.ToStatus), OccurredAt: row.OccurredAt}
		if row.FromStatus != nil {
			from := Status(*row.FromStatus)
			out[i].From = &from
		}
	}
	return out, nil
}

func (r postgresRepository) Receipt(ctx context.Context, messageID, agentID uuid.UUID) (*Receipt, error) {
	row, err := store.New(r.pool).GetExecutionReceipt(ctx, store.GetExecutionReceiptParams{
		MessageID: messageID, RecipientID: agentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &Receipt{Status: row.Status, AcknowledgedAt: row.AcknowledgedAt}, nil
}

func fromRow(r store.AgentExecution) Execution {
	return Execution{
		ID: r.ID, WorkspaceID: r.WorkspaceID, ProjectID: r.ProjectID, ConversationID: r.ConversationID,
		MessageID: r.MessageID, AgentID: r.AgentID, CorrelationID: r.CorrelationID,
		Status: Status(r.Status), RequestedBy: r.RequestedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
	}
}
