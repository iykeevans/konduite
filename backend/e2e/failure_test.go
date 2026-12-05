//go:build integration

package e2e_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/platform/natstest"
)

// The failure suite (MSG-014). Each case injects one fault into the M1 stack
// and asserts the invariants: no lost message, no second adapter run, no
// second delivery. Faults are injected at points the test controls (router
// stopped, handler failed after commit, transaction aborted by a trigger,
// connections terminated, rows aged past a TTL), so nothing sleeps or polls.

// Worker killed while a message is queued: the router is down when the
// message is written, so the event waits in the stream and the restarted
// router routes it exactly once.
func TestRouterKilledBeforeRoutingRoutesOnceOnRestart(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	s.stopRouter()
	msg, code := s.post("alice", conv, "killed-1", "queued while the worker was down")
	if code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201", code)
	}
	s.startRouter(s.router.Handle)

	b.client.nextFrame()
	s.collectAcks(2)

	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
	if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, msg.ID); n != 2 {
		t.Errorf("runtime deliveries = %d, want 2 (A and B)", n)
	}
}

// Consumer crash after commit, before ack: the router writes the deliveries,
// the handler then fails as if the process died before acking. NATS redelivers
// the event; the unique (message, recipient) constraint makes the second pass a
// no-op, so the runtime still gets one frame and runs the adapter once.
func TestRouterCrashAfterCommitBeforeAckRoutesOnce(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	var crashNext atomic.Bool
	handled := make(chan string, 8)
	s.stopRouter()
	s.startRouter(func(ctx context.Context, d nats.Delivery) error {
		err := s.router.Handle(ctx, d)
		if err == nil && crashNext.CompareAndSwap(true, false) {
			err = errors.New("worker crashed after commit, before ack")
		}
		handled <- d.EventID
		return err
	})

	crashNext.Store(true)
	msg, code := s.post("alice", conv, "crash-1", "committed then crashed")
	if code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201", code)
	}
	await(t, handled, "the first, failed routing attempt")
	await(t, handled, "the redelivered routing attempt")

	// Routing is in order, so the sentinel's frame and acks mean any duplicate
	// push for the first attempt would already have been sent.
	sentinel, _ := s.post("alice", conv, "crash-2", "sentinel")
	b.client.nextFrame()
	b.client.nextFrame()
	s.collectAcks(4)

	if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, msg.ID); n != 2 {
		t.Errorf("runtime deliveries = %d, want 2", n)
	}
	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
	if n := b.client.invocations(sentinel.ID); n != 1 {
		t.Errorf("runtime B ran the sentinel %d times, want 1", n)
	}
	if got := len(b.client.frameIDsSeen()); got != 2 {
		t.Errorf("runtime B received %d frames, want 2", got)
	}
}

// A malformed message.created event is dead-lettered on its first attempt and
// does not block the events behind it.
func TestPoisonEventIsDeadLetteredAndTheQueueKeepsMoving(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	if err := s.bus.Client.Publish(s.t.Context(), events.Subject("message.created"), uuid.NewString(), []byte("{not json")); err != nil {
		t.Fatal(err)
	}
	after, code := s.post("alice", conv, "poison-2", "after the poison")
	if code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201", code)
	}

	b.client.nextFrame()
	s.collectAcks(2)

	if n := b.client.invocations(after.ID); n != 1 {
		t.Errorf("runtime B ran the message after the poison %d times, want 1", n)
	}
	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1`, conv); n != 1 {
		t.Errorf("messages = %d, want 1: the poison event must not create one", n)
	}
	dead, err := s.bus.Client.DeadLetters(s.t.Context(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dead) != 1 || dead[0].Subject != events.Subject("message.created") {
		t.Errorf("dead letters = %+v, want one message.created entry", dead)
	}
}

// A transaction aborted after the message row is written leaves nothing
// behind: no message, no outbox row, no delivery. The same Idempotency-Key
// retried after the fault clears creates the message exactly once.
func TestAbortedTransactionLeavesNoRowsAndRetryCreatesOnce(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	mustExec(t, s, `CREATE FUNCTION e2e_abort_on_marker() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN IF NEW.content = 'abort-me' THEN RAISE EXCEPTION 'injected abort'; END IF; RETURN NEW; END $$`)
	mustExec(t, s, `CREATE TRIGGER e2e_abort BEFORE INSERT ON messages FOR EACH ROW EXECUTE FUNCTION e2e_abort_on_marker()`)

	path := "/conversations/" + conv.String() + "/messages"
	body := map[string]any{"content": "abort-me", "message_type": "text"}
	headers := map[string]string{messages.IdempotencyKeyHeader: "abort-1"}
	if code := s.api("alice", http.MethodPost, path, body, headers, nil); code < 500 {
		t.Fatalf("POST with the fault = %d, want a 5xx", code)
	}
	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1`, conv); n != 0 {
		t.Errorf("messages after the abort = %d, want 0", n)
	}
	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE event_type = 'message.created'`); n != 0 {
		t.Errorf("message.created outbox rows after the abort = %d, want 0", n)
	}

	mustExec(t, s, `DROP TRIGGER e2e_abort ON messages`)
	retried, code := s.post("alice", conv, "abort-1", "abort-me")
	if code != http.StatusCreated {
		t.Fatalf("retry = %d, want 201", code)
	}
	b.client.nextFrame()
	s.collectAcks(2)

	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1`, conv); n != 1 {
		t.Errorf("messages after the retry = %d, want 1", n)
	}
	if n := b.client.invocations(retried.ID); n != 1 {
		t.Errorf("runtime B ran the retried message %d times, want 1", n)
	}
}

// Database connections are cut between requests, as in a failover. The
// writer retries with the same Idempotency-Key until it gets a response; the
// message is still created once and routed once.
func TestDatabaseConnectionsDroppedRetryCreatesOnce(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)
	path := "/conversations/" + conv.String() + "/messages"
	body := map[string]any{"content": "failover", "message_type": "text"}
	headers := map[string]string{messages.IdempotencyKeyHeader: "failover-1"}

	mustExec(t, s, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()`)

	code := 0
	for attempt := 0; attempt < 3 && code != http.StatusCreated && code != http.StatusOK; attempt++ {
		code = s.api("alice", http.MethodPost, path, body, headers, nil)
	}
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("no successful POST after the connections were cut: last status %d", code)
	}
	m, code := s.post("alice", conv, "failover-1", "failover")
	if code != http.StatusOK {
		t.Fatalf("final retry = %d, want 200 (original)", code)
	}

	b.client.nextFrame()
	s.collectAcks(2)

	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1`, conv); n != 1 {
		t.Errorf("messages = %d, want 1", n)
	}
	if n := b.client.invocations(m.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
}

// A runtime offline past the pending TTL: the sweeper fails its pending
// delivery and enqueues message.delivery_failed. On reconnect the expired
// message is never pushed, while later messages still are.
func TestExpiredPendingDeliveryIsFailedAndNeverPushed(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	b.client.crash()
	msg, code := s.post("alice", conv, "expire-1", "held too long")
	if code != http.StatusCreated {
		t.Fatalf("POST = %d, want 201", code)
	}
	s.collectAcks(1) // runtime A's; routing for B is done once A's ack is out

	mustExec(t, s, `UPDATE message_deliveries SET created_at = now() - interval '8 days'
		WHERE message_id = $1 AND runtime_id = $2 AND status = 'pending'`, msg.ID, b.RuntimeID)
	res, err := s.sweeper.SweepOnce(s.t.Context())
	if err != nil || res.Failed != 1 || res.Requeued != 0 {
		t.Fatalf("SweepOnce = %+v, %v; want one failed, none requeued", res, err)
	}
	if rows := s.deliveryRows(msg.ID, b.RuntimeID); len(rows) != 1 || rows[0].Status != "failed" {
		t.Errorf("B's delivery = %+v, want failed", rows)
	}
	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE event_type = 'message.delivery_failed' AND aggregate_id = $1`, msg.ID); n != 1 {
		t.Errorf("message.delivery_failed outbox rows = %d, want 1", n)
	}

	b.client.connect()
	later, _ := s.post("alice", conv, "expire-2", "after the reconnect")
	b.client.nextFrame()
	s.collectAcks(2)

	if n := b.client.invocations(msg.ID); n != 0 {
		t.Errorf("runtime B ran the expired message %d times, want 0", n)
	}
	if n := b.client.invocations(later.ID); n != 1 {
		t.Errorf("runtime B ran the later message %d times, want 1", n)
	}
	if got := len(b.client.frameIDsSeen()); got != 1 {
		t.Errorf("runtime B received %d frames, want 1 (the later message only)", got)
	}
}

func mustExec(t *testing.T, s *stack, query string, args ...any) {
	t.Helper()
	if _, err := s.pool.Exec(s.t.Context(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// The link to NATS goes down after the message is committed and comes back on
// the same address. The outbox relay retries its failed pass with backoff until
// the stream accepts the event, so the message is routed exactly once.
func TestNATSOutageAfterCommitRoutesOnce(t *testing.T) {
	bus, proxy := natstest.NewBehindProxy(t)
	s := newStackOn(t, bus, proxy)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	if err := proxy.Disable(s.t.Context()); err != nil {
		t.Fatalf("cut the NATS link: %v", err)
	}
	msg, code := s.post("alice", conv, "nats-1", "committed during the outage")
	if code != http.StatusCreated {
		t.Fatalf("POST during the NATS outage = %d, want 201", code)
	}
	if err := proxy.Enable(s.t.Context()); err != nil {
		t.Fatalf("restore the NATS link: %v", err)
	}

	b.client.nextFrame()
	s.collectAcks(2)

	if n := b.client.invocations(msg.ID); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
	if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, msg.ID); n != 2 {
		t.Errorf("runtime deliveries = %d, want 2", n)
	}
}
