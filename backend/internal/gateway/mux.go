package gateway

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/iykeevans/konduite/packages/contracts"
)

// FrameHandler handles one frame type a runtime sends.
type FrameHandler func(ctx context.Context, c *Conn, f contracts.Frame) error

// Mux is a Receiver that hands each frame to the handler registered for its
// type. A type with no handler is logged and ignored, so a frame a later
// ticket will handle does not close the connection. A handler's error closes
// the connection, as for any Receiver.
type Mux struct {
	handlers map[string]FrameHandler
}

// NewMux returns an empty Mux.
func NewMux() *Mux {
	return &Mux{handlers: map[string]FrameHandler{}}
}

// Handle registers h for frameType. Registering a type twice is a programming
// error and panics. Register handlers before the gateway starts serving.
func (m *Mux) Handle(frameType string, h FrameHandler) {
	if _, ok := m.handlers[frameType]; ok {
		panic(fmt.Sprintf("gateway: two handlers for frame type %s", frameType))
	}
	m.handlers[frameType] = h
}

// Receive implements Receiver.
func (m *Mux) Receive(ctx context.Context, c *Conn, f contracts.Frame) error {
	h, ok := m.handlers[f.Type]
	if !ok {
		slog.DebugContext(ctx, "runtime frame ignored: no handler for its type",
			"runtime_id", c.RuntimeID, "type", f.Type)
		return nil
	}
	return h(ctx, c, f)
}
