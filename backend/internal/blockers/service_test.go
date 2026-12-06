package blockers_test

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/blockers"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

// fakeRepo is also the authz.Memberships and authz.ProjectMemberships the
// real authorizer reads, so tests exercise the real role matrix.
type fakeRepo struct {
	mu          sync.Mutex
	rows        map[uuid.UUID]*blockers.Blocker
	projects    map[uuid.UUID]uuid.UUID // project -> workspace
	wsMembers   map[uuid.UUID]map[uuid.UUID]authz.Role
	pMembers    map[uuid.UUID]map[uuid.UUID]authz.ProjectRole
	convProject map[uuid.UUID]uuid.UUID
	created     int
	resolved    int
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		rows:        map[uuid.UUID]*blockers.Blocker{},
		projects:    map[uuid.UUID]uuid.UUID{},
		wsMembers:   map[uuid.UUID]map[uuid.UUID]authz.Role{},
		pMembers:    map[uuid.UUID]map[uuid.UUID]authz.ProjectRole{},
		convProject: map[uuid.UUID]uuid.UUID{},
	}
}

func (f *fakeRepo) Create(_ context.Context, n blockers.NewBlocker) (blockers.Blocker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws, ok := f.projects[n.ProjectID]
	if !ok {
		return blockers.Blocker{}, blockers.ErrProjectNotFound
	}
	if n.ConversationID != nil && f.convProject[*n.ConversationID] != n.ProjectID {
		return blockers.Blocker{}, blockers.ErrConversationNotInProject
	}
	now := time.Now().Truncate(time.Microsecond)
	b := &blockers.Blocker{
		ID: uuid.New(), WorkspaceID: ws, ProjectID: n.ProjectID, ConversationID: n.ConversationID,
		Title: n.Title, Description: n.Description, Status: blockers.StatusOpen, RaisedBy: n.RaisedBy,
		CreatedAt: now, UpdatedAt: now,
	}
	f.rows[b.ID] = b
	f.created++
	return *b, nil
}

func (f *fakeRepo) Get(_ context.Context, id uuid.UUID) (blockers.Blocker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.rows[id]
	if !ok {
		return blockers.Blocker{}, blockers.ErrNotFound
	}
	return *b, nil
}

func (f *fakeRepo) List(_ context.Context, fl blockers.ListFilter) ([]blockers.Blocker, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []blockers.Blocker
	for _, b := range f.rows {
		if b.ProjectID != fl.ProjectID || (fl.Status != "" && b.Status != fl.Status) {
			continue
		}
		if a := fl.After; a != nil {
			older := b.CreatedAt.Before(a.CreatedAt) || (b.CreatedAt.Equal(a.CreatedAt) && b.ID.String() < a.ID.String())
			if !older {
				continue
			}
		}
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b blockers.Blocker) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID.String(), a.ID.String())
	})
	if len(out) > fl.Limit {
		out = out[:fl.Limit]
	}
	return out, nil
}

func (f *fakeRepo) Resolve(_ context.Context, id uuid.UUID, by blockers.Actor, resolution string) (blockers.Blocker, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.rows[id]
	if !ok {
		return blockers.Blocker{}, false, blockers.ErrNotFound
	}
	if b.Status == blockers.StatusResolved {
		return *b, false, nil
	}
	now := time.Now()
	b.Status, b.Resolution, b.ResolvedBy, b.ResolvedAt = blockers.StatusResolved, resolution, &by, &now
	f.resolved++
	return *b, true, nil
}

func (f *fakeRepo) Role(_ context.Context, workspaceID, userID uuid.UUID) (authz.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	role, ok := f.wsMembers[workspaceID][userID]
	if !ok {
		return "", authz.ErrNotMember
	}
	return role, nil
}

func (f *fakeRepo) ProjectMembership(_ context.Context, projectID, userID uuid.UUID) (authz.ProjectMembership, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws, ok := f.projects[projectID]
	if !ok {
		return authz.ProjectMembership{}, authz.ErrNotMember
	}
	role, ok := f.wsMembers[ws][userID]
	if !ok {
		return authz.ProjectMembership{}, authz.ErrNotMember
	}
	return authz.ProjectMembership{WorkspaceID: ws, WorkspaceRole: role, ProjectRole: f.pMembers[projectID][userID]}, nil
}

type agentGrants struct {
	ws uuid.UUID
	m  map[[2]uuid.UUID][]authz.Action
}

func (g agentGrants) ProjectGrant(_ context.Context, agentID, projectID uuid.UUID) (authz.ProjectGrant, error) {
	a, ok := g.m[[2]uuid.UUID{agentID, projectID}]
	if !ok {
		return authz.ProjectGrant{}, authz.ErrNoGrant
	}
	return authz.ProjectGrant{WorkspaceID: g.ws, Actions: a}, nil
}

type fixture struct {
	svc     *blockers.Service
	repo    *fakeRepo
	ws      uuid.UUID
	project uuid.UUID
	owner   auth.Principal
	grants  agentGrants
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo := newFakeRepo()
	ws := uuid.New()
	grants := agentGrants{ws: ws, m: map[[2]uuid.UUID][]authz.Action{}}
	f := fixture{
		svc:     blockers.NewService(repo, authz.New(repo, authz.WithGrants(auth.KindAgent, grants))),
		repo:    repo,
		ws:      ws,
		project: uuid.New(),
		owner:   newUser(),
		grants:  grants,
	}
	repo.projects[f.project] = f.ws
	repo.wsMembers[f.ws] = map[uuid.UUID]authz.Role{f.owner.ID: authz.RoleOwner}
	repo.pMembers[f.project] = map[uuid.UUID]authz.ProjectRole{}
	return f
}

func (f fixture) projectMember(role authz.ProjectRole) auth.Principal {
	p := newUser()
	f.repo.wsMembers[f.ws][p.ID] = authz.RoleDeveloper
	f.repo.pMembers[f.project][p.ID] = role
	return p
}

func (f fixture) noRoleMember() auth.Principal {
	p := newUser()
	f.repo.wsMembers[f.ws][p.ID] = authz.RoleDeveloper
	return p
}

func newUser() auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: uuid.New()} }

func wantKind(t *testing.T, err error, kind errs.Kind) {
	t.Helper()
	if e, ok := errs.As(err); !ok || e.Kind != kind {
		t.Fatalf("err = %v, want kind %s", err, kind)
	}
}

func (f fixture) raise(t *testing.T, p auth.Principal) blockers.Blocker {
	t.Helper()
	b, err := f.svc.Raise(t.Context(), p, f.project, blockers.RaiseInput{Title: "Staging is down"})
	if err != nil {
		t.Fatalf("raise: %v", err)
	}
	return b
}

func TestRaiseByProjectRole(t *testing.T) {
	tests := []struct {
		role authz.ProjectRole
		want errs.Kind
	}{
		{authz.ProjectRoleMaintainer, ""},
		{authz.ProjectRoleContributor, ""},
		{authz.ProjectRoleViewer, errs.KindForbidden},
	}
	for _, tt := range tests {
		t.Run(string(tt.role), func(t *testing.T) {
			f := newFixture(t)
			p := f.projectMember(tt.role)
			b, err := f.svc.Raise(t.Context(), p, f.project, blockers.RaiseInput{Title: "  Staging is down ", Description: "502s"})
			if tt.want != "" {
				wantKind(t, err, tt.want)
				if f.repo.created != 0 {
					t.Error("a forbidden raise stored a blocker")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if b.Title != "Staging is down" || b.Status != blockers.StatusOpen || b.RaisedBy != (blockers.Actor{Kind: blockers.ActorUser, ID: p.ID}) || b.ProjectID != f.project {
				t.Errorf("blocker = %+v", b)
			}
		})
	}
}

func TestRaiseHidesTheProject(t *testing.T) {
	f := newFixture(t)
	for name, p := range map[string]auth.Principal{"non-member": newUser(), "member with no project role": f.noRoleMember()} {
		_, err := f.svc.Raise(t.Context(), p, f.project, blockers.RaiseInput{Title: "x"})
		if e, ok := errs.As(err); !ok || e.Kind != errs.KindNotFound || e.Message != "project not found" {
			t.Errorf("%s: err = %v, want project not found", name, err)
		}
	}
}

func TestAgentRaisesWithGrant(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	f.grants.m[[2]uuid.UUID{agent.ID, f.project}] = []authz.Action{authz.ActionContribute}

	b := f.raise(t, agent)
	if b.RaisedBy != (blockers.Actor{Kind: blockers.ActorAgent, ID: agent.ID}) {
		t.Errorf("RaisedBy = %+v, want the agent", b.RaisedBy)
	}

	ungranted := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	_, err := f.svc.Raise(t.Context(), ungranted, f.project, blockers.RaiseInput{Title: "x"})
	wantKind(t, err, errs.KindNotFound)

	viewOnly := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	f.grants.m[[2]uuid.UUID{viewOnly.ID, f.project}] = []authz.Action{authz.ActionViewProject}
	_, err = f.svc.Raise(t.Context(), viewOnly, f.project, blockers.RaiseInput{Title: "x"})
	wantKind(t, err, errs.KindForbidden)
}

func TestRaiseValidates(t *testing.T) {
	f := newFixture(t)
	tests := map[string]struct {
		in    blockers.RaiseInput
		field string
	}{
		"empty title":      {blockers.RaiseInput{Title: "  "}, "title"},
		"long title":       {blockers.RaiseInput{Title: strings.Repeat("a", 201)}, "title"},
		"long description": {blockers.RaiseInput{Title: "x", Description: strings.Repeat("a", 10001)}, "description"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := f.svc.Raise(t.Context(), f.owner, f.project, tt.in)
			e, ok := errs.As(err)
			if !ok || e.Kind != errs.KindInvalid || e.Fields[tt.field] == "" {
				t.Fatalf("err = %v, want invalid with field %s", err, tt.field)
			}
		})
	}
}

func TestRaiseRejectsConversationOfAnotherProject(t *testing.T) {
	f := newFixture(t)
	conv := uuid.New()
	f.repo.convProject[conv] = uuid.New()
	_, err := f.svc.Raise(t.Context(), f.owner, f.project, blockers.RaiseInput{Title: "x", ConversationID: &conv})
	e, ok := errs.As(err)
	if !ok || e.Kind != errs.KindInvalid || e.Fields["conversation_id"] == "" {
		t.Fatalf("err = %v, want invalid conversation_id", err)
	}

	f.repo.convProject[conv] = f.project
	b, err := f.svc.Raise(t.Context(), f.owner, f.project, blockers.RaiseInput{Title: "x", ConversationID: &conv})
	if err != nil || b.ConversationID == nil || *b.ConversationID != conv {
		t.Fatalf("raise = %+v, %v", b, err)
	}
}

func TestGetUsesTheBlockersProject(t *testing.T) {
	f := newFixture(t)
	b := f.raise(t, f.owner)
	viewer := f.projectMember(authz.ProjectRoleViewer)

	if got, err := f.svc.Get(t.Context(), viewer, b.ID); err != nil || got.ID != b.ID {
		t.Fatalf("viewer get = %+v, %v", got, err)
	}
	for name, p := range map[string]auth.Principal{"stranger": newUser(), "no project role": f.noRoleMember()} {
		_, err := f.svc.Get(t.Context(), p, b.ID)
		if e, ok := errs.As(err); !ok || e.Kind != errs.KindNotFound || e.Message != "blocker not found" {
			t.Errorf("%s: err = %v, want blocker not found", name, err)
		}
	}
	_, err := f.svc.Get(t.Context(), f.owner, uuid.New())
	wantKind(t, err, errs.KindNotFound)
}

func TestListFiltersByStatusAndPages(t *testing.T) {
	f := newFixture(t)
	var ids []uuid.UUID
	for range 3 {
		ids = append(ids, f.raise(t, f.owner).ID)
		time.Sleep(time.Millisecond)
	}
	if _, _, err := f.svc.Resolve(t.Context(), f.owner, ids[0], blockers.ResolveInput{Resolution: "fixed"}); err != nil {
		t.Fatal(err)
	}

	open, err := f.svc.List(t.Context(), f.owner, f.project, blockers.ListInput{Status: blockers.StatusOpen, Limit: 10})
	if err != nil || len(open.Items) != 2 || open.Next != nil {
		t.Fatalf("open = %+v, %v", open, err)
	}

	p1, err := f.svc.List(t.Context(), f.owner, f.project, blockers.ListInput{Limit: 2})
	if err != nil || len(p1.Items) != 2 || p1.Next == nil || p1.Items[0].ID != ids[2] {
		t.Fatalf("page 1 = %+v, %v (want newest first with a cursor)", p1, err)
	}
	p2, err := f.svc.List(t.Context(), f.owner, f.project, blockers.ListInput{Limit: 2, After: p1.Next})
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID != ids[0] || p2.Next != nil {
		t.Fatalf("page 2 = %+v, %v", p2, err)
	}

	_, err = f.svc.List(t.Context(), f.owner, f.project, blockers.ListInput{Status: "bogus", Limit: 10})
	wantKind(t, err, errs.KindInvalid)
	_, err = f.svc.List(t.Context(), newUser(), f.project, blockers.ListInput{Limit: 10})
	wantKind(t, err, errs.KindNotFound)
}

func TestResolve(t *testing.T) {
	f := newFixture(t)
	b := f.raise(t, f.owner)
	contributor := f.projectMember(authz.ProjectRoleContributor)

	got, changed, err := f.svc.Resolve(t.Context(), contributor, b.ID, blockers.ResolveInput{Resolution: " rolled back "})
	if err != nil || !changed {
		t.Fatalf("resolve = %+v, %v, %v", got, changed, err)
	}
	if got.Status != blockers.StatusResolved || got.Resolution != "rolled back" || got.ResolvedBy == nil || got.ResolvedBy.ID != contributor.ID {
		t.Errorf("blocker = %+v", got)
	}

	again, changed, err := f.svc.Resolve(t.Context(), f.owner, b.ID, blockers.ResolveInput{Resolution: "other"})
	if err != nil || changed || again.Resolution != "rolled back" || f.repo.resolved != 1 {
		t.Errorf("retry = %+v, changed %v, err %v, resolutions %d; want the original, unchanged", again, changed, err, f.repo.resolved)
	}
}

func TestResolveRejects(t *testing.T) {
	f := newFixture(t)
	b := f.raise(t, f.owner)
	viewer := f.projectMember(authz.ProjectRoleViewer)

	_, _, err := f.svc.Resolve(t.Context(), viewer, b.ID, blockers.ResolveInput{})
	wantKind(t, err, errs.KindForbidden)
	_, _, err = f.svc.Resolve(t.Context(), newUser(), b.ID, blockers.ResolveInput{})
	wantKind(t, err, errs.KindNotFound)
	_, _, err = f.svc.Resolve(t.Context(), f.owner, b.ID, blockers.ResolveInput{Resolution: strings.Repeat("a", 10001)})
	wantKind(t, err, errs.KindInvalid)
	if f.repo.resolved != 0 {
		t.Error("a rejected resolve changed the blocker")
	}
}
