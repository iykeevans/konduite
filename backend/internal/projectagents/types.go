// Package projectagents lists and manages which agents may act in a project
// and what they may do there. An agent can hold only project.view and
// project.contribute; it can never update or delete a project or manage its
// members or agents.
package projectagents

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

// Grantable lists the permissions an agent may hold. It matches the CHECK on
// agent_project_access.permissions.
var Grantable = []authz.Action{authz.ActionViewProject, authz.ActionContribute}

// Grant is an agent's access to a project. Permissions is sorted. DisplayName
// is empty when the agent has none.
type Grant struct {
	AgentID     uuid.UUID
	ProjectID   uuid.UUID
	WorkspaceID uuid.UUID
	RuntimeID   uuid.UUID
	Provider    string
	Name        string
	DisplayName string
	Permissions []authz.Action
	GrantedBy   uuid.UUID
	GrantedAt   time.Time
	UpdatedAt   time.Time
}

// Cursor is a position in a grant list ordered by grant time then agent id.
// The zero value starts at the beginning.
type Cursor struct {
	GrantedAt time.Time
	AgentID   uuid.UUID
}

// Page is one page of grants. Next is nil on the last page.
type Page struct {
	Items []Grant
	Next  *Cursor
}

// Change asks the repository to set AgentID's permissions in a project, or
// remove its access, on behalf of ActorID.
type Change struct {
	ProjectID   uuid.UUID
	ActorID     uuid.UUID
	AgentID     uuid.UUID
	Permissions []authz.Action
}

// Repository errors.
var (
	ErrAgentNotFound   = errors.New("projectagents: agent not found in the project's workspace")
	ErrProjectNotFound = errors.New("projectagents: project not found")
)

// Repository stores agent project access. Every write records its audit log
// entry and its outbox event in the same transaction, and locks the agent row
// so concurrent changes to one agent apply in turn.
type Repository interface {
	// List returns up to limit grants after the cursor.
	List(ctx context.Context, projectID uuid.UUID, after Cursor, limit int) ([]Grant, error)
	// Put gives the agent exactly c.Permissions, reporting whether it
	// created the grant. Setting the permissions it already has writes
	// nothing. It returns ErrAgentNotFound or ErrProjectNotFound.
	Put(ctx context.Context, c Change) (Grant, bool, error)
	// Revoke removes the grant. Revoking a grant that does not exist
	// succeeds and writes nothing. It returns ErrAgentNotFound or
	// ErrProjectNotFound.
	Revoke(ctx context.Context, c Change) error
	// RuntimeOwner returns the user who owns the runtime hosting the agent.
	// It returns ErrAgentNotFound when the agent is not in the project's
	// workspace.
	RuntimeOwner(ctx context.Context, projectID, agentID uuid.UUID) (uuid.UUID, error)
}
