package projectagents_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/projectagents"
)

func router(f fixture, caller *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	projectagents.NewHandler(f.svc).Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if caller != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *caller))
		}
		v1.ServeHTTP(w, req)
	}))
	return r
}

func call(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	h.ServeHTTP(rec, req)
	return rec
}

func TestHandlerPutListRevoke(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")
	h := router(f, &owner)
	base := "/api/v1/projects/" + f.project.String() + "/agents"
	one := base + "/" + f.agent.String()

	if rec := call(t, h, http.MethodPut, one, `{"permissions":["project.view"]}`); rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body %s", rec.Code, rec.Body)
	}
	rec := call(t, h, http.MethodPut, one, `{"permissions":["project.contribute","project.view"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace status = %d, body %s", rec.Code, rec.Body)
	}
	var put struct {
		Data struct {
			Permissions []string `json:"permissions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &put); err != nil || len(put.Data.Permissions) != 2 {
		t.Fatalf("replace body = %s (%v), want two permissions", rec.Body, err)
	}

	rec = call(t, h, http.MethodGet, base, "")
	var list struct {
		Data []struct {
			AgentID string `json:"agent_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); rec.Code != http.StatusOK || err != nil || len(list.Data) != 1 || list.Data[0].AgentID != f.agent.String() {
		t.Fatalf("list = %d %s (%v)", rec.Code, rec.Body, err)
	}

	for range 2 {
		if rec := call(t, h, http.MethodDelete, one, ""); rec.Code != http.StatusNoContent {
			t.Fatalf("revoke status = %d, body %s", rec.Code, rec.Body)
		}
	}
}

func TestHandlerErrors(t *testing.T) {
	f := newFixture(t)
	owner := f.member(authz.RoleOwner, "")
	contributor := f.member(authz.RoleDeveloper, authz.ProjectRoleContributor)
	base := "/api/v1/projects/" + f.project.String() + "/agents"
	one := base + "/" + f.agent.String()

	tests := []struct {
		name   string
		caller *auth.Principal
		method string
		target string
		body   string
		want   int
	}{
		{"no principal", nil, http.MethodGet, base, "", http.StatusUnauthorized},
		{"contributor cannot grant", &contributor, http.MethodPut, one, `{"permissions":["project.view"]}`, http.StatusForbidden},
		{"forbidden permission", &owner, http.MethodPut, one, `{"permissions":["project.delete"]}`, http.StatusUnprocessableEntity},
		{"not json", &owner, http.MethodPut, one, `nope`, http.StatusUnprocessableEntity},
		{"agent in no workspace", &owner, http.MethodPut, base + "/00000000-0000-4000-8000-000000000001", `{"permissions":["project.view"]}`, http.StatusUnprocessableEntity},
		{"bad project id", &owner, http.MethodGet, "/api/v1/projects/x/agents", "", http.StatusNotFound},
		{"bad agent id", &owner, http.MethodDelete, base + "/x", "", http.StatusNotFound},
		{"bad limit", &owner, http.MethodGet, base + "?limit=0", "", http.StatusUnprocessableEntity},
		{"bad cursor", &owner, http.MethodGet, base + "?cursor=%25", "", http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if rec := call(t, router(f, tt.caller), tt.method, tt.target, tt.body); rec.Code != tt.want {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, tt.want, rec.Body)
			}
		})
	}
}
