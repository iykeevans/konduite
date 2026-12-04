// Package decisions records a project's decisions: a question, the proposals
// made for it, how it was resolved and the history of changes.
package decisions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Authorizer is the part of *authz.Authorizer the service uses.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Status is where a decision stands. Only an open decision takes proposals
// or a resolution; the other three are final.
type Status string

// Decision statuses.
const (
	StatusOpen      Status = "open"
	StatusAccepted  Status = "accepted"
	StatusRejected  Status = "rejected"
	StatusWithdrawn Status = "withdrawn"
)

// History actions. A resolution's action is its resulting Status.
const (
	ActionCreated       = "created"
	ActionProposalAdded = "proposal_added"
)

// Decision is a question a project needs answered. Outcome, ResolvedBy and
// ResolvedAt are set once it leaves StatusOpen; AcceptedProposalID only when
// it was accepted.
type Decision struct {
	ID                 uuid.UUID
	WorkspaceID        uuid.UUID
	ProjectID          uuid.UUID
	Title              string
	Description        string
	Status             Status
	Outcome            string
	AcceptedProposalID *uuid.UUID
	CreatedBy          uuid.UUID
	ResolvedBy         *uuid.UUID
	ResolvedAt         *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// Proposal is one option put forward for a decision.
type Proposal struct {
	ID         uuid.UUID
	DecisionID uuid.UUID
	Title      string
	Body       string
	ProposedBy uuid.UUID
	CreatedAt  time.Time
}

// HistoryEntry is one change to a decision. Details holds ids and statuses,
// not free text.
type HistoryEntry struct {
	Seq        int64
	DecisionID uuid.UUID
	Action     string
	ActorType  string
	ActorID    uuid.UUID
	Details    map[string]any
	CreatedAt  time.Time
}

// Detail is a decision with its proposals (oldest first) and history.
type Detail struct {
	Decision
	Proposals []Proposal
	History   []HistoryEntry
}

// CreateInput is what a caller supplies to open a decision.
type CreateInput struct {
	Title       string
	Description string
}

// ProposalInput is what a caller supplies to propose an option.
type ProposalInput struct {
	Title string
	Body  string
}

// ResolveInput closes a decision. Status is accepted, rejected or
// withdrawn. ProposalID is required for accepted and refused otherwise.
// Outcome is the recorded result and is required unless withdrawing.
type ResolveInput struct {
	Status     Status
	ProposalID *uuid.UUID
	Outcome    string
}

// Cursor marks the last decision of a page. Pages run newest first.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// ListInput asks for up to Limit decisions of a project after After,
// optionally only those with Status.
type ListInput struct {
	Status Status
	After  *Cursor
	Limit  int
}

// ListPage is one page of decisions. Next is nil on the last page.
type ListPage struct {
	Items []Decision
	Next  *Cursor
}

// Actor is who made a change, taken from the verified principal.
type Actor struct {
	Type string
	ID   uuid.UUID
}

// NewDecision is a decision to open in ProjectID. The repository takes the
// workspace from the stored project.
type NewDecision struct {
	ProjectID uuid.UUID
	Actor     Actor
	CreateInput
}

// NewProposal is a proposal to add to DecisionID.
type NewProposal struct {
	DecisionID uuid.UUID
	Actor      Actor
	ProposalInput
}

// Resolution closes DecisionID.
type Resolution struct {
	DecisionID uuid.UUID
	Actor      Actor
	ResolveInput
}

// Repository errors.
var (
	ErrNotFound         = errors.New("decisions: not found")
	ErrNotOpen          = errors.New("decisions: not open")
	ErrProposalNotFound = errors.New("decisions: proposal not found")
)

// Repository stores decisions. Each write records its history entry and its
// outbox event in the same transaction. It does no authorization: the
// service checks first.
type Repository interface {
	// Create stores the decision, a created history entry and a
	// decision.created event atomically.
	Create(ctx context.Context, n NewDecision) (Decision, error)
	// Get returns decision id or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Decision, error)
	// Detail returns decision id with its proposals and history, or
	// ErrNotFound.
	Detail(ctx context.Context, id uuid.UUID) (Detail, error)
	// List returns up to limit decisions of projectID, newest first, after
	// the cursor and with the status when set.
	List(ctx context.Context, projectID uuid.UUID, status Status, after *Cursor, limit int) ([]Decision, error)
	// AddProposal stores the proposal and a proposal_added history entry.
	// It returns ErrNotFound, or ErrNotOpen when the decision is resolved.
	AddProposal(ctx context.Context, n NewProposal) (Proposal, error)
	// Resolve closes the decision, records the outcome and a history entry
	// named after the status, and enqueues decision.resolved. It returns
	// ErrNotFound, ErrNotOpen, or ErrProposalNotFound when the proposal
	// belongs to another decision.
	Resolve(ctx context.Context, r Resolution) (Decision, error)
}
