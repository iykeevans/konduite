//go:build integration

package e2e_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iykeevans/konduite/backend/internal/agents"
	"github.com/iykeevans/konduite/backend/internal/api"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/blockers"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/decisions"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/executions"
	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/outbox"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/platform/natstest"
	"github.com/iykeevans/konduite/backend/internal/presence"
	"github.com/iykeevans/konduite/backend/internal/realtime"
	"github.com/iykeevans/konduite/backend/internal/runtimeauth"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/backend/internal/tasks"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
	"github.com/iykeevans/konduite/runtime/runtimetest"
)

// waitFor bounds every wait. Nothing in the gate sleeps or polls: it blocks
// on a channel or a socket read under this deadline.
const waitFor = 20 * time.Second

func within(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	t.Cleanup(cancel)
	return ctx
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	select {
	case v := <-ch:
		return v
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func runtimeVerifier(svc *runtimes.Service) agents.RuntimeVerifier {
	return func(ctx context.Context, token string) (agents.Runtime, error) {
		c, err := svc.VerifyActive(ctx, token)
		return agents.Runtime{ID: c.RuntimeID, WorkspaceID: c.WorkspaceID}, err
	}
}

type tokenVerifier map[string]auth.Principal

func (v tokenVerifier) Verify(_ context.Context, token string) (auth.Principal, error) {
	p, ok := v[token]
	if !ok {
		return auth.Principal{}, auth.ErrInvalidToken
	}
	return p, nil
}

// connectedPusher is the production pusher plus a signal that a runtime's
// connection is fully set up (hello accepted, subscribed, push loop started).
type connectedPusher struct {
	*deliveries.Pusher
	connected chan uuid.UUID
}

func (p connectedPusher) Connected(ctx context.Context, c *gateway.Conn) {
	p.Pusher.Connected(ctx, c)
	p.connected <- c.RuntimeID
}

// stack is the platform under test: Postgres and NATS in containers, the
// API router with the runtime gateway on an httptest server, and the worker
// pieces (outbox relay, message router consumer, delivery sweeper) running
// in-process. Wiring mirrors cmd/api and cmd/worker.
type stack struct {
	t       *testing.T
	pool    *pgxpool.Pool
	bus     *natstest.Server
	proxy   *natstest.Proxy
	srv     *httptest.Server
	rts     *runtimes.Service
	sweeper *deliveries.Sweeper
	router  *deliveries.Router
	// stopRouter stops the message router consumer and waits for it to exit.
	stopRouter func()
	connected  chan uuid.UUID
	acks       chan contracts.MessageAcknowledged
	// updates carries agent_execution.updated events off the bus. A full
	// channel drops the event, so a test that does not read it never blocks.
	updates chan contracts.AgentExecutionUpdated

	workspace uuid.UUID
	alice     auth.Principal
	bob       auth.Principal
}

func newStack(t *testing.T) *stack {
	t.Helper()
	return newStackOn(t, natstest.New(t), nil)
}

// newStackOn builds the stack on a given bus. proxy, when set, controls the
// link between the stack and the bus.
func newStackOn(t *testing.T, bus *natstest.Server, proxy *natstest.Proxy) *stack {
	t.Helper()
	return newStackWith(t, bus, proxy, nil, true)
}

// newStackWith is newStackOn with an optional database behind a fault proxy.
// The code under test uses faulty.App; s.pool and the runtimes' lookups use
// faulty.Direct, so assertions work while the link is cut. withRelay false
// leaves the outbox relay to the test.
func newStackWith(t *testing.T, bus *natstest.Server, proxy *natstest.Proxy, faulty *dbtest.Faulty, withRelay bool) *stack {
	t.Helper()
	ctx := t.Context()
	var pool, app *pgxpool.Pool
	if faulty != nil {
		pool, app = faulty.Direct, faulty.App
	} else {
		pool = dbtest.New(t)
		app = pool
	}
	if err := bus.Client.EnsureStreams(ctx); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(pool)
	az := authz.NewWithProjects(authz.StoreMemberships(q),
		authz.WithGrants(auth.KindAgent, authz.StoreGrants(q)),
		authz.WithConversationParticipants(authz.StoreParticipants(q)))

	s := &stack{
		t: t, pool: pool, bus: bus, proxy: proxy,
		connected: make(chan uuid.UUID, 32),
		acks:      make(chan contracts.MessageAcknowledged, 32),
		updates:   make(chan contracts.AgentExecutionUpdated, 256),
		alice:     auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		bob:       auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
	}
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"acme-"+uuid.NewString()[:8], s.alice.ID).Scan(&s.workspace); err != nil {
		t.Fatal(err)
	}
	// The gate measures delivery, not approval. Approval-first holds every
	// delivery in a workspace or runtime that has not opted into auto (ADR-009),
	// so the gate runs in the configuration that opts in on both sides. The
	// approval path has its own unit and integration tests.
	if _, err := pool.Exec(ctx, `INSERT INTO execution_policies (workspace_id, mode) VALUES ($1, 'auto')`, s.workspace); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		user uuid.UUID
		role string
	}{{s.alice.ID, "owner"}, {s.bob.ID, "developer"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`,
			s.workspace, m.user, m.role); err != nil {
			t.Fatal(err)
		}
	}

	s.rts = runtimes.NewService(runtimes.NewPostgresRepository(app), az, key)
	conversationService := conversations.NewService(conversations.NewPostgresRepository(app), az)
	pusher := connectedPusher{Pusher: deliveries.NewPusher(app, nil), connected: s.connected}
	mux := gateway.NewMux()
	mux.Handle(deliveries.FrameEventAck, deliveries.NewAcknowledger(app).HandleEventAck)
	executionService := executions.NewService(executions.NewPostgresRepository(app), conversationService, messages.NewPostgresRepository(app), az)
	mux.Handle(executions.FrameStatus, executionService.HandleStatus)
	acknowledger := deliveries.NewAcknowledger(app)
	mux.Handle(deliveries.FrameReconcile, func(ctx context.Context, c *gateway.Conn, f contracts.Frame) error {
		if err := acknowledger.HandleReconcile(ctx, c, f); err != nil {
			return err
		}
		return executionService.HandleReconcile(ctx, c, f)
	})
	presenceService := presence.NewService(app, presence.DefaultTimeout)
	mux.Handle(presence.FrameHeartbeat, presenceService.HandleHeartbeat)
	gw := gateway.New(gateway.Config{
		Deliverer:   pusher,
		Receiver:    mux,
		Presence:    presenceService,
		Verify:      func(token string) (runtimes.Claims, error) { return runtimes.VerifyAccessToken(pub, token) },
		Agents:      agents.NewService(agents.NewPostgresRepository(app)),
		Subscriber:  bus.Client,
		Credentials: s.rts,
	})
	t.Cleanup(func() { _ = gw.Shutdown(context.Background()) })

	dashboard, err := realtime.New(realtime.Config{Tickets: realtime.NewTickets(time.Minute), Authz: az, Subscriber: bus.Client})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dashboard.Shutdown(context.Background()) })
	asOwner := runtimeauth.UserMiddleware(s.rts.VerifyActive)
	conversationHandler := conversations.NewHandler(conversationService)

	messageHandler := messages.NewHandler(messages.NewService(messages.NewPostgresRepository(app), conversationService))
	asAgent := runtimeauth.Middleware(s.rts.VerifyActive, runtimeauth.StoreAgents(q))
	s.srv = httptest.NewServer(api.NewRouter(api.Deps{
		Authenticate: auth.Middleware(tokenVerifier{"alice": s.alice, "bob": s.bob}),
		Routes: []func(chi.Router){
			conversationHandler.Routes,
			messageHandler.Routes,
			executions.NewHandler(executionService).Routes,
		},
		PublicRoutes: []func(chi.Router){
			runtimes.NewHandler(s.rts).TokenRoutes, messageHandler.RuntimeRoutes(asAgent),
			agents.NewHandler(agents.NewRegistry(agents.NewPostgresRegistryRepository(app), az), runtimeVerifier(s.rts)).RuntimeRoutes,
			tasks.NewHandler(tasks.NewService(tasks.NewPostgresRepository(app), az)).RuntimeRoutes(asAgent),
			blockers.NewHandler(blockers.NewService(blockers.NewPostgresRepository(app), az)).RuntimeRoutes(asAgent),
			decisions.NewHandler(decisions.NewService(decisions.NewPostgresRepository(app), az)).RuntimeRoutes(asAgent),
			gw.Routes, dashboard.Routes, runtimeauth.MeRoutes(asOwner),
			conversationHandler.OwnerRoutes(asOwner), messageHandler.OwnerRoutes(asOwner), dashboard.OwnerRoutes(asOwner),
		},
	}))
	t.Cleanup(s.srv.Close)

	s.sweeper = deliveries.NewSweeper(app, deliveries.SweepConfig{
		Interval: time.Hour, AckTimeout: 30 * time.Second, MaxAttempts: 5, PendingTTL: 7 * 24 * time.Hour,
	}, nil)

	unsub, err := bus.Client.Subscribe(events.Subject("message.acknowledged"), func(m nats.Msg) {
		env, err := validate.Event(m.Data)
		if err != nil {
			t.Errorf("message.acknowledged fails its schema: %v", err)
			return
		}
		var ev contracts.MessageAcknowledged
		if err := json.Unmarshal(env.Data, &ev); err != nil {
			t.Errorf("message.acknowledged data: %v", err)
			return
		}
		s.acks <- ev
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unsub() })

	unsubUpdates, err := bus.Client.Subscribe(events.Subject("agent_execution.updated"), func(m nats.Msg) {
		env, err := validate.Event(m.Data)
		if err != nil {
			t.Errorf("agent_execution.updated fails its schema: %v", err)
			return
		}
		var ev contracts.AgentExecutionUpdated
		if err := json.Unmarshal(env.Data, &ev); err != nil {
			t.Errorf("agent_execution.updated data: %v", err)
			return
		}
		select {
		case s.updates <- ev:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unsubUpdates() })

	var workers sync.WaitGroup
	run := func(name string, f func(context.Context) error) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := f(ctx); err != nil && ctx.Err() == nil {
				t.Errorf("%s exited: %v", name, err)
			}
		}()
	}
	if withRelay {
		run("outbox-relay", outbox.NewRelay(app, bus.Client, outbox.Config{}).Run)
	}
	s.router = deliveries.NewRouter(app, nil, deliveries.WithExecutionStarter(executions.NewRouteStarter()))
	s.startRouter(s.router.Handle)
	t.Cleanup(workers.Wait)
	return s
}

// startRouter runs the message router consumer until stopRouter. handle is
// the router's Handle, optionally wrapped for fault injection.
func (s *stack) startRouter(handle nats.Handler) {
	s.startRouterWith(deliveries.ConsumerSpec(nil), handle)
}

// startRouterWith is startRouter on a given consumer spec, for tests that
// shorten the ack wait.
func (s *stack) startRouterWith(spec nats.ConsumerSpec, handle nats.Handler) {
	ctx, cancel := context.WithCancel(s.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.bus.Client.Consume(ctx, spec, handle); err != nil && ctx.Err() == nil {
			s.t.Errorf("message-router exited: %v", err)
		}
	}()
	s.stopRouter = func() {
		cancel()
		await(s.t, done, "the message router to stop")
	}
	s.t.Cleanup(func() { cancel() })
}

func (s *stack) wsURL() string { return "ws" + s.srv.URL[len("http"):] + gateway.Path }

// api calls the REST API as a user. With out set, a non-2xx status fails the
// test and the response's data field is decoded into out.
//
//nolint:unparam // the verb stays a parameter so each call names it; only POST is used so far
func (s *stack) api(who, method, path string, body any, headers map[string]string, out any) int {
	s.t.Helper()
	return s.call(who, method, s.srv.URL+"/api/v1"+path, body, headers, out)
}

// call sends one request with token as the bearer credential, to url.
func (s *stack) call(token, method, url string, body any, headers map[string]string, out any) int {
	s.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(within(s.t), method, url, rd)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if out != nil {
		if resp.StatusCode >= 300 {
			s.t.Fatalf("%s %s = %d: %s", method, url, resp.StatusCode, raw)
		}
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || json.Unmarshal(env.Data, out) != nil {
			s.t.Fatalf("%s %s: bad body %s", method, url, raw)
		}
	}
	return resp.StatusCode
}

type postedMessage struct {
	ID             uuid.UUID `json:"id"`
	SequenceNumber int64     `json:"sequence_number"`
}

func (s *stack) post(who string, conv uuid.UUID, key, content string) (postedMessage, int) {
	s.t.Helper()
	var m postedMessage
	code := s.api(who, http.MethodPost, "/conversations/"+conv.String()+"/messages",
		map[string]any{"content": content, "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: key}, &m)
	return m, code
}

// postAsAgent posts as the agent rt runs, through the runtime route. The
// runtime's access token is exchanged from its refresh credential, as agenthub
// does, and names the runtime; the agent id travels in the agent header.
func (s *stack) postAsAgent(rt *registered, agent uuid.UUID, conv uuid.UUID, key, content string) (postedMessage, int) {
	s.t.Helper()
	tok, err := s.rts.Exchange(within(s.t), rt.RefreshCredential)
	if err != nil {
		s.t.Errorf("exchange runtime credential: %v", err)
		return postedMessage{}, 0
	}
	var m postedMessage
	code := s.call(tok.Token, http.MethodPost, s.srv.URL+"/v1/runtime/conversations/"+conv.String()+"/messages",
		map[string]any{"content": content, "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: key, runtimeauth.AgentHeader: agent.String()}, &m)
	return m, code
}

// conversation creates a workspace-wide conversation by alice with the given
// agents as participants. Bob joins by posting.
func (s *stack) conversation(agentIDs ...uuid.UUID) uuid.UUID {
	s.t.Helper()
	var c struct {
		ID uuid.UUID `json:"id"`
	}
	s.api("alice", http.MethodPost, "/conversations", map[string]any{"workspace_id": s.workspace, "title": "e2e"}, nil, &c)
	participants := []map[string]any{{"type": "user", "id": s.bob.ID}}
	for _, id := range agentIDs {
		participants = append(participants, map[string]any{"type": "agent", "id": id})
	}
	for _, p := range participants {
		s.api("alice", http.MethodPost, "/conversations/"+c.ID.String()+"/participants", p, nil, &struct{}{})
	}
	return c.ID
}

type registered struct {
	runtimes.Registration
	agent  uuid.UUID
	client *runtimeClient
}

// register creates a runtime with a client, connects it once so the agent it
// announces exists, and leaves it connected.
func (s *stack) register(name string) *registered {
	s.t.Helper()
	reg, err := s.rts.Register(s.t.Context(), s.alice, runtimes.RegisterInput{WorkspaceID: s.workspace, Name: name})
	if err != nil {
		s.t.Fatal(err)
	}
	r := &registered{Registration: reg}
	r.client = &runtimeClient{s: s, name: name, rt: r}
	return r
}

func (s *stack) registerConnected(name string) *registered {
	s.t.Helper()
	r := s.register(name)
	r.client.connect()
	r.agent = s.agentID(r)
	return r
}

func (s *stack) agentID(rt *registered) uuid.UUID {
	s.t.Helper()
	var id uuid.UUID
	if err := s.pool.QueryRow(s.t.Context(), `SELECT id FROM agents WHERE runtime_id = $1 AND provider = 'echo' AND name = 'echo'`,
		rt.RuntimeID).Scan(&id); err != nil {
		s.t.Fatalf("echo agent of %s: %v", rt.RuntimeID, err)
	}
	return id
}

type deliveryRow struct {
	ID      uuid.UUID
	Status  string
	FrameID *uuid.UUID
}

func (s *stack) deliveryRows(msg, runtime uuid.UUID) []deliveryRow {
	s.t.Helper()
	rows, err := s.pool.Query(s.t.Context(),
		`SELECT id, status, frame_id FROM message_deliveries WHERE message_id = $1 AND runtime_id = $2`, msg, runtime)
	if err != nil {
		s.t.Fatal(err)
	}
	defer rows.Close()
	var out []deliveryRow
	for rows.Next() {
		var d deliveryRow
		if err := rows.Scan(&d.ID, &d.Status, &d.FrameID); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

func (s *stack) countRows(query string, args ...any) int {
	s.t.Helper()
	var n int
	if err := s.pool.QueryRow(s.t.Context(), query, args...).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

// runtimeClient is a runtime from runtime/runtimetest: the real connection,
// inbox, dispatcher and echo adapter, dialled over a real WebSocket. The
// harness only supplies the token, the agent list and the fault to inject
// at the ack send.
type runtimeClient struct {
	s    *stack
	name string
	rt   *registered
	rtm  *runtimetest.Runtime

	// OnDeliver runs for each message.deliver the runtime receives, before
	// the inbox handles it.
	OnDeliver func(contracts.MessageDeliver)

	// serverURL, when set, is where the runtime dials instead of the API's own
	// address: a cutProxy in front of it.
	serverURL string
	// approval is the runtime's local mode; empty means auto. Set it before
	// the first connect.
	approval runtimetest.Mode
	// blocking serves the runtime's agent with runs that stay open until
	// canceled. Set it before the first connect.
	blocking bool
	// inboxPath is the runtime's inbox file. Empty means a fresh one is made on
	// the next newClient; restart sets it to keep the state across a crash.
	inboxPath string
	// decided carries the id of each execution.decision frame that arrives.
	decided chan string
	// cancels carries the id of each execution.cancel frame that arrives, and
	// acked the event id of each ack the runtime sends. A full channel drops
	// the value.
	cancels chan string
	acked   chan string

	mu       sync.Mutex
	frames   map[string]int // frame id -> copies seen
	frameIDs []string       // frame ids in arrival order
	token    string
	arrived  chan string
}

// invocations waits for the inbox to finish any frame in hand, so a late
// duplicate run is counted, then reports the adapter's runs for msg.
func (c *runtimeClient) invocations(msg uuid.UUID) int {
	if err := c.rtm.Quiesce(within(c.s.t)); err != nil {
		c.s.t.Fatalf("%s: quiesce: %v", c.name, err)
	}
	return c.rtm.Invocations(msg.String())
}

func (c *runtimeClient) copies(frameID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frames[frameID]
}

// ackMode says how the runtime acks the next frames it receives.
type ackMode int

const (
	ackNormally ackMode = iota
	// ackNever records the frame, then loses the connection before the ack
	// is sent.
	ackNever
	// ackMute records and runs the frame but never acks it.
	ackMute
)

func (c *runtimeClient) setMode(m ackMode) {
	// The test sees a frame when the runtime observes it, which is before the
	// inbox sends the ack. Wait for that ack under the old mode, or it leaves
	// under the new one.
	if err := c.rtm.Quiesce(within(c.s.t)); err != nil {
		c.s.t.Fatalf("%s: quiesce before fault change: %v", c.name, err)
	}
	fault := map[ackMode]runtimetest.Fault{
		ackNormally: runtimetest.Healthy,
		ackNever:    runtimetest.DropAcks,
		ackMute:     runtimetest.MuteAcks,
	}[m]
	c.rtm.SetFault(fault)
}

func (c *runtimeClient) lastToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *runtimeClient) closeStatus() websocket.StatusCode {
	return c.rtm.CloseStatus()
}

func (c *runtimeClient) frameIDsSeen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.frameIDs...)
}

func ptrTo[T any](v T) *T { return &v }

// newClient builds the runtime for rt. Its agents are looked up on the
// server, as agenthub does, so the echo agent id is the one the server knows.
func (c *runtimeClient) newClient() {
	s := c.s
	rtm, err := runtimetest.New(runtimetest.Options{
		ServerURL: c.baseURL(),
		Token:     c.exchange,
		Approval:  c.approval,
		Blocking:  c.blocking,
		Hello: contracts.RuntimeHello{
			RuntimeVersion: "e2e",
			ApprovalMode:   ptrTo(helloMode(c.approval)),
			Agents:         []contracts.AnnouncedAgent{{Provider: "echo", Name: "echo"}},
		},
		Agents:    c.listAgents,
		InboxPath: c.inboxFile(),
		Observe:   c.observe,
		Acked:     func(id string) { offer(c.acked, id) },
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = rtm.Close() })
	c.rtm = rtm
	c.frames = map[string]int{}
	c.arrived = make(chan string, 32)
	c.decided = make(chan string, 32)
	c.cancels = make(chan string, 32)
	c.acked = make(chan string, 32)
}

func (c *runtimeClient) baseURL() string {
	if c.serverURL != "" {
		return c.serverURL
	}
	return c.s.srv.URL
}

// runtimeCall is a plain HTTP request to a runtime route. It closes its
// connection so a cut never leaves a stale keep-alive socket behind.
func (c *runtimeClient) runtimeCall(ctx context.Context, method, path string, body, out any, token string) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL()+path, rd)
	if err != nil {
		return err
	}
	req.Close = true
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s = %d: %s", method, path, resp.StatusCode, raw)
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return err
	}
	return json.Unmarshal(env.Data, out)
}

// exchange trades the refresh credential for an access token on the real
// POST /v1/runtime/token route.
func (c *runtimeClient) exchange(ctx context.Context) (string, error) {
	var out struct {
		AccessToken string `json:"access_token"`
	}
	err := c.runtimeCall(ctx, http.MethodPost, "/v1/runtime/token", map[string]string{"refresh_credential": c.rt.RefreshCredential}, &out, "")
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.token = out.AccessToken
	c.mu.Unlock()
	return out.AccessToken, nil
}

// listAgents reads GET /v1/runtime/agents with a fresh runtime token.
func (c *runtimeClient) listAgents(ctx context.Context) ([]runtimetest.Agent, error) {
	tok, err := c.exchange(ctx)
	if err != nil {
		return nil, err
	}
	var list []struct {
		ID       string `json:"id"`
		Provider string `json:"provider"`
		Name     string `json:"name"`
	}
	if err := c.runtimeCall(ctx, http.MethodGet, "/v1/runtime/agents", nil, &list, tok); err != nil {
		return nil, err
	}
	out := make([]runtimetest.Agent, len(list))
	for i, a := range list {
		out[i] = runtimetest.Agent{ID: a.ID, Provider: a.Provider, Name: a.Name}
	}
	return out, nil
}

func offer(ch chan string, v string) {
	select {
	case ch <- v:
	default:
	}
}

func (c *runtimeClient) inboxFile() string {
	if c.inboxPath == "" {
		c.inboxPath = filepath.Join(c.s.t.TempDir(), "inbox.db")
	}
	return c.inboxPath
}

func helloMode(m runtimetest.Mode) contracts.RuntimeHelloApprovalMode {
	if m == runtimetest.ModeRequired {
		return contracts.RuntimeHelloApprovalModeRequired
	}
	return contracts.RuntimeHelloApprovalModeAuto
}

// connect dials, says hello and returns once the server reports the
// connection ready.
func (c *runtimeClient) connect() {
	t := c.s.t
	t.Helper()
	if c.rtm == nil {
		c.newClient()
	}
	if err := c.rtm.Connect(within(t)); err != nil {
		t.Fatalf("%s: connect: %v", c.name, err)
	}
	if got := await(t, c.s.connected, c.name+" to be connected"); got != c.rt.RuntimeID {
		t.Fatalf("connected runtime %s, want %s", got, c.rt.RuntimeID)
	}
}

// dropped is closed when the current connection has ended.
func (c *runtimeClient) dropped() <-chan struct{} {
	return c.rtm.Disconnected()
}

// nextFrame returns the id of the next deliver frame that arrives.
func (c *runtimeClient) nextFrame() string {
	return await(c.s.t, c.arrived, c.name+" to receive a frame")
}

// crash ends the connection and waits for it to be gone. The socket closes
// normally; runtimetest does not model a cut network.
func (c *runtimeClient) crash() {
	c.rtm.Disconnect()
	await(c.s.t, c.rtm.Disconnected(), c.name+" connection to end")
}

// observe sees every frame before the inbox does.
func (c *runtimeClient) observe(f contracts.Frame) {
	if f.Type == deliveries.FrameDecision {
		// Auto runs get a decision too (a queued run's approval), so a full
		// buffer must not stall the connection.
		select {
		case c.decided <- f.ID:
		default:
		}
		return
	}
	if f.Type == deliveries.FrameCancel {
		offer(c.cancels, f.ID)
		return
	}
	if f.Type != deliveries.FrameDeliver {
		return
	}
	c.mu.Lock()
	c.frames[f.ID]++
	c.frameIDs = append(c.frameIDs, f.ID)
	c.mu.Unlock()
	if c.OnDeliver != nil {
		var d contracts.MessageDeliver
		if err := json.Unmarshal(f.Data, &d); err != nil {
			c.s.t.Errorf("%s: deliver data: %v", c.name, err)
			return
		}
		c.OnDeliver(d)
	}
	c.arrived <- f.ID
}
