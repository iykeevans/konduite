package projectagents_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/projectagents"
)

type fakeAgent struct {
	workspace uuid.UUID
	owner     uuid.UUID
}

// fakeRepo is the Repository and also the authz.Directory and authz.Grants
// the real authorizer reads, so tests exercise the real role matrix.
type fakeRepo struct {
	mu        sync.Mutex
	workspace uuid.UUID
	projects  map[uuid.UUID]uuid.UUID
	wsMembers map[uuid.UUID]authz.Role
	pMembers  map[uuid.UUID]map[uuid.UUID]authz.ProjectRole
	agents    map[uuid.UUID]fakeAgent
	grants    map[[2]uuid.UUID]projectagents.Grant
	writes    int
	clock     time.Time
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		workspace: uuid.New(),
		projects:  map[uuid.UUID]uuid.UUID{},
		wsMembers: map[uuid.UUID]authz.Role{},
		pMembers:  map[uuid.UUID]map[uuid.UUID]authz.ProjectRole{},
		agents:    map[uuid.UUID]fakeAgent{},
		grants:    map[[2]uuid.UUID]projectagents.Grant{},
		clock:     time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
	}
}

func (f *fakeRepo) Role(_ context.Context, ws, userID uuid.UUID) (authz.Role, error) {
	r, ok := f.wsMembers[userID]
	if !ok || ws != f.workspace {
		return "", authz.ErrNotMember
	}
	return r, nil
}

func (f *fakeRepo) ProjectMembership(_ context.Context, projectID, userID uuid.UUID) (authz.ProjectMembership, error) {
	ws, ok := f.projects[projectID]
	if !ok {
		return authz.ProjectMembership{}, authz.ErrNotMember
	}
	role, ok := f.wsMembers[userID]
	if !ok {
		return authz.ProjectMembership{}, authz.ErrNotMember
	}
	return authz.ProjectMembership{WorkspaceID: ws, WorkspaceRole: role, ProjectRole: f.pMembers[projectID][userID]}, nil
}

func (f *fakeRepo) ProjectGrant(_ context.Context, agentID, projectID uuid.UUID) (authz.ProjectGrant, error) {
	g, ok := f.grants[[2]uuid.UUID{agentID, projectID}]
	if !ok {
		return authz.ProjectGrant{}, authz.ErrNoGrant
	}
	return authz.ProjectGrant{WorkspaceID: g.WorkspaceID, Actions: g.Permissions}, nil
}

func (f *fakeRepo) List(_ context.Context, projectID uuid.UUID, after projectagents.Cursor, limit int) ([]projectagents.Grant, error) {
	var all []projectagents.Grant
	for k, g := range f.grants {
		if k[1] == projectID && (g.GrantedAt.After(after.GrantedAt) || (g.GrantedAt.Equal(after.GrantedAt) && g.AgentID.String() > after.AgentID.String())) {
			all = append(all, g)
		}
	}
	slices.SortFunc(all, func(a, b projectagents.Grant) int {
		if c := a.GrantedAt.Compare(b.GrantedAt); c != 0 {
			return c
		}
		return slices.Compare([]byte(a.AgentID.String()), []byte(b.AgentID.String()))
	})
	return all[:min(limit, len(all))], nil
}

func (f *fakeRepo) agentIn(projectID, agentID uuid.UUID) (uuid.UUID, error) {
	ws, ok := f.projects[projectID]
	if !ok {
		return uuid.Nil, projectagents.ErrProjectNotFound
	}
	if a, ok := f.agents[agentID]; !ok || a.workspace != ws {
		return uuid.Nil, projectagents.ErrAgentNotFound
	}
	return ws, nil
}

func (f *fakeRepo) Put(_ context.Context, c projectagents.Change) (projectagents.Grant, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws, err := f.agentIn(c.ProjectID, c.AgentID)
	if err != nil {
		return projectagents.Grant{}, false, err
	}
	key := [2]uuid.UUID{c.AgentID, c.ProjectID}
	g, exists := f.grants[key]
	if exists && slices.Equal(g.Permissions, c.Permissions) {
		return g, false, nil
	}
	f.writes++
	f.clock = f.clock.Add(time.Second)
	if !exists {
		g = projectagents.Grant{AgentID: c.AgentID, ProjectID: c.ProjectID, WorkspaceID: ws, GrantedBy: c.ActorID, GrantedAt: f.clock}
	}
	g.Permissions, g.UpdatedAt = c.Permissions, f.clock
	f.grants[key] = g
	return g, !exists, nil
}

func (f *fakeRepo) Revoke(_ context.Context, c projectagents.Change) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.agentIn(c.ProjectID, c.AgentID); err != nil {
		return err
	}
	key := [2]uuid.UUID{c.AgentID, c.ProjectID}
	if _, ok := f.grants[key]; ok {
		f.writes++
		delete(f.grants, key)
	}
	return nil
}

func (f *fakeRepo) RuntimeOwner(_ context.Context, projectID, agentID uuid.UUID) (uuid.UUID, error) {
	if _, err := f.agentIn(projectID, agentID); err != nil {
		return uuid.Nil, err
	}
	return f.agents[agentID].owner, nil
}

type fixture struct {
	svc     *projectagents.Service
	repo    *fakeRepo
	project uuid.UUID
	agent   uuid.UUID
	// runtimeOwner is a workspace developer with no project role who owns the
	// agent's runtime.
	runtimeOwner auth.Principal
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo := newFakeRepo()
	az := authz.NewWithProjects(repo, authz.WithGrants(auth.KindAgent, repo))
	f := fixture{
		svc:          projectagents.NewService(repo, az),
		repo:         repo,
		project:      uuid.New(),
		agent:        uuid.New(),
		runtimeOwner: user(uuid.New()),
	}
	repo.projects[f.project] = repo.workspace
	repo.pMembers[f.project] = map[uuid.UUID]authz.ProjectRole{}
	repo.wsMembers[f.runtimeOwner.ID] = authz.RoleDeveloper
	repo.agents[f.agent] = fakeAgent{workspace: repo.workspace, owner: f.runtimeOwner.ID}
	return f
}

func user(id uuid.UUID) auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: id} }

func (f fixture) member(ws authz.Role, project authz.ProjectRole) auth.Principal {
	p := user(uuid.New())
	f.repo.wsMembers[p.ID] = ws
	if project != "" {
		f.repo.pMembers[f.project][p.ID] = project
	}
	return p
}

func wantKind(t *testing.T, err error, want errs.Kind) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		return
	}
	if e, ok := errs.As(err); !ok || e.Kind != want {
		t.Fatalf("err = %v, want kind %q", err, want)
	}
}

func TestPutRoleMatrix(t *testing.T) {
	tests := []struct {
		name    string
		ws      authz.Role
		project authz.ProjectRole
		want    errs.Kind
	}{
		{"workspace owner", authz.RoleOwner, "", ""},
		{"workspace admin", authz.RoleAdmin, "", ""},
		{"project maintainer", authz.RoleDeveloper, authz.ProjectRoleMaintainer, ""},
		{"project contributor", authz.RoleDeveloper, authz.ProjectRoleContributor, errs.KindForbidden},
		{"project viewer", authz.RoleProjectManager, authz.ProjectRoleViewer, errs.KindForbidden},
		{"workspace developer without a project role", authz.RoleDeveloper, "", errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			_, _, err := f.svc.Put(t.Context(), f.member(tt.ws, tt.project), f.project, f.agent, []string{"project.view"})
			wantKind(t, err, tt.want)
			_, granted := f.repo.grants[[2]uuid.UUID{f.agent, f.project}]
			if granted != (tt.want == "") {
				t.Errorf("grant stored = %v with result %q", granted, tt.want)
			}
		})
	}

	t.Run("a user outside the workspace", func(t *testing.T) {
		f := newFixture(t)
		_, _, err := f.svc.Put(t.Context(), user(uuid.New()), f.project, f.agent, []string{"project.view"})
		wantKind(t, err, errs.KindNotFound)
	})
	t.Run("a project that does not exist", func(t *testing.T) {
		f := newFixture(t)
		_, _, err := f.svc.Put(t.Context(), f.member(authz.RoleOwner, ""), uuid.New(), f.agent, []string{"project.view"})
		wantKind(t, err, errs.KindNotFound)
	})
}

func TestAgentCannotGrantOrRevokeAccess(t *testing.T) {
	f := newFixture(t)
	other := uuid.New()
	f.repo.agents[other] = fakeAgent{workspace: f.repo.workspace, owner: uuid.New()}
	caller := auth.Principal{Kind: auth.KindAgent, ID: f.agent}
	f.repo.grants[[2]uuid.UUID{f.agent, f.project}] = projectagents.Grant{
		AgentID: f.agent, ProjectID: f.project, WorkspaceID: f.repo.workspace,
		Permissions: []authz.Action{authz.ActionViewProject, authz.ActionContribute},
	}

	_, _, err := f.svc.Put(t.Context(), caller, f.project, other, []string{"project.view"})
	wantKind(t, err, errs.KindForbidden)
	wantKind(t, f.svc.Revoke(t.Context(), caller, f.project, f.agent), errs.KindForbidden)

	if _, ok := f.repo.grants[[2]uuid.UUID{f.agent, f.project}]; !ok {
		t.Error("an agent removed its own grant")
	}
}

func TestPutValidatesPermissions(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")
	tests := map[string][]string{
		"none":                 nil,
		"empty":                {},
		"update":               {"project.update"},
		"delete":               {"project.delete"},
		"manage agents":        {"project.agents.manage"},
		"manage members":       {"project.members.manage"},
		"unknown":              {"nonsense"},
		"valid plus forbidden": {"project.view", "project.delete"},
		"blank":                {" "},
	}
	for name, perms := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := f.svc.Put(t.Context(), owner, f.project, f.agent, perms)
			wantKind(t, err, errs.KindInvalid)
			if e, _ := errs.As(err); e.Fields["permissions"] == "" {
				t.Errorf("details = %v, want a permissions field error", e.Fields)
			}
		})
	}
	if f.repo.writes != 0 {
		t.Errorf("%d writes after invalid requests, want 0", f.repo.writes)
	}
}

func TestPutNormalizesPermissions(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")

	g, created, err := f.svc.Put(t.Context(), owner, f.project, f.agent, []string{" project.contribute", "project.view", "project.contribute"})
	if err != nil || !created {
		t.Fatalf("Put = %v, created %v", err, created)
	}
	want := []authz.Action{authz.ActionContribute, authz.ActionViewProject}
	if !slices.Equal(g.Permissions, want) {
		t.Errorf("permissions = %v, want %v", g.Permissions, want)
	}
}

func TestPutCreatesThenReplaces(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")

	_, created, err := f.svc.Put(t.Context(), owner, f.project, f.agent, []string{"project.view"})
	if err != nil || !created {
		t.Fatalf("first Put = %v, created %v, want created", err, created)
	}
	same, created, err := f.svc.Put(t.Context(), owner, f.project, f.agent, []string{"project.view"})
	if err != nil || created {
		t.Fatalf("repeat Put = %v, created %v, want not created", err, created)
	}
	if f.repo.writes != 1 {
		t.Errorf("writes = %d after a repeat of the same grant, want 1", f.repo.writes)
	}
	changed, created, err := f.svc.Put(t.Context(), owner, f.project, f.agent, []string{"project.view", "project.contribute"})
	if err != nil || created {
		t.Fatalf("changing Put = %v, created %v, want replaced", err, created)
	}
	if len(changed.Permissions) != 2 || changed.GrantedBy != same.GrantedBy {
		t.Errorf("changed = %+v, want two permissions and the original granter", changed)
	}
	if f.repo.writes != 2 {
		t.Errorf("writes = %d, want 2", f.repo.writes)
	}
}

func TestPutAgentMustBeInTheProjectsWorkspace(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")
	foreign := uuid.New()
	f.repo.agents[foreign] = fakeAgent{workspace: uuid.New(), owner: uuid.New()}

	for name, agent := range map[string]uuid.UUID{"unknown agent": uuid.New(), "agent in another workspace": foreign, "no agent": uuid.Nil} {
		t.Run(name, func(t *testing.T) {
			_, _, err := f.svc.Put(t.Context(), owner, f.project, agent, []string{"project.view"})
			wantKind(t, err, errs.KindInvalid)
			if e, _ := errs.As(err); e.Fields["agent_id"] == "" {
				t.Errorf("details = %v, want an agent_id field error", e.Fields)
			}
		})
	}
}

func TestRevoke(t *testing.T) {
	grant := func(f fixture) {
		f.repo.grants[[2]uuid.UUID{f.agent, f.project}] = projectagents.Grant{
			AgentID: f.agent, ProjectID: f.project, WorkspaceID: f.repo.workspace,
			Permissions: []authz.Action{authz.ActionViewProject},
		}
	}
	tests := []struct {
		name   string
		caller func(f fixture) auth.Principal
		want   errs.Kind
	}{
		{"workspace admin", func(f fixture) auth.Principal { return f.member(authz.RoleAdmin, "") }, ""},
		{"project maintainer", func(f fixture) auth.Principal { return f.member(authz.RoleDeveloper, authz.ProjectRoleMaintainer) }, ""},
		{"runtime owner with no project role", func(f fixture) auth.Principal { return f.runtimeOwner }, ""},
		{"project contributor who does not own the runtime", func(f fixture) auth.Principal {
			return f.member(authz.RoleDeveloper, authz.ProjectRoleContributor)
		}, errs.KindForbidden},
		{"developer who does not own the runtime", func(f fixture) auth.Principal { return f.member(authz.RoleDeveloper, "") }, errs.KindNotFound},
		{"outsider", func(fixture) auth.Principal { return user(uuid.New()) }, errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			grant(f)

			wantKind(t, f.svc.Revoke(t.Context(), tt.caller(f), f.project, f.agent), tt.want)

			_, left := f.repo.grants[[2]uuid.UUID{f.agent, f.project}]
			if left != (tt.want != "") {
				t.Errorf("grant left = %v with result %q", left, tt.want)
			}
		})
	}
}

func TestRuntimeOwnerCannotGrant(t *testing.T) {
	f := newFixture(t)

	_, _, err := f.svc.Put(t.Context(), f.runtimeOwner, f.project, f.agent, []string{"project.view"})

	wantKind(t, err, errs.KindNotFound)
}

func TestRuntimeOwnerWhoLeftTheWorkspaceCannotRevoke(t *testing.T) {
	f := newFixture(t)
	f.repo.grants[[2]uuid.UUID{f.agent, f.project}] = projectagents.Grant{AgentID: f.agent, ProjectID: f.project, WorkspaceID: f.repo.workspace}
	delete(f.repo.wsMembers, f.runtimeOwner.ID)

	wantKind(t, f.svc.Revoke(t.Context(), f.runtimeOwner, f.project, f.agent), errs.KindNotFound)
	if len(f.repo.grants) != 1 {
		t.Error("a user outside the workspace removed a grant")
	}
}

func TestRevokeIsIdempotent(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")

	for range 2 {
		wantKind(t, f.svc.Revoke(t.Context(), owner, f.project, f.agent), "")
	}
	if f.repo.writes != 0 {
		t.Errorf("writes = %d revoking a grant that never existed, want 0", f.repo.writes)
	}
}

func TestRevokeUnknownAgentIs404(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")

	wantKind(t, f.svc.Revoke(t.Context(), owner, f.project, uuid.New()), errs.KindNotFound)
}

func TestListRoles(t *testing.T) {
	tests := []struct {
		name    string
		ws      authz.Role
		project authz.ProjectRole
		want    errs.Kind
	}{
		{"workspace owner", authz.RoleOwner, "", ""},
		{"project viewer", authz.RoleProjectManager, authz.ProjectRoleViewer, ""},
		{"project contributor", authz.RoleDeveloper, authz.ProjectRoleContributor, ""},
		{"workspace developer without a project role", authz.RoleDeveloper, "", errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			_, err := f.svc.List(t.Context(), f.member(tt.ws, tt.project), f.project, projectagents.Cursor{}, 10)
			wantKind(t, err, tt.want)
		})
	}

	t.Run("a granted agent may list", func(t *testing.T) {
		f := newFixture(t)
		f.repo.grants[[2]uuid.UUID{f.agent, f.project}] = projectagents.Grant{
			AgentID: f.agent, ProjectID: f.project, WorkspaceID: f.repo.workspace,
			Permissions: []authz.Action{authz.ActionViewProject},
		}
		_, err := f.svc.List(t.Context(), auth.Principal{Kind: auth.KindAgent, ID: f.agent}, f.project, projectagents.Cursor{}, 10)
		wantKind(t, err, "")
	})
}

func TestListPaginates(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")
	for range 3 {
		id := uuid.New()
		f.repo.agents[id] = fakeAgent{workspace: f.repo.workspace, owner: uuid.New()}
		if _, _, err := f.svc.Put(t.Context(), owner, f.project, id, []string{"project.view"}); err != nil {
			t.Fatal(err)
		}
	}

	first, err := f.svc.List(t.Context(), owner, f.project, projectagents.Cursor{}, 2)
	if err != nil || len(first.Items) != 2 || first.Next == nil {
		t.Fatalf("first page = %+v, %v, want two items and a cursor", first, err)
	}
	second, err := f.svc.List(t.Context(), owner, f.project, *first.Next, 2)
	if err != nil || len(second.Items) != 1 || second.Next != nil {
		t.Fatalf("second page = %+v, %v, want one item and no cursor", second, err)
	}

	_, err = f.svc.List(t.Context(), owner, f.project, projectagents.Cursor{}, 0)
	wantKind(t, err, errs.KindInvalid)
}
