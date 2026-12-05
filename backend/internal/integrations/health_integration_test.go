//go:build integration

package integrations_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestHealthTransitionsWriteOneOutboxEventEach(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', 'acme-health', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	repo := integrations.NewPostgresRepository(pool)
	inst, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T777", ExternalName: "Acme",
		TokenCiphertext: []byte("cipher"), InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	statusOf := func() integrations.Status {
		t.Helper()
		rows, err := repo.ListWithHealth(ctx, ws)
		if err != nil || len(rows) != 1 {
			t.Fatalf("ListWithHealth = %v, %v", rows, err)
		}
		return rows[0].Health.Status()
	}
	count := func(status string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events
			WHERE event_type = 'integration.health_changed' AND aggregate_id = $1 AND payload->'data'->>'status' = $2`,
			inst.ID, status).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	inbound := integrations.NewPostgresInbound(pool)
	processor := integrations.NewPostgresProcessorStore(pool)
	team := integrations.Team{IntegrationID: inst.ID, WorkspaceID: ws}

	if got := statusOf(); got != integrations.StatusHealthy {
		t.Fatalf("fresh install status = %q, want healthy", got)
	}

	// A normal event moves nothing: no transition, no health_changed row.
	if _, err := inbound.RecordEvent(ctx, integrations.NewInboundEvent{
		Team: team, Provider: "slack", ExternalEventID: "Ev-msg", EventType: "message", Payload: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(); got != integrations.StatusHealthy {
		t.Fatalf("status after a message = %q, want healthy", got)
	}

	// A failed forward degrades once, and a second failure does not write
	// another event.
	failed := func(h *integrations.Health) { h.RecordFailure(time.Now().UTC(), integrations.ErrCodePostFailed) }
	for range 2 {
		if err := processor.RecordHealth(ctx, inst.ID, failed); err != nil {
			t.Fatal(err)
		}
	}
	if got := statusOf(); got != integrations.StatusDegraded {
		t.Fatalf("status after failures = %q, want degraded", got)
	}
	if n := count("degraded"); n != 1 {
		t.Fatalf("degraded events = %d, want 1", n)
	}

	// A successful forward clears the failure: back to healthy, one event.
	if err := processor.RecordHealth(ctx, inst.ID, func(h *integrations.Health) { h.RecordSuccess() }); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(); got != integrations.StatusHealthy {
		t.Fatalf("status after recovery = %q, want healthy", got)
	}
	if n := count("healthy"); n != 1 {
		t.Fatalf("healthy events = %d, want 1 (the reinstall-free recovery)", n)
	}

	// Slack revoking the token revokes the integration, and that wins over
	// everything else until a reinstall.
	if _, err := inbound.RecordEvent(ctx, integrations.NewInboundEvent{
		Team: team, Provider: "slack", ExternalEventID: "Ev-revoke", EventType: "tokens_revoked", Payload: []byte(`{}`),
	}); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(); got != integrations.StatusRevoked {
		t.Fatalf("status after tokens_revoked = %q, want revoked", got)
	}
	if n := count("revoked"); n != 1 {
		t.Fatalf("revoked events = %d, want 1", n)
	}
	stored, err := repo.Get(ctx, inst.ID)
	if err != nil || stored.Health != integrations.HealthRevoked {
		t.Fatalf("integrations.health after tokens_revoked = %q, %v; want revoked", stored.Health, err)
	}
	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'integration.revoked' AND resource_id = $1`, inst.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("revoked audit rows = %d (%v), want 1", audits, err)
	}

	// The outbound path revokes through the same row: already revoked, so no
	// second event and no second audit row.
	if err := repo.MarkRevoked(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	if n := count("revoked"); n != 1 {
		t.Fatalf("revoked events after MarkRevoked = %d, want 1", n)
	}

	// Reinstalling into the same workspace resets the health.
	if _, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T777", ExternalName: "Acme",
		TokenCiphertext: []byte("cipher-2"), InstalledBy: owner,
	}); err != nil {
		t.Fatal(err)
	}
	if got := statusOf(); got != integrations.StatusHealthy {
		t.Fatalf("status after reinstall = %q, want healthy", got)
	}
	if stored, err := repo.Get(ctx, inst.ID); err != nil || stored.Health != integrations.HealthHealthy {
		t.Fatalf("integrations.health after reinstall = %q, %v; want healthy", stored.Health, err)
	}
}

func TestMarkRevokedFromOutboundShowsInHealthAndEmitsOneEvent(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', 'acme-out', $1) RETURNING id`, owner).Scan(&ws); err != nil {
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
	if err := repo.MarkRevoked(ctx, inst.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := repo.ListWithHealth(ctx, ws)
	if err != nil || len(rows) != 1 || rows[0].Health.Status() != integrations.StatusRevoked || rows[0].Health.RevokedAt == nil {
		t.Fatalf("ListWithHealth after MarkRevoked = %+v, %v; want revoked with revoked_at", rows, err)
	}
	var events int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE event_type = 'integration.health_changed' AND aggregate_id = $1`, inst.ID).Scan(&events); err != nil || events != 1 {
		t.Fatalf("health_changed events = %d (%v), want 1", events, err)
	}
}
