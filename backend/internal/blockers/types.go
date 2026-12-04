// Package blockers raises and resolves the blockers of a project: things
// that stop people or agents from making progress. Raising or resolving one
// enqueues blocker.created or blocker.resolved in the same transaction.
package blockers

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// KindAgent is the principal kind of an agent. authz.WithGrants registers the
// grants for it (SEC-003), which is what lets an agent raise a blocker.
const KindAgent auth.Kind = "agent"

// Status of a blocker, as stored in blockers.status.
const (
	StatusOpen     = "open"
	StatusResolved = "resolved"
)

// Field limits. The migration's CHECKs hold the same limits.
const (
	MaxTitleLen       = 200
	MaxDescriptionLen = 10000
	MaxResolutionLen  = 10000
)

// ActorKind says whether a user or an agent acted.
type ActorKind string

// Actor kinds, as stored in raised_by_type and resolved_by_type.
const (
	ActorUser  ActorKind = "user"
	ActorAgent ActorKind = "agent"
)

// Actor is who raised or resolved a blocker.
type Actor struct {
	Kind ActorKind
	ID   uuid.UUID
}

// Blocker is a stored blocker. ResolvedBy and ResolvedAt are nil while open.
type Blocker struct {
	ID             uuid.UUID
	WorkspaceID    uuid.UUID
	ProjectID      uuid.UUID
	ConversationID *uuid.UUID
	Title          string
	Description    string
	Status         string
	RaisedBy       Actor
	Resolution     string
	ResolvedBy     *Actor
	ResolvedAt     *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// RaiseInput is what a caller supplies to raise a blocker.
type RaiseInput struct {
	Title          string
	Description    string
	ConversationID *uuid.UUID
}

// ResolveInput is what a caller supplies to resolve a blocker.
type ResolveInput struct {
	Resolution string
}

// Cursor marks the last blocker of a page. Lists run newest first.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// ListInput asks for up to Limit blockers of a project after the cursor. An
// empty Status lists both.
type ListInput struct {
	Status string
	After  *Cursor
	Limit  int
}

// Page is a page of blockers. Next is the cursor for the following page, nil
// on the last page.
type Page struct {
	Items []Blocker
	Next  *Cursor
}

// NewBlocker is a blocker to store. The repository reads the workspace from
// the project row, never from the caller.
type NewBlocker struct {
	ProjectID      uuid.UUID
	ConversationID *uuid.UUID
	Title          string
	Description    string
	RaisedBy       Actor
}

// ListFilter selects at most Limit blockers of a project, newest first.
type ListFilter struct {
	ProjectID uuid.UUID
	Status    string
	After     *Cursor
	Limit     int
}

// Repository errors.
var (
	ErrNotFound                 = errors.New("blockers: not found")
	ErrProjectNotFound          = errors.New("blockers: project not found")
	ErrConversationNotInProject = errors.New("blockers: conversation is not in the project")
)

// Authorizer is the part of *authz.Authorizer the service uses.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Repository stores blockers. It does no authorization: the service checks
// first.
type Repository interface {
	// Create stores the blocker, an audit entry and a blocker.created outbox
	// event in one transaction. It returns ErrProjectNotFound or
	// ErrConversationNotInProject.
	Create(ctx context.Context, n NewBlocker) (Blocker, error)
	// Get returns blocker id or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Blocker, error)
	List(ctx context.Context, f ListFilter) ([]Blocker, error)
	// Resolve marks the blocker resolved by by and, in the same transaction,
	// records an audit entry and enqueues blocker.resolved. A blocker that is
	// already resolved is returned as stored with resolved false and nothing
	// is written, so a retry never emits a second event. It returns
	// ErrNotFound.
	Resolve(ctx context.Context, id uuid.UUID, by Actor, resolution string) (b Blocker, resolved bool, err error)
}
