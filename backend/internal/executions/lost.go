package executions

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/gateway"
	"github.com/iykeevans/konduite/packages/contracts"
)

// FrameReconcile is the runtime's once-per-connection report of what it holds
// and runs. The deliveries package acks the frame ids in it; this package
// reads the running set.
const FrameReconcile = "runtime.reconcile"

// HandleReconcile is the gateway.FrameHandler that fails the runs a runtime no
// longer has. The runtime id comes from the verified connection, so a runtime
// can only speak for its own agents; no authz.Can call applies because the
// runtime's access token is the authorization, as for execution.status.
func (s *Service) HandleReconcile(ctx context.Context, c *gateway.Conn, f contracts.Frame) error {
	return s.ApplyReconcile(ctx, c.RuntimeID, f)
}

// ApplyReconcile fails every run of runtimeID that is running but not in the
// frame's running set, with reason runtime_lost. It does nothing unless the
// runtime marked the set complete: an older runtime sends none, and a runtime
// with more runs than the frame can carry says it cannot list them. Queued and
// awaiting_approval runs are never touched, so a delivery the runtime has not
// received yet still reaches it by resend. A repeat finds nothing running that
// is missing and changes nothing.
func (s *Service) ApplyReconcile(ctx context.Context, runtimeID uuid.UUID, f contracts.Frame) error {
	var rec contracts.RuntimeReconcile
	if err := json.Unmarshal(f.Data, &rec); err != nil {
		return fmt.Errorf("decode %s: %w", FrameReconcile, err)
	}
	if rec.RunningComplete == nil || !*rec.RunningComplete {
		return nil
	}
	keep := make([]RunRef, 0, len(rec.Running))
	for _, r := range rec.Running {
		messageID, err := uuid.Parse(r.MessageID)
		if err != nil {
			return fmt.Errorf("%s message id: %w", FrameReconcile, err)
		}
		agentID, err := uuid.Parse(r.AgentID)
		if err != nil {
			return fmt.Errorf("%s agent id: %w", FrameReconcile, err)
		}
		keep = append(keep, RunRef{MessageID: messageID, AgentID: agentID})
	}
	failed, err := s.repo.FailRunningNotIn(ctx, runtimeID, keep)
	if err != nil {
		return err
	}
	s.observeFailed(ctx, failed)
	if len(failed) > 0 {
		slog.InfoContext(ctx, "runs the runtime no longer has failed", "runtime_id", runtimeID, "runs", len(failed), "reason", ReasonRuntimeLost)
	}
	return nil
}

// SweepRuntimeLost fails up to limit running runs whose runtime has been
// offline longer than ttl, and returns how many it failed. It is the backstop
// for a runtime that never comes back to reconcile.
func (s *Service) SweepRuntimeLost(ctx context.Context, ttl time.Duration, limit int) (int, error) {
	failed, err := s.repo.FailRuntimeLost(ctx, ttl, limit)
	if err != nil {
		return 0, err
	}
	s.observeFailed(ctx, failed)
	return len(failed), nil
}

func (s *Service) observeFailed(ctx context.Context, failed []StatusReport) {
	for _, r := range failed {
		s.observeTransition(ctx, r.Execution, r.From)
	}
}

// RuntimeLostConfig sets the worker's runtime-lost sweeper.
type RuntimeLostConfig struct {
	Interval       time.Duration
	RuntimeLostTTL time.Duration
	BatchSize      int
}

// RuntimeLostSweeper fails running runs whose runtime has been offline longer
// than the TTL. A run of an online runtime is never touched.
type RuntimeLostSweeper struct {
	svc    *Service
	cfg    RuntimeLostConfig
	logger *slog.Logger
}

// NewRuntimeLostSweeper returns a sweeper that fails runs through svc. A nil
// logger uses slog.Default().
func NewRuntimeLostSweeper(svc *Service, cfg RuntimeLostConfig, logger *slog.Logger) *RuntimeLostSweeper {
	if logger == nil {
		logger = slog.Default()
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 200
	}
	return &RuntimeLostSweeper{svc: svc, cfg: cfg, logger: logger}
}

// SweepOnce fails every overdue run, one batch at a time, and returns how many.
func (s *RuntimeLostSweeper) SweepOnce(ctx context.Context) (int, error) {
	total := 0
	for {
		n, err := s.svc.SweepRuntimeLost(ctx, s.cfg.RuntimeLostTTL, s.cfg.BatchSize)
		total += n
		if err != nil || n < s.cfg.BatchSize {
			return total, err
		}
	}
}

// Run sweeps on every tick until ctx ends. A failed sweep is logged and retried
// on the next tick; Run returns nil when ctx ends.
func (s *RuntimeLostSweeper) Run(ctx context.Context, ticks <-chan time.Time) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
			n, err := s.SweepOnce(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				s.logger.ErrorContext(ctx, "runtime-lost sweep failed", "error", err)
				continue
			}
			if n > 0 {
				s.logger.InfoContext(ctx, "runs of lost runtimes failed", "runs", n, "reason", ReasonRuntimeLost)
			}
		}
	}
}

// RunEvery is Run on a ticker of the configured interval.
func (s *RuntimeLostSweeper) RunEvery(ctx context.Context) error {
	t := time.NewTicker(s.cfg.Interval)
	defer t.Stop()
	return s.Run(ctx, t.C)
}
