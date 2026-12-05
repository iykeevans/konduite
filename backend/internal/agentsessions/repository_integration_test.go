//go:build integration

package agentsessions_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/agentsessions"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

type env struct {
	pool      *pgxpool.Pool
	repo      *agentsessions.PostgresRepository
	workspace uuid.UUID
	runtime   uuid.UUID
	agent     uuid.UUID
	t0        time.Time
}

func newEnv(t *testing.T) env {
	t.Helper()
	pool := dbtest.New(t)
	e := env{pool: pool, repo: agentsessions.NewPostgresRepository(pool), t0: time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)}
	e.workspace, e.runtime, e.agent = seedAgent(t, pool, uuid.Nil, uuid.Nil, "claude")
	return e
}

func seedAgent(t *testing.T, pool *pgxpool.Pool, workspace, runtime uuid.UUID, name string) (uuid.UUID, uuid.UUID, uuid.UUID) {
	t.Helper()
	scan := func(dst *uuid.UUID, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), sql, args...).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	owner := uuid.New()
	if workspace == uuid.Nil {
		scan(&workspace, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`, "acme-"+uuid.NewString()[:8], owner)
	}
	if runtime == uuid.Nil {
		scan(&runtime, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`, workspace, owner)
	}
	var agent uuid.UUID
	scan(&agent, `INSERT INTO agents (workspace_id, runtime_id, provider, name, status) VALUES ($1, $2, 'claude_code', $3, 'online') RETURNING id`, workspace, runtime, name)
	return workspace, runtime, agent
}

func (e env) obs(status agentsessions.Status, at time.Time) agentsessions.Observation {
	return agentsessions.Observation{Provider: "claude_code", AgentName: "claude", SessionID: "prov-1", Status: status, ObservedAt: at}
}

func (e env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e env) events(t *testing.T, typ string) int {
	return e.count(t, `SELECT count(*) FROM outbox_events WHERE event_type = $1`, typ)
}

func (e env) record(t *testing.T, o agentsessions.Observation) agentsessions.Outcome {
	t.Helper()
	out, err := e.repo.Record(t.Context(), e.runtime, o)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecordCreatesOnceAndEmitsOneEventWithoutText(t *testing.T) {
	e := newEnv(t)
	title := "SECRET prompt text"
	o := e.obs(agentsessions.StatusActive, e.t0)
	o.Title = &title

	if got := e.record(t, o); got != agentsessions.OutcomeCreated {
		t.Fatalf("first outcome = %v", got)
	}
	if got := e.record(t, o); got != agentsessions.OutcomeIgnored {
		t.Fatalf("repeat outcome = %v, want ignored", got)
	}
	if n := e.count(t, `SELECT count(*) FROM agent_sessions`); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
	if n := e.events(t, "agent_session.created"); n != 1 {
		t.Errorf("%d created events, want 1", n)
	}
	var payload []byte
	if err := e.pool.QueryRow(t.Context(), `SELECT payload::text FROM outbox_events WHERE event_type = 'agent_session.created'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{title, "prov-1"} {
		if strings.Contains(string(payload), leak) {
			t.Errorf("event payload %s leaks %q", payload, leak)
		}
	}
	var gotTitle string
	if err := e.pool.QueryRow(t.Context(), `SELECT title FROM agent_sessions`).Scan(&gotTitle); err != nil || gotTitle != title {
		t.Errorf("stored title = %q, %v", gotTitle, err)
	}
}

func TestRecordStatusChangesEmitEventsAndEndedStaysEnded(t *testing.T) {
	e := newEnv(t)
	e.record(t, e.obs(agentsessions.StatusActive, e.t0))

	if got := e.record(t, e.obs(agentsessions.StatusIdle, e.t0.Add(time.Minute))); got != agentsessions.OutcomeUpdated {
		t.Fatalf("idle outcome = %v", got)
	}
	if got := e.record(t, e.obs(agentsessions.StatusIdle, e.t0.Add(2*time.Minute))); got != agentsessions.OutcomeUpdated {
		t.Fatalf("activity-only outcome = %v", got)
	}
	if got := e.record(t, e.obs(agentsessions.StatusEnded, e.t0.Add(3*time.Minute))); got != agentsessions.OutcomeUpdated {
		t.Fatalf("ended outcome = %v", got)
	}
	if got := e.record(t, e.obs(agentsessions.StatusActive, e.t0.Add(time.Hour))); got != agentsessions.OutcomeIgnored {
		t.Fatalf("reopen outcome = %v, want ignored", got)
	}

	var status string
	var ended *time.Time
	if err := e.pool.QueryRow(t.Context(), `SELECT status, ended_at FROM agent_sessions`).Scan(&status, &ended); err != nil {
		t.Fatal(err)
	}
	if status != "ended" || ended == nil || !ended.Equal(e.t0.Add(3*time.Minute)) {
		t.Errorf("status %q ended_at %v", status, ended)
	}
	if n := e.events(t, "agent_session.updated"); n != 2 {
		t.Errorf("%d updated events, want 2 (idle, ended; the activity touch emits none)", n)
	}
}

func TestRecordIgnoresStaleObservations(t *testing.T) {
	e := newEnv(t)
	e.record(t, e.obs(agentsessions.StatusIdle, e.t0))
	if got := e.record(t, e.obs(agentsessions.StatusActive, e.t0.Add(-time.Minute))); got != agentsessions.OutcomeIgnored {
		t.Fatalf("stale outcome = %v", got)
	}
	var status string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM agent_sessions`).Scan(&status); err != nil || status != "idle" {
		t.Errorf("status = %q, %v", status, err)
	}
}

func TestRecordResolvesTheAgentOnlyInsideTheRuntime(t *testing.T) {
	e := newEnv(t)
	_, otherRuntime, otherAgent := seedAgent(t, e.pool, uuid.Nil, uuid.Nil, "claude")

	if _, err := e.repo.Record(t.Context(), e.runtime, agentsessions.Observation{
		Provider: "claude_code", AgentName: "nobody", SessionID: "s", Status: agentsessions.StatusActive, ObservedAt: e.t0,
	}); err != agentsessions.ErrAgentNotFound {
		t.Errorf("unknown agent: err = %v", err)
	}

	e.record(t, e.obs(agentsessions.StatusActive, e.t0))
	if n := e.count(t, `SELECT count(*) FROM agent_sessions WHERE agent_id = $1`, otherAgent); n != 0 {
		t.Errorf("the other runtime's agent got %d sessions", n)
	}
	if _, err := e.repo.Record(t.Context(), otherRuntime, e.obs(agentsessions.StatusEnded, e.t0.Add(time.Minute))); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := e.pool.QueryRow(t.Context(), `SELECT status FROM agent_sessions WHERE agent_id = $1`, e.agent).Scan(&status); err != nil || status != "active" {
		t.Errorf("a foreign runtime changed this runtime's session: %q, %v", status, err)
	}
}

func TestSessionsCascadeWithTheirAgent(t *testing.T) {
	e := newEnv(t)
	e.record(t, e.obs(agentsessions.StatusActive, e.t0))
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM agents WHERE id = $1`, e.agent); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM agent_sessions`); n != 0 {
		t.Errorf("%d sessions survived their agent", n)
	}
}

func TestDeletingAProjectOrConversationKeepsTheSession(t *testing.T) {
	e := newEnv(t)
	e.record(t, e.obs(agentsessions.StatusActive, e.t0))
	var project, conversation uuid.UUID
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'P', $2) RETURNING id`, e.workspace, uuid.New()).Scan(&project); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(t.Context(), `INSERT INTO conversations (workspace_id, created_by) VALUES ($1, $2) RETURNING id`, e.workspace, uuid.New()).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `UPDATE agent_sessions SET project_id = $1, conversation_id = $2`, project, conversation); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM projects WHERE id = $1`, project); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(t.Context(), `DELETE FROM conversations WHERE id = $1`, conversation); err != nil {
		t.Fatal(err)
	}
	var p, c *uuid.UUID
	if err := e.pool.QueryRow(t.Context(), `SELECT project_id, conversation_id FROM agent_sessions`).Scan(&p, &c); err != nil {
		t.Fatalf("session was removed: %v", err)
	}
	if p != nil || c != nil {
		t.Errorf("project %v conversation %v, want both cleared", p, c)
	}
}

func TestSchemaRejectsOversizedTextAndInconsistentEnd(t *testing.T) {
	e := newEnv(t)
	long := make([]byte, 201)
	for i := range long {
		long[i] = 'a'
	}
	for _, tc := range []struct{ name, sql string }{
		{"title over 200", `INSERT INTO agent_sessions (workspace_id, agent_id, runtime_id, provider_session_id, status, title, started_at, last_activity_at) SELECT workspace_id, id, runtime_id, 'x', 'active', '` + string(long) + `', now(), now() FROM agents`},
		{"ended without ended_at", `INSERT INTO agent_sessions (workspace_id, agent_id, runtime_id, provider_session_id, status, started_at, last_activity_at) SELECT workspace_id, id, runtime_id, 'x', 'ended', now(), now() FROM agents`},
	} {
		if _, err := e.pool.Exec(t.Context(), tc.sql); err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}
}

func TestListsPageAndScope(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		o := e.obs(agentsessions.StatusActive, e.t0.Add(time.Duration(i)*time.Minute))
		o.SessionID = "s-" + string(rune('a'+i))
		e.record(t, o)
	}
	_, otherRuntime, otherAgent := seedAgent(t, e.pool, uuid.Nil, uuid.Nil, "claude")
	if _, err := e.repo.Record(t.Context(), otherRuntime, e.obs(agentsessions.StatusActive, e.t0)); err != nil {
		t.Fatal(err)
	}

	var seen []string
	var after *agentsessions.Position
	for range 3 {
		rows, err := e.repo.ListByAgent(t.Context(), e.agent, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			seen = append(seen, r.ProviderSessionID)
		}
		if len(rows) < 2 {
			break
		}
		last := rows[len(rows)-1]
		after = &agentsessions.Position{ActivityAt: last.LastActivityAt, ID: last.ID}
	}
	want := []string{"s-e", "s-d", "s-c", "s-b", "s-a"}
	if len(seen) != len(want) {
		t.Fatalf("paged %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("paged %v, want %v", seen, want)
		}
	}

	rows, err := e.repo.ListByRuntime(t.Context(), agentsessions.Runtime{ID: e.runtime, WorkspaceID: e.workspace}, nil, 50)
	if err != nil || len(rows) != 5 {
		t.Fatalf("runtime listing: %d rows, %v; want this runtime's 5", len(rows), err)
	}
	if rows[0].AgentProvider != "claude_code" || rows[0].AgentName != "claude" {
		t.Errorf("row agent = %s/%s", rows[0].AgentProvider, rows[0].AgentName)
	}
	for _, r := range rows {
		if r.AgentID == otherAgent {
			t.Error("runtime listing leaked another runtime's session")
		}
	}
	if rows, _ := e.repo.ListByRuntime(t.Context(), agentsessions.Runtime{ID: e.runtime, WorkspaceID: uuid.New()}, nil, 50); len(rows) != 0 {
		t.Errorf("a wrong workspace saw %d rows", len(rows))
	}
}

func TestConcurrentFirstFramesCreateOneSession(t *testing.T) {
	e := newEnv(t)
	errc := make(chan error, 8)
	for range 8 {
		go func() {
			_, err := e.repo.Record(t.Context(), e.runtime, e.obs(agentsessions.StatusActive, e.t0))
			errc <- err
		}()
	}
	for range 8 {
		if err := <-errc; err != nil {
			t.Fatal(err)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM agent_sessions`); n != 1 {
		t.Errorf("%d sessions, want 1", n)
	}
	if n := e.events(t, "agent_session.created"); n != 1 {
		t.Errorf("%d created events, want 1", n)
	}
}
