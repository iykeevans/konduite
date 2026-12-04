package gateway_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/backend/internal/gateway"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type metricsHarness struct {
	*harness
	reader *metric.ManualReader
	clock  *fakeClock
}

func newMetricsHarness(t *testing.T) *metricsHarness {
	t.Helper()
	reader := metric.NewManualReader()
	clock := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	h := newHarness(t, func(cfg *gateway.Config) {
		cfg.MeterProvider = metric.NewMeterProvider(metric.WithReader(reader))
		cfg.Now = clock.Now
	})
	return &metricsHarness{harness: h, reader: reader, clock: clock}
}

func (m *metricsHarness) collect(t *testing.T, name string) metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := m.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, mm := range sm.Metrics {
			if mm.Name == name {
				return mm.Data
			}
		}
	}
	return nil
}

func (m *metricsHarness) sum(t *testing.T, name string) int64 {
	t.Helper()
	d, ok := m.collect(t, name).(metricdata.Sum[int64])
	if !ok {
		return 0
	}
	var total int64
	for _, dp := range d.DataPoints {
		if len(dp.Attributes.ToSlice()) != 0 {
			t.Errorf("%s has attributes %v, want none", name, dp.Attributes)
		}
		total += dp.Value
	}
	return total
}

func (m *metricsHarness) gaugeValue(t *testing.T, name string) (float64, bool) {
	t.Helper()
	g, ok := m.collect(t, name).(metricdata.Gauge[float64])
	if !ok || len(g.DataPoints) == 0 {
		return 0, false
	}
	return g.DataPoints[0].Value, true
}

func TestActiveConnectionsGoesUpOnHelloAndDownOnDisconnect(t *testing.T) {
	m := newMetricsHarness(t)
	const active = "konduite.gateway.connections.active"

	if got := m.sum(t, active); got != 0 {
		t.Fatalf("before any connection = %d, want 0", got)
	}
	c, _ := m.connected(t)
	if got := m.sum(t, active); got != 1 {
		t.Fatalf("while connected = %d, want 1", got)
	}

	_ = c.Close(websocket.StatusNormalClosure, "bye")
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	if err := m.gw.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if got := m.sum(t, active); got != 0 {
		t.Fatalf("after disconnect = %d, want 0", got)
	}
}

func TestAConnectionThatNeverSaysHelloIsNotCounted(t *testing.T) {
	m := newMetricsHarness(t)
	m.runtime("tok")
	c := m.dial(t)
	_ = closeCode(t, c)
	if got := m.sum(t, "konduite.gateway.connections.active"); got != 0 {
		t.Fatalf("active = %d, want 0", got)
	}
}

func TestReconnectsCountOnlyRuntimesSeenBefore(t *testing.T) {
	m := newMetricsHarness(t)
	const reconnects = "konduite.gateway.reconnects"

	first, _ := m.connected(t)
	if got := m.sum(t, reconnects); got != 0 {
		t.Fatalf("first connection counted %d reconnects, want 0", got)
	}

	// Same token, so the same runtime id: the newer connection replaces the first.
	second := m.dial(t)
	send(t, second, helloFrame(t))
	recv(t, m.agents.calls, "SyncFromHello")
	recv(t, m.bus.subscribed, "subscribe")
	_ = closeCode(t, first)
	if got := m.sum(t, reconnects); got != 1 {
		t.Fatalf("second connection for the same runtime = %d, want 1", got)
	}
}

func TestLastFrameAgeIsTheOldestOpenConnectionAndResetsOnAFrame(t *testing.T) {
	m := newMetricsHarness(t)
	const age = "konduite.gateway.last_frame_age"

	if _, ok := m.gaugeValue(t, age); ok {
		t.Fatal("age reported with no connection")
	}
	c, _ := m.connected(t)
	m.clock.advance(30 * time.Second)
	if got, ok := m.gaugeValue(t, age); !ok || got != 30 {
		t.Fatalf("age after 30s of silence = %v (reported %v), want 30", got, ok)
	}

	send(t, c, frame(t, "runtime.heartbeat", map[string]any{}))
	recv(t, m.received, "frame")
	if got, ok := m.gaugeValue(t, age); !ok || got != 0 {
		t.Fatalf("age right after a frame = %v (reported %v), want 0", got, ok)
	}
}
