//go:build integration

package e2e_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

// ackWait is the router consumer's ack wait here. JetStream redelivers an
// unacked event after it; the test waits on the redelivery, not on a clock.
const ackWait = time.Second

// A worker that routed a message.created event and died before acking it:
// JetStream itself redelivers once the ack wait passes (attempt 2, reported by
// the server), the unique (message, recipient) constraint makes the second pass
// a no-op, and the runtimes still see one frame and run the adapter once.
func TestJetStreamRedeliversAnUnackedEventAndTheRuntimeRunsOnce(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	s.stopRouter()
	msg, code := s.post("alice", conv, "redeliver-1", "routed, never acked")
	if code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201", code)
	}

	spec := deliveries.ConsumerSpec(nil)
	spec.AckWait = ackWait
	cons, err := s.bus.JetStream.CreateOrUpdateConsumer(t.Context(), nats.Stream, jetstream.ConsumerConfig{
		Durable:        spec.Durable,
		FilterSubjects: spec.FilterSubjects,
		AckPolicy:      jetstream.AckExplicitPolicy,
		AckWait:        spec.AckWait,
		MaxDeliver:     spec.MaxDeliver + 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := cons.Next(jetstream.FetchMaxWait(waitFor))
	if err != nil {
		t.Fatalf("fetching the event: %v", err)
	}
	meta, err := first.Metadata()
	if err != nil || meta.NumDelivered != 1 {
		t.Fatalf("first delivery metadata = %+v, %v; want NumDelivered 1", meta, err)
	}
	if err := s.router.Handle(t.Context(), nats.Delivery{
		Subject: first.Subject(), EventID: first.Headers().Get(nats.HeaderEventID), Data: first.Data(), Attempt: 1,
	}); err != nil {
		t.Fatalf("routing the first attempt: %v", err)
	}
	b.client.nextFrame()
	s.collectAcks(2)

	attempts := make(chan int, 8)
	s.startRouterWith(spec, func(ctx context.Context, d nats.Delivery) error {
		err := s.router.Handle(ctx, d)
		attempts <- d.Attempt
		return err
	})
	if got := await(t, attempts, "JetStream to redeliver the unacked event"); got != 2 {
		t.Fatalf("redelivered attempt = %d, want 2", got)
	}

	sentinel, _ := s.post("alice", conv, "redeliver-2", "sentinel")
	b.client.nextFrame()
	s.collectAcks(2)

	if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, msg.ID); n != 2 {
		t.Errorf("runtime deliveries = %d, want 2", n)
	}
	if got := len(b.client.frameIDsSeen()); got != 2 {
		t.Errorf("runtime B received %d frames, want 2 (message and sentinel)", got)
	}
	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
	if n := b.client.invocations(sentinel.ID); n != 1 {
		t.Errorf("runtime B ran the sentinel %d times, want 1", n)
	}
}

// The socket is cut, not closed: no close frame reaches either end. B had
// received and run the message but its ack never left. After the reconnect the
// server resends the unacked frame under its original id and the inbox drops
// the duplicate, and a message sent during the cut arrives too.
func TestCutConnectionReconnectsAndReplaysWithoutLossOrDuplicateRuns(t *testing.T) {
	s := newStack(t)
	a := s.registerConnected("runtime-a")
	b := s.register("runtime-b")
	proxy := newCutProxy(t, s.srv.Listener.Addr().String())
	b.client.serverURL = proxy.URL()
	b.client.connect()
	b.agent = s.agentID(b)
	conv := s.conversation(a.agent, b.agent)

	b.client.setMode(ackMute)
	first, _ := s.post("alice", conv, "cut-1", "before the cut")
	frame := b.client.nextFrame()
	s.collectAcks(1)
	if n := b.client.invocations(first.ID); n != 1 {
		t.Fatalf("runtime B ran the message %d times before the cut, want 1", n)
	}
	if rows := s.deliveryRows(first.ID, b.RuntimeID); len(rows) != 1 || rows[0].Status != "sent" {
		t.Fatalf("B's deliveries before the cut = %+v, want one sent and unacked", rows)
	}

	proxy.Cut()
	await(t, b.client.dropped(), "B to notice the cut")
	if got := b.client.closeStatus(); got != -1 {
		t.Errorf("close status after the cut = %d, want -1 (no close frame)", got)
	}
	during, _ := s.post("alice", conv, "cut-2", "during the cut")

	b.client.setMode(ackNormally)
	b.client.connect()
	if got := b.client.nextFrame(); got != frame {
		t.Fatalf("replayed frame id = %s, want the original %s", got, frame)
	}
	b.client.nextFrame()
	s.collectAcks(3) // A's for the second message, B's for both

	for _, msg := range []postedMessage{first, during} {
		if n := b.client.invocations(msg.ID); n != 1 {
			t.Errorf("runtime B ran message %s %d times, want 1", msg.ID, n)
		}
		if rows := s.deliveryRows(msg.ID, b.RuntimeID); len(rows) != 1 || rows[0].Status != "acknowledged" {
			t.Errorf("B's deliveries for %s = %+v, want one acknowledged", msg.ID, rows)
		}
	}
	if n := b.client.copies(frame); n != 2 {
		t.Errorf("runtime B saw the first frame %d times, want 2 (original and replay)", n)
	}
}
