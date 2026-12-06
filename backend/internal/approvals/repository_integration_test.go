//go:build integration

package approvals_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/approvals"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func seedProject(t *testing.T, pool *pgxpool.Pool) (workspaceID, projectID uuid.UUID) {
	t.Helper()
	owner := uuid.New()
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"ws-"+uuid.NewString()[:8], owner).Scan(&workspaceID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO projects (workspace_id, name, created_by) VALUES ($1, 'Konduite', $2) RETURNING id`,
		workspaceID, owner).Scan(&projectID); err != nil {
		t.Fatal(err)
	}
	return workspaceID, projectID
}

func outboxTypes(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT event_type FROM outbox_events ORDER BY created_at, event_type`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func auditActions(t *testing.T, pool *pgxpool.Pool, resourceID uuid.UUID) []string {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		`SELECT action FROM audit_logs WHERE resource_type = 'approval' AND resource_id = $1 ORDER BY created_at, id`, resourceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPostgresApprovalLifecycleWritesAuditAndEvents(t *testing.T) {
	pool := dbtest.New(t)
	repo := approvals.NewPostgresRepository(pool)
	ws, project := seedProject(t, pool)
	requester, owner := uuid.New(), uuid.New()
	now := time.Now().UTC()

	r, err := repo.Create(t.Context(), approvals.NewRequest{
		WorkspaceID: ws, ProjectID: project, Kind: "external_action",
		Payload:   map[string]string{"target": "slack"},
		Requester: approvals.Actor{Type: "agent", ID: requester},
		ExpiresAt: now.Add(approvals.TTL),
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != approvals.StatusPending || r.Payload["target"] != "slack" {
		t.Fatalf("created = %+v, want pending with payload", r)
	}

	decided, changed, err := repo.Transition(t.Context(), approvals.Transition{
		ID: r.ID, To: approvals.StatusApproved, Actor: approvals.Actor{Type: "user", ID: owner}, Now: now,
	})
	if err != nil || !changed || decided.Status != approvals.StatusApproved || decided.DecidedBy == nil || *decided.DecidedBy != owner {
		t.Fatalf("Transition(approve) = %+v, %v; want approved by owner", decided, err)
	}
	if _, changed, err := repo.Transition(t.Context(), approvals.Transition{
		ID: r.ID, To: approvals.StatusApproved, Actor: approvals.Actor{Type: "user", ID: owner}, Now: now,
	}); err != nil || changed {
		t.Fatalf("repeated approve = changed %v, error %v; want unchanged and no error", changed, err)
	}

	if got := auditActions(t, pool, r.ID); !slices.Equal(got, []string{"approval.requested", "approval.granted"}) {
		t.Fatalf("audit actions = %v, want requested then granted (repeat writes nothing)", got)
	}
	if got := outboxTypes(t, pool); !slices.Contains(got, "approval.requested") || !slices.Contains(got, "approval.decided") {
		t.Fatalf("outbox = %v, want approval.requested and approval.decided", got)
	}
}

func TestPostgresExpiryIsCommittedBeforeTheDecisionFails(t *testing.T) {
	pool := dbtest.New(t)
	repo := approvals.NewPostgresRepository(pool)
	ws, project := seedProject(t, pool)
	now := time.Now().UTC()

	r, err := repo.Create(t.Context(), approvals.NewRequest{
		WorkspaceID: ws, ProjectID: project, Kind: "data_export",
		Requester: approvals.Actor{Type: "user", ID: uuid.New()},
		ExpiresAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = repo.Transition(t.Context(), approvals.Transition{
		ID: r.ID, To: approvals.StatusApproved, Actor: approvals.Actor{Type: "user", ID: uuid.New()}, Now: now,
	})
	if !errors.Is(err, approvals.ErrExpired) {
		t.Fatalf("Transition() error = %v, want ErrExpired", err)
	}
	stored, err := repo.Get(t.Context(), r.ID)
	if err != nil || stored.Status != approvals.StatusExpired {
		t.Fatalf("stored = %+v, %v; want expired and committed", stored, err)
	}
	if got := auditActions(t, pool, r.ID); !slices.Contains(got, "approval.expired") {
		t.Fatalf("audit actions = %v, want approval.expired", got)
	}
}
