package deliveries

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/backend/internal/store"
)

const meterName = "github.com/iykeevans/konduite/backend/internal/deliveries"

const (
	stageList     = "list"
	stageFrame    = "frame"
	stageMarkSent = "mark_sent"
	stageSend     = "send"
	stageAck      = "ack"
	stageSweep    = "sweep"
)

// Option configures a Pusher, an Acknowledger or a Sweeper.
type Option func(*options)

type options struct{ meterProvider metric.MeterProvider }

// WithMeterProvider sets where delivery metrics go. The default is the global
// provider.
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(o *options) { o.meterProvider = mp }
}

func newOptions(opts ...Option) options {
	o := options{meterProvider: otel.GetMeterProvider()}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// metrics carry only a bounded stage attribute: runtime, message and delivery
// ids would make every series unbounded.
type metrics struct {
	latency     metric.Float64Histogram
	failures    metric.Int64Counter
	redelivered metric.Int64Counter
	failed      metric.Int64Counter
}

func newMetrics(mp metric.MeterProvider) *metrics {
	m := mp.Meter(meterName)
	latency, err := m.Float64Histogram("konduite.delivery.latency",
		metric.WithDescription("Seconds from a delivery row being created to its runtime acknowledging it."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60))
	if err != nil {
		panic("deliveries: metrics: " + err.Error())
	}
	failures, err := m.Int64Counter("konduite.delivery.failures",
		metric.WithDescription("Failed delivery push or acknowledge steps, by stage."),
		metric.WithUnit("{failure}"))
	if err != nil {
		panic("deliveries: metrics: " + err.Error())
	}
	redelivered, err := m.Int64Counter("konduite.delivery.redelivered",
		metric.WithDescription("Sent deliveries the sweeper put back to pending because the ack was overdue."),
		metric.WithUnit("{delivery}"))
	if err != nil {
		panic("deliveries: metrics: " + err.Error())
	}
	failed, err := m.Int64Counter("konduite.delivery.failed",
		metric.WithDescription("Deliveries the sweeper gave up on, by reason."),
		metric.WithUnit("{delivery}"))
	if err != nil {
		panic("deliveries: metrics: " + err.Error())
	}
	return &metrics{latency: latency, failures: failures, redelivered: redelivered, failed: failed}
}

func (m *metrics) observeSweep(ctx context.Context, requeued int64, failedByReason map[string]int64) {
	if requeued > 0 {
		m.redelivered.Add(ctx, requeued)
	}
	for reason, n := range failedByReason {
		if n > 0 {
			m.failed.Add(ctx, n, metric.WithAttributes(attribute.String("reason", reason)))
		}
	}
}

func (m *metrics) fail(ctx context.Context, stage string) {
	m.failures.Add(ctx, 1, metric.WithAttributes(attribute.String("stage", stage)))
}

func (m *metrics) observeAcked(rows []store.MessageDelivery) {
	for _, r := range rows {
		if r.AcknowledgedAt == nil {
			continue
		}
		m.latency.Record(context.Background(), r.AcknowledgedAt.Sub(r.CreatedAt).Seconds())
	}
}
