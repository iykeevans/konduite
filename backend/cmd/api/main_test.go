package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
)

func TestAuthorizerWiringSupportsProjectChecks(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://konduite@127.0.0.1:1/konduite?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	err = newAuthorizer(pool).Can(t.Context(), auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		authz.ActionViewProject, authz.Project(uuid.New()))

	if errors.Is(err, authz.ErrNoProjectLookup) {
		t.Fatalf("err = %v: the API's authorizer cannot look up projects, so every project check would be a 500", err)
	}
	if err == nil {
		t.Fatal("err = nil, want the lookup against an unreachable database to fail")
	}
}

func TestAuthorizerWiringChecksAgentGrants(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://konduite@127.0.0.1:1/konduite?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	err = newAuthorizer(pool).Can(t.Context(), auth.Principal{Kind: auth.KindAgent, ID: uuid.New()},
		authz.ActionViewProject, authz.Project(uuid.New()))

	if err == nil {
		t.Fatal("err = nil, want the grant lookup against an unreachable database to fail")
	}
	if _, ok := errs.As(err); ok {
		t.Fatalf("err = %v is a domain error: no grants hook is registered for agents, so they are all refused without a lookup", err)
	}
}

func TestRuntimeVerifierRejectsATokenItDidNotSign(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc := runtimes.NewService(nil, nil, priv)
	if _, err := runtimeVerifier(svc)(t.Context(), "not.a.token"); err == nil {
		t.Error("err = nil, want an unverifiable token rejected")
	}
}
