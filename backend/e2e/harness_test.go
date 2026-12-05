//go:build integration

package e2e_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/outbox"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/platform/natstest"
	"github.com/iykeevans/konduite/backend/internal/presence"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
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
	ctx := t.Context()
	pool := dbtest.New(t)
	if err := bus.Client.EnsureStreams(ctx); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	q := store.New(pool)
	az := authz.NewWithProjects(authz.StoreMemberships(q), authz.WithGrants(auth.KindAgent, authz.StoreGrants(q)))

	s := &stack{
		t: t, pool: pool, bus: bus, proxy: proxy,
		connected: make(chan uuid.UUID, 32),
		acks:      make(chan contracts.MessageAcknowledged, 32),
		alice:     auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		bob:       auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
	}
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (name, slug, created_by) VALUES ('Acme', $1, $2) RETURNING id`,
		"acme-"+uuid.NewString()[:8], s.alice.ID).Scan(&s.workspace); err != nil {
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

	s.rts = runtimes.NewService(runtimes.NewPostgresRepository(pool), az, key)
	conversationService := conversations.NewService(conversations.NewPostgresRepository(pool), az)
	pusher := connectedPusher{Pusher: deliveries.NewPusher(pool, nil), connected: s.connected}
	mux := gateway.NewMux()
	mux.Handle(deliveries.FrameEventAck, deliveries.NewAcknowledger(pool).HandleEventAck)
	presenceService := presence.NewService(pool, presence.DefaultTimeout)
	mux.Handle(presence.FrameHeartbeat, presenceService.HandleHeartbeat)
	gw := gateway.New(gateway.Config{
		Deliverer:   pusher,
		Receiver:    mux,
		Presence:    presenceService,
		Verify:      func(token string) (runtimes.Claims, error) { return runtimes.VerifyAccessToken(pub, token) },
		Agents:      agents.NewService(agents.NewPostgresRepository(pool)),
		Subscriber:  bus.Client,
		Credentials: s.rts,
	})
	t.Cleanup(func() { _ = gw.Shutdown(context.Background()) })

	s.srv = httptest.NewServer(api.NewRouter(api.Deps{
		Authenticate: auth.Middleware(tokenVerifier{"alice": s.alice, "bob": s.bob}),
		Routes: []func(chi.Router){
			conversations.NewHandler(conversationService).Routes,
			messages.NewHandler(messages.NewService(messages.NewPostgresRepository(pool), conversationService)).Routes,
		},
		PublicRoutes: []func(chi.Router){runtimes.NewHandler(s.rts).TokenRoutes, gw.Routes},
	}))
	t.Cleanup(s.srv.Close)

	s.sweeper = deliveries.NewSweeper(pool, deliveries.SweepConfig{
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
	run("outbox-relay", outbox.NewRelay(pool, bus.Client, outbox.Config{}).Run)
	s.router = deliveries.NewRouter(pool, nil)
	s.startRouter(s.router.Handle)
	t.Cleanup(workers.Wait)
	return s
}

// startRouter runs the message router consumer until stopRouter. handle is
// the router's Handle, optionally wrapped for fault injection.
func (s *stack) startRouter(handle nats.Handler) {
	ctx, cancel := context.WithCancel(s.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := s.bus.Client.Consume(ctx, deliveries.ConsumerSpec(nil), handle); err != nil && ctx.Err() == nil {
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
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			s.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(within(s.t), method, s.srv.URL+"/api/v1"+path, rd)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+who)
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
			s.t.Fatalf("%s %s = %d: %s", method, path, resp.StatusCode, raw)
		}
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &env); err != nil || json.Unmarshal(env.Data, out) != nil {
			s.t.Fatalf("%s %s: bad body %s", method, path, raw)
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
	r.client = &runtimeClient{
		s: s, name: name, rt: r,
		inbox: map[string]string{}, calls: map[string]int{}, frames: map[string]int{},
	}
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

// runtimeClient is a runtime as the server sees it: the real frame protocol
// over a real WebSocket, every frame checked against the contracts, with an
// inbox that records, acks, dispatches and dedupes by frame id the way
// runtime/internal/inbox does. runtime/internal cannot be imported from this
// module, so the connection and inbox are re-implemented here at the frame
// level; the runtime module's own tests cover the real ones.
type runtimeClient struct {
	s    *stack
	name string
	rt   *registered

	// OnDeliver is the adapter. It runs once per distinct frame id.
	OnDeliver func(contracts.MessageDeliver)

	mu       sync.Mutex
	inbox    map[string]string // frame id -> received | done
	calls    map[string]int    // message id -> adapter invocations
	frames   map[string]int    // frame id -> copies seen
	frameIDs []string          // frame ids in arrival order
	mode     ackMode
	token    string
	closed   websocket.StatusCode
	conn     *websocket.Conn
	done     chan struct{}
	arrived  chan string
}

func (c *runtimeClient) invocations(msg uuid.UUID) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[msg.String()]
}

func (c *runtimeClient) copies(frameID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.frames[frameID]
}

// ackMode says how the client misbehaves on the next frames it receives.
type ackMode int

const (
	ackNormally ackMode = iota
	// ackNever records the frame, then loses the connection before the ack
	// is sent.
	ackNever
	// ackMute records the frame and stays connected without acking it.
	ackMute
)

func (c *runtimeClient) setMode(m ackMode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mode = m
}

func (c *runtimeClient) lastToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *runtimeClient) closeStatus() websocket.StatusCode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *runtimeClient) frameIDsSeen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.frameIDs...)
}

// connect exchanges the refresh credential for a token, dials, says hello
// and returns once the gateway reports the connection ready.
func (c *runtimeClient) connect() {
	t := c.s.t
	t.Helper()
	tok, err := c.s.rts.Exchange(t.Context(), c.rt.RefreshCredential)
	if err != nil {
		t.Fatalf("token exchange for %s: %v", c.name, err)
	}
	c.mu.Lock()
	c.token = tok.Token
	c.mu.Unlock()
	ws, resp, err := websocket.Dial(within(t), c.s.wsURL(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + tok.Token}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("%s: dial: %v", c.name, err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	c.send(ws, "runtime.hello", contracts.RuntimeHello{
		RuntimeVersion: "e2e",
		Agents:         []contracts.AnnouncedAgent{{Provider: "echo", Name: "echo"}},
	})
	if got := await(t, c.s.connected, c.name+" to be connected"); got != c.rt.RuntimeID {
		t.Fatalf("connected runtime %s, want %s", got, c.rt.RuntimeID)
	}
	c.mu.Lock()
	c.conn = ws
	c.done = make(chan struct{})
	c.arrived = make(chan string, 32)
	done, arrived := c.done, c.arrived
	c.mu.Unlock()
	go c.readLoop(ws, done, arrived)
}

// dropped is closed when the current connection's read loop has ended.
func (c *runtimeClient) dropped() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.done
}

// nextFrame returns the id of the next deliver frame that arrives.
func (c *runtimeClient) nextFrame() string {
	c.mu.Lock()
	ch := c.arrived
	c.mu.Unlock()
	return await(c.s.t, ch, c.name+" to receive a frame")
}

// crash closes the socket with no goodbye, like a crash or a cut network,
// and returns once the read loop has finished.
func (c *runtimeClient) crash() {
	c.mu.Lock()
	ws, done := c.conn, c.done
	c.mu.Unlock()
	_ = ws.CloseNow()
	await(c.s.t, done, c.name+" read loop to stop")
}

func (c *runtimeClient) send(ws *websocket.Conn, typ string, data any) {
	t := c.s.t
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(contracts.Frame{ID: uuid.NewString(), Type: typ, Version: 1, SentAt: time.Now().UTC(), Data: raw})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validate.Frame(out); err != nil {
		t.Fatalf("%s sent a frame that fails its contract: %v", c.name, err)
	}
	if err := ws.Write(within(t), websocket.MessageText, out); err != nil {
		t.Fatalf("%s: write %s: %v", c.name, typ, err)
	}
}

func (c *runtimeClient) readLoop(ws *websocket.Conn, done chan struct{}, arrived chan<- string) {
	defer close(done)
	for {
		_, raw, err := ws.Read(context.Background())
		if err != nil {
			c.mu.Lock()
			c.closed = websocket.CloseStatus(err)
			c.mu.Unlock()
			return
		}
		f, err := validate.Frame(raw)
		if err != nil {
			c.s.t.Errorf("%s received a frame that fails its contract: %v", c.name, err)
			return
		}
		if f.Type != deliveries.FrameDeliver {
			continue
		}
		if !c.handle(ws, f) {
			return
		}
		arrived <- f.ID
	}
}

// handle is the inbox: record, ack, dispatch, mark done. A frame already
// done is only re-acked. It reports false when the connection should end.
func (c *runtimeClient) handle(ws *websocket.Conn, f contracts.Frame) bool {
	var d contracts.MessageDeliver
	if err := json.Unmarshal(f.Data, &d); err != nil {
		c.s.t.Errorf("%s: deliver data: %v", c.name, err)
		return false
	}
	c.mu.Lock()
	c.frames[f.ID]++
	c.frameIDs = append(c.frameIDs, f.ID)
	state := c.inbox[f.ID]
	mode := c.mode
	if state == "" {
		c.inbox[f.ID] = "received"
	}
	c.mu.Unlock()

	switch mode {
	case ackNever:
		_ = ws.CloseNow()
		return false
	case ackMute:
		return true
	}
	c.send(ws, deliveries.FrameEventAck, contracts.RuntimeEventAck{EventID: f.ID})
	if state == "done" {
		return true
	}
	c.mu.Lock()
	c.inbox[f.ID] = "done"
	c.calls[d.MessageID]++
	c.mu.Unlock()
	if c.OnDeliver != nil {
		c.OnDeliver(d)
	}
	return true
}
