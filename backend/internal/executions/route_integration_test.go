//go:build integration

package executions_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/store"
)

func candidate(t *testing.T, pool *pgxpool.Pool, f fixture) deliveries.ExecutionCandidate {
	t.Helper()
	var runtime uuid.UUID
	if err := pool.QueryRow(t.Context(), `SELECT runtime_id FROM agents WHERE id = $1`, f.agent).Scan(&runtime); err != nil {
		t.Fatal(err)
	}
	return deliveries.ExecutionCandidate{
		WorkspaceID: f.workspace, ConversationID: f.conv, MessageID: f.message.ID,
		AgentID: f.agent, RuntimeID: runtime, RequestedBy: f.owner,
	}
}

func startFor(t *testing.T, pool *pgxpool.Pool, c deliveries.ExecutionCandidate) {
	t.Helper()
	err := db.WithTx(t.Context(), pool, func(ctx context.Context, tx pgx.Tx) error {
		after, err := executions.NewRouteStarter().StartForDelivery(ctx, store.New(tx), c)
		if after != nil {
			after(ctx)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRouteStarterCreatesTheRunByEffectiveMode(t *testing.T) {
	tests := []struct {
		name          string
		workspaceMode string
		runtimeMode   string
		want          executions.Status
	}{
		{"nothing set is required", "", "", executions.StatusAwaitingApproval},
		{"both auto runs at once", "auto", "auto", executions.StatusQueued},
		{"workspace auto, runtime required", "auto", "required", executions.StatusAwaitingApproval},
		{"workspace required, runtime auto", "required", "auto", executions.StatusAwaitingApproval},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := dbtest.New(t)
			f := seed(t, pool)
			c := candidate(t, pool, f)
			if tc.workspaceMode != "" {
				if _, err := pool.Exec(t.Context(), `INSERT INTO execution_policies (workspace_id, mode) VALUES ($1, $2)`, f.workspace, tc.workspaceMode); err != nil {
					t.Fatal(err)
				}
			}
			if tc.runtimeMode != "" {
				if _, err := pool.Exec(t.Context(), `UPDATE agent_runtime_instances SET approval_mode = $1 WHERE id = $2`, tc.runtimeMode, c.RuntimeID); err != nil {
					t.Fatal(err)
				}
			}
			startFor(t, pool, c)

			var status string
			var requestedBy uuid.UUID
			if err := pool.QueryRow(t.Context(),
				`SELECT status, requested_by FROM agent_executions WHERE message_id = $1 AND agent_id = $2`, f.message.ID, f.agent).Scan(&status, &requestedBy); err != nil {
				t.Fatalf("no execution row: %v", err)
			}
			if executions.Status(status) != tc.want {
				t.Fatalf("status = %s, want %s", status, tc.want)
			}
			if requestedBy != f.owner {
				t.Fatalf("requested_by = %s, want the sender %s", requestedBy, f.owner)
			}
			if got := outboxTypes(t, pool); len(got) != 1 || got[0] != "agent_execution.created" {
				t.Fatalf("outbox = %v, want one agent_execution.created", got)
			}
			var history int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_execution_events`).Scan(&history); err != nil || history != 1 {
				t.Fatalf("history rows = %d (%v), want 1", history, err)
			}
		})
	}
}

func TestRouteStarterIsIdempotentAndKeepsAnExistingRun(t *testing.T) {
	pool := dbtest.New(t)
	f := seed(t, pool)
	c := candidate(t, pool, f)
	n := newExecution(f)
	n.Status = executions.StatusQueued
	if _, _, err := executions.NewPostgresRepository(pool).Start(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	startFor(t, pool, c)
	startFor(t, pool, c)

	var count int
	var status string
	if err := pool.QueryRow(t.Context(), `SELECT count(*), min(status) FROM agent_executions`).Scan(&count, &status); err != nil {
		t.Fatal(err)
	}
	if count != 1 || status != "queued" {
		t.Fatalf("rows = %d status = %s, want the one existing queued run", count, status)
	}
	if got := outboxTypes(t, pool); len(got) != 1 {
		t.Fatalf("outbox = %v, want only the first creation", got)
	}
}
