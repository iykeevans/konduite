//go:build integration

package audit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/decisions"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type allowAll struct{}

func (allowAll) Can(context.Context, auth.Principal, authz.Action, authz.Resource) error { return nil }

func principal() auth.Principal { return auth.Principal{Kind: auth.KindUser, ID: uuid.New()} }

func seedWorkspace(t *testing.T, pool *pgxpool.Pool) (ws, owner uuid.UUID) {
	t.Helper()
	owner = uuid.New()
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"ws-"+uuid.NewString()[:8], owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	return ws, owner
}

func writeRow(t *testing.T, pool *pgxpool.Pool, ws, actor uuid.UUID, action string) {
	t.Helper()
	err := db.WithTx(t.Context(), pool, func(ctx context.Context, tx pgx.Tx) error {
		return audit.Write(ctx, store.New(tx), audit.Entry{
			WorkspaceID: ws, Actor: audit.Actor{Type: audit.ActorUser, ID: actor},
			Action: action, Resource: audit.Resource{Type: "project", ID: uuid.New()},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAuditLogsRejectUpdateAndDelete(t *testing.T) {
	pool := dbtest.New(t)
	ws, owner := seedWorkspace(t, pool)
	writeRow(t, pool, ws, owner, audit.ProjectCreated)

	for name, stmt := range map[string]string{
		"update action":       `UPDATE audit_logs SET action = 'project.updated'`,
		"update metadata":     `UPDATE audit_logs SET metadata = '{"x":1}'`,
		"update other column": `UPDATE audit_logs SET workspace_id = $1`,
		"delete":              `DELETE FROM audit_logs`,
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			if name == "update other column" {
				other, _ := seedWorkspace(t, pool)
				_, err = pool.Exec(t.Context(), stmt, other)
			} else {
				_, err = pool.Exec(t.Context(), stmt)
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "23001" {
				t.Fatalf("err = %v, want restrict_violation", err)
			}
		})
	}
	if n := count(t, pool, `SELECT count(*) FROM audit_logs`); n != 1 {
		t.Fatalf("rows = %d, want 1", n)
	}
}

func TestDeletingAWorkspaceKeepsItsAuditRows(t *testing.T) {
	pool := dbtest.New(t)
	ws, owner := seedWorkspace(t, pool)
	writeRow(t, pool, ws, owner, audit.ProjectCreated)
	if _, err := pool.Exec(t.Context(), `DELETE FROM workspaces WHERE id = $1`, ws); err != nil {
		t.Fatalf("workspace delete blocked by the append-only trigger: %v", err)
	}
	if n := count(t, pool, `SELECT count(*) FROM audit_logs WHERE workspace_id IS NULL`); n != 1 {
		t.Fatalf("orphaned rows = %d, want 1", n)
	}
}

func TestWriteRollsBackWithItsTransaction(t *testing.T) {
	pool := dbtest.New(t)
	ws, owner := seedWorkspace(t, pool)
	boom := errors.New("boom")
	err := db.WithTx(t.Context(), pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := audit.Write(ctx, store.New(tx), audit.Entry{
			WorkspaceID: ws, Actor: audit.Actor{Type: audit.ActorUser, ID: owner},
			Action: audit.ProjectCreated, Resource: audit.Resource{Type: "project", ID: uuid.New()},
		}); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT count(*) FROM audit_logs`); n != 0 {
		t.Fatalf("rows = %d, want 0", n)
	}
}

func TestListPagesStablyWhenTimestampsAreEqual(t *testing.T) {
	pool := dbtest.New(t)
	ws, owner := seedWorkspace(t, pool)
	err := db.WithTx(t.Context(), pool, func(ctx context.Context, tx pgx.Tx) error {
		for range 5 {
			if err := audit.Write(ctx, store.New(tx), audit.Entry{
				WorkspaceID: ws, Actor: audit.Actor{Type: audit.ActorUser, ID: owner},
				Action: audit.TaskCreated, Resource: audit.Resource{Type: "task", ID: uuid.New()},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	writeRow(t, pool, ws, owner, audit.ProjectCreated)

	svc := audit.NewService(audit.NewPostgresRepository(pool), allowAll{})
	task := audit.TaskCreated
	var seen []uuid.UUID
	var after *audit.Position
	for range 10 {
		page, err := svc.List(t.Context(), principal(), audit.Filter{WorkspaceID: ws, Action: &task, After: after, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range page.Items {
			seen = append(seen, l.ID)
		}
		if page.Next == nil {
			break
		}
		after = page.Next
	}
	if len(seen) != 5 {
		t.Fatalf("saw %d rows, want 5", len(seen))
	}
	distinct := map[uuid.UUID]bool{}
	for _, id := range seen {
		distinct[id] = true
	}
	if len(distinct) != 5 {
		t.Fatal("a row appeared on two pages")
	}
}

func TestRuntimeAndDecisionWritesLeaveAuditRowsWithoutText(t *testing.T) {
	pool := dbtest.New(t)
	ws, owner := seedWorkspace(t, pool)

	rt, _, err := runtimes.NewPostgresRepository(pool).Create(t.Context(), runtimes.NewRuntime{
		WorkspaceID: ws, OwnerID: owner, Name: "laptop", SecretHash: make([]byte, 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT count(*) FROM audit_logs WHERE action = 'runtime.registered' AND resource_id = $1 AND actor_id = $2`, rt.ID, owner); n != 1 {
		t.Fatalf("runtime.registered rows = %d, want 1", n)
	}

	var project uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'Konduite', $2) RETURNING id`, ws, owner).Scan(&project); err != nil {
		t.Fatal(err)
	}
	repo := decisions.NewPostgresRepository(pool)
	actor := decisions.Actor{Type: "user", ID: owner}
	d, err := repo.Create(t.Context(), decisions.NewDecision{
		ProjectID: project, Actor: actor, CreateInput: decisions.CreateInput{Title: "Secret plan title", Description: "Secret plan text"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Resolve(t.Context(), decisions.Resolution{
		DecisionID: d.ID, Actor: actor,
		ResolveInput: decisions.ResolveInput{Status: decisions.StatusRejected, Outcome: "Secret outcome text"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{audit.DecisionCreated, audit.DecisionResolved} {
		if n := count(t, pool, `SELECT count(*) FROM audit_logs WHERE action = $1 AND resource_id = $2`, action, d.ID); n != 1 {
			t.Fatalf("%s rows = %d, want 1", action, n)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM audit_logs WHERE metadata::text ILIKE '%secret%'`); n != 0 {
		t.Fatalf("%d audit rows contain decision text", n)
	}
}
