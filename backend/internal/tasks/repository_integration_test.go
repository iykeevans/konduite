//go:build integration

package tasks_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

type seed struct {
	owner, workspace, project uuid.UUID
}

func seedProject(t *testing.T, pool *pgxpool.Pool) seed {
	t.Helper()
	s := seed{owner: uuid.New()}
	exec(t, pool, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`, &s.workspace,
		"ws-"+uuid.NewString()[:8], s.owner)
	exec(t, pool, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'P', $2) RETURNING id`, &s.project,
		s.workspace, s.owner)
	return s
}

func seedConversation(t *testing.T, pool *pgxpool.Pool, workspace uuid.UUID, project *uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	exec(t, pool, `INSERT INTO conversations (workspace_id, project_id, created_by) VALUES ($1, $2, $3) RETURNING id`, &id,
		workspace, project, uuid.New())
	return id
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string, dst *uuid.UUID, args ...any) {
	t.Helper()
	if err := pool.QueryRow(t.Context(), sql, args...).Scan(dst); err != nil {
		t.Fatal(err)
	}
}

type outboxRow struct {
	eventType string
	aggregate uuid.UUID
	payload   map[string]any
}

func outboxRows(t *testing.T, pool *pgxpool.Pool) []outboxRow {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT event_type, aggregate_id, payload FROM outbox_events ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []outboxRow
	for rows.Next() {
		var (
			r   outboxRow
			raw []byte
		)
		if err := rows.Scan(&r.eventType, &r.aggregate, &raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &r.payload); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func auditActions(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT action FROM audit_logs WHERE resource_type = 'task' ORDER BY created_at, action`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func newTask(s seed, title string) tasks.NewTask {
	return tasks.NewTask{ProjectID: s.project, CreatorID: s.owner, Title: title, Status: tasks.StatusTodo}
}

func TestPostgresCreateStoresTaskAuditAndOutboxTogether(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	conv := seedConversation(t, pool, s.workspace, &s.project)

	n := newTask(s, "Ship")
	n.ConversationID = &conv
	got, err := repo.Create(t.Context(), n)
	if err != nil {
		t.Fatal(err)
	}
	if got.WorkspaceID != s.workspace || got.ConversationID == nil || *got.ConversationID != conv || got.CreatedBy != s.owner {
		t.Fatalf("task = %+v", got)
	}
	rows := outboxRows(t, pool)
	if len(rows) != 1 || rows[0].eventType != "task.created" || rows[0].aggregate != got.ID {
		t.Fatalf("outbox = %+v", rows)
	}
	data, _ := rows[0].payload["data"].(map[string]any)
	if data["task_id"] != got.ID.String() || data["conversation_id"] != conv.String() || data["status"] != "todo" {
		t.Fatalf("event data = %v", data)
	}
	if rows[0].payload["project_id"] != s.project.String() {
		t.Fatalf("envelope project = %v", rows[0].payload["project_id"])
	}
	if a := auditActions(t, pool); len(a) != 1 || a[0] != "task.created" {
		t.Fatalf("audit = %v", a)
	}
}

func TestPostgresCreateRejectsForeignConversationsAndWritesNothing(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	other := seedProject(t, pool)
	var otherProjectInWorkspace uuid.UUID
	exec(t, pool, `INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'Q', $2) RETURNING id`, &otherProjectInWorkspace,
		s.workspace, s.owner)

	for name, conv := range map[string]uuid.UUID{
		"other workspace": seedConversation(t, pool, other.workspace, nil),
		"other project":   seedConversation(t, pool, s.workspace, &otherProjectInWorkspace),
		"missing":         uuid.New(),
	} {
		t.Run(name, func(t *testing.T) {
			n := newTask(s, "t")
			n.ConversationID = &conv
			if _, err := repo.Create(t.Context(), n); !errors.Is(err, tasks.ErrConversationInvalid) {
				t.Fatalf("err = %v, want ErrConversationInvalid", err)
			}
		})
	}
	if n := len(outboxRows(t, pool)); n != 0 {
		t.Fatalf("%d outbox rows after rejected creates", n)
	}

	wsWide := seedConversation(t, pool, s.workspace, nil)
	n := newTask(s, "t")
	n.ConversationID = &wsWide
	if _, err := repo.Create(t.Context(), n); err != nil {
		t.Fatalf("workspace-wide conversation: %v", err)
	}
}

func TestPostgresCreateInMissingProject(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	_, err := repo.Create(t.Context(), tasks.NewTask{ProjectID: uuid.New(), CreatorID: uuid.New(), Title: "t", Status: tasks.StatusTodo})
	if !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestPostgresUpdateEmitsEventOnlyWhenSomethingChanged(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	task, err := repo.Create(t.Context(), newTask(s, "t"))
	if err != nil {
		t.Fatal(err)
	}

	same := task.Title
	if _, err := repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{Title: &same}); err != nil {
		t.Fatal(err)
	}
	if n := len(outboxRows(t, pool)); n != 1 {
		t.Fatalf("no-op update left %d outbox rows, want 1 (the create)", n)
	}

	done, title := tasks.StatusDone, "new"
	got, err := repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{Status: &done, Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != done || got.Title != title || !got.UpdatedAt.After(task.UpdatedAt) {
		t.Fatalf("task = %+v", got)
	}
	rows := outboxRows(t, pool)
	if len(rows) != 2 || rows[1].eventType != "task.updated" || rows[1].aggregate != task.ID {
		t.Fatalf("outbox = %+v", rows)
	}
	data, _ := rows[1].payload["data"].(map[string]any)
	changed, _ := data["changed"].([]any)
	if data["status"] != "done" || len(changed) != 2 || changed[0] != "title" || changed[1] != "status" {
		t.Fatalf("event data = %v", data)
	}
	if a := auditActions(t, pool); len(a) != 2 || a[0] != "task.created" || a[1] != "task.updated" {
		t.Fatalf("audit = %v", a)
	}
}

func TestPostgresUpdateLinksAndUnlinksConversation(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	conv := seedConversation(t, pool, s.workspace, &s.project)
	foreign := seedConversation(t, pool, seedProject(t, pool).workspace, nil)
	task, err := repo.Create(t.Context(), newTask(s, "t"))
	if err != nil {
		t.Fatal(err)
	}

	got, err := repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{ConversationID: tasks.OptionalUUID{Set: true, ID: &conv}})
	if err != nil || got.ConversationID == nil || *got.ConversationID != conv {
		t.Fatalf("link: %v %+v", err, got)
	}
	if _, err := repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{ConversationID: tasks.OptionalUUID{Set: true, ID: &foreign}}); !errors.Is(err, tasks.ErrConversationInvalid) {
		t.Fatalf("foreign link err = %v", err)
	}
	got, err = repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{ConversationID: tasks.OptionalUUID{Set: true}})
	if err != nil || got.ConversationID != nil {
		t.Fatalf("unlink: %v %+v", err, got)
	}
}

func TestPostgresUpdateMissingTask(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	title := "x"
	if _, err := repo.Update(t.Context(), uuid.New(), uuid.New(), tasks.UpdateInput{Title: &title}); !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := repo.Get(t.Context(), uuid.New()); !errors.Is(err, tasks.ErrNotFound) {
		t.Fatalf("get err = %v", err)
	}
}

// An agent's writes are audited as the agent, not as a user with the agent's id.
func TestPostgresAuditsAnAgentActorAsAnAgent(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	agent := auth.Principal{Kind: auth.KindAgent, ID: uuid.New()}
	ctx := auth.WithPrincipal(t.Context(), agent)

	n := newTask(s, "from an agent")
	n.CreatorID = agent.ID
	task, err := repo.Create(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	title := "renamed"
	if _, err := repo.Update(ctx, task.ID, agent.ID, tasks.UpdateInput{Title: &title}); err != nil {
		t.Fatal(err)
	}

	var bad int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM audit_logs WHERE resource_type = 'task' AND (actor_type <> 'agent' OR actor_id <> $1)`, agent.ID).Scan(&bad); err != nil {
		t.Fatal(err)
	}
	if bad != 0 {
		t.Errorf("%d task audit rows are not attributed to the agent", bad)
	}
}

func TestPostgresListFiltersAndPagesInCreationOrder(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	conv := seedConversation(t, pool, s.workspace, &s.project)
	var ids []uuid.UUID
	for _, title := range []string{"a", "b", "c", "d"} {
		n := newTask(s, title)
		if title == "b" || title == "d" {
			n.ConversationID = &conv
		}
		if title == "c" {
			n.Status = tasks.StatusDone
		}
		task, err := repo.Create(t.Context(), n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	otherProject := seedProject(t, pool)
	if _, err := repo.Create(t.Context(), newTask(otherProject, "elsewhere")); err != nil {
		t.Fatal(err)
	}

	got, err := repo.List(t.Context(), tasks.ListFilter{ProjectID: s.project, Limit: 100})
	if err != nil || len(got) != 4 {
		t.Fatalf("all: %v %d", err, len(got))
	}
	for i, task := range got {
		if task.ID != ids[i] {
			t.Fatalf("position %d = %s, want creation order", i, task.Title)
		}
	}

	page2, err := repo.List(t.Context(), tasks.ListFilter{
		ProjectID: s.project, Limit: 100, After: &tasks.Cursor{CreatedAt: got[1].CreatedAt, ID: got[1].ID},
	})
	if err != nil || len(page2) != 2 || page2[0].ID != ids[2] {
		t.Fatalf("after b: %v %+v", err, page2)
	}

	byConv, err := repo.List(t.Context(), tasks.ListFilter{ProjectID: s.project, Limit: 100, ConversationID: &conv})
	if err != nil || len(byConv) != 2 {
		t.Fatalf("by conversation: %v %d", err, len(byConv))
	}
	byStatus, err := repo.List(t.Context(), tasks.ListFilter{ProjectID: s.project, Limit: 100, Status: tasks.StatusDone})
	if err != nil || len(byStatus) != 1 || byStatus[0].Title != "c" {
		t.Fatalf("by status: %v %+v", err, byStatus)
	}
}
