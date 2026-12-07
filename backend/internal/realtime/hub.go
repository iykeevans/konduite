// Package realtime is the dashboard's live channel: a WebSocket on
// /api/v1/ws that pushes the workspace events a signed-in user may see, so
// the dashboard never polls.
//
// The socket is opened with a single-use ticket (POST /api/v1/ws/tickets)
// sent as the first frame, because a browser cannot set an Authorization
// header on a WebSocket and the JWT must stay out of URLs. The server sends
// only what the user is authorized to read, decided per event by authz.Can;
// the browser never filters. docs/protocols/dashboard-websocket.md is the
// wire contract.
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

// Path is where the dashboard connects. It is mounted outside the Supabase
// middleware (api.Deps.PublicRoutes) because the ticket is the credential.
const Path = "/api/v1/ws"

// Close codes besides the standard ones. 1008 is sent for a frame the
// protocol does not allow, 1001 on shutdown and 1013 when the client reads
// too slowly (reconnect and refetch).
const (
	// StatusAuthTimeout: no auth frame within the auth timeout.
	StatusAuthTimeout websocket.StatusCode = 4001
	// StatusUnauthorized: the first frame was not a valid auth frame with a
	// live ticket.
	StatusUnauthorized websocket.StatusCode = 4401
)

const (
	defaultAuthTimeout  = 5 * time.Second
	defaultPingInterval = 30 * time.Second
	defaultPongTimeout  = 10 * time.Second
	defaultWriteTimeout = 10 * time.Second
	defaultQueue        = 64
	defaultDecisionTTL  = 15 * time.Second
	maxFrameBytes       = 4 << 10

	defaultScopedLifetime = 5 * time.Minute
	eventSubject          = "agenthub.>"
)

// forwarded is the allow-list of event types a dashboard may receive. It is
// the only place that decides it: a new type is invisible to browsers until
// it is added here, and every type listed must carry ids, never content.
// runtime.deliver and anything else addressed to a runtime stays off it.
var forwarded = map[string]bool{
	"message.created":      true,
	"runtime.connected":    true,
	"runtime.disconnected": true,

	"task.created":  true,
	"task.updated":  true,
	"task.assigned": true,

	"blocker.created":  true,
	"blocker.resolved": true,

	"decision.created":  true,
	"decision.resolved": true,

	"agent_session.created": true,
	"agent_session.updated": true,

	"agent_execution.created": true,
	"agent_execution.updated": true,
}

// Authorizer is authz.Authorizer's Can.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}

// Subscriber subscribes to a NATS subject. nats.Client is the production
// implementation.
type Subscriber interface {
	Subscribe(subject string, fn func(nats.Msg)) (unsubscribe func() error, err error)
}

// Config wires a Hub. Tickets, Authz and Subscriber are required. Zero
// durations and Queue get the defaults.
type Config struct {
	Tickets    *Tickets
	Authz      Authorizer
	Subscriber Subscriber

	// OriginPatterns are the extra origins (host patterns, as in
	// websocket.AcceptOptions) allowed to open the socket besides the API's
	// own host. Browsers always send Origin, so the dashboard's origin goes
	// here when it is served from elsewhere.
	OriginPatterns []string

	AuthTimeout  time.Duration // default 5s
	PingInterval time.Duration // default 30s
	PongTimeout  time.Duration // default 10s
	WriteTimeout time.Duration // default 10s
	// DecisionTTL is how long a connection remembers an allow or deny for a
	// workspace or project, so a busy workspace costs one lookup per
	// connection per interval instead of one per event. It is also how long
	// a removed member can keep receiving events. Default 15s.
	DecisionTTL time.Duration
	// ScopedLifetime closes a socket opened for a workspace-scoped principal
	// (a runtime acting as its owner). A ticket is checked once, so this is
	// how long a revoked runtime keeps receiving event ids. Default 5m.
	ScopedLifetime time.Duration
	// Queue is how many events may wait per connection before it is dropped
	// with 1013. Default 64.
	Queue int
}

// Hub serves Path and fans NATS events out to connected dashboards. It is
// safe for concurrent use.
type Hub struct {
	cfg         Config
	unsubscribe func() error

	mu      sync.Mutex
	closing bool
	conns   map[*conn]struct{}
	wg      sync.WaitGroup
}

// New returns a Hub subscribed to every event subject. It is one core NATS
// subscription per API instance, not one per connection or workspace: events
// carry their workspace in the envelope, which is where scoping happens.
func New(cfg Config) (*Hub, error) {
	if cfg.Tickets == nil || cfg.Authz == nil || cfg.Subscriber == nil {
		panic("realtime: Tickets, Authz and Subscriber are required")
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&cfg.AuthTimeout, defaultAuthTimeout)
	def(&cfg.PingInterval, defaultPingInterval)
	def(&cfg.PongTimeout, defaultPongTimeout)
	def(&cfg.WriteTimeout, defaultWriteTimeout)
	def(&cfg.DecisionTTL, defaultDecisionTTL)
	def(&cfg.ScopedLifetime, defaultScopedLifetime)
	if cfg.Queue <= 0 {
		cfg.Queue = defaultQueue
	}
	h := &Hub{cfg: cfg, conns: map[*conn]struct{}{}}
	unsub, err := cfg.Subscriber.Subscribe(eventSubject, h.dispatch)
	if err != nil {
		return nil, err
	}
	h.unsubscribe = unsub
	return h, nil
}

// OwnerRoutes mounts the ticket route for a runtime acting as its owner,
// outside the Supabase middleware (api.Deps.PublicRoutes).
func (h *Hub) OwnerRoutes(owner func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r.With(owner).Post("/v1/runtime/me/ws/tickets", h.issueTicket)
	}
}

// TicketRoutes mounts POST /ws/tickets for api.Deps.Routes, behind the
// Supabase middleware.
func (h *Hub) TicketRoutes(r chi.Router) {
	r.Post("/ws/tickets", h.issueTicket)
}

// Routes mounts Path for api.Deps.PublicRoutes.
func (h *Hub) Routes(r chi.Router) {
	r.Get(Path, h.connect)
}

func (h *Hub) issueTicket(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Kind != auth.KindUser {
		httpx.Error(w, r, errs.Unauthenticated("a signed-in user is required"))
		return
	}
	ticket, ttl := h.cfg.Tickets.Issue(p)
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"ticket":     ticket,
		"expires_in": int(ttl / time.Second),
	})
}

// Shutdown stops the NATS subscription, refuses new sockets, closes every
// open one with 1001 and waits for them. When ctx ends first the rest are
// dropped without a close handshake and ctx's error is returned.
func (h *Hub) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	already := h.closing
	h.closing = true
	open := make([]*conn, 0, len(h.conns))
	for c := range h.conns {
		open = append(open, c)
	}
	h.mu.Unlock()

	if !already {
		if err := h.unsubscribe(); err != nil {
			slog.WarnContext(ctx, "dashboard unsubscribe failed", "error", err)
		}
	}
	for _, c := range open {
		c.close(websocket.StatusGoingAway, "server shutting down")
	}
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		for _, c := range open {
			_ = c.ws.CloseNow()
		}
		return ctx.Err()
	}
}

// event is a NATS message that passed the allow-list, with the ids that
// scope it read from its envelope.
type event struct {
	raw       []byte
	workspace uuid.UUID
	project   uuid.UUID
}

// dispatch runs on the NATS subscription's goroutine, so it only filters and
// enqueues; each connection authorizes and writes on its own goroutine.
func (h *Hub) dispatch(m nats.Msg) {
	var env struct {
		Type        string `json:"type"`
		WorkspaceID string `json:"workspace_id"`
		ProjectID   string `json:"project_id"`
	}
	if err := json.Unmarshal(m.Data, &env); err != nil || !forwarded[env.Type] {
		return
	}
	ev := event{raw: m.Data}
	var err error
	if ev.workspace, err = uuid.Parse(env.WorkspaceID); err != nil {
		return
	}
	if env.ProjectID != "" {
		if ev.project, err = uuid.Parse(env.ProjectID); err != nil {
			return
		}
	}

	h.mu.Lock()
	targets := make([]*conn, 0, len(h.conns))
	for c := range h.conns {
		if c.ready.Load() {
			targets = append(targets, c)
		}
	}
	h.mu.Unlock()
	for _, c := range targets {
		select {
		case c.events <- ev:
		default:
			c.close(websocket.StatusTryAgainLater, "reading too slowly, reconnect")
		}
	}
}

func (h *Hub) track(c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return false
	}
	h.conns[c] = struct{}{}
	h.wg.Add(1)
	return true
}

func (h *Hub) untrack(c *conn) {
	h.mu.Lock()
	delete(h.conns, c)
	h.mu.Unlock()
	h.wg.Done()
}

func (h *Hub) connect(w http.ResponseWriter, r *http.Request) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: h.cfg.OriginPatterns})
	if err != nil {
		slog.InfoContext(r.Context(), "dashboard websocket upgrade failed", "error", err)
		return
	}
	ws.SetReadLimit(maxFrameBytes)
	c := newConn(context.WithoutCancel(r.Context()), ws, h.cfg.Queue)
	if !h.track(c) {
		_ = ws.Close(websocket.StatusGoingAway, "server shutting down")
		return
	}
	defer h.untrack(c)
	h.serve(c)
}

var errNotAuth = errors.New("realtime: first frame is not a valid auth frame")
