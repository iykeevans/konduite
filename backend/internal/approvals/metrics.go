package approvals

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "github.com/iykeevans/konduite/backend/internal/approvals"

// Option configures a Service.
type Option func(*options)

type options struct{ meterProvider metric.MeterProvider }

// WithMeterProvider sets where approval metrics go. The default is the global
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

// metrics carry only the kind (a small registry) and the final status: request,
// project, workspace and principal ids would make every series unbounded.
type metrics struct {
	requested metric.Int64Counter
	decided   metric.Int64Counter
	wait      metric.Float64Histogram
}

func newMetrics(mp metric.MeterProvider) *metrics {
	m := mp.Meter(meterName)
	requested, err := m.Int64Counter("konduite.approval.requested",
		metric.WithDescription("Approval requests created, by kind."),
		metric.WithUnit("{approval}"))
	if err != nil {
		panic("approvals: metrics: " + err.Error())
	}
	decided, err := m.Int64Counter("konduite.approval.decided",
		metric.WithDescription("Approval requests that reached a final status, by kind and status (approved, denied, cancelled, expired)."),
		metric.WithUnit("{approval}"))
	if err != nil {
		panic("approvals: metrics: " + err.Error())
	}
	wait, err := m.Float64Histogram("konduite.approval.wait",
		metric.WithDescription("Seconds from an approval request being created to its final status, by kind and status."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(1, 5, 15, 60, 300, 900, 3600, 14400, 86400))
	if err != nil {
		panic("approvals: metrics: " + err.Error())
	}
	return &metrics{requested: requested, decided: decided, wait: wait}
}

// observeRequested logs and counts a request that was just committed. The log
// holds ids and the kind only: the payload is the requester's data.
func (s *Service) observeRequested(ctx context.Context, r Request) {
	s.metrics.requested.Add(ctx, 1, metric.WithAttributes(attribute.String("kind", r.Kind)))
	slog.InfoContext(ctx, "approval requested",
		"approval_id", r.ID, "workspace_id", r.WorkspaceID, "project_id", r.ProjectID,
		"kind", r.Kind, "requested_by_type", r.RequestedByType, "requested_by_id", r.RequestedByID)
}

// observeDecided logs and counts a status change that was just committed, so
// a repeat of the same decision and a refused one count nothing.
func (s *Service) observeDecided(ctx context.Context, r Request) {
	attrs := metric.WithAttributes(attribute.String("kind", r.Kind), attribute.String("status", string(r.Status)))
	s.metrics.decided.Add(ctx, 1, attrs)
	if r.DecidedAt != nil {
		s.metrics.wait.Record(ctx, r.DecidedAt.Sub(r.CreatedAt).Seconds(), attrs)
	}
	args := []any{
		"approval_id", r.ID, "workspace_id", r.WorkspaceID, "project_id", r.ProjectID,
		"kind", r.Kind, "status", string(r.Status),
	}
	if r.DecidedBy != nil {
		args = append(args, "decided_by", *r.DecidedBy)
	}
	slog.InfoContext(ctx, "approval decided", args...)
}
