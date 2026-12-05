package projectagents

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Service is the agent project access use cases. Every method takes the
// caller from the verified token, never from the request body.
type Service struct {
	repo Repository
	az   Authorizer
}

// NewService returns a Service storing access in repo and checking
// permissions with az.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

// List returns a page of the agents with access to projectID to anyone who
// can view the project.
func (s *Service) List(ctx context.Context, p auth.Principal, projectID uuid.UUID, after Cursor, limit int) (Page, error) {
	if limit < 1 {
		return Page{}, errs.Invalid("invalid pagination parameters", map[string]string{"limit": "must be at least 1"})
	}
	if err := s.canView(ctx, p, projectID); err != nil {
		return Page{}, err
	}
	items, err := s.repo.List(ctx, projectID, after, limit+1)
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.Next = &Cursor{GrantedAt: last.GrantedAt, AgentID: last.AgentID}
	}
	return page, nil
}

// Put gives agentID exactly the listed permissions in the project, creating
// the grant or replacing the one it has, and reports whether it created it.
// Maintainers and workspace owners and admins may. The runtime owner may not
// grant unless they also maintain the project.
func (s *Service) Put(ctx context.Context, p auth.Principal, projectID, agentID uuid.UUID, permissions []string) (Grant, bool, error) {
	fields := map[string]string{}
	perms, msg := normalize(permissions)
	if msg != "" {
		fields["permissions"] = msg
	}
	if agentID == uuid.Nil {
		fields["agent_id"] = "required"
	}
	if len(fields) > 0 {
		return Grant{}, false, errs.Invalid("invalid agent access", fields)
	}
	if err := s.canManage(ctx, p, projectID); err != nil {
		return Grant{}, false, err
	}
	g, created, err := s.repo.Put(ctx, Change{ProjectID: projectID, ActorID: p.ID, AgentID: agentID, Permissions: perms})
	if errors.Is(err, ErrAgentNotFound) {
		return Grant{}, false, errs.Invalid("invalid agent access", map[string]string{"agent_id": "must be an agent in the project's workspace"})
	}
	return g, created, domainError(err)
}

// Revoke removes agentID's access to the project. Maintainers and workspace
// owners and admins may, and so may the owner of the agent's runtime while
// they are in the workspace. Revoking access the agent does not have
// succeeds.
func (s *Service) Revoke(ctx context.Context, p auth.Principal, projectID, agentID uuid.UUID) error {
	if err := s.canManage(ctx, p, projectID); err != nil {
		if !s.isRuntimeOwner(ctx, p, projectID, agentID, err) {
			return err
		}
	}
	return domainError(s.repo.Revoke(ctx, Change{ProjectID: projectID, ActorID: p.ID, AgentID: agentID}))
}

// isRuntimeOwner reports whether denied, the refusal from canManage, may be
// overridden because p owns the runtime hosting the agent. Only a user who
// can still see the agent's workspace qualifies, and a lookup failure is
// treated as a refusal so it never widens access.
func (s *Service) isRuntimeOwner(ctx context.Context, p auth.Principal, projectID, agentID uuid.UUID, denied error) bool {
	if p.Kind != auth.KindUser {
		return false
	}
	if e, ok := errs.As(denied); !ok || (e.Kind != errs.KindNotFound && e.Kind != errs.KindForbidden) {
		return false
	}
	owner, err := s.repo.RuntimeOwner(ctx, projectID, agentID)
	if err != nil || owner != p.ID {
		return false
	}
	return s.az.Can(ctx, p, authz.ActionViewWorkspace, authz.Project(projectID)) == nil
}

// canView turns authz's 403 for a workspace member with no project role into
// 404, as the projects package does: the project list hides those projects.
func (s *Service) canView(ctx context.Context, p auth.Principal, projectID uuid.UUID) error {
	err := s.az.Can(ctx, p, authz.ActionViewProject, authz.Project(projectID))
	if e, ok := errs.As(err); ok && e.Kind == errs.KindForbidden {
		return errs.NotFound("project not found")
	}
	return err
}

func (s *Service) canManage(ctx context.Context, p auth.Principal, projectID uuid.UUID) error {
	if err := s.canView(ctx, p, projectID); err != nil {
		return err
	}
	return s.az.Can(ctx, p, authz.ActionManageProjectAgents, authz.Project(projectID))
}

const permissionsMessage = "must list at least one of project.view, project.contribute"

// normalize trims, dedupes and sorts permissions, returning a message when
// the list is empty or holds anything an agent cannot have.
func normalize(in []string) ([]authz.Action, string) {
	out := make([]authz.Action, 0, len(in))
	for _, raw := range in {
		a := authz.Action(strings.TrimSpace(raw))
		if !slices.Contains(Grantable, a) {
			return nil, permissionsMessage
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, permissionsMessage
	}
	slices.Sort(out)
	return out, ""
}

func domainError(err error) error {
	switch {
	case errors.Is(err, ErrAgentNotFound):
		return errs.NotFound("agent not found")
	case errors.Is(err, ErrProjectNotFound):
		return errs.NotFound("project not found")
	}
	return err
}
