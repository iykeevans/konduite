package e2e_test

import (
	"testing"
	"time"
)

// percentile is nearest-rank over sorted seconds. It returns 0 for no samples.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(p*float64(len(sorted)) + 0.999999)
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// loadResult is what the load run measured. Latencies are creation to
// acknowledgement, in seconds, one per acknowledged runtime delivery.
type loadResult struct {
	Expected      int
	Acked         int
	PostFailures  int
	DuplicateRuns int
	P50, P95, P99 float64
	Max           float64
}

// thresholdViolations lists every documented threshold the run broke. The
// delivery P95 budget comes from ADR-007; the rest must hold exactly.
func thresholdViolations(r loadResult, p95Budget float64) []string {
	var out []string
	if r.PostFailures > 0 {
		out = append(out, "message POSTs failed")
	}
	if r.Acked != r.Expected {
		out = append(out, "not every runtime delivery was acknowledged")
	}
	if r.DuplicateRuns > 0 {
		out = append(out, "a runtime ran a message more than once")
	}
	if r.P95 > p95Budget {
		out = append(out, "delivery P95 is over the budget")
	}
	return out
}

func TestPercentileIsNearestRank(t *testing.T) {
	t.Parallel()
	ten := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	tests := []struct {
		name   string
		sorted []float64
		p      float64
		want   float64
	}{
		{"empty", nil, 0.95, 0},
		{"single sample", []float64{0.4}, 0.95, 0.4},
		{"p50 of ten", ten, 0.50, 5},
		{"p95 of ten is the max", ten, 0.95, 10},
		{"p90 of ten", ten, 0.90, 9},
		{"p95 of twenty is the nineteenth", twenty(), 0.95, 19},
		{"p100 is the last sample", ten, 1.0, 10},
		{"p0 clamps to the first sample", ten, 0, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := percentile(tc.sorted, tc.p); got != tc.want {
				t.Errorf("percentile(p=%v) = %v, want %v", tc.p, got, tc.want)
			}
		})
	}
}

func twenty() []float64 {
	out := make([]float64, 20)
	for i := range out {
		out[i] = float64(i + 1)
	}
	return out
}

func TestThresholdViolations(t *testing.T) {
	t.Parallel()
	budget := (2 * time.Second).Seconds()
	clean := loadResult{Expected: 100, Acked: 100, P95: 0.5}
	tests := []struct {
		name  string
		r     loadResult
		wantN int
	}{
		{"within every threshold", clean, 0},
		{"p95 at the budget passes", loadResult{Expected: 1, Acked: 1, P95: budget}, 0},
		{"p95 over the budget fails", loadResult{Expected: 1, Acked: 1, P95: budget + 0.01}, 1},
		{"failed posts fail", loadResult{Expected: 100, Acked: 100, P95: 0.5, PostFailures: 1}, 1},
		{"unacknowledged deliveries fail", loadResult{Expected: 100, Acked: 99, P95: 0.5}, 1},
		{"duplicate adapter runs fail", loadResult{Expected: 100, Acked: 100, P95: 0.5, DuplicateRuns: 2}, 1},
		{"every threshold broken reports each", loadResult{Expected: 100, Acked: 0, P95: 3, PostFailures: 1, DuplicateRuns: 1}, 4},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := thresholdViolations(tc.r, budget); len(got) != tc.wantN {
				t.Errorf("violations = %v, want %d", got, tc.wantN)
			}
		})
	}
}
