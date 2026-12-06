//go:build integration

package agents_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/agents"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/packages/contracts"
)

func TestHelloRecordsTheRuntimeApprovalModeAndNullWhenUnreported(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var workspace, runtime uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"acme-"+uuid.NewString()[:8], owner).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`,
		workspace, owner).Scan(&runtime); err != nil {
		t.Fatal(err)
	}
	svc := agents.NewService(agents.NewPostgresRepository(pool))
	rt := agents.Runtime{ID: runtime, WorkspaceID: workspace}
	auto := contracts.RuntimeHelloApprovalModeAuto

	read := func() *string {
		t.Helper()
		var mode *string
		if err := pool.QueryRow(ctx, `SELECT approval_mode FROM agent_runtime_instances WHERE id = $1`, runtime).Scan(&mode); err != nil {
			t.Fatal(err)
		}
		return mode
	}

	if _, err := svc.SyncFromHello(ctx, rt, contracts.RuntimeHello{RuntimeVersion: "1", ApprovalMode: &auto, Agents: []contracts.AnnouncedAgent{}}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got == nil || *got != "auto" {
		t.Fatalf("approval_mode after an auto hello = %v, want auto", got)
	}
	if _, err := svc.SyncFromHello(ctx, rt, contracts.RuntimeHello{RuntimeVersion: "1", Agents: []contracts.AnnouncedAgent{}}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != nil {
		t.Fatalf("approval_mode after a hello that reports none = %q, want NULL (required)", *got)
	}
}
