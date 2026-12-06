// Package approvals records requests for an owner's approval of actions beyond
// agent runs (COL-005). The requester performs the action; Konduite only
// records the decision.
package approvals

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Status is where an approval request stands. Only pending takes a decision;
// the others are final.
type Status string

// Request statuses.
const (
	StatusPending   Status = "pending"
	StatusApproved  Status = "approved"
	StatusDenied    Status = "denied"
	StatusCancelled Status = "cancelled"
	StatusExpired   Status = "expired"
)

// TTL is how long a pending request waits for a decision. The server sets it;
// a request cannot choose a longer one.
const TTL = 24 * time.Hour

// Request is one approval request on a project.
type Request struct {
	ID              uuid.UUID
	WorkspaceID     uuid.UUID
	ProjectID       uuid.UUID
	Kind            string
	Status          Status
	Payload         map[string]string
	RequestedByType string
	RequestedByID   uuid.UUID
	DecidedBy       *uuid.UUID
	DecidedAt       *time.Time
	ExpiresAt       time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Actor is who asked or decided: a user or an agent principal.
type Actor struct {
	Type string
	ID   uuid.UUID
}

// NewRequest is a request to store.
type NewRequest struct {
	WorkspaceID uuid.UUID
	ProjectID   uuid.UUID
	Kind        string
	Payload     map[string]string
	Requester   Actor
	ExpiresAt   time.Time
}

// Transition moves a request to To. Now is checked against the stored expiry
// inside the transaction.
type Transition struct {
	ID    uuid.UUID
	To    Status
	Actor Actor
	Now   time.Time
}

// Repository stores approval requests. Every write also writes its audit row
// and its outbox event in the same transaction.
type Repository interface {
	// ProjectWorkspace returns the workspace a project belongs to, or
	// ErrNotFound.
	ProjectWorkspace(ctx context.Context, projectID uuid.UUID) (uuid.UUID, error)
	// Create stores a pending request and its approval.requested event.
	Create(ctx context.Context, n NewRequest) (Request, error)
	// Get returns request id, or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Request, error)
	// List returns up to limit requests on projectID, newest first. An empty
	// status matches every status. Status is judged at now: pending matches
	// only unexpired requests, expired also matches pending past their expiry.
	List(ctx context.Context, projectID uuid.UUID, status Status, limit int, now time.Time) ([]Request, error)
	// Transition applies t under a row lock. A request already in t is
	// returned unchanged with no writes and changed false. A pending request
	// past its expiry is moved to expired and that commits (changed true),
	// then ErrExpired is returned. Other statuses give ErrNotPending.
	Transition(ctx context.Context, t Transition) (r Request, changed bool, err error)
}

// Authorizer is the part of *authz.Authorizer the service uses.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Errors the repository returns for the service to map.
var (
	ErrNotFound   = errors.New("approvals: not found")
	ErrNotPending = errors.New("approvals: request is not pending")
	ErrExpired    = errors.New("approvals: request has expired")
)

// Expired reports whether r is pending and past its expiry at now. Get shows
// such a request as expired even before the stored row is moved.
func (r Request) Expired(now time.Time) bool {
	return r.Status == StatusPending && !now.Before(r.ExpiresAt)
}
