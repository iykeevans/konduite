//go:build integration

package deliveries_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

type chanConn struct{ frames chan contracts.Frame }

func (c chanConn) Send(_ context.Context, f contracts.Frame) error {
	c.frames <- f
	return nil
}

func (w *world) routed(kind conversations.ParticipantKind, sender uuid.UUID) uuid.UUID {
	w.t.Helper()
	msg, _ := w.send(kind, sender)
	w.relayAll()
	if err := w.handledOnce(); err != nil {
		w.t.Fatalf("Handle = %v", err)
	}
	return msg
}

func (w *world) frameFor(conn chanConn) contracts.Frame {
	w.t.Helper()
	select {
	case f := <-conn.frames:
		return f
	case <-time.After(waitFor):
		w.t.Fatal("no frame was pushed")
		return contracts.Frame{}
	}
}

func (w *world) outboxCount(eventType string) int {
	w.t.Helper()
	var n int
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM outbox_events WHERE event_type = $1`, eventType).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestPushedFrameIsAckedOnceAndOnlyByItsRuntime(t *testing.T) {
	w := setup(t)
	msg := w.routed(conversations.KindUser, w.alice)

	rt1, rt2 := chanConn{make(chan contracts.Frame, 4)}, chanConn{make(chan contracts.Frame, 4)}
	p := deliveries.NewPusher(w.pool, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deliveries.Attach(ctx, p, w.rt1, rt1)
	deliveries.Attach(ctx, p, w.rt2, rt2)

	f1, f2 := w.frameFor(rt1), w.frameFor(rt2)
	for _, f := range []contracts.Frame{f1, f2} {
		raw, _ := json.Marshal(f)
		if _, err := validate.Frame(raw); err != nil {
			t.Fatalf("pushed frame fails its schema: %v", err)
		}
	}
	var d1 contracts.MessageDeliver
	if err := json.Unmarshal(f1.Data, &d1); err != nil {
		t.Fatal(err)
	}
	if d1.MessageID != msg.String() || len(d1.Deliveries) != 2 {
		t.Fatalf("runtime 1 frame = %+v, want the message with its two agent deliveries", d1)
	}

	ack := deliveries.NewAcknowledger(w.pool)
	id1, id2 := uuid.MustParse(f1.ID), uuid.MustParse(f2.ID)

	if n, err := ack.Acknowledge(t.Context(), w.rt2, id1); err != nil || n != 0 {
		t.Fatalf("runtime 2 acking runtime 1's frame = %d, %v; want 0, nil", n, err)
	}
	if n, err := ack.Acknowledge(t.Context(), w.rt1, id1); err != nil || n != 2 {
		t.Fatalf("Acknowledge = %d, %v; want 2, nil", n, err)
	}
	if n, err := ack.Acknowledge(t.Context(), w.rt1, id1); err != nil || n != 0 {
		t.Fatalf("repeat Acknowledge = %d, %v; want 0, nil", n, err)
	}
	if got := w.outboxCount("message.acknowledged"); got != 2 {
		t.Fatalf("message.acknowledged rows = %d, want 2, one per changed delivery", got)
	}

	if n, err := ack.Acknowledge(t.Context(), w.rt2, id2); err != nil || n != 1 {
		t.Fatalf("runtime 2 Acknowledge = %d, %v; want 1, nil", n, err)
	}
	for _, r := range w.deliveries(msg) {
		switch {
		case r.RuntimeID == nil:
			if r.Status != "pending" {
				t.Errorf("user delivery status = %s, want pending", r.Status)
			}
		case r.Status != "acknowledged" || r.AcknowledgedAt == nil:
			t.Errorf("delivery %s = %s, want acknowledged", r.ID, r.Status)
		}
	}
}

func TestReconnectResendsSentButUnackedFramesUnderTheSameId(t *testing.T) {
	w := setup(t)
	w.routed(conversations.KindUser, w.alice)
	ctx1, cancel1 := context.WithCancel(t.Context())
	first := chanConn{make(chan contracts.Frame, 4)}
	p := deliveries.NewPusher(w.pool, nil)
	deliveries.Attach(ctx1, p, w.rt2, first)
	original := w.frameFor(first)
	cancel1()

	second := chanConn{make(chan contracts.Frame, 4)}
	ctx2, cancel2 := context.WithCancel(t.Context())
	defer cancel2()
	deliveries.Attach(ctx2, p, w.rt2, second)
	if again := w.frameFor(second); again.ID != original.ID {
		t.Fatalf("resent frame id %s, want the original %s so the runtime inbox drops the duplicate", again.ID, original.ID)
	}

	if _, err := deliveries.NewAcknowledger(w.pool).Acknowledge(t.Context(), w.rt2, uuid.MustParse(original.ID)); err != nil {
		t.Fatal(err)
	}
	third := chanConn{make(chan contracts.Frame, 4)}
	ctx3, cancel3 := context.WithCancel(t.Context())
	defer cancel3()
	deliveries.Attach(ctx3, p, w.rt2, third)
	select {
	case f := <-third.frames:
		t.Fatalf("an acknowledged frame %s was pushed again", f.ID)
	case <-time.After(300 * time.Millisecond):
	}
}

func TestAcknowledgeRecordsOneLatencySamplePerChangedRow(t *testing.T) {
	w := setup(t)
	w.routed(conversations.KindUser, w.alice)
	conn := chanConn{make(chan contracts.Frame, 4)}
	p := deliveries.NewPusher(w.pool, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deliveries.Attach(ctx, p, w.rt1, conn)
	f := w.frameFor(conn)

	reader := sdkmetric.NewManualReader()
	ack := deliveries.NewAcknowledger(w.pool, deliveries.WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))))
	for range 2 {
		if _, err := ack.Acknowledge(t.Context(), w.rt1, uuid.MustParse(f.ID)); err != nil {
			t.Fatal(err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	var count uint64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if h, ok := m.Data.(metricdata.Histogram[float64]); ok && m.Name == "konduite.delivery.latency" {
				for _, dp := range h.DataPoints {
					count += dp.Count
					if dp.Sum < 0 {
						t.Errorf("latency sum = %v, want non-negative", dp.Sum)
					}
				}
			}
		}
	}
	if count != 2 {
		t.Errorf("latency samples = %d, want 2: one per acknowledged row, none for the repeat ack", count)
	}
}
