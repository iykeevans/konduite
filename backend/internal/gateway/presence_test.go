package gateway_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/packages/contracts"
)

type presenceCall struct {
	kind    string
	runtime uuid.UUID
}

type fakePresence struct {
	mu          sync.Mutex
	calls       chan presenceCall
	all         []presenceCall
	connectedFn func() error
}

func newFakePresence() *fakePresence { return &fakePresence{calls: make(chan presenceCall, 16)} }

func (p *fakePresence) record(kind string, id uuid.UUID) {
	p.mu.Lock()
	c := presenceCall{kind, id}
	p.all = append(p.all, c)
	p.mu.Unlock()
	p.calls <- c
}

func (p *fakePresence) Connected(_ context.Context, id uuid.UUID) error {
	p.record("connected", id)
	if p.connectedFn != nil {
		return p.connectedFn()
	}
	return nil
}

func (p *fakePresence) Disconnected(_ context.Context, id uuid.UUID) error {
	p.record("disconnected", id)
	return nil
}

func (p *fakePresence) count(kind string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.all {
		if c.kind == kind {
			n++
		}
	}
	return n
}

func presenceHarness(t *testing.T, p *fakePresence) *harness {
	t.Helper()
	return newHarness(t, func(c *gateway.Config) { c.Presence = p })
}

func shutdown(t *testing.T, h *harness) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	if err := h.gw.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestPresenceSeesConnectAndDisconnect(t *testing.T) {
	p := newFakePresence()
	h := presenceHarness(t, p)
	c, claims := h.connected(t)

	if got := recv(t, p.calls, "connected"); got != (presenceCall{"connected", claims.RuntimeID}) {
		t.Fatalf("first call = %+v, want connected for %s", got, claims.RuntimeID)
	}
	_ = c.Close(websocket.StatusNormalClosure, "bye")
	if got := recv(t, p.calls, "disconnected"); got != (presenceCall{"disconnected", claims.RuntimeID}) {
		t.Fatalf("second call = %+v, want disconnected for %s", got, claims.RuntimeID)
	}
}

func TestPresenceIgnoresAConnectionThatWasReplaced(t *testing.T) {
	p := newFakePresence()
	h := presenceHarness(t, p)
	first, _ := h.connected(t)
	second, _ := h.connected(t)

	if got := closeCode(t, first); got != gateway.StatusReplaced {
		t.Fatalf("first close code = %d, want %d", got, gateway.StatusReplaced)
	}
	_ = second.Close(websocket.StatusNormalClosure, "bye")
	shutdown(t, h)

	if got := p.count("connected"); got != 2 {
		t.Errorf("connected calls = %d, want 2", got)
	}
	if got := p.count("disconnected"); got != 1 {
		t.Errorf("disconnected calls = %d, want 1: the replaced connection must not flip the runtime offline", got)
	}
}

func TestPresenceIsNotToldAboutARuntimeThatNeverSaidHello(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{"runtime not found", errs.NotFound("runtime not found")},
		{"invalid hello", errs.Invalid("bad hello", nil)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakePresence()
			h := presenceHarness(t, p)
			h.agents.err = tc.err
			h.runtime("tok")
			c := h.dial(t)
			send(t, c, helloFrame(t))
			recv(t, h.agents.calls, "SyncFromHello")
			closeCode(t, c)
			shutdown(t, h)
			if len(p.all) != 0 {
				t.Errorf("presence calls = %+v, want none", p.all)
			}
		})
	}
}

func TestPresenceFailureOnConnectKeepsTheConnectionOpen(t *testing.T) {
	p := newFakePresence()
	p.connectedFn = func() error { return errors.New("database down") }
	h := presenceHarness(t, p)
	c, _ := h.connected(t)
	recv(t, p.calls, "connected")

	send(t, c, frame(t, "runtime.heartbeat", contracts.RuntimeHeartbeat{}))
	if got := recv(t, h.received, "frame after the failed connect hook"); got.Type != "runtime.heartbeat" {
		t.Errorf("frame type = %q, want runtime.heartbeat", got.Type)
	}
}
