package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/packages/contracts"
)

type fakeProcessorStore struct {
	inbound   map[uuid.UUID]InboundRecord
	botUserID string
	channels  map[string]ChannelMapping
	users     map[string]uuid.UUID
	marked    []uuid.UUID
	markErr   error
	lookupErr error
	health    map[uuid.UUID]Health
	healthErr error
	// threads holds the thread roots by (integration, channel, thread ts).
	// conversationID is the conversation the root message is in.
	threads   map[threadKey]threadRoot
	threadErr error
	recorded  []recordedRoot
	recordErr error
	// ownPosts holds the (channel, ts) of posts Konduite made to Slack.
	ownPosts   map[ownPostKey]bool
	ownPostErr error
}

type ownPostKey struct {
	channelID string
	ts        string
}

func (f *fakeProcessorStore) OwnPost(_ context.Context, _ uuid.UUID, channelID, ts string) (bool, error) {
	if f.ownPostErr != nil {
		return false, f.ownPostErr
	}
	return f.ownPosts[ownPostKey{channelID, ts}], nil
}

type threadKey struct {
	integrationID uuid.UUID
	channelID     string
	threadTS      string
}

type threadRoot struct {
	messageID      uuid.UUID
	conversationID uuid.UUID
}

type recordedRoot struct {
	integrationID uuid.UUID
	workspaceID   uuid.UUID
	channelID     string
	ts            string
	messageID     uuid.UUID
}

func (f *fakeProcessorStore) ThreadRoot(_ context.Context, integrationID, conversationID uuid.UUID, channelID, threadTS string) (uuid.UUID, error) {
	if f.threadErr != nil {
		return uuid.Nil, f.threadErr
	}
	r, ok := f.threads[threadKey{integrationID, channelID, threadTS}]
	if !ok || r.conversationID != conversationID {
		return uuid.Nil, ErrNotFound
	}
	return r.messageID, nil
}

func (f *fakeProcessorStore) RecordThreadRoot(_ context.Context, integrationID, workspaceID uuid.UUID, channelID, ts string, messageID uuid.UUID) error {
	if f.recordErr != nil {
		return f.recordErr
	}
	f.recorded = append(f.recorded, recordedRoot{integrationID, workspaceID, channelID, ts, messageID})
	return nil
}

func (f *fakeProcessorStore) RecordHealth(_ context.Context, integrationID uuid.UUID, change func(*Health)) error {
	if f.healthErr != nil {
		return f.healthErr
	}
	h := f.health[integrationID]
	change(&h)
	f.health[integrationID] = h
	return nil
}

func (f *fakeProcessorStore) InboundEvent(_ context.Context, id uuid.UUID) (InboundRecord, error) {
	r, ok := f.inbound[id]
	if !ok {
		return InboundRecord{}, ErrNotFound
	}
	return r, nil
}

func (f *fakeProcessorStore) ChannelMapping(_ context.Context, _ uuid.UUID, channelID string) (ChannelMapping, error) {
	if f.lookupErr != nil {
		return ChannelMapping{}, f.lookupErr
	}
	m, ok := f.channels[channelID]
	if !ok {
		return ChannelMapping{}, ErrNotFound
	}
	return m, nil
}

func (f *fakeProcessorStore) UserMapping(_ context.Context, _ uuid.UUID, userID string) (uuid.UUID, error) {
	if f.lookupErr != nil {
		return uuid.Nil, f.lookupErr
	}
	u, ok := f.users[userID]
	if !ok {
		return uuid.Nil, ErrNotFound
	}
	return u, nil
}

func (f *fakeProcessorStore) BotUserID(_ context.Context, _ uuid.UUID) (string, error) {
	if f.lookupErr != nil {
		return "", f.lookupErr
	}
	return f.botUserID, nil
}

func (f *fakeProcessorStore) MarkProcessed(_ context.Context, id uuid.UUID) error {
	if f.markErr != nil {
		return f.markErr
	}
	f.marked = append(f.marked, id)
	return nil
}

type postCall struct {
	principal      auth.Principal
	conversationID uuid.UUID
	in             messages.PostInput
	// returned is the id of the message Post answered with.
	returned uuid.UUID
}

// fakePoster answers a repeated idempotency key with the message it first
// created, as the messages service does on a retry.
type fakePoster struct {
	calls []postCall
	err   error
	ids   map[string]uuid.UUID
}

func (f *fakePoster) PostFromSlack(_ context.Context, p auth.Principal, convID uuid.UUID, in messages.PostInput) (messages.Message, bool, error) {
	if f.err != nil {
		f.calls = append(f.calls, postCall{principal: p, conversationID: convID, in: in})
		return messages.Message{}, false, f.err
	}
	if f.ids == nil {
		f.ids = map[string]uuid.UUID{}
	}
	id, seen := f.ids[in.IdempotencyKey]
	if !seen {
		id = uuid.New()
		f.ids[in.IdempotencyKey] = id
	}
	f.calls = append(f.calls, postCall{principal: p, conversationID: convID, in: in, returned: id})
	return messages.Message{ID: id, ParentID: in.ParentID}, !seen, nil
}

type inboundFixture struct {
	integrationID, conversationID, userID uuid.UUID
	store                                 *fakeProcessorStore
	poster                                *fakePoster
	processor                             *InboundProcessor
}

func newInboundFixture(t *testing.T, mode Mode) inboundFixture {
	t.Helper()
	f := inboundFixture{integrationID: uuid.New(), conversationID: uuid.New(), userID: uuid.New()}
	f.store = &fakeProcessorStore{
		inbound:   map[uuid.UUID]InboundRecord{},
		channels:  map[string]ChannelMapping{"C1": {ConversationID: f.conversationID, Mode: mode}},
		users:     map[string]uuid.UUID{"U1": f.userID},
		health:    map[uuid.UUID]Health{},
		botUserID: "UBOT",
		threads:   map[threadKey]threadRoot{},
	}
	f.poster = &fakePoster{}
	f.processor = NewInboundProcessor(f.store, f.poster, nil)
	return f
}

// record stores an inbound event whose Slack event object is event.
func (f *inboundFixture) record(t *testing.T, event map[string]any) uuid.UUID {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"team_id": "T1", "event_id": "Ev1", "event": event})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New()
	f.store.inbound[id] = InboundRecord{ID: id, IntegrationID: f.integrationID, WorkspaceID: uuid.New(), EventType: "message", Payload: payload}
	return id
}

func deliveryFor(t *testing.T, inboundID uuid.UUID) nats.Delivery {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": uuid.NewString(), "type": "integration.event_received", "version": 1,
		"occurred_at": "2026-12-05T10:00:00Z", "workspace_id": uuid.NewString(), "correlation_id": uuid.NewString(),
		"data": contracts.IntegrationEventReceived{
			InboundEventID: inboundID.String(), IntegrationID: uuid.NewString(), Provider: "slack", EventType: "message",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return nats.Delivery{Data: raw}
}

func message(text string) map[string]any {
	return map[string]any{"type": "message", "user": "U1", "channel": "C1", "text": text, "ts": "1700000000.000100"}
}

func TestSkipReason(t *testing.T) {
	tests := []struct {
		name  string
		event slackEvent
		want  string
	}{
		{"plain message", slackEvent{Type: "message", User: "U1", Channel: "C1", Text: "hi"}, ""},
		{"not a message", slackEvent{Type: "reaction_added", User: "U1", Channel: "C1", Text: "hi"}, "not_message"},
		{"bot message", slackEvent{Type: "message", BotID: "B1", User: "U1", Channel: "C1", Text: "hi"}, "bot_or_subtype"},
		{"edit subtype", slackEvent{Type: "message", Subtype: "message_changed", User: "U1", Channel: "C1", Text: "hi"}, "bot_or_subtype"},
		{"no user", slackEvent{Type: "message", Channel: "C1", Text: "hi"}, "incomplete"},
		{"blank text", slackEvent{Type: "message", User: "U1", Channel: "C1", Text: "   "}, "incomplete"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := skipReason(tt.event); got != tt.want {
				t.Errorf("skipReason = %q, want %q", got, tt.want)
			}
		})
	}
}

// slackEcho is the event Slack sends for a message Konduite itself posted.
// Konduite marks its own posts with OriginEventType in Slack message metadata,
// so the echo is recognised even when the post used a user token.
func slackEcho(extra map[string]any) map[string]any {
	ev := map[string]any{
		"type": "message", "user": "UBOT", "channel": "C1", "text": "from konduite", "ts": "1700000000.000200",
		"metadata": map[string]any{"event_type": OriginEventType, "event_payload": map[string]any{"message_id": "m1"}},
	}
	for k, v := range extra {
		ev[k] = v
	}
	return ev
}

func TestKonduiteOwnPostsAreNeverReingested(t *testing.T) {
	tests := []struct {
		name  string
		event map[string]any
	}{
		{"bot-token echo", slackEcho(map[string]any{"bot_id": "B1", "subtype": "bot_message"})},
		{"user-token echo with origin marker", slackEcho(map[string]any{"user": "U1"})},
		{"bot user without bot_id", map[string]any{"type": "message", "user": "UBOT", "channel": "C1", "text": "hi"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			id := f.record(t, tt.event)
			if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
				t.Fatalf("Handle = %v", err)
			}
			if len(f.poster.calls) != 0 {
				t.Errorf("posted %d messages, want 0", len(f.poster.calls))
			}
			if len(f.store.marked) != 1 {
				t.Errorf("marked = %d, want 1 (echoes are final)", len(f.store.marked))
			}
		})
	}
}

func TestEchoLoopRoundTripStopsAtTheFirstHop(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, message("hello from slack"))
	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if len(f.poster.calls) != 1 {
		t.Fatalf("posts = %d, want 1", len(f.poster.calls))
	}
	if !IsSlackOrigin(f.poster.calls[0].in.Metadata) {
		t.Fatal("forwarded message is not Slack-origin, so an outbound mirror would echo it back")
	}

	// Slack echoes Konduite's own post back as an event. Ingesting it again
	// would post a second copy, so the echo must add nothing.
	realEvent, _ := realEcho(t, uuid.New(), "hello from slack")
	echo := f.record(t, realEvent)
	if err := f.processor.Handle(t.Context(), deliveryFor(t, echo)); err != nil {
		t.Fatalf("Handle(echo) = %v", err)
	}
	if len(f.poster.calls) != 1 {
		t.Errorf("posts after echo = %d, want 1", len(f.poster.calls))
	}
}

func TestIsSlackOrigin(t *testing.T) {
	tests := []struct {
		name     string
		metadata string
		want     bool
	}{
		{"forwarded slack message", `{"source":"slack","untrusted":true,"slack":{"channel_id":"C1"}}`, true},
		{"source only", `{"source":"slack"}`, true},
		{"platform message", `{}`, false},
		{"nil metadata", ``, false},
		{"other source", `{"source":"runtime"}`, false},
		{"unreadable metadata fails toward not mirroring", `{"source":`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var raw json.RawMessage
			if tt.metadata != "" {
				raw = json.RawMessage(tt.metadata)
			}
			if got := IsSlackOrigin(raw); got != tt.want {
				t.Errorf("IsSlackOrigin(%q) = %v, want %v", tt.metadata, got, tt.want)
			}
		})
	}
}

func TestTriggersMatchCommandsAndMentions(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{"/deploy staging", true},
		{"  /status", true},
		{"hey <@U123> look", true},
		{"just chatting", false},
		{"a path /usr/bin is not a command", false},
	}
	for _, tt := range tests {
		if got := triggers(tt.text); got != tt.want {
			t.Errorf("triggers(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

func TestMirroredMessageIsPostedAsTheMappedUserWithSlackOrigin(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, message("hello from slack"))

	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if len(f.poster.calls) != 1 {
		t.Fatalf("posts = %d, want 1", len(f.poster.calls))
	}
	c := f.poster.calls[0]
	if c.principal.Kind != auth.KindUser || c.principal.ID != f.userID {
		t.Errorf("principal = %+v, want the mapped user", c.principal)
	}
	if c.conversationID != f.conversationID {
		t.Errorf("conversation = %s, want %s", c.conversationID, f.conversationID)
	}
	if c.in.IdempotencyKey != "slack:"+id.String() {
		t.Errorf("idempotency key = %q", c.in.IdempotencyKey)
	}
	if c.in.Content != "hello from slack" || c.in.Type != messages.TypeText {
		t.Errorf("content/type = %q/%q", c.in.Content, c.in.Type)
	}
	var meta struct {
		Source    string `json:"source"`
		Untrusted bool   `json:"untrusted"`
		Slack     struct {
			ChannelID string `json:"channel_id"`
			UserID    string `json:"user_id"`
		} `json:"slack"`
	}
	if err := json.Unmarshal(c.in.Metadata, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Source != "slack" || !meta.Untrusted || meta.Slack.ChannelID != "C1" || meta.Slack.UserID != "U1" {
		t.Errorf("metadata = %+v", meta)
	}
	if len(f.store.marked) != 1 || f.store.marked[0] != id {
		t.Errorf("marked = %v, want [%s]", f.store.marked, id)
	}
}

func TestTriggerModeForwardsOnlyCommandsAndMentions(t *testing.T) {
	tests := []struct {
		text    string
		forward bool
	}{
		{"/deploy", true},
		{"ping <@U999>", true},
		{"nothing to see", false},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			f := newInboundFixture(t, ModeTrigger)
			id := f.record(t, message(tt.text))
			if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
				t.Fatalf("Handle = %v", err)
			}
			if got := len(f.poster.calls) == 1; got != tt.forward {
				t.Errorf("forwarded = %v, want %v", got, tt.forward)
			}
			if len(f.store.marked) != 1 {
				t.Errorf("marked = %d, want 1 (skipped events are final)", len(f.store.marked))
			}
		})
	}
}

func TestSkippedEventsAreMarkedAndNeverPosted(t *testing.T) {
	tests := []struct {
		name  string
		event map[string]any
	}{
		{"unmapped channel", map[string]any{"type": "message", "user": "U1", "channel": "C9", "text": "hi"}},
		{"unmapped user", map[string]any{"type": "message", "user": "U9", "channel": "C1", "text": "hi"}},
		{"bot echo", map[string]any{"type": "message", "bot_id": "B1", "user": "U1", "channel": "C1", "text": "hi"}},
		{"not a message", map[string]any{"type": "app_mention", "user": "U1", "channel": "C1", "text": "hi"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			id := f.record(t, tt.event)
			if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
				t.Fatalf("Handle = %v", err)
			}
			if len(f.poster.calls) != 0 {
				t.Errorf("posted %d messages, want 0", len(f.poster.calls))
			}
			if len(f.store.marked) != 1 {
				t.Errorf("marked = %d, want 1", len(f.store.marked))
			}
		})
	}
}

func TestAlreadyProcessedEventDoesNothing(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, message("hi"))
	rec := f.store.inbound[id]
	rec.Processed = true
	f.store.inbound[id] = rec

	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if len(f.poster.calls) != 0 || len(f.store.marked) != 0 {
		t.Errorf("posts = %d, marks = %d; want none", len(f.poster.calls), len(f.store.marked))
	}
}

func TestPermissionAndValidationRefusalsAreFinal(t *testing.T) {
	for _, refusal := range []error{
		errs.NotFound("conversation not found"),
		errs.Forbidden("no"),
		errs.Invalid("too long", map[string]string{"content": "too long"}),
	} {
		f := newInboundFixture(t, ModeMirror)
		id := f.record(t, message("hi"))
		f.poster.err = refusal
		if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
			t.Fatalf("refusal %v: Handle = %v, want nil", refusal, err)
		}
		if len(f.store.marked) != 1 {
			t.Errorf("refusal %v: marked = %d, want 1", refusal, len(f.store.marked))
		}
	}
}

func TestTransientFailuresRetryWithoutMarking(t *testing.T) {
	boom := errors.New("connection reset")
	tests := []struct {
		name  string
		setup func(*inboundFixture)
	}{
		{"post fails", func(f *inboundFixture) { f.poster.err = boom }},
		{"mapping lookup fails", func(f *inboundFixture) { f.store.lookupErr = boom }},
		{"mark fails after post", func(f *inboundFixture) { f.store.markErr = boom }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			id := f.record(t, message("hi"))
			tt.setup(&f)
			err := f.processor.Handle(t.Context(), deliveryFor(t, id))
			if !errors.Is(err, boom) {
				t.Fatalf("Handle = %v, want the transient error", err)
			}
			if nats.IsPermanent(err) {
				t.Error("transient error was marked permanent")
			}
		})
	}
}

func TestMalformedDeliveriesArePermanent(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	unknown := uuid.New()
	missing := deliveryFor(t, unknown)
	if err := f.processor.Handle(t.Context(), missing); !nats.IsPermanent(err) {
		t.Errorf("unknown inbound event: err = %v, want permanent", err)
	}
	if err := f.processor.Handle(t.Context(), nats.Delivery{Data: []byte(`{"not":"an event"}`)}); !nats.IsPermanent(err) {
		t.Errorf("bad envelope: err = %v, want permanent", err)
	}
}

func TestInboundConsumerSubscribesToTheReceivedEvent(t *testing.T) {
	spec := InboundConsumerSpec(nil)
	if len(spec.FilterSubjects) != 1 || spec.FilterSubjects[0] != "agenthub.integration.event_received" {
		t.Errorf("filter subjects = %v", spec.FilterSubjects)
	}
	if spec.Durable == "" {
		t.Error("consumer needs a durable name")
	}
}

func TestProcessorDropsEventsOfARevokedIntegrationWithoutSideEffects(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	id := f.record(t, message("hello"))
	rec := f.store.inbound[id]
	rec.IntegrationRevoked = true
	f.store.inbound[id] = rec

	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("Handle() = %v, want nil so the event is not redelivered", err)
	}
	if len(f.poster.calls) != 0 {
		t.Errorf("posted %d messages for a revoked integration", len(f.poster.calls))
	}
	if len(f.store.recorded) != 0 {
		t.Errorf("recorded thread roots %v", f.store.recorded)
	}
	if len(f.store.health) != 0 {
		t.Errorf("health written: %v", f.store.health)
	}
	if len(f.store.marked) != 1 || f.store.marked[0] != id {
		t.Errorf("marked = %v, want the event marked processed", f.store.marked)
	}
}

func TestOwnPostIsSkippedByDeliveryRecordWhenMetadataIsMissing(t *testing.T) {
	const ownTS = "1700000000.000300"
	tests := []struct {
		name       string
		event      map[string]any
		ownPostErr error
		wantPosts  int
		wantReason string
		wantErr    bool
	}{
		{"metadata present, no delivery record", slackEcho(map[string]any{"user": "U1", "ts": "1700000000.000999"}), nil, 0, "konduite_origin", false},
		{"metadata missing, ts matches a sent delivery", map[string]any{"type": "message", "user": "U1", "channel": "C1", "text": "x", "ts": ownTS}, nil, 0, "own_post", false},
		{"metadata missing, ts matches only in another channel", map[string]any{"type": "message", "user": "U1", "channel": "C2", "text": "x", "ts": ownTS}, nil, 0, "unmapped_channel", false},
		{"metadata missing, ts unknown", map[string]any{"type": "message", "user": "U1", "channel": "C1", "text": "x", "ts": "1700000000.000777"}, nil, 1, "", false},
		{"lookup failure retries", map[string]any{"type": "message", "user": "U1", "channel": "C1", "text": "x", "ts": ownTS}, errors.New("db down"), 0, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			f.store.ownPosts = map[ownPostKey]bool{{"C1", ownTS}: true}
			f.store.ownPostErr = tt.ownPostErr
			reader := metric.NewManualReader()
			f.processor.WithMeter(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
			id := f.record(t, tt.event)
			err := f.processor.Handle(t.Context(), deliveryFor(t, id))
			if (err != nil) != tt.wantErr {
				t.Fatalf("Handle = %v, wantErr %v", err, tt.wantErr)
			}
			if len(f.poster.calls) != tt.wantPosts {
				t.Errorf("posts = %d, want %d", len(f.poster.calls), tt.wantPosts)
			}
			if tt.wantErr && len(f.store.marked) != 0 {
				t.Errorf("marked = %d, want 0 on a transient failure", len(f.store.marked))
			}
			got := echoSkips(t, reader)
			if tt.wantReason == "own_post" || tt.wantReason == "konduite_origin" {
				if got[tt.wantReason] != 1 || len(got) != 1 {
					t.Errorf("echo skips = %v, want one %q", got, tt.wantReason)
				}
			} else if len(got) != 0 {
				t.Errorf("echo skips = %v, want none", got)
			}
		})
	}
}

func TestEchoSkipCounterCountsEachGuard(t *testing.T) {
	tests := []struct {
		name   string
		event  map[string]any
		reason string
	}{
		{"bot id", slackEcho(map[string]any{"bot_id": "B1", "subtype": "bot_message"}), "bot_or_subtype"},
		{"origin marker", slackEcho(map[string]any{"user": "U1"}), "konduite_origin"},
		{"bot user", map[string]any{"type": "message", "user": "UBOT", "channel": "C1", "text": "hi", "ts": "1.1"}, "bot_user"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newInboundFixture(t, ModeMirror)
			reader := metric.NewManualReader()
			f.processor.WithMeter(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
			id := f.record(t, tt.event)
			if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
				t.Fatalf("Handle = %v", err)
			}
			if got := echoSkips(t, reader); got[tt.reason] != 1 || len(got) != 1 {
				t.Errorf("echo skips = %v, want one %q", got, tt.reason)
			}
		})
	}
}

func TestForwardedMessageDoesNotCountAsAnEchoSkip(t *testing.T) {
	f := newInboundFixture(t, ModeMirror)
	reader := metric.NewManualReader()
	f.processor.WithMeter(metric.NewMeterProvider(metric.WithReader(reader)).Meter("test"))
	id := f.record(t, message("hello"))
	if err := f.processor.Handle(t.Context(), deliveryFor(t, id)); err != nil {
		t.Fatalf("Handle = %v", err)
	}
	if got := echoSkips(t, reader); len(got) != 0 {
		t.Errorf("echo skips = %v, want none", got)
	}
}

func echoSkips(t *testing.T, reader metric.Reader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "slack_echo_skipped_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				v, _ := dp.Attributes.Value("reason")
				got[v.AsString()] = dp.Value
			}
		}
	}
	return got
}
