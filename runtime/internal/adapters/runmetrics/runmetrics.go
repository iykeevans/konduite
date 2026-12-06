// Package runmetrics records how adapter executions end. Every adapter counts
// and times its runs the same way, so one dashboard query covers all providers.
package runmetrics

import (
	"context"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// The outcomes an execution can end with. They are the only attribute values:
// message, session and execution ids would make every series unbounded.
const (
	Completed   = "completed"
	Failed      = "failed"
	Canceled    = "canceled"
	StartFailed = "start_failed"
)

const meterName = "github.com/iykeevans/konduite/runtime/internal/adapters/runmetrics"

// Metrics is one provider's execution counter and duration histogram.
type Metrics struct {
	executions metric.Int64Counter
	duration   metric.Float64Histogram
}

// New creates the instruments konduite.runtime.<provider>.executions and
// konduite.runtime.<provider>.execution.duration. A nil mp means the global
// provider.
func New(mp metric.MeterProvider, provider string) *Metrics {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	m := mp.Meter(meterName)
	executions, _ := m.Int64Counter("konduite.runtime."+provider+".executions",
		metric.WithDescription("Executions that ended, by outcome."))
	duration, _ := m.Float64Histogram("konduite.runtime."+provider+".execution.duration",
		metric.WithDescription("Seconds from start to the end of an execution, by outcome."),
		metric.WithUnit("s"))
	return &Metrics{executions: executions, duration: duration}
}

// Observe records one finished execution.
func (m *Metrics) Observe(outcome string, elapsed time.Duration) {
	attrs := metric.WithAttributes(attribute.String("outcome", outcome))
	m.executions.Add(context.Background(), 1, attrs)
	m.duration.Record(context.Background(), elapsed.Seconds(), attrs)
}
