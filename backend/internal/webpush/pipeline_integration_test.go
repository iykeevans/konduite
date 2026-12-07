//go:build integration

package webpush_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/backend/internal/webpush"
	"github.com/iykeevans/konduite/packages/contracts"
)

func TestAMessageReachesTheOtherPersonsBrowser(t *testing.T) {
	pool := dbtest.New(t)
	ctx := t.Context()
	q := store.New(pool)
	alice, bob := uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	ws, conv, msg := uuid.New(), uuid.New(), uuid.New()
	exec(`INSERT INTO workspaces (id, name, slug, created_by) VALUES ($1, 'Acme', 'acme-push', $2)`, ws, alice)
	exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, 'owner'), ($1, $3, 'developer')`, ws, alice, bob)
	exec(`INSERT INTO conversations (id, workspace_id, title, created_by) VALUES ($1, $2, 'Launch', $3)`, conv, ws, alice)
	exec(`INSERT INTO conversation_participants (conversation_id, participant_type, participant_id) VALUES ($1, 'user', $2), ($1, 'user', $3)`, conv, alice, bob)
	exec(`INSERT INTO messages (id, conversation_id, sequence_number, sender_type, sender_id, idempotency_key, content) VALUES ($1, $2, 1, 'user', $3, 'k', 'ship it?')`, msg, conv, alice)

	repo := webpush.NewPostgresRepository(pool)
	if _, err := webpush.NewService(repo).Register(ctx, user(bob), webpush.Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/bob", P256dh: "key", Auth: "auth",
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := events.Enqueue(ctx, q, events.Event{
		Type: "message.created", Version: 1, WorkspaceID: ws, AggregateID: msg,
		Data: contracts.MessageCreated{
			MessageID: msg.String(), ConversationID: conv.String(), SequenceNumber: 1, MessageType: "text",
			Sender: contracts.MessageSender{Type: "user", ID: alice.String()},
		},
	}); err != nil {
		t.Fatal(err)
	}
	payload := func(eventType string) []byte {
		t.Helper()
		var raw []byte
		if err := pool.QueryRow(ctx, `SELECT payload FROM outbox_events WHERE event_type = $1`, eventType).Scan(&raw); err != nil {
			t.Fatalf("outbox %s: %v", eventType, err)
		}
		return raw
	}
	notifier := notifications.NewConsumer(pool, nil)
	created := nats.Delivery{Data: payload("message.created")}
	for range 2 {
		if err := notifier.Handle(ctx, created); err != nil {
			t.Fatal(err)
		}
	}

	var pushed []string
	sender := webpush.NewSender(repo, authz.NewWithProjects(authz.StoreMemberships(q)),
		func(_ context.Context, s webpush.Subscription, body []byte) (webpush.Result, error) {
			var p struct{ Title, Body string }
			if err := json.Unmarshal(body, &p); err != nil {
				return webpush.Result{}, err
			}
			pushed = append(pushed, s.Endpoint+"|"+p.Title+"|"+p.Body)
			return webpush.Result{Status: 410}, nil
		}, nil)
	// The scan above fails the test unless the redelivered event left exactly
	// one notification.created behind.
	if err := sender.Handle(ctx, nats.Delivery{Data: payload("notification.created")}); err != nil {
		t.Fatal(err)
	}

	want := "https://fcm.googleapis.com/fcm/send/bob|New message in Launch|ship it?"
	if len(pushed) != 1 || pushed[0] != want {
		t.Fatalf("pushed = %q, want %q", pushed, want)
	}
	if subs, err := repo.Subscriptions(ctx, bob); err != nil || len(subs) != 0 {
		t.Errorf("a gone subscription was kept: %v %v", subs, err)
	}
}
