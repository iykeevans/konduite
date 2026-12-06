//go:build integration

package integrations_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
)

// recordingSlack counts posts per channel and fails nothing unless told to.
type recordingSlack struct {
	mu    sync.Mutex
	posts []string
	// threadTS holds the thread_ts of each post, "" for a top-level post.
	threadTS []string
	err      error
}

func (r *recordingSlack) PostMessage(_ context.Context, _, channel, text, threadTS string, _ uuid.UUID) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return "", r.err
	}
	r.posts = append(r.posts, channel+"|"+text)
	r.threadTS = append(r.threadTS, threadTS)
	return "1700000000.000200", nil
}

func (r *recordingSlack) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.posts)
}

func messageCreated(t *testing.T, msgID, convID uuid.UUID, ws uuid.UUID) nats.Delivery {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": uuid.NewString(), "type": "message.created", "version": 1,
		"occurred_at": "2026-12-05T10:00:00Z", "workspace_id": ws.String(), "correlation_id": uuid.NewString(),
		"data": map[string]any{
			"message_id": msgID.String(), "conversation_id": convID.String(), "sequence_number": 1,
			"sender": map[string]any{"type": "user", "id": uuid.NewString()}, "message_type": "text",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return nats.Delivery{Data: raw}
}

func TestOutboundPostsOnceAcrossRedeliveries(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('a', 'a', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, ws, owner); err != nil {
		t.Fatal(err)
	}

	cipher, err := integrations.NewCipher(make([]byte, integrations.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := cipher.Seal([]byte("xoxb-token"), []byte("slack:"+ws.String()+":T1"))
	if err != nil {
		t.Fatal(err)
	}
	repo := integrations.NewPostgresRepository(pool)
	in, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T1", TokenCiphertext: sealed, InstalledBy: owner,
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
	mode := "mirror"
	if _, err := store.New(pool).InsertIntegrationMapping(ctx, store.InsertIntegrationMappingParams{
		IntegrationID: in.ID, WorkspaceID: ws, Kind: "channel", ExternalID: "C1", ConversationID: &conv.ID, Mode: &mode, CreatedBy: owner,
	}); err != nil {
		t.Fatal(err)
	}

	msgs := messages.NewService(messages.NewPostgresRepository(pool), convs)
	msg, _, err := msgs.Post(ctx, auth.Principal{Kind: auth.KindUser, ID: owner}, conv.ID, messages.PostInput{
		IdempotencyKey: "t-1", Type: messages.TypeText, Content: "ship it <!channel>", Metadata: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	slack := &recordingSlack{}
	outbound := integrations.NewOutbound(integrations.NewPostgresOutboundStore(pool), repo, cipher, slack, nil)
	delivery := messageCreated(t, msg.ID, conv.ID, ws)
	for range 3 {
		if err := outbound.Handle(ctx, delivery); err != nil {
			t.Fatalf("Handle() = %v", err)
		}
	}
	if got := slack.count(); got != 1 {
		t.Fatalf("Slack posts = %d, want 1 across redeliveries", got)
	}

	var status, ts string
	if err := pool.QueryRow(ctx, `SELECT status, external_ts FROM integration_outbound_deliveries WHERE message_id = $1`, msg.ID).Scan(&status, &ts); err != nil {
		t.Fatal(err)
	}
	if status != "sent" || ts != "1700000000.000200" {
		t.Fatalf("row status=%q ts=%q, want sent with the Slack ts", status, ts)
	}

	processor := integrations.NewPostgresProcessorStore(pool)
	for _, c := range []struct {
		name    string
		channel string
		ts      string
		want    bool
	}{
		{"own post in its channel", "C1", "1700000000.000200", true},
		{"same ts in another channel", "C2", "1700000000.000200", false},
		{"other ts in its channel", "C1", "1700000000.000999", false},
	} {
		got, err := processor.OwnPost(ctx, in.ID, c.channel, c.ts)
		if err != nil {
			t.Fatalf("%s: OwnPost() = %v", c.name, err)
		}
		if got != c.want {
			t.Errorf("%s: OwnPost() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestOutboundRefusalIsRecordedAndNotRetried(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	owner := uuid.New()
	var ws uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('b', 'b', $1) RETURNING id`, owner).Scan(&ws); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, ws, owner); err != nil {
		t.Fatal(err)
	}
	cipher, err := integrations.NewCipher(make([]byte, integrations.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := cipher.Seal([]byte("xoxb-token"), []byte("slack:"+ws.String()+":T2"))
	if err != nil {
		t.Fatal(err)
	}
	repo := integrations.NewPostgresRepository(pool)
	in, err := repo.Save(ctx, integrations.NewIntegration{
		WorkspaceID: ws, Provider: integrations.ProviderSlack, ExternalID: "T2", TokenCiphertext: sealed, InstalledBy: owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	az := authz.NewWithProjects(authz.StoreMemberships(store.New(pool)))
	convs := conversations.NewService(conversations.NewPostgresRepository(pool), az)
	conv, err := convs.Create(ctx, auth.Principal{Kind: auth.KindUser, ID: owner}, conversations.CreateInput{WorkspaceID: ws, Title: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	mode := "mirror"
	if _, err := store.New(pool).InsertIntegrationMapping(ctx, store.InsertIntegrationMappingParams{
		IntegrationID: in.ID, WorkspaceID: ws, Kind: "channel", ExternalID: "C2", ConversationID: &conv.ID, Mode: &mode, CreatedBy: owner,
	}); err != nil {
		t.Fatal(err)
	}
	msgs := messages.NewService(messages.NewPostgresRepository(pool), convs)
	msg, _, err := msgs.Post(ctx, auth.Principal{Kind: auth.KindUser, ID: owner}, conv.ID, messages.PostInput{
		IdempotencyKey: "t-2", Type: messages.TypeText, Content: "hello", Metadata: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	slack := &recordingSlack{err: &integrations.SlackAPIError{Code: "channel_not_found"}}
	outbound := integrations.NewOutbound(integrations.NewPostgresOutboundStore(pool), repo, cipher, slack, nil)
	err = outbound.Handle(ctx, messageCreated(t, msg.ID, conv.ID, ws))
	if !nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want permanent", err)
	}
	var status, lastError string
	if err := pool.QueryRow(ctx, `SELECT status, last_error FROM integration_outbound_deliveries WHERE message_id = $1`, msg.ID).Scan(&status, &lastError); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || lastError != "channel_not_found" {
		t.Fatalf("row status=%q last_error=%q", status, lastError)
	}
	slack.err = errors.New("slack responded 503")
	if err := outbound.Handle(ctx, messageCreated(t, msg.ID, conv.ID, ws)); err != nil {
		t.Fatalf("redelivery of a failed row = %v, want nil", err)
	}
	if slack.count() != 0 {
		t.Fatal("a refused row was posted again")
	}
}
