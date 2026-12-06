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

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

const (
	outboundDurable   = "slack-outbound"
	outboundEventType = "message.created"
	outboundSource    = "slack"
	outboundPending   = "pending"
	outboundText      = "text"
	slackUnavailable  = "slack_unavailable"
	tokenUnreadable   = "token_unreadable"
	tokenRevoked      = "token_revoked"

	// outboundMaxDeliver is above the default 5 because each rate-limited
	// delivery counts toward it even though the row is not charged.
	outboundMaxDeliver = 10
)

// revokedSlackCodes mean the bot token is dead for good. They mark the
// integration revoked, not only the one message failed.
var revokedSlackCodes = map[string]bool{
	"token_revoked": true, "invalid_auth": true, "not_authed": true,
	"account_inactive": true, "token_expired": true,
}

// permanentSlackCodes are refusals a retry cannot fix: the channel is gone,
// the bot is not in it, the message is too long, or the token is dead. Any
// other Slack code is treated as transient, so it retries and then reaches
// the DLQ.
var permanentSlackCodes = map[string]bool{
	"channel_not_found": true, "not_in_channel": true, "is_archived": true,
	"msg_too_long": true, "no_text": true, "invalid_auth": true, "not_authed": true,
	"token_revoked": true, "token_expired": true, "account_inactive": true, "missing_scope": true,
}

// setupRefusalCodes are permanent refusals that point at the integration's
// setup, not at one message, so they degrade its health.
var setupRefusalCodes = map[string]bool{
	"channel_not_found": true, "not_in_channel": true, "is_archived": true, "missing_scope": true,
}

// OutboundMessage is a platform message as the outbound worker reads it.
type OutboundMessage struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	ParentID       *uuid.UUID
	Type           string
	Content        string
	Metadata       []byte
}

// Destination is one Slack channel a conversation is mirrored to.
type Destination struct {
	IntegrationID uuid.UUID
	WorkspaceID   uuid.UUID
	ChannelID     string
}

// OutboundRow is the delivery record for one destination and message.
type OutboundRow struct {
	ID     uuid.UUID
	Status string
}

// OutboundStore is what the outbound worker reads and writes.
type OutboundStore interface {
	// Message returns the message, or ErrNotFound.
	Message(ctx context.Context, id uuid.UUID) (OutboundMessage, error)
	// Destinations returns the Slack channels the conversation is mapped to.
	Destinations(ctx context.Context, conversationID uuid.UUID) ([]Destination, error)
	// Begin returns the delivery row for dest and messageID, creating it
	// pending when it does not exist yet.
	Begin(ctx context.Context, dest Destination, messageID uuid.UUID) (OutboundRow, error)
	// MarkSent records Slack's ts for a pending row and makes it final.
	MarkSent(ctx context.Context, id uuid.UUID, ts string) error
	// MarkFailed makes a pending row final with a Slack error code.
	MarkFailed(ctx context.Context, id uuid.UUID, code string) error
	// RecordAttempt counts a transient failure on a pending row.
	RecordAttempt(ctx context.Context, id uuid.UUID, code string) error
	// ThreadTS returns the Slack ts of the thread root messageID was posted
	// as for the integration, or ErrNotFound.
	ThreadTS(ctx context.Context, integrationID, messageID uuid.UUID) (string, error)
	// RecordThreadRoot maps the Slack ts of a top-level message posted to dest.
	RecordThreadRoot(ctx context.Context, dest Destination, messageID uuid.UUID, ts string) error
}

// ChatPoster posts text to a Slack channel as the bot. SlackClient satisfies it.
type ChatPoster interface {
	// PostMessage returns Slack's ts for the message. An empty threadTS posts
	// top-level; otherwise the message is a reply in that thread.
	// messageID is the platform message being mirrored; it goes into the
	// konduite_origin marker so the echo is recognised.
	PostMessage(ctx context.Context, token, channel, text, threadTS string, messageID uuid.UUID) (string, error)
}

// integrationSource reads an integration with its sealed token and records
// that Slack revoked it. Repository satisfies it.
type integrationSource interface {
	Get(ctx context.Context, id uuid.UUID) (Stored, error)
	MarkRevoked(ctx context.Context, id uuid.UUID) error
	MarkDegraded(ctx context.Context, id uuid.UUID, code string) error
}

// Outbound posts platform messages to the Slack channels their conversations
// are mapped to. Each (integration, message) is posted at most once: a row
// that is sent or failed is final, and a redelivery finds it.
type Outbound struct {
	store   OutboundStore
	tokens  integrationSource
	cipher  *Cipher
	poster  ChatPoster
	limiter *RateLimiter
	logger  *slog.Logger
}

// NewOutbound returns a worker that reads through store, decrypts tokens
// from tokens with cipher, and posts through poster. Slack throttling is
// tracked per workspace in a RateLimiter the worker owns. A nil logger uses
// slog.Default().
func NewOutbound(store OutboundStore, tokens integrationSource, cipher *Cipher, poster ChatPoster, logger *slog.Logger) *Outbound {
	if logger == nil {
		logger = slog.Default()
	}
	return &Outbound{store: store, tokens: tokens, cipher: cipher, poster: poster, limiter: NewRateLimiter(time.Now), logger: logger}
}

// OutboundConsumerSpec is the durable consumer that runs the outbound worker.
func OutboundConsumerSpec(logger *slog.Logger) nats.ConsumerSpec {
	return nats.ConsumerSpec{Durable: outboundDurable, FilterSubjects: []string{events.Subject(outboundEventType)}, MaxDeliver: outboundMaxDeliver, Logger: logger}
}

// Handle posts one message.created to every Slack channel its conversation
// is mapped to. It is a nats.Handler.
//
// Destinations are handled one by one, so a failure on one does not stop the
// others; a retry skips the ones already sent or failed. A transient failure
// returns an error and retries; when Slack throttled any of them the retry
// waits for the longest Retry-After instead of the usual backoff. When only
// permanent failures remain the event is permanent and goes to the DLQ, with
// the failed rows as the record.
func (o *Outbound) Handle(ctx context.Context, d nats.Delivery) error {
	env, err := validate.Event(d.Data)
	if err != nil {
		return nats.Permanent(err)
	}
	var data contracts.MessageCreated
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nats.Permanent(fmt.Errorf("event data: %w", err))
	}
	id, err := uuid.Parse(data.MessageID)
	if err != nil {
		return nats.Permanent(fmt.Errorf("message id: %w", err))
	}
	msg, err := o.store.Message(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return nats.Permanent(fmt.Errorf("message %s not found", id))
	}
	if err != nil {
		return err
	}
	if reason := outboundSkip(msg); reason != "" {
		o.logger.DebugContext(ctx, "slack outbound skipped", "message_id", msg.ID, "reason", reason)
		return nil
	}
	dests, err := o.store.Destinations(ctx, msg.ConversationID)
	if err != nil {
		return err
	}
	var transient, permanent []error
	for _, dest := range dests {
		switch err := o.send(ctx, dest, msg); {
		case err == nil:
		case nats.IsPermanent(err):
			permanent = append(permanent, err)
		default:
			transient = append(transient, err)
		}
	}
	if len(transient) > 0 {
		err := errors.Join(transient...)
		var wait time.Duration
		for _, e := range transient {
			var rl *RateLimitedError
			if errors.As(e, &rl) {
				wait = max(wait, rl.RetryAfter)
			}
		}
		if wait > 0 {
			return nats.RetryAfter(err, wait)
		}
		return err
	}
	if len(permanent) > 0 {
		return nats.Permanent(errors.Join(permanent...))
	}
	return nil
}

// send posts msg to one destination unless its row is already final. The
// token is opened here and never logged or stored.
func (o *Outbound) send(ctx context.Context, dest Destination, msg OutboundMessage) error {
	row, err := o.store.Begin(ctx, dest, msg.ID)
	if err != nil {
		return err
	}
	if row.Status != outboundPending {
		return nil
	}
	stored, err := o.tokens.Get(ctx, dest.IntegrationID)
	if errors.Is(err, ErrNotFound) {
		return nats.Permanent(fmt.Errorf("integration %s not found", dest.IntegrationID))
	}
	if err != nil {
		return err
	}
	if stored.Health == HealthRevoked {
		if mErr := o.store.MarkFailed(ctx, row.ID, tokenRevoked); mErr != nil {
			return mErr
		}
		return nats.Permanent(ErrTokenRevoked)
	}
	// A throttled workspace is not contacted and the row is not charged an
	// attempt: the message waits for the window and is sent then.
	if wait := o.limiter.Remaining(dest.WorkspaceID); wait > 0 {
		return &RateLimitedError{RetryAfter: wait}
	}
	token, err := o.cipher.Open(stored.TokenCiphertext, tokenContext(stored.WorkspaceID, stored.ExternalID))
	if err != nil {
		if mErr := o.store.MarkFailed(ctx, row.ID, tokenUnreadable); mErr != nil {
			return mErr
		}
		return nats.Permanent(errors.New("integration token unreadable"))
	}

	threadTS, err := o.replyThread(ctx, dest, msg)
	if err != nil {
		return err
	}
	ts, err := o.poster.PostMessage(ctx, string(token), dest.ChannelID, slackText(msg.Content), threadTS, msg.ID)
	if err != nil {
		var rl *RateLimitedError
		if errors.As(err, &rl) {
			o.limiter.Block(dest.WorkspaceID, rl.RetryAfter)
			o.logger.WarnContext(ctx, "slack outbound rate limited", "message_id", msg.ID, "integration_id", dest.IntegrationID, "retry_after", rl.RetryAfter)
			return err
		}
		var apiErr *SlackAPIError
		if errors.As(err, &apiErr) && revokedSlackCodes[apiErr.Code] {
			if mErr := o.tokens.MarkRevoked(ctx, dest.IntegrationID); mErr != nil {
				return mErr
			}
			if mErr := o.store.MarkFailed(ctx, row.ID, apiErr.Code); mErr != nil {
				return mErr
			}
			o.logger.WarnContext(ctx, "slack rejected the bot token; integration marked revoked", "integration_id", dest.IntegrationID, "code", apiErr.Code)
			return nats.Permanent(ErrTokenRevoked)
		}
		if errors.As(err, &apiErr) && permanentSlackCodes[apiErr.Code] {
			if mErr := o.store.MarkFailed(ctx, row.ID, apiErr.Code); mErr != nil {
				return mErr
			}
			if setupRefusalCodes[apiErr.Code] {
				if mErr := o.tokens.MarkDegraded(ctx, dest.IntegrationID, ErrCodeSendRefused); mErr != nil {
					return mErr
				}
			}
			o.logger.WarnContext(ctx, "slack outbound refused", "message_id", msg.ID, "integration_id", dest.IntegrationID, "code", apiErr.Code)
			return nats.Permanent(err)
		}
		code := slackUnavailable
		if apiErr != nil {
			code = apiErr.Code
		}
		if mErr := o.store.RecordAttempt(ctx, row.ID, code); mErr != nil {
			return mErr
		}
		return err
	}
	// A top-level post is the root of its thread, so its ts is recorded for
	// later replies from Slack and from the platform.
	if msg.ParentID == nil {
		if err := o.store.RecordThreadRoot(ctx, dest, msg.ID, ts); err != nil {
			return err
		}
	}
	if err := o.store.MarkSent(ctx, row.ID, ts); err != nil {
		return err
	}
	o.logger.InfoContext(ctx, "slack outbound sent", "message_id", msg.ID, "integration_id", dest.IntegrationID)
	return nil
}

// maxThreadDepth bounds the walk from a reply to its root. Replies are created
// after their parents, so the chain is finite; the bound is a guard against a
// corrupt chain, not an expected depth.
const maxThreadDepth = 32

// replyThread returns the Slack thread_ts for msg: the ts of the root of its
// parent's thread, or "" to post top-level. A parent that is unknown or whose
// root was never mapped for this integration posts top-level and is logged,
// so a reply is never dropped for a missing thread.
func (o *Outbound) replyThread(ctx context.Context, dest Destination, msg OutboundMessage) (string, error) {
	if msg.ParentID == nil {
		return "", nil
	}
	root := *msg.ParentID
	for range maxThreadDepth {
		parent, err := o.store.Message(ctx, root)
		if errors.Is(err, ErrNotFound) {
			o.logger.InfoContext(ctx, "slack outbound thread root not found", "message_id", msg.ID, "integration_id", dest.IntegrationID)
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if parent.ParentID == nil {
			ts, err := o.store.ThreadTS(ctx, dest.IntegrationID, parent.ID)
			if errors.Is(err, ErrNotFound) {
				o.logger.InfoContext(ctx, "slack outbound thread root unmapped", "message_id", msg.ID, "integration_id", dest.IntegrationID)
				return "", nil
			}
			return ts, err
		}
		root = *parent.ParentID
	}
	o.logger.WarnContext(ctx, "slack outbound thread chain too deep", "message_id", msg.ID, "integration_id", dest.IntegrationID)
	return "", nil
}

// outboundSkip returns why a message must not go to Slack, or "" when it may.
// Slack-origin messages are skipped so an inbound post is not echoed back.
// Only text is mirrored; system and task messages stay on the platform.
func outboundSkip(m OutboundMessage) string {
	if m.Type != outboundText {
		return "not_text"
	}
	var meta struct {
		Source string `json:"source"`
	}
	if err := json.Unmarshal(m.Metadata, &meta); err != nil {
		return "unreadable_metadata"
	}
	if meta.Source == outboundSource {
		return "slack_origin"
	}
	return ""
}

// slackText escapes the three characters Slack parses as markup, so platform
// text cannot ping a channel or inject a link.
func slackText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

type postgresOutboundStore struct {
	pool *pgxpool.Pool
}

// NewPostgresOutboundStore returns an OutboundStore backed by Postgres.
func NewPostgresOutboundStore(pool *pgxpool.Pool) OutboundStore {
	return postgresOutboundStore{pool: pool}
}

func (s postgresOutboundStore) Message(ctx context.Context, id uuid.UUID) (OutboundMessage, error) {
	row, err := store.New(s.pool).GetMessage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboundMessage{}, ErrNotFound
	}
	if err != nil {
		return OutboundMessage{}, err
	}
	return OutboundMessage{
		ID: row.ID, ConversationID: row.ConversationID, ParentID: row.ParentID, Type: row.MessageType,
		Content: row.Content, Metadata: row.Metadata,
	}, nil
}

func (s postgresOutboundStore) Destinations(ctx context.Context, conversationID uuid.UUID) ([]Destination, error) {
	rows, err := store.New(s.pool).ListChannelMappingsForConversation(ctx, &conversationID)
	if err != nil {
		return nil, err
	}
	out := make([]Destination, 0, len(rows))
	for _, r := range rows {
		out = append(out, Destination{IntegrationID: r.IntegrationID, WorkspaceID: r.WorkspaceID, ChannelID: r.ExternalID})
	}
	return out, nil
}

func (s postgresOutboundStore) Begin(ctx context.Context, dest Destination, messageID uuid.UUID) (OutboundRow, error) {
	q := store.New(s.pool)
	// A row that exists already matches the unique key and returns no row.
	if _, err := q.InsertIntegrationOutboundDelivery(ctx, store.InsertIntegrationOutboundDeliveryParams{
		IntegrationID: dest.IntegrationID, WorkspaceID: dest.WorkspaceID, MessageID: messageID,
	}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return OutboundRow{}, err
	}
	row, err := q.GetIntegrationOutboundDelivery(ctx, store.GetIntegrationOutboundDeliveryParams{
		IntegrationID: dest.IntegrationID, MessageID: messageID,
	})
	if err != nil {
		return OutboundRow{}, err
	}
	return OutboundRow{ID: row.ID, Status: row.Status}, nil
}

func (s postgresOutboundStore) MarkSent(ctx context.Context, id uuid.UUID, ts string) error {
	_, err := store.New(s.pool).MarkIntegrationOutboundSent(ctx, store.MarkIntegrationOutboundSentParams{ID: id, ExternalTs: &ts})
	return err
}

func (s postgresOutboundStore) MarkFailed(ctx context.Context, id uuid.UUID, code string) error {
	_, err := store.New(s.pool).MarkIntegrationOutboundFailed(ctx, store.MarkIntegrationOutboundFailedParams{ID: id, LastError: &code})
	return err
}

func (s postgresOutboundStore) RecordAttempt(ctx context.Context, id uuid.UUID, code string) error {
	_, err := store.New(s.pool).RecordIntegrationOutboundAttempt(ctx, store.RecordIntegrationOutboundAttemptParams{ID: id, LastError: &code})
	return err
}

func (s postgresOutboundStore) ThreadTS(ctx context.Context, integrationID, messageID uuid.UUID) (string, error) {
	ts, err := store.New(s.pool).GetSlackThreadTS(ctx, store.GetSlackThreadTSParams{IntegrationID: integrationID, MessageID: messageID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return ts, err
}

func (s postgresOutboundStore) RecordThreadRoot(ctx context.Context, dest Destination, messageID uuid.UUID, ts string) error {
	_, err := store.New(s.pool).InsertSlackThreadRoot(ctx, store.InsertSlackThreadRootParams{
		IntegrationID: dest.IntegrationID, WorkspaceID: dest.WorkspaceID, ChannelID: dest.ChannelID, ThreadTs: ts, MessageID: messageID,
	})
	return err
}
