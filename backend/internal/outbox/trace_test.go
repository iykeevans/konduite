package outbox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry/telemetrytest"
	"github.com/iykeevans/konduite/backend/internal/store"
)

type capturingOutbox struct {
	rows []store.InsertOutboxEventParams
}

func (c *capturingOutbox) InsertOutboxEvent(_ context.Context, arg store.InsertOutboxEventParams) (store.OutboxEvent, error) {
	c.rows = append(c.rows, arg)
	return store.OutboxEvent{ID: arg.ID}, nil
}

type spyPublisher struct{ ctx context.Context }

func (p *spyPublisher) Publish(ctx context.Context, _, _ string, _ []byte) error {
	p.ctx = ctx
	return nil
}

// One trace id must span the request, the outbox row, the relay publish and
// what a consumer extracts from the NATS headers that publish sets.
func TestOneTraceSpansRequestOutboxRelayAndConsumer(t *testing.T) {
	exp := telemetrytest.Use(t)

	out := &capturingOutbox{}
	handler := telemetry.HTTPMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ev := events.Event{Type: "runtime.connected", Version: 1, WorkspaceID: uuid.New(), AggregateID: uuid.New(),
			Data: map[string]string{"runtime_id": uuid.NewString()}}
		if _, err := events.Enqueue(r.Context(), out, ev); err != nil {
			t.Error(err)
		}
	}))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/messages", nil)
	req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	handler.ServeHTTP(httptest.NewRecorder(), req)
	if len(out.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(out.rows))
	}
	row := out.rows[0]

	spy := &spyPublisher{}
	r := &Relay{pub: spy, cfg: Config{}.withDefaults()}
	if err := r.publish(t.Context(), store.ClaimOutboxBatchRow{
		ID: row.ID, EventType: row.EventType, Payload: row.Payload, TraceContext: row.TraceContext,
	}); err != nil {
		t.Fatal(err)
	}

	const want = "4bf92f3577b34da6a3ce929d0e0e4736"
	if got := trace.SpanContextFromContext(spy.ctx).TraceID().String(); got != want {
		t.Errorf("publish ctx trace id = %s, want %s", got, want)
	}
	hdr := map[string][]string{}
	telemetry.InjectHeader(spy.ctx, hdr)
	consumer := trace.SpanContextFromContext(telemetry.ExtractHeader(t.Context(), hdr))
	if consumer.TraceID().String() != want {
		t.Errorf("consumer trace id = %s, want %s", consumer.TraceID(), want)
	}

	names := map[string]bool{}
	for _, s := range exp.GetSpans() {
		if s.SpanContext.TraceID().String() != want {
			t.Errorf("span %q is in trace %s, want %s", s.Name, s.SpanContext.TraceID(), want)
		}
		names[s.Name] = true
	}
	for _, n := range []string{"POST /api/v1/messages", "outbox.enqueue", "outbox.publish"} {
		if !names[n] {
			t.Errorf("missing span %q; have %v", n, names)
		}
	}
}
