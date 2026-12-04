package natsmetrics

import (
	"context"

	"github.com/iykeevans/konduite/backend/internal/platform/nats"
)

type clientSource struct{ c *nats.Client }

// FromClient returns a Source backed by a live JetStream connection.
func FromClient(c *nats.Client) Source { return clientSource{c: c} }

func (s clientSource) Consumers(ctx context.Context) ([]ConsumerStat, error) {
	stats, err := s.c.ConsumerStats(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ConsumerStat, len(stats))
	for i, st := range stats {
		out[i] = ConsumerStat(st)
	}
	return out, nil
}

func (s clientSource) DLQDepth(ctx context.Context) (int64, error) {
	return s.c.DLQDepth(ctx)
}
