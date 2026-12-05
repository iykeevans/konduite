//go:build integration

package integrations_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
)

func TestInboundProcessorPostsOnceAcrossRedeliveries(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner, member := uuid.New(), uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('a', 'a', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	for _, u := range []uuid.UUID{owner, member} {
		if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'developer')`, ws, u); err != nil {
			t.Fatal(err)
		}
	}
	in, err := integrations.NewPostgresRepository(pool).Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T1", TokenCiphertext: []byte("c"), InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	az := authz.NewWithProjects(authz.StoreMemberships(store.New(pool)))
	convs := conversations.NewService(conversations.NewPostgresRepository(pool), az)
	conv, err := convs.Create(ctx, auth.Principal{Kind: auth.KindUser, ID: owner}, conversations.CreateInput{WorkspaceID: ws, Title: "general"})
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(pool)
	mode := "mirror"
	if _, err := q.InsertIntegrationMapping(ctx, store.InsertIntegrationMappingParams{
		IntegrationID: in.ID, WorkspaceID: ws, Kind: "channel", ExternalID: "C1", ConversationID: &conv.ID, Mode: &mode, CreatedBy: owner,
	}); err != nil {
		t.Fatal(err)
	}
	userID := member
	if _, err := q.InsertIntegrationMapping(ctx, store.InsertIntegrationMappingParams{
		IntegrationID: in.ID, WorkspaceID: ws, Kind: "user", ExternalID: "U1", UserID: &userID, CreatedBy: owner,
	}); err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"team_id":"T1","event":{"type":"message","user":"U1","channel":"C1","text":"ship it","ts":"1700000000.000100"}}`)
	if ok, err := integrations.NewPostgresInbound(pool).RecordEvent(ctx, integrations.NewInboundEvent{
		Team:     integrations.Team{IntegrationID: in.ID, WorkspaceID: ws},
		Provider: integrations.ProviderSlack, ExternalEventID: "Ev1", EventType: "message", Payload: payload,
	}); err != nil || !ok {
		t.Fatalf("record = %v, %v", ok, err)
	}
	var inboundID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id FROM inbound_events WHERE external_event_id = 'Ev1'`).Scan(&inboundID); err != nil {
		t.Fatal(err)
	}

	processor := integrations.NewInboundProcessor(
		integrations.NewPostgresProcessorStore(pool),
		messages.NewService(messages.NewPostgresRepository(pool), convs),
		nil,
	)
	for range 2 {
		if err := processor.Handle(ctx, inboundDelivery(t, inboundID)); err != nil {
			t.Fatalf("Handle = %v", err)
		}
	}

	assertOneSlackMessage(ctx, t, pool, conv.ID, member)
	var processedAt *string
	if err := pool.QueryRow(ctx, `SELECT processed_at::text FROM inbound_events WHERE id = $1`, inboundID).Scan(&processedAt); err != nil {
		t.Fatal(err)
	}
	if processedAt == nil {
		t.Error("inbound event was not marked processed")
	}
}

func assertOneSlackMessage(ctx context.Context, t *testing.T, pool *pgxpool.Pool, conv, sender uuid.UUID) {
	t.Helper()
	var n int
	var content string
	var metadata []byte
	var senderID uuid.UUID
	var untrusted bool
	err := pool.QueryRow(ctx, `SELECT count(*) over (), content, metadata, sender_id, untrusted FROM messages WHERE conversation_id = $1`, conv).
		Scan(&n, &content, &metadata, &senderID, &untrusted)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("messages = %d, want 1 after redelivery", n)
	}
	if content != "ship it" || senderID != sender {
		t.Errorf("message = %q from %s, want %q from %s", content, senderID, "ship it", sender)
	}
	if !untrusted {
		t.Error("messages.untrusted = false for a forwarded Slack message, want true")
	}
	var meta struct {
		Source    string `json:"source"`
		Untrusted bool   `json:"untrusted"`
	}
	if err := json.Unmarshal(metadata, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Source != "slack" || !meta.Untrusted {
		t.Errorf("metadata = %s", metadata)
	}
}

func inboundDelivery(t *testing.T, inboundID uuid.UUID) nats.Delivery {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": uuid.NewString(), "type": "integration.event_received", "version": 1,
		"occurred_at": "2026-12-05T10:00:00Z", "workspace_id": uuid.NewString(), "correlation_id": uuid.NewString(),
		"data": map[string]any{"inbound_event_id": inboundID.String(), "integration_id": uuid.NewString(), "provider": "slack", "event_type": "message"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return nats.Delivery{Data: raw}
}
