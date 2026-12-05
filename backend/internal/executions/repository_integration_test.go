//go:build integration

package executions_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

type fixture struct {
	owner, workspace, agent, conv uuid.UUID
	message                       messages.Message
}

// seed makes a workspace with one agent and a task message the agent is a
// participant of.
func seed(t *testing.T, pool *pgxpool.Pool) fixture {
	t.Helper()
	ctx := t.Context()
	f := fixture{owner: uuid.New()}
	var runtime uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"acme-"+uuid.NewString()[:8], f.owner).Scan(&f.workspace))
	must(pool.QueryRow(ctx, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`,
		f.workspace, f.owner).Scan(&runtime))
	must(pool.QueryRow(ctx, `INSERT INTO agents (workspace_id, runtime_id, provider, name) VALUES ($1, $2, 'echo', 'echo') RETURNING id`,
		f.workspace, runtime).Scan(&f.agent))
	must(pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, created_by) VALUES ($1, $2) RETURNING id`,
		f.workspace, f.owner).Scan(&f.conv))
	_, err := pool.Exec(ctx, `INSERT INTO conversation_participants (conversation_id, participant_type, participant_id) VALUES ($1, 'agent', $2)`,
		f.conv, f.agent)
	must(err)
	msg, _, err := messages.NewPostgresRepository(pool).Append(ctx, messages.NewMessage{
		ConversationID: f.conv,
		Sender:         messages.Sender{Kind: conversations.KindUser, ID: f.owner},
		IdempotencyKey: "task-1",
		Type:           messages.TypeTask,
		Content:        "do the thing",
	})
	must(err)
	f.message = msg
	return f
}

func newExecution(f fixture) executions.NewExecution {
	return executions.NewExecution{
		WorkspaceID:    f.workspace,
		ConversationID: f.conv,
		MessageID:      f.message.ID,
		AgentID:        f.agent,
		CorrelationID:  uuid.New(),
		Status:         executions.StatusQueued,
		RequestedBy:    f.owner,
	}
}

func outboxTypes(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT event_type FROM outbox_events WHERE event_type LIKE 'agent_execution.%' ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestStartStoresOneRunPerMessageAndAgent(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)

	first, created, err := repo.Start(t.Context(), newExecution(f))
	if err != nil || !created {
		t.Fatalf("Start = created %v, err %v; want created", created, err)
	}
	retry := newExecution(f)
	again, created, err := repo.Start(t.Context(), retry)
	if err != nil {
		t.Fatalf("retry Start err = %v", err)
	}
	if created || again.ID != first.ID {
		t.Fatalf("retry = created %v id %s; want original %s", created, again.ID, first.ID)
	}
	if got := outboxTypes(t, pool); len(got) != 1 || got[0] != "agent_execution.created" {
		t.Fatalf("outbox = %v, want one created event", got)
	}
}

func TestStartRejectsDuplicateCorrelationID(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	n := newExecution(f)
	if _, _, err := repo.Start(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	other := seed(t, pool)
	dup := newExecution(other)
	dup.CorrelationID = n.CorrelationID
	if _, _, err := repo.Start(t.Context(), dup); err == nil {
		t.Fatal("Start with a reused correlation id succeeded, want a unique violation")
	}
}

func TestAgentProviderReadsTheAgentsProvider(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	got, err := repo.AgentProvider(t.Context(), f.agent)
	if err != nil {
		t.Fatal(err)
	}
	if got != "echo" {
		t.Fatalf("AgentProvider = %q, want echo", got)
	}
}

func TestTransitionWritesHistoryAndOutboxTogether(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	e, _, err := repo.Start(t.Context(), newExecution(f))
	if err != nil {
		t.Fatal(err)
	}

	running, _, changed, err := repo.Transition(t.Context(), e.ID, executions.StatusRunning)
	if err != nil || !changed {
		t.Fatalf("Transition running = changed %v, err %v", changed, err)
	}
	if running.StartedAt == nil || running.FinishedAt != nil {
		t.Fatalf("running timestamps = started %v finished %v", running.StartedAt, running.FinishedAt)
	}
	if _, _, changed, err := repo.Transition(t.Context(), e.ID, executions.StatusRunning); err != nil || changed {
		t.Fatalf("same-status Transition = changed %v, err %v; want no-op", changed, err)
	}
	if _, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusQueued); err == nil {
		t.Fatal("running -> queued succeeded, want the machine to refuse")
	}
	done, _, _, err := repo.Transition(t.Context(), e.ID, executions.StatusCancelled)
	if err != nil {
		t.Fatal(err)
	}
	if done.FinishedAt == nil {
		t.Fatal("cancelled execution has no finished_at")
	}

	events, err := repo.Events(t.Context(), e.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Seq != 1 || events[2].Seq != 3 || events[2].To != executions.StatusCancelled {
		t.Fatalf("history = %+v, want seqs 1..3 ending cancelled", events)
	}
	if got := outboxTypes(t, pool); len(got) != 3 {
		t.Fatalf("outbox = %v, want created plus two updated", got)
	}
}

func TestReceiptIsTrackedApartFromStatus(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	e, _, err := repo.Start(t.Context(), newExecution(f))
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := repo.Receipt(t.Context(), e.MessageID, e.AgentID)
	if err != nil || receipt != nil {
		t.Fatalf("Receipt before delivery = %v, %v; want nil", receipt, err)
	}
}

func TestCreatedEventPayloadHasIdsAndStatusOnly(t *testing.T) {
	pool := dbtest.New(t)
	repo := executions.NewPostgresRepository(pool)
	f := seed(t, pool)
	if _, _, err := repo.Start(t.Context(), newExecution(f)); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := pool.QueryRow(t.Context(), `SELECT payload FROM outbox_events WHERE event_type = 'agent_execution.created'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	payload := envelope.Data
	for _, k := range []string{"execution_id", "conversation_id", "message_id", "agent_id", "correlation_id", "status", "requested_by"} {
		if _, ok := payload[k]; !ok {
			t.Errorf("payload missing %q: %v", k, payload)
		}
	}
	if _, ok := payload["content"]; ok {
		t.Error("payload carries message content")
	}
}
