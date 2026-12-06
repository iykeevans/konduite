package claudecode

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func meter() (*sdkmetric.ManualReader, *sdkmetric.MeterProvider) {
	r := sdkmetric.NewManualReader()
	return r, sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))
}

func findMetric(t *testing.T, r *sdkmetric.ManualReader, name string) (metricdata.Metrics, bool) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m, true
			}
		}
	}
	return metricdata.Metrics{}, false
}

// wantOneRun asserts exactly one execution was counted with only the outcome
// label, and one duration sample.
func wantOneRun(t *testing.T, r *sdkmetric.ManualReader, outcome string) {
	t.Helper()
	count, ok := findMetric(t, r, "konduite.runtime.claude_code.executions")
	if !ok {
		t.Fatal("konduite.runtime.claude_code.executions not recorded")
	}
	sum := count.Data.(metricdata.Sum[int64])
	if len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 1 {
		t.Fatalf("counter points = %+v, want one point of 1", sum.DataPoints)
	}
	want := attribute.NewSet(attribute.String("outcome", outcome))
	if !sum.DataPoints[0].Attributes.Equals(&want) {
		t.Fatalf("attributes = %v, want only outcome=%s", sum.DataPoints[0].Attributes, outcome)
	}
	dur, ok := findMetric(t, r, "konduite.runtime.claude_code.execution.duration")
	if !ok {
		t.Fatal("konduite.runtime.claude_code.execution.duration not recorded")
	}
	if h := dur.Data.(metricdata.Histogram[float64]); len(h.DataPoints) != 1 || h.DataPoints[0].Count != 1 {
		t.Fatalf("histogram points = %+v, want one sample", h.DataPoints)
	}
}

func TestMetricsCountOutcomes(t *testing.T) {
	tests := []struct {
		name    string
		lines   []string
		exitErr error
		cancel  bool
		want    string
	}{
		{name: "success result", lines: []string{initLine, textLine, resultOK}, want: "completed"},
		{name: "error result", lines: []string{initLine, `{"type":"result","subtype":"error_during_execution","is_error":true}`}, exitErr: errors.New("exit status 1"), want: "failed"},
		{name: "exit without a result", lines: []string{initLine}, exitErr: errors.New("exit status 1"), want: "failed"},
		{name: "canceled", lines: []string{initLine}, cancel: true, exitErr: errors.New("signal: interrupt"), want: "canceled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, mp := meter()
			a, fr := newFake(tt.lines...)
			a.WithMeterProvider(mp)
			fr.exitErr = tt.exitErr
			fr.hang = tt.cancel
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h, err := a.Start(ctx, input("m1"))
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			if tt.cancel {
				<-h.Events()
				cancel()
			}
			collect(t, h)
			wantOneRun(t, r, tt.want)
		})
	}
}

func TestStartFailuresAreCounted(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*fakeRunner)
	}{
		{name: "binary missing", setup: func(r *fakeRunner) { r.lookErr = exec.ErrNotFound }},
		{name: "process will not start", setup: func(r *fakeRunner) { r.startErr = errors.New("fork failed") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, mp := meter()
			a, fr := newFake()
			a.WithMeterProvider(mp)
			tt.setup(fr)
			if _, err := a.Start(context.Background(), input("m1")); err == nil {
				t.Fatal("Start() error = nil, want a failure")
			}
			wantOneRun(t, r, "start_failed")
		})
	}
}

func TestResumeOfUnknownSessionIsCountedAsStartFailed(t *testing.T) {
	r, mp := meter()
	a, fr := newFake(resumeMissing)
	a.WithMeterProvider(mp)
	fr.exitErr = errors.New("exit status 1")
	in := input("m1")
	in.SessionID = "stale-1"
	if _, err := a.Start(context.Background(), in); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("Start() error = %v, want ErrSessionNotFound", err)
	}
	wantOneRun(t, r, "start_failed")
}

func TestRejectedInputIsNotCounted(t *testing.T) {
	r, mp := meter()
	a, _ := newFake()
	a.WithMeterProvider(mp)
	in := input("")
	if _, err := a.Start(context.Background(), in); err == nil {
		t.Fatal("Start() error = nil, want ErrMissingMessageID")
	}
	if _, ok := findMetric(t, r, "konduite.runtime.claude_code.executions"); ok {
		t.Error("a rejected input was counted as an execution")
	}
}

func TestStartFailureLogOmitsContent(t *testing.T) {
	var buf bytes.Buffer
	a, fr := newFake()
	a.WithLogger(slog.New(slog.NewTextHandler(&buf, nil)))
	fr.startErr = errors.New("fork failed")
	in := input("m-fail")
	in.Content = "SECRET-PROMPT"
	if _, err := a.Start(context.Background(), in); err == nil {
		t.Fatal("Start() error = nil")
	}
	got := buf.String()
	if !strings.Contains(got, "claudecode run not started") || !strings.Contains(got, "m-fail") {
		t.Errorf("log = %q, want a not-started line with the message id", got)
	}
	if strings.Contains(got, "SECRET-PROMPT") {
		t.Errorf("log leaks the prompt:\n%s", got)
	}
}
