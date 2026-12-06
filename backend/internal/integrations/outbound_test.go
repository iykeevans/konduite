package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

type fakeOutboundStore struct {
	msg       OutboundMessage
	msgErr    error
	dests     []Destination
	rows      map[string]OutboundRow // keyed by integration id
	sent      []string               // delivery ids marked sent, with ts recorded in sentTS
	sentTS    map[string]string
	failed    map[string]string // delivery id -> code
	attempted map[string]string // delivery id -> code
	// byID holds other messages, such as a reply's parent. A message that is
	// neither msg nor in byID is not found.
	byID map[uuid.UUID]OutboundMessage
	// threads maps "integration|message" to the Slack ts of that thread root.
	threads   map[string]string
	threadErr error
	recorded  map[string]string
	recordErr error
}

func newFakeOutboundStore(msg OutboundMessage, dests ...Destination) *fakeOutboundStore {
	return &fakeOutboundStore{
		msg: msg, dests: dests, rows: map[string]OutboundRow{},
		sentTS: map[string]string{}, failed: map[string]string{}, attempted: map[string]string{},
		byID: map[uuid.UUID]OutboundMessage{}, threads: map[string]string{}, recorded: map[string]string{},
	}
}

func threadKeyOf(integrationID, messageID uuid.UUID) string {
	return integrationID.String() + "|" + messageID.String()
}

func (f *fakeOutboundStore) Message(_ context.Context, id uuid.UUID) (OutboundMessage, error) {
	if f.msgErr != nil {
		return OutboundMessage{}, f.msgErr
	}
	if m, ok := f.byID[id]; ok {
		return m, nil
	}
	if id != f.msg.ID {
		return OutboundMessage{}, ErrNotFound
	}
	return f.msg, nil
}

func (f *fakeOutboundStore) ThreadTS(_ context.Context, integrationID, messageID uuid.UUID) (string, error) {
	if f.threadErr != nil {
		return "", f.threadErr
	}
	ts, ok := f.threads[threadKeyOf(integrationID, messageID)]
	if !ok {
		return "", ErrNotFound
	}
	return ts, nil
}

func (f *fakeOutboundStore) RecordThreadRoot(_ context.Context, dest Destination, messageID uuid.UUID, ts string) error {
	if f.recordErr != nil {
		return f.recordErr
	}
	f.recorded[threadKeyOf(dest.IntegrationID, messageID)] = ts
	return nil
}

func (f *fakeOutboundStore) Destinations(_ context.Context, _ uuid.UUID) ([]Destination, error) {
	return f.dests, nil
}

func (f *fakeOutboundStore) Begin(_ context.Context, dest Destination, _ uuid.UUID) (OutboundRow, error) {
	row, ok := f.rows[dest.IntegrationID.String()]
	if !ok {
		row = OutboundRow{ID: uuid.New(), Status: "pending"}
		f.rows[dest.IntegrationID.String()] = row
	}
	return row, nil
}

func (f *fakeOutboundStore) rowID(integrationID uuid.UUID) string {
	return f.rows[integrationID.String()].ID.String()
}

func (f *fakeOutboundStore) MarkSent(_ context.Context, id uuid.UUID, ts string) error {
	f.sent = append(f.sent, id.String())
	f.sentTS[id.String()] = ts
	return nil
}

func (f *fakeOutboundStore) MarkFailed(_ context.Context, id uuid.UUID, code string) error {
	f.failed[id.String()] = code
	return nil
}

func (f *fakeOutboundStore) RecordAttempt(_ context.Context, id uuid.UUID, code string) error {
	f.attempted[id.String()] = code
	return nil
}

type fakeTokens struct {
	stored   map[uuid.UUID]Stored
	degraded map[uuid.UUID]string
}

func (f fakeTokens) MarkDegraded(_ context.Context, id uuid.UUID, code string) error {
	f.degraded[id] = code
	return nil
}

func (f fakeTokens) MarkRevoked(_ context.Context, id uuid.UUID) error {
	s, ok := f.stored[id]
	if ok {
		s.Health = HealthRevoked
		f.stored[id] = s
	}
	return nil
}

func (f fakeTokens) Get(_ context.Context, id uuid.UUID) (Stored, error) {
	s, ok := f.stored[id]
	if !ok {
		return Stored{}, ErrNotFound
	}
	return s, nil
}

// chatRecorder records each post and answers from a script: one error per
// call, nil for success, with ts as the Slack ts.
type chatRecorder struct {
	posts  []fakePost
	errs   []error
	tsSeed int
}

type fakePost struct {
	token, channel, text, threadTS string
	messageID                      uuid.UUID
}

func (f *chatRecorder) PostMessage(_ context.Context, token, channel, text, threadTS string, messageID uuid.UUID) (string, error) {
	f.posts = append(f.posts, fakePost{token: token, channel: channel, text: text, threadTS: threadTS, messageID: messageID})
	var err error
	if len(f.errs) > 0 {
		err = f.errs[0]
		f.errs = f.errs[1:]
	}
	if err != nil {
		return "", err
	}
	f.tsSeed++
	return fmt.Sprintf("1700000000.%06d", f.tsSeed), nil
}

type outboundFixture struct {
	t      *testing.T
	ws     uuid.UUID
	integ  uuid.UUID
	conv   uuid.UUID
	msgID  uuid.UUID
	cipher *Cipher
	store  *fakeOutboundStore
	poster *chatRecorder
	tokens fakeTokens
}

func newOutboundFixture(t *testing.T, msg OutboundMessage, token string) outboundFixture {
	t.Helper()
	key := make([]byte, KeySize)
	c, err := NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	ws, integ := uuid.New(), uuid.New()
	sealed, err := c.Seal([]byte(token), tokenContext(ws, "T1"))
	if err != nil {
		t.Fatal(err)
	}
	f := outboundFixture{
		t: t, ws: ws, integ: integ, conv: uuid.New(), msgID: uuid.New(), cipher: c,
		poster: &chatRecorder{},
		tokens: fakeTokens{degraded: map[uuid.UUID]string{}, stored: map[uuid.UUID]Stored{integ: {
			Integration:     Integration{ID: integ, WorkspaceID: ws, ExternalID: "T1"},
			TokenCiphertext: sealed,
		}}},
	}
	msg.ID = f.msgID
	msg.ConversationID = f.conv
	f.store = newFakeOutboundStore(msg, Destination{IntegrationID: integ, WorkspaceID: ws, ChannelID: "C1"})
	return f
}

func (f outboundFixture) handler() *Outbound {
	return NewOutbound(f.store, f.tokens, f.cipher, f.poster, nil)
}

func messageCreatedDelivery(t *testing.T, messageID uuid.UUID) nats.Delivery {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"id": uuid.NewString(), "type": "message.created", "version": 1,
		"occurred_at": "2026-12-05T10:00:00Z", "workspace_id": uuid.NewString(), "correlation_id": uuid.NewString(),
		"data": map[string]any{
			"message_id": messageID.String(), "conversation_id": uuid.NewString(), "sequence_number": 1,
			"sender": map[string]any{"type": "user", "id": uuid.NewString()}, "message_type": "text",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return nats.Delivery{Data: raw}
}

func TestSlackTextEscapesMarkupThatPings(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain", "hello there", "hello there"},
		{"channel ping", "<!channel> wake up", "&lt;!channel&gt; wake up"},
		{"link injection", "<https://evil.example|click>", "&lt;https://evil.example|click&gt;"},
		{"ampersand first", "a &lt; b & c", "a &amp;lt; b &amp; c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := slackText(tc.in); got != tc.want {
				t.Fatalf("slackText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestOutboundForwardsTextMessageOnceWithDecryptedToken(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi <!here>", Metadata: []byte(`{"source":"platform"}`)}, "xoxb-secret")
	if err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); err != nil {
		t.Fatalf("Handle() = %v", err)
	}
	if len(f.poster.posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(f.poster.posts))
	}
	got := f.poster.posts[0]
	if got.token != "xoxb-secret" || got.channel != "C1" || got.text != "hi &lt;!here&gt;" {
		t.Fatalf("post = %+v", got)
	}
	if got.messageID != f.msgID {
		t.Errorf("post messageID = %s, want %s (it feeds the konduite_origin marker)", got.messageID, f.msgID)
	}
	if len(f.store.sent) != 1 || f.store.sentTS[f.store.sent[0]] == "" {
		t.Fatalf("sent = %v ts = %v, want one row with a ts", f.store.sent, f.store.sentTS)
	}
}

func TestOutboundSkipsWithoutPosting(t *testing.T) {
	cases := []struct {
		name string
		msg  OutboundMessage
	}{
		{"system message", OutboundMessage{Type: "system", Content: "joined", Metadata: []byte(`{}`)}},
		{"task message", OutboundMessage{Type: "task", Content: "do it", Metadata: []byte(`{}`)}},
		{"slack origin echo", OutboundMessage{Type: "text", Content: "from slack", Metadata: []byte(`{"source":"slack"}`)}},
		{"unreadable metadata", OutboundMessage{Type: "text", Content: "x", Metadata: []byte(`not json`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newOutboundFixture(t, tc.msg, "xoxb-token")
			if err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); err != nil {
				t.Fatalf("Handle() = %v, want nil", err)
			}
			if len(f.poster.posts) != 0 {
				t.Fatalf("posted %d times, want 0", len(f.poster.posts))
			}
		})
	}
}

func TestOutboundNeverRepostsSentOrFailedRows(t *testing.T) {
	for _, status := range []string{"sent", "failed"} {
		t.Run(status, func(t *testing.T) {
			f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
			f.store.rows[f.integ.String()] = OutboundRow{ID: uuid.New(), Status: status}
			if err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); err != nil {
				t.Fatalf("Handle() = %v, want nil", err)
			}
			if len(f.poster.posts) != 0 {
				t.Fatalf("reposted a %s row", status)
			}
		})
	}
}

func TestOutboundTransientSlackErrorRetriesWithoutMarkingSent(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	f.poster.errs = []error{errors.New("slack responded 429")}
	err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want a retryable error", err)
	}
	if len(f.store.sent) != 0 || len(f.store.failed) != 0 {
		t.Fatalf("sent %v failed %v, want neither", f.store.sent, f.store.failed)
	}
	if len(f.store.attempted) != 1 {
		t.Fatalf("attempts recorded = %v, want one", f.store.attempted)
	}
}

func TestOutboundPermanentSlackErrorMarksFailedAndIsPermanent(t *testing.T) {
	for _, code := range []string{"channel_not_found", "not_in_channel", "is_archived", "msg_too_long", "invalid_auth", "token_revoked"} {
		t.Run(code, func(t *testing.T) {
			f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
			f.poster.errs = []error{&SlackAPIError{Code: code}}
			err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
			if !nats.IsPermanent(err) {
				t.Fatalf("Handle() = %v, want permanent", err)
			}
			if len(f.store.failed) != 1 {
				t.Fatalf("failed = %v, want one row", f.store.failed)
			}
			for _, c := range f.store.failed {
				if c != code {
					t.Fatalf("recorded code %q, want %q", c, code)
				}
			}
		})
	}
}

func TestOutboundUnknownSlackCodeIsTransient(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	f.poster.errs = []error{&SlackAPIError{Code: "internal_error"}}
	err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want a retryable error", err)
	}
}

func TestOutboundUnreadableTokenIsPermanentAndNeverPosts(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	s := f.tokens.stored[f.integ]
	s.TokenCiphertext = []byte("not sealed by this key at all, long enough")
	f.tokens.stored[f.integ] = s
	err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if !nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want permanent", err)
	}
	if len(f.poster.posts) != 0 {
		t.Fatal("posted with an unreadable token")
	}
	if f.store.failed[f.store.rowID(f.integ)] != "token_unreadable" {
		t.Fatalf("failed = %v, want token_unreadable", f.store.failed)
	}
}

func TestOutboundOneBadDestinationDoesNotBlockTheOthers(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	second := uuid.New()
	sealed, err := f.cipher.Seal([]byte("xoxb-second"), tokenContext(f.ws, "T2"))
	if err != nil {
		t.Fatal(err)
	}
	f.tokens.stored[second] = Stored{Integration: Integration{ID: second, WorkspaceID: f.ws, ExternalID: "T2"}, TokenCiphertext: sealed}
	f.store.dests = append(f.store.dests, Destination{IntegrationID: second, WorkspaceID: f.ws, ChannelID: "C2"})
	f.poster.errs = []error{errors.New("slack responded 503")}

	err = f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if err == nil || nats.IsPermanent(err) {
		t.Fatalf("Handle() = %v, want a retryable error for the first destination", err)
	}
	if len(f.poster.posts) != 2 {
		t.Fatalf("posts = %d, want both destinations tried", len(f.poster.posts))
	}
	if len(f.store.sent) != 1 {
		t.Fatalf("sent = %v, want the second destination marked sent", f.store.sent)
	}
}

func TestOutboundMalformedOrMissingDeliveryIsPermanent(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	if err := f.handler().Handle(t.Context(), nats.Delivery{Data: []byte(`{}`)}); !nats.IsPermanent(err) {
		t.Fatalf("malformed Handle() = %v, want permanent", err)
	}
	f.store.msgErr = ErrNotFound
	if err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); !nats.IsPermanent(err) {
		t.Fatalf("missing message Handle() = %v, want permanent", err)
	}
}

func TestOutboundConsumerSubscribesToMessageCreated(t *testing.T) {
	spec := OutboundConsumerSpec(nil)
	if spec.Durable != "slack-outbound" {
		t.Fatalf("durable = %q", spec.Durable)
	}
	if len(spec.FilterSubjects) != 1 || spec.FilterSubjects[0] != "agenthub.message.created" {
		t.Fatalf("filter = %v", spec.FilterSubjects)
	}
}

type testClock struct{ now time.Time }

func (c *testClock) Now() time.Time { return c.now }

func (f outboundFixture) withClock() (*Outbound, *testClock) {
	clk := &testClock{now: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)}
	o := f.handler()
	o.limiter = NewRateLimiter(clk.Now)
	return o, clk
}

func retryAfterOf(t *testing.T, err error) time.Duration {
	t.Helper()
	d, _ := nats.RetryDelay(err)
	return d
}

func TestOutboundRateLimitDelaysTheRetryWithoutBurningAnAttempt(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	f.poster.errs = []error{&RateLimitedError{RetryAfter: 7 * time.Second}}
	o, clk := f.withClock()
	d := messageCreatedDelivery(t, f.msgID)

	err := o.Handle(t.Context(), d)
	var rl *RateLimitedError
	if err == nil || nats.IsPermanent(err) || !errors.As(err, &rl) {
		t.Fatalf("Handle() = %v, want a retryable rate-limit error", err)
	}
	if got := retryAfterOf(t, err); got != 7*time.Second {
		t.Errorf("retry delay = %v, want Slack's 7s", got)
	}
	if len(f.store.sent) != 0 || len(f.store.failed) != 0 || len(f.store.attempted) != 0 {
		t.Errorf("sent %v failed %v attempted %v, want the row left pending and uncounted", f.store.sent, f.store.failed, f.store.attempted)
	}

	clk.now = clk.now.Add(3 * time.Second)
	err = o.Handle(t.Context(), d)
	if got := retryAfterOf(t, err); got != 4*time.Second {
		t.Errorf("blocked retry delay = %v, want the 4s left (err %v)", got, err)
	}
	if len(f.poster.posts) != 1 {
		t.Errorf("Slack contacted %d times, want 1: the blocked window must not call Slack", len(f.poster.posts))
	}

	clk.now = clk.now.Add(4 * time.Second)
	if err := o.Handle(t.Context(), d); err != nil {
		t.Fatalf("Handle() after the window = %v", err)
	}
	if len(f.store.sent) != 1 || len(f.poster.posts) != 2 {
		t.Errorf("sent %v posts %d, want the message delivered after the window", f.store.sent, len(f.poster.posts))
	}
}

func TestOutboundRateLimitIsPerWorkspace(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	f.poster.errs = []error{&RateLimitedError{RetryAfter: 30 * time.Second}}
	o, _ := f.withClock()
	if err := o.Handle(t.Context(), messageCreatedDelivery(t, f.msgID)); err == nil {
		t.Fatal("expected a rate-limit error")
	}

	other := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	other.poster = f.poster
	o2 := other.handler()
	o2.limiter = o.limiter
	if err := o2.Handle(t.Context(), messageCreatedDelivery(t, other.msgID)); err != nil {
		t.Fatalf("other workspace Handle() = %v, want it to go through", err)
	}
	if len(other.store.sent) != 1 {
		t.Errorf("other workspace sent %v, want one", other.store.sent)
	}
}

func TestOutboundRevokedTokenMarksIntegrationAndStopsRetrying(t *testing.T) {
	for _, code := range []string{"token_revoked", "invalid_auth", "not_authed", "account_inactive", "token_expired"} {
		t.Run(code, func(t *testing.T) {
			f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
			f.poster.errs = []error{&SlackAPIError{Code: code}}
			err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
			if !nats.IsPermanent(err) || !errors.Is(err, ErrTokenRevoked) {
				t.Fatalf("Handle() = %v, want permanent ErrTokenRevoked", err)
			}
			if h := f.tokens.stored[f.integ].Health; h != HealthRevoked {
				t.Errorf("health = %q, want revoked", h)
			}
			if f.store.failed[f.store.rowID(f.integ)] != code {
				t.Errorf("failed = %v, want the Slack code %q recorded", f.store.failed, code)
			}
		})
	}
}

func TestOutboundRevokedIntegrationIsNeverCalled(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	s := f.tokens.stored[f.integ]
	s.Health = HealthRevoked
	f.tokens.stored[f.integ] = s
	err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if !nats.IsPermanent(err) || !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("Handle() = %v, want permanent ErrTokenRevoked", err)
	}
	if len(f.poster.posts) != 0 {
		t.Error("posted through a revoked integration")
	}
	if f.store.failed[f.store.rowID(f.integ)] != "token_revoked" {
		t.Errorf("failed = %v, want token_revoked", f.store.failed)
	}
}

func TestOutboundRateLimitOnOneDestinationStillDeliversTheRest(t *testing.T) {
	f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
	f.poster.errs = []error{&RateLimitedError{RetryAfter: 9 * time.Second}}
	ws2, integ2 := uuid.New(), uuid.New()
	sealed, err := f.cipher.Seal([]byte("xoxb-token"), tokenContext(ws2, "T2"))
	if err != nil {
		t.Fatal(err)
	}
	f.tokens.stored[integ2] = Stored{Integration: Integration{ID: integ2, WorkspaceID: ws2, ExternalID: "T2"}, TokenCiphertext: sealed}
	f.store.dests = append(f.store.dests, Destination{IntegrationID: integ2, WorkspaceID: ws2, ChannelID: "C2"})

	o, _ := f.withClock()
	err = o.Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
	if got := retryAfterOf(t, err); got != 9*time.Second {
		t.Fatalf("Handle() = %v, delay %v, want a 9s retry", err, got)
	}
	if len(f.store.sent) != 1 {
		t.Errorf("sent %v, want the unthrottled workspace delivered", f.store.sent)
	}
}

func TestOutboundPermanentRefusalDegradesTheIntegration(t *testing.T) {
	for _, code := range []string{"channel_not_found", "not_in_channel", "is_archived", "missing_scope"} {
		t.Run(code, func(t *testing.T) {
			f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
			f.poster.errs = []error{&SlackAPIError{Code: code}}
			err := f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
			if !nats.IsPermanent(err) {
				t.Fatalf("Handle() = %v, want permanent", err)
			}
			if got := f.tokens.degraded[f.integ]; got != ErrCodeSendRefused {
				t.Errorf("degraded code = %q, want %q", got, ErrCodeSendRefused)
			}
		})
	}
}

func TestOutboundMessageSpecificRefusalDoesNotDegrade(t *testing.T) {
	for _, code := range []string{"msg_too_long", "no_text"} {
		t.Run(code, func(t *testing.T) {
			f := newOutboundFixture(t, OutboundMessage{Type: "text", Content: "hi", Metadata: []byte(`{}`)}, "xoxb-token")
			f.poster.errs = []error{&SlackAPIError{Code: code}}
			_ = f.handler().Handle(t.Context(), messageCreatedDelivery(t, f.msgID))
			if len(f.tokens.degraded) != 0 {
				t.Errorf("degraded = %v, want none", f.tokens.degraded)
			}
		})
	}
}
