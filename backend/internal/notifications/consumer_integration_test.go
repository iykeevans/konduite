//go:build integration

package notifications_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type world struct {
	t            *testing.T
	pool         *pgxpool.Pool
	workspace    uuid.UUID
	conversation uuid.UUID
	alice, bob   uuid.UUID
	carol        uuid.UUID
	agent        uuid.UUID
}

func setupWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, pool: dbtest.New(t), alice: uuid.New(), bob: uuid.New(), carol: uuid.New()}
	w.scan(`INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		[]any{"acme-" + uuid.NewString()[:8], w.alice}, &w.workspace)
	var runtime uuid.UUID
	w.scan(`INSERT INTO agent_runtime_instances (workspace_id, owner_id, name) VALUES ($1, $2, 'laptop') RETURNING id`,
		[]any{w.workspace, w.alice}, &runtime)
	w.scan(`INSERT INTO agents (workspace_id, runtime_id, provider, name) VALUES ($1, $2, 'claude_code', 'a') RETURNING id`,
		[]any{w.workspace, runtime}, &w.agent)
	w.scan(`INSERT INTO conversations (workspace_id, created_by) VALUES ($1, $2) RETURNING id`,
		[]any{w.workspace, w.alice}, &w.conversation)
	for kind, id := range map[conversations.ParticipantKind]uuid.UUID{
		conversations.KindUser: w.alice, conversations.KindAgent: w.agent,
	} {
		w.join(kind, id)
	}
	w.join(conversations.KindUser, w.bob)
	w.join(conversations.KindUser, w.carol)
	return w
}

func (w *world) scan(sql string, args []any, dest *uuid.UUID) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), sql, args...).Scan(dest); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) join(kind conversations.ParticipantKind, id uuid.UUID) {
	w.t.Helper()
	if _, err := w.pool.Exec(w.t.Context(),
		`INSERT INTO conversation_participants (conversation_id, participant_type, participant_id) VALUES ($1, $2, $3)`,
		w.conversation, kind, id); err != nil {
		w.t.Fatal(err)
	}
}

// send stores a message and its message.created event the way MSG-003 does
// and returns the message id and the event payload.
func (w *world) send(kind conversations.ParticipantKind, sender uuid.UUID) (uuid.UUID, []byte) {
	w.t.Helper()
	var (
		m       messages.Message
		eventID uuid.UUID
	)
	err := db.WithTx(w.t.Context(), w.pool, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		m, _, err = messages.AppendTx(ctx, tx, messages.NewMessage{
			ConversationID: w.conversation,
			Sender:         messages.Sender{Kind: kind, ID: sender},
			IdempotencyKey: uuid.NewString(),
			Type:           messages.TypeText,
			Content:        "hello",
		})
		if err != nil {
			return err
		}
		eventID, err = events.Enqueue(ctx, store.New(tx), messages.CreatedEvent(m, w.workspace, nil))
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	var payload []byte
	if err := w.pool.QueryRow(w.t.Context(), `SELECT payload FROM outbox_events WHERE id = $1`, eventID).Scan(&payload); err != nil {
		w.t.Fatal(err)
	}
	return m.ID, payload
}

func (w *world) rowsFor(user uuid.UUID) []notifications.Notification {
	w.t.Helper()
	rows, err := notifications.NewPostgresRepository(w.pool).List(w.t.Context(), notifications.ListFilter{
		UserID: user, WorkspaceID: w.workspace, Limit: 50,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return rows
}

func TestMessageCreatedNotifiesEveryOtherUserOnce(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	msg, payload := w.send(conversations.KindUser, w.alice)

	for i := range 2 {
		if err := c.Handle(t.Context(), nats.Delivery{Data: payload, Attempt: i + 1}); err != nil {
			t.Fatalf("Handle #%d = %v", i+1, err)
		}
	}

	if got := w.rowsFor(w.alice); len(got) != 0 {
		t.Fatalf("the sender was notified: %+v", got)
	}
	for _, user := range []uuid.UUID{w.bob, w.carol} {
		got := w.rowsFor(user)
		if len(got) != 1 {
			t.Fatalf("user %s has %d notifications, want 1 after a redelivery", user, len(got))
		}
		n := got[0]
		if n.Kind != notifications.KindMessage || n.EventType != "message.created" || n.ResourceType != "message" ||
			n.ResourceID != msg || n.WorkspaceID != w.workspace || n.ReadAt != nil {
			t.Fatalf("notification = %+v", n)
		}
	}
}

func TestAgentMessagesNotifyUsersAndAMissingMessageIsPermanent(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	_, payload := w.send(conversations.KindAgent, w.agent)
	if err := c.Handle(t.Context(), nats.Delivery{Data: payload}); err != nil {
		t.Fatal(err)
	}
	for _, user := range []uuid.UUID{w.alice, w.bob, w.carol} {
		if got := w.rowsFor(user); len(got) != 1 {
			t.Fatalf("user %s has %d notifications, want 1", user, len(got))
		}
	}

	if _, err := w.pool.Exec(t.Context(), `DELETE FROM conversations WHERE id = $1`, w.conversation); err != nil {
		t.Fatal(err)
	}
	if err := c.Handle(t.Context(), nats.Delivery{Data: payload}); !nats.IsPermanent(err) {
		t.Fatalf("err = %v, want permanent for a deleted message", err)
	}
}

func TestRepositoryScopesEveryCallToTheUser(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	_, payload := w.send(conversations.KindUser, w.alice)
	if err := c.Handle(t.Context(), nats.Delivery{Data: payload}); err != nil {
		t.Fatal(err)
	}
	repo := notifications.NewPostgresRepository(w.pool)
	bobs := w.rowsFor(w.bob)[0]

	if _, err := repo.Get(t.Context(), w.carol, bobs.ID); !errors.Is(err, notifications.ErrNotFound) {
		t.Fatalf("Get as another user = %v, want ErrNotFound", err)
	}
	if _, err := repo.MarkRead(t.Context(), w.carol, bobs.ID); !errors.Is(err, notifications.ErrNotFound) {
		t.Fatalf("MarkRead as another user = %v, want ErrNotFound", err)
	}
	first, err := repo.MarkRead(t.Context(), w.bob, bobs.ID)
	if err != nil || first.ReadAt == nil {
		t.Fatalf("MarkRead = %+v, %v", first, err)
	}
	again, err := repo.MarkRead(t.Context(), w.bob, bobs.ID)
	if err != nil || !again.ReadAt.Equal(*first.ReadAt) {
		t.Fatalf("second MarkRead = %+v, %v; want read_at kept", again, err)
	}

	n, err := repo.MarkAllRead(t.Context(), w.carol, w.workspace)
	if err != nil || n != 1 {
		t.Fatalf("MarkAllRead = %d, %v, want 1", n, err)
	}
	unread, err := repo.List(t.Context(), notifications.ListFilter{UserID: w.carol, WorkspaceID: w.workspace, UnreadOnly: true, Limit: 10})
	if err != nil || len(unread) != 0 {
		t.Fatalf("carol unread = %+v, %v", unread, err)
	}
}
