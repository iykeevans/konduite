//go:build integration

package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/runtimeauth"
)

// An agent collaborates through the runtime routes within what its project
// grant allows: contribute lets it write, view alone does not, and no grant is
// a 404. Its writes are attributed to it.
func TestAgentCollaboratesWithinItsProjectGrant(t *testing.T) {
	s := newStack(t)
	writer, reader, stranger := s.registerConnected("writer"), s.registerConnected("reader"), s.registerConnected("stranger")

	var project uuid.UUID
	if err := s.pool.QueryRow(t.Context(),
		`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'P', $2) RETURNING id`, s.workspace, s.alice.ID).Scan(&project); err != nil {
		t.Fatal(err)
	}
	for agent, perms := range map[uuid.UUID]string{writer.agent: "{project.view,project.contribute}", reader.agent: "{project.view}"} {
		if _, err := s.pool.Exec(t.Context(),
			`INSERT INTO agent_project_access (agent_id, project_id, workspace_id, granted_by, permissions) VALUES ($1, $2, $3, $4, $5)`,
			agent, project, s.workspace, s.alice.ID, perms); err != nil {
			t.Fatal(err)
		}
	}

	as := func(rt *registered, method, path string, body, out any) int {
		tok, err := s.rts.Exchange(within(t), rt.RefreshCredential)
		if err != nil {
			t.Fatal(err)
		}
		return s.call(tok.Token, method, s.srv.URL+"/v1/runtime"+path, body,
			map[string]string{runtimeauth.AgentHeader: rt.agent.String()}, out)
	}

	var task struct {
		ID string `json:"id"`
	}
	as(writer, http.MethodPost, "/projects/"+project.String()+"/tasks", map[string]any{"title": "Write docs"}, &task)
	as(writer, http.MethodPatch, "/tasks/"+task.ID, map[string]any{"status": "in_progress"}, &struct{}{})
	var blocker struct {
		ID string `json:"id"`
	}
	as(writer, http.MethodPost, "/projects/"+project.String()+"/blockers", map[string]any{"title": "No API key"}, &blocker)
	as(writer, http.MethodPost, "/blockers/"+blocker.ID+"/resolve", map[string]any{"resolution": "added"}, &struct{}{})
	var decision struct {
		ID string `json:"id"`
	}
	as(writer, http.MethodPost, "/projects/"+project.String()+"/decisions", map[string]any{"title": "Pick a store"}, &decision)
	var proposal struct {
		ID string `json:"id"`
	}
	as(writer, http.MethodPost, "/decisions/"+decision.ID+"/proposals", map[string]any{"title": "Postgres"}, &proposal)
	as(writer, http.MethodPost, "/decisions/"+decision.ID+"/resolution",
		map[string]any{"status": "accepted", "proposal_id": proposal.ID, "outcome": "Postgres"}, &struct{}{})

	var listed []struct {
		ID string `json:"id"`
	}
	as(reader, http.MethodGet, "/projects/"+project.String()+"/tasks", nil, &listed)
	if len(listed) != 1 || listed[0].ID != task.ID {
		t.Errorf("view-only agent lists %+v, want the task", listed)
	}
	if code := as(reader, http.MethodPost, "/projects/"+project.String()+"/tasks", map[string]any{"title": "no"}, nil); code != http.StatusForbidden {
		t.Errorf("view-only create = %d, want 403", code)
	}
	if code := as(stranger, http.MethodGet, "/projects/"+project.String()+"/tasks", nil, nil); code != http.StatusNotFound {
		t.Errorf("ungranted list = %d, want 404", code)
	}

	for _, resource := range []string{"task", "blocker"} {
		if n := s.countRows(`SELECT count(*) FROM audit_logs WHERE resource_type = $1 AND actor_type = 'agent' AND actor_id = $2`,
			resource, writer.agent); n == 0 {
			t.Errorf("no %s audit row attributed to the agent", resource)
		}
	}
}
