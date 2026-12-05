package blockers

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// Service is the blocker use cases. Every method takes the caller from the
// verified principal, never from the request body.
type Service struct {
	repo Repository
	az   Authorizer
}

// NewService returns a Service storing blockers in repo and checking
// permissions with az.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

// Raise opens a blocker on project projectID. p must be able to contribute to
// the project: a user with a contributing role or an agent granted
// project.contribute.
func (s *Service) Raise(ctx context.Context, p auth.Principal, projectID uuid.UUID, in RaiseInput) (Blocker, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	fields := map[string]string{}
	switch {
	case in.Title == "":
		fields["title"] = "required"
	case utf8.RuneCountInString(in.Title) > MaxTitleLen:
		fields["title"] = "must be at most 200 characters"
	}
	if utf8.RuneCountInString(in.Description) > MaxDescriptionLen {
		fields["description"] = "must be at most 10000 characters"
	}
	if in.ConversationID != nil && *in.ConversationID == uuid.Nil {
		fields["conversation_id"] = "must be a conversation id"
	}
	if len(fields) > 0 {
		return Blocker{}, errs.Invalid("invalid blocker", fields)
	}
	actor, ok := actorOf(p)
	if !ok {
		return Blocker{}, projectNotFound()
	}
	if err := s.canContribute(ctx, p, projectID, projectNotFound); err != nil {
		return Blocker{}, err
	}
	b, err := s.repo.Create(ctx, NewBlocker{
		ProjectID: projectID, ConversationID: in.ConversationID,
		Title: in.Title, Description: in.Description, RaisedBy: actor,
	})
	switch {
	case errors.Is(err, ErrProjectNotFound):
		return Blocker{}, projectNotFound()
	case errors.Is(err, ErrConversationNotInProject):
		return Blocker{}, errs.Invalid("invalid blocker", map[string]string{"conversation_id": "must be a conversation in this project"})
	}
	return b, err
}

// Get returns blocker id if p may view its project.
func (s *Service) Get(ctx context.Context, p auth.Principal, id uuid.UUID) (Blocker, error) {
	b, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return Blocker{}, blockerNotFound()
	}
	if err != nil {
		return Blocker{}, err
	}
	if err := s.canView(ctx, p, b.ProjectID, blockerNotFound); err != nil {
		return Blocker{}, err
	}
	return b, nil
}

// List returns a page of the project's blockers, newest first.
func (s *Service) List(ctx context.Context, p auth.Principal, projectID uuid.UUID, in ListInput) (Page, error) {
	fields := map[string]string{}
	if in.Status != "" && in.Status != StatusOpen && in.Status != StatusResolved {
		fields["status"] = "must be open or resolved"
	}
	if in.Limit < 1 {
		fields["limit"] = "must be at least 1"
	}
	if len(fields) > 0 {
		return Page{}, errs.Invalid("invalid blocker query", fields)
	}
	if err := s.canView(ctx, p, projectID, projectNotFound); err != nil {
		return Page{}, err
	}
	items, err := s.repo.List(ctx, ListFilter{ProjectID: projectID, Status: in.Status, After: in.After, Limit: in.Limit + 1})
	if err != nil {
		return Page{}, err
	}
	if len(items) <= in.Limit {
		return Page{Items: items}, nil
	}
	items = items[:in.Limit]
	last := items[len(items)-1]
	return Page{Items: items, Next: &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}}, nil
}

// Resolve closes blocker id. p must be able to contribute to its project.
// changed is false when the blocker was already resolved; the stored one is
// returned unchanged and no event is emitted.
func (s *Service) Resolve(ctx context.Context, p auth.Principal, id uuid.UUID, in ResolveInput) (b Blocker, changed bool, err error) {
	in.Resolution = strings.TrimSpace(in.Resolution)
	if utf8.RuneCountInString(in.Resolution) > MaxResolutionLen {
		return Blocker{}, false, errs.Invalid("invalid blocker", map[string]string{"resolution": "must be at most 10000 characters"})
	}
	actor, ok := actorOf(p)
	if !ok {
		return Blocker{}, false, blockerNotFound()
	}
	stored, err := s.repo.Get(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return Blocker{}, false, blockerNotFound()
	}
	if err != nil {
		return Blocker{}, false, err
	}
	if err := s.canContribute(ctx, p, stored.ProjectID, blockerNotFound); err != nil {
		return Blocker{}, false, err
	}
	b, changed, err = s.repo.Resolve(ctx, id, actor, in.Resolution)
	if errors.Is(err, ErrNotFound) {
		return Blocker{}, false, blockerNotFound()
	}
	return b, changed, err
}

// canView lets p through only if it can view the project. Everyone else gets
// notFound, 403 included: the project list hides a project from a member with
// no role in it, so a 403 would confirm it exists.
func (s *Service) canView(ctx context.Context, p auth.Principal, projectID uuid.UUID, notFound func() error) error {
	err := s.az.Can(ctx, p, authz.ActionViewProject, authz.Project(projectID))
	if e, ok := errs.As(err); ok && (e.Kind == errs.KindNotFound || e.Kind == errs.KindForbidden) {
		return notFound()
	}
	return err
}

// canContribute checks project.contribute alone, because an agent's grant may
// not include project.view. A caller who is denied gets 403 only if it can view
// the project; otherwise notFound.
func (s *Service) canContribute(ctx context.Context, p auth.Principal, projectID uuid.UUID, notFound func() error) error {
	err := s.az.Can(ctx, p, authz.ActionContribute, authz.Project(projectID))
	e, ok := errs.As(err)
	if !ok {
		return err
	}
	switch e.Kind {
	case errs.KindNotFound:
		return notFound()
	case errs.KindForbidden:
		if s.az.Can(ctx, p, authz.ActionViewProject, authz.Project(projectID)) != nil {
			return notFound()
		}
	}
	return err
}

func actorOf(p auth.Principal) (Actor, bool) {
	switch p.Kind {
	case auth.KindUser:
		return Actor{Kind: ActorUser, ID: p.ID}, true
	case auth.KindAgent:
		return Actor{Kind: ActorAgent, ID: p.ID}, true
	}
	return Actor{}, false
}

func projectNotFound() error { return errs.NotFound("project not found") }
func blockerNotFound() error { return errs.NotFound("blocker not found") }
