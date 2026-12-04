//go:build integration

package integrations_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestPostgresRepositoryMappings(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner, member, outsider := uuid.New(), uuid.New(), uuid.New()
	workspace := func(slug string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ($1, $1, $2) RETURNING id`, slug, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	wsA, wsB := workspace("acme"), workspace("other")
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'developer'), ($3, $4, 'developer')`, wsA, member, wsB, outsider); err != nil {
		t.Fatal(err)
	}
	conversation := func(ws uuid.UUID) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO conversations (workspace_id, created_by) VALUES ($1, $2) RETURNING id`, ws, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	convA, convA2, convB := conversation(wsA), conversation(wsA), conversation(wsB)
	repo := integrations.NewPostgresRepository(pool)
	in, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: wsA, Provider: integrations.ProviderSlack, ExternalID: "T1", TokenCiphertext: []byte("c"), InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	channel := func(ext string, conv uuid.UUID, ws uuid.UUID) integrations.NewMapping {
		return integrations.NewMapping{
			IntegrationID: in.ID, WorkspaceID: ws, Kind: integrations.KindChannel, ExternalID: ext,
			ConversationID: &conv, Mode: integrations.ModeMirror, CreatedBy: owner,
		}
	}

	ch, err := repo.CreateMapping(ctx, channel("C1", convA, wsA))
	if err != nil || ch.Mode != integrations.ModeMirror || *ch.ConversationID != convA {
		t.Fatalf("create channel = %+v, %v", ch, err)
	}
	um, err := repo.CreateMapping(ctx, integrations.NewMapping{
		IntegrationID: in.ID, WorkspaceID: wsA, Kind: integrations.KindUser, ExternalID: "U1", UserID: &member, CreatedBy: owner,
	})
	if err != nil || um.Mode != "" || *um.UserID != member {
		t.Fatalf("create user = %+v, %v", um, err)
	}

	if _, err := repo.CreateMapping(ctx, channel("C1", convA2, wsA)); !errors.Is(err, integrations.ErrMappingExists) {
		t.Errorf("same slack channel err = %v, want ErrMappingExists", err)
	}
	if _, err := repo.CreateMapping(ctx, channel("C2", convA, wsA)); !errors.Is(err, integrations.ErrMappingExists) {
		t.Errorf("same conversation err = %v, want ErrMappingExists", err)
	}
	if _, err := repo.CreateMapping(ctx, channel("C3", convB, wsA)); !errors.Is(err, integrations.ErrConversationNotInWorkspace) {
		t.Errorf("foreign conversation err = %v, want ErrConversationNotInWorkspace", err)
	}
	if _, err := repo.CreateMapping(ctx, integrations.NewMapping{
		IntegrationID: in.ID, WorkspaceID: wsA, Kind: integrations.KindUser, ExternalID: "U2", UserID: &outsider, CreatedBy: owner,
	}); !errors.Is(err, integrations.ErrMemberNotInWorkspace) {
		t.Errorf("non-member err = %v, want ErrMemberNotInWorkspace", err)
	}
	if _, err := repo.CreateMapping(ctx, channel("C4", convB, wsB)); err == nil {
		t.Error("mapping created with a workspace that does not own the integration")
	}

	list, err := repo.ListMappings(ctx, in.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}

	same, err := repo.UpdateMappingMode(ctx, in.ID, ch.ID, integrations.ModeMirror, owner)
	if err != nil || same.Mode != integrations.ModeMirror {
		t.Fatalf("no-op update = %+v, %v", same, err)
	}
	if got := auditCount(t, pool, "integration.mapping_updated"); got != 0 {
		t.Errorf("no-op update wrote %d audit rows", got)
	}
	upd, err := repo.UpdateMappingMode(ctx, in.ID, ch.ID, integrations.ModeTrigger, owner)
	if err != nil || upd.Mode != integrations.ModeTrigger {
		t.Fatalf("update = %+v, %v", upd, err)
	}
	if got := auditCount(t, pool, "integration.mapping_updated"); got != 1 {
		t.Errorf("update audit rows = %d, want 1", got)
	}
	if _, err := repo.UpdateMappingMode(ctx, in.ID, um.ID, integrations.ModeTrigger, owner); !errors.Is(err, integrations.ErrNotFound) {
		t.Errorf("mode on user mapping err = %v, want ErrNotFound", err)
	}
	if _, err := repo.UpdateMappingMode(ctx, uuid.New(), ch.ID, integrations.ModeMirror, owner); !errors.Is(err, integrations.ErrNotFound) {
		t.Errorf("other integration err = %v, want ErrNotFound", err)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM workspace_members WHERE workspace_id = $1 AND user_id = $2`, wsA, member); err != nil {
		t.Fatal(err)
	}
	if list, _ = repo.ListMappings(ctx, in.ID); len(list) != 1 {
		t.Errorf("mappings after member left = %d, want 1", len(list))
	}

	if err := repo.DeleteMapping(ctx, in.ID, ch.ID, owner); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteMapping(ctx, in.ID, ch.ID, owner); !errors.Is(err, integrations.ErrNotFound) {
		t.Errorf("second delete err = %v, want ErrNotFound", err)
	}
	for action, want := range map[string]int{"integration.mapping_created": 2, "integration.mapping_deleted": 1} {
		if got := auditCount(t, pool, action); got != want {
			t.Errorf("%s audit rows = %d, want %d", action, got, want)
		}
	}

	if err := repo.Delete(ctx, in.ID, owner); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM integration_mappings`).Scan(&left); err != nil || left != 0 {
		t.Errorf("mappings after uninstall = %d (%v), want 0", left, err)
	}
}

func auditCount(t *testing.T, pool *pgxpool.Pool, action string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_logs WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
