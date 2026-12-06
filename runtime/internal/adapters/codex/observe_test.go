package codex

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

func observed(t *testing.T, runner *fakeRunner) (*Adapter, *sdkmetric.ManualReader, *bytes.Buffer) {
	t.Helper()
	r := sdkmetric.NewManualReader()
	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	a := New(runner, WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))), WithLogger(log))
	return a, r, buf
}

func find(t *testing.T, r *sdkmetric.ManualReader, name string) metricdata.Aggregation {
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

func TestMetricsCountOutcomes(t *testing.T) {
	tests := []struct {
		name    string
		runner  *fakeRunner
		cancel  bool
		outcome string
	}{
		{name: "completed", runner: &fakeRunner{lines: happyLines}, outcome: "completed"},
		{name: "failed", runner: &fakeRunner{lines: []string{`{"type":"turn.failed"}`}}, outcome: "failed"},
		{name: "canceled", runner: &fakeRunner{lines: happyLines[:1], hang: true}, cancel: true, outcome: "canceled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, r, _ := observed(t, tt.runner)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h, err := a.Start(ctx, adapters.AgentInput{MessageID: "m1", Content: "hi"})
			if err != nil {
				t.Fatal(err)
			}
			if tt.cancel {
				cancel()
			}
			drain(t, h)

			sum, ok := find(t, r, "konduite.runtime.codex.executions").(metricdata.Sum[int64])
			if !ok || len(sum.DataPoints) != 1 {
				t.Fatalf("executions counter = %+v, want one data point", sum)
			}
			dp := sum.DataPoints[0]
			if v, _ := dp.Attributes.Value("outcome"); v.AsString() != tt.outcome || dp.Value != 1 || dp.Attributes.Len() != 1 {
				t.Errorf("counter = %v value %d, want outcome=%s only, value 1", dp.Attributes, dp.Value, tt.outcome)
			}
			hist, ok := find(t, r, "konduite.runtime.codex.execution.duration").(metricdata.Histogram[float64])
			if !ok || len(hist.DataPoints) != 1 || hist.DataPoints[0].Count != 1 {
				t.Errorf("duration histogram = %+v, want one sample", hist)
			}
		})
	}
}

func TestStartFailureIsCounted(t *testing.T) {
	a, r, _ := observed(t, &fakeRunner{runErr: errors.New("boom")})
	if _, err := a.Start(context.Background(), adapters.AgentInput{MessageID: "m1", Content: "hi"}); err == nil {
		t.Fatal("Start() error = nil, want error")
	}
	sum, ok := find(t, r, "konduite.runtime.codex.executions").(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 {
		t.Fatalf("counter = %+v, want one data point", sum)
	}
	if v, _ := sum.DataPoints[0].Attributes.Value("outcome"); v.AsString() != "start_failed" {
		t.Errorf("outcome = %q, want start_failed", v.AsString())
	}
}

func TestLogsNeverCarryContent(t *testing.T) {
	a, _, buf := observed(t, &fakeRunner{lines: append([]string{"not json secret-garbage"}, happyLines...)})
	h, err := a.Start(context.Background(), adapters.AgentInput{MessageID: "m1", Content: "secret-prompt", SessionID: "t-0"})
	if err != nil {
		t.Fatal(err)
	}
	drain(t, h)
	got := buf.String()
	for _, banned := range []string{"secret-prompt", "secret-garbage", "done"} {
		if strings.Contains(got, banned) {
			t.Errorf("log contains %q: %s", banned, got)
		}
	}
	for _, want := range []string{"codex execution started", "codex execution finished", "outcome=completed", "resume=true", "message_id=m1"} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q: %s", want, got)
		}
	}
}
