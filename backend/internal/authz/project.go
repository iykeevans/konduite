package authz

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// ProjectRole is a user's role in a project, as stored in project_members.role.
type ProjectRole string

// Project roles.
const (
	ProjectRoleMaintainer  ProjectRole = "maintainer"
	ProjectRoleContributor ProjectRole = "contributor"
	ProjectRoleViewer      ProjectRole = "viewer"
)

// Project-scoped actions. Check them against Project(id).
const (
	ActionViewProject          Action = "project.view"
	ActionUpdateProject        Action = "project.update"
	ActionDeleteProject        Action = "project.delete"
	ActionViewProjectMembers   Action = "project.members.view"
	ActionManageProjectMembers Action = "project.members.manage"
	ActionManageProjectAgents  Action = "project.agents.manage"
	// ActionContribute covers posting messages and creating or changing
	// tasks, blockers and decisions in the project.
	ActionContribute Action = "project.contribute"
)

var projectEveryone = []ProjectRole{ProjectRoleMaintainer, ProjectRoleContributor, ProjectRoleViewer}

var projectAllowed = map[Action][]ProjectRole{
	ActionViewProject:          projectEveryone,
	ActionUpdateProject:        {ProjectRoleMaintainer},
	ActionDeleteProject:        {ProjectRoleMaintainer},
	ActionViewProjectMembers:   projectEveryone,
	ActionManageProjectMembers: {ProjectRoleMaintainer},
	ActionManageProjectAgents:  {ProjectRoleMaintainer},
	ActionContribute:           {ProjectRoleMaintainer, ProjectRoleContributor},
}

// AgentGrantable lists the project actions an agent may hold. canProjectByGrant
// refuses every other action even when a grant row names it, so the cap does
// not depend on the agent_project_access CHECK constraint alone.
var AgentGrantable = []Action{ActionViewProject, ActionContribute}

// Workspace owners and admins maintain every project in their workspace
// without a project_members row.
var implicitMaintainers = []Role{RoleOwner, RoleAdmin}

// ImplicitMaintainers returns the workspace roles that maintain, and so can
// view, every project in the workspace. Queries that list visible projects
// filter with it rather than calling Can per row.
func ImplicitMaintainers() []Role { return slices.Clone(implicitMaintainers) }

// Project returns the resource for project id. Can resolves the project's
// workspace itself, so callers never pair a project with a workspace.
func Project(id uuid.UUID) Resource { return Resource{ProjectID: id} }

// ProjectMembership is a user's standing in a project and its workspace.
// ProjectRole is empty when the user is a workspace member with no
// project_members row.
type ProjectMembership struct {
	WorkspaceID   uuid.UUID
	WorkspaceRole Role
	ProjectRole   ProjectRole
}

// ProjectMemberships looks up a user's standing in a project. It returns
// ErrNotMember when the project does not exist or the user is not a member
// of the project's workspace.
type ProjectMemberships interface {
	ProjectMembership(ctx context.Context, projectID, userID uuid.UUID) (ProjectMembership, error)
}

// Directory looks up both workspace and project standing. NewWithProjects
// takes one.
type Directory interface {
	Memberships
	ProjectMemberships
}

// ErrNoProjectLookup is returned by Can for a Project resource when the
// Authorizer was built by New from a Memberships that cannot look up
// projects. It is a wiring bug, so it is a 500.
var ErrNoProjectLookup = errors.New("authz: memberships cannot look up projects")

// ErrNoGrant is returned by a Grants lookup when the principal has no grant
// in the project, including when the project does not exist.
var ErrNoGrant = errors.New("authz: no project grant")

// ProjectGrant is what a non-user principal was explicitly granted in one
// project. WorkspaceID is the project's workspace.
type ProjectGrant struct {
	WorkspaceID uuid.UUID
	Actions     []Action
}

// Grants looks up the grant a non-user principal (an agent) holds in a
// project. It is the hook for agent_project_access.
type Grants interface {
	ProjectGrant(ctx context.Context, principalID, projectID uuid.UUID) (ProjectGrant, error)
}

// Option configures an Authorizer.
type Option func(*Authorizer)

// WithGrants authorizes principals of kind on Project resources through g.
// Such principals can do only what g returns; they still cannot see
// Workspace resources.
func WithGrants(kind auth.Kind, g Grants) Option {
	return func(a *Authorizer) { a.grants[kind] = g }
}

func (a *Authorizer) canProject(ctx context.Context, p auth.Principal, action Action, r Resource) error {
	if p.Kind != auth.KindUser {
		return a.canProjectByGrant(ctx, p, action, r)
	}

	if a.projects == nil {
		return ErrNoProjectLookup
	}
	m, err := a.projects.ProjectMembership(ctx, r.ProjectID, p.ID)
	if errors.Is(err, ErrNotMember) {
		return projectNotFound()
	}
	if err != nil {
		return fmt.Errorf("authz: look up project role: %w", err)
	}
	if outsideScope(p, m.WorkspaceID) || (r.WorkspaceID != uuid.Nil && r.WorkspaceID != m.WorkspaceID) {
		return projectNotFound()
	}

	if roles, ok := projectAllowed[action]; ok {
		if slices.Contains(implicitMaintainers, m.WorkspaceRole) || slices.Contains(roles, m.ProjectRole) {
			return nil
		}
		return forbidden()
	}
	if slices.Contains(allowed[action], m.WorkspaceRole) {
		return nil
	}
	return forbidden()
}

func (a *Authorizer) canProjectByGrant(ctx context.Context, p auth.Principal, action Action, r Resource) error {
	g, ok := a.grants[p.Kind]
	if !ok {
		return projectNotFound()
	}
	grant, err := g.ProjectGrant(ctx, p.ID, r.ProjectID)
	if errors.Is(err, ErrNoGrant) {
		return projectNotFound()
	}
	if err != nil {
		return fmt.Errorf("authz: look up project grant: %w", err)
	}
	if r.WorkspaceID != uuid.Nil && r.WorkspaceID != grant.WorkspaceID {
		return projectNotFound()
	}
	if slices.Contains(AgentGrantable, action) && slices.Contains(grant.Actions, action) {
		return nil
	}
	return forbidden()
}

func projectNotFound() error { return errs.NotFound("project not found") }
