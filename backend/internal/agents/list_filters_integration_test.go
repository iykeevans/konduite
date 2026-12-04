//go:build integration

package agents_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/agents"
	"github.com/iykeevans/konduite/packages/contracts"
)

func TestListFiltersInSQL(t *testing.T) {
	e := newRegistryEnv(t)
	ctx := t.Context()
	other, _ := memberRuntime(t, e.pool)
	announced, err := e.sync.SyncFromHello(ctx, e.rt, hello(
		contracts.AnnouncedAgent{Provider: "claude_code", Name: "claude"},
		contracts.AnnouncedAgent{Provider: "echo", Name: "echo"},
	))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sync.SyncFromHello(ctx, other, hello(contracts.AnnouncedAgent{Provider: "echo", Name: "echo"})); err != nil {
		t.Fatal(err)
	}
	// other is in another workspace, so its echo never shows. Re-announcing
	// without echo leaves e.rt's echo offline.
	if _, err := e.sync.SyncFromHello(ctx, e.rt, hello(contracts.AnnouncedAgent{Provider: "claude_code", Name: "claude"})); err != nil {
		t.Fatal(err)
	}
	var project uuid.UUID
	if err := e.pool.QueryRow(ctx, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'api', $2) RETURNING id`,
		e.rt.WorkspaceID, e.owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO agent_project_access (agent_id, project_id, workspace_id, granted_by) VALUES ($1, $2, $3, $4)`,
		announced[0].ID, project, e.rt.WorkspaceID, e.owner); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		in   agents.ListInput
		want int
	}{
		"no filter":        {agents.ListInput{}, 2},
		"provider":         {agents.ListInput{Provider: "echo"}, 1},
		"offline":          {agents.ListInput{Status: agents.StatusOffline}, 1},
		"online":           {agents.ListInput{Status: agents.StatusOnline}, 1},
		"project":          {agents.ListInput{ProjectID: project}, 1},
		"project+provider": {agents.ListInput{ProjectID: project, Provider: "echo"}, 0},
		"unknown project":  {agents.ListInput{ProjectID: uuid.New()}, 0},
		"all three":        {agents.ListInput{ProjectID: project, Provider: "claude_code", Status: agents.StatusOnline}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			tc.in.WorkspaceID, tc.in.Limit = e.rt.WorkspaceID, 10
			page, err := e.reg.List(ctx, user(e.owner), tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Items) != tc.want {
				t.Errorf("listed %d agents, want %d", len(page.Items), tc.want)
			}
		})
	}
}
