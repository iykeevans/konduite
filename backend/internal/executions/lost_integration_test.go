//go:build integration

package executions_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

// addRun gives the fixture's workspace another task message and a run of agent
// on it, moved to status through the same reports a runtime would send.
func addRun(t *testing.T, pool *pgxpool.Pool, repo executions.Repository, f fixture, agent uuid.UUID, key string, status executions.Status) executions.Execution {
	t.Helper()
	msg, _, err := messages.NewPostgresRepository(pool).Append(t.Context(), messages.NewMessage{
		ConversationID: f.conv,
		Sender:         messages.Sender{Kind: conversations.KindUser, ID: f.owner},
		IdempotencyKey: key,
		Type:           messages.TypeTask,
		Content:        "more work",
	})
	if err != nil {
		t.Fatal(err)
	}
	n := newExecution(f)
	n.MessageID, n.AgentID = msg.ID, agent
	n.Status = executions.StatusQueued
	if status == executions.StatusAwaitingApproval {
		n.Status = executions.StatusAwaitingApproval
	}
	e, _, err := repo.Start(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if status == executions.StatusRunning {
		rt, _, err := repo.AgentRuntime(t.Context(), agent)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ReportStatus(t.Context(), rt, msg.ID, agent, executions.StatusRunning, ""); err != nil {
			t.Fatal(err)
		}
	}
	e, err = repo.Get(t.Context(), e.ID)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// otherRuntimeAgent adds a second runtime with one agent to the workspace.
func otherRuntimeAgent(t *testing.T, pool *pgxpool.Pool, f fixture) (runtime, agent uuid.UUID) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'desktop') RETURNING id`,
		f.workspace, f.owner).Scan(&runtime); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(), `INSERT INTO agents (workspace_id, runtime_id, provider, name) VALUES ($1, $2, 'echo', 'echo2') RETURNING id`,
		f.workspace, runtime).Scan(&agent); err != nil {
		t.Fatal(err)
	}
	return runtime, agent
}

func statusOf(t *testing.T, repo executions.Repository, id uuid.UUID) executions.Status {
	t.Helper()
	e, err := repo.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return e.Status
}

func TestFailRunningNotInFailsOnlyTheMissingRunsOfThatRuntime(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	rtA, _, err := repo.AgentRuntime(t.Context(), f.agent)
	if err != nil {
		t.Fatal(err)
	}
	_, agentB := otherRuntimeAgent(t, pool, f)

	kept := addRun(t, pool, repo, f, f.agent, "kept", executions.StatusRunning)
	lost := addRun(t, pool, repo, f, f.agent, "lost", executions.StatusRunning)
	queued := addRun(t, pool, repo, f, f.agent, "queued", executions.StatusQueued)
	waiting := addRun(t, pool, repo, f, f.agent, "waiting", executions.StatusAwaitingApproval)
	foreign := addRun(t, pool, repo, f, agentB, "foreign", executions.StatusRunning)

	before := len(outboxTypes(t, pool))
	keep := []executions.RunRef{{MessageID: kept.MessageID, AgentID: kept.AgentID}}
	failed, err := repo.FailRunningNotIn(t.Context(), rtA, keep)
	if err != nil {
		t.Fatal(err)
	}
	if len(failed) != 1 || failed[0].Execution.ID != lost.ID || failed[0].From != executions.StatusRunning || !failed[0].Changed {
		t.Fatalf("failed = %+v, want only the lost run", failed)
	}
	for name, tc := range map[string]struct {
		id   uuid.UUID
		want executions.Status
	}{
		"kept": {kept.ID, executions.StatusRunning}, "lost": {lost.ID, executions.StatusFailed},
		"queued": {queued.ID, executions.StatusQueued}, "waiting": {waiting.ID, executions.StatusAwaitingApproval},
		"another runtime's": {foreign.ID, executions.StatusRunning},
	} {
		if got := statusOf(t, repo, tc.id); got != tc.want {
			t.Errorf("%s run status = %s, want %s", name, got, tc.want)
		}
	}

	history, err := repo.Events(t.Context(), lost.ID, 0, 50)
	if err != nil || len(history) == 0 || history[len(history)-1].To != executions.StatusFailed {
		t.Fatalf("history = %+v, %v; want it to end in failed", history, err)
	}
	var reason, eventReason string
	if err := pool.QueryRow(t.Context(), `SELECT failure_reason FROM agent_executions WHERE id = $1`, lost.ID).Scan(&reason); err != nil || reason != "runtime_lost" {
		t.Fatalf("failure_reason = %q, %v; want runtime_lost", reason, err)
	}
	if err := pool.QueryRow(t.Context(), `SELECT reason FROM agent_execution_events WHERE execution_id = $1 AND to_status = 'failed'`, lost.ID).Scan(&eventReason); err != nil || eventReason != "runtime_lost" {
		t.Fatalf("history reason = %q, %v; want runtime_lost", eventReason, err)
	}
	if last := history[len(history)-1]; last.Reason == nil || *last.Reason != executions.ReasonRuntimeLost {
		t.Fatalf("Events reason = %v, want runtime_lost", last.Reason)
	}
	if first := history[0]; first.Reason != nil {
		t.Fatalf("creation event reason = %v, want nil", first.Reason)
	}
	got, err := repo.Get(t.Context(), lost.ID)
	if err != nil || got.FailureReason == nil || *got.FailureReason != executions.ReasonRuntimeLost {
		t.Fatalf("Get failure reason = %v, %v; want runtime_lost", got.FailureReason, err)
	}
	if k, err := repo.Get(t.Context(), kept.ID); err != nil || k.FailureReason != nil {
		t.Fatalf("kept run failure reason = %v, %v; want nil", k.FailureReason, err)
	}
	var data string
	if err := pool.QueryRow(t.Context(), `SELECT payload::text FROM outbox_events WHERE event_type = 'agent_execution.updated' AND aggregate_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, lost.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, `"reason": "runtime_lost"`) {
		t.Fatalf("updated event = %s, want reason runtime_lost", data)
	}

	if got := len(outboxTypes(t, pool)) - before; got != 1 {
		t.Fatalf("outbox rows written = %d, want 1", got)
	}
	again, err := repo.FailRunningNotIn(t.Context(), rtA, keep)
	if err != nil || len(again) != 0 {
		t.Fatalf("repeat = %+v, %v; want nothing changed", again, err)
	}
	if got := len(outboxTypes(t, pool)) - before; got != 1 {
		t.Fatalf("outbox rows after repeat = %d, want 1", got)
	}

	all, err := repo.FailRunningNotIn(t.Context(), rtA, []executions.RunRef{})
	if err != nil || len(all) != 1 || all[0].Execution.ID != kept.ID {
		t.Fatalf("empty set = %+v, %v; want the formerly kept run failed", all, err)
	}
	if got := statusOf(t, repo, foreign.ID); got != executions.StatusRunning {
		t.Fatalf("another runtime's run = %s, want running", got)
	}
}

func TestFailRuntimeLostHonoursTheTTLAndSkipsOnlineRuntimes(t *testing.T) {
	const ttl = 15 * time.Minute
	tests := []struct {
		name      string
		status    string
		heartbeat string
		wantLost  bool
	}{
		{"offline just under the ttl", "offline", "now() - interval '14 minutes'", false},
		{"offline just over the ttl", "offline", "now() - interval '16 minutes'", true},
		{"online for a long time without a heartbeat is not offline", "online", "now() - interval '3 hours'", false},
		{"offline and never heard from is dated by the run", "offline", "NULL", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pool := dbtest.New(t)
			repo := executions.NewPostgresRepository(pool)
			f := seed(t, pool)
			run := addRun(t, pool, repo, f, f.agent, "r", executions.StatusRunning)
			if _, err := pool.Exec(t.Context(), `UPDATE agent_runtime_instances SET status = $1, last_heartbeat_at = `+tc.heartbeat, tc.status); err != nil {
				t.Fatal(err)
			}
			failed, err := repo.FailRuntimeLost(t.Context(), ttl, 100)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(failed) == 1; got != tc.wantLost {
				t.Fatalf("failed = %+v, want lost=%v", failed, tc.wantLost)
			}
			want := executions.StatusRunning
			if tc.wantLost {
				want = executions.StatusFailed
			}
			if got := statusOf(t, repo, run.ID); got != want {
				t.Fatalf("status = %s, want %s", got, want)
			}
		})
	}

	t.Run("an old run of a never-heard-of runtime is failed and a repeat changes nothing", func(t *testing.T) {
		pool := dbtest.New(t)
		repo := executions.NewPostgresRepository(pool)
		f := seed(t, pool)
		run := addRun(t, pool, repo, f, f.agent, "r", executions.StatusRunning)
		if _, err := pool.Exec(t.Context(), `UPDATE agent_executions SET updated_at = now() - interval '16 minutes'`); err != nil {
			t.Fatal(err)
		}
		failed, err := repo.FailRuntimeLost(t.Context(), ttl, 100)
		if err != nil || len(failed) != 1 || failed[0].Execution.ID != run.ID {
			t.Fatalf("failed = %+v, %v; want the run", failed, err)
		}
		again, err := repo.FailRuntimeLost(t.Context(), ttl, 100)
		if err != nil || len(again) != 0 {
			t.Fatalf("repeat = %+v, %v; want nothing", again, err)
		}
	})
}

func TestReportStatusRecordsAFailureReason(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	rt, _, err := repo.AgentRuntime(t.Context(), f.agent)
	if err != nil {
		t.Fatal(err)
	}
	run := addRun(t, pool, repo, f, f.agent, "r", executions.StatusRunning)
	r, err := repo.ReportStatus(t.Context(), rt, run.MessageID, run.AgentID, executions.StatusFailed, executions.ReasonRuntimeRestarted)
	if err != nil || !r.Changed || r.Execution.Status != executions.StatusFailed {
		t.Fatalf("report = %+v, %v; want failed", r, err)
	}
	var reason string
	if err := pool.QueryRow(t.Context(), `SELECT failure_reason FROM agent_executions WHERE id = $1`, run.ID).Scan(&reason); err != nil || reason != "runtime_restarted" {
		t.Fatalf("failure_reason = %q, %v; want runtime_restarted", reason, err)
	}
}
