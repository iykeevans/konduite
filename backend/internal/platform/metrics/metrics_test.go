package metrics_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/iykeevans/konduite/backend/internal/platform/metrics"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestSetupWithoutAnEndpointLeavesTheGlobalProviderAlone(t *testing.T) {
	before := otel.GetMeterProvider()
	shutdown, err := metrics.Setup(t.Context(), "konduite-api", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if otel.GetMeterProvider() != before {
		t.Fatal("global meter provider changed without an endpoint")
	}
	if err := shutdown(t.Context()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestSetupExportsToTheOTLPEndpointOnShutdown(t *testing.T) {
	got := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { otel.SetMeterProvider(noop.NewMeterProvider()) })

	shutdown, err := metrics.Setup(t.Context(), "konduite-api", env(map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL,
	}))
	if err != nil {
		t.Fatal(err)
	}
	c, err := otel.GetMeterProvider().Meter("test").Int64Counter("test.count")
	if err != nil {
		t.Fatal(err)
	}
	c.Add(t.Context(), 1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case path := <-got:
		if path != "/v1/metrics" {
			t.Fatalf("exported to %q, want /v1/metrics", path)
		}
	default:
		t.Fatal("nothing exported on shutdown")
	}
}
