package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

var errBinary = errors.New("realtime: binary message")

type conn struct {
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	events chan event
	ready  atomic.Bool

	principal auth.Principal
	decisions map[authz.Resource]decision

	closeOnce sync.Once
	closing   chan struct{}
	code      websocket.StatusCode
	reason    string
}

type decision struct {
	allowed bool
	at      time.Time
}

func newConn(ctx context.Context, ws *websocket.Conn, queue int) *conn {
	ctx, cancel := context.WithCancel(ctx)
	return &conn{
		ws:        ws,
		ctx:       ctx,
		cancel:    cancel,
		events:    make(chan event, queue),
		decisions: map[authz.Resource]decision{},
		closing:   make(chan struct{}),
	}
}

// close asks the connection to close with code and returns at once. The
// first call wins.
func (c *conn) close(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		c.code, c.reason = code, reason
		close(c.closing)
	})
}

type closeDecision struct {
	code   websocket.StatusCode
	reason string
	err    error
}

func (h *Hub) serve(c *conn) {
	frames := make(chan []byte)
	readErr := make(chan error, 1)
	var pumps sync.WaitGroup
	pumps.Go(func() { c.readPump(frames, readErr) })

	d := h.session(c, frames, readErr)
	if d.code == 0 {
		_ = c.ws.CloseNow()
	} else {
		_ = c.ws.Close(d.code, d.reason)
	}
	c.cancel()
	pumps.Wait()

	attrs := []any{}
	if c.principal.ID != [16]byte{} {
		attrs = append(attrs, "user_id", c.principal.ID)
	}
	if d.code != 0 {
		attrs = append(attrs, "close_code", int(d.code), "close_reason", d.reason)
	} else {
		attrs = append(attrs, "peer_close_code", int(websocket.CloseStatus(d.err)))
	}
	if d.err != nil && d.code != 0 {
		attrs = append(attrs, "error", d.err)
	}
	slog.InfoContext(c.ctx, "dashboard disconnected", attrs...)
}

func (h *Hub) session(c *conn, frames <-chan []byte, readErr <-chan error) closeDecision {
	timer := time.NewTimer(h.cfg.AuthTimeout)
	defer timer.Stop()
	var first []byte
	select {
	case first = <-frames:
	case err := <-readErr:
		return readFailed(err)
	case <-timer.C:
		return closeDecision{code: StatusAuthTimeout, reason: "auth frame not received in time"}
	case <-c.closing:
		return closeDecision{code: c.code, reason: c.reason}
	}

	p, err := h.authenticate(first)
	if err != nil {
		return closeDecision{code: StatusUnauthorized, reason: "invalid or expired ticket", err: err}
	}
	c.principal = p
	c.ready.Store(true)
	if err := c.write(h.cfg.WriteTimeout, []byte(`{"type":"ready"}`)); err != nil {
		return closeDecision{err: err}
	}
	slog.InfoContext(c.ctx, "dashboard connected", "user_id", p.ID)

	ping := time.NewTicker(h.cfg.PingInterval)
	defer ping.Stop()
	var expired <-chan time.Time
	if p.WorkspaceScope != uuid.Nil {
		lifetime := time.NewTimer(h.cfg.ScopedLifetime)
		defer lifetime.Stop()
		expired = lifetime.C
	}
	for {
		select {
		case ev := <-c.events:
			if !h.allowed(c, ev) {
				continue
			}
			frame, err := json.Marshal(struct {
				Type  string          `json:"type"`
				Event json.RawMessage `json:"event"`
			}{"event", ev.raw})
			if err != nil {
				return closeDecision{code: websocket.StatusInternalError, reason: "internal error", err: err}
			}
			if err := c.write(h.cfg.WriteTimeout, frame); err != nil {
				return closeDecision{err: err}
			}
		case <-expired:
			return closeDecision{code: websocket.StatusTryAgainLater, reason: "reconnect with a new ticket"}
		case <-ping.C:
			ctx, cancel := context.WithTimeout(c.ctx, h.cfg.PongTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				return closeDecision{err: err}
			}
		case <-frames:
			return closeDecision{code: websocket.StatusPolicyViolation, reason: "the server accepts no frames after auth"}
		case err := <-readErr:
			return readFailed(err)
		case <-c.closing:
			return closeDecision{code: c.code, reason: c.reason}
		}
	}
}

func (h *Hub) authenticate(raw []byte) (auth.Principal, error) {
	var f struct {
		Type   string `json:"type"`
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal(raw, &f); err != nil || f.Type != "auth" || f.Ticket == "" {
		return auth.Principal{}, errNotAuth
	}
	p, ok := h.cfg.Tickets.Redeem(f.Ticket)
	if !ok {
		return auth.Principal{}, errors.New("realtime: ticket unknown, expired or used")
	}
	return p, nil
}

// allowed asks authz.Can whether the connection's user may read ev: the
// project when the event has one (which also requires workspace
// membership), else the workspace. Both denials and unknown resources skip
// the event. Answers are remembered for DecisionTTL; a failed lookup is not,
// and drops only this event.
func (h *Hub) allowed(c *conn, ev event) bool {
	res, action := authz.Workspace(ev.workspace), authz.ActionViewWorkspace
	if ev.project != [16]byte{} {
		res, action = authz.Project(ev.project), authz.ActionViewProject
	}
	now := time.Now()
	if d, ok := c.decisions[res]; ok && now.Sub(d.at) < h.cfg.DecisionTTL {
		return d.allowed
	}
	err := h.cfg.Authz.Can(c.ctx, c.principal, action, res)
	if err == nil {
		c.decisions[res] = decision{allowed: true, at: now}
		return true
	}
	if e, ok := errs.As(err); ok && (e.Kind == errs.KindNotFound || e.Kind == errs.KindForbidden) {
		c.decisions[res] = decision{allowed: false, at: now}
		return false
	}
	slog.WarnContext(c.ctx, "dashboard event authorization failed", "user_id", c.principal.ID, "error", err)
	return false
}

func readFailed(err error) closeDecision {
	if errors.Is(err, errBinary) {
		return closeDecision{code: websocket.StatusPolicyViolation, reason: "frames must be text", err: err}
	}
	return closeDecision{err: err}
}

func (c *conn) readPump(frames chan<- []byte, readErr chan<- error) {
	for {
		typ, data, err := c.ws.Read(c.ctx)
		if err == nil && typ != websocket.MessageText {
			err = errBinary
		}
		if err != nil {
			readErr <- err
			return
		}
		select {
		case frames <- data:
		case <-c.ctx.Done():
			return
		}
	}
}

func (c *conn) write(timeout time.Duration, b []byte) error {
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, b)
}
