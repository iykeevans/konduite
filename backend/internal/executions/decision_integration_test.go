//go:build integration

package executions_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

// decisionRow is one execution_decisions row as the runtime's pusher sees it.
type decisionRow struct {
	runtime, decision string
	acked             bool
}

func decisionsFor(t *testing.T, pool *pgxpool.Pool, execution uuid.UUID) []decisionRow {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		`SELECT runtime_id::text, decision, acked_at IS NOT NULL FROM execution_decisions WHERE execution_id = $1 ORDER BY created_at, id`, execution)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []decisionRow
	for rows.Next() {
		var r decisionRow
		if err := rows.Scan(&r.runtime, &r.decision, &r.acked); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestApproveQueuesADecisionForTheAgentsRuntimeAndWakesIt(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	n := newExecution(f)
	n.Status = executions.StatusAwaitingApproval
	e, _, err := repo.Start(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.Decide(t.Context(), e.ID, executions.ApproveDecision, f.owner); err != nil {
		t.Fatal(err)
	}

	var runtimeID string
	if err := pool.QueryRow(t.Context(), `SELECT runtime_id::text FROM agents WHERE id = $1`, f.agent).Scan(&runtimeID); err != nil {
		t.Fatal(err)
	}
	got := decisionsFor(t, pool, e.ID)
	if len(got) != 1 || got[0].decision != "approved" || got[0].runtime != runtimeID || got[0].acked {
		t.Fatalf("decisions = %+v, want one unacked approval for runtime %s", got, runtimeID)
	}

	var subject string
	if err := pool.QueryRow(t.Context(), `SELECT subject FROM outbox_events WHERE event_type = 'runtime.decision'`).Scan(&subject); err != nil {
		t.Fatalf("runtime.decision outbox row: %v", err)
	}
	if want := "agenthub.rt." + runtimeID + ".deliver"; subject != want {
		t.Fatalf("subject = %q, want %q", subject, want)
	}
}

func TestCancelWhileAwaitingDeniesTheRuntimesHold(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	n := newExecution(f)
	n.Status = executions.StatusAwaitingApproval
	e, _, err := repo.Start(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusCancelled); err != nil {
		t.Fatal(err)
	}
	got := decisionsFor(t, pool, e.ID)
	if len(got) != 1 || got[0].decision != "denied" {
		t.Fatalf("decisions = %+v, want one denial so the runtime drops its hold", got)
	}
}

func TestAgentRuntimeReportsTheModeItLastSentAndRequiredWhenNone(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	runtimeID, mode, err := repo.AgentRuntime(t.Context(), f.agent)
	if err != nil || mode != executions.ModeRequired || runtimeID == uuid.Nil {
		t.Fatalf("AgentRuntime before any hello = %s, %q, %v; want required", runtimeID, mode, err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE agent_runtime_instances SET approval_mode = 'auto' WHERE id = $1`, runtimeID); err != nil {
		t.Fatal(err)
	}
	if _, mode, err := repo.AgentRuntime(t.Context(), f.agent); err != nil || mode != executions.ModeAuto {
		t.Fatalf("AgentRuntime after an auto hello = %q, %v; want auto", mode, err)
	}
}
