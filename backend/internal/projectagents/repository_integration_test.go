//go:build integration

package projectagents_test

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/projectagents"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type pgFixture struct {
	pool    *pgxpool.Pool
	repo    projectagents.Repository
	az      *authz.Authorizer
	ws      uuid.UUID
	project uuid.UUID
	agent   uuid.UUID
	owner   uuid.UUID
}

func newPGFixture(t *testing.T) pgFixture {
	t.Helper()
	pool := dbtest.New(t)
	f := pgFixture{pool: pool, repo: projectagents.NewPostgresRepository(pool), owner: uuid.New()}
	f.ws = f.insertWorkspace(t, "acme")
	f.project = f.insertProject(t, f.ws)
	f.agent = f.insertAgent(t, f.ws)
	q := store.New(pool)
	f.az = authz.NewWithProjects(authz.StoreMemberships(q), authz.WithGrants(auth.KindAgent, authz.StoreGrants(q)))
	return f
}

func (f pgFixture) scan(t *testing.T, dst any, sql string, args ...any) {
	t.Helper()
	if err := f.pool.QueryRow(t.Context(), sql, args...).Scan(dst); err != nil {
		t.Fatal(err)
	}
}

func (f pgFixture) insertWorkspace(t *testing.T, slug string) uuid.UUID {
	var id uuid.UUID
	f.scan(t, &id, `INSERT INTO workspaces (name, slug, created_by) VALUES ($1, $1, $2) RETURNING id`, slug, f.owner)
	return id
}

func (f pgFixture) insertProject(t *testing.T, ws uuid.UUID) uuid.UUID {
	var id uuid.UUID
	f.scan(t, &id, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'api', $2) RETURNING id`, ws, f.owner)
	return id
}

func (f pgFixture) insertAgent(t *testing.T, ws uuid.UUID) uuid.UUID {
	var rt, id uuid.UUID
	f.scan(t, &rt, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`, ws, f.owner)
	f.scan(t, &id, `INSERT INTO agents (workspace_id, runtime_id, provider, name) VALUES ($1, $2, 'claude_code', 'claude') RETURNING id`, ws, rt)
	return id
}

func (f pgFixture) count(t *testing.T, sql string, args ...any) int {
	var n int
	f.scan(t, &n, sql, args...)
	return n
}

func (f pgFixture) change(perms ...authz.Action) projectagents.Change {
	return projectagents.Change{ProjectID: f.project, ActorID: f.owner, AgentID: f.agent, Permissions: perms}
}

func (f pgFixture) audits(t *testing.T, action string) int {
	return f.count(t, `SELECT count(*) FROM audit_logs WHERE action = $1 AND resource_id = $2`, action, f.project)
}

func (f pgFixture) events(t *testing.T, eventType string) int {
	return f.count(t, `SELECT count(*) FROM outbox_events WHERE event_type = $1 AND aggregate_id = $2`, eventType, f.agent)
}

func TestPutWritesGrantAuditAndEventTogether(t *testing.T) {
	f := newPGFixture(t)

	g, created, err := f.repo.Put(t.Context(), f.change(authz.ActionViewProject))
	if err != nil || !created {
		t.Fatalf("Put = %v, created %v", err, created)
	}
	if g.Provider != "claude_code" || g.Name != "claude" || g.GrantedBy != f.owner || g.WorkspaceID != f.ws {
		t.Errorf("grant = %+v", g)
	}
	if n := f.audits(t, "project.agent_granted"); n != 1 {
		t.Errorf("granted audit rows = %d, want 1", n)
	}
	if n := f.events(t, "agent.access.granted"); n != 1 {
		t.Errorf("granted events = %d, want 1", n)
	}

	var payload struct {
		Data struct {
			Permissions []string `json:"permissions"`
			GrantedBy   string   `json:"granted_by"`
		} `json:"data"`
	}
	var raw []byte
	f.scan(t, &raw, `SELECT payload FROM outbox_events WHERE event_type = 'agent.access.granted'`)
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(payload.Data.Permissions, []string{"project.view"}) || payload.Data.GrantedBy != f.owner.String() {
		t.Errorf("payload = %s, want ids and permissions only", raw)
	}
}

func TestPutSamePermissionsWritesNothing(t *testing.T) {
	f := newPGFixture(t)
	first, _, err := f.repo.Put(t.Context(), f.change(authz.ActionViewProject))
	if err != nil {
		t.Fatal(err)
	}

	again, created, err := f.repo.Put(t.Context(), f.change(authz.ActionViewProject))

	if err != nil || created {
		t.Fatalf("Put = %v, created %v, want an unchanged replace", err, created)
	}
	if !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Error("updated_at moved on an unchanged grant")
	}
	if a, e := f.audits(t, "project.agent_granted")+f.audits(t, "project.agent_permissions_changed"), f.events(t, "agent.access.granted"); a != 1 || e != 1 {
		t.Errorf("audit rows = %d, events = %d, want 1 and 1", a, e)
	}
}

func TestPutChangeRecordsFromAndTo(t *testing.T) {
	f := newPGFixture(t)
	if _, _, err := f.repo.Put(t.Context(), f.change(authz.ActionViewProject)); err != nil {
		t.Fatal(err)
	}

	g, created, err := f.repo.Put(t.Context(), f.change(authz.ActionContribute, authz.ActionViewProject))
	if err != nil || created {
		t.Fatalf("Put = %v, created %v", err, created)
	}
	if len(g.Permissions) != 2 {
		t.Errorf("permissions = %v", g.Permissions)
	}

	var raw []byte
	f.scan(t, &raw, `SELECT metadata FROM audit_logs WHERE action = 'project.agent_permissions_changed'`)
	var meta struct {
		From []string `json:"from"`
		To   []string `json:"to"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(meta.From, []string{"project.view"}) || !slices.Equal(meta.To, []string{"project.contribute", "project.view"}) {
		t.Errorf("metadata = %s", raw)
	}
	if n := f.events(t, "agent.access.granted"); n != 2 {
		t.Errorf("granted events = %d, want 2 (grant and change)", n)
	}
}

func TestRevokeWritesAuditAndEventOnce(t *testing.T) {
	f := newPGFixture(t)
	if _, _, err := f.repo.Put(t.Context(), f.change(authz.ActionViewProject)); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := f.repo.Revoke(t.Context(), f.change()); err != nil {
			t.Fatal(err)
		}
	}

	if n := f.count(t, `SELECT count(*) FROM agent_project_access`); n != 0 {
		t.Errorf("%d grants left", n)
	}
	if a, e := f.audits(t, "project.agent_revoked"), f.events(t, "agent.access.revoked"); a != 1 || e != 1 {
		t.Errorf("audit rows = %d, events = %d, want 1 and 1", a, e)
	}
}

func TestAgentFromAnotherWorkspaceIsRefusedAndNothingIsWritten(t *testing.T) {
	f := newPGFixture(t)
	other := f.insertWorkspace(t, "globex")
	foreign := f.insertAgent(t, other)
	c := f.change(authz.ActionViewProject)
	c.AgentID = foreign

	_, _, err := f.repo.Put(t.Context(), c)
	if !errors.Is(err, projectagents.ErrAgentNotFound) {
		t.Errorf("Put err = %v, want ErrAgentNotFound", err)
	}
	if err := f.repo.Revoke(t.Context(), c); !errors.Is(err, projectagents.ErrAgentNotFound) {
		t.Errorf("Revoke err = %v, want ErrAgentNotFound", err)
	}
	if _, err := f.repo.RuntimeOwner(t.Context(), f.project, foreign); !errors.Is(err, projectagents.ErrAgentNotFound) {
		t.Errorf("RuntimeOwner err = %v, want ErrAgentNotFound", err)
	}
	if n := f.count(t, `SELECT (SELECT count(*) FROM agent_project_access) + (SELECT count(*) FROM audit_logs WHERE resource_type = 'project') + (SELECT count(*) FROM outbox_events)`); n != 0 {
		t.Errorf("%d rows written for a refused request, want 0", n)
	}

	c.ProjectID = uuid.New()
	c.AgentID = f.agent
	if _, _, err := f.repo.Put(t.Context(), c); !errors.Is(err, projectagents.ErrProjectNotFound) {
		t.Errorf("Put on a missing project err = %v, want ErrProjectNotFound", err)
	}
}

func TestRuntimeOwner(t *testing.T) {
	f := newPGFixture(t)

	owner, err := f.repo.RuntimeOwner(t.Context(), f.project, f.agent)

	if err != nil || owner != f.owner {
		t.Errorf("RuntimeOwner = %v, %v, want %v", owner, err, f.owner)
	}
}

func TestListOrdersByGrantTime(t *testing.T) {
	f := newPGFixture(t)
	second := f.insertAgent(t, f.ws)
	for _, a := range []uuid.UUID{f.agent, second} {
		c := f.change(authz.ActionViewProject)
		c.AgentID = a
		if _, _, err := f.repo.Put(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}

	first, err := f.repo.List(t.Context(), f.project, projectagents.Cursor{}, 1)
	if err != nil || len(first) != 1 || first[0].AgentID != f.agent {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	rest, err := f.repo.List(t.Context(), f.project, projectagents.Cursor{GrantedAt: first[0].GrantedAt, AgentID: first[0].AgentID}, 10)
	if err != nil || len(rest) != 1 || rest[0].AgentID != second {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
}

func TestStoreGrantsDriveAuthzForAgents(t *testing.T) {
	f := newPGFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: f.agent}
	other := f.insertWorkspace(t, "globex")
	ctx := t.Context()

	if err := f.az.Can(ctx, agent, authz.ActionViewProject, authz.Project(f.project)); !isKind(err, errs.KindNotFound) {
		t.Errorf("before a grant err = %v, want not found", err)
	}

	if _, _, err := f.repo.Put(ctx, f.change(authz.ActionViewProject)); err != nil {
		t.Fatal(err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionViewProject, authz.Project(f.project)); err != nil {
		t.Errorf("view with a view grant err = %v", err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionContribute, authz.Project(f.project)); !isKind(err, errs.KindForbidden) {
		t.Errorf("contribute with a view grant err = %v, want forbidden", err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionManageProjectAgents, authz.Project(f.project)); !isKind(err, errs.KindForbidden) {
		t.Errorf("manage agents err = %v, want forbidden", err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionViewProject, authz.Resource{WorkspaceID: other, ProjectID: f.project}); !isKind(err, errs.KindNotFound) {
		t.Errorf("mismatched workspace err = %v, want not found", err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionViewWorkspace, authz.Workspace(f.ws)); !isKind(err, errs.KindNotFound) {
		t.Errorf("workspace resource err = %v, want not found", err)
	}

	if _, _, err := f.repo.Put(ctx, f.change(authz.ActionViewProject, authz.ActionContribute)); err != nil {
		t.Fatal(err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionContribute, authz.Project(f.project)); err != nil {
		t.Errorf("contribute with a contribute grant err = %v", err)
	}

	if err := f.repo.Revoke(ctx, f.change()); err != nil {
		t.Fatal(err)
	}
	if err := f.az.Can(ctx, agent, authz.ActionViewProject, authz.Project(f.project)); !isKind(err, errs.KindNotFound) {
		t.Errorf("after revoke err = %v, want not found", err)
	}
}

func isKind(err error, kind errs.Kind) bool {
	e, ok := errs.As(err)
	return ok && e.Kind == kind
}
