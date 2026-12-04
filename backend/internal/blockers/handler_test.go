package blockers_test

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
	"github.com/iykeevans/konduite/backend/internal/blockers"
)

type response struct {
	Data json.RawMessage `json:"data"`
	Meta struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"meta"`
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Details struct {
			Fields map[string]string `json:"fields"`
		} `json:"details"`
	} `json:"error"`
}

type blockerJSON struct {
	ID             string  `json:"id"`
	ProjectID      string  `json:"project_id"`
	ConversationID *string `json:"conversation_id"`
	Title          string  `json:"title"`
	Status         string  `json:"status"`
	RaisedBy       struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"raised_by"`
	Resolution string `json:"resolution"`
	ResolvedBy *struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"resolved_by"`
}

func router(f fixture, user *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	blockers.NewHandler(f.svc).Routes(v1)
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

func (f fixture) listURL() string { return "/api/v1/projects/" + f.project.String() + "/blockers" }

func TestRaiseOverHTTP(t *testing.T) {
	f := newFixture(t)
	rec, resp := call(t, router(f, &f.owner), http.MethodPost, f.listURL(),
		`{"title":"Staging is down","description":"502s","raised_by":{"type":"agent","id":"`+uuid.NewString()+`"}}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (%s)", rec.Code, rec.Body)
	}
	b := decodeData[blockerJSON](t, resp)
	if b.Title != "Staging is down" || b.Status != "open" || b.ProjectID != f.project.String() ||
		b.RaisedBy.Type != "user" || b.RaisedBy.ID != f.owner.ID.String() || b.ResolvedBy != nil {
		t.Errorf("data = %+v, want an open blocker raised by the signed-in user", b)
	}
	if loc := rec.Header().Get("Location"); loc != "/api/v1/blockers/"+b.ID {
		t.Errorf("Location = %q", loc)
	}
}

func TestRaiseOverHTTPRejects(t *testing.T) {
	f := newFixture(t)
	viewer := f.projectMember(authz.ProjectRoleViewer)
	stranger := newUser()
	tests := []struct {
		name   string
		caller *auth.Principal
		target string
		body   string
		status int
		code   string
	}{
		{"no principal", nil, f.listURL(), `{"title":"x"}`, 401, "unauthenticated"},
		{"viewer", &viewer, f.listURL(), `{"title":"x"}`, 403, "forbidden"},
		{"stranger", &stranger, f.listURL(), `{"title":"x"}`, 404, "not_found"},
		{"malformed project id", &f.owner, "/api/v1/projects/nope/blockers", `{"title":"x"}`, 404, "not_found"},
		{"not json", &f.owner, f.listURL(), `nope`, 422, "invalid"},
		{"empty title", &f.owner, f.listURL(), `{"title":""}`, 422, "invalid"},
		{"bad conversation id", &f.owner, f.listURL(), `{"title":"x","conversation_id":"nope"}`, 422, "invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, resp := call(t, router(f, tt.caller), http.MethodPost, tt.target, tt.body)
			if rec.Code != tt.status || resp.Error.Code != tt.code {
				t.Errorf("got %d %q, want %d %q", rec.Code, resp.Error.Code, tt.status, tt.code)
			}
		})
	}
	if f.repo.created != 0 {
		t.Errorf("%d blockers stored by rejected requests", f.repo.created)
	}
}

func TestResolveOverHTTP(t *testing.T) {
	f := newFixture(t)
	b := f.raise(t, f.owner)
	url := "/api/v1/blockers/" + b.ID.String()

	rec, resp := call(t, router(f, &f.owner), http.MethodPost, url+"/resolve", `{"resolution":"rolled back"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
	}
	got := decodeData[blockerJSON](t, resp)
	if got.Status != "resolved" || got.Resolution != "rolled back" || got.ResolvedBy == nil || got.ResolvedBy.ID != f.owner.ID.String() {
		t.Errorf("data = %+v", got)
	}

	rec, _ = call(t, router(f, &f.owner), http.MethodPost, url+"/resolve", ``)
	if rec.Code != http.StatusOK || f.repo.resolved != 1 {
		t.Errorf("retry: status %d, resolutions %d; want 200 and still one", rec.Code, f.repo.resolved)
	}

	viewer := f.projectMember(authz.ProjectRoleViewer)
	rec, _ = call(t, router(f, &viewer), http.MethodPost, url+"/resolve", `{}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("viewer status = %d, want 403", rec.Code)
	}
	rec, _ = call(t, router(f, &f.owner), http.MethodPost, "/api/v1/blockers/nope/resolve", `{}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("malformed id status = %d, want 404", rec.Code)
	}
}

func TestGetAndListOverHTTP(t *testing.T) {
	f := newFixture(t)
	first := f.raise(t, f.owner)
	f.raise(t, f.owner)
	viewer := f.projectMember(authz.ProjectRoleViewer)

	rec, resp := call(t, router(f, &viewer), http.MethodGet, "/api/v1/blockers/"+first.ID.String(), "")
	if rec.Code != http.StatusOK || decodeData[blockerJSON](t, resp).ID != first.ID.String() {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	stranger := newUser()
	rec, _ = call(t, router(f, &stranger), http.MethodGet, "/api/v1/blockers/"+first.ID.String(), "")
	if rec.Code != http.StatusNotFound {
		t.Errorf("stranger get = %d, want 404", rec.Code)
	}

	rec, resp = call(t, router(f, &viewer), http.MethodGet, f.listURL()+"?limit=1", "")
	if rec.Code != http.StatusOK || len(decodeData[[]blockerJSON](t, resp)) != 1 || !resp.Meta.HasMore || resp.Meta.NextCursor == "" {
		t.Fatalf("page 1: %d %s", rec.Code, rec.Body)
	}
	rec, resp = call(t, router(f, &viewer), http.MethodGet, f.listURL()+"?limit=1&cursor="+resp.Meta.NextCursor, "")
	if rec.Code != http.StatusOK || len(decodeData[[]blockerJSON](t, resp)) != 1 || resp.Meta.HasMore {
		t.Fatalf("page 2: %d %s", rec.Code, rec.Body)
	}

	for name, q := range map[string]string{"bad status": "?status=bogus", "bad cursor": "?cursor=zzz", "limit zero": "?limit=0"} {
		rec, _ = call(t, router(f, &viewer), http.MethodGet, f.listURL()+q, "")
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d, want 422", name, rec.Code)
		}
	}
}
