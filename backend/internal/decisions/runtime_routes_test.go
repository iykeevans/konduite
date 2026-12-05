package decisions_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/decisions"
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
	svc := decisions.NewService(f.repo, authz.New(f.repo, authz.WithGrants(auth.KindAgent, g)))
	r := chi.NewRouter()
	inject := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithPrincipal(req.Context(), agent)))
		})
	}
	decisions.NewHandler(svc).RuntimeRoutes(inject)(r)
	return r
}

// An agent opens a decision, proposes an option and resolves it through the
// runtime routes; history records the agent as the actor.
func TestRuntimeRoutesLetAGrantedAgentOpenProposeAndResolve(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	g := grants{ws: f.workspace, m: map[[2]uuid.UUID][]authz.Action{
		{agent.ID, f.project}: {authz.ActionViewProject, authz.ActionContribute},
	}}
	h := agentRouter(f, g, agent)

	rec, resp := call(t, h, http.MethodPost, "/v1/runtime/projects/"+f.project.String()+"/decisions", `{"title":"Pick a queue"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("open = %d: %s", rec.Code, rec.Body)
	}
	var d decisionJSON
	if err := json.Unmarshal(resp.Data, &d); err != nil {
		t.Fatal(err)
	}

	rec, resp = call(t, h, http.MethodPost, "/v1/runtime/decisions/"+d.ID+"/proposals", `{"title":"NATS"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("propose = %d: %s", rec.Code, rec.Body)
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Data, &p); err != nil {
		t.Fatal(err)
	}

	rec, _ = call(t, h, http.MethodPost, "/v1/runtime/decisions/"+d.ID+"/resolution",
		`{"status":"accepted","proposal_id":"`+p.ID+`","outcome":"NATS"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve = %d: %s", rec.Code, rec.Body)
	}

	for _, e := range f.repo.history[uuid.MustParse(d.ID)] {
		if e.ActorType != "agent" || e.ActorID != agent.ID {
			t.Errorf("history %q actor = %s/%s, want the agent", e.Action, e.ActorType, e.ActorID)
		}
	}
}

func TestRuntimeRoutesDenyAViewOnlyAgent(t *testing.T) {
	f := newFixture(t)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	g := grants{ws: f.workspace, m: map[[2]uuid.UUID][]authz.Action{{agent.ID, f.project}: {authz.ActionViewProject}}}
	rec, _ := call(t, agentRouter(f, g, agent), http.MethodPost, "/v1/runtime/projects/"+f.project.String()+"/decisions", `{"title":"x"}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("view-only open = %d, want 403", rec.Code)
	}
}
