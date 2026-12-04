// Package natsmetrics exports JetStream consumer lag and DLQ depth as
// OpenTelemetry observable gauges. The source is read when the reader
// collects, so the export interval is the polling interval.
package natsmetrics

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const pollTimeout = 5 * time.Second

// ConsumerStat is one durable consumer's backlog.
type ConsumerStat struct {
	Stream        string
	Consumer      string
	NumPending    int64
	NumAckPending int64
}

// Source reads JetStream state. FromClient adapts nats.Client.
type Source interface {
	Consumers(ctx context.Context) ([]ConsumerStat, error)
	DLQDepth(ctx context.Context) (int64, error)
}

// Register adds the gauges to meter. Attributes are limited to stream and
// consumer names. A failing source exports nothing for that collection
// rather than a misleading zero.
func Register(meter metric.Meter, src Source) error {
	pending, err := meter.Int64ObservableGauge("konduite.nats.consumer.pending",
		metric.WithDescription("Messages not yet delivered to the consumer"))
	if err != nil {
		return err
	}
	ackPending, err := meter.Int64ObservableGauge("konduite.nats.consumer.ack_pending",
		metric.WithDescription("Messages delivered to the consumer and not yet acknowledged"))
	if err != nil {
		return err
	}
	dlq, err := meter.Int64ObservableGauge("konduite.nats.dlq.messages",
		metric.WithDescription("Messages waiting in the dead-letter stream"))
	if err != nil {
		return err
	}
	_, err = meter.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, pollTimeout)
		defer cancel()
		stats, err := src.Consumers(ctx)
		if err != nil {
			slog.Warn("nats metrics: read consumers failed", "error", err)
		}
		for _, s := range stats {
			attrs := metric.WithAttributes(
				attribute.String("stream", s.Stream),
				attribute.String("consumer", s.Consumer),
			)
			o.ObserveInt64(pending, s.NumPending, attrs)
			o.ObserveInt64(ackPending, s.NumAckPending, attrs)
		}
		depth, err := src.DLQDepth(ctx)
		if err != nil {
			slog.Warn("nats metrics: read dlq depth failed", "error", err)
			return nil
		}
		o.ObserveInt64(dlq, depth)
		return nil
	}, pending, ackPending, dlq)
	return err
}
