//go:build integration

package integrations_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestPostgresRepositoryStates(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', 'acme', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	repo := integrations.NewPostgresRepository(pool)
	hash := bytes.Repeat([]byte{1}, 32)

	if err := repo.CreateState(ctx, hash, ws, owner, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	gotWS, gotUser, err := repo.ConsumeState(ctx, hash)
	if err != nil || gotWS != ws || gotUser != owner {
		t.Fatalf("ConsumeState = %v, %v, %v", gotWS, gotUser, err)
	}
	if _, _, err := repo.ConsumeState(ctx, hash); !errors.Is(err, integrations.ErrInvalidState) {
		t.Errorf("second consume err = %v, want ErrInvalidState", err)
	}

	expired := bytes.Repeat([]byte{2}, 32)
	if err := repo.CreateState(ctx, expired, ws, owner, time.Now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := repo.ConsumeState(ctx, expired); !errors.Is(err, integrations.ErrInvalidState) {
		t.Errorf("expired consume err = %v, want ErrInvalidState", err)
	}
}

func TestPostgresRepositorySavesGetsAndDeletes(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	workspace := func(slug string) uuid.UUID {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ($1, $1, $2) RETURNING id`, slug, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	wsA, wsB := workspace("acme"), workspace("other")
	repo := integrations.NewPostgresRepository(pool)
	n := integrations.NewIntegration{
		WorkspaceID: wsA, Provider: integrations.ProviderSlack, ExternalID: "T1", ExternalName: "Acme",
		BotUserID: "U1", Scopes: "chat:write", TokenCiphertext: []byte("cipher-1"), InstalledBy: owner,
	}

	first, err := repo.Save(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := repo.Get(ctx, first.ID)
	if err != nil || stored.WorkspaceID != wsA || string(stored.TokenCiphertext) != "cipher-1" {
		t.Fatalf("Get = %+v, %v", stored, err)
	}

	n.TokenCiphertext = []byte("cipher-2")
	again, err := repo.Save(ctx, n)
	if err != nil || again.ID != first.ID {
		t.Fatalf("reinstall = %+v, %v; want the same row", again, err)
	}
	if stored, _ = repo.Get(ctx, first.ID); string(stored.TokenCiphertext) != "cipher-2" {
		t.Errorf("token not replaced: %q", stored.TokenCiphertext)
	}

	n.WorkspaceID = wsB
	if _, err := repo.Save(ctx, n); !errors.Is(err, integrations.ErrTeamTaken) {
		t.Errorf("other workspace err = %v, want ErrTeamTaken", err)
	}
	if stored, _ = repo.Get(ctx, first.ID); stored.WorkspaceID != wsA || string(stored.TokenCiphertext) != "cipher-2" {
		t.Errorf("row hijacked: %+v", stored)
	}

	var audits int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'integration.connected' AND workspace_id = $1 AND metadata::text NOT LIKE '%cipher%'`, wsA).Scan(&audits); err != nil || audits != 2 {
		t.Errorf("connected audit rows = %d (%v), want 2", audits, err)
	}

	if err := repo.Delete(ctx, first.ID, owner); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Get(ctx, first.ID); !errors.Is(err, integrations.ErrNotFound) {
		t.Errorf("Get after delete err = %v", err)
	}
	if err := repo.Delete(ctx, first.ID, owner); !errors.Is(err, integrations.ErrNotFound) {
		t.Errorf("second delete err = %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'integration.disconnected'`).Scan(&audits); err != nil || audits != 1 {
		t.Errorf("disconnected audit rows = %d (%v), want 1", audits, err)
	}
}
