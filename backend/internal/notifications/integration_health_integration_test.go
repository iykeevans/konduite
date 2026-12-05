//go:build integration

package notifications_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/packages/contracts"
)

// healthChangedDelivery is the integration.health_changed envelope the
// integrations package enqueues, built directly so the rule is tested alone.
func healthChangedDelivery(t *testing.T, workspace, integration uuid.UUID, status contracts.IntegrationHealthChangedStatus) nats.Delivery {
	t.Helper()
	data, err := json.Marshal(contracts.IntegrationHealthChanged{
		IntegrationID: integration.String(), WorkspaceID: workspace.String(), Status: status,
	})
	if err != nil {
		t.Fatal(err)
	}
	env, err := json.Marshal(contracts.Envelope{
		ID: uuid.NewString(), CorrelationID: uuid.NewString(), Data: data, OccurredAt: time.Now().UTC(),
		Type: "integration.health_changed", Version: 1, WorkspaceID: workspace.String(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return nats.Delivery{Data: env, Attempt: 1}
}

func (w *world) setRole(user uuid.UUID, role string) {
	w.t.Helper()
	if _, err := w.pool.Exec(w.t.Context(), `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = EXCLUDED.role`, w.workspace, user, role); err != nil {
		w.t.Fatal(err)
	}
}

func TestDegradedIntegrationNotifiesOwnersAndAdminsOnlyOnce(t *testing.T) {
	w := setupWorld(t)
	w.setRole(w.alice, "owner")
	w.setRole(w.bob, "admin")
	w.setRole(w.carol, "developer")
	c := notifications.NewConsumer(w.pool, nil)
	integrationID := uuid.New()
	d := healthChangedDelivery(t, w.workspace, integrationID, contracts.IntegrationHealthChangedStatusDegraded)

	for i := range 2 {
		if err := c.Handle(t.Context(), d); err != nil {
			t.Fatalf("Handle #%d = %v", i+1, err)
		}
	}

	for _, user := range []uuid.UUID{w.alice, w.bob} {
		got := w.rowsFor(user)
		if len(got) != 1 {
			t.Fatalf("manager has %d notifications, want 1 after a redelivery", len(got))
		}
		n := got[0]
		if n.Kind != notifications.KindIntegrationHealth || n.ResourceType != "integration" || n.ResourceID != integrationID {
			t.Fatalf("notification = %+v", n)
		}
	}
	if got := w.rowsFor(w.carol); len(got) != 0 {
		t.Fatalf("developer has %d notifications, want none", len(got))
	}
}

func TestHealthyIntegrationNotifiesNobody(t *testing.T) {
	w := setupWorld(t)
	w.setRole(w.alice, "owner")
	c := notifications.NewConsumer(w.pool, nil)
	d := healthChangedDelivery(t, w.workspace, uuid.New(), contracts.IntegrationHealthChangedStatusHealthy)

	if err := c.Handle(t.Context(), d); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if got := w.rowsFor(w.alice); len(got) != 0 {
		t.Fatalf("owner has %d notifications for a recovery, want none", len(got))
	}
}
