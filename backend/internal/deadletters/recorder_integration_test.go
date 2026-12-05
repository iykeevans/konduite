//go:build integration

package deadletters_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/deadletters"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

type allowAdmin struct{}

func (allowAdmin) Check(auth.Principal) error { return nil }

func TestReplayLeavesAPlatformAuditRowReadableByAdmins(t *testing.T) {
	pool := dbtest.New(t)
	admin := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	store := &fakeStore{entries: []nats.DeadLetter{{Seq: 9, Subject: "agenthub.message.created", EventID: "evt-9", Consumer: "deliveries"}}}
	svc := deadletters.NewService(store, allowAdmin{}, deadletters.NewPostgresRecorder(pool))

	if err := svc.Replay(t.Context(), admin, 9); err != nil {
		t.Fatal(err)
	}

	var wsNull bool
	var actor uuid.UUID
	var resourceType string
	var meta []byte
	if err := pool.QueryRow(t.Context(),
		`SELECT workspace_id IS NULL, actor_id, resource_type, metadata FROM audit_logs WHERE action = $1`,
		audit.DeadLetterReplayed).Scan(&wsNull, &actor, &resourceType, &meta); err != nil {
		t.Fatal(err)
	}
	if !wsNull || actor != admin.ID || resourceType != "dead_letter" {
		t.Fatalf("row = ws null %v, actor %s, resource %q", wsNull, actor, resourceType)
	}
	var m map[string]any
	if err := json.Unmarshal(meta, &m); err != nil {
		t.Fatal(err)
	}
	if m["seq"] != float64(9) || m["subject"] != "agenthub.message.created" || m["event_id"] != "evt-9" || len(m) != 4 {
		t.Errorf("metadata = %v", m)
	}

	rows, err := audit.NewPostgresRepository(pool).ListPlatform(t.Context(), audit.Filter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Action != audit.DeadLetterReplayed {
		t.Fatalf("ListPlatform = %+v, want the replay row", rows)
	}
}

func TestPlatformListSkipsWorkspaceRows(t *testing.T) {
	pool := dbtest.New(t)
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO audit_logs (actor_type, action, resource_type) VALUES ('system', 'project.created', 'project')`); err != nil {
		t.Fatal(err)
	}
	var ws uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO workspaces (name, slug, created_by) VALUES ('A', 'a-'||substr(gen_random_uuid()::text,1,8), gen_random_uuid()) RETURNING id`).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO audit_logs (workspace_id, actor_type, action, resource_type) VALUES ($1, 'system', 'project.created', 'project')`, ws); err != nil {
		t.Fatal(err)
	}
	rows, err := audit.NewPostgresRepository(pool).ListPlatform(t.Context(), audit.Filter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("ListPlatform returned %d rows, want only the one without a workspace", len(rows))
	}
}
