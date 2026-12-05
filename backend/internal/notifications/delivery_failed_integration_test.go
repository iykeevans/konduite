//go:build integration

package notifications_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/notifications"
	"github.com/iykeevans/konduite/backend/internal/platform/db"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

func (w *world) deliveryFailedPayload(message uuid.UUID) []byte {
	w.t.Helper()
	var id uuid.UUID
	err := db.WithTx(w.t.Context(), w.pool, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = events.Enqueue(ctx, store.New(tx), events.Event{
			Type: "message.delivery_failed", Version: 1, WorkspaceID: w.workspace, AggregateID: message,
			Data: contracts.MessageDeliveryFailed{
				DeliveryID: uuid.NewString(), MessageID: message.String(), ConversationID: w.conversation.String(),
				RuntimeID: uuid.NewString(), RecipientType: contracts.MessageDeliveryFailedRecipientTypeAgent,
				RecipientID: uuid.NewString(), Reason: contracts.MessageDeliveryFailedReasonMaxAttempts, Attempts: 5,
			},
		})
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	var payload []byte
	if err := w.pool.QueryRow(w.t.Context(), `SELECT payload FROM outbox_events WHERE id = $1`, id).Scan(&payload); err != nil {
		w.t.Fatal(err)
	}
	return payload
}

func TestDeliveryFailedNotifiesTheSenderOnceAndOnlyTheSender(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)

	tests := []struct {
		name   string
		kind   conversations.ParticipantKind
		sender uuid.UUID
		want   uuid.UUID
	}{
		{"user sender is told directly", conversations.KindUser, w.bob, w.bob},
		{"agent sender reaches its runtime's owner", conversations.KindAgent, w.agent, w.alice},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, _ := w.send(tt.kind, tt.sender)
			payload := w.deliveryFailedPayload(msg)
			for i := range 2 {
				if err := c.Handle(t.Context(), nats.Delivery{Data: payload, Attempt: i + 1}); err != nil {
					t.Fatalf("Handle #%d = %v", i+1, err)
				}
			}
			var got []notifications.Notification
			for _, n := range w.rowsFor(tt.want) {
				if n.EventType == "message.delivery_failed" && n.ResourceID == msg {
					got = append(got, n)
				}
			}
			if len(got) != 1 || got[0].Kind != notifications.KindDeliveryFailed || got[0].ResourceType != "message" {
				t.Fatalf("notifications for %s = %+v, want one delivery_failed on the message", tt.want, got)
			}
			for _, other := range []uuid.UUID{w.bob, w.carol, w.alice} {
				if other == tt.want {
					continue
				}
				for _, n := range w.rowsFor(other) {
					if n.EventType == "message.delivery_failed" && n.ResourceID == msg {
						t.Fatalf("user %s was notified: %+v", other, n)
					}
				}
			}
		})
	}
}

func TestDeliveryFailedForAMissingMessageIsPermanent(t *testing.T) {
	w := setupWorld(t)
	c := notifications.NewConsumer(w.pool, nil)
	err := c.Handle(t.Context(), nats.Delivery{Data: w.deliveryFailedPayload(uuid.New())})
	if err == nil || !nats.IsPermanent(err) {
		t.Fatalf("Handle = %v, want a permanent error", err)
	}
}
