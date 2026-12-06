//go:build integration

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/outbox"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/platform/natstest"
)

// Real faults for MSG-014: a Postgres link cut by a TCP proxy, a NATS server
// process stopped and started, and a relay worker whose database session dies
// part way through a batch. The faults fire at statements and events the test
// observes, so nothing sleeps or polls.

// queryHook runs for every query a pool executes. conn is the connection the
// query runs on.
type queryHook func(ctx context.Context, conn *pgx.Conn, sql string)

type hookTracer struct{ hook atomic.Pointer[queryHook] }

func (h *hookTracer) set(f queryHook) { h.hook.Store(&f) }

func (h *hookTracer) TraceQueryStart(ctx context.Context, conn *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if f := h.hook.Load(); f != nil {
		(*f)(ctx, conn, d.SQL)
	}
	return ctx
}

func (h *hookTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// writeWatcher finds the transaction that creates a message: it remembers the
// connections that ran INSERT INTO messages and calls fire once, at the first
// statement that matches stage on such a connection, before that statement is
// sent.
type writeWatcher struct {
	mu      sync.Mutex
	writing map[*pgx.Conn]bool
	armed   bool
	stage   string
	fire    func()
}

func (w *writeWatcher) arm(stage string, fire func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.armed, w.stage, w.fire = true, stage, fire
	w.writing = map[*pgx.Conn]bool{}
}

func (w *writeWatcher) hook(_ context.Context, conn *pgx.Conn, sql string) {
	w.mu.Lock()
	lower := strings.ToLower(sql)
	if !w.armed {
		w.mu.Unlock()
		return
	}
	if strings.Contains(lower, "insert into messages") {
		w.writing[conn] = true
	}
	hit := w.writing[conn] && strings.Contains(lower, w.stage)
	fire := w.fire
	if hit {
		w.armed = false
	}
	w.mu.Unlock()
	if hit {
		fire()
	}
}

// postStatus is s.post without t.Fatal, so it can run off the test goroutine.
func (s *stack) postStatus(who string, conv uuid.UUID, key, content string) int {
	raw, _ := json.Marshal(map[string]any{"content": content, "message_type": "text"})
	req, err := http.NewRequestWithContext(s.t.Context(), http.MethodPost,
		s.srv.URL+"/api/v1/conversations/"+conv.String()+"/messages", bytes.NewReader(raw))
	if err != nil {
		return -1
	}
	req.Header.Set("Authorization", "Bearer "+who)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(messages.IdempotencyKeyHeader, key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return -1
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// retryUntilWritten repeats a POST with the same key until the API answers
// 200 or 201. A pooled connection that died with the cut fails its first use,
// so the retry is bounded by attempts, not by time.
func (s *stack) retryUntilWritten(conv uuid.UUID, key, content string) int {
	s.t.Helper()
	code := 0
	for attempt := 0; attempt < 5; attempt++ {
		if code = s.postStatus("alice", conv, key, content); code == http.StatusCreated || code == http.StatusOK {
			return code
		}
	}
	s.t.Fatalf("no successful POST with key %q after the fault cleared: last status %d", key, code)
	return code
}

func (s *stack) messageCount(conv uuid.UUID) int {
	s.t.Helper()
	return s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1`, conv)
}

func newPostgresFaultStack(t *testing.T) (*stack, *dbtest.Faulty, *writeWatcher) {
	t.Helper()
	tracer := &hookTracer{}
	watcher := &writeWatcher{}
	tracer.set(watcher.hook)
	faulty := dbtest.NewBehindProxy(t, tracer)
	return newStackWith(t, natstest.New(t), nil, faulty, true), faulty, watcher
}

// The Postgres link is cut after the message row and its outbox row are
// written but before the transaction commits. The write must leave nothing
// behind, and the same Idempotency-Key retried on the restored link creates
// the message once.
func TestPostgresLinkCutMidWriteRollsBackAndRetryCreatesOnce(t *testing.T) {
	s, faulty, watcher := newPostgresFaultStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	cut := make(chan error, 1)
	watcher.arm("insert into outbox_events", func() { cut <- faulty.Proxy.Disable(s.t.Context()) })

	status := make(chan int, 1)
	go func() { status <- s.postStatus("alice", conv, "cut-1", "written while the link dropped") }()
	if err := await(t, cut, "the link to be cut mid-write"); err != nil {
		t.Fatalf("cut the Postgres link: %v", err)
	}
	if code := await(t, status, "the interrupted POST to return"); code < 500 {
		t.Fatalf("interrupted POST = %d, want a 5xx or a dropped request", code)
	}

	if n := s.messageCount(conv); n != 0 {
		t.Errorf("messages after the cut = %d, want 0", n)
	}
	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE event_type = 'message.created'`); n != 0 {
		t.Errorf("message.created outbox rows after the cut = %d, want 0", n)
	}

	if err := faulty.Proxy.Enable(s.t.Context()); err != nil {
		t.Fatalf("restore the Postgres link: %v", err)
	}
	s.retryUntilWritten(conv, "cut-1", "written while the link dropped")
	m := s.mustFindMessage(conv)

	b.client.nextFrame()
	s.collectAcks(2)

	if n := s.messageCount(conv); n != 1 {
		t.Errorf("messages after the retry = %d, want 1", n)
	}
	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE event_type = 'message.created'`); n != 1 {
		t.Errorf("message.created outbox rows after the retry = %d, want 1", n)
	}
	if n := b.client.invocations(m); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
}

// The Postgres link is cut after the COMMIT reached the server but before its
// answer got back. The API sees an error although the message exists. The
// retry with the same key must return the stored message, not make a second.
func TestPostgresCommitAnswerLostRetryDoesNotDuplicate(t *testing.T) {
	s, faulty, watcher := newPostgresFaultStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	ctx := s.t.Context()
	listener, err := pgx.ConnectConfig(ctx, faulty.Direct.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close(context.Background()) })
	mustExec(t, s, `CREATE FUNCTION e2e_notify_message() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN PERFORM pg_notify('e2e_message', NEW.id::text); RETURN NEW; END $$`)
	mustExec(t, s, `CREATE TRIGGER e2e_notify AFTER INSERT ON messages FOR EACH ROW EXECUTE FUNCTION e2e_notify_message()`)
	if _, err := listener.Exec(ctx, `LISTEN e2e_message`); err != nil {
		t.Fatal(err)
	}

	blackholed := make(chan error, 1)
	watcher.arm("commit", func() { blackholed <- faulty.Proxy.Blackhole(ctx) })

	status := make(chan int, 1)
	go func() { status <- s.postStatus("alice", conv, "lost-1", "committed, answer lost") }()
	if err := await(t, blackholed, "the replies to be swallowed before COMMIT"); err != nil {
		t.Fatalf("blackhole the Postgres link: %v", err)
	}
	note, err := listener.WaitForNotification(within(t))
	if err != nil {
		t.Fatalf("wait for the commit: %v", err)
	}
	if err := faulty.Proxy.Disable(ctx); err != nil {
		t.Fatal(err)
	}
	if code := await(t, status, "the POST with the lost answer to return"); code < 500 {
		t.Fatalf("POST with the lost commit answer = %d, want a 5xx or a dropped request", code)
	}
	if err := faulty.Proxy.Heal(ctx); err != nil {
		t.Fatal(err)
	}
	if err := faulty.Proxy.Enable(ctx); err != nil {
		t.Fatal(err)
	}

	if n := s.messageCount(conv); n != 1 {
		t.Fatalf("messages after the lost answer = %d, want 1 (the commit reached the server)", n)
	}
	if code := s.retryUntilWritten(conv, "lost-1", "committed, answer lost"); code != http.StatusOK {
		t.Errorf("retry = %d, want 200 (the stored message)", code)
	}
	m := s.mustFindMessage(conv)
	if m.String() != note.Payload {
		t.Errorf("stored message %s, committed message %s", m, note.Payload)
	}

	b.client.nextFrame()
	s.collectAcks(2)

	if n := s.messageCount(conv); n != 1 {
		t.Errorf("messages after the retry = %d, want 1", n)
	}
	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE event_type = 'message.created'`); n != 1 {
		t.Errorf("message.created outbox rows = %d, want 1", n)
	}
	if n := b.client.invocations(m); n != 1 {
		t.Errorf("runtime B ran the message %d times, want 1", n)
	}
}

func (s *stack) mustFindMessage(conv uuid.UUID) uuid.UUID {
	s.t.Helper()
	var id uuid.UUID
	if err := s.pool.QueryRow(s.t.Context(), `SELECT id FROM messages WHERE conversation_id = $1`, conv).Scan(&id); err != nil {
		s.t.Fatalf("the one message of %s: %v", conv, err)
	}
	return id
}

// The NATS server process is stopped with messages in flight and others
// written while it is down, then started again on its file store. The stream
// and the durable consumer survive, the relay and consumers reconnect, and
// every message is routed and run exactly once.
func TestNATSServerRestartLosesAndDuplicatesNothing(t *testing.T) {
	bus, proxy := natstest.NewBehindProxy(t)
	s := newStackOn(t, bus, proxy)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	sent := []postedMessage{}
	post := func(key, content string) {
		m, code := s.post("alice", conv, key, content)
		if code != http.StatusCreated {
			t.Fatalf("POST %s = %d, want 201", key, code)
		}
		sent = append(sent, m)
	}
	post("restart-1", "before the restart")
	post("restart-2", "in flight at the restart")

	if err := proxy.StopServer(s.t.Context()); err != nil {
		t.Fatalf("stop NATS: %v", err)
	}
	post("restart-3", "written while NATS is down")
	if err := proxy.StartServer(s.t.Context()); err != nil {
		t.Fatalf("start NATS: %v", err)
	}
	post("restart-4", "after the restart")

	for range sent {
		b.client.nextFrame()
	}
	s.collectAcks(2 * len(sent))

	for _, m := range sent {
		if n := b.client.invocations(m.ID); n != 1 {
			t.Errorf("runtime B ran message %d %d times, want 1", m.SequenceNumber, n)
		}
		if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, m.ID); n != 2 {
			t.Errorf("message %d has %d runtime deliveries, want 2", m.SequenceNumber, n)
		}
	}
	if got := len(b.client.frameIDsSeen()); got != len(sent) {
		t.Errorf("runtime B received %d frames, want %d", got, len(sent))
	}
}

// A relay worker is killed part way through a batch: its database session
// dies after some of the batch is on the stream and before any row is marked
// published. A second pass publishes the whole batch again; the stream drops
// the repeats by message id, and no runtime runs a message twice.
func TestRelayKilledMidBatchIsFinishedByAnotherPassWithoutDuplicates(t *testing.T) {
	bus := natstest.New(t)
	s := newStackWith(t, bus, nil, nil, false)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	var sent []postedMessage
	for _, key := range []string{"batch-1", "batch-2", "batch-3", "batch-4", "batch-5"} {
		m, code := s.post("alice", conv, key, "queued behind a dead relay "+key)
		if code != http.StatusCreated {
			t.Fatalf("POST %s = %d, want 201", key, code)
		}
		sent = append(sent, m)
	}
	pending := s.countRows(`SELECT count(*) FROM outbox_events WHERE published_at IS NULL`)
	if pending < 4 {
		t.Fatalf("pending outbox rows = %d, want a batch of at least 4", pending)
	}

	var claimPID atomic.Uint32
	tracer := &hookTracer{}
	tracer.set(func(_ context.Context, conn *pgx.Conn, sql string) {
		if strings.Contains(sql, "SKIP LOCKED") && strings.Contains(sql, "outbox_events") {
			claimPID.Store(conn.PgConn().PID())
		}
	})
	cfg := s.pool.Config()
	cfg.ConnConfig.Tracer = tracer
	workerPool, err := pgxpool.NewWithConfig(s.t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(workerPool.Close)

	killAfter := pending / 2
	killed := &killingPublisher{inner: bus.Client, after: killAfter, kill: func() {
		mustExec(t, s, `SELECT pg_terminate_backend($1)`, int32(claimPID.Load()))
	}}
	workerCtx, hardKill := context.WithCancel(s.t.Context())
	t.Cleanup(hardKill)
	passDone := make(chan error, 1)
	go func() {
		_, err := outbox.NewRelay(workerPool, killed, outbox.Config{}).PublishPending(workerCtx)
		passDone <- err
	}()
	if err := await(t, passDone, "the killed relay pass to end"); err == nil {
		t.Fatal("the killed relay pass reported success")
	}
	hardKill()

	if n := s.countRows(`SELECT count(*) FROM outbox_events WHERE published_at IS NULL`); n != pending {
		t.Errorf("unpublished rows after the kill = %d, want %d: the dead worker marked nothing", n, pending)
	}
	if got := s.streamMessages(); got != uint64(killAfter) {
		t.Fatalf("stream holds %d events after the kill, want %d published before it", got, killAfter)
	}

	second := outbox.NewRelay(s.pool, bus.Client, outbox.Config{})
	n, err := second.PublishPending(s.t.Context())
	if err != nil || n != pending {
		t.Fatalf("second pass published %d, %v; want %d", n, err, pending)
	}
	if got := s.streamMessages(); got != uint64(pending) {
		t.Errorf("stream holds %d events after the second pass, want %d: repeats must be dropped by message id", got, pending)
	}

	relayCtx, stopRelay := context.WithCancel(s.t.Context())
	relayDone := make(chan struct{})
	go func() { defer close(relayDone); _ = second.Run(relayCtx) }()
	t.Cleanup(func() { stopRelay(); <-relayDone })

	for range sent {
		b.client.nextFrame()
	}
	s.collectAcks(2 * len(sent))
	for _, m := range sent {
		if n := b.client.invocations(m.ID); n != 1 {
			t.Errorf("runtime B ran message %d %d times, want 1", m.SequenceNumber, n)
		}
		if n := s.countRows(`SELECT count(*) FROM message_deliveries WHERE message_id = $1 AND runtime_id IS NOT NULL`, m.ID); n != 2 {
			t.Errorf("message %d has %d runtime deliveries, want 2", m.SequenceNumber, n)
		}
	}
}

func (s *stack) streamMessages() uint64 {
	s.t.Helper()
	st, err := s.bus.JetStream.Stream(s.t.Context(), nats.Stream)
	if err != nil {
		s.t.Fatal(err)
	}
	info, err := st.Info(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return info.State.Msgs
}

// killingPublisher publishes `after` events, then runs kill and refuses the
// rest, as a worker that died at that point would.
type killingPublisher struct {
	inner outbox.Publisher
	after int
	kill  func()
	n     atomic.Int32
}

func (k *killingPublisher) Publish(ctx context.Context, subject, msgID string, data []byte) error {
	if int(k.n.Add(1)) > k.after {
		if int(k.n.Load()) == k.after+1 {
			k.kill()
		}
		return errors.New("worker killed")
	}
	return k.inner.Publish(ctx, subject, msgID, data)
}
