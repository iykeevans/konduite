package natsmetrics_test

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/platform/natsmetrics"
)

type fakeSource struct {
	consumers []natsmetrics.ConsumerStat
	dlq       int64
	err       error
}

func (f fakeSource) Consumers(context.Context) ([]natsmetrics.ConsumerStat, error) {
	return f.consumers, f.err
}

func (f fakeSource) DLQDepth(context.Context) (int64, error) { return f.dlq, f.err }

func collect(t *testing.T, src natsmetrics.Source) map[string]map[attribute.Set]int64 {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	if err := natsmetrics.Register(mp.Meter("test"), src); err != nil {
		t.Fatal(err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[attribute.Set]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			g, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("%s is not an int64 gauge", m.Name)
			}
			out[m.Name] = map[attribute.Set]int64{}
			for _, dp := range g.DataPoints {
				out[m.Name][dp.Attributes] = dp.Value
			}
		}
	}
	return out
}

func TestRegisterExportsLagAndDLQDepth(t *testing.T) {
	got := collect(t, fakeSource{
		consumers: []natsmetrics.ConsumerStat{
			{Stream: "AGENTHUB", Consumer: "message-router", NumPending: 7, NumAckPending: 2},
		},
		dlq: 3,
	})
	set := attribute.NewSet(attribute.String("stream", "AGENTHUB"), attribute.String("consumer", "message-router"))
	if v := got["konduite.nats.consumer.pending"][set]; v != 7 {
		t.Errorf("pending = %d, want 7", v)
	}
	if v := got["konduite.nats.consumer.ack_pending"][set]; v != 2 {
		t.Errorf("ack_pending = %d, want 2", v)
	}
	if v := got["konduite.nats.dlq.messages"][*attribute.EmptySet()]; v != 3 {
		t.Errorf("dlq = %d, want 3", v)
	}
}

func TestSourceErrorExportsNothing(t *testing.T) {
	got := collect(t, fakeSource{err: errors.New("nats down")})
	for name, pts := range got {
		if len(pts) != 0 {
			t.Errorf("%s exported %d points on source error", name, len(pts))
		}
	}
}
