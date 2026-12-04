package presence

import (
	"context"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/packages/contracts"
)

// FrameHeartbeat is the frame type a runtime sends every 15s.
const FrameHeartbeat = "runtime.heartbeat"

// HandleHeartbeat is the gateway.FrameHandler for runtime.heartbeat. The
// runtime id comes from the verified connection. The frame has no payload, and
// the gateway has already validated it against its contract.
func (s *Service) HandleHeartbeat(ctx context.Context, c *gateway.Conn, _ contracts.Frame) error {
	return s.Heartbeat(ctx, c.RuntimeID)
}
