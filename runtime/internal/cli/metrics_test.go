package cli

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/iykeevans/konduite/runtime/internal/config"
	"github.com/iykeevans/konduite/runtime/internal/version"
)

func TestSetupMetricsIsOffWithoutAnEndpoint(t *testing.T) {
	before := otel.GetMeterProvider()
	flush := setupMetrics(t.Context(), slog.New(slog.DiscardHandler), config.Default(), version.Info{Version: "dev"})
	flush()
	if otel.GetMeterProvider() != before {
		t.Fatal("global meter provider changed although otlp_endpoint is empty")
	}
}

func TestSetupMetricsFlushExportsToTheConfiguredEndpoint(t *testing.T) {
	got := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- r.URL.Path
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { otel.SetMeterProvider(noop.NewMeterProvider()) })

	cfg := config.Default()
	cfg.OTLPEndpoint = srv.URL
	flush := setupMetrics(t.Context(), slog.New(slog.DiscardHandler), cfg, version.Info{Version: "dev"})
	c, err := otel.GetMeterProvider().Meter("test").Int64Counter("test.count")
	if err != nil {
		t.Fatal(err)
	}
	c.Add(t.Context(), 1)
	flush()

	select {
	case p := <-got:
		if p != "/v1/metrics" {
			t.Fatalf("exported to %q, want /v1/metrics", p)
		}
	default:
		t.Fatal("flush exported nothing")
	}
}

func TestSetupMetricsFlushFailureIsLoggedNotFatal(t *testing.T) {
	var buf bytes.Buffer
	t.Cleanup(func() { otel.SetMeterProvider(noop.NewMeterProvider()) })
	cfg := config.Default()
	cfg.OTLPEndpoint = "http://127.0.0.1:1"
	flush := setupMetrics(t.Context(), slog.New(slog.NewTextHandler(&buf, nil)), cfg, version.Info{Version: "dev"})
	c, _ := otel.GetMeterProvider().Meter("test").Int64Counter("test.count")
	c.Add(t.Context(), 1)
	flush()
	if !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("log = %q, want a warning about the failed export", buf.String())
	}
}
