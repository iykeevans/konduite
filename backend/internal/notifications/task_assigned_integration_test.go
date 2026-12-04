//go:build integration

package notifications_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

func (w *world) assignTask(assignee tasks.Assignee, by uuid.UUID) (uuid.UUID, []byte) {
	w.t.Helper()
	var project uuid.UUID
	w.scan(`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'P' || gen_random_uuid()::text, $2) RETURNING id`, []any{w.workspace, w.alice}, &project)
	for _, u := range []uuid.UUID{w.alice, w.bob, w.carol} {
		if _, err := w.pool.Exec(w.t.Context(), `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner') ON CONFLICT DO NOTHING`, w.workspace, u); err != nil {
			w.t.Fatal(err)
		}
	}
	if _, err := w.pool.Exec(w.t.Context(), `INSERT INTO agent_project_access (agent_id, project_id, workspace_id, granted_by) VALUES ($1, $2, $3, $4)`,
		w.agent, project, w.workspace, w.alice); err != nil {
		w.t.Fatal(err)
	}
	task, err := tasks.NewPostgresRepository(w.pool).Create(w.t.Context(), tasks.NewTask{
		ProjectID: project, CreatorID: by, Title: "t", Status: tasks.StatusTodo, Assignee: &assignee,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	var payload []byte
	if err := w.pool.QueryRow(w.t.Context(),
		`SELECT payload FROM outbox_events WHERE event_type = 'task.assigned' AND aggregate_id = $1`, task.ID).Scan(&payload); err != nil {
		w.t.Fatal(err)
	}
	return task.ID, payload
}

func TestTaskAssignedNotifiesTheUserAssigneeOnce(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	task, payload := w.assignTask(tasks.Assignee{Type: tasks.AssigneeUser, ID: w.bob}, w.alice)

	for i := range 2 {
		if err := c.Handle(t.Context(), nats.Delivery{Data: payload, Attempt: i + 1}); err != nil {
			t.Fatalf("Handle #%d = %v", i+1, err)
		}
	}

	got := w.rowsFor(w.bob)
	if len(got) != 1 {
		t.Fatalf("assignee has %d notifications, want 1 after a redelivery", len(got))
	}
	n := got[0]
	if n.Kind != notifications.KindTaskAssigned || n.EventType != "task.assigned" || n.ResourceType != "task" || n.ResourceID != task {
		t.Fatalf("notification = %+v", n)
	}
	for _, other := range []uuid.UUID{w.alice, w.carol} {
		if rows := w.rowsFor(other); len(rows) != 0 {
			t.Fatalf("user %s was notified: %+v", other, rows)
		}
	}
}

func TestTaskAssignedSkipsSelfAssignmentAndAgents(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	for name, tc := range map[string]struct {
		assignee tasks.Assignee
		by       uuid.UUID
	}{
		"self":  {tasks.Assignee{Type: tasks.AssigneeUser, ID: w.alice}, w.alice},
		"agent": {tasks.Assignee{Type: tasks.AssigneeAgent, ID: w.agent}, w.alice},
	} {
		t.Run(name, func(t *testing.T) {
			_, payload := w.assignTask(tc.assignee, tc.by)
			if err := c.Handle(t.Context(), nats.Delivery{Data: payload}); err != nil {
				t.Fatal(err)
			}
			for _, u := range []uuid.UUID{w.alice, w.bob, w.carol} {
				if rows := w.rowsFor(u); len(rows) != 0 {
					t.Fatalf("user %s was notified: %+v", u, rows)
				}
			}
		})
	}
}

func TestTaskAssignedForADeletedTaskIsPermanent(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	task, payload := w.assignTask(tasks.Assignee{Type: tasks.AssigneeUser, ID: w.bob}, w.alice)
	if _, err := w.pool.Exec(t.Context(), `DELETE FROM tasks WHERE id = $1`, task); err != nil {
		t.Fatal(err)
	}
	if err := c.Handle(t.Context(), nats.Delivery{Data: payload}); !nats.IsPermanent(err) {
		t.Fatalf("err = %v, want permanent", err)
	}
}
