package runmetrics_test

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/runtime/internal/adapters/runmetrics"
)

func collect(t *testing.T, r *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	return rm
}

func find(rm metricdata.ResourceMetrics, name string) (metricdata.Metrics, bool) {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m, true
			}
		}
	}
	return metricdata.Metrics{}, false
}

func TestObserveRecordsOneCountAndDurationPerProvider(t *testing.T) {
	for _, provider := range []string{"codex", "claudecode"} {
		t.Run(provider, func(t *testing.T) {
			r := sdkmetric.NewManualReader()
			m := runmetrics.New(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r)), provider)
			m.Observe(runmetrics.Failed, 1500*time.Millisecond)

			rm := collect(t, r)
			count, ok := find(rm, "konduite.runtime."+provider+".executions")
			if !ok {
				t.Fatalf("no executions counter for %s", provider)
			}
			sum := count.Data.(metricdata.Sum[int64])
			if len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
				t.Fatalf("counter points = %+v, want one point of 1", sum.DataPoints)
			}
			want := attribute.NewSet(attribute.String("outcome", runmetrics.Failed))
			if !sum.DataPoints[0].Attributes.Equals(&want) {
				t.Fatalf("attributes = %v, want only outcome=failed", sum.DataPoints[0].Attributes)
			}
			dur, ok := find(rm, "konduite.runtime."+provider+".execution.duration")
			if !ok {
				t.Fatalf("no duration histogram for %s", provider)
			}
			h := dur.Data.(metricdata.Histogram[float64])
			if len(h.DataPoints) != 1 || h.DataPoints[0].Count != 1 || h.DataPoints[0].Sum != 1.5 {
				t.Fatalf("histogram points = %+v, want one sample of 1.5s", h.DataPoints)
			}
			if dur.Unit != "s" {
				t.Fatalf("duration unit = %q, want s", dur.Unit)
			}
		})
	}
}

func TestNewWithNilProviderUsesTheGlobalOne(t *testing.T) {
	if runmetrics.New(nil, "codex") == nil {
		t.Fatal("New(nil, ...) = nil, want a usable recorder")
	}
}
