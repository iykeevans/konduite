package presence

import (
	"context"
	"log/slog"
	"time"
)

// SweepInterval is how often the worker looks for runtimes with a stale
// heartbeat.
const SweepInterval = 15 * time.Second

type sweeper interface {
	Sweep(ctx context.Context) (int, error)
}

// RunSweeper calls Sweep every interval until ctx ends. A failed sweep is
// logged and retried on the next tick; it returns nil when ctx ends.
func RunSweeper(ctx context.Context, s sweeper, interval time.Duration, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			n, err := s.Sweep(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				logger.Error("presence sweep failed", "error", err)
				continue
			}
			if n > 0 {
				logger.Info("runtimes marked offline: heartbeat timed out", "count", n)
			}
		}
	}
}
