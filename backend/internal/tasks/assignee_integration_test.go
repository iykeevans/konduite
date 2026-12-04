//go:build integration

package tasks_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

func (s seed) member(t *testing.T, pool *pgxpool.Pool, role, projectRole string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(t.Context(), `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, s.workspace, id, role); err != nil {
		t.Fatal(err)
	}
	if projectRole != "" {
		if _, err := pool.Exec(t.Context(), `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, $3)`, s.project, id, projectRole); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func (s seed) agent(t *testing.T, pool *pgxpool.Pool, granted bool) uuid.UUID {
	t.Helper()
	var runtime, agent uuid.UUID
	exec(t, pool, `INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`, &runtime, s.workspace, s.owner)
	exec(t, pool, `INSERT INTO agents (workspace_id, runtime_id, provider, name) VALUES ($1, $2, 'claude_code', 'a') RETURNING id`, &agent, s.workspace, runtime)
	if granted {
		if _, err := pool.Exec(t.Context(), `INSERT INTO agent_project_access (agent_id, project_id, workspace_id, granted_by) VALUES ($1, $2, $3, $4)`,
			agent, s.project, s.workspace, s.owner); err != nil {
			t.Fatal(err)
		}
	}
	return agent
}

func countEvents(t *testing.T, pool *pgxpool.Pool, typ string) int {
	t.Helper()
	n := 0
	for _, r := range outboxRows(t, pool) {
		if r.eventType == typ {
			n++
		}
	}
	return n
}

func TestPostgresAssignmentIsValidatedAndAnnounced(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	contributor := s.member(t, pool, "developer", "contributor")
	admin := s.member(t, pool, "admin", "")
	plain := s.member(t, pool, "developer", "")
	granted, ungranted := s.agent(t, pool, true), s.agent(t, pool, false)
	elsewhere := seedProject(t, pool)

	tests := []struct {
		name string
		a    tasks.Assignee
		ok   bool
	}{
		{"project member", tasks.Assignee{Type: tasks.AssigneeUser, ID: contributor}, true},
		{"workspace admin", tasks.Assignee{Type: tasks.AssigneeUser, ID: admin}, true},
		{"agent with a grant", tasks.Assignee{Type: tasks.AssigneeAgent, ID: granted}, true},
		{"developer without project access", tasks.Assignee{Type: tasks.AssigneeUser, ID: plain}, false},
		{"agent without a grant", tasks.Assignee{Type: tasks.AssigneeAgent, ID: ungranted}, false},
		{"user of another workspace", tasks.Assignee{Type: tasks.AssigneeUser, ID: elsewhere.owner}, false},
		{"unknown agent", tasks.Assignee{Type: tasks.AssigneeAgent, ID: uuid.New()}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := newTask(s, tt.name)
			n.Assignee = &tt.a
			got, err := repo.Create(t.Context(), n)
			if tt.ok {
				if err != nil || got.Assignee == nil || *got.Assignee != tt.a {
					t.Fatalf("create: %v %+v", err, got)
				}
				return
			}
			if !errors.Is(err, tasks.ErrAssigneeInvalid) {
				t.Fatalf("err = %v, want ErrAssigneeInvalid", err)
			}
		})
	}

	if n := countEvents(t, pool, "task.assigned"); n != 3 {
		t.Fatalf("task.assigned events = %d, want 3 (one per valid create)", n)
	}
	if n := countEvents(t, pool, "task.created"); n != 3 {
		t.Fatalf("task.created events = %d, want 3 (rejected creates write nothing)", n)
	}
	for _, r := range outboxRows(t, pool) {
		if r.eventType != "task.assigned" {
			continue
		}
		data, _ := r.payload["data"].(map[string]any)
		if data["assigned_by"] != s.owner.String() || len(data) != 5 {
			t.Fatalf("event data = %v", data)
		}
	}
}

func TestPostgresUpdateAssignee(t *testing.T) {
	pool := dbtest.New(t)
	repo := tasks.NewPostgresRepository(pool)
	s := seedProject(t, pool)
	alice := s.member(t, pool, "developer", "contributor")
	task, err := repo.Create(t.Context(), newTask(s, "t"))
	if err != nil {
		t.Fatal(err)
	}

	a := tasks.Assignee{Type: tasks.AssigneeUser, ID: alice}
	set := tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true, Value: &a}}
	got, err := repo.Update(t.Context(), task.ID, s.owner, set)
	if err != nil || got.Assignee == nil || *got.Assignee != a {
		t.Fatalf("assign: %v %+v", err, got)
	}
	if countEvents(t, pool, "task.assigned") != 1 || countEvents(t, pool, "task.updated") != 1 {
		t.Fatalf("assigned=%d updated=%d", countEvents(t, pool, "task.assigned"), countEvents(t, pool, "task.updated"))
	}
	for _, r := range outboxRows(t, pool) {
		if r.eventType != "task.updated" {
			continue
		}
		d, _ := r.payload["data"].(map[string]any)
		if changed, _ := d["changed"].([]any); len(changed) != 1 || changed[0] != "assignee" {
			t.Fatalf("changed = %v", changed)
		}
	}

	if _, err := repo.Update(t.Context(), task.ID, s.owner, set); err != nil {
		t.Fatal(err)
	}
	if countEvents(t, pool, "task.assigned") != 1 || countEvents(t, pool, "task.updated") != 1 {
		t.Fatal("assigning the same assignee again wrote events")
	}

	bad := tasks.Assignee{Type: tasks.AssigneeUser, ID: uuid.New()}
	_, err = repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true, Value: &bad}})
	if !errors.Is(err, tasks.ErrAssigneeInvalid) {
		t.Fatalf("err = %v, want ErrAssigneeInvalid", err)
	}

	got, err = repo.Update(t.Context(), task.ID, s.owner, tasks.UpdateInput{Assignee: tasks.OptionalAssignee{Set: true}})
	if err != nil || got.Assignee != nil {
		t.Fatalf("unassign: %v %+v", err, got)
	}
	if countEvents(t, pool, "task.assigned") != 1 || countEvents(t, pool, "task.updated") != 2 {
		t.Fatalf("unassign: assigned=%d updated=%d", countEvents(t, pool, "task.assigned"), countEvents(t, pool, "task.updated"))
	}
}
