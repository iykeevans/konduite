package events_test

import (
	"testing"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry/telemetrytest"
)

func TestEnqueueStoresTraceContextOfTheEnqueueSpan(t *testing.T) {
	exp := telemetrytest.Use(t)
	ctx, parent := telemetry.Tracer().Start(t.Context(), "request")
	out := &fakeOutbox{}
	if _, err := events.Enqueue(ctx, out, connected(uuid.New(), uuid.New())); err != nil {
		t.Fatal(err)
	}
	parent.End()

	row, _ := onlyRow(t, out)
	stored := trace.SpanContextFromContext(telemetry.Unmarshal(t.Context(), row.TraceContext))
	if stored.TraceID() != parent.SpanContext().TraceID() {
		t.Errorf("stored trace id = %s, want %s", stored.TraceID(), parent.SpanContext().TraceID())
	}
	var enqueue string
	for _, s := range exp.GetSpans() {
		if s.Name == "outbox.enqueue" {
			enqueue = s.SpanContext.SpanID().String()
		}
	}
	if enqueue == "" || stored.SpanID().String() != enqueue {
		t.Errorf("stored span id = %s, want the outbox.enqueue span %q", stored.SpanID(), enqueue)
	}
}

func TestEnqueueWithTracingOffStoresNoTraceContext(t *testing.T) {
	out := &fakeOutbox{}
	if _, err := events.Enqueue(t.Context(), out, connected(uuid.New(), uuid.New())); err != nil {
		t.Fatal(err)
	}
	if row, _ := onlyRow(t, out); row.TraceContext != nil {
		t.Errorf("trace context = %s, want nil", row.TraceContext)
	}
}
