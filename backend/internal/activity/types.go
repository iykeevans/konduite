// Package activity serves a project's activity feed: one newest-first
// timeline merged from independent sources (messages today; tasks, blockers,
// decisions and executions once their tables exist).
package activity

import (
	"bytes"
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Authorizer is the part of *authz.Authorizer the service uses.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Item is one entry in the feed. ID is unique across sources and, with
// OccurredAt, gives the feed a total order. Details holds small
// kind-specific fields (ids and types, never message content).
type Item struct {
	ID           uuid.UUID
	Kind         string
	OccurredAt   time.Time
	ActorType    string
	ActorID      uuid.UUID
	ResourceType string
	ResourceID   uuid.UUID
	Details      map[string]any
}

// Position is a point in the feed ordered by time then id. The zero value
// means "from the newest item".
type Position struct {
	OccurredAt time.Time
	ID         uuid.UUID
}

// IsZero reports whether p is the start of the feed.
func (p Position) IsZero() bool { return p.OccurredAt.IsZero() && p.ID == uuid.Nil }

// Compare orders positions by time, then id: -1, 0 or 1.
func (p Position) Compare(o Position) int {
	if c := p.OccurredAt.Compare(o.OccurredAt); c != 0 {
		return c
	}
	return bytes.Compare(p.ID[:], o.ID[:])
}

// Before reports whether p sorts before o.
func (p Position) Before(o Position) bool { return p.Compare(o) < 0 }

// Position returns where the item sits in the feed.
func (i Item) Position() Position { return Position{OccurredAt: i.OccurredAt, ID: i.ID} }

// Source supplies one kind of activity to the feed. To add a source,
// implement it in its own file and list it in DefaultSources.
type Source interface {
	// Name identifies the source in errors.
	Name() string
	// List returns at most limit of the project's items that sort strictly
	// before the position (all of them when it is zero), newest first by
	// (OccurredAt, ID) descending.
	List(ctx context.Context, projectID uuid.UUID, before Position, limit int) ([]Item, error)
}

// Page is one page of the feed. Next is nil on the last page.
type Page struct {
	Items []Item
	Next  *Position
}
