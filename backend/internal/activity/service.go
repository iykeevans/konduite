package activity

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Service reads the activity feed. The caller comes from the verified
// token, never from the request.
type Service struct {
	az      Authorizer
	sources []Source
}

// NewService returns a Service merging sources and checking permissions
// with az.
func NewService(az Authorizer, sources ...Source) *Service {
	return &Service{az: az, sources: sources}
}

// List returns up to limit feed items older than before to anyone who can
// view the project. A caller who cannot see the project gets 404.
func (s *Service) List(ctx context.Context, p auth.Principal, projectID uuid.UUID, before Position, limit int) (Page, error) {
	if limit < 1 {
		return Page{}, errs.Invalid("invalid pagination parameters", map[string]string{"limit": "must be at least 1"})
	}
	if err := s.az.Can(ctx, p, authz.ActionViewProject, authz.Project(projectID)); err != nil {
		if e, ok := errs.As(err); ok && e.Kind == errs.KindForbidden {
			return Page{}, errs.NotFound("project not found")
		}
		return Page{}, err
	}

	var all []Item
	for _, src := range s.sources {
		items, err := src.List(ctx, projectID, before, limit+1)
		if err != nil {
			return Page{}, fmt.Errorf("activity: %s: %w", src.Name(), err)
		}
		all = append(all, items...)
	}
	slices.SortFunc(all, func(a, b Item) int { return -a.Position().Compare(b.Position()) })

	page := Page{Items: all}
	if len(all) > limit {
		page.Items = all[:limit]
		next := page.Items[limit-1].Position()
		page.Next = &next
	}
	return page, nil
}
