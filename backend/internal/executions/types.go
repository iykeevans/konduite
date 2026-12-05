package executions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/messages"
)

// ErrNotFound is returned by Repository for an unknown execution.
var ErrNotFound = errors.New("executions: not found")

// ErrDecisionNotAllowed is returned by Repository.Decide when the run is in a
// state the decision cannot change.
var ErrDecisionNotAllowed = errors.New("executions: decision not allowed")

// Execution is one agent's run on one task message.
type Execution struct {
	ID             uuid.UUID
	WorkspaceID    uuid.UUID
	ProjectID      *uuid.UUID
	ConversationID uuid.UUID
	MessageID      uuid.UUID
	AgentID        uuid.UUID
	CorrelationID  uuid.UUID
	Status         Status
	RequestedBy    uuid.UUID
	CreatedAt      time.Time
	UpdatedAt      time.Time
	StartedAt      *time.Time
	FinishedAt     *time.Time
	FailureReason  *FailureReason
}

// Event is one status change in an execution's history. From is nil for the
// creation row.
type Event struct {
	Seq        int32
	From       *Status
	To         Status
	OccurredAt time.Time
	Reason     *FailureReason
}

// Receipt is the delivery state of the message for the agent, the receipt
// ack. It moves separately from the execution status.
type Receipt struct {
	Status         string
	AcknowledgedAt *time.Time
}

// NewExecution is a run to store. Status is queued or awaiting_approval.
type NewExecution struct {
	WorkspaceID    uuid.UUID
	ProjectID      *uuid.UUID
	ConversationID uuid.UUID
	MessageID      uuid.UUID
	AgentID        uuid.UUID
	CorrelationID  uuid.UUID
	Status         Status
	RequestedBy    uuid.UUID
}

// FailureReason says why a run failed when its adapter did not end it.
type FailureReason string

// Failure reasons.
const (
	ReasonRuntimeLost      FailureReason = "runtime_lost"
	ReasonRuntimeRestarted FailureReason = "runtime_restarted"
)

// RunRef names a run by its message and agent, which is how a runtime knows it.
type RunRef struct {
	MessageID uuid.UUID
	AgentID   uuid.UUID
}

// StatusReport is what a runtime's status report did. Execution is the run
// after the report; From is its status before. Changed is false when the
// report was a repeat, late or refused by the state machine and nothing was
// written.
type StatusReport struct {
	Execution Execution
	From      Status
	Changed   bool
}

// Position is a keyset cursor into the newest-first execution list.
type Position struct {
	CreatedAt time.Time `json:"created_at"`
	ID        uuid.UUID `json:"id"`
}

// ListFilter selects executions a viewer may see. Limit is the row count to
// fetch, one more than the page size.
type ListFilter struct {
	WorkspaceID uuid.UUID
	ProjectID   *uuid.UUID
	AgentID     *uuid.UUID
	Status      *Status
	ViewerID    uuid.UUID
	After       *Position
	Limit       int
}

// ListInput is a workspace execution list request.
type ListInput struct {
	WorkspaceID uuid.UUID
	ProjectID   *uuid.UUID
	AgentID     *uuid.UUID
	Status      *Status
	After       *Position
	Limit       int
}

// Page is one page of executions. Next is nil on the last page.
type Page struct {
	Items []Execution
	Next  *Position
}

// Repository stores executions. Every write that changes status also writes
// its history row and its outbox event in the same transaction.
type Repository interface {
	// Start stores n, or returns the execution already stored for its message
	// and agent with created false. A new execution gets its creation event.
	Start(ctx context.Context, n NewExecution) (e Execution, created bool, err error)
	Get(ctx context.Context, id uuid.UUID) (Execution, error)
	// List returns up to f.Limit executions of the workspace, newest first,
	// leaving out project runs the viewer is not a member of (owners and
	// admins see every project).
	List(ctx context.Context, f ListFilter) ([]Execution, error)
	// Transition moves the execution to to. from is the status it had before
	// the call. changed is false, and nothing is written, when it already has
	// that status.
	Transition(ctx context.Context, id uuid.UUID, to Status) (e Execution, from Status, changed bool, err error)
	// AgentProvider returns the provider of the agent, for metric labels.
	AgentProvider(ctx context.Context, agentID uuid.UUID) (string, error)
	// Events returns up to limit history rows after seq afterSeq.
	Events(ctx context.Context, id uuid.UUID, afterSeq int32, limit int) ([]Event, error)
	// Receipt returns the delivery state for the agent, nil when the agent
	// was never a recipient of the message.
	Receipt(ctx context.Context, messageID, agentID uuid.UUID) (*Receipt, error)
	// Mode returns the workspace's approval mode, required when it has none.
	Mode(ctx context.Context, workspaceID uuid.UUID) (Mode, error)
	// AgentRuntime returns the runtime that holds the agent and the approval
	// mode it last reported. The mode is required when it reported none.
	AgentRuntime(ctx context.Context, agentID uuid.UUID) (runtimeID uuid.UUID, mode Mode, err error)
	// AwaitingForRuntime lists up to limit runs of the runtime's agents that
	// wait for approval, oldest first.
	AwaitingForRuntime(ctx context.Context, runtimeID uuid.UUID, limit int) ([]Execution, error)
	// ReportStatus applies the status a runtime reports for the run of agentID
	// on messageID. The agent must live on runtimeID: a run on another
	// runtime's agent, or no run at all, gives ErrNotFound. A terminal report
	// on a queued run passes through running. A report the machine does not
	// allow from the run's status (a repeat, a late running after a cancel, a
	// run still awaiting approval) changes nothing. Every change writes its
	// history row and outbox event in one transaction.
	// A reason is recorded only on a change to failed.
	ReportStatus(ctx context.Context, runtimeID, messageID, agentID uuid.UUID, to Status, reason FailureReason) (StatusReport, error)
	// FailRunningNotIn fails, with reason runtime_lost, every run of the
	// runtime's agents that is running and not in keep. Queued and awaiting
	// approval runs, and other runtimes' runs, are untouched. Each change is
	// the usual transition (history row, outbox event) in one transaction, and
	// it returns only the runs it changed, so a repeat returns none.
	FailRunningNotIn(ctx context.Context, runtimeID uuid.UUID, keep []RunRef) ([]StatusReport, error)
	// FailRuntimeLost fails, with reason runtime_lost, up to limit running runs
	// whose runtime has been offline longer than ttl on the database clock.
	FailRuntimeLost(ctx context.Context, ttl time.Duration, limit int) ([]StatusReport, error)
	// Decide applies an approval decision by actor to the run. It writes the
	// status change, its history row, the outbox event and the audit row in one
	// transaction. changed is false, and nothing is written, when the run is
	// already in the decision's target status. A run in any other state gives
	// ErrDecisionNotAllowed.
	Decide(ctx context.Context, id uuid.UUID, d Decision, actor uuid.UUID) (e Execution, changed bool, err error)
}

// Authorizer decides what the caller may do. *authz.Authorizer satisfies it.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Conversations resolves conversations for the caller. *conversations.Service
// satisfies it.
type Conversations interface {
	// Get returns the conversation with its participants if p may read it.
	Get(ctx context.Context, p auth.Principal, id uuid.UUID) (conversations.Conversation, error)
	// Changeable returns the conversation if p may contribute to it.
	Changeable(ctx context.Context, p auth.Principal, id uuid.UUID) (conversations.Conversation, error)
}

// Messages loads a message by id. messages.Repository satisfies it.
type Messages interface {
	Get(ctx context.Context, id uuid.UUID) (messages.Message, error)
}
