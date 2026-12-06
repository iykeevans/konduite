package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

const (
	inboundDurable   = "slack-inbound"
	inboundEventType = "integration.event_received"
	// OriginEventType is the Slack message metadata event type Konduite sets on
	// every message it posts to Slack. Slack returns it on the echo, which
	// catches a post made with a user token that has no bot_id.
	OriginEventType = "konduite_origin"
)

// InboundRecord is a stored provider event as the processor reads it.
type InboundRecord struct {
	ID            uuid.UUID
	WorkspaceID   uuid.UUID
	IntegrationID uuid.UUID
	EventType     string
	Payload       []byte
	Processed     bool
	// IntegrationRevoked is set when the integration's token was revoked.
	IntegrationRevoked bool
}

// ChannelMapping is the conversation a provider channel feeds and how.
type ChannelMapping struct {
	ConversationID uuid.UUID
	Mode           Mode
}

// ProcessorStore is what the inbound processor reads and writes.
type ProcessorStore interface {
	// InboundEvent returns the stored event, or ErrNotFound.
	InboundEvent(ctx context.Context, id uuid.UUID) (InboundRecord, error)
	// ChannelMapping returns the mapping of a provider channel, or ErrNotFound.
	ChannelMapping(ctx context.Context, integrationID uuid.UUID, channelID string) (ChannelMapping, error)
	// UserMapping returns the workspace member a provider user is linked to,
	// or ErrNotFound.
	UserMapping(ctx context.Context, integrationID uuid.UUID, userID string) (uuid.UUID, error)
	// BotUserID returns the Slack user id of the app's bot for an integration.
	BotUserID(ctx context.Context, integrationID uuid.UUID) (string, error)
	// OwnPost reports whether Konduite itself posted the message at ts into
	// channelID, from the outbound delivery record.
	OwnPost(ctx context.Context, integrationID uuid.UUID, channelID, ts string) (bool, error)
	// ThreadRoot returns the message of the thread root with ts threadTS in
	// channelID, when that message is in conversationID, or ErrNotFound.
	ThreadRoot(ctx context.Context, integrationID, conversationID uuid.UUID, channelID, threadTS string) (uuid.UUID, error)
	// RecordThreadRoot maps the ts of a top-level Slack message to the message
	// posted for it. A ts that is already mapped keeps its first message.
	RecordThreadRoot(ctx context.Context, integrationID, workspaceID uuid.UUID, channelID, ts string, messageID uuid.UUID) error
	// MarkProcessed records that the event needs no further work.
	MarkProcessed(ctx context.Context, id uuid.UUID) error
	// RecordHealth applies change to the integration's health in its own
	// transaction.
	RecordHealth(ctx context.Context, integrationID uuid.UUID, change func(*Health)) error
}

// Poster posts a message as a user with the Slack trust origin.
// *messages.Service satisfies it.
type Poster interface {
	PostFromSlack(ctx context.Context, p auth.Principal, conversationID uuid.UUID, in messages.PostInput) (messages.Message, bool, error)
}

// InboundProcessor turns a stored Slack message into a platform message. It
// posts as the workspace member the sender is linked to, so the message
// service's own authorization decides whether it lands. Slack content grants
// nothing.
type InboundProcessor struct {
	store  ProcessorStore
	poster Poster
	logger *slog.Logger
	echoes metric.Int64Counter
}

// NewInboundProcessor returns a processor reading from store and posting
// through poster. A nil logger uses slog.Default().
func NewInboundProcessor(store ProcessorStore, poster Poster, logger *slog.Logger) *InboundProcessor {
	if logger == nil {
		logger = slog.Default()
	}
	p := &InboundProcessor{store: store, poster: poster, logger: logger}
	return p.WithMeter(otel.Meter("github.com/iykeevans/konduite/backend/internal/integrations"))
}

// WithMeter registers slack_echo_skipped_total on m and returns p.
func (p *InboundProcessor) WithMeter(m metric.Meter) *InboundProcessor {
	p.echoes, _ = m.Int64Counter("slack_echo_skipped_total",
		metric.WithDescription("Slack events skipped as echoes of Konduite's own posts, by guard"))
	return p
}

func (p *InboundProcessor) echo(ctx context.Context, reason string) string {
	if p.echoes != nil {
		p.echoes.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
	}
	return "skipped:" + reason
}

// InboundConsumerSpec is the durable consumer that runs the processor.
func InboundConsumerSpec(logger *slog.Logger) nats.ConsumerSpec {
	return nats.ConsumerSpec{Durable: inboundDurable, FilterSubjects: []string{events.Subject(inboundEventType)}, Logger: logger}
}

// Handle processes one integration.event_received. It is a nats.Handler.
//
// Every event that reaches a decision is marked processed, whether it was
// forwarded or skipped, so a redelivery does nothing. A message is posted
// with the inbound event id as its idempotency key, so a retry after a failed
// mark returns the original message. Transient failures return an error and
// retry. A malformed delivery or a missing row is permanent.
func (p *InboundProcessor) Handle(ctx context.Context, d nats.Delivery) error {
	env, err := validate.Event(d.Data)
	if err != nil {
		return nats.Permanent(err)
	}
	var data contracts.IntegrationEventReceived
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nats.Permanent(fmt.Errorf("event data: %w", err))
	}
	id, err := uuid.Parse(data.InboundEventID)
	if err != nil {
		return nats.Permanent(fmt.Errorf("inbound event id: %w", err))
	}
	rec, err := p.store.InboundEvent(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nats.Permanent(fmt.Errorf("inbound event %s not found", id))
	}
	if err != nil {
		return err
	}
	if rec.Processed {
		return nil
	}
	if rec.IntegrationRevoked {
		if err := p.store.MarkProcessed(ctx, rec.ID); err != nil {
			return err
		}
		p.logger.InfoContext(ctx, "slack inbound dropped", "inbound_event_id", rec.ID, "integration_id", rec.IntegrationID, "outcome", "skipped:revoked")
		return nil
	}

	outcome, err := p.process(ctx, rec)
	if err != nil {
		p.noteFailure(ctx, rec)
		return err
	}
	if err := p.store.RecordHealth(ctx, rec.IntegrationID, func(h *Health) { h.RecordSuccess() }); err != nil {
		return err
	}
	if err := p.store.MarkProcessed(ctx, rec.ID); err != nil {
		return err
	}
	p.logger.InfoContext(ctx, "slack inbound processed", "inbound_event_id", rec.ID, "integration_id", rec.IntegrationID, "outcome", outcome)
	return nil
}

// noteFailure records a failed attempt in the integration's health. The
// attempt's own error is what the consumer acts on, so a failure to record
// it is logged and not returned.
func (p *InboundProcessor) noteFailure(ctx context.Context, rec InboundRecord) {
	at := time.Now().UTC()
	err := p.store.RecordHealth(ctx, rec.IntegrationID, func(h *Health) { h.RecordFailure(at, ErrCodePostFailed) })
	if err != nil {
		p.logger.WarnContext(ctx, "slack integration health not recorded", "integration_id", rec.IntegrationID, "err", err)
	}
}

// process decides what one stored event becomes and returns the outcome for
// the log. Only a transient failure is an error.
func (p *InboundProcessor) process(ctx context.Context, rec InboundRecord) (string, error) {
	var payload slackPayload
	if err := json.Unmarshal(rec.Payload, &payload); err != nil {
		return "skipped:unreadable", nil
	}
	e := payload.Event
	if reason := skipReason(e); reason != "" {
		if reason == "bot_or_subtype" || reason == "konduite_origin" {
			return p.echo(ctx, reason), nil
		}
		return "skipped:" + reason, nil
	}
	if e.TS != "" {
		own, err := p.store.OwnPost(ctx, rec.IntegrationID, e.Channel, e.TS)
		if err != nil {
			return "", err
		}
		if own {
			return p.echo(ctx, "own_post"), nil
		}
	}
	botUserID, err := p.store.BotUserID(ctx, rec.IntegrationID)
	if err != nil {
		return "", err
	}
	if botUserID != "" && e.User == botUserID {
		return p.echo(ctx, "bot_user"), nil
	}
	ch, err := p.store.ChannelMapping(ctx, rec.IntegrationID, e.Channel)
	if errors.Is(err, ErrNotFound) {
		return "skipped:unmapped_channel", nil
	}
	if err != nil {
		return "", err
	}
	if ch.Mode == ModeTrigger && !triggers(e.Text) {
		return "skipped:not_triggered", nil
	}
	userID, err := p.store.UserMapping(ctx, rec.IntegrationID, e.User)
	if errors.Is(err, ErrNotFound) {
		return "skipped:unmapped_user", nil
	}
	if err != nil {
		return "", err
	}

	meta, err := json.Marshal(inboundMetadata{
		Source:    "slack",
		Untrusted: true,
		Slack:     slackOrigin{ChannelID: e.Channel, UserID: e.User, TS: e.TS, ThreadTS: e.ThreadTS},
	})
	if err != nil {
		return "", err
	}
	// A reply goes under its root when the root is known in this conversation.
	// An unknown root is posted top-level rather than dropped.
	isReply := e.ThreadTS != "" && e.ThreadTS != e.TS
	var parentID *uuid.UUID
	outcome := "forwarded"
	if isReply {
		root, err := p.store.ThreadRoot(ctx, rec.IntegrationID, ch.ConversationID, e.Channel, e.ThreadTS)
		switch {
		case err == nil:
			parentID = &root
		case errors.Is(err, ErrNotFound):
			outcome = "forwarded:unthreaded"
		default:
			return "", err
		}
	}

	msg, _, err := p.poster.PostFromSlack(ctx, auth.Principal{Kind: auth.KindUser, ID: userID}, ch.ConversationID, messages.PostInput{
		IdempotencyKey: "slack:" + rec.ID.String(),
		ParentID:       parentID,
		Type:           messages.TypeText,
		Content:        e.Text,
		Metadata:       meta,
	})
	if refusal, ok := errs.As(err); ok {
		switch refusal.Kind {
		case errs.KindNotFound, errs.KindForbidden, errs.KindInvalid:
			return "skipped:" + string(refusal.Kind), nil
		}
	}
	if err != nil {
		return "", err
	}
	if !isReply {
		if err := p.store.RecordThreadRoot(ctx, rec.IntegrationID, rec.WorkspaceID, e.Channel, e.TS, msg.ID); err != nil {
			return "", err
		}
	}
	return outcome, nil
}

// skipReason returns why a Slack event must not become a message, or "" when
// it may. Bot and subtype events are dropped so the platform never echoes its
// own posts back into a channel.
func skipReason(e slackEvent) string {
	switch {
	case e.Type != "message":
		return "not_message"
	case e.Subtype != "" || e.BotID != "":
		return "bot_or_subtype"
	case e.Metadata != nil && e.Metadata.EventType == OriginEventType:
		return "konduite_origin"
	case e.User == "" || e.Channel == "" || strings.TrimSpace(e.Text) == "":
		return "incomplete"
	}
	return ""
}

// triggers reports whether a trigger-mode channel should forward text: a
// slash command or a user mention. It does not check which user is mentioned,
// so a mention of anyone counts.
func triggers(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "/") || strings.Contains(t, "<@")
}

type slackPayload struct {
	Event slackEvent `json:"event"`
}

type slackEvent struct {
	Type     string              `json:"type"`
	Subtype  string              `json:"subtype"`
	BotID    string              `json:"bot_id"`
	User     string              `json:"user"`
	Channel  string              `json:"channel"`
	Text     string              `json:"text"`
	TS       string              `json:"ts"`
	ThreadTS string              `json:"thread_ts"`
	Metadata *slackEventMetadata `json:"metadata"`
}

type slackEventMetadata struct {
	EventType string `json:"event_type"`
}

// IsSlackOrigin reports whether a message's metadata says it came from Slack,
// so an outbound mirror must not post it back. Metadata is writable through
// the messages API, so a forged marker only suppresses a mirror, never grants
// anything. Unreadable metadata also counts as Slack-origin: the failure mode
// is a message not mirrored, never a loop.
func IsSlackOrigin(metadata json.RawMessage) bool {
	if len(metadata) == 0 {
		return false
	}
	var m struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal(metadata, &m); err != nil {
		return true
	}
	return m.Source == "slack"
}

// inboundMetadata marks a forwarded message as Slack-origin and untrusted.
// Slack ids are not secrets; the token never reaches the payload at all.
type inboundMetadata struct {
	Source    string      `json:"source"`
	Untrusted bool        `json:"untrusted"`
	Slack     slackOrigin `json:"slack"`
}

type slackOrigin struct {
	ChannelID string `json:"channel_id"`
	UserID    string `json:"user_id"`
	TS        string `json:"ts"`
	ThreadTS  string `json:"thread_ts,omitempty"`
}

type postgresProcessorStore struct {
	pool *pgxpool.Pool
}

// NewPostgresProcessorStore returns a ProcessorStore backed by Postgres.
func NewPostgresProcessorStore(pool *pgxpool.Pool) ProcessorStore {
	return postgresProcessorStore{pool: pool}
}

func (s postgresProcessorStore) InboundEvent(ctx context.Context, id uuid.UUID) (InboundRecord, error) {
	row, err := store.New(s.pool).GetInboundEvent(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return InboundRecord{}, ErrNotFound
	}
	if err != nil {
		return InboundRecord{}, err
	}
	return InboundRecord{
		ID: row.ID, WorkspaceID: row.WorkspaceID, IntegrationID: row.IntegrationID,
		EventType: row.EventType, Payload: row.Payload, Processed: row.ProcessedAt != nil,
		IntegrationRevoked: row.IntegrationRevoked,
	}, nil
}

func (s postgresProcessorStore) ChannelMapping(ctx context.Context, integrationID uuid.UUID, channelID string) (ChannelMapping, error) {
	row, err := s.mapping(ctx, integrationID, KindChannel, channelID)
	if err != nil {
		return ChannelMapping{}, err
	}
	if row.ConversationID == nil || row.Mode == nil {
		return ChannelMapping{}, errors.New("integrations: channel mapping without conversation or mode")
	}
	return ChannelMapping{ConversationID: *row.ConversationID, Mode: Mode(*row.Mode)}, nil
}

func (s postgresProcessorStore) UserMapping(ctx context.Context, integrationID uuid.UUID, userID string) (uuid.UUID, error) {
	row, err := s.mapping(ctx, integrationID, KindUser, userID)
	if err != nil {
		return uuid.Nil, err
	}
	if row.UserID == nil {
		return uuid.Nil, errors.New("integrations: user mapping without user")
	}
	return *row.UserID, nil
}

func (s postgresProcessorStore) mapping(ctx context.Context, integrationID uuid.UUID, kind MappingKind, externalID string) (store.GetMappingByExternalIDRow, error) {
	row, err := store.New(s.pool).GetMappingByExternalID(ctx, store.GetMappingByExternalIDParams{
		IntegrationID: integrationID, Kind: string(kind), ExternalID: externalID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, ErrNotFound
	}
	return row, err
}

func (s postgresProcessorStore) RecordHealth(ctx context.Context, integrationID uuid.UUID, change func(*Health)) error {
	return recordHealth(ctx, s.pool, integrationID, change)
}

func (s postgresProcessorStore) BotUserID(ctx context.Context, integrationID uuid.UUID) (string, error) {
	row, err := store.New(s.pool).GetIntegration(ctx, integrationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return row.BotUserID, nil
}

func (s postgresProcessorStore) OwnPost(ctx context.Context, integrationID uuid.UUID, channelID, ts string) (bool, error) {
	return store.New(s.pool).ExistsOwnSlackPost(ctx, store.ExistsOwnSlackPostParams{
		IntegrationID: integrationID, Ts: &ts, ChannelID: channelID,
	})
}

func (s postgresProcessorStore) ThreadRoot(ctx context.Context, integrationID, conversationID uuid.UUID, channelID, threadTS string) (uuid.UUID, error) {
	id, err := store.New(s.pool).GetSlackThreadRootInConversation(ctx, store.GetSlackThreadRootInConversationParams{
		IntegrationID: integrationID, ChannelID: channelID, ThreadTs: threadTS, ConversationID: conversationID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return id, err
}

func (s postgresProcessorStore) RecordThreadRoot(ctx context.Context, integrationID, workspaceID uuid.UUID, channelID, ts string, messageID uuid.UUID) error {
	_, err := store.New(s.pool).InsertSlackThreadRoot(ctx, store.InsertSlackThreadRootParams{
		IntegrationID: integrationID, WorkspaceID: workspaceID, ChannelID: channelID, ThreadTs: ts, MessageID: messageID,
	})
	return err
}

func (s postgresProcessorStore) MarkProcessed(ctx context.Context, id uuid.UUID) error {
	_, err := store.New(s.pool).MarkInboundEventProcessed(ctx, id)
	return err
}
