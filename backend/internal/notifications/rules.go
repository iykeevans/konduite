package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

// Notification kinds.
const (
	KindMessage = "message"
)

// Draft is a notification a rule wants written for one user. The consumer
// adds the workspace and event ids.
type Draft struct {
	UserID       uuid.UUID
	Kind         string
	ResourceType string
	ResourceID   uuid.UUID
}

// Rule turns one event into the notifications it causes.
//
// Resolve runs inside the consumer's transaction and so may be retried or
// replayed: it must read only, and a missing resource it can never find
// should return nats.Permanent. It returns ids, never content from the event
// or the resource.
type Rule struct {
	Resolve func(ctx context.Context, q *store.Queries, env contracts.Envelope) ([]Draft, error)
}

// rules is the registry of event type to notification rule. Adding a
// notification for another event is one entry here, plus its Resolve func;
// the consumer's subscription follows from the keys.
//
// Still to wire as their events land on main: execution status and
// failures, blockers (COL-003), decisions (COL-004), runtime
// disconnects (RT-005).
var rules = map[string]Rule{
	"message.created": {Resolve: resolveMessageCreated},
	"task.assigned":   {Resolve: resolveTaskAssigned},

	"message.delivery_failed":    {Resolve: resolveDeliveryFailed},
	"integration.health_changed": {Resolve: resolveIntegrationHealthChanged},
	"approval.requested":         {Resolve: resolveApprovalRequested},
}

func ruleSubjects() []string {
	subjects := make([]string, 0, len(rules))
	for eventType := range rules {
		subjects = append(subjects, events.Subject(eventType))
	}
	sort.Strings(subjects)
	return subjects
}

type participant struct {
	Kind conversations.ParticipantKind
	ID   uuid.UUID
}

// messageRecipients is every user in the conversation except the sender, in
// participant order.
func messageRecipients(senderKind conversations.ParticipantKind, senderID uuid.UUID, participants []participant) []uuid.UUID {
	var out []uuid.UUID
	for _, p := range participants {
		if p.Kind != conversations.KindUser || (p.Kind == senderKind && p.ID == senderID) {
			continue
		}
		out = append(out, p.ID)
	}
	return out
}

func resolveMessageCreated(ctx context.Context, q *store.Queries, env contracts.Envelope) ([]Draft, error) {
	var ev contracts.MessageCreated
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return nil, nats.Permanent(fmt.Errorf("decode message.created: %w", err))
	}
	messageID, err := uuid.Parse(ev.MessageID)
	if err != nil {
		return nil, nats.Permanent(fmt.Errorf("message id: %w", err))
	}
	m, err := q.GetMessageForRouting(ctx, messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nats.Permanent(fmt.Errorf("message %s not found", messageID))
	}
	if err != nil {
		return nil, fmt.Errorf("load message: %w", err)
	}
	rows, err := q.ListRoutingParticipants(ctx, store.ListRoutingParticipantsParams{
		WorkspaceID: m.WorkspaceID, ConversationID: m.ConversationID,
	})
	if err != nil {
		return nil, fmt.Errorf("list participants: %w", err)
	}
	participants := make([]participant, 0, len(rows))
	for _, row := range rows {
		participants = append(participants, participant{Kind: conversations.ParticipantKind(row.ParticipantType), ID: row.ParticipantID})
	}
	var drafts []Draft
	for _, id := range messageRecipients(conversations.ParticipantKind(m.SenderType), m.SenderID, participants) {
		drafts = append(drafts, Draft{UserID: id, Kind: KindMessage, ResourceType: "message", ResourceID: m.ID})
	}
	return drafts, nil
}
