package executions

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func newMetricsFixture(t *testing.T) (*fixture, *sdkmetric.ManualReader) {
	t.Helper()
	r := sdkmetric.NewManualReader()
	f := newFixtureWith(t, "contribute", WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))))
	return f, r
}

func collectMetric(t *testing.T, r *sdkmetric.ManualReader, name string) metricdata.Aggregation {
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

// seriesCount returns the count of the one data point whose attributes equal
// want, or 0 when no point matches. It fails when attributes hold more than
// want, because bounded labels are the point of these metrics.
func seriesCount(t *testing.T, r *sdkmetric.ManualReader, name string, want map[string]string) int64 {
	t.Helper()
	switch data := collectMetric(t, r, name).(type) {
	case metricdata.Sum[int64]:
		for _, dp := range data.DataPoints {
			if matches(t, dp.Attributes, want) {
				return dp.Value
			}
		}
	case metricdata.Histogram[float64]:
		for _, dp := range data.DataPoints {
			if matches(t, dp.Attributes, want) {
				return int64(dp.Count) //nolint:gosec // a sample count will not reach 2^63 in a test
			}
		}
	}
	return 0
}

func matches(t *testing.T, set attribute.Set, want map[string]string) bool {
	t.Helper()
	if set.Len() != len(want) {
		return false
	}
	for k, v := range want {
		got, ok := set.Value(attribute.Key(k))
		if !ok || got.AsString() != v {
			return false
		}
	}
	return true
}

func TestStartCountsOnlyCreatedRuns(t *testing.T) {
	tests := []struct {
		name string
		// retries is how many times the same message and agent are started
		// after the first call.
		retries int
		want    int64
	}{
		{name: "first start is counted", retries: 0, want: 1},
		{name: "idempotent retries are not counted again", retries: 2, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, r := newMetricsFixture(t)
			f.start(t)
			for range tt.retries {
				if _, created, err := f.svc.Start(t.Context(), f.user, StartInput{MessageID: f.messageID, AgentID: f.agentID}); err != nil || created {
					t.Fatalf("retry = created %v, err %v; want the stored run", created, err)
				}
			}
			got := seriesCount(t, r, "konduite.execution.started", map[string]string{"provider": "claude"})
			if got != tt.want {
				t.Fatalf("started = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestCancelRecordsCompletionAndDuration(t *testing.T) {
	f, r := newMetricsFixture(t)
	e := f.start(t)
	if _, err := f.svc.Cancel(t.Context(), f.user, e.ID); err != nil {
		t.Fatal(err)
	}
	// A retried cancel changes nothing, so it must not be counted.
	if _, err := f.svc.Cancel(t.Context(), f.user, e.ID); err != nil {
		t.Fatal(err)
	}
	attrs := map[string]string{"provider": "claude", "state": "cancelled"}
	if got := seriesCount(t, r, "konduite.execution.completed", attrs); got != 1 {
		t.Errorf("completed = %d, want 1", got)
	}
	if got := seriesCount(t, r, "konduite.execution.duration", attrs); got != 1 {
		t.Errorf("duration samples = %d, want 1", got)
	}
}

func TestApprovalWaitRecordsTheWaitOnExit(t *testing.T) {
	tests := []struct {
		name    string
		to      Status
		outcome string
	}{
		{name: "approval returns the run to queued", to: StatusQueued, outcome: outcomeApproved},
		{name: "cancelling while waiting is a cancelled outcome", to: StatusCancelled, outcome: outcomeCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, r := newMetricsFixture(t)
			e := f.start(t)
			if _, _, _, err := f.repo.Transition(t.Context(), e.ID, StatusAwaitingApproval); err != nil {
				t.Fatal(err)
			}
			// Make the wait visible to the history read.
			f.repo.history[e.ID][len(f.repo.history[e.ID])-1].OccurredAt = time.Now().Add(-90 * time.Second)

			if tt.to == StatusCancelled {
				if _, err := f.svc.Cancel(t.Context(), f.user, e.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				updated, from, changed, err := f.repo.Transition(t.Context(), e.ID, tt.to)
				if err != nil || !changed {
					t.Fatalf("Transition = changed %v, err %v", changed, err)
				}
				f.svc.observeTransition(t.Context(), updated, from)
			}
			got := seriesCount(t, r, "konduite.execution.approval_wait", map[string]string{"provider": "claude", "outcome": tt.outcome})
			if got != 1 {
				t.Fatalf("approval_wait samples = %d, want 1", got)
			}
		})
	}
}

func TestTerminalStatesAreCountedWithTheirState(t *testing.T) {
	tests := []struct {
		name  string
		state Status
	}{
		{name: "succeeded", state: StatusSucceeded},
		{name: "failed", state: StatusFailed},
		{name: "cancelled", state: StatusCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, r := newMetricsFixture(t)
			e := f.start(t)
			finished := e.CreatedAt.Add(42 * time.Second)
			e.Status = tt.state
			e.FinishedAt = &finished
			f.svc.observeTransition(t.Context(), e, StatusRunning)

			attrs := map[string]string{"provider": "claude", "state": string(tt.state)}
			if got := seriesCount(t, r, "konduite.execution.completed", attrs); got != 1 {
				t.Errorf("completed = %d, want 1", got)
			}
			if got := seriesCount(t, r, "konduite.execution.duration", attrs); got != 1 {
				t.Errorf("duration samples = %d, want 1", got)
			}
		})
	}
}

func TestNonTerminalStatesAreNotCompletions(t *testing.T) {
	for _, s := range []Status{StatusQueued, StatusRunning, StatusAwaitingApproval} {
		t.Run(string(s), func(t *testing.T) {
			f, r := newMetricsFixture(t)
			e := f.start(t)
			e.Status = s
			f.svc.observeTransition(t.Context(), e, StatusQueued)
			if got := seriesCount(t, r, "konduite.execution.completed", map[string]string{"provider": "claude", "state": string(s)}); got != 0 {
				t.Fatalf("completed = %d, want 0", got)
			}
		})
	}
}

func TestAnUnreadableProviderIsLabelledUnknown(t *testing.T) {
	f, r := newMetricsFixture(t)
	f.repo.providerErr = errors.New("database unavailable")
	e := f.start(t)
	if _, err := f.svc.Cancel(t.Context(), f.user, e.ID); err != nil {
		t.Fatalf("Cancel err = %v; a metrics lookup must not fail the request", err)
	}
	if got := seriesCount(t, r, "konduite.execution.completed", map[string]string{"provider": unknownProvider, "state": "cancelled"}); got != 1 {
		t.Fatalf("completed under unknown provider = %d, want 1", got)
	}
}

func TestARefusedTransitionIsNotCounted(t *testing.T) {
	f, r := newMetricsFixture(t)
	e := f.start(t)
	f.setStatus(e.ID, StatusSucceeded)
	if _, err := f.svc.Cancel(t.Context(), f.user, e.ID); err == nil {
		t.Fatal("Cancel of a succeeded run succeeded")
	}
	if got := seriesCount(t, r, "konduite.execution.completed", map[string]string{"provider": "claude", "state": "cancelled"}); got != 0 {
		t.Fatalf("completed = %d, want 0 for a refused cancel", got)
	}
}

func TestApproveAndDenyRecordTheApprovalWait(t *testing.T) {
	tests := []struct {
		name    string
		decide  func(*fixture, Execution) error
		outcome string
	}{
		{"approve", func(f *fixture, e Execution) error { _, err := f.svc.Approve(t.Context(), f.user, e.ID); return err }, outcomeApproved},
		{"deny", func(f *fixture, e Execution) error { _, err := f.svc.Deny(t.Context(), f.user, e.ID); return err }, outcomeCancelled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, r := newMetricsFixture(t)
			e := f.start(t)
			if err := tt.decide(f, e); err != nil {
				t.Fatal(err)
			}
			got := seriesCount(t, r, "konduite.execution.approval_wait", map[string]string{"provider": "claude", "outcome": tt.outcome})
			if got != 1 {
				t.Fatalf("approval_wait samples = %d, want 1", got)
			}
		})
	}
}
