package deliveries

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

func newReader() (*sdkmetric.ManualReader, Option) {
	r := sdkmetric.NewManualReader()
	return r, WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r)))
}

func collect(t *testing.T, r *sdkmetric.ManualReader, name string) metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m.Data
			}
		}
	}
	return nil
}

func failures(t *testing.T, r *sdkmetric.ManualReader, stage string) int64 {
	t.Helper()
	sum, ok := collect(t, r, "konduite.delivery.failures").(metricdata.Sum[int64])
	if !ok {
		return 0
	}
	for _, dp := range sum.DataPoints {
		if v, _ := dp.Attributes.Value(attribute.Key("stage")); v.AsString() == stage {
			if dp.Attributes.Len() != 1 {
				t.Errorf("failure attributes = %v, want only stage", dp.Attributes)
			}
			return dp.Value
		}
	}
	return 0
}

func waitFailures(t *testing.T, r *sdkmetric.ManualReader, stage string) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for failures(t, r, stage) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("%s failure was never counted", stage)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAFailedMarkCountsAMarkSentFailure(t *testing.T) {
	r, opt := newReader()
	st := newFakeStore(msgRows(1, "agent")...)
	st.failMarkOnce = true
	p := newPusher(st, nil, opt)
	p.retryDelay = time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	p.attach(ctx, uuid.New(), conn)
	recvFrame(t, conn)

	waitFailures(t, r, "mark_sent")
	if got := failures(t, r, "send"); got != 0 {
		t.Errorf("send failures = %d, want 0", got)
	}
}

func TestAFailedSendCountsASendFailure(t *testing.T) {
	r, opt := newReader()
	st := newFakeStore(msgRows(1, "agent")...)
	conn := &fakeConn{sent: make(chan contracts.Frame, 8), failing: true}
	p := newPusher(st, nil, opt)
	p.retryDelay = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.attach(ctx, uuid.New(), conn)

	waitFailures(t, r, "send")
}

func TestAListFailureCountsAListFailure(t *testing.T) {
	r, opt := newReader()
	st := &listFailStore{fakeStore: newFakeStore()}
	p := newPusher(st, nil, opt)
	p.retryDelay = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.attach(ctx, uuid.New(), &fakeConn{sent: make(chan contracts.Frame, 1)})

	waitFailures(t, r, "list")
}

type listFailStore struct{ *fakeStore }

func (listFailStore) ListUnacked(context.Context, uuid.UUID, []string, position, int) ([]store.ListUnackedDeliveriesRow, error) {
	return nil, errors.New("database unavailable")
}

func TestAckedDeliveriesRecordCreatedToAckedLatency(t *testing.T) {
	r, opt := newReader()
	m := newMetrics(newOptions(opt).meterProvider)
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	acked := created.Add(1500 * time.Millisecond)
	m.observeAcked([]store.MessageDelivery{
		{CreatedAt: created, AcknowledgedAt: &acked},
		{CreatedAt: created, AcknowledgedAt: &acked},
		{CreatedAt: created},
	})

	h, ok := collect(t, r, "konduite.delivery.latency").(metricdata.Histogram[float64])
	if !ok || len(h.DataPoints) != 1 {
		t.Fatalf("latency histogram = %#v", h)
	}
	dp := h.DataPoints[0]
	if dp.Count != 2 || dp.Sum != 3.0 {
		t.Errorf("count, sum = %d, %v; want 2, 3.0", dp.Count, dp.Sum)
	}
	if dp.Attributes.Len() != 0 {
		t.Errorf("latency attributes = %v, want none", dp.Attributes)
	}
}
