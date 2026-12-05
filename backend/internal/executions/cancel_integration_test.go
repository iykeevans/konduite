//go:build integration

package executions_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

// cancelRows is how many execution_cancels rows the run has, and how many of
// them the runtime has acked.
func cancelRows(t *testing.T, pool *pgxpool.Pool, execution uuid.UUID) (total, acked int) {
	t.Helper()
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*), count(acked_at) FROM execution_cancels WHERE execution_id = $1`, execution).Scan(&total, &acked); err != nil {
		t.Fatal(err)
	}
	return total, acked
}

func TestCancelOfARunningRunQueuesACancelForTheAgentsRuntime(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	e, _, err := repo.Start(t.Context(), newExecution(f))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusRunning); err != nil {
		t.Fatal(err)
	}
	if _, from, changed, err := repo.Transition(t.Context(), e.ID, executions.StatusCancelled); err != nil || !changed || from != executions.StatusRunning {
		t.Fatalf("cancel = from %s changed %v err %v", from, changed, err)
	}

	var runtimeID string
	var message, agent uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`SELECT runtime_id::text FROM agents WHERE id = $1`, f.agent).Scan(&runtimeID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`SELECT message_id, agent_id FROM execution_cancels WHERE execution_id = $1 AND runtime_id = $2`,
		e.ID, runtimeID).Scan(&message, &agent); err != nil {
		t.Fatalf("no cancel row for the runtime: %v", err)
	}
	if message != f.message.ID || agent != f.agent {
		t.Fatalf("cancel names message %s agent %s, want %s %s", message, agent, f.message.ID, f.agent)
	}

	var subject string
	if err := pool.QueryRow(t.Context(), `SELECT subject FROM outbox_events WHERE event_type = 'runtime.cancel'`).Scan(&subject); err != nil {
		t.Fatalf("runtime.cancel outbox row: %v", err)
	}
	if want := "agenthub.rt." + runtimeID + ".deliver"; subject != want {
		t.Fatalf("subject = %q, want %q", subject, want)
	}
}

func TestCancelOfAQueuedRunAlsoCancelsOnTheRuntime(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	e, _, err := repo.Start(t.Context(), newExecution(f))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusCancelled); err != nil {
		t.Fatal(err)
	}
	if total, _ := cancelRows(t, pool, e.ID); total != 1 {
		t.Fatalf("cancel rows = %d, want 1: the runtime may already be running it", total)
	}
}

func TestCancelOfAFinishedOrAlreadyCancelledRunWritesNoCancel(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	e, _, err := repo.Start(t.Context(), newExecution(f))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusRunning); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusCancelled); !errors.Is(err, executions.ErrInvalidTransition) {
		t.Fatalf("cancel of a succeeded run = %v, want ErrInvalidTransition", err)
	}
	if total, _ := cancelRows(t, pool, e.ID); total != 0 {
		t.Fatalf("cancel rows = %d for a finished run, want 0", total)
	}

	f2 := seed(t, pool)
	other, _, err := repo.Start(t.Context(), newExecution(f2))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := repo.Transition(t.Context(), other.ID, executions.StatusCancelled); err != nil {
		t.Fatal(err)
	}
	if _, _, changed, err := repo.Transition(t.Context(), other.ID, executions.StatusCancelled); err != nil || changed {
		t.Fatalf("repeat cancel changed=%v err=%v, want no change", changed, err)
	}
	if total, _ := cancelRows(t, pool, other.ID); total != 1 {
		t.Fatalf("cancel rows = %d after a repeat cancel, want 1", total)
	}
}

func TestQueuedRunRoutedAtAutoGetsAnApprovalForAHoldThatTheModesMayLeave(t *testing.T) {
	pool := dbtest.New(t)
	f := seed(t, pool)
	c := candidate(t, pool, f)
	if _, err := pool.Exec(t.Context(), `INSERT INTO execution_policies (workspace_id, mode) VALUES ($1, 'auto')`, f.workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE agent_runtime_instances SET approval_mode = 'auto' WHERE id = $1`, c.RuntimeID); err != nil {
		t.Fatal(err)
	}
	startFor(t, pool, c)

	var id uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`SELECT id FROM agent_executions WHERE message_id = $1 AND agent_id = $2`, f.message.ID, f.agent).Scan(&id); err != nil {
		t.Fatal(err)
	}
	got := decisionsFor(t, pool, id)
	if len(got) != 1 || got[0].decision != "approved" || got[0].acked {
		t.Fatalf("decisions = %+v, want one unacked approval for a run queued at routing", got)
	}
}
