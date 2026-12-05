package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/api"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/nats"
	"github.com/iykeevans/konduite/backend/internal/realtime"
)

const wait = 5 * time.Second

type fakeBus struct {
	mu    sync.Mutex
	fn    func(nats.Msg)
	subj  string
	unsub chan struct{}
}

func (b *fakeBus) Subscribe(subject string, fn func(nats.Msg)) (func() error, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subj, b.fn = subject, fn
	return func() error { close(b.unsub); return nil }, nil
}

func (b *fakeBus) publish(m nats.Msg) {
	b.mu.Lock()
	fn := b.fn
	b.mu.Unlock()
	fn(m)
}

// fakeAuthz lets a user see some workspaces and projects.
type fakeAuthz struct {
	mu         sync.Mutex
	workspaces map[uuid.UUID]bool
	projects   map[uuid.UUID]bool
	calls      int
	failOnce   error
	gate       chan struct{}
	entered    chan struct{}
}

func (f *fakeAuthz) Can(_ context.Context, p auth.Principal, a authz.Action, r authz.Resource) error {
	f.mu.Lock()
	gate, entered := f.gate, f.entered
	f.mu.Unlock()
	if gate != nil {
		entered <- struct{}{}
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if err := f.failOnce; err != nil {
		f.failOnce = nil
		return err
	}
	if p.Kind != auth.KindUser {
		return errs.NotFound("workspace not found")
	}
	switch {
	case a == authz.ActionViewWorkspace && f.workspaces[r.WorkspaceID]:
		return nil
	case a == authz.ActionViewProject && f.projects[r.ProjectID]:
		return nil
	}
	return errs.NotFound("not found")
}

type reply struct {
	status int
	header http.Header
	body   []byte
}

func post(t *testing.T, url string) reply {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{resp.StatusCode, resp.Header, b}
}

func dialURL(t *testing.T, url string) (*websocket.Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, url, nil)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Cleanup(func() { _ = c.CloseNow() })
	}
	return c, err
}

type env struct {
	srv     *httptest.Server
	bus     *fakeBus
	hub     *realtime.Hub
	tickets *realtime.Tickets
	az      *fakeAuthz
	user    auth.Principal
	ws, pj  uuid.UUID
}

func setup(t *testing.T, mut func(*realtime.Config)) *env {
	t.Helper()
	e := &env{
		bus:     &fakeBus{unsub: make(chan struct{})},
		tickets: realtime.NewTickets(time.Minute),
		user:    auth.Principal{Kind: auth.KindUser, ID: uuid.New()},
		ws:      uuid.New(),
		pj:      uuid.New(),
	}
	e.az = &fakeAuthz{workspaces: map[uuid.UUID]bool{e.ws: true}, projects: map[uuid.UUID]bool{}}
	cfg := realtime.Config{Tickets: e.tickets, Authz: e.az, Subscriber: e.bus, AuthTimeout: wait}
	if mut != nil {
		mut(&cfg)
	}
	hub, err := realtime.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.hub = hub
	r := chi.NewRouter()
	r.Group(func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				next.ServeHTTP(w, req.WithContext(auth.WithPrincipal(req.Context(), e.user)))
			})
		})
		hub.TicketRoutes(r)
	})
	hub.Routes(r)
	e.srv = httptest.NewServer(r)
	t.Cleanup(e.srv.Close)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		_ = hub.Shutdown(ctx)
	})
	return e
}

func (e *env) ticket(t *testing.T) string {
	t.Helper()
	resp := post(t, e.srv.URL+"/ws/tickets")
	if resp.status != http.StatusCreated {
		t.Fatalf("ticket status %d", resp.status)
	}
	if cc := resp.header.Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	var body struct {
		Data struct {
			Ticket    string `json:"ticket"`
			ExpiresIn int    `json:"expires_in"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.Ticket == "" || body.Data.ExpiresIn != 60 {
		t.Fatalf("ticket body = %+v", body.Data)
	}
	return body.Data.Ticket
}

func (e *env) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	c, err := dialURL(t, "ws"+strings.TrimPrefix(e.srv.URL, "http")+realtime.Path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (e *env) connect(t *testing.T) *websocket.Conn {
	t.Helper()
	c := e.dial(t)
	write(t, c, `{"type":"auth","ticket":"`+e.ticket(t)+`"}`)
	if f := read(t, c); f.Type != "ready" {
		t.Fatalf("first frame = %+v", f)
	}
	return c
}

type serverFrame struct {
	Type  string `json:"type"`
	Event struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		WorkspaceID string `json:"workspace_id"`
	} `json:"event"`
}

func write(t *testing.T, c *websocket.Conn, s string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, c *websocket.Conn) serverFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var f serverFrame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func expectClose(t *testing.T, c *websocket.Conn, want websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	_, _, err := c.Read(ctx)
	if got := websocket.CloseStatus(err); got != want {
		t.Fatalf("close status = %d (%v), want %d", got, err, want)
	}
}

func eventMsg(typ string, ws uuid.UUID, project *uuid.UUID) nats.Msg {
	id := uuid.New()
	m := map[string]any{
		"id": id.String(), "type": typ, "version": 1, "occurred_at": time.Now().UTC().Format(time.RFC3339Nano),
		"workspace_id": ws.String(), "correlation_id": id.String(),
		"data": map[string]any{"runtime_id": uuid.NewString()},
	}
	if project != nil {
		m["project_id"] = project.String()
	}
	b, _ := json.Marshal(m)
	return nats.Msg{Subject: "agenthub." + typ, MsgID: id.String(), Data: b}
}

func TestTicketEndpointRefusesNonUsers(t *testing.T) {
	e := setup(t, nil)
	e.user = auth.Principal{Kind: "runtime", ID: uuid.New()}
	resp := post(t, e.srv.URL+"/ws/tickets")
	if resp.status != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.status)
	}
}

func TestSubscribesToEveryEventSubjectOnce(t *testing.T) {
	e := setup(t, nil)
	if e.bus.subj != "agenthub.>" {
		t.Fatalf("subject = %q", e.bus.subj)
	}
}

func TestForwardsOnlyAllowedEventsOfWorkspacesTheUserBelongsTo(t *testing.T) {
	e := setup(t, nil)
	c := e.connect(t)

	// Each of these must be skipped; the last one proves they were, because
	// frames arrive in publish order.
	e.bus.publish(eventMsg("message.created", uuid.New(), nil)) // another workspace
	e.bus.publish(eventMsg("runtime.deliver", e.ws, nil))       // not on the allow-list
	e.bus.publish(nats.Msg{Subject: "agenthub.x", Data: []byte("not json")})
	want := eventMsg("message.created", e.ws, nil)
	e.bus.publish(want)

	f := read(t, c)
	if f.Type != "event" || f.Event.ID != want.MsgID || f.Event.Type != "message.created" || f.Event.WorkspaceID != e.ws.String() {
		t.Fatalf("frame = %+v", f)
	}
}

func TestForwardsEveryAllowListedType(t *testing.T) {
	cases := []struct {
		typ     string
		project bool
	}{
		{"message.created", false},
		{"runtime.connected", false},
		{"runtime.disconnected", false},
		{"task.created", true},
		{"task.updated", true},
		{"task.assigned", true},
		{"blocker.created", true},
		{"blocker.resolved", true},
		{"decision.created", true},
		{"decision.resolved", true},
		{"agent_session.created", false},
		{"agent_session.updated", false},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			e := setup(t, nil)
			e.az.mu.Lock()
			e.az.projects[e.pj] = true
			e.az.mu.Unlock()
			c := e.connect(t)

			var pj *uuid.UUID
			if tc.project {
				pj = &e.pj
			}
			var other *uuid.UUID
			if tc.project {
				o := uuid.New()
				other = &o
			}
			e.bus.publish(eventMsg(tc.typ, uuid.New(), other)) // a project the user cannot view: skipped
			want := eventMsg(tc.typ, e.ws, pj)
			e.bus.publish(want)
			if f := read(t, c); f.Event.ID != want.MsgID || f.Event.Type != tc.typ {
				t.Fatalf("frame = %+v, want %s", f, want.MsgID)
			}
		})
	}
}

func TestDropsTypesOffTheAllowList(t *testing.T) {
	for _, typ := range []string{"runtime.deliver", "runtime.revoked", "message.acknowledged", "integration.event_received", "agent.access.granted", "task.deleted", "execution.started"} {
		t.Run(typ, func(t *testing.T) {
			e := setup(t, nil)
			c := e.connect(t)
			e.bus.publish(eventMsg(typ, e.ws, nil))
			want := eventMsg("message.created", e.ws, nil)
			e.bus.publish(want)
			if f := read(t, c); f.Event.ID != want.MsgID {
				t.Fatalf("%s was forwarded: %+v", typ, f)
			}
		})
	}
}

func TestForwardsTheEnvelopeUnchanged(t *testing.T) {
	e := setup(t, nil)
	c := e.connect(t)
	m := eventMsg("runtime.connected", e.ws, nil)
	e.bus.publish(m)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Type  string          `json:"type"`
		Event json.RawMessage `json:"event"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	var a, bb map[string]any
	_ = json.Unmarshal(got.Event, &a)
	_ = json.Unmarshal(m.Data, &bb)
	if len(a) != len(bb) || a["id"] != bb["id"] {
		t.Fatalf("event = %s, want %s", got.Event, m.Data)
	}
}

func TestProjectEventsNeedProjectAccess(t *testing.T) {
	e := setup(t, nil)
	c := e.connect(t)
	flush := func(c *websocket.Conn) {
		t.Helper()
		next := eventMsg("message.created", e.ws, nil)
		e.bus.publish(next)
		if f := read(t, c); f.Event.ID != next.MsgID {
			t.Fatalf("got %+v, want the workspace event", f)
		}
	}

	// A workspace member without project access skips the project event.
	e.bus.publish(eventMsg("message.created", e.ws, &e.pj))
	flush(c)

	e.az.mu.Lock()
	e.az.projects[e.pj] = true
	e.az.mu.Unlock()

	// c remembers the denial, so it still skips the project event.
	e.bus.publish(eventMsg("message.created", e.ws, &e.pj))
	flush(c)

	// A new connection asks again and gets it.
	c2 := e.connect(t)
	want := eventMsg("message.created", e.ws, &e.pj)
	e.bus.publish(want)
	if f := read(t, c2); f.Event.ID != want.MsgID {
		t.Fatalf("project member got %+v", f)
	}
}

func TestAuthorizationErrorDropsTheEventNotTheConnection(t *testing.T) {
	e := setup(t, nil)
	c := e.connect(t)
	e.az.mu.Lock()
	e.az.failOnce = errors.New("db down")
	e.az.mu.Unlock()
	e.bus.publish(eventMsg("message.created", e.ws, nil))
	// A lookup failure is not remembered, so the next event is checked again.
	want := eventMsg("message.created", e.ws, nil)
	e.bus.publish(want)
	if f := read(t, c); f.Event.ID != want.MsgID {
		t.Fatalf("frame = %+v", f)
	}
}

func TestTicketWorksOnce(t *testing.T) {
	e := setup(t, nil)
	ticket := e.ticket(t)
	c := e.dial(t)
	write(t, c, `{"type":"auth","ticket":"`+ticket+`"}`)
	if f := read(t, c); f.Type != "ready" {
		t.Fatalf("frame = %+v", f)
	}
	c2 := e.dial(t)
	write(t, c2, `{"type":"auth","ticket":"`+ticket+`"}`)
	expectClose(t, c2, realtime.StatusUnauthorized)
}

func TestBadFirstFramesAreRefused(t *testing.T) {
	tests := []struct{ name, frame string }{
		{"not json", `hello`},
		{"wrong type", `{"type":"subscribe"}`},
		{"unknown ticket", `{"type":"auth","ticket":"nope"}`},
		{"no ticket", `{"type":"auth"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t, nil)
			c := e.dial(t)
			write(t, c, tc.frame)
			expectClose(t, c, realtime.StatusUnauthorized)
		})
	}
}

func TestNoTicketInTimeClosesWith4001(t *testing.T) {
	e := setup(t, func(c *realtime.Config) { c.AuthTimeout = 50 * time.Millisecond })
	expectClose(t, e.dial(t), realtime.StatusAuthTimeout)
}

func TestClientFramesAfterAuthViolatePolicy(t *testing.T) {
	e := setup(t, nil)
	c := e.connect(t)
	write(t, c, `{"type":"subscribe","workspace_id":"`+uuid.NewString()+`"}`)
	expectClose(t, c, websocket.StatusPolicyViolation)
}

func TestSlowClientIsDroppedWithTryAgainLater(t *testing.T) {
	e := setup(t, func(c *realtime.Config) { c.Queue = 1 })
	c := e.connect(t)
	e.az.gate = make(chan struct{})
	e.az.entered = make(chan struct{}, 8)

	// The first event parks the connection inside the authorization check,
	// the second fills its one-slot queue and the third overflows it.
	e.bus.publish(eventMsg("message.created", e.ws, nil))
	<-e.az.entered
	e.bus.publish(eventMsg("message.created", e.ws, nil))
	e.bus.publish(eventMsg("message.created", e.ws, nil))
	close(e.az.gate)
	e.az.gate = nil
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		if err != nil {
			if got := websocket.CloseStatus(err); got != websocket.StatusTryAgainLater {
				t.Fatalf("close status = %d (%v)", got, err)
			}
			return
		}
	}
}

func TestShutdownClosesConnectionsAndUnsubscribes(t *testing.T) {
	e := setup(t, nil)
	c := e.connect(t)
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		done <- e.hub.Shutdown(ctx)
	}()
	expectClose(t, c, websocket.StatusGoingAway)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.bus.unsub:
	default:
		t.Fatal("subscription not ended")
	}
}

func TestMountedBesideTheAuthenticatedAPIRouter(t *testing.T) {
	e := setup(t, nil)
	deny := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	}
	srv := httptest.NewServer(api.NewRouter(api.Deps{
		Authenticate: deny,
		Routes:       []func(chi.Router){e.hub.TicketRoutes},
		PublicRoutes: []func(chi.Router){e.hub.Routes},
	}))
	t.Cleanup(srv.Close)

	resp := post(t, srv.URL+"/api/v1/ws/tickets")
	if resp.status != http.StatusUnauthorized {
		t.Fatalf("tickets without the user chain: %d, want 401", resp.status)
	}

	if _, err := dialURL(t, "ws"+strings.TrimPrefix(srv.URL, "http")+realtime.Path); err != nil {
		t.Fatalf("socket not reachable outside the Bearer chain: %v", err)
	}
}
