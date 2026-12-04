package tasks_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

type response struct {
	Data json.RawMessage `json:"data"`
	Meta struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"meta"`
	Error struct {
		Code    string `json:"code"`
		Details struct {
			Fields map[string]string `json:"fields"`
		} `json:"details"`
	} `json:"error"`
}

type taskJSON struct {
	ID             string  `json:"id"`
	WorkspaceID    string  `json:"workspace_id"`
	ProjectID      string  `json:"project_id"`
	ConversationID *string `json:"conversation_id"`
	Title          string  `json:"title"`
	Description    string  `json:"description"`
	Status         string  `json:"status"`
	CreatedBy      string  `json:"created_by"`
	Assignee       *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"assignee"`
}

func router(f fixture, user *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	tasks.NewHandler(f.svc).Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *user))
		}
		v1.ServeHTTP(w, req)
	}))
	return r
}

func call(t *testing.T, h http.Handler, method, target, body string) (*httptest.ResponseRecorder, response) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	var resp response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v (body %q)", err, rec.Body.String())
	}
	return rec, resp
}

func decodeData[T any](t *testing.T, resp response) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(resp.Data, &v); err != nil {
		t.Fatalf("data: %v (%s)", err, resp.Data)
	}
	return v
}

func (f fixture) tasksURL() string { return "/api/v1/projects/" + f.project.String() + "/tasks" }

func TestCreateOverHTTP(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	conv := uuid.NewString()

	rec, resp := call(t, router(f, &maint), http.MethodPost, f.tasksURL(),
		`{"title":"Ship","description":"now","conversation_id":"`+conv+`","created_by":"`+uuid.NewString()+`","project_id":"`+uuid.NewString()+`"}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
	}
	got := decodeData[taskJSON](t, resp)
	if got.Title != "Ship" || got.Status != "todo" || got.CreatedBy != maint.ID.String() || got.ProjectID != f.project.String() {
		t.Fatalf("got %+v", got)
	}
	if got.ConversationID == nil || *got.ConversationID != conv {
		t.Fatalf("conversation = %v", got.ConversationID)
	}
	if loc := rec.Header().Get("Location"); loc != "/api/v1/tasks/"+got.ID {
		t.Fatalf("Location = %q", loc)
	}
}

func TestCreateErrorsOverHTTP(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	viewer := f.projectMember(authz.ProjectRoleViewer)
	tests := []struct {
		name   string
		user   *auth.Principal
		target string
		body   string
		status int
	}{
		{"no principal", nil, f.tasksURL(), `{"title":"t"}`, http.StatusUnauthorized},
		{"viewer", &viewer, f.tasksURL(), `{"title":"t"}`, http.StatusForbidden},
		{"bad json", &maint, f.tasksURL(), `[`, http.StatusUnprocessableEntity},
		{"missing title", &maint, f.tasksURL(), `{}`, http.StatusUnprocessableEntity},
		{"bad conversation id", &maint, f.tasksURL(), `{"title":"t","conversation_id":"nope"}`, http.StatusUnprocessableEntity},
		{"malformed project id", &maint, "/api/v1/projects/zzz/tasks", `{"title":"t"}`, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := call(t, router(f, tt.user), http.MethodPost, tt.target, tt.body)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tt.status, rec.Body)
			}
		})
	}
}

func TestGetAndUpdateOverHTTP(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	task := f.create(t, maint, "t")
	h := router(f, &maint)

	rec, resp := call(t, h, http.MethodGet, "/api/v1/tasks/"+task.ID.String(), "")
	if rec.Code != http.StatusOK || decodeData[taskJSON](t, resp).ID != task.ID.String() {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}

	rec, resp = call(t, h, http.MethodPatch, "/api/v1/tasks/"+task.ID.String(), `{"status":"done"}`)
	if rec.Code != http.StatusOK || decodeData[taskJSON](t, resp).Status != "done" {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}

	rec, _ = call(t, h, http.MethodPatch, "/api/v1/tasks/"+task.ID.String(), `{}`)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty patch: %d", rec.Code)
	}

	rec, _ = call(t, h, http.MethodGet, "/api/v1/tasks/not-a-uuid", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("malformed id: %d", rec.Code)
	}
}

func TestPatchNullConversationUnlinks(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	conv := uuid.New()
	task, err := f.svc.Create(t.Context(), maint, f.project, tasks.CreateInput{Title: "t", ConversationID: &conv})
	if err != nil {
		t.Fatal(err)
	}
	h := router(f, &maint)

	rec, resp := call(t, h, http.MethodPatch, "/api/v1/tasks/"+task.ID.String(), `{"conversation_id":null}`)
	if rec.Code != http.StatusOK || decodeData[taskJSON](t, resp).ConversationID != nil {
		t.Fatalf("unlink: %d %s", rec.Code, rec.Body)
	}

	rec, resp = call(t, h, http.MethodPatch, "/api/v1/tasks/"+task.ID.String(), `{"conversation_id":"`+conv.String()+`"}`)
	if rec.Code != http.StatusOK || decodeData[taskJSON](t, resp).ConversationID == nil {
		t.Fatalf("link: %d %s", rec.Code, rec.Body)
	}
}

func TestListOverHTTPPaginates(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	for _, title := range []string{"a", "b", "c"} {
		f.create(t, maint, title)
	}
	h := router(f, &maint)

	rec, resp := call(t, h, http.MethodGet, f.tasksURL()+"?limit=2", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
	}
	if n := len(decodeData[[]taskJSON](t, resp)); n != 2 || !resp.Meta.HasMore || resp.Meta.NextCursor == "" {
		t.Fatalf("items = %d meta = %+v", n, resp.Meta)
	}

	rec, _ = call(t, h, http.MethodGet, f.tasksURL()+"?cursor=garbage", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad cursor: %d", rec.Code)
	}
	rec, _ = call(t, h, http.MethodGet, f.tasksURL()+"?status=nope", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad status: %d", rec.Code)
	}
	rec, _ = call(t, h, http.MethodGet, f.tasksURL()+"?conversation_id=nope", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad conversation filter: %d", rec.Code)
	}
}

func TestAssignOverHTTP(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	user := uuid.NewString()
	h := router(f, &maint)

	rec, resp := call(t, h, http.MethodPost, f.tasksURL(), `{"title":"t","assignee":{"type":"user","id":"`+user+`"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d (%s)", rec.Code, rec.Body)
	}
	got := decodeData[taskJSON](t, resp)
	if got.Assignee == nil || got.Assignee.Type != "user" || got.Assignee.ID != user {
		t.Fatalf("assignee = %+v", got.Assignee)
	}

	agent := uuid.NewString()
	rec, resp = call(t, h, http.MethodPatch, "/api/v1/tasks/"+got.ID, `{"assignee":{"type":"agent","id":"`+agent+`"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reassign = %d (%s)", rec.Code, rec.Body)
	}
	if a := decodeData[taskJSON](t, resp).Assignee; a == nil || a.Type != "agent" || a.ID != agent {
		t.Fatalf("assignee = %+v", a)
	}

	rec, resp = call(t, h, http.MethodPatch, "/api/v1/tasks/"+got.ID, `{"title":"renamed"}`)
	if a := decodeData[taskJSON](t, resp).Assignee; rec.Code != http.StatusOK || a == nil {
		t.Fatalf("absent assignee must keep it: %d %+v", rec.Code, a)
	}

	rec, resp = call(t, h, http.MethodPatch, "/api/v1/tasks/"+got.ID, `{"assignee":null}`)
	if a := decodeData[taskJSON](t, resp).Assignee; rec.Code != http.StatusOK || a != nil {
		t.Fatalf("null must unassign: %d %+v", rec.Code, a)
	}
}

func TestAssignErrorsOverHTTP(t *testing.T) {
	f := newFixture(t)
	maint := f.projectMember(authz.ProjectRoleMaintainer)
	h := router(f, &maint)
	for name, body := range map[string]string{
		"unknown type": `{"title":"t","assignee":{"type":"team","id":"` + uuid.NewString() + `"}}`,
		"bad id":       `{"title":"t","assignee":{"type":"user","id":"nope"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec, _ := call(t, h, http.MethodPost, f.tasksURL(), body)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
			}
		})
	}
}
