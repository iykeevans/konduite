// Package authz decides whether a principal may perform an action on a
// resource. Authorizer.Can is the single entry point; handlers and workers
// never check roles or membership themselves.
//
// The contract callers must meet:
//
//   - Call Can before reading or changing anything in the workspace, and
//     before revealing whether the target exists.
//   - Build the Resource from data the server owns: the workspace id in the
//     URL for workspace routes, the project id in the URL for project routes,
//     or the workspace_id or project_id of the stored row for anything inside
//     them. Never from a request body or message content.
//   - Pass the error to httpx.Error unchanged. A non-member gets the same 404
//     as a missing workspace or project, so the response never reveals that
//     one exists. A member without the role gets 403. A failed lookup is a
//     500.
//   - When the check passes but the row itself is missing, return
//     errs.NotFound as usual.
package authz

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Role is a user's role in a workspace, as stored in workspace_members.role.
type Role string

// Workspace roles.
const (
	RoleOwner          Role = "owner"
	RoleAdmin          Role = "admin"
	RoleDeveloper      Role = "developer"
	RoleProjectManager Role = "project_manager"
)

// Action is something a principal wants to do.
type Action string

// Workspace-scoped actions.
const (
	ActionViewWorkspace      Action = "workspace.view"
	ActionUpdateWorkspace    Action = "workspace.update"
	ActionDeleteWorkspace    Action = "workspace.delete"
	ActionViewMembers        Action = "workspace.members.view"
	ActionManageMembers      Action = "workspace.members.manage"
	ActionViewProjects       Action = "workspace.projects.view"
	ActionCreateProject      Action = "workspace.projects.create"
	ActionRegisterRuntime    Action = "workspace.runtimes.register"
	ActionViewRuntimes       Action = "workspace.runtimes.view"
	ActionRevokeRuntime      Action = "workspace.runtimes.revoke"
	ActionRevokeOwnRuntime   Action = "workspace.runtimes.revoke_own"
	ActionViewAgents         Action = "workspace.agents.view"
	ActionManageAgents       Action = "workspace.agents.manage"
	ActionViewAuditLog       Action = "workspace.audit_log.view"
	ActionManageIntegrations Action = "workspace.integrations.manage"

	ActionViewConversations  Action = "workspace.conversations.view"
	ActionCreateConversation Action = "workspace.conversations.create"

	ActionViewNotifications Action = "workspace.notifications.view"

	// ActionApproveExecution decides approvals for agent runs (SEC-006). Owners
	// and admins only; message content never grants it.
	ActionApproveExecution Action = "workspace.executions.approve"

	// ActionDecideApproval decides generic approval requests (COL-005). Owners
	// and admins only, like ActionApproveExecution.
	ActionDecideApproval Action = "workspace.approvals.decide"
)

// Conversation-scoped actions. Check them against Conversation(id, ...). A
// user gets the rule of the workspace or project the conversation is in; an
// agent gets them only by participation (see conversation.go).
const (
	ActionViewConversation       Action = "conversation.view"
	ActionContributeConversation Action = "conversation.contribute"
)

var everyone = []Role{RoleOwner, RoleAdmin, RoleDeveloper, RoleProjectManager}

var allowed = map[Action][]Role{
	ActionViewWorkspace:      everyone,
	ActionUpdateWorkspace:    {RoleOwner, RoleAdmin},
	ActionDeleteWorkspace:    {RoleOwner},
	ActionViewMembers:        everyone,
	ActionManageMembers:      {RoleOwner, RoleAdmin},
	ActionViewProjects:       everyone,
	ActionCreateProject:      {RoleOwner, RoleAdmin, RoleProjectManager},
	ActionRegisterRuntime:    {RoleOwner, RoleAdmin, RoleDeveloper},
	ActionViewRuntimes:       everyone,
	ActionRevokeRuntime:      {RoleOwner, RoleAdmin},
	ActionRevokeOwnRuntime:   {RoleOwner, RoleAdmin, RoleDeveloper},
	ActionViewAgents:         everyone,
	ActionManageAgents:       {RoleOwner, RoleAdmin, RoleDeveloper},
	ActionViewAuditLog:       {RoleOwner, RoleAdmin},
	ActionManageIntegrations: {RoleOwner, RoleAdmin},

	ActionViewConversations:  everyone,
	ActionCreateConversation: everyone,

	ActionViewNotifications: everyone,

	ActionApproveExecution: {RoleOwner, RoleAdmin},
	ActionDecideApproval:   {RoleOwner, RoleAdmin},
}

// Resource is what an action targets. Build it with Workspace or Project.
// When both ids are set, the project must belong to that workspace.
type Resource struct {
	WorkspaceID uuid.UUID
	ProjectID   uuid.UUID
	// ConversationID is set for Conversation resources. WorkspaceID and
	// ProjectID then come from the stored conversation row.
	ConversationID uuid.UUID
}

// Workspace returns the resource for workspace id.
func Workspace(id uuid.UUID) Resource { return Resource{WorkspaceID: id} }

// Conversation returns the resource for a stored conversation. projectID is
// uuid.Nil for a workspace-wide conversation. The caller passes the row's own
// workspace and project, never ids from the request.
func Conversation(id, workspaceID, projectID uuid.UUID) Resource {
	return Resource{WorkspaceID: workspaceID, ProjectID: projectID, ConversationID: id}
}

// ErrNotMember is returned by a Memberships lookup when the user has no role
// in the workspace, including when the workspace does not exist.
var ErrNotMember = errors.New("authz: not a workspace member")

// Memberships looks up a user's role in a workspace.
type Memberships interface {
	Role(ctx context.Context, workspaceID, userID uuid.UUID) (Role, error)
}

// Authorizer answers authorization questions. It is safe for concurrent use.
type Authorizer struct {
	members      Memberships
	projects     ProjectMemberships
	grants       map[auth.Kind]Grants
	participants ConversationParticipants
}

// New returns an Authorizer that reads roles from members. It checks Project
// resources only if members also implements ProjectMemberships; otherwise
// they fail with ErrNoProjectLookup. Production wiring uses NewWithProjects,
// which makes the project lookup a compile-time requirement.
func New(members Memberships, opts ...Option) *Authorizer {
	projects, _ := members.(ProjectMemberships)
	return newAuthorizer(members, projects, opts)
}

// NewWithProjects returns an Authorizer that checks both Workspace and
// Project resources through d.
func NewWithProjects(d Directory, opts ...Option) *Authorizer {
	return newAuthorizer(d, d, opts)
}

func newAuthorizer(members Memberships, projects ProjectMemberships, opts []Option) *Authorizer {
	a := &Authorizer{members: members, projects: projects, grants: map[auth.Kind]Grants{}}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Can returns nil if p may perform action on r. Otherwise it returns
// errs.NotFound when p cannot see the workspace, errs.Forbidden when p can
// see it but lacks the role, errs.Unauthenticated for an empty principal, or
// a plain error (a 500) when the lookup fails or r has no workspace or
// project.
func (a *Authorizer) Can(ctx context.Context, p auth.Principal, action Action, r Resource) error {
	if r.WorkspaceID == uuid.Nil && r.ProjectID == uuid.Nil {
		return errors.New("authz: resource has no workspace id")
	}
	if p.ID == uuid.Nil {
		return errs.Unauthenticated("authentication required")
	}
	if r.WorkspaceID != uuid.Nil && outsideScope(p, r.WorkspaceID) {
		if r.ProjectID != uuid.Nil {
			return projectNotFound()
		}
		return notFound()
	}
	if r.ConversationID != uuid.Nil {
		return a.canConversation(ctx, p, action, r)
	}
	if r.ProjectID != uuid.Nil {
		return a.canProject(ctx, p, action, r)
	}
	if p.Kind != auth.KindUser {
		return notFound()
	}

	role, err := a.members.Role(ctx, r.WorkspaceID, p.ID)
	if errors.Is(err, ErrNotMember) {
		return notFound()
	}
	if err != nil {
		return fmt.Errorf("authz: look up workspace role: %w", err)
	}

	for _, ok := range allowed[action] {
		if role == ok {
			return nil
		}
	}
	return forbidden()
}

func outsideScope(p auth.Principal, workspaceID uuid.UUID) bool {
	return p.WorkspaceScope != uuid.Nil && p.WorkspaceScope != workspaceID
}

func notFound() error { return errs.NotFound("workspace not found") }

func forbidden() error { return errs.Forbidden("you do not have permission to do this") }
