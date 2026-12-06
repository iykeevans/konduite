package approvals

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// fakeRepo keeps requests in memory and applies the same settle and expiry
// rules as the Postgres repository.
type fakeRepo struct {
	mu       sync.Mutex
	projects map[uuid.UUID]uuid.UUID
	rows     map[uuid.UUID]*Request
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{projects: map[uuid.UUID]uuid.UUID{}, rows: map[uuid.UUID]*Request{}}
}

func (f *fakeRepo) ProjectWorkspace(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
	ws, ok := f.projects[id]
	if !ok {
		return uuid.Nil, ErrNotFound
	}
	return ws, nil
}

func (f *fakeRepo) Create(_ context.Context, n NewRequest) (Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := Request{
		ID: uuid.New(), WorkspaceID: n.WorkspaceID, ProjectID: n.ProjectID, Kind: n.Kind,
		Status: StatusPending, Payload: n.Payload, RequestedByType: n.Requester.Type,
		RequestedByID: n.Requester.ID, ExpiresAt: n.ExpiresAt, CreatedAt: n.ExpiresAt.Add(-TTL),
	}
	f.rows[r.ID] = &r
	return r, nil
}

func (f *fakeRepo) Get(_ context.Context, id uuid.UUID) (Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[id]
	if !ok {
		return Request{}, ErrNotFound
	}
	return *r, nil
}

func (f *fakeRepo) List(_ context.Context, projectID uuid.UUID, status Status, limit int, now time.Time) ([]Request, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Request
	for _, r := range f.rows {
		if r.ProjectID != projectID {
			continue
		}
		expired := r.Expired(now)
		switch {
		case status == "",
			status == StatusPending && r.Status == StatusPending && !expired,
			status == StatusExpired && (r.Status == StatusExpired || expired),
			status != StatusPending && status != StatusExpired && r.Status == status:
			out = append(out, *r)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeRepo) Transition(_ context.Context, t Transition) (Request, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[t.ID]
	if !ok {
		return Request{}, false, ErrNotFound
	}
	changed, err := Settle(r.Status, t.To)
	if err != nil {
		return Request{}, false, err
	}
	if !changed {
		return *r, false, nil
	}
	if !t.Now.Before(r.ExpiresAt) {
		r.Status = StatusExpired
		decidedAt := t.Now
		r.DecidedAt = &decidedAt
		return *r, true, ErrExpired
	}
	r.Status = t.To
	actor := t.Actor.ID
	r.DecidedBy = &actor
	decidedAt := t.Now
	r.DecidedAt = &decidedAt
	return *r, true, nil
}

// fakeAuthz answers each check with the rule for its principal, action and
// resource; a missing rule is a 404 so tests state what is allowed.
type fakeAuthz struct {
	rule func(p auth.Principal, action authz.Action, r authz.Resource) error
}

func (f fakeAuthz) Can(_ context.Context, p auth.Principal, action authz.Action, r authz.Resource) error {
	if f.rule == nil {
		return errs.NotFound("workspace not found")
	}
	return f.rule(p, action, r)
}

type harness struct {
	svc       *Service
	repo      *fakeRepo
	now       time.Time
	workspace uuid.UUID
	project   uuid.UUID
	owner     auth.Principal
	developer auth.Principal
	agent     auth.Principal
}

func newHarness(t *testing.T, opts ...Option) *harness {
	t.Helper()
	h := &harness{
		repo:      newFakeRepo(),
		now:       time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC),
		workspace: uuid.New(),
		project:   uuid.New(),
		owner:     auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		developer: auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		agent:     auth.Principal{Kind: auth.KindAgent, ID: uuid.New()},
	}
	h.repo.projects[h.project] = h.workspace
	// Owner decides and views; the developer and agent only view the project.
	h.svc = NewService(h.repo, fakeAuthz{rule: func(p auth.Principal, action authz.Action, _ authz.Resource) error {
		switch {
		case action == authz.ActionViewProject && (p == h.owner || p == h.developer || p == h.agent):
			return nil
		case action == authz.ActionDecideApproval && p == h.owner:
			return nil
		case action == authz.ActionDecideApproval && p == h.developer:
			return errs.Forbidden("you do not have permission to do this")
		}
		return errs.NotFound("workspace not found")
	}}, opts...)
	h.svc.now = func() time.Time { return h.now }
	return h
}

func (h *harness) create(t *testing.T, p auth.Principal) Request {
	t.Helper()
	r, err := h.svc.Create(context.Background(), p, h.project, CreateInput{
		Kind: "external_action", Payload: map[string]string{"target": "slack"},
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	return r
}

func kindOf(err error) errs.Kind {
	e, ok := errs.As(err)
	if !ok {
		return ""
	}
	return e.Kind
}

func TestCreateRecordsPendingRequestForUserAndAgent(t *testing.T) {
	h := newHarness(t)
	for _, p := range []auth.Principal{h.developer, h.agent} {
		r := h.create(t, p)
		if r.Status != StatusPending {
			t.Fatalf("status = %s, want pending", r.Status)
		}
		if want := h.now.Add(TTL); !r.ExpiresAt.Equal(want) {
			t.Fatalf("expires_at = %v, want %v", r.ExpiresAt, want)
		}
		if r.RequestedByID != p.ID {
			t.Fatalf("requested_by_id = %v, want %v", r.RequestedByID, p.ID)
		}
	}
}

func TestCreateRejectsBadInput(t *testing.T) {
	h := newHarness(t)
	tests := []struct {
		name    string
		kind    string
		payload map[string]string
	}{
		{"unknown kind", "delete_everything", nil},
		{"bad payload key", "external_action", map[string]string{"Target": "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.svc.Create(context.Background(), h.owner, h.project, CreateInput{Kind: tt.kind, Payload: tt.payload})
			if kindOf(err) != errs.KindInvalid {
				t.Fatalf("error = %v, want invalid", err)
			}
		})
	}
}

func TestCreateHidesProjectsThePrincipalCannotView(t *testing.T) {
	h := newHarness(t)
	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	_, err := h.svc.Create(context.Background(), stranger, h.project, CreateInput{Kind: "data_export"})
	if kindOf(err) != errs.KindNotFound {
		t.Fatalf("error = %v, want not found", err)
	}
	_, err = h.svc.Create(context.Background(), h.owner, uuid.New(), CreateInput{Kind: "data_export"})
	if kindOf(err) != errs.KindNotFound {
		t.Fatalf("missing project error = %v, want not found", err)
	}
}

func TestOnlyOwnersAndAdminsDecide(t *testing.T) {
	h := newHarness(t)
	r := h.create(t, h.agent)
	tests := []struct {
		name    string
		p       auth.Principal
		wantErr errs.Kind
	}{
		{"developer gets 403", h.developer, errs.KindForbidden},
		{"agent gets 404", h.agent, errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := h.svc.Approve(context.Background(), tt.p, r.ID)
			if kindOf(err) != tt.wantErr {
				t.Fatalf("Approve() error = %v, want %s", err, tt.wantErr)
			}
		})
	}
	got, err := h.svc.Get(context.Background(), h.owner, r.ID)
	if err != nil || got.Status != StatusPending {
		t.Fatalf("after refused decisions status = %v (err %v), want pending", got.Status, err)
	}
}

func TestDecisionsAreIdempotentAndFinal(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	r := h.create(t, h.developer)
	first, err := h.svc.Approve(ctx, h.owner, r.ID)
	if err != nil || first.Status != StatusApproved || first.DecidedBy == nil || *first.DecidedBy != h.owner.ID {
		t.Fatalf("Approve() = %+v, %v; want approved by owner", first, err)
	}
	again, err := h.svc.Approve(ctx, h.owner, r.ID)
	if err != nil || again.Status != StatusApproved {
		t.Fatalf("repeat Approve() = %v, %v; want approved unchanged", again.Status, err)
	}
	if _, err := h.svc.Deny(ctx, h.owner, r.ID); kindOf(err) != errs.KindConflict {
		t.Fatalf("Deny() after approve error = %v, want conflict", err)
	}
}

func TestRequesterCancelsOwnPendingRequestOnly(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	r := h.create(t, h.developer)
	if _, err := h.svc.Cancel(ctx, h.owner, r.ID); kindOf(err) != errs.KindForbidden {
		t.Fatalf("owner Cancel() error = %v, want forbidden", err)
	}
	got, err := h.svc.Cancel(ctx, h.developer, r.ID)
	if err != nil || got.Status != StatusCancelled {
		t.Fatalf("requester Cancel() = %v, %v; want cancelled", got.Status, err)
	}
	if _, err := h.svc.Approve(ctx, h.owner, r.ID); kindOf(err) != errs.KindConflict {
		t.Fatalf("Approve() after cancel error = %v, want conflict", err)
	}
}

func TestExpiredRequestCannotBeApproved(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	r := h.create(t, h.developer)
	h.now = r.ExpiresAt
	shown, err := h.svc.Get(ctx, h.developer, r.ID)
	if err != nil || shown.Status != StatusExpired {
		t.Fatalf("Get() status = %v (err %v), want expired", shown.Status, err)
	}
	if _, err := h.svc.Approve(ctx, h.owner, r.ID); kindOf(err) != errs.KindConflict {
		t.Fatalf("Approve() after expiry error = %v, want conflict", err)
	}
	if stored, _ := h.repo.Get(ctx, r.ID); stored.Status != StatusExpired {
		t.Fatalf("stored status = %s, want expired", stored.Status)
	}
}

func TestListValidatesAndShowsExpiry(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	r := h.create(t, h.developer)
	h.now = r.ExpiresAt
	for _, limit := range []int{0, MaxListLimit + 1} {
		if _, err := h.svc.List(ctx, h.owner, h.project, "", limit); kindOf(err) != errs.KindInvalid {
			t.Fatalf("List(limit %d) error = %v, want invalid", limit, err)
		}
	}
	if _, err := h.svc.List(ctx, h.owner, h.project, "bogus", 10); kindOf(err) != errs.KindInvalid {
		t.Fatalf("List(bad status) error = %v, want invalid", err)
	}
	rows, err := h.svc.List(ctx, h.owner, h.project, StatusExpired, 10)
	if err != nil || len(rows) != 1 || rows[0].Status != StatusExpired {
		t.Fatalf("List(expired) = %+v, %v; want one expired row", rows, err)
	}
}

func TestHiddenPassesUnknownErrorsThrough(t *testing.T) {
	err := errors.New("boom")
	if got := hidden(err, "x"); !errors.Is(got, err) {
		t.Fatalf("hidden() = %v, want the original error", got)
	}
}
