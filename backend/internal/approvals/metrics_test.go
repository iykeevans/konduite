package approvals

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func newMetricsHarness(t *testing.T) (*harness, *sdkmetric.ManualReader) {
	t.Helper()
	r := sdkmetric.NewManualReader()
	return newHarness(t, WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r)))), r
}

// seriesCount returns the count of the data point whose attributes equal want
// exactly, or 0 when none match. Extra attributes fail the match, because
// bounded labels are the point of these metrics.
func seriesCount(t *testing.T, r *sdkmetric.ManualReader, name string, want map[string]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	wantSet := make([]attribute.KeyValue, 0, len(want))
	for k, v := range want {
		wantSet = append(wantSet, attribute.String(k, v))
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					if dp.Attributes.Equals(attrSet(wantSet)) {
						return dp.Value
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					if dp.Attributes.Equals(attrSet(wantSet)) {
						return int64(dp.Count) //nolint:gosec // a sample count will not reach 2^63 in a test
					}
				}
			}
		}
	}
	return 0
}

func attrSet(kv []attribute.KeyValue) *attribute.Set {
	s := attribute.NewSet(kv...)
	return &s
}

func TestMetricsCountEachCommittedChangeOnce(t *testing.T) {
	h, reader := newMetricsHarness(t)
	ctx := context.Background()

	approved := h.create(t, h.developer)
	denied := h.create(t, h.developer)
	cancelled := h.create(t, h.developer)
	expired := h.create(t, h.developer)

	if _, err := h.svc.Approve(ctx, h.owner, approved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Approve(ctx, h.owner, approved.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Deny(ctx, h.owner, denied.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Cancel(ctx, h.developer, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Approve(ctx, h.owner, approved.ID); err != nil {
		t.Fatal(err)
	}
	h.now = expired.ExpiresAt
	_, _ = h.svc.Approve(ctx, h.owner, expired.ID)

	if got := seriesCount(t, reader, "konduite.approval.requested", map[string]string{"kind": "external_action"}); got != 4 {
		t.Fatalf("requested = %d, want 4", got)
	}
	for status, want := range map[string]int64{"approved": 1, "denied": 1, "cancelled": 1, "expired": 1} {
		attrs := map[string]string{"kind": "external_action", "status": status}
		if got := seriesCount(t, reader, "konduite.approval.decided", attrs); got != want {
			t.Fatalf("decided{status=%s} = %d, want %d (repeats and refusals count nothing)", status, got, want)
		}
		if got := seriesCount(t, reader, "konduite.approval.wait", attrs); got != want {
			t.Fatalf("wait{status=%s} samples = %d, want %d", status, got, want)
		}
	}
}

func TestRefusedDecisionCountsNothing(t *testing.T) {
	h, reader := newMetricsHarness(t)
	r := h.create(t, h.agent)
	if _, err := h.svc.Approve(context.Background(), h.developer, r.ID); err == nil {
		t.Fatal("developer Approve() succeeded, want forbidden")
	}
	for _, status := range []string{"approved", "denied", "cancelled", "expired"} {
		if got := seriesCount(t, reader, "konduite.approval.decided", map[string]string{"kind": "external_action", "status": status}); got != 0 {
			t.Fatalf("decided{status=%s} = %d after a refused decision, want 0", status, got)
		}
	}
}

func TestLogsCarryIdsAndNeverThePayload(t *testing.T) {
	h := newHarness(t)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	r, err := h.svc.Create(context.Background(), h.developer, h.project, CreateInput{
		Kind: "external_action", Payload: map[string]string{"target": "very-secret-target"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(time.Minute)
	if _, err := h.svc.Approve(context.Background(), h.owner, r.ID); err != nil {
		t.Fatal(err)
	}

	out := buf.String()
	for _, want := range []string{`"msg":"approval requested"`, `"msg":"approval decided"`, r.ID.String(), `"status":"approved"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("log output lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "very-secret-target") {
		t.Fatalf("log output holds the payload:\n%s", out)
	}
}
