package deliveries

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestDecide(t *testing.T) {
	tests := []struct {
		name       string
		ackOverdue bool
		attempts   int32
		want       outcome
		wantReason string
	}{
		{name: "sent once and overdue is retried", ackOverdue: true, attempts: 1, want: outcomeRequeue},
		{name: "sent one short of the limit is retried", ackOverdue: true, attempts: 4, want: outcomeRequeue},
		{name: "sent at the limit fails", ackOverdue: true, attempts: 5, want: outcomeFail, wantReason: reasonMaxAttempts},
		{name: "sent past the limit fails", ackOverdue: true, attempts: 9, want: outcomeFail, wantReason: reasonMaxAttempts},
		{name: "pending past the ttl expires", ackOverdue: false, attempts: 0, want: outcomeFail, wantReason: reasonExpired},
		{name: "a requeued row past the ttl expires, whatever its attempts", ackOverdue: false, attempts: 3, want: outcomeFail, wantReason: reasonExpired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason := decide(tt.ackOverdue, tt.attempts, 5)
			if got != tt.want || reason != tt.wantReason {
				t.Errorf("decide(%v, %d, 5) = %v, %q; want %v, %q", tt.ackOverdue, tt.attempts, got, reason, tt.want, tt.wantReason)
			}
		})
	}
}

func TestRunSweepsOncePerTickAndSurvivesAFailure(t *testing.T) {
	ticks := make(chan time.Time)
	calls := make(chan struct{})
	n := 0
	sweep := func(context.Context) (SweepResult, error) {
		n++
		calls <- struct{}{}
		if n == 1 {
			return SweepResult{}, errors.New("database unavailable")
		}
		return SweepResult{Requeued: 1}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- runLoop(ctx, ticks, sweep, nil) }()

	for i := 1; i <= 2; i++ {
		ticks <- time.Time{}
		<-calls
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("runLoop = %v, want nil on shutdown", err)
	}
	if n != 2 {
		t.Errorf("sweeps = %d, want 2, one per tick, the failed one included", n)
	}
}

func TestSweepMetrics(t *testing.T) {
	r, opt := newReader()
	m := newMetrics(newOptions(opt).meterProvider)
	m.observeSweep(context.Background(), 3, map[string]int64{reasonMaxAttempts: 2, reasonExpired: 1})

	sum, ok := collect(t, r, "konduite.delivery.redelivered").(metricdata.Sum[int64])
	if !ok || len(sum.DataPoints) != 1 || sum.DataPoints[0].Value != 3 {
		t.Fatalf("redelivered = %+v, want one point of 3", sum)
	}
	failed, ok := collect(t, r, "konduite.delivery.failed").(metricdata.Sum[int64])
	if !ok {
		t.Fatal("no konduite.delivery.failed")
	}
	got := map[string]int64{}
	for _, dp := range failed.DataPoints {
		v, _ := dp.Attributes.Value(attribute.Key("reason"))
		if dp.Attributes.Len() != 1 {
			t.Errorf("attributes = %v, want only reason", dp.Attributes)
		}
		got[v.AsString()] = dp.Value
	}
	if got[reasonMaxAttempts] != 2 || got[reasonExpired] != 1 {
		t.Errorf("failed by reason = %v, want max_attempts 2, expired 1", got)
	}
}
