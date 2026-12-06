package telemetry_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/iykeevans/konduite/runtime/internal/telemetry"
)

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestSetupMetricsWithoutAnEndpointLeavesTheGlobalProviderAlone(t *testing.T) {
	before := otel.GetMeterProvider()
	shutdown, err := telemetry.SetupMetrics(t.Context(), quiet(), "", "dev")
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

func TestSetupMetricsExportsToTheEndpointOnShutdown(t *testing.T) {
	type hit struct{ path, contentType string }
	got := make(chan hit, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- hit{r.URL.Path, r.Header.Get("Content-Type")}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { otel.SetMeterProvider(noop.NewMeterProvider()) })

	// A trailing slash on the configured base must not double up in the path.
	shutdown, err := telemetry.SetupMetrics(t.Context(), quiet(), srv.URL+"/", "1.2.3")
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
	case h := <-got:
		if h.path != "/v1/metrics" {
			t.Fatalf("exported to %q, want /v1/metrics", h.path)
		}
		if h.contentType != "application/x-protobuf" {
			t.Fatalf("Content-Type = %q, want application/x-protobuf", h.contentType)
		}
	default:
		t.Fatal("nothing exported on shutdown")
	}
}

func TestSetupMetricsRoutesExporterErrorsToTheRuntimeLog(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	t.Cleanup(func() { otel.SetMeterProvider(noop.NewMeterProvider()) })

	shutdown, err := telemetry.SetupMetrics(t.Context(), log, "http://127.0.0.1:1", "dev")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = shutdown(context.Background()) })

	otel.Handle(errors.New("export blew up"))
	if out := buf.String(); !strings.Contains(out, "export blew up") || !strings.Contains(out, "level=WARN") {
		t.Fatalf("log = %q, want a warn line carrying the exporter error", out)
	}
}
