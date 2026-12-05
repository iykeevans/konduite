//go:build integration

package integrations_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestPostgresMarkRevokedIsIdempotentAndAudited(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', 'acme', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	repo := integrations.NewPostgresRepository(pool)
	inst, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T1", ExternalName: "Acme",
		TokenCiphertext: []byte("cipher"), InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	if inst.Health != integrations.HealthHealthy {
		t.Fatalf("new integration health = %q, want healthy", inst.Health)
	}

	for range 2 {
		if err := repo.MarkRevoked(ctx, inst.ID); err != nil {
			t.Fatalf("MarkRevoked: %v", err)
		}
	}
	stored, err := repo.Get(ctx, inst.ID)
	if err != nil || stored.Health != integrations.HealthRevoked {
		t.Fatalf("after revoke Get = %+v, %v; want revoked", stored.Integration, err)
	}

	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'integration.revoked' AND resource_id = $1`, inst.ID).Scan(&audits); err != nil || audits != 1 {
		t.Errorf("revoked audit rows = %d (%v), want 1", audits, err)
	}

	if err := repo.MarkRevoked(ctx, uuid.New()); err != nil {
		t.Errorf("MarkRevoked on unknown id = %v, want no-op", err)
	}
}
