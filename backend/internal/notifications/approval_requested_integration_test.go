//go:build integration

package notifications_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/approvals"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

func (w *world) requestApproval(requester approvals.Actor) (approval uuid.UUID, d nats.Delivery) {
	w.t.Helper()
	var project uuid.UUID
	w.scan(`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'P' || gen_random_uuid()::text, $2) RETURNING id`, []any{w.workspace, w.alice}, &project)
	r, err := approvals.NewPostgresRepository(w.pool).Create(w.t.Context(), approvals.NewRequest{
		WorkspaceID: w.workspace, ProjectID: project, Kind: "external_action",
		Payload: map[string]string{"target": "slack"}, Requester: requester,
		ExpiresAt: time.Now().Add(approvals.TTL),
	})
	if err != nil {
		w.t.Fatal(err)
	}
	var payload []byte
	if err := w.pool.QueryRow(w.t.Context(),
		`SELECT payload FROM outbox_events WHERE event_type = 'approval.requested' AND aggregate_id = $1`, r.ID).Scan(&payload); err != nil {
		w.t.Fatal(err)
	}
	return r.ID, nats.Delivery{Data: payload, Attempt: 1}
}

func TestApprovalRequestedNotifiesOwnersAndAdminsOnce(t *testing.T) {
	w := setupWorld(t)
	w.setRole(w.alice, "owner")
	w.setRole(w.bob, "admin")
	w.setRole(w.carol, "developer")
	c := notifications.NewConsumer(w.pool, nil)
	approval, d := w.requestApproval(approvals.Actor{Type: "agent", ID: w.agent})

	for i := range 2 {
		if err := c.Handle(t.Context(), d); err != nil {
			t.Fatalf("Handle #%d = %v", i+1, err)
		}
	}

	for _, user := range []uuid.UUID{w.alice, w.bob} {
		got := w.rowsFor(user)
		if len(got) != 1 {
			t.Fatalf("approver has %d notifications, want 1 after a redelivery", len(got))
		}
		n := got[0]
		if n.Kind != notifications.KindApprovalRequested || n.EventType != "approval.requested" || n.ResourceType != "approval" || n.ResourceID != approval {
			t.Fatalf("notification = %+v", n)
		}
	}
	if got := w.rowsFor(w.carol); len(got) != 0 {
		t.Fatalf("developer has %d notifications, want none", len(got))
	}
}

func TestApprovalRequestedSkipsTheRequestingApprover(t *testing.T) {
	w := setupWorld(t)
	w.setRole(w.alice, "owner")
	w.setRole(w.bob, "admin")
	c := notifications.NewConsumer(w.pool, nil)
	_, d := w.requestApproval(approvals.Actor{Type: "user", ID: w.alice})

	if err := c.Handle(t.Context(), d); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if got := w.rowsFor(w.alice); len(got) != 0 {
		t.Fatalf("requester was notified of its own request: %+v", got)
	}
	if got := w.rowsFor(w.bob); len(got) != 1 {
		t.Fatalf("other approver has %d notifications, want 1", len(got))
	}
}

func TestApprovalRequestedForAMissingRequestIsPermanent(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	approval, d := w.requestApproval(approvals.Actor{Type: "agent", ID: w.agent})
	if _, err := w.pool.Exec(t.Context(), `DELETE FROM approval_requests WHERE id = $1`, approval); err != nil {
		t.Fatal(err)
	}
	if err := c.Handle(t.Context(), d); !nats.IsPermanent(err) {
		t.Fatalf("Handle = %v, want a permanent error", err)
	}
}
