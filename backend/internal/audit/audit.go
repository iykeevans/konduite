// Package audit writes the append-only audit log. Callers pass the
// transaction's queries so the row commits or rolls back with the change.
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/store"
)

// Actor types, matching the audit_logs CHECK constraint.
const (
	ActorUser        = "user"
	ActorAgent       = "agent"
	ActorRuntime     = "runtime"
	ActorIntegration = "integration"
	ActorSystem      = "system"
)

// Write returns one of these before touching the database.
var (
	ErrUnknownAction     = errors.New("audit: unregistered action")
	ErrBadActor          = errors.New("audit: invalid actor")
	ErrBadResource       = errors.New("audit: invalid resource")
	ErrBadWorkspace      = errors.New("audit: missing workspace")
	ErrNotPlatform       = errors.New("audit: platform entry must not carry a workspace")
	ErrSensitiveMetadata = errors.New("audit: metadata key may hold a secret or content")
)

// Actor is who did it.
type Actor struct {
	Type string
	ID   uuid.UUID
}

// Resource is what it was done to.
type Resource struct {
	Type string
	ID   uuid.UUID
}

// Entry is one audit row. Metadata holds ids and changed field names, never
// message, task or decision text.
type Entry struct {
	WorkspaceID uuid.UUID
	Actor       Actor
	Action      string
	Resource    Resource
	Metadata    any
}

// Inserter is satisfied by *store.Queries.
type Inserter interface {
	InsertAuditLog(ctx context.Context, arg store.InsertAuditLogParams) error
}

var actors = map[string]bool{
	ActorUser: true, ActorAgent: true, ActorRuntime: true, ActorIntegration: true, ActorSystem: true,
}

// deniedFragments are matched against metadata key names only; they cannot
// see a secret stored under an innocent key.
var deniedFragments = []string{"token", "secret", "password", "credential", "content", "body", "text", "key"}

// Write validates e and inserts it through q, which must be bound to the
// caller's transaction.
func Write(ctx context.Context, q Inserter, e Entry) error {
	if e.WorkspaceID == uuid.Nil {
		return ErrBadWorkspace
	}
	return insert(ctx, q, e)
}

// WritePlatform inserts a platform-scope row, one outside any workspace (an
// operator action such as a dead-letter replay). It is the only path that
// stores a NULL workspace_id; e.WorkspaceID must be unset.
func WritePlatform(ctx context.Context, q Inserter, e Entry) error {
	if e.WorkspaceID != uuid.Nil {
		return ErrNotPlatform
	}
	return insert(ctx, q, e)
}

func insert(ctx context.Context, q Inserter, e Entry) error {
	if !Registered(e.Action) {
		return fmt.Errorf("%w: %q", ErrUnknownAction, e.Action)
	}
	if !actors[e.Actor.Type] {
		return fmt.Errorf("%w: type %q", ErrBadActor, e.Actor.Type)
	}
	if e.Resource.Type == "" {
		return ErrBadResource
	}
	meta, err := encodeMetadata(e.Metadata)
	if err != nil {
		return err
	}
	params := store.InsertAuditLogParams{
		ActorType: e.Actor.Type, Action: e.Action,
		ResourceType: e.Resource.Type, Metadata: meta,
	}
	if e.WorkspaceID != uuid.Nil {
		ws := e.WorkspaceID
		params.WorkspaceID = &ws
	}
	if e.Actor.ID != uuid.Nil {
		id := e.Actor.ID
		params.ActorID = &id
	}
	if e.Resource.ID != uuid.Nil {
		id := e.Resource.ID
		params.ResourceID = &id
	}
	return q.InsertAuditLog(ctx, params)
}

func encodeMetadata(m any) ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return nil, err
	}
	if key, bad := deniedKey(generic); bad {
		return nil, fmt.Errorf("%w: %q", ErrSensitiveMetadata, key)
	}
	return raw, nil
}

func deniedKey(v any) (string, bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			lower := strings.ToLower(k)
			for _, frag := range deniedFragments {
				if strings.Contains(lower, frag) {
					return k, true
				}
			}
			if key, bad := deniedKey(child); bad {
				return key, true
			}
		}
	case []any:
		for _, child := range t {
			if key, bad := deniedKey(child); bad {
				return key, true
			}
		}
	}
	return "", false
}
