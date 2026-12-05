//go:build integration

package integrations_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
)

func TestPostgresInboundStore(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('a', 'a', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	in, err := integrations.NewPostgresRepository(pool).Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T1", TokenCiphertext: []byte("c"), InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := integrations.NewPostgresInbound(pool)

	team, err := s.WorkspaceForTeam(ctx, integrations.ProviderSlack, "T1")
	if err != nil || team.IntegrationID != in.ID || team.WorkspaceID != ws {
		t.Fatalf("team = %+v, %v", team, err)
	}
	if _, err := s.WorkspaceForTeam(ctx, integrations.ProviderSlack, "T2"); !errors.Is(err, integrations.ErrNotFound) {
		t.Errorf("unknown team err = %v, want ErrNotFound", err)
	}

	ev := func(id string) integrations.NewInboundEvent {
		return integrations.NewInboundEvent{
			Team: team, Provider: integrations.ProviderSlack, ExternalEventID: id, EventType: "message",
			Payload: []byte(`{"team_id":"T1","event":{"type":"message","text":"SECRET-TEXT"}}`),
		}
	}
	if ok, err := s.RecordEvent(ctx, ev("Ev1")); err != nil || !ok {
		t.Fatalf("first = %v, %v", ok, err)
	}
	if ok, err := s.RecordEvent(ctx, ev("Ev1")); err != nil || ok {
		t.Fatalf("replay = %v, %v; want false, nil", ok, err)
	}

	var wg sync.WaitGroup
	var inserted atomic.Int32
	for range 8 {
		wg.Go(func() {
			if ok, err := s.RecordEvent(ctx, ev("Ev2")); err != nil {
				t.Error(err)
			} else if ok {
				inserted.Add(1)
			}
		})
	}
	wg.Wait()
	if inserted.Load() != 1 {
		t.Errorf("concurrent inserts of one event id: %d won, want 1", inserted.Load())
	}

	var rows, outbox int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM inbound_events`).Scan(&rows)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM outbox_events WHERE event_type = 'integration.event_received'`).Scan(&outbox)
	if rows != 2 || outbox != 2 {
		t.Errorf("inbound rows = %d, outbox rows = %d; want 2 and 2", rows, outbox)
	}

	var payload []byte
	var aggregate uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT aggregate_id, payload FROM outbox_events WHERE event_type = 'integration.event_received' ORDER BY created_at LIMIT 1`).Scan(&aggregate, &payload); err != nil {
		t.Fatal(err)
	}
	var env struct {
		WorkspaceID string          `json:"workspace_id"`
		Data        json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &env); err != nil {
		t.Fatal(err)
	}
	var data map[string]string
	_ = json.Unmarshal(env.Data, &data)
	if env.WorkspaceID != ws.String() || data["integration_id"] != in.ID.String() || data["inbound_event_id"] != aggregate.String() ||
		data["provider"] != "slack" || data["event_type"] != "message" || len(data) != 4 {
		t.Errorf("event = %s", payload)
	}
	if bytes.Contains(payload, []byte("SECRET-TEXT")) {
		t.Error("outbox payload carries the Slack text")
	}
}
