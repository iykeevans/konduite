package gateway

import (
	"context"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"
)

const meterName = "github.com/iykeevans/konduite/backend/internal/gateway"

// metrics carry no attributes: runtime and workspace ids would make every
// series unbounded.
type metrics struct {
	active     metric.Int64UpDownCounter
	reconnects metric.Int64Counter
}

func (g *Gateway) initMetrics(mp metric.MeterProvider) error {
	m := mp.Meter(meterName)
	var err error
	g.metrics.active, err = m.Int64UpDownCounter("konduite.gateway.connections.active",
		metric.WithDescription("Runtime connections that have said hello and are open."),
		metric.WithUnit("{connection}"))
	if err != nil {
		return err
	}
	g.metrics.reconnects, err = m.Int64Counter("konduite.gateway.reconnects",
		metric.WithDescription("Connections for a runtime this process has accepted before."),
		metric.WithUnit("{connection}"))
	if err != nil {
		return err
	}
	_, err = m.Float64ObservableGauge("konduite.gateway.last_frame_age",
		metric.WithDescription("Seconds since the oldest-silent open connection last sent a frame. Absent with no connections."),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if age, ok := g.oldestFrameAge(); ok {
				o.Observe(age.Seconds())
			}
			return nil
		}))
	return err
}

func (g *Gateway) oldestFrameAge() (time.Duration, bool) {
	now := g.cfg.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	var oldest time.Duration
	for _, c := range g.byID {
		oldest = max(oldest, now.Sub(c.lastFrame()))
	}
	return oldest, len(g.byID) > 0
}

// lastFrameAt holds unix nanoseconds so the readers need no lock.
type lastFrameAt struct{ ns atomic.Int64 }

func (l *lastFrameAt) set(t time.Time) { l.ns.Store(t.UnixNano()) }
func (l *lastFrameAt) get() time.Time  { return time.Unix(0, l.ns.Load()) }
