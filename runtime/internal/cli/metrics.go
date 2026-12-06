package cli

import (
	"context"
	"log/slog"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/config"
	"github.com/iykeevans/konduite/runtime/internal/telemetry"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

// metricsFlushTimeout bounds the final export when a command exits.
const metricsFlushTimeout = 5 * time.Second

// setupMetrics installs the metrics exporter named by cfg.OTLPEndpoint and
// returns the function that flushes it. A setup failure is logged and the
// command carries on: metrics never keep the runtime from running. Call it
// before building adapters, which read the global meter provider.
func setupMetrics(ctx context.Context, log *slog.Logger, cfg config.Config, ver version.Info) (flush func()) {
	shutdown, err := telemetry.SetupMetrics(ctx, log, cfg.OTLPEndpoint, ver.Version)
	if err != nil {
		log.Warn("metrics export disabled", "error", err)
		return func() {}
	}
	return func() {
		flushCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), metricsFlushTimeout)
		defer cancel()
		if err := shutdown(flushCtx); err != nil {
			log.Warn("metrics flush failed", "error", err)
		}
	}
}
