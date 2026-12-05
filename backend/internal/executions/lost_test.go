package executions

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

func (r *fakeRepo) FailRunningNotIn(_ context.Context, runtimeID uuid.UUID, keep []RunRef) ([]StatusReport, error) {
	r.failCalls = append(r.failCalls, failCall{runtimeID, keep})
	return r.failResult, nil
}

func (r *fakeRepo) FailRuntimeLost(_ context.Context, ttl time.Duration, limit int) ([]StatusReport, error) {
	r.lostCalls = append(r.lostCalls, ttl)
	return r.failResult, nil
}

var complete = true

func reconcileFrame(t *testing.T, rec contracts.RuntimeReconcile) contracts.Frame {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return contracts.Frame{ID: uuid.NewString(), Type: "runtime.reconcile", Version: 1, SentAt: time.Now().UTC(), Data: raw}
}

func TestApplyReconcileFailsOnlyWhenTheRuntimeSaysItsSetIsComplete(t *testing.T) {
	msg, agent := uuid.New(), uuid.New()
	tests := []struct {
		name     string
		rec      contracts.RuntimeReconcile
		wantCall bool
		wantKeep []RunRef
	}{
		{"an older runtime sends no running set", contracts.RuntimeReconcile{InFlight: []string{}}, false, nil},
		{"a list without the complete flag is not trusted", contracts.RuntimeReconcile{InFlight: []string{}, Running: []contracts.RuntimeReconcileRunningElem{{MessageID: msg.String(), AgentID: agent.String()}}}, false, nil},
		{"a complete empty set keeps nothing", contracts.RuntimeReconcile{InFlight: []string{}, RunningComplete: &complete}, true, []RunRef{}},
		{"a complete set keeps what it lists", contracts.RuntimeReconcile{InFlight: []string{}, RunningComplete: &complete, Running: []contracts.RuntimeReconcileRunningElem{{MessageID: msg.String(), AgentID: agent.String()}}}, true, []RunRef{{MessageID: msg, AgentID: agent}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWith(t, "contribute")
			runtime := uuid.New()
			if err := f.svc.ApplyReconcile(context.Background(), runtime, reconcileFrame(t, tc.rec)); err != nil {
				t.Fatal(err)
			}
			if got := len(f.repo.failCalls) == 1; got != tc.wantCall {
				t.Fatalf("repo calls = %d, want call=%v", len(f.repo.failCalls), tc.wantCall)
			}
			if !tc.wantCall {
				return
			}
			call := f.repo.failCalls[0]
			if call.runtime != runtime {
				t.Fatalf("failed runs of runtime %s, want the connection's %s", call.runtime, runtime)
			}
			if len(call.keep) != len(tc.wantKeep) || (len(tc.wantKeep) == 1 && call.keep[0] != tc.wantKeep[0]) {
				t.Fatalf("keep = %v, want %v", call.keep, tc.wantKeep)
			}
		})
	}
}

func TestApplyReconcileRejectsABadRunReference(t *testing.T) {
	f := newFixtureWith(t, "contribute")
	bad := contracts.RuntimeReconcile{InFlight: []string{}, RunningComplete: &complete, Running: []contracts.RuntimeReconcileRunningElem{{MessageID: "nope", AgentID: uuid.NewString()}}}
	if err := f.svc.ApplyReconcile(context.Background(), uuid.New(), reconcileFrame(t, bad)); err == nil {
		t.Fatal("a malformed run id must be an error")
	}
	if len(f.repo.failCalls) != 0 {
		t.Fatal("a malformed set must fail nothing")
	}
}

func TestApplyReconcileCountsEachFailedRunOnce(t *testing.T) {
	r := sdkmetric.NewManualReader()
	f := newFixtureWith(t, "contribute", WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))))
	f.repo.runtime = uuid.New()
	run := f.start(t)
	finished := time.Now()
	run.Status, run.FinishedAt = StatusFailed, &finished
	f.repo.failResult = []StatusReport{{Execution: run, From: StatusRunning, Changed: true}}

	if err := f.svc.ApplyReconcile(context.Background(), f.repo.runtime, reconcileFrame(t, contracts.RuntimeReconcile{InFlight: []string{}, RunningComplete: &complete})); err != nil {
		t.Fatal(err)
	}
	if got := seriesCount(t, r, "konduite.execution.completed", map[string]string{"provider": "claude", "state": "failed"}); got != 1 {
		t.Fatalf("completed failed = %d, want 1", got)
	}
}

func TestApplyStatusPassesTheRestartReasonOnlyWithFailed(t *testing.T) {
	restarted := contracts.ExecutionStatusReasonRuntimeRestarted
	tests := []struct {
		name   string
		status contracts.ExecutionStatusStatus
		reason *contracts.ExecutionStatusReason
		want   FailureReason
	}{
		{"failed with the reason", contracts.ExecutionStatusStatusFailed, &restarted, ReasonRuntimeRestarted},
		{"failed without a reason", contracts.ExecutionStatusStatusFailed, nil, ""},
		{"a reason on succeeded is ignored", contracts.ExecutionStatusStatusSucceeded, &restarted, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWith(t, "contribute")
			f.repo.runtime = uuid.New()
			raw, err := json.Marshal(contracts.ExecutionStatus{MessageID: f.messageID.String(), AgentID: f.agentID.String(), Status: tc.status, Reason: tc.reason})
			if err != nil {
				t.Fatal(err)
			}
			fr := contracts.Frame{ID: uuid.NewString(), Type: FrameStatus, Version: 1, SentAt: time.Now().UTC(), Data: raw}
			if _, err := validate.Frame(mustMarshal(t, fr)); err != nil {
				t.Fatalf("frame must satisfy its contract: %v", err)
			}
			if _, err := f.svc.ApplyStatus(context.Background(), f.repo.runtime, fr); err != nil {
				t.Fatal(err)
			}
			if f.repo.lastReason != tc.want {
				t.Fatalf("reason passed = %q, want %q", f.repo.lastReason, tc.want)
			}
		})
	}
}

func TestRuntimeLostSweeperSweepsOnEachTickAndStopsWithItsContext(t *testing.T) {
	f := newFixtureWith(t, "contribute")
	run := f.start(t)
	f.repo.failResult = []StatusReport{{Execution: run, From: StatusRunning, Changed: true}}
	sw := NewRuntimeLostSweeper(f.svc, RuntimeLostConfig{RuntimeLostTTL: 20 * time.Minute, BatchSize: 5}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	ticks := make(chan time.Time)
	done := make(chan error, 1)
	go func() { done <- sw.Run(ctx, ticks) }()
	ticks <- time.Now()
	ticks <- time.Now() // accepted only after the first sweep finished
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v, want nil on cancel", err)
	}
	if len(f.repo.lostCalls) < 1 || f.repo.lostCalls[0] != 20*time.Minute {
		t.Fatalf("sweeps = %v, want at least one with the configured ttl", f.repo.lostCalls)
	}
}

func TestSweepRuntimeLostCountsTheFailedRuns(t *testing.T) {
	r := sdkmetric.NewManualReader()
	f := newFixtureWith(t, "contribute", WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))))
	run := f.start(t)
	finished := time.Now()
	run.Status, run.FinishedAt = StatusFailed, &finished
	f.repo.failResult = []StatusReport{{Execution: run, From: StatusRunning, Changed: true}}

	n, err := f.svc.SweepRuntimeLost(context.Background(), 15*time.Minute, 100)
	if err != nil || n != 1 {
		t.Fatalf("SweepRuntimeLost = %d, %v; want 1", n, err)
	}
	if len(f.repo.lostCalls) != 1 || f.repo.lostCalls[0] != 15*time.Minute {
		t.Fatalf("ttl passed = %v, want 15m", f.repo.lostCalls)
	}
	if got := seriesCount(t, r, "konduite.execution.completed", map[string]string{"provider": "claude", "state": "failed"}); got != 1 {
		t.Fatalf("completed failed = %d, want 1", got)
	}
}
