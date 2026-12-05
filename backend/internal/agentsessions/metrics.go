package agentsessions

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "github.com/iykeevans/konduite/backend/internal/agentsessions"

const (
	outcomeUnknownAgent = "unknown_agent"
	outcomeInvalid      = "invalid"
	outcomeError        = "error"
)

// Option configures Frames.
type Option func(*options)

type options struct{ meterProvider metric.MeterProvider }

// WithMeterProvider sets where session metrics go. The default is the global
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

// metrics carry only the frame type and a bounded outcome: runtime, agent and
// session ids would make every series unbounded.
type metrics struct {
	frames metric.Int64Counter
}

func newMetrics(mp metric.MeterProvider) *metrics {
	frames, err := mp.Meter(meterName).Int64Counter("konduite.session.frames",
		metric.WithDescription("Session frames received from runtimes, by frame type and outcome."),
		metric.WithUnit("{frame}"))
	if err != nil {
		panic("agentsessions: metrics: " + err.Error())
	}
	return &metrics{frames: frames}
}

func (m *metrics) frame(ctx context.Context, frameType, outcome string) {
	m.frames.Add(ctx, 1, metric.WithAttributes(attribute.String("type", frameType), attribute.String("outcome", outcome)))
}
