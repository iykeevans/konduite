// Package metrics installs the process-wide OpenTelemetry meter provider.
// Instrumented packages take a metric.MeterProvider (defaulting to the
// global one) and never import this package.
package metrics

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
)

// Setup exports metrics over OTLP/HTTP to the collector named by
// OTEL_EXPORTER_OTLP_ENDPOINT or OTEL_EXPORTER_OTLP_METRICS_ENDPOINT and
// makes that provider the global one. With neither set it does nothing, so
// local runs without a collector stay quiet. Call the returned function at
// shutdown to flush.
func Setup(ctx context.Context, service string, getenv func(string) string) (func(context.Context) error, error) {
	url := getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT")
	if base := getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); url == "" && base != "" {
		url = strings.TrimRight(base, "/") + "/v1/metrics"
	}
	if url == "" {
		return func(context.Context) error { return nil }, nil
	}
	exp, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(url))
	if err != nil {
		return nil, err
	}
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)),
		sdkmetric.WithResource(resource.NewSchemaless(semconv.ServiceName(service))),
	)
	otel.SetMeterProvider(mp)
	return mp.Shutdown, nil
}
