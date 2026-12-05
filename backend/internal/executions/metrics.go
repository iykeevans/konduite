package executions

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "github.com/iykeevans/konduite/backend/internal/executions"

// unknownProvider labels a run whose agent could not be read. Metrics never
// fail the request that caused them.
const unknownProvider = "unknown"

// maxHistoryRows bounds the history read for an approval wait. A run's
// history is a handful of rows, so this is never reached in practice.
const maxHistoryRows = 500

// Approval outcomes. A run leaving awaiting_approval is either approved
// (queued again) or cancelled, and the machine does not tell a denial apart.
const (
	outcomeApproved  = "approved"
	outcomeCancelled = "cancelled"
)

// Option configures a Service.
type Option func(*options)

type options struct{ meterProvider metric.MeterProvider }

// WithMeterProvider sets where execution metrics go. The default is the global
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

// metrics carry only the agent provider and a bounded state or outcome: run,
// agent and message ids would make every series unbounded.
type metrics struct {
	started      metric.Int64Counter
	completed    metric.Int64Counter
	duration     metric.Float64Histogram
	approvalWait metric.Float64Histogram
}

func newMetrics(mp metric.MeterProvider) *metrics {
	m := mp.Meter(meterName)
	started, err := m.Int64Counter("konduite.execution.started",
		metric.WithDescription("Agent executions queued, by agent provider."),
		metric.WithUnit("{execution}"))
	if err != nil {
		panic("executions: metrics: " + err.Error())
	}
	completed, err := m.Int64Counter("konduite.execution.completed",
		metric.WithDescription("Agent executions that reached a final state, by agent provider and state. Failures are state=failed."),
		metric.WithUnit("{execution}"))
	if err != nil {
		panic("executions: metrics: " + err.Error())
	}
	duration, err := m.Float64Histogram("konduite.execution.duration",
		metric.WithDescription("Seconds from an execution being queued to its final state, by agent provider and state."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600))
	if err != nil {
		panic("executions: metrics: " + err.Error())
	}
	approvalWait, err := m.Float64Histogram("konduite.execution.approval_wait",
		metric.WithDescription("Seconds an execution waited in awaiting_approval, by agent provider and outcome."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 5, 15, 60, 300, 900, 3600, 14400, 86400))
	if err != nil {
		panic("executions: metrics: " + err.Error())
	}
	return &metrics{started: started, completed: completed, duration: duration, approvalWait: approvalWait}
}

// observeStarted counts a run that was just queued. Idempotent retries that
// return the stored run are not counted, because the caller only reports
// created runs.
func (s *Service) observeStarted(ctx context.Context, e Execution) {
	s.metrics.started.Add(ctx, 1, metric.WithAttributes(attribute.String("provider", s.providerOf(ctx, e))))
}

// observeTransition records a status change that was just committed. It runs
// after the transaction, so a rolled-back change is never counted.
func (s *Service) observeTransition(ctx context.Context, e Execution, from Status) {
	if from == StatusAwaitingApproval {
		s.observeApprovalWait(ctx, e)
	}
	if !e.Status.IsTerminal() {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("provider", s.providerOf(ctx, e)),
		attribute.String("state", string(e.Status)),
	)
	s.metrics.completed.Add(ctx, 1, attrs)
	if e.FinishedAt != nil {
		s.metrics.duration.Record(ctx, e.FinishedAt.Sub(e.CreatedAt).Seconds(), attrs)
	}
}

// observeApprovalWait measures from the awaiting_approval row that was the
// latest before the change. The history read happens only on the rare
// approval edge, so the hot path stays a single write.
func (s *Service) observeApprovalWait(ctx context.Context, e Execution) {
	history, err := s.repo.Events(ctx, e.ID, 0, maxHistoryRows)
	if err != nil {
		slog.WarnContext(ctx, "execution approval wait not recorded", "error", err)
		return
	}
	var entered *Event
	for i := range history {
		if history[i].To == StatusAwaitingApproval {
			entered = &history[i]
		}
	}
	if entered == nil {
		return
	}
	outcome := outcomeCancelled
	if e.Status == StatusQueued {
		outcome = outcomeApproved
	}
	wait := e.UpdatedAt.Sub(entered.OccurredAt).Seconds()
	s.metrics.approvalWait.Record(ctx, wait, metric.WithAttributes(
		attribute.String("provider", s.providerOf(ctx, e)),
		attribute.String("outcome", outcome),
	))
}

func (s *Service) providerOf(ctx context.Context, e Execution) string {
	provider, err := s.repo.AgentProvider(ctx, e.AgentID)
	if err != nil || provider == "" {
		slog.WarnContext(ctx, "execution provider not read", "error", err)
		return unknownProvider
	}
	return provider
}
