package agentsessions

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Service serves reads of session records.
type Service struct {
	repo Repository
	az   Authorizer
}

// NewService returns a Service reading through repo.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

// ListForAgent returns a page of an agent's sessions, most recent activity
// first, to anyone who can view the agents of its workspace. An agent the
// caller cannot see is a 404, the same as a missing one.
func (s *Service) ListForAgent(ctx context.Context, p auth.Principal, agentID uuid.UUID, limit int, after *Position) (Page, error) {
	notFound := errs.NotFound("agent not found")
	a, err := s.repo.Agent(ctx, agentID)
	if errors.Is(err, ErrNotFound) {
		return Page{}, notFound
	}
	if err != nil {
		return Page{}, err
	}
	if err := s.az.Can(ctx, p, authz.ActionViewAgents, authz.Workspace(a.WorkspaceID)); err != nil {
		if e, ok := errs.As(err); ok && e.Kind == errs.KindNotFound {
			return Page{}, notFound
		}
		return Page{}, err
	}
	items, err := s.repo.ListByAgent(ctx, a.ID, after, limit+1)
	if err != nil {
		return Page{}, err
	}
	return paginate(items, limit), nil
}

// ListForRuntime returns a page of the sessions on rt, the runtime a verified
// runtime access token names. The token is the authorization, and the runtime
// sees only its own agents' sessions.
func (s *Service) ListForRuntime(ctx context.Context, rt Runtime, limit int, after *Position) (Page, error) {
	if rt.ID == uuid.Nil || rt.WorkspaceID == uuid.Nil {
		return Page{}, errs.Unauthenticated("invalid runtime access token")
	}
	items, err := s.repo.ListByRuntime(ctx, rt, after, limit+1)
	if err != nil {
		return Page{}, err
	}
	return paginate(items, limit), nil
}

func paginate(items []Session, limit int) Page {
	if len(items) <= limit {
		return Page{Items: items}
	}
	items = items[:limit]
	last := items[len(items)-1]
	return Page{Items: items, Next: &Position{ActivityAt: last.LastActivityAt, ID: last.ID}}
}
