package tasks_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

type grants struct {
	ws uuid.UUID
	m  map[[2]uuid.UUID][]authz.Action
}

func (g grants) ProjectGrant(_ context.Context, agentID, projectID uuid.UUID) (authz.ProjectGrant, error) {
	a, ok := g.m[[2]uuid.UUID{agentID, projectID}]
	if !ok {
		return authz.ProjectGrant{}, authz.ErrNoGrant
	}
	return authz.ProjectGrant{WorkspaceID: g.ws, Actions: a}, nil
}

func agentRouter(f fixture, g grants, agent auth.Principal) http.Handler {
	svc := tasks.NewService(f.repo, authz.New(f.repo, authz.WithGrants(auth.KindAgent, g)))
	r := chi.NewRouter()
	inject := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithPrincipal(req.Context(), agent)))
		})
	}
	tasks.NewHandler(svc).RuntimeRoutes(inject)(r)
	return r
}

func TestRuntimeRoutesLetAGrantedAgentCreateListAndUpdate(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	g := grants{ws: f.workspace, m: map[[2]uuid.UUID][]authz.Action{
		{agent.ID, f.project}: {authz.ActionViewProject, authz.ActionContribute},
	}}
	h := agentRouter(f, g, agent)
	base := "/v1/runtime/projects/" + f.project.String() + "/tasks"

	rec, resp := call(t, h, http.MethodPost, base, `{"title":"Write tests"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body)
	}
	created := decodeData[taskJSON](t, resp)
	if created.CreatedBy != agent.ID.String() {
		t.Errorf("created_by = %s, want the agent", created.CreatedBy)
	}

	rec, resp = call(t, h, http.MethodGet, base, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d: %s", rec.Code, rec.Body)
	}
	if got := decodeData[[]taskJSON](t, resp); len(got) != 1 || got[0].ID != created.ID {
		t.Errorf("list = %+v, want the created task", got)
	}

	rec, resp = call(t, h, http.MethodPatch, "/v1/runtime/tasks/"+created.ID, `{"status":"done"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("update = %d: %s", rec.Code, rec.Body)
	}
	if got := decodeData[taskJSON](t, resp); got.Status != "done" {
		t.Errorf("status = %s, want done", got.Status)
	}
}

func TestRuntimeRoutesDenyAViewOnlyAgentWrites(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	g := grants{ws: f.workspace, m: map[[2]uuid.UUID][]authz.Action{{agent.ID, f.project}: {authz.ActionViewProject}}}
	rec, _ := call(t, agentRouter(f, g, agent), http.MethodPost, "/v1/runtime/projects/"+f.project.String()+"/tasks", `{"title":"x"}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("view-only create = %d, want 403", rec.Code)
	}
}
