package nats

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/nats-io/nats.go/jetstream"
)

// ConsumerStat is one durable consumer's backlog on a stream.
type ConsumerStat struct {
	Stream        string
	Consumer      string
	NumPending    int64
	NumAckPending int64
}

// ConsumerStats returns the backlog of every consumer on the AGENTHUB
// stream. A stream that does not exist yet has no consumers.
func (c *Client) ConsumerStats(ctx context.Context) ([]ConsumerStat, error) {
	stream, err := c.js.Stream(ctx, Stream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stream %s: %w", Stream, err)
	}
	var out []ConsumerStat
	lister := stream.ListConsumers(ctx)
	for info := range lister.Info() {
		out = append(out, ConsumerStat{
			Stream:        Stream,
			Consumer:      info.Name,
			NumPending:    clamp(info.NumPending),
			NumAckPending: int64(info.NumAckPending),
		})
	}
	if err := lister.Err(); err != nil {
		return nil, fmt.Errorf("list consumers on %s: %w", Stream, err)
	}
	return out, nil
}

// DLQDepth returns how many messages wait in the dead-letter stream.
func (c *Client) DLQDepth(ctx context.Context) (int64, error) {
	stream, err := c.js.Stream(ctx, DLQStream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("stream %s: %w", DLQStream, err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return 0, fmt.Errorf("stream %s info: %w", DLQStream, err)
	}
	return clamp(info.State.Msgs), nil
}

func clamp(n uint64) int64 {
	if n > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(n)
}
