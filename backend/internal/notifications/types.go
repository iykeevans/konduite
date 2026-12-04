// Package notifications tells people what needs attention. A consumer turns
// events into one row per interested user, using the rule registered for the
// event type, and a per-user API lists the rows and marks them read.
package notifications

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Notification is one thing that needs a user's attention. It holds ids
// only: the reader loads the resource, so untrusted content never lands here.
type Notification struct {
	ID           uuid.UUID
	WorkspaceID  uuid.UUID
	UserID       uuid.UUID
	EventID      uuid.UUID
	EventType    string
	Kind         string
	ResourceType string
	ResourceID   uuid.UUID
	CreatedAt    time.Time
	ReadAt       *time.Time
}

// Position is where a page ends, in newest-first order.
type Position struct {
	CreatedAt time.Time `json:"t"`
	ID        uuid.UUID `json:"id"`
}

// ListInput asks for a page of p's notifications in one workspace.
type ListInput struct {
	WorkspaceID uuid.UUID
	UnreadOnly  bool
	Limit       int
	After       *Position
}

// Page is one page of notifications. Next is nil on the last page.
type Page struct {
	Items []Notification
	Next  *Position
}

// ListFilter selects at most Limit of UserID's notifications, newest first,
// strictly after After.
type ListFilter struct {
	UserID      uuid.UUID
	WorkspaceID uuid.UUID
	UnreadOnly  bool
	After       *Position
	Limit       int
}

// ErrNotFound is returned when the notification does not exist or belongs to
// another user.
var ErrNotFound = errors.New("notifications: not found")

// Repository stores notifications. Every method is scoped to one user: no
// call can read or change another user's rows.
type Repository interface {
	List(ctx context.Context, f ListFilter) ([]Notification, error)
	Get(ctx context.Context, userID, id uuid.UUID) (Notification, error)
	// MarkRead sets read_at once; marking a read notification keeps its time.
	MarkRead(ctx context.Context, userID, id uuid.UUID) (Notification, error)
	// MarkAllRead returns how many notifications it marked.
	MarkAllRead(ctx context.Context, userID, workspaceID uuid.UUID) (int64, error)
}

// Authorizer is the authz.Authorizer method the service needs.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}
