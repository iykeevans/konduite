package tasks_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/backend/internal/tasks"
)

type captureOutbox struct {
	got []store.InsertOutboxEventParams
}

func (c *captureOutbox) InsertOutboxEvent(_ context.Context, a store.InsertOutboxEventParams) (store.OutboxEvent, error) {
	c.got = append(c.got, a)
	return store.OutboxEvent{}, nil
}

func sampleTask(conv *uuid.UUID) tasks.Task {
	return tasks.Task{
		ID: uuid.New(), WorkspaceID: uuid.New(), ProjectID: uuid.New(), ConversationID: conv,
		Title: "t", Status: tasks.StatusInProgress, CreatedBy: uuid.New(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
}

func TestEventsMatchTheirSchemas(t *testing.T) {
	conv := uuid.New()
	for _, c := range []*uuid.UUID{nil, &conv} {
		task := sampleTask(c)
		assigned := task
		assigned.Assignee = &tasks.Assignee{Type: tasks.AssigneeAgent, ID: uuid.New()}
		for _, ev := range []events.Event{
			tasks.CreatedEvent(task),
			tasks.UpdatedEvent(task, []string{"status", "title", "assignee"}),
			tasks.AssignedEvent(assigned, uuid.New()),
		} {
			out := &captureOutbox{}
			if _, err := events.Enqueue(t.Context(), out, ev); err != nil {
				t.Fatalf("%s: %v", ev.Type, err)
			}
			if len(out.got) != 1 || out.got[0].EventType != ev.Type || out.got[0].AggregateID != task.ID {
				t.Fatalf("%s: outbox = %+v", ev.Type, out.got)
			}
			if ev.WorkspaceID != task.WorkspaceID || ev.ProjectID == nil || *ev.ProjectID != task.ProjectID {
				t.Fatalf("%s: scope = %v %v", ev.Type, ev.WorkspaceID, ev.ProjectID)
			}
		}
	}
}

func TestEventsCarryNoTaskText(t *testing.T) {
	task := sampleTask(nil)
	task.Title = "secret-title"
	task.Description = "secret-description"
	task.Assignee = &tasks.Assignee{Type: tasks.AssigneeUser, ID: uuid.New()}
	for _, ev := range []events.Event{tasks.CreatedEvent(task), tasks.UpdatedEvent(task, []string{"title"}), tasks.AssignedEvent(task, uuid.New())} {
		raw, err := json.Marshal(ev.Data)
		if err != nil {
			t.Fatal(err)
		}
		if s := string(raw); strings.Contains(s, "secret-title") || strings.Contains(s, "secret-description") {
			t.Fatalf("%s leaks task text: %s", ev.Type, s)
		}
	}
}
