//go:build integration

package integrations_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestPostgresOutboundRefusalDegradesOnceAndRevokedStopsInbound(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', 'acme-finish', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	repo := integrations.NewPostgresRepository(pool)
	inst, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T888", ExternalName: "Acme",
		TokenCiphertext: []byte("cipher"), InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := func(status string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events
			WHERE event_type = 'integration.health_changed' AND aggregate_id = $1 AND payload->'data'->>'status' = $2`,
			inst.ID, status).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	for range 2 {
		if err := repo.MarkDegraded(ctx, inst.ID, integrations.ErrCodeSendRefused); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := repo.ListWithHealth(ctx, ws)
	if err != nil || len(rows) != 1 || rows[0].Health.Status() != integrations.StatusDegraded || rows[0].Health.LastErrorCode != integrations.ErrCodeSendRefused {
		t.Fatalf("ListWithHealth = %+v, %v; want degraded with send_refused", rows, err)
	}
	if n := events("degraded"); n != 1 {
		t.Fatalf("degraded events = %d, want 1", n)
	}

	inbound := integrations.NewPostgresInbound(pool)
	team, err := inbound.WorkspaceForTeam(ctx, integrations.ProviderSlack, "T888")
	if err != nil || team.Revoked {
		t.Fatalf("WorkspaceForTeam = %+v, %v; want not revoked", team, err)
	}
	if _, err := inbound.RecordEvent(ctx, integrations.NewInboundEvent{
		Team: team, Provider: "slack", ExternalEventID: "Ev-keep", EventType: "message", Payload: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}

	if err := repo.MarkRevoked(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	team, err = inbound.WorkspaceForTeam(ctx, integrations.ProviderSlack, "T888")
	if err != nil || !team.Revoked {
		t.Fatalf("WorkspaceForTeam after revoke = %+v, %v; want revoked", team, err)
	}
	var inboundID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM inbound_events WHERE external_event_id = 'Ev-keep'`).Scan(&inboundID); err != nil {
		t.Fatal(err)
	}
	rec, err := integrations.NewPostgresProcessorStore(pool).InboundEvent(ctx, inboundID)
	if err != nil || !rec.IntegrationRevoked {
		t.Fatalf("InboundEvent = %+v, %v; want IntegrationRevoked", rec, err)
	}
}
