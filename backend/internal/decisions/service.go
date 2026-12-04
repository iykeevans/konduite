package decisions

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

const (
	maxTitleLength       = 200
	maxDescriptionLength = 4000
	maxBodyLength        = 4000
	maxOutcomeLength     = 2000
)

// Service is the decision use cases. Every method takes the caller from the
// verified token, never from the request body.
type Service struct {
	repo Repository
	az   Authorizer
}

// NewService returns a Service storing decisions in repo and checking
// permissions with az.
func NewService(repo Repository, az Authorizer) *Service {
	return &Service{repo: repo, az: az}
}

// Create opens a decision in projectID. Anyone who can contribute to the
// project may.
func (s *Service) Create(ctx context.Context, p auth.Principal, projectID uuid.UUID, in CreateInput) (Decision, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Description = strings.TrimSpace(in.Description)
	fields := map[string]string{}
	checkTitle(fields, "title", in.Title)
	checkLength(fields, "description", in.Description, maxDescriptionLength)
	if len(fields) > 0 {
		return Decision{}, errs.Invalid("invalid decision", fields)
	}
	if err := s.authorizeContribute(ctx, p, projectID); err != nil {
		return Decision{}, err
	}
	d, err := s.repo.Create(ctx, NewDecision{ProjectID: projectID, Actor: actor(p), CreateInput: in})
	return d, domainError(err)
}

// Get returns decision id with its proposals and history if p may view its
// project.
func (s *Service) Get(ctx context.Context, p auth.Principal, id uuid.UUID) (Detail, error) {
	d, err := s.repo.Detail(ctx, id)
	if err != nil {
		return Detail{}, domainError(err)
	}
	if err := s.authorize(ctx, p, d.ProjectID, authz.ActionViewProject); err != nil {
		return Detail{}, decisionHidden(err)
	}
	return d, nil
}

// List returns a page of the decisions in projectID, newest first.
func (s *Service) List(ctx context.Context, p auth.Principal, projectID uuid.UUID, in ListInput) (ListPage, error) {
	if in.Limit < 1 {
		return ListPage{}, errs.Invalid("invalid pagination parameters", map[string]string{"limit": "must be at least 1"})
	}
	if in.Status != "" && !validStatus(in.Status) {
		return ListPage{}, errs.Invalid("invalid status filter", map[string]string{"status": "must be open, accepted, rejected or withdrawn"})
	}
	if err := s.authorize(ctx, p, projectID, authz.ActionViewProject); err != nil {
		return ListPage{}, err
	}
	items, err := s.repo.List(ctx, projectID, in.Status, in.After, in.Limit+1)
	if err != nil {
		return ListPage{}, err
	}
	page := ListPage{Items: items}
	if len(items) > in.Limit {
		page.Items = items[:in.Limit]
		last := page.Items[in.Limit-1]
		page.Next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	return page, nil
}

// AddProposal puts an option forward for an open decision.
func (s *Service) AddProposal(ctx context.Context, p auth.Principal, decisionID uuid.UUID, in ProposalInput) (Proposal, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.Body = strings.TrimSpace(in.Body)
	fields := map[string]string{}
	checkTitle(fields, "title", in.Title)
	checkLength(fields, "body", in.Body, maxBodyLength)
	if len(fields) > 0 {
		return Proposal{}, errs.Invalid("invalid proposal", fields)
	}
	if err := s.authorizeDecision(ctx, p, decisionID); err != nil {
		return Proposal{}, err
	}
	proposal, err := s.repo.AddProposal(ctx, NewProposal{DecisionID: decisionID, Actor: actor(p), ProposalInput: in})
	return proposal, domainError(err)
}

// Resolve accepts one of the proposals, rejects the decision or withdraws
// it, and records the outcome. A resolved decision is final.
func (s *Service) Resolve(ctx context.Context, p auth.Principal, decisionID uuid.UUID, in ResolveInput) (Decision, error) {
	in.Outcome = strings.TrimSpace(in.Outcome)
	fields := map[string]string{}
	switch in.Status {
	case StatusAccepted:
		if in.ProposalID == nil {
			fields["proposal_id"] = "required when accepting"
		}
	case StatusRejected, StatusWithdrawn:
		if in.ProposalID != nil {
			fields["proposal_id"] = "only allowed when accepting"
		}
	default:
		fields["status"] = "must be accepted, rejected or withdrawn"
	}
	if in.Outcome == "" && (in.Status == StatusAccepted || in.Status == StatusRejected) {
		fields["outcome"] = "required"
	}
	checkLength(fields, "outcome", in.Outcome, maxOutcomeLength)
	if len(fields) > 0 {
		return Decision{}, errs.Invalid("invalid resolution", fields)
	}
	if err := s.authorizeDecision(ctx, p, decisionID); err != nil {
		return Decision{}, err
	}
	d, err := s.repo.Resolve(ctx, Resolution{DecisionID: decisionID, Actor: actor(p), ResolveInput: in})
	return d, domainError(err)
}

// authorizeDecision lets p change decision id when it can contribute to the
// decision's project. The project comes from the stored row.
func (s *Service) authorizeDecision(ctx context.Context, p auth.Principal, id uuid.UUID) error {
	d, err := s.repo.Get(ctx, id)
	if err != nil {
		return domainError(err)
	}
	return decisionHidden(s.authorizeContribute(ctx, p, d.ProjectID))
}

func (s *Service) authorizeContribute(ctx context.Context, p auth.Principal, projectID uuid.UUID) error {
	if err := s.authorize(ctx, p, projectID, authz.ActionViewProject); err != nil {
		return err
	}
	return s.authorize(ctx, p, projectID, authz.ActionContribute)
}

// authorize checks action on a project. A workspace member with no project
// role gets 403 from Can, which would confirm the project exists to someone
// the project list hides it from, so view checks turn it into 404.
func (s *Service) authorize(ctx context.Context, p auth.Principal, projectID uuid.UUID, action authz.Action) error {
	err := s.az.Can(ctx, p, action, authz.Project(projectID))
	if e, ok := errs.As(err); ok && e.Kind == errs.KindForbidden && action == authz.ActionViewProject {
		return errs.NotFound("project not found")
	}
	return err
}

// decisionHidden makes a project the caller cannot see read as a missing
// decision, so decision ids cannot be probed.
func decisionHidden(err error) error {
	if e, ok := errs.As(err); ok && e.Kind == errs.KindNotFound {
		return notFound()
	}
	return err
}

func actor(p auth.Principal) Actor { return Actor{Type: string(p.Kind), ID: p.ID} }

func validStatus(s Status) bool {
	switch s {
	case StatusOpen, StatusAccepted, StatusRejected, StatusWithdrawn:
		return true
	}
	return false
}

func checkTitle(fields map[string]string, name, v string) {
	switch {
	case v == "":
		fields[name] = "required"
	case utf8.RuneCountInString(v) > maxTitleLength:
		fields[name] = "must be at most 200 characters"
	}
}

func checkLength(fields map[string]string, name, v string, limit int) {
	if _, set := fields[name]; !set && utf8.RuneCountInString(v) > limit {
		fields[name] = "must be at most " + strconv.Itoa(limit) + " characters"
	}
}

func notFound() error { return errs.NotFound("decision not found") }

func domainError(err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return notFound()
	case errors.Is(err, ErrNotOpen):
		return errs.Conflict("the decision is already resolved")
	case errors.Is(err, ErrProposalNotFound):
		return errs.Invalid("invalid resolution", map[string]string{"proposal_id": "is not a proposal of this decision"})
	}
	return err
}
