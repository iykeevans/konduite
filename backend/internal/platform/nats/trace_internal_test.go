package nats

import (
	"context"
	"log/slog"
	"testing"

	natsgo "github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/trace"

	"github.com/iykeevans/konduite/backend/internal/platform/telemetry"
	"github.com/iykeevans/konduite/backend/internal/platform/telemetry/telemetrytest"
)

func TestPublishMessageCarriesTraceparent(t *testing.T) {
	telemetrytest.Use(t)
	ctx, span := telemetry.Tracer().Start(t.Context(), "relay")
	defer span.End()

	m := publishMessage(ctx, "agenthub.x", "id-1", []byte("d"))
	if got := m.Header.Get(jetstream.MsgIDHeader); got != "id-1" {
		t.Errorf("msg id = %q", got)
	}
	remote := trace.SpanContextFromContext(telemetry.ExtractHeader(t.Context(), m.Header))
	if remote.TraceID() != span.SpanContext().TraceID() {
		t.Errorf("header trace id = %s, want %s", remote.TraceID(), span.SpanContext().TraceID())
	}
}

type fakeMsg struct {
	jetstream.Msg
	header natsgo.Header
	acked  bool
}

func (f *fakeMsg) Headers() natsgo.Header { return f.header }
func (f *fakeMsg) Subject() string        { return "agenthub.x" }
func (f *fakeMsg) Data() []byte           { return nil }
func (f *fakeMsg) Ack() error             { f.acked = true; return nil }
func (f *fakeMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{NumDelivered: 1}, nil
}

func TestHandleRunsHandlerInThePublishersTrace(t *testing.T) {
	exp := telemetrytest.Use(t)
	pubCtx, span := telemetry.Tracer().Start(t.Context(), "relay")
	m := publishMessage(pubCtx, "agenthub.x", "id-1", nil)
	span.End()

	var seen trace.SpanContext
	h := func(ctx context.Context, _ Delivery) error {
		seen = trace.SpanContextFromContext(ctx)
		return nil
	}
	spec, err := ConsumerSpec{Durable: "c", FilterSubjects: []string{"agenthub.>"}, Logger: slog.Default()}.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	msg := &fakeMsg{header: m.Header}
	(&Client{}).handle(t.Context(), spec, h, msg)

	if !msg.acked {
		t.Error("message not acked")
	}
	if seen.TraceID() != span.SpanContext().TraceID() {
		t.Errorf("handler trace id = %s, want %s", seen.TraceID(), span.SpanContext().TraceID())
	}
	var consume trace.SpanID
	for _, s := range exp.GetSpans() {
		if s.Name == "c process" {
			consume = s.SpanContext.SpanID()
			if s.Parent.SpanID() != span.SpanContext().SpanID() {
				t.Errorf("consume span parent = %s, want the publisher span", s.Parent.SpanID())
			}
		}
	}
	if seen.SpanID() != consume || !consume.IsValid() {
		t.Errorf("handler span id = %s, want the consume span %s", seen.SpanID(), consume)
	}
}
