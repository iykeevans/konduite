package notifications

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Service lists and marks a user's own notifications. Every call checks
// workspace membership with authz.Can, and every repository call is scoped to
// the caller's id, so a user never sees another user's rows.
type Service struct {
	repo Repository
	az   Authorizer
}

// NewService returns a Service backed by repo.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

func (s *Service) canView(ctx context.Context, p auth.Principal, workspaceID uuid.UUID) error {
	return s.az.Can(ctx, p, authz.ActionViewNotifications, authz.Workspace(workspaceID))
}

// List returns a page of p's notifications in in.WorkspaceID, newest first.
func (s *Service) List(ctx context.Context, p auth.Principal, in ListInput) (Page, error) {
	if in.WorkspaceID == uuid.Nil {
		return Page{}, errs.Invalid("invalid notification query", map[string]string{"workspace_id": "required"})
	}
	if err := s.canView(ctx, p, in.WorkspaceID); err != nil {
		return Page{}, err
	}
	items, err := s.repo.List(ctx, ListFilter{
		UserID: p.ID, WorkspaceID: in.WorkspaceID, UnreadOnly: in.UnreadOnly, After: in.After, Limit: in.Limit + 1,
	})
	if err != nil {
		return Page{}, err
	}
	if len(items) <= in.Limit {
		return Page{Items: items}, nil
	}
	items = items[:in.Limit]
	last := items[len(items)-1]
	return Page{Items: items, Next: &Position{CreatedAt: last.CreatedAt, ID: last.ID}}, nil
}

// MarkRead marks one of p's notifications read. Another user's notification,
// or one in a workspace p has left, is not found.
func (s *Service) MarkRead(ctx context.Context, p auth.Principal, id uuid.UUID) (Notification, error) {
	notFound := errs.NotFound("notification not found")
	if p.ID == uuid.Nil {
		return Notification{}, errs.Unauthenticated("authentication required")
	}
	n, err := s.repo.Get(ctx, p.ID, id)
	if errors.Is(err, ErrNotFound) {
		return Notification{}, notFound
	}
	if err != nil {
		return Notification{}, err
	}
	if err := s.canView(ctx, p, n.WorkspaceID); err != nil {
		if e, ok := errs.As(err); ok && (e.Kind == errs.KindNotFound || e.Kind == errs.KindForbidden) {
			return Notification{}, notFound
		}
		return Notification{}, err
	}
	n, err = s.repo.MarkRead(ctx, p.ID, id)
	if errors.Is(err, ErrNotFound) {
		return Notification{}, notFound
	}
	return n, err
}

// MarkAllRead marks every unread notification p has in workspaceID read and
// returns how many it marked.
func (s *Service) MarkAllRead(ctx context.Context, p auth.Principal, workspaceID uuid.UUID) (int64, error) {
	if workspaceID == uuid.Nil {
		return 0, errs.Invalid("invalid request", map[string]string{"workspace_id": "required"})
	}
	if err := s.canView(ctx, p, workspaceID); err != nil {
		return 0, err
	}
	return s.repo.MarkAllRead(ctx, p.ID, workspaceID)
}
