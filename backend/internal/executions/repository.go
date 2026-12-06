package executions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

const (
	runtimeDecisionEvent = "runtime.decision"
	runtimeCancelEvent   = "runtime.cancel"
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
		var err error
		out, created, err = startLocked(ctx, store.New(tx), n)
		return err
	})
	return out, created, err
}

// startLocked stores n inside the caller's transaction, or returns the run
// already stored for its message and agent with created false. A new run gets
// its history row and its created event.
func startLocked(ctx context.Context, q *store.Queries, n NewExecution) (Execution, bool, error) {
	row, err := q.InsertAgentExecution(ctx, store.InsertAgentExecutionParams{
		WorkspaceID:    n.WorkspaceID,
		ProjectID:      n.ProjectID,
		ConversationID: n.ConversationID,
		MessageID:      n.MessageID,
		AgentID:        n.AgentID,
		CorrelationID:  n.CorrelationID,
		Status:         string(n.Status),
		RequestedBy:    n.RequestedBy,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// A run for this message and agent already exists: return it. The
		// conflict wrote nothing, so no history or event is added.
		existing, err := q.GetAgentExecutionByMessageAgent(ctx, store.GetAgentExecutionByMessageAgentParams{
			MessageID: n.MessageID, AgentID: n.AgentID,
		})
		if err != nil {
			return Execution{}, false, fmt.Errorf("load existing execution: %w", err)
		}
		return fromRow(existing), false, nil
	}
	if err != nil {
		return Execution{}, false, fmt.Errorf("insert execution: %w", err)
	}
	out := fromRow(row)
	if err := q.InsertAgentExecutionEvent(ctx, store.InsertAgentExecutionEventParams{
		ExecutionID: out.ID, Seq: 1, FromStatus: nil, ToStatus: string(out.Status),
	}); err != nil {
		return Execution{}, false, fmt.Errorf("insert execution event: %w", err)
	}
	if _, err := events.Enqueue(ctx, q, CreatedEvent(out, n.RequestedBy)); err != nil {
		return Execution{}, false, err
	}
	return out, true, nil
}

func (r postgresRepository) List(ctx context.Context, f ListFilter) ([]Execution, error) {
	params := store.ListAgentExecutionsParams{
		WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, AgentID: f.AgentID, ViewerID: f.ViewerID,
		RowLimit: int32(f.Limit), //nolint:gosec // Limit is at most 101, set by the service.
	}
	if f.Status != nil {
		s := string(*f.Status)
		params.Status = &s
	}
	if f.After != nil {
		params.AfterCreatedAt = &f.After.CreatedAt
		params.AfterID = &f.After.ID
	}
	rows, err := store.New(r.pool).ListAgentExecutions(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]Execution, 0, len(rows))
	for _, row := range rows {
		out = append(out, fromRow(row))
	}
	return out, nil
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
		row, err := lockExecution(ctx, q, id)
		if err != nil {
			return err
		}
		from = Status(row.Status)
		if from == to {
			out = fromRow(row)
			return nil
		}
		out, err = moveLocked(ctx, q, row, to)
		if err != nil {
			return err
		}
		changed = true
		if to == StatusCancelled && (from == StatusQueued || from == StatusRunning) {
			return enqueueCancel(ctx, q, out)
		}
		return nil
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

func (r postgresRepository) Decide(ctx context.Context, id uuid.UUID, d Decision, actor uuid.UUID) (Execution, bool, error) {
	var out Execution
	var changed bool
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		row, err := lockExecution(ctx, q, id)
		if err != nil {
			return err
		}
		from := Status(row.Status)
		if !d.Allows(from) {
			return ErrDecisionNotAllowed
		}
		if from == d.To {
			out = fromRow(row)
			return nil
		}
		out, err = moveLocked(ctx, q, row, d.To)
		if err != nil {
			return err
		}
		changed = true
		return audit.Write(ctx, q, audit.Entry{
			WorkspaceID: out.WorkspaceID,
			Actor:       audit.Actor{Type: audit.ActorUser, ID: actor},
			Action:      d.Action,
			Resource:    audit.Resource{Type: "agent_execution", ID: out.ID},
			Metadata:    map[string]any{"agent_id": out.AgentID.String(), "message_id": out.MessageID.String()},
		})
	})
	return out, changed, err
}

func (r postgresRepository) ReportStatus(ctx context.Context, runtimeID, messageID, agentID uuid.UUID, to Status, reason FailureReason) (StatusReport, error) {
	var out StatusReport
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		q := store.New(tx)
		agent, err := q.GetAgentRuntimeMode(ctx, agentID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && agent.RuntimeID != runtimeID) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("agent runtime: %w", err)
		}
		found, err := q.GetAgentExecutionByMessageAgent(ctx, store.GetAgentExecutionByMessageAgentParams{MessageID: messageID, AgentID: agentID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("load execution: %w", err)
		}
		row, err := lockExecution(ctx, q, found.ID)
		if err != nil {
			return err
		}
		out = StatusReport{Execution: fromRow(row), From: Status(row.Status)}
		for _, step := range reportPath(Status(row.Status), to) {
			why := FailureReason("")
			if step == StatusFailed {
				why = reason
			}
			moved, err := moveLockedWithReason(ctx, q, row, step, why)
			if err != nil {
				return err
			}
			out.Execution, out.Changed = moved, true
			row.Status = string(step)
		}
		return nil
	})
	return out, err
}

// reportPath is the statuses a run moves through to reach what its runtime
// reported, empty when the report changes nothing: running only from queued, a
// terminal status from running, or from queued through running when the
// running report was lost. A runtime that dropped an expired hold reports
// cancelled for a run still awaiting approval, and the run is cancelled.
func reportPath(from, to Status) []Status {
	switch {
	case to == StatusCancelled && from == StatusAwaitingApproval:
		return []Status{StatusCancelled}
	case to == StatusRunning && from == StatusQueued:
		return []Status{StatusRunning}
	case to.IsTerminal() && from == StatusRunning:
		return []Status{to}
	case to.IsTerminal() && from == StatusQueued:
		return []Status{StatusRunning, to}
	}
	return nil
}

func (r postgresRepository) AgentRuntime(ctx context.Context, agentID uuid.UUID) (uuid.UUID, Mode, error) {
	row, err := store.New(r.pool).GetAgentRuntimeMode(ctx, agentID)
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("agent runtime: %w", err)
	}
	mode := ModeRequired
	if row.ApprovalMode != nil && *row.ApprovalMode == string(ModeAuto) {
		mode = ModeAuto
	}
	return row.RuntimeID, mode, nil
}

func (r postgresRepository) AwaitingForRuntime(ctx context.Context, runtimeID uuid.UUID, limit int) ([]Execution, error) {
	rows, err := store.New(r.pool).ListRuntimeAwaitingApproval(ctx, store.ListRuntimeAwaitingApprovalParams{
		RuntimeID: runtimeID, RowLimit: int32(limit), //nolint:gosec // limit is capped by the handler, far below MaxInt32
	})
	if err != nil {
		return nil, fmt.Errorf("list awaiting approval: %w", err)
	}
	out := make([]Execution, len(rows))
	for i, r := range rows {
		out[i] = fromRow(r)
	}
	return out, nil
}

func (r postgresRepository) Mode(ctx context.Context, workspaceID uuid.UUID) (Mode, error) {
	mode, err := store.New(r.pool).GetExecutionPolicyMode(ctx, workspaceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ModeRequired, nil
	}
	if err != nil {
		return "", err
	}
	return Mode(mode), nil
}

func lockExecution(ctx context.Context, q *store.Queries, id uuid.UUID) (store.AgentExecution, error) {
	row, err := q.GetAgentExecutionForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.AgentExecution{}, ErrNotFound
	}
	if err != nil {
		return store.AgentExecution{}, fmt.Errorf("lock execution: %w", err)
	}
	return row, nil
}

// moveLocked applies one status change to a row the caller has locked. It
// writes the row, its history and the updated event.
func moveLocked(ctx context.Context, q *store.Queries, row store.AgentExecution, to Status) (Execution, error) {
	return moveLockedWithReason(ctx, q, row, to, "")
}

// moveLockedWithReason is moveLocked that also records why a run failed, on the
// run, its history row and its updated event.
func moveLockedWithReason(ctx context.Context, q *store.Queries, row store.AgentExecution, to Status, reason FailureReason) (Execution, error) {
	id := row.ID
	from := Status(row.Status)
	if err := Transition(from, to); err != nil {
		return Execution{}, err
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
		return Execution{}, fmt.Errorf("update execution: %w", err)
	}
	seq, err := q.NextAgentExecutionSeq(ctx, id)
	if err != nil {
		return Execution{}, fmt.Errorf("next execution seq: %w", err)
	}
	fromStatus := string(from)
	if err := q.InsertAgentExecutionEvent(ctx, store.InsertAgentExecutionEventParams{
		ExecutionID: id, Seq: seq, FromStatus: &fromStatus, ToStatus: string(to),
	}); err != nil {
		return Execution{}, fmt.Errorf("insert execution event: %w", err)
	}
	if reason != "" {
		r := string(reason)
		if err := q.SetAgentExecutionFailureReason(ctx, store.SetAgentExecutionFailureReasonParams{ID: id, Reason: &r}); err != nil {
			return Execution{}, fmt.Errorf("set failure reason: %w", err)
		}
		if err := q.SetAgentExecutionEventReason(ctx, store.SetAgentExecutionEventReasonParams{ExecutionID: id, Seq: seq, Reason: &r}); err != nil {
			return Execution{}, fmt.Errorf("set event reason: %w", err)
		}
	}
	out := fromRow(next)
	if _, err := events.Enqueue(ctx, q, UpdatedEventWithReason(out, from, reason)); err != nil {
		return Execution{}, err
	}
	if from == StatusAwaitingApproval {
		if err := enqueueDecision(ctx, q, out, to); err != nil {
			return Execution{}, err
		}
	}
	return out, nil
}

// enqueueDecision tells the runtime holding a waiting run what became of it:
// an approval releases it, and any other move out of awaiting_approval (a
// cancel) is a denial, so the runtime drops the run it still holds. The row and
// its wake-up event commit with the status change.
func enqueueDecision(ctx context.Context, q *store.Queries, run Execution, to Status) error {
	outcome := string(contracts.RuntimeDecisionDecisionDenied)
	if to == StatusQueued {
		outcome = string(contracts.RuntimeDecisionDecisionApproved)
	}
	rt, err := q.GetAgentRuntimeMode(ctx, run.AgentID)
	if err != nil {
		return fmt.Errorf("decision runtime: %w", err)
	}
	row, err := q.InsertExecutionDecision(ctx, store.InsertExecutionDecisionParams{
		WorkspaceID: run.WorkspaceID, RuntimeID: rt.RuntimeID, ExecutionID: run.ID,
		MessageID: run.MessageID, AgentID: run.AgentID, Decision: outcome,
	})
	if err != nil {
		return fmt.Errorf("insert execution decision: %w", err)
	}
	_, err = events.Enqueue(ctx, q, events.Event{
		Type:        runtimeDecisionEvent,
		Version:     1,
		WorkspaceID: run.WorkspaceID,
		ProjectID:   run.ProjectID,
		AggregateID: run.ID,
		Subject:     deliveries.NotifySubject(rt.RuntimeID),
		Data: contracts.RuntimeDecision{
			RuntimeID:   rt.RuntimeID.String(),
			DecisionID:  row.ID.String(),
			ExecutionID: run.ID.String(),
			MessageID:   run.MessageID.String(),
			AgentID:     run.AgentID.String(),
			Decision:    contracts.RuntimeDecisionDecision(outcome),
		},
	})
	return err
}

// enqueueCancel tells the runtime of a run the user cancelled while it was
// queued or running, so the runtime stops the adapter. The cancel row and its
// wake-up event commit with the status change, and the row waits for the
// runtime's ack, so a runtime that is offline gets it on reconnect.
func enqueueCancel(ctx context.Context, q *store.Queries, run Execution) error {
	rt, err := q.GetAgentRuntimeMode(ctx, run.AgentID)
	if err != nil {
		return fmt.Errorf("cancel runtime: %w", err)
	}
	row, err := q.InsertExecutionCancel(ctx, store.InsertExecutionCancelParams{
		WorkspaceID: run.WorkspaceID, RuntimeID: rt.RuntimeID, ExecutionID: run.ID,
		MessageID: run.MessageID, AgentID: run.AgentID,
	})
	if err != nil {
		return fmt.Errorf("insert execution cancel: %w", err)
	}
	_, err = events.Enqueue(ctx, q, events.Event{
		Type:        runtimeCancelEvent,
		Version:     1,
		WorkspaceID: run.WorkspaceID,
		ProjectID:   run.ProjectID,
		AggregateID: run.ID,
		Subject:     deliveries.NotifySubject(rt.RuntimeID),
		Data: contracts.RuntimeCancel{
			RuntimeID:   rt.RuntimeID.String(),
			CancelID:    row.ID.String(),
			ExecutionID: run.ID.String(),
			MessageID:   run.MessageID.String(),
			AgentID:     run.AgentID.String(),
		},
	})
	return err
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
		out[i] = Event{Seq: row.Seq, To: Status(row.ToStatus), OccurredAt: row.OccurredAt, Reason: reasonPtr(row.Reason)}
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
		FailureReason: reasonPtr(r.FailureReason),
	}
}

func reasonPtr(s *string) *FailureReason {
	if s == nil {
		return nil
	}
	r := FailureReason(*s)
	return &r
}

func (r postgresRepository) FailRunningNotIn(ctx context.Context, runtimeID uuid.UUID, keep []RunRef) ([]StatusReport, error) {
	kept := make(map[RunRef]struct{}, len(keep))
	for _, k := range keep {
		kept[k] = struct{}{}
	}
	var out []StatusReport
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		out = nil
		q := store.New(tx)
		rows, err := q.ListRunningExecutionsForRuntime(ctx, runtimeID)
		if err != nil {
			return fmt.Errorf("list running executions: %w", err)
		}
		for _, row := range rows {
			if _, ok := kept[RunRef{MessageID: row.MessageID, AgentID: row.AgentID}]; ok {
				continue
			}
			moved, err := moveLockedWithReason(ctx, q, row, StatusFailed, ReasonRuntimeLost)
			if err != nil {
				return err
			}
			out = append(out, StatusReport{Execution: moved, From: StatusRunning, Changed: true})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r postgresRepository) FailRuntimeLost(ctx context.Context, ttl time.Duration, limit int) ([]StatusReport, error) {
	var out []StatusReport
	err := db.WithTx(ctx, r.pool, func(ctx context.Context, tx pgx.Tx) error {
		out = nil
		q := store.New(tx)
		rows, err := q.ClaimRuntimeLostExecutions(ctx, store.ClaimRuntimeLostExecutionsParams{
			TtlSecs: ttl.Seconds(), RowLimit: int32(limit), //nolint:gosec // limit is the sweeper's batch size, far below MaxInt32
		})
		if err != nil {
			return fmt.Errorf("claim runtime-lost executions: %w", err)
		}
		for _, row := range rows {
			moved, err := moveLockedWithReason(ctx, q, row, StatusFailed, ReasonRuntimeLost)
			if err != nil {
				return err
			}
			out = append(out, StatusReport{Execution: moved, From: StatusRunning, Changed: true})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
