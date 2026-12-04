package telemetry_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/iykeevans/konduite/backend/internal/platform/telemetry"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry/telemetrytest"
)

func TestCarrierRoundTripKeepsTraceID(t *testing.T) {
	telemetrytest.Use(t)
	ctx, span := telemetry.Tracer().Start(context.Background(), "origin")
	defer span.End()

	raw := telemetry.Marshal(ctx)
	if len(raw) == 0 {
		t.Fatal("Marshal returned nothing for a sampled span")
	}
	got := telemetry.Unmarshal(context.Background(), raw)
	if tid := trace.SpanContextFromContext(got).TraceID(); tid != span.SpanContext().TraceID() {
		t.Errorf("trace id = %s, want %s", tid, span.SpanContext().TraceID())
	}
}

func TestMarshalWithoutSpanIsEmpty(t *testing.T) {
	telemetrytest.Use(t)
	if raw := telemetry.Marshal(context.Background()); raw != nil {
		t.Errorf("Marshal = %s, want nil", raw)
	}
}

func TestUnmarshalIgnoresGarbage(t *testing.T) {
	telemetrytest.Use(t)
	ctx := telemetry.Unmarshal(context.Background(), []byte("not json"))
	if trace.SpanContextFromContext(ctx).IsValid() {
		t.Error("garbage produced a valid span context")
	}
}

func TestHTTPMiddlewareContinuesIncomingTrace(t *testing.T) {
	exp := telemetrytest.Use(t)
	var inHandler trace.SpanContext
	h := telemetry.HTTPMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		inHandler = trace.SpanContextFromContext(r.Context())
	}))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/x", nil)
	req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	h.ServeHTTP(httptest.NewRecorder(), req)

	if got := inHandler.TraceID().String(); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("handler trace id = %s", got)
	}
	if len(exp.GetSpans()) != 1 {
		t.Errorf("spans = %d, want 1", len(exp.GetSpans()))
	}
}

func TestHTTPMiddlewareSkipsProbes(t *testing.T) {
	exp := telemetrytest.Use(t)
	h := telemetry.HTTPMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))
	if n := len(exp.GetSpans()); n != 0 {
		t.Errorf("spans = %d, want 0", n)
	}
}
