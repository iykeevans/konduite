package mcpserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "github.com/iykeevans/konduite/packages/mcp-server"

const (
	outcomeOK      = "ok"
	outcomeInvalid = "invalid"
	outcomeRefused = "refused"
	outcomeError   = "error"
)

// Option configures New and Serve.
type Option func(*options)

type options struct {
	logger        *slog.Logger
	meterProvider metric.MeterProvider
}

// WithLogger sets where tool-call logs go. The default discards them. A log
// line carries the tool name, outcome, status and duration, never arguments,
// results, ids or credentials.
func WithLogger(l *slog.Logger) Option { return func(o *options) { o.logger = l } }

// WithMeterProvider sets where metrics go. The default is the global provider.
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(o *options) { o.meterProvider = mp }
}

// invalidInputError marks an argument refused before any request was sent.
type invalidInputError struct{ msg string }

func (e *invalidInputError) Error() string { return e.msg }

// observer records one tool call. Metric attributes are the tool name and a
// bounded outcome: agent, project and conversation ids would make the series
// unbounded.
type observer struct {
	log      *slog.Logger
	calls    metric.Int64Counter
	duration metric.Float64Histogram
}

func newObserver(opts []Option) *observer {
	o := options{
		logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		meterProvider: otel.GetMeterProvider(),
	}
	for _, opt := range opts {
		opt(&o)
	}
	m := o.meterProvider.Meter(meterName)
	calls, err := m.Int64Counter("konduite.mcp.tool.calls",
		metric.WithDescription("MCP tool calls, by tool and outcome (ok, invalid, refused, error)."),
		metric.WithUnit("{call}"))
	if err != nil {
		panic("mcpserver: metrics: " + err.Error())
	}
	duration, err := m.Float64Histogram("konduite.mcp.tool.duration",
		metric.WithDescription("Time to answer an MCP tool call, by tool and outcome."),
		metric.WithUnit("s"))
	if err != nil {
		panic("mcpserver: metrics: " + err.Error())
	}
	return &observer{log: o.logger, calls: calls, duration: duration}
}

func (ob *observer) record(ctx context.Context, tool string, started time.Time, err error) {
	outcome, attrs := classify(err)
	elapsed := time.Since(started)
	set := metric.WithAttributes(attribute.String("tool", tool), attribute.String("outcome", outcome))
	ob.calls.Add(ctx, 1, set)
	ob.duration.Record(ctx, elapsed.Seconds(), set)
	level := slog.LevelInfo
	if outcome == outcomeError {
		level = slog.LevelWarn
	}
	ob.log.LogAttrs(ctx, level, "mcp tool call", append([]slog.Attr{
		slog.String("tool", tool), slog.String("outcome", outcome), slog.Duration("duration", elapsed),
	}, attrs...)...)
}

// classify buckets err. Only the HTTP status and the backend's error code are
// reported: the message may echo what the agent sent.
func classify(err error) (string, []slog.Attr) {
	var (
		api     *APIError
		invalid *invalidInputError
	)
	switch {
	case err == nil:
		return outcomeOK, nil
	case errors.As(err, &invalid):
		return outcomeInvalid, nil
	case errors.As(err, &api):
		attrs := []slog.Attr{slog.Int("status", api.Status)}
		if api.Code != "" {
			attrs = append(attrs, slog.String("code", api.Code))
		}
		if api.Status >= 400 && api.Status < 500 {
			return outcomeRefused, attrs
		}
		return outcomeError, attrs
	default:
		return outcomeError, nil
	}
}
