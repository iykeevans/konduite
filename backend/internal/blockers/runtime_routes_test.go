package blockers_test

import (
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

func runtimeRouter(f fixture, agent *auth.Principal) http.Handler {
	r := chi.NewRouter()
	inject := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if agent != nil {
				req = req.WithContext(auth.WithPrincipal(req.Context(), *agent))
			}
			next.ServeHTTP(w, req)
		})
	}
	blockers.NewHandler(f.svc).RuntimeRoutes(inject)(r)
	return r
}

// An agent raises and resolves through the runtime routes, and the service
// stores it as the actor.
func TestRuntimeRoutesLetAGrantedAgentRaiseAndResolve(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	f.grants.m[[2]uuid.UUID{agent.ID, f.project}] = []authz.Action{authz.ActionContribute}
	h := runtimeRouter(f, &agent)

	rec, resp := call(t, h, http.MethodPost, "/v1/runtime/projects/"+f.project.String()+"/blockers", `{"title":"CI is red"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("raise = %d, want 201: %s", rec.Code, rec.Body)
	}
	b := decodeData[blockerJSON](t, resp)
	if b.RaisedBy.Type != "agent" || b.RaisedBy.ID != agent.ID.String() {
		t.Errorf("raised_by = %+v, want the agent", b.RaisedBy)
	}

	rec, resp = call(t, h, http.MethodPost, "/v1/runtime/blockers/"+b.ID+"/resolve", `{"resolution":"fixed"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve = %d, want 200: %s", rec.Code, rec.Body)
	}
	if got := decodeData[blockerJSON](t, resp); got.Status != "resolved" || got.ResolvedBy == nil || got.ResolvedBy.Type != "agent" {
		t.Errorf("resolved = %+v, want resolved by the agent", got)
	}
}

func TestRuntimeRoutesDenyAnAgentWithoutAGrant(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	rec, _ := call(t, runtimeRouter(f, &agent), http.MethodPost, "/v1/runtime/projects/"+f.project.String()+"/blockers", `{"title":"x"}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("ungranted raise = %d, want 404", rec.Code)
	}
}

func TestRuntimeRoutesNeedAPrincipalFromTheAgentMiddleware(t *testing.T) {
	f := newFixture(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/runtime/projects/"+f.project.String()+"/blockers", strings.NewReader(`{"title":"x"}`))
	runtimeRouter(f, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}
