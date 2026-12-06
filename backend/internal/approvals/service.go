package approvals

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// MaxListLimit caps a page of List. Larger limits are refused, not clamped.
const MaxListLimit = 100

// Service is the approval use cases. The caller comes from the verified
// token. Payloads are data for the owner to read; they never reach authz.
type Service struct {
	repo    Repository
	az      Authorizer
	now     func() time.Time
	metrics *metrics
}

// NewService returns a Service storing requests in repo and checking
// permissions with az.
func NewService(repo Repository, az Authorizer, opts ...Option) *Service {
	return &Service{repo: repo, az: az, now: time.Now, metrics: newMetrics(newOptions(opts...).meterProvider)}
}

// CreateInput asks for an approval of Kind on a project.
type CreateInput struct {
	Kind    string
	Payload map[string]string
}

// Create records a pending request on projectID. A user or an agent may ask
// when it can view the project. The request expires after TTL.
func (s *Service) Create(ctx context.Context, p auth.Principal, projectID uuid.UUID, in CreateInput) (Request, error) {
	fields := map[string]string{}
	if _, ok := Lookup(in.Kind); !ok {
		fields["kind"] = "must be one of " + strings.Join(Kinds(), ", ")
	}
	for k, v := range ValidatePayload(in.Payload) {
		fields[k] = v
	}
	if len(fields) > 0 {
		return Request{}, errs.Invalid("invalid approval request", fields)
	}
	requester, ok := requesterType(p)
	if !ok {
		return Request{}, errs.NotFound("project not found")
	}
	workspaceID, err := s.repo.ProjectWorkspace(ctx, projectID)
	if err != nil {
		return Request{}, hiddenOr(err, errs.NotFound("project not found"))
	}
	if err := s.authorizeView(ctx, p, projectID); err != nil {
		return Request{}, hidden(err, "project not found")
	}
	r, err := s.repo.Create(ctx, NewRequest{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		Kind:        in.Kind,
		Payload:     in.Payload,
		Requester:   Actor{Type: requester, ID: p.ID},
		ExpiresAt:   s.now().Add(TTL),
	})
	if err != nil {
		return Request{}, err
	}
	s.observeRequested(ctx, r)
	return r, nil
}

// Get returns request id if p may view its project. A pending request past
// its expiry is reported as expired even before the stored row is moved.
func (s *Service) Get(ctx context.Context, p auth.Principal, id uuid.UUID) (Request, error) {
	r, err := s.repo.Get(ctx, id)
	if err != nil {
		return Request{}, hiddenOr(err, notFound())
	}
	if err := s.authorizeView(ctx, p, r.ProjectID); err != nil {
		return Request{}, hidden(err, "approval request not found")
	}
	return shown(r, s.now()), nil
}

// List returns up to limit requests on projectID, newest first, with the same
// status display as Get. An empty status matches every status.
func (s *Service) List(ctx context.Context, p auth.Principal, projectID uuid.UUID, status Status, limit int) ([]Request, error) {
	fields := map[string]string{}
	if limit < 1 || limit > MaxListLimit {
		fields["limit"] = fmt.Sprintf("must be between 1 and %d", MaxListLimit)
	}
	if status != "" && !validStatus(status) {
		fields["status"] = "must be pending, approved, denied, cancelled or expired"
	}
	if len(fields) > 0 {
		return nil, errs.Invalid("invalid pagination parameters", fields)
	}
	if err := s.authorizeView(ctx, p, projectID); err != nil {
		return nil, hidden(err, "project not found")
	}
	now := s.now()
	rows, err := s.repo.List(ctx, projectID, status, limit, now)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i] = shown(rows[i], now)
	}
	return rows, nil
}

// Approve releases the requested action. Only a workspace owner or admin may
// approve; agents and other principals get 404.
func (s *Service) Approve(ctx context.Context, p auth.Principal, id uuid.UUID) (Request, error) {
	return s.decide(ctx, p, id, StatusApproved)
}

// Deny refuses the requested action. See Approve.
func (s *Service) Deny(ctx context.Context, p auth.Principal, id uuid.UUID) (Request, error) {
	return s.decide(ctx, p, id, StatusDenied)
}

// Cancel withdraws a pending request. Only the principal that made it may
// cancel it.
func (s *Service) Cancel(ctx context.Context, p auth.Principal, id uuid.UUID) (Request, error) {
	r, err := s.repo.Get(ctx, id)
	if err != nil {
		return Request{}, hiddenOr(err, notFound())
	}
	if err := s.authorizeView(ctx, p, r.ProjectID); err != nil {
		return Request{}, hidden(err, "approval request not found")
	}
	requester, _ := requesterType(p)
	if requester != r.RequestedByType || p.ID != r.RequestedByID {
		return Request{}, errs.Forbidden("only the requester can cancel this approval request")
	}
	return s.settle(ctx, p, id, StatusCancelled)
}

func (s *Service) decide(ctx context.Context, p auth.Principal, id uuid.UUID, to Status) (Request, error) {
	if p.Kind != auth.KindUser {
		return Request{}, notFound()
	}
	r, err := s.repo.Get(ctx, id)
	if err != nil {
		return Request{}, hiddenOr(err, notFound())
	}
	k, ok := Lookup(r.Kind)
	if !ok {
		return Request{}, fmt.Errorf("approvals: stored kind %q is not registered", r.Kind)
	}
	// A member without the role gets 403: the request was already visible to
	// them through the workspace. Only a workspace they cannot see is 404.
	if err := s.az.Can(ctx, p, k.Approver, authz.Workspace(r.WorkspaceID)); err != nil {
		if e, ok := errs.As(err); ok && e.Kind == errs.KindNotFound {
			return Request{}, notFound()
		}
		return Request{}, err
	}
	return s.settle(ctx, p, id, to)
}

func (s *Service) settle(ctx context.Context, p auth.Principal, id uuid.UUID, to Status) (Request, error) {
	r, changed, err := s.repo.Transition(ctx, Transition{
		ID: id, To: to, Actor: Actor{Type: string(p.Kind), ID: p.ID}, Now: s.now(),
	})
	if changed {
		s.observeDecided(ctx, r)
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return Request{}, notFound()
	case errors.Is(err, ErrNotPending):
		return Request{}, errs.Conflict("approval request is no longer pending")
	case errors.Is(err, ErrExpired):
		return Request{}, errs.Conflict("approval request has expired")
	case err != nil:
		return Request{}, err
	}
	return r, nil
}

// authorizeView checks that p may see projectID. Callers turn any refusal
// into their own not-found message so a hidden project cannot be probed.
func (s *Service) authorizeView(ctx context.Context, p auth.Principal, projectID uuid.UUID) error {
	return s.az.Can(ctx, p, authz.ActionViewProject, authz.Project(projectID))
}

// shown reports a pending request past its expiry as expired.
func shown(r Request, now time.Time) Request {
	if r.Expired(now) {
		r.Status = StatusExpired
	}
	return r
}

// requesterType names the principal kind that may own a request.
func requesterType(p auth.Principal) (string, bool) {
	switch p.Kind {
	case auth.KindUser:
		return "user", true
	case auth.KindAgent:
		return "agent", true
	}
	return "", false
}

func validStatus(s Status) bool {
	switch s {
	case StatusPending, StatusApproved, StatusDenied, StatusCancelled, StatusExpired:
		return true
	}
	return false
}

func notFound() error { return errs.NotFound("approval request not found") }

// hidden turns a refusal to see the resource into a not-found with msg.
// Other errors pass through, so an authorization lookup failure stays a 500.
func hidden(err error, msg string) error {
	if e, ok := errs.As(err); ok && (e.Kind == errs.KindNotFound || e.Kind == errs.KindForbidden) {
		return errs.NotFound(msg)
	}
	return err
}

// hiddenOr maps a missing row to fallback and passes other errors through.
func hiddenOr(err, fallback error) error {
	if errors.Is(err, ErrNotFound) {
		return fallback
	}
	return err
}
