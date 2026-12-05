//go:build integration

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/agents"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
)

func TestRevokedRuntimeTokenIsRejectedOnRuntimeRoutes(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	az := newAuthorizer(pool)
	svc := runtimes.NewService(runtimes.NewPostgresRepository(pool), az, key)
	handler := agents.NewHandler(agents.NewRegistry(agents.NewPostgresRegistryRepository(pool), az), runtimeVerifier(svc))
	router := chi.NewRouter()
	handler.RuntimeRoutes(router)

	owner := uuid.New()
	var workspace uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"acme-"+uuid.NewString()[:8], owner).Scan(&workspace); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, workspace, owner); err != nil {
		t.Fatal(err)
	}
	user := auth.Principal{Kind: auth.KindUser, ID: owner}
	register := func() (runtimes.Registration, string) {
		reg, err := svc.Register(ctx, user, runtimes.RegisterInput{WorkspaceID: workspace, Name: "laptop"})
		if err != nil {
			t.Fatal(err)
		}
		tok, err := svc.Exchange(ctx, reg.RefreshCredential)
		if err != nil {
			t.Fatal(err)
		}
		return reg, tok.Token
	}
	revoked, revokedToken := register()
	_, otherToken := register()

	call := func(method, token string) int {
		req := httptest.NewRequestWithContext(ctx, method, "/v1/runtime/agents", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := call(http.MethodGet, revokedToken); got != http.StatusOK {
		t.Fatalf("GET before revoke = %d, want 200", got)
	}

	if err := svc.RevokeRuntime(ctx, user, revoked.RuntimeID); err != nil {
		t.Fatal(err)
	}

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if got := call(method, revokedToken); got != http.StatusUnauthorized {
			t.Errorf("%s with the revoked runtime's token = %d, want 401", method, got)
		}
	}
	if got := call(http.MethodGet, otherToken); got != http.StatusOK {
		t.Errorf("GET with another runtime's token = %d, want 200", got)
	}
}
