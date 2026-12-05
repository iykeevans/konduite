//go:build integration

package executions_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestDecideWritesStatusHistoryOutboxAndAuditTogether(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	n := newExecution(f)
	n.Status = executions.StatusAwaitingApproval
	e, _, err := repo.Start(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != executions.StatusAwaitingApproval {
		t.Fatalf("Start status = %q, want awaiting_approval", e.Status)
	}

	got, changed, err := repo.Decide(t.Context(), e.ID, executions.ApproveDecision, f.owner)
	if err != nil || !changed {
		t.Fatalf("Decide approve = changed %v, err %v", changed, err)
	}
	if got.Status != executions.StatusQueued {
		t.Fatalf("status = %q, want queued", got.Status)
	}

	var resourceType string
	var resourceID, actorID uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`SELECT resource_type, resource_id, actor_id FROM audit_logs WHERE action = 'approval.granted'`,
	).Scan(&resourceType, &resourceID, &actorID); err != nil {
		t.Fatalf("audit row: %v", err)
	}
	if resourceType != "agent_execution" || resourceID != e.ID || actorID != f.owner {
		t.Fatalf("audit row = %s %s by %s, want agent_execution %s by the owner", resourceType, resourceID, actorID, e.ID)
	}

	events, err := repo.Events(t.Context(), e.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1].From == nil || *events[1].From != executions.StatusAwaitingApproval || events[1].To != executions.StatusQueued {
		t.Fatalf("history = %+v, want awaiting -> queued", events)
	}
	if got := outboxTypes(t, pool); len(got) != 2 || got[1] != "agent_execution.updated" {
		t.Fatalf("outbox = %v, want created then updated", got)
	}
}

func TestDecideRepeatedAndFinalStatesWriteNothing(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	n := newExecution(f)
	n.Status = executions.StatusAwaitingApproval
	e, _, err := repo.Start(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.Decide(t.Context(), e.ID, executions.DenyDecision, f.owner); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := repo.Decide(t.Context(), e.ID, executions.DenyDecision, f.owner); err != nil || changed {
		t.Fatalf("repeated deny = changed %v, err %v; want no-op", changed, err)
	}
	_, _, err = repo.Decide(t.Context(), e.ID, executions.ApproveDecision, f.owner)
	if !errors.Is(err, executions.ErrDecisionNotAllowed) {
		t.Fatalf("approve after deny err = %v, want ErrDecisionNotAllowed", err)
	}

	var count int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_logs WHERE action LIKE 'approval.%'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("approval audit rows = %d, want 1", count)
	}
}

func TestModeReadsThePolicyRowAndDefaultsToRequired(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)

	mode, err := repo.Mode(t.Context(), f.workspace)
	if err != nil || mode != executions.ModeRequired {
		t.Fatalf("Mode without a row = %q, %v; want required", mode, err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO execution_policies (workspace_id, mode) VALUES ($1, 'auto')`, f.workspace); err != nil {
		t.Fatal(err)
	}
	mode, err = repo.Mode(t.Context(), f.workspace)
	if err != nil || mode != executions.ModeAuto {
		t.Fatalf("Mode with an auto row = %q, %v; want auto", mode, err)
	}
}
