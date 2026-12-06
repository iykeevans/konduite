// Package telemetry installs the runtime's process-wide OpenTelemetry meter
// provider. Instrumented packages take a metric.MeterProvider (defaulting to
// the global one) and never import this package.
package telemetry

import (
	"context"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
)

const serviceName = "agenthub"

// SetupMetrics exports metrics over OTLP/HTTP to the collector at endpoint, a
// base URL such as http://localhost:4318, and makes that provider the global
// one. An empty endpoint does nothing, so a runtime without a collector stays
// quiet. Call the returned function at shutdown to flush.
//
// Exporter errors go to log. The global handler would write them to stderr in
// its own format, and agenthub mcp must keep stdout for the protocol.
func SetupMetrics(ctx context.Context, log *slog.Logger, endpoint, version string) (func(context.Context) error, error) {
	if endpoint == "" {
		return func(context.Context) error { return nil }, nil
	}
	exp, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(strings.TrimRight(endpoint, "/")+"/v1/metrics"))
	if err != nil {
		return nil, err
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		log.Warn("telemetry error", "error", err)
	}))
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)),
		sdkmetric.WithResource(resource.NewSchemaless(
			semconv.ServiceName(serviceName),
			semconv.ServiceVersion(version),
		)),
	)
	otel.SetMeterProvider(mp)
	return mp.Shutdown, nil
}
