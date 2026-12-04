package tasks_test

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

// fakeRepo keeps tasks in memory. It is also the authz.Memberships and
// authz.ProjectMemberships the real authorizer reads, so tests exercise the
// real role matrix.
type fakeRepo struct {
	mu        sync.Mutex
	rows      map[uuid.UUID]*tasks.Task
	projects  map[uuid.UUID]uuid.UUID // project -> workspace
	wsMembers map[uuid.UUID]map[uuid.UUID]authz.Role
	pMembers  map[uuid.UUID]map[uuid.UUID]authz.ProjectRole
	badConv   map[uuid.UUID]bool
	badAssign map[uuid.UUID]bool
	updates   int
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		rows:      map[uuid.UUID]*tasks.Task{},
		projects:  map[uuid.UUID]uuid.UUID{},
		wsMembers: map[uuid.UUID]map[uuid.UUID]authz.Role{},
		pMembers:  map[uuid.UUID]map[uuid.UUID]authz.ProjectRole{},
		badConv:   map[uuid.UUID]bool{},
		badAssign: map[uuid.UUID]bool{},
	}
}

func (f *fakeRepo) Create(_ context.Context, n tasks.NewTask) (tasks.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ws, ok := f.projects[n.ProjectID]
	if !ok {
		return tasks.Task{}, tasks.ErrNotFound
	}
	if n.ConversationID != nil && f.badConv[*n.ConversationID] {
		return tasks.Task{}, tasks.ErrConversationInvalid
	}
	if n.Assignee != nil && f.badAssign[n.Assignee.ID] {
		return tasks.Task{}, tasks.ErrAssigneeInvalid
	}
	now := time.Now()
	t := &tasks.Task{
		ID: uuid.New(), WorkspaceID: ws, ProjectID: n.ProjectID, ConversationID: n.ConversationID,
		Title: n.Title, Description: n.Description, Status: n.Status, CreatedBy: n.CreatorID,
		Assignee: n.Assignee, CreatedAt: now, UpdatedAt: now,
	}
	f.rows[t.ID] = t
	return *t, nil
}

func (f *fakeRepo) Get(_ context.Context, id uuid.UUID) (tasks.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.rows[id]
	if !ok {
		return tasks.Task{}, tasks.ErrNotFound
	}
	return *t, nil
}

func (f *fakeRepo) List(_ context.Context, fl tasks.ListFilter) ([]tasks.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tasks.Task
	for _, t := range f.rows {
		if t.ProjectID != fl.ProjectID {
			continue
		}
		if fl.Status != "" && t.Status != fl.Status {
			continue
		}
		out = append(out, *t)
	}
	if len(out) > fl.Limit {
		out = out[:fl.Limit]
	}
	return out, nil
}

func (f *fakeRepo) Update(_ context.Context, id, _ uuid.UUID, in tasks.UpdateInput) (tasks.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.rows[id]
	if !ok {
		return tasks.Task{}, tasks.ErrNotFound
	}
	if in.ConversationID.Set && in.ConversationID.ID != nil && f.badConv[*in.ConversationID.ID] {
		return tasks.Task{}, tasks.ErrConversationInvalid
	}
	if in.Assignee.Set && in.Assignee.Value != nil && f.badAssign[in.Assignee.Value.ID] {
		return tasks.Task{}, tasks.ErrAssigneeInvalid
	}
	if in.Assignee.Set {
		t.Assignee = in.Assignee.Value
	}
	if in.Title != nil {
		t.Title = *in.Title
	}
	if in.Description != nil {
		t.Description = *in.Description
	}
	if in.Status != nil {
		t.Status = *in.Status
	}
	if in.ConversationID.Set {
		t.ConversationID = in.ConversationID.ID
	}
	f.updates++
	return *t, nil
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

type fixture struct {
	svc       *tasks.Service
	repo      *fakeRepo
	workspace uuid.UUID
	project   uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	repo := newFakeRepo()
	f := fixture{
		svc: tasks.NewService(repo, authz.New(repo)), repo: repo,
		workspace: uuid.New(), project: uuid.New(),
	}
	repo.wsMembers[f.workspace] = map[uuid.UUID]authz.Role{}
	repo.projects[f.project] = f.workspace
	repo.pMembers[f.project] = map[uuid.UUID]authz.ProjectRole{}
	return f
}

func (f fixture) workspaceMember(role authz.Role) auth.Principal {
	p := newUser()
	f.repo.wsMembers[f.workspace][p.ID] = role
	return p
}

func (f fixture) projectMember(role authz.ProjectRole) auth.Principal {
	p := f.workspaceMember(authz.RoleDeveloper)
	f.repo.pMembers[f.project][p.ID] = role
	return p
}

func (f fixture) create(t *testing.T, p auth.Principal, title string) tasks.Task {
	t.Helper()
	task, err := f.svc.Create(t.Context(), p, f.project, tasks.CreateInput{Title: title})
	if err != nil {
		t.Fatalf("create %s: %v", title, err)
	}
	return task
}

func newUser() auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: uuid.New()} }

func ptr[T any](v T) *T { return &v }

func asKind(t *testing.T, err error, kind errs.Kind) *errs.Error {
	t.Helper()
	e, ok := errs.As(err)
	if !ok || e.Kind != kind {
		t.Fatalf("err = %v, want kind %s", err, kind)
	}
	return e
}

func TestCreateDefaultsAndTrims(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)

	got, err := f.svc.Create(t.Context(), maint, f.project, tasks.CreateInput{Title: "  Ship it  ", Description: " d "})
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Ship it" || got.Description != "d" || got.Status != tasks.StatusTodo {
		t.Fatalf("got %+v", got)
	}
	if got.CreatedBy != maint.ID || got.ProjectID != f.project || got.WorkspaceID != f.workspace {
		t.Fatalf("ids = %+v", got)
	}
}

func TestCreateValidation(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	tests := []struct {
		name  string
		in    tasks.CreateInput
		field string
	}{
		{"empty title", tasks.CreateInput{Title: "  "}, "title"},
		{"long title", tasks.CreateInput{Title: strings.Repeat("a", 201)}, "title"},
		{"long description", tasks.CreateInput{Title: "t", Description: strings.Repeat("a", 5001)}, "description"},
		{"unknown status", tasks.CreateInput{Title: "t", Status: "blocked"}, "status"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.Create(t.Context(), maint, f.project, tt.in)
			e := asKind(t, err, errs.KindInvalid)
			if _, ok := e.Fields[tt.field]; !ok {
				t.Fatalf("fields = %v, want %s", e.Fields, tt.field)
			}
		})
	}
}

func TestCreateAuthorization(t *testing.T) {
	f := newFixture(t)
	tests := []struct {
		name string
		who  auth.Principal
		want errs.Kind
	}{
		{"maintainer", f.projectMember(authz.ProjectRoleMaintainer), ""},
		{"contributor", f.projectMember(authz.ProjectRoleContributor), ""},
		{"workspace admin", f.workspaceMember(authz.RoleAdmin), ""},
		{"viewer", f.projectMember(authz.ProjectRoleViewer), errs.KindForbidden},
		{"workspace member without project role", f.workspaceMember(authz.RoleDeveloper), errs.KindNotFound},
		{"stranger", newUser(), errs.KindNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.Create(t.Context(), tt.who, f.project, tasks.CreateInput{Title: "t"})
			if tt.want == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			_ = asKind(t, err, tt.want)
		})
	}
}

func TestCreateRejectsConversationThatCannotBeLinked(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	bad := uuid.New()
	f.repo.badConv[bad] = true

	_, err := f.svc.Create(t.Context(), maint, f.project, tasks.CreateInput{Title: "t", ConversationID: &bad})
	e := asKind(t, err, errs.KindInvalid)
	if _, ok := e.Fields["conversation_id"]; !ok {
		t.Fatalf("fields = %v", e.Fields)
	}
}

func TestCreateInUnknownProjectIsNotFound(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Create(t.Context(), newUser(), uuid.New(), tasks.CreateInput{Title: "t"})
	_ = asKind(t, err, errs.KindNotFound)
}

func TestGetHidesTasksFromNonViewers(t *testing.T) {
	f := newFixture(t)
	task := f.create(t, f.projectMember(authz.ProjectRoleMaintainer), "t")

	if _, err := f.svc.Get(t.Context(), f.projectMember(authz.ProjectRoleViewer), task.ID); err != nil {
		t.Fatalf("viewer: %v", err)
	}
	_, err := f.svc.Get(t.Context(), f.workspaceMember(authz.RoleDeveloper), task.ID)
	_ = asKind(t, err, errs.KindNotFound)
	_, err = f.svc.Get(t.Context(), newUser(), task.ID)
	_ = asKind(t, err, errs.KindNotFound)
	_, err = f.svc.Get(t.Context(), f.projectMember(authz.ProjectRoleViewer), uuid.New())
	_ = asKind(t, err, errs.KindNotFound)
}

func TestListPaginatesAndAuthorizes(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	for _, title := range []string{"a", "b", "c"} {
		f.create(t, maint, title)
	}

	page, err := f.svc.List(t.Context(), maint, f.project, tasks.ListInput{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Next == nil {
		t.Fatalf("items = %d next = %v", len(page.Items), page.Next)
	}
	last := page.Items[1]
	if page.Next.ID != last.ID || !page.Next.CreatedAt.Equal(last.CreatedAt) {
		t.Fatalf("next = %+v, want cursor of %v", page.Next, last.ID)
	}

	page, err = f.svc.List(t.Context(), maint, f.project, tasks.ListInput{Limit: 3})
	if err != nil || len(page.Items) != 3 || page.Next != nil {
		t.Fatalf("full page: %v %d %v", err, len(page.Items), page.Next)
	}

	_, err = f.svc.List(t.Context(), f.workspaceMember(authz.RoleDeveloper), f.project, tasks.ListInput{Limit: 2})
	_ = asKind(t, err, errs.KindNotFound)
}

func TestListValidatesInput(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	_, err := f.svc.List(t.Context(), maint, f.project, tasks.ListInput{Limit: 0})
	_ = asKind(t, err, errs.KindInvalid)
	_, err = f.svc.List(t.Context(), maint, f.project, tasks.ListInput{Limit: 5, Status: "nope"})
	e := asKind(t, err, errs.KindInvalid)
	if _, ok := e.Fields["status"]; !ok {
		t.Fatalf("fields = %v", e.Fields)
	}
}

func TestUpdate(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	task := f.create(t, maint, "t")

	got, err := f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{Status: ptr(tasks.StatusDone), Title: ptr(" new ")})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != tasks.StatusDone || got.Title != "new" {
		t.Fatalf("got %+v", got)
	}

	conv := uuid.New()
	got, err = f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{ConversationID: tasks.OptionalUUID{Set: true, ID: &conv}})
	if err != nil || got.ConversationID == nil || *got.ConversationID != conv {
		t.Fatalf("link: %v %+v", err, got)
	}
	got, err = f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{ConversationID: tasks.OptionalUUID{Set: true}})
	if err != nil || got.ConversationID != nil {
		t.Fatalf("unlink: %v %+v", err, got)
	}
}

func TestUpdateValidationHappensBeforeAnyWrite(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	task := f.create(t, maint, "t")

	_, err := f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{})
	_ = asKind(t, err, errs.KindInvalid)
	_, err = f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{Title: ptr(""), Status: ptr("x")})
	e := asKind(t, err, errs.KindInvalid)
	if len(e.Fields) != 2 {
		t.Fatalf("fields = %v", e.Fields)
	}
	bad := uuid.New()
	f.repo.badConv[bad] = true
	_, err = f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{ConversationID: tasks.OptionalUUID{Set: true, ID: &bad}})
	_ = asKind(t, err, errs.KindInvalid)
	if f.repo.updates != 0 {
		t.Fatalf("updates = %d, want 0", f.repo.updates)
	}
}

func TestUpdateAuthorization(t *testing.T) {
	f := newFixture(t)
	task := f.create(t, f.projectMember(authz.ProjectRoleMaintainer), "t")
	in := tasks.UpdateInput{Status: ptr(tasks.StatusInProgress)}

	if _, err := f.svc.Update(t.Context(), f.projectMember(authz.ProjectRoleContributor), task.ID, in); err != nil {
		t.Fatalf("contributor: %v", err)
	}
	_, err := f.svc.Update(t.Context(), f.projectMember(authz.ProjectRoleViewer), task.ID, in)
	_ = asKind(t, err, errs.KindForbidden)
	_, err = f.svc.Update(t.Context(), f.workspaceMember(authz.RoleDeveloper), task.ID, in)
	_ = asKind(t, err, errs.KindNotFound)
	_, err = f.svc.Update(t.Context(), newUser(), uuid.New(), in)
	_ = asKind(t, err, errs.KindNotFound)
}

func TestAssignment(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	user := &tasks.Assignee{Type: tasks.AssigneeUser, ID: uuid.New()}
	agent := &tasks.Assignee{Type: tasks.AssigneeAgent, ID: uuid.New()}

	got, err := f.svc.Create(t.Context(), maint, f.project, tasks.CreateInput{Title: "t", Assignee: user})
	if err != nil || got.Assignee == nil || *got.Assignee != *user {
		t.Fatalf("create with user: %v %+v", err, got)
	}
	got, err = f.svc.Update(t.Context(), maint, got.ID, tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true, Value: agent}})
	if err != nil || got.Assignee == nil || *got.Assignee != *agent {
		t.Fatalf("reassign to agent: %v %+v", err, got)
	}
	got, err = f.svc.Update(t.Context(), maint, got.ID, tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true}})
	if err != nil || got.Assignee != nil {
		t.Fatalf("unassign: %v %+v", err, got)
	}
}

func TestAssigneeValidation(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	task := f.create(t, maint, "t")
	ineligible := uuid.New()
	f.repo.badAssign[ineligible] = true
	tests := []struct {
		name string
		a    *tasks.Assignee
	}{
		{"unknown type", &tasks.Assignee{Type: "team", ID: uuid.New()}},
		{"nil id", &tasks.Assignee{Type: tasks.AssigneeUser}},
		{"not on the project", &tasks.Assignee{Type: tasks.AssigneeAgent, ID: ineligible}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.svc.Create(t.Context(), maint, f.project, tasks.CreateInput{Title: "t", Assignee: tt.a})
			e := asKind(t, err, errs.KindInvalid)
			if _, ok := e.Fields["assignee"]; !ok {
				t.Fatalf("create fields = %v", e.Fields)
			}
			_, err = f.svc.Update(t.Context(), maint, task.ID, tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true, Value: tt.a}})
			e = asKind(t, err, errs.KindInvalid)
			if _, ok := e.Fields["assignee"]; !ok {
				t.Fatalf("update fields = %v", e.Fields)
			}
		})
	}
}

func TestAssignmentAuthorization(t *testing.T) {
	f := newFixture(t)
	task := f.create(t, f.projectMember(authz.ProjectRoleMaintainer), "t")
	in := tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true, Value: &tasks.Assignee{Type: tasks.AssigneeUser, ID: uuid.New()}}}

	_, err := f.svc.Update(t.Context(), f.projectMember(authz.ProjectRoleViewer), task.ID, in)
	_ = asKind(t, err, errs.KindForbidden)
	_, err = f.svc.Update(t.Context(), newUser(), task.ID, in)
	_ = asKind(t, err, errs.KindNotFound)
	_, err = f.svc.Create(t.Context(), f.projectMember(authz.ProjectRoleViewer), f.project, tasks.CreateInput{Title: "t", Assignee: in.Assignee.Value})
	_ = asKind(t, err, errs.KindForbidden)
}
