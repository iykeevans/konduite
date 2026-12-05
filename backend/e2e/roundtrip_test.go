//go:build integration

package e2e_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/packages/contracts"
)

// collectAcks waits for n message.acknowledged events off the bus.
func (s *stack) collectAcks(n int) []contracts.MessageAcknowledged {
	s.t.Helper()
	out := make([]contracts.MessageAcknowledged, 0, n)
	for len(out) < n {
		out = append(out, await(s.t, s.acks, "message.acknowledged"))
	}
	return out
}

func (s *stack) wakeUps(rt *registered) <-chan nats.Msg {
	s.t.Helper()
	ch := make(chan nats.Msg, 32)
	unsub, err := s.bus.Client.Subscribe("agenthub.rt."+rt.RuntimeID.String()+".deliver", func(m nats.Msg) { ch <- m })
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = unsub() })
	return ch
}

func ackedFor(acks []contracts.MessageAcknowledged, msg, runtime uuid.UUID) bool {
	for _, a := range acks {
		if a.MessageID == msg.String() && a.RuntimeID == runtime.String() {
			return true
		}
	}
	return false
}

// TestTwoRuntimesExchangeAMessageAndItsEcho is the M1 gate. Alice sends
// through the API; runtime B receives the push, acks and runs its echo
// agent once; the echo is posted back and reaches runtime A. Every delivery
// ends acknowledged and each ack emits message.acknowledged.
func TestTwoRuntimesExchangeAMessageAndItsEcho(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	replied := make(chan uuid.UUID, 1)
	b.client.OnDeliver = func(d contracts.MessageDeliver) {
		if d.Sender.ID != s.alice.ID.String() {
			return
		}
		echo, code := s.postAsAgent(b, b.agent, conv, "echo-"+d.MessageID, "echo: "+d.Content)
		if code != http.StatusCreated {
			t.Errorf("posting the echo = %d, want 201", code)
		}
		replied <- echo.ID
	}

	ping, code := s.post("alice", conv, "ping-1", "ping")
	if code != http.StatusCreated {
		t.Fatalf("POST message = %d, want 201", code)
	}
	echo := await(t, replied, "runtime B's echo")

	// The echo must come from runtime B's agent, not from a user.
	var senderKind string
	var senderID uuid.UUID
	if err := s.pool.QueryRow(t.Context(), `SELECT sender_type, sender_id FROM messages WHERE id = $1`, echo).Scan(&senderKind, &senderID); err != nil {
		t.Fatal(err)
	}
	if senderKind != "agent" || senderID != b.agent {
		t.Errorf("echo sender = %s %s, want agent %s", senderKind, senderID, b.agent)
	}

	// The ping reaches both runtimes. The echo's sender is B's agent, so only A
	// is a recipient: B gets one frame, A gets two.
	b.client.nextFrame()
	a.client.nextFrame()
	a.client.nextFrame()
	if rows := s.deliveryRows(echo, b.RuntimeID); len(rows) != 0 {
		t.Errorf("echo deliveries to the sending runtime = %d, want 0", len(rows))
	}
	acks := s.collectAcks(3)
	for _, tc := range []struct {
		msg uuid.UUID
		rt  *registered
	}{{ping.ID, a}, {ping.ID, b}, {echo, a}} {
		if !ackedFor(acks, tc.msg, tc.rt.RuntimeID) {
			t.Errorf("no message.acknowledged for message %s on runtime %s", tc.msg, tc.rt.RuntimeID)
		}
		for _, d := range s.deliveryRows(tc.msg, tc.rt.RuntimeID) {
			if d.Status != "acknowledged" {
				t.Errorf("delivery of %s to %s = %s, want acknowledged", tc.msg, tc.rt.RuntimeID, d.Status)
			}
		}
		if n := tc.rt.client.invocations(tc.msg); n != 1 {
			t.Errorf("runtime %s ran message %s %d times, want 1", tc.rt.RuntimeID, tc.msg, n)
		}
	}
	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE event_type = 'message.acknowledged'`); n != 3 {
		t.Errorf("message.acknowledged outbox rows = %d, want 3", n)
	}
}

// A retry with the same Idempotency-Key returns the original message and
// creates no second delivery, frame or adapter call.
func TestResendWithTheSameIdempotencyKeyDoesNotDuplicate(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	first, code := s.post("alice", conv, "key-1", "once")
	if code != http.StatusCreated {
		t.Fatalf("first POST = %d, want 201", code)
	}
	retry, code := s.post("alice", conv, "key-1", "once")
	if code != http.StatusOK || retry.ID != first.ID {
		t.Fatalf("retry = %d with message %s, want 200 with %s", code, retry.ID, first.ID)
	}
	next, _ := s.post("alice", conv, "key-2", "sentinel")

	// Frames reach B in message order, so the sentinel's frame follows the
	// original's; a duplicate of the original would have to appear between.
	b.client.nextFrame()
	b.client.nextFrame()
	s.collectAcks(4)

	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1`, conv); n != 2 {
		t.Errorf("messages = %d, want 2", n)
	}
	if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, first.ID); n != 2 {
		t.Errorf("runtime deliveries for the retried message = %d, want 2", n)
	}
	if n := b.client.invocations(first.ID); n != 1 {
		t.Errorf("runtime B ran the retried message %d times, want 1", n)
	}
	if got := len(b.client.frameIDsSeen()); got != 2 {
		t.Errorf("runtime B received %d frames, want 2 (message and sentinel %s)", got, next.ID)
	}
}

// B is offline when the message is sent. On reconnect the backlog is pushed
// and the adapter runs exactly once.
func TestOfflineRuntimeGetsTheMessageOnceOnReconnect(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)
	wakes := s.wakeUps(b)

	b.client.crash()
	msg, _ := s.post("alice", conv, "offline-1", "while you were out")
	await(t, wakes, "the router to queue B's delivery")

	b.client.connect()
	frame := b.client.nextFrame()
	s.collectAcks(2) // runtime A's delivery and B's

	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
	if n := b.client.copies(frame); n != 1 {
		t.Errorf("runtime B saw its frame %d times, want 1", n)
	}
	rows := s.deliveryRows(msg.ID, b.RuntimeID)
	if len(rows) != 1 || rows[0].Status != "acknowledged" {
		t.Errorf("B's deliveries = %+v, want one acknowledged", rows)
	}
}

// A connection that dies after the frame arrived but before the ack leaves:
// the resend carries the same frame id, the inbox dedupes it, and a later
// redelivery of an already-run frame is only re-acked.
func TestDroppedConnectionRedeliversUnderTheSameFrameIDAndRunsOnce(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	b.client.setMode(ackNever)
	msg, _ := s.post("alice", conv, "drop-1", "mid-flight")
	await(t, b.client.dropped(), "B to lose its connection")
	first := b.client.frameIDsSeen()
	if len(first) != 1 || b.client.invocations(msg.ID) != 0 {
		t.Fatalf("after the drop B saw frames %v and ran %d times, want one frame and no run", first, b.client.invocations(msg.ID))
	}
	if rows := s.deliveryRows(msg.ID, b.RuntimeID); len(rows) != 1 || rows[0].Status != "sent" {
		t.Fatalf("after the drop B's deliveries = %+v, want one sent and unacked", rows)
	}

	b.client.setMode(ackNormally)
	b.client.connect()
	if got := b.client.nextFrame(); got != first[0] {
		t.Fatalf("resent frame id = %s, want the original %s", got, first[0])
	}
	s.collectAcks(2)
	if n := b.client.invocations(msg.ID); n != 1 {
		t.Fatalf("runtime B ran the message %d times after the resend, want 1", n)
	}

	// The ack was processed but the server sees the row as unacked again
	// (a duplicate push): same frame id, inbox hit, re-ack, no second run.
	if _, err := s.pool.Exec(t.Context(),
		`UPDATE message_deliveries SET status = 'sent', acknowledged_at = NULL WHERE message_id = $1 AND runtime_id = $2`,
		msg.ID, b.RuntimeID); err != nil {
		t.Fatal(err)
	}
	b.client.crash()
	b.client.connect()
	if got := b.client.nextFrame(); got != first[0] {
		t.Fatalf("duplicate frame id = %s, want %s", got, first[0])
	}
	s.collectAcks(1)
	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times after a duplicate frame, want 1", n)
	}
	if n := b.client.copies(first[0]); n != 3 {
		t.Errorf("runtime B saw the frame %d times, want 3", n)
	}
	if rows := s.deliveryRows(msg.ID, b.RuntimeID); len(rows) != 1 || rows[0].Status != "acknowledged" {
		t.Errorf("B's deliveries = %+v, want one acknowledged", rows)
	}
}

// The sweeper re-pushes a delivery whose ack never came while the runtime
// stayed connected; the frame id is unchanged and the adapter runs once.
func TestSweeperRepushUsesTheSameFrameIDAndRunsOnce(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	b.client.setMode(ackMute)
	msg, _ := s.post("alice", conv, "sweep-1", "unacked")
	first := b.client.nextFrame()
	s.collectAcks(1) // runtime A's; B has not acked

	if _, err := s.pool.Exec(t.Context(),
		`UPDATE message_deliveries SET last_sent_at = now() - interval '1 minute' WHERE message_id = $1 AND runtime_id = $2`,
		msg.ID, b.RuntimeID); err != nil {
		t.Fatal(err)
	}
	b.client.setMode(ackNormally)
	res, err := s.sweeper.SweepOnce(t.Context())
	if err != nil || res.Requeued != 1 {
		t.Fatalf("SweepOnce = %+v, %v; want one requeued", res, err)
	}

	if got := b.client.nextFrame(); got != first {
		t.Fatalf("re-pushed frame id = %s, want %s", got, first)
	}
	s.collectAcks(1)
	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
}

// A message.created event delivered to the router a second time (NATS
// redelivery or a dead-letter replay) adds no deliveries and no adapter call.
func TestRedeliveredMessageCreatedEventRoutesNothingNew(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	msg, _ := s.post("alice", conv, "dup-1", "routed once")
	b.client.nextFrame()
	s.collectAcks(2)

	var payload []byte
	if err := s.pool.QueryRow(t.Context(),
		`SELECT payload::text FROM outbox_events WHERE event_type = 'message.created' AND aggregate_id = $1`, msg.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var env contracts.Envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		t.Fatal(err)
	}
	env.ID = uuid.NewString()
	replay, _ := json.Marshal(env)
	if err := s.bus.Client.Publish(t.Context(), events.Subject("message.created"), env.ID, replay); err != nil {
		t.Fatal(err)
	}
	next, _ := s.post("alice", conv, "dup-2", "sentinel")

	// The router handles events in order, so B's frame for the sentinel
	// means the replay was handled before it.
	b.client.nextFrame()
	s.collectAcks(2)

	if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1`, msg.ID); n != 3 {
		t.Errorf("deliveries for the replayed message = %d, want 3 (A, B, bob)", n)
	}
	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the replayed message %d times, want 1", n)
	}
	if n := b.client.invocations(next.ID); n != 1 {
		t.Errorf("runtime B ran the sentinel %d times, want 1", n)
	}
}

// Revoking a runtime closes its connection with 4004 and it cannot get back
// in: the refresh credential no longer exchanges and its old access token is
// refused at the upgrade.
func TestRevokedRuntimeCannotReconnect(t *testing.T) {
	s := newStack(t)
	b := s.registerConnected("runtime-b")

	if err := s.rts.RevokeRuntime(t.Context(), s.alice, b.RuntimeID); err != nil {
		t.Fatal(err)
	}
	await(t, b.client.dropped(), "B to lose its connection")
	if got := b.client.closeStatus(); got != gateway.StatusRevoked {
		t.Errorf("close code = %d, want %d", got, gateway.StatusRevoked)
	}

	if _, err := s.rts.Exchange(t.Context(), b.RefreshCredential); err == nil {
		t.Error("the revoked runtime's refresh credential still exchanges")
	}
	_, resp, err := websocket.Dial(within(t), s.wsURL(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + b.client.lastToken()}},
	})
	if resp != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("reconnect with the old access token = %v, %v; want 401", resp, err)
	}
}
