package deliveries

import (
	"context"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/packages/contracts"
)

type FrameSender interface {
	Send(ctx context.Context, f contracts.Frame) error
}

// Attach starts a push loop for conn without a gateway, for integration tests.
func Attach(ctx context.Context, p *Pusher, runtimeID uuid.UUID, conn FrameSender) {
	p.attach(ctx, runtimeID, conn)
}
