package webpush

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

const (
	durable      = "webpush"
	previewRunes = 120
	// A push about something old is noise, and without this limit switching
	// push on would send everything still in the stream.
	maxAge = time.Hour
)

// ErrNotFound means the notification no longer exists.
var ErrNotFound = errors.New("webpush: notification not found")

// Notification is what a push is built from. ConversationID is uuid.Nil for a
// notification that is not about a message.
type Notification struct {
	WorkspaceID    uuid.UUID
	UserID         uuid.UUID
	ProjectID      uuid.UUID
	ConversationID uuid.UUID
	Title          string
	Content        string
	CreatedAt      time.Time
	ReadAt         *time.Time
}

// Outbox is what the Sender reads and prunes.
type Outbox interface {
	Notification(ctx context.Context, id uuid.UUID) (Notification, error)
	Subscriptions(ctx context.Context, userID uuid.UUID) ([]Subscription, error)
	Drop(ctx context.Context, id uuid.UUID) error
}

// Authorizer is authz.Authorizer's Can.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Result is a push service's answer.
type Result struct {
	Status     int
	RetryAfter time.Duration
}

// Push delivers an encrypted payload to one subscription.
type Push func(ctx context.Context, s Subscription, payload []byte) (Result, error)

// Sender pushes notifications.
type Sender struct {
	store  Outbox
	az     Authorizer
	push   Push
	logger *slog.Logger
}

// NewSender returns a Sender. A nil logger uses slog.Default().
func NewSender(store Outbox, az Authorizer, push Push, logger *slog.Logger) *Sender {
	if logger == nil {
		logger = slog.Default()
	}
	return &Sender{store: store, az: az, push: push, logger: logger}
}

// ConsumerSpec is the durable consumer Handle runs on.
func ConsumerSpec(logger *slog.Logger) nats.ConsumerSpec {
	return nats.ConsumerSpec{Durable: durable, FilterSubjects: []string{events.Subject("notification.created")}, Logger: logger}
}

// Handle is a nats.Handler for notification.created.
func (s *Sender) Handle(ctx context.Context, d nats.Delivery) error {
	env, err := validate.Event(d.Data)
	if err != nil {
		return nats.Permanent(err)
	}
	var ev contracts.NotificationCreated
	if err := json.Unmarshal(env.Data, &ev); err != nil {
		return nats.Permanent(fmt.Errorf("decode notification.created: %w", err))
	}
	id, err := uuid.Parse(ev.NotificationID)
	if err != nil {
		return nats.Permanent(fmt.Errorf("notification id: %w", err))
	}
	return s.Send(ctx, id)
}

// Send pushes one notification to each of its user's browsers. A redelivery
// pushes again; the payload's tag makes the browser replace, not repeat.
func (s *Sender) Send(ctx context.Context, id uuid.UUID) error {
	n, err := s.store.Notification(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.ConversationID == uuid.Nil || n.ReadAt != nil || time.Since(n.CreatedAt) > maxAge {
		return nil
	}
	// The preview is content, and access may have ended since the row was
	// written.
	err = s.az.Can(ctx, auth.Principal{Kind: auth.KindUser, ID: n.UserID}, authz.ActionViewConversation,
		authz.Conversation(n.ConversationID, n.WorkspaceID, n.ProjectID))
	if e, ok := errs.As(err); ok && (e.Kind == errs.KindNotFound || e.Kind == errs.KindForbidden) {
		return nil
	}
	if err != nil {
		return err
	}
	subs, err := s.store.Subscriptions(ctx, n.UserID)
	if err != nil || len(subs) == 0 {
		return err
	}
	title := "New message"
	if t := preview(n.Title); t != "" {
		title += " in " + t
	}
	payload, err := json.Marshal(map[string]string{
		"title": title,
		"body":  preview(n.Content),
		"url":   fmt.Sprintf("/workspaces/%s/conversations/%s", n.WorkspaceID, n.ConversationID),
		"tag":   id.String(),
	})
	if err != nil {
		return err
	}

	var retry error
	for _, sub := range subs {
		res, err := s.push(ctx, sub, payload)
		switch {
		case err != nil:
			// The error text can hold the endpoint, which must not be logged.
			retry = errors.New("webpush: push service unreachable")
		case res.Status == http.StatusNotFound || res.Status == http.StatusGone:
			if err := s.store.Drop(ctx, sub.ID); err != nil {
				return err
			}
		case res.Status == http.StatusTooManyRequests:
			retry = nats.RetryAfter(errors.New("webpush: rate limited"), max(res.RetryAfter, time.Second))
		case res.Status >= 500:
			retry = fmt.Errorf("webpush: push service answered %d", res.Status)
		case res.Status >= 300:
			s.logger.WarnContext(ctx, "web push refused", "subscription_id", sub.ID, "status", res.Status)
		}
	}
	return retry
}

func preview(s string) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > previewRunes {
		return string(r[:previewRunes-1]) + "…"
	}
	return s
}
