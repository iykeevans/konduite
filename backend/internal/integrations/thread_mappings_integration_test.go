//go:build integration

package integrations_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/integrations"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/store"
)

// threadWorld is a workspace with a Slack integration, a conversation mirrored
// to channel C1 and a second conversation that is not mapped.
type threadWorld struct {
	ws, owner, conv, otherConv uuid.UUID
	integ, otherInteg          uuid.UUID
	msgs                       *messages.Service
	convs                      *conversations.Service
	cipher                     *integrations.Cipher
	repo                       integrations.Repository
}

func newThreadWorld(t *testing.T, pool *pgxpool.Pool) threadWorld {
	t.Helper()
	ctx := t.Context()
	w := threadWorld{ws: uuid.New(), owner: uuid.New()}
	if _, err := pool.Exec(ctx, `INSERT INTO workspaces (id, name, slug, created_by) VALUES ($1, 'a', 'a', $2)`, w.ws, w.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, w.ws, w.owner); err != nil {
		t.Fatal(err)
	}
	cipher, err := integrations.NewCipher(make([]byte, integrations.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	w.cipher = cipher
	w.repo = integrations.NewPostgresRepository(pool)
	w.integ = w.saveIntegration(t, "T1")
	w.otherInteg = w.saveIntegration(t, "T2")

	az := authz.NewWithProjects(authz.StoreMemberships(store.New(pool)))
	w.convs = conversations.NewService(conversations.NewPostgresRepository(pool), az)
	w.msgs = messages.NewService(messages.NewPostgresRepository(pool), w.convs)
	owner := auth.Principal{Kind: auth.KindUser, ID: w.owner}
	conv, err := w.convs.Create(ctx, owner, conversations.CreateInput{WorkspaceID: w.ws, Title: "general"})
	if err != nil {
		t.Fatal(err)
	}
	w.conv = conv.ID
	other, err := w.convs.Create(ctx, owner, conversations.CreateInput{WorkspaceID: w.ws, Title: "elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	w.otherConv = other.ID
	mode := "mirror"
	if _, err := store.New(pool).InsertIntegrationMapping(ctx, store.InsertIntegrationMappingParams{
		IntegrationID: w.integ, WorkspaceID: w.ws, Kind: "channel", ExternalID: "C1", ConversationID: &w.conv, Mode: &mode, CreatedBy: w.owner,
	}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w threadWorld) saveIntegration(t *testing.T, teamID string) uuid.UUID {
	t.Helper()
	sealed, err := w.cipher.Seal([]byte("xoxb-token"), []byte("slack:"+w.ws.String()+":"+teamID))
	if err != nil {
		t.Fatal(err)
	}
	in, err := w.repo.Save(t.Context(), integrations.NewIntegration{
		WorkspaceID: w.ws, Provider: integrations.ProviderSlack, ExternalID: teamID, TokenCiphertext: sealed, InstalledBy: w.owner,
	})
	if err != nil {
		t.Fatal(err)
	}
	return in.ID
}

func (w threadWorld) post(t *testing.T, conv uuid.UUID, key string, parent *uuid.UUID) messages.Message {
	t.Helper()
	m, _, err := w.msgs.Post(t.Context(), auth.Principal{Kind: auth.KindUser, ID: w.owner}, conv, messages.PostInput{
		IdempotencyKey: key, ParentID: parent, Type: messages.TypeText, Content: "hello " + key, Metadata: json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("post %s: %v", key, err)
	}
	return m
}

func TestThreadRootStoreLookupIsScopedByIntegrationChannelAndConversation(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	w := newThreadWorld(t, pool)
	root := w.post(t, w.conv, "root", nil)
	other := w.post(t, w.otherConv, "other", nil)
	inbound := integrations.NewPostgresProcessorStore(pool)
	outbound := integrations.NewPostgresOutboundStore(pool)

	if err := inbound.RecordThreadRoot(ctx, w.integ, w.ws, "C1", "100.1", root.ID); err != nil {
		t.Fatalf("RecordThreadRoot = %v", err)
	}
	tests := []struct {
		name        string
		integration uuid.UUID
		channel     string
		conv        uuid.UUID
		ts          string
		want        uuid.UUID // uuid.Nil when no root is expected
	}{
		{"mapped root in its conversation", w.integ, "C1", w.conv, "100.1", root.ID},
		{"root in another conversation is not found", w.integ, "C1", w.otherConv, "100.1", uuid.Nil},
		{"root mapped in another channel is not found", w.integ, "C2", w.conv, "100.1", uuid.Nil},
		{"unknown ts is not found", w.integ, "C1", w.conv, "999.9", uuid.Nil},
		{"another integration does not see the root", w.otherInteg, "C1", w.conv, "100.1", uuid.Nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := inbound.ThreadRoot(ctx, tt.integration, tt.conv, tt.channel, tt.ts)
			if tt.want == uuid.Nil {
				if !errors.Is(err, integrations.ErrNotFound) {
					t.Fatalf("ThreadRoot = %v, %v; want ErrNotFound", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("ThreadRoot = %v, %v; want %v", got, err, tt.want)
			}
		})
	}

	t.Run("a second ts for the same ts key keeps the first message", func(t *testing.T) {
		if err := inbound.RecordThreadRoot(ctx, w.integ, w.ws, "C1", "100.1", other.ID); err != nil {
			t.Fatalf("RecordThreadRoot = %v", err)
		}
		got, err := inbound.ThreadRoot(ctx, w.integ, w.conv, "C1", "100.1")
		if err != nil || got != root.ID {
			t.Fatalf("ThreadRoot = %v, %v; want the first root %v", got, err, root.ID)
		}
	})

	t.Run("a message keeps one root: a second ts for it inserts nothing", func(t *testing.T) {
		if err := inbound.RecordThreadRoot(ctx, w.integ, w.ws, "C1", "200.2", root.ID); err != nil {
			t.Fatalf("RecordThreadRoot = %v", err)
		}
		if _, err := inbound.ThreadRoot(ctx, w.integ, w.conv, "C1", "200.2"); !errors.Is(err, integrations.ErrNotFound) {
			t.Fatalf("ThreadRoot(200.2) = %v, want ErrNotFound", err)
		}
	})

	t.Run("outbound reads the ts of a root by integration and message", func(t *testing.T) {
		ts, err := outbound.ThreadTS(ctx, w.integ, root.ID)
		if err != nil || ts != "100.1" {
			t.Fatalf("ThreadTS = %q, %v; want 100.1", ts, err)
		}
		if _, err := outbound.ThreadTS(ctx, w.otherInteg, root.ID); !errors.Is(err, integrations.ErrNotFound) {
			t.Fatalf("ThreadTS for another integration = %v, want ErrNotFound", err)
		}
	})
}

func TestOutboundReplyPostsUnderItsRootAndInboundReplyLandsUnderIts(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	w := newThreadWorld(t, pool)
	cipher := w.cipher
	slack := &recordingSlack{}
	outbound := integrations.NewOutbound(integrations.NewPostgresOutboundStore(pool), w.repo, cipher, slack, nil)

	root := w.post(t, w.conv, "root", nil)
	if err := outbound.Handle(ctx, messageCreated(t, root.ID, w.conv, w.ws)); err != nil {
		t.Fatalf("root Handle() = %v", err)
	}
	reply := w.post(t, w.conv, "reply", &root.ID)
	if err := outbound.Handle(ctx, messageCreated(t, reply.ID, w.conv, w.ws)); err != nil {
		t.Fatalf("reply Handle() = %v", err)
	}
	nested := w.post(t, w.conv, "nested", &reply.ID)
	if err := outbound.Handle(ctx, messageCreated(t, nested.ID, w.conv, w.ws)); err != nil {
		t.Fatalf("nested reply Handle() = %v", err)
	}

	if len(slack.threadTS) != 3 {
		t.Fatalf("posts = %d, want 3", len(slack.threadTS))
	}
	if slack.threadTS[0] != "" {
		t.Errorf("root thread_ts = %q, want top-level", slack.threadTS[0])
	}
	for i, got := range slack.threadTS[1:] {
		if got != "1700000000.000200" {
			t.Errorf("reply %d thread_ts = %q, want the root's ts", i+1, got)
		}
	}

	t.Run("a reply to a root in another conversation is refused by the messages service", func(t *testing.T) {
		_, _, err := w.msgs.Post(ctx, auth.Principal{Kind: auth.KindUser, ID: w.owner}, w.otherConv, messages.PostInput{
			IdempotencyKey: "foreign", ParentID: &root.ID, Type: messages.TypeText, Content: "x", Metadata: json.RawMessage(`{}`),
		})
		if refusal, ok := errs.As(err); !ok || refusal.Kind != errs.KindInvalid {
			t.Fatalf("Post = %v, want an invalid refusal", err)
		}
	})

	t.Run("an inbound reply with a mapped thread_ts lands under the root", func(t *testing.T) {
		inboundStore := integrations.NewPostgresProcessorStore(pool)
		processor := integrations.NewInboundProcessor(inboundStore, w.msgs, nil)
		userMapping := store.New(pool)
		if _, err := userMapping.InsertIntegrationMapping(ctx, store.InsertIntegrationMappingParams{
			IntegrationID: w.integ, WorkspaceID: w.ws, Kind: "user", ExternalID: "U1", UserID: &w.owner, CreatedBy: w.owner,
		}); err != nil {
			t.Fatal(err)
		}
		// The root's ts is the one Slack gave the outbound post.
		id := insertSlackEvent(t, pool, w, map[string]any{"type": "message", "user": "U1", "channel": "C1", "text": "from slack", "ts": "1700000000.000900", "thread_ts": "1700000000.000200"})
		if err := processor.Handle(ctx, inboundDelivery(t, id)); err != nil {
			t.Fatalf("Handle() = %v", err)
		}
		var parent *uuid.UUID
		if err := pool.QueryRow(ctx, `SELECT parent_id FROM messages WHERE conversation_id = $1 AND content = 'from slack'`, w.conv).Scan(&parent); err != nil {
			t.Fatal(err)
		}
		if parent == nil || *parent != root.ID {
			t.Fatalf("inbound reply parent = %v, want root %s", parent, root.ID)
		}
	})
}

func insertSlackEvent(t *testing.T, pool *pgxpool.Pool, w threadWorld, event map[string]any) uuid.UUID {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"team_id": "T1", "event_id": "Ev-" + uuid.NewString(), "event": event})
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New(pool).InsertInboundEvent(t.Context(), store.InsertInboundEventParams{
		Provider: "slack", ExternalEventID: "Ev-" + uuid.NewString(), WorkspaceID: w.ws, IntegrationID: w.integ,
		EventType: "message", Payload: payload,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}
