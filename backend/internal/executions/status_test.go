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

func (r *fakeRepo) ReportStatus(_ context.Context, runtimeID, messageID, agentID uuid.UUID, to Status, reason FailureReason) (StatusReport, error) {
	r.lastReason = reason
	if runtimeID != r.runtime {
		return StatusReport{}, ErrNotFound
	}
	for id, e := range r.rows {
		if e.MessageID != messageID || e.AgentID != agentID {
			continue
		}
		out := StatusReport{Execution: e, From: e.Status}
		for _, step := range reportPath(e.Status, to) {
			e.Status = step
			e.UpdatedAt = time.Now()
			if step.IsTerminal() {
				now := e.UpdatedAt
				e.FinishedAt = &now
			}
			out.Execution, out.Changed = e, true
		}
		r.rows[id] = e
		return out, nil
	}
	return StatusReport{}, ErrNotFound
}

func statusFrame(t *testing.T, messageID, agentID uuid.UUID, status contracts.ExecutionStatusStatus) contracts.Frame {
	t.Helper()
	raw, err := json.Marshal(contracts.ExecutionStatus{MessageID: messageID.String(), AgentID: agentID.String(), Status: status})
	if err != nil {
		t.Fatal(err)
	}
	return contracts.Frame{ID: uuid.NewString(), Type: FrameStatus, Version: 1, SentAt: time.Now().UTC(), Data: raw}
}

func TestApplyStatusDrivesTheRunAcksAndCountsOnce(t *testing.T) {
	r := sdkmetric.NewManualReader()
	f := newFixtureWith(t, "contribute", WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))))
	f.repo.runtime = uuid.New()
	f.repo.mode, f.repo.runtimeMode = ModeAuto, ModeAuto
	run := f.start(t)
	if run.Status != StatusQueued {
		t.Fatalf("setup status = %s, want queued", run.Status)
	}
	ctx := context.Background()
	completed := map[string]string{"provider": "claude", "state": "succeeded"}

	running := statusFrame(t, f.messageID, f.agentID, contracts.ExecutionStatusStatusRunning)
	done := statusFrame(t, f.messageID, f.agentID, contracts.ExecutionStatusStatusSucceeded)
	for i, fr := range []contracts.Frame{running, done, done, running} {
		ack, err := f.svc.ApplyStatus(ctx, f.repo.runtime, fr)
		if err != nil {
			t.Fatalf("report %d: %v", i, err)
		}
		if ack.Type != FrameStatusAck {
			t.Fatalf("report %d: ack type %q", i, ack.Type)
		}
		var body contracts.ExecutionStatusAck
		if err := json.Unmarshal(ack.Data, &body); err != nil || body.EventID != fr.ID {
			t.Fatalf("report %d: ack for %q (%v), want %q", i, body.EventID, err, fr.ID)
		}
		if _, err := validate.Frame(mustMarshal(t, ack)); err != nil {
			t.Fatalf("ack does not match its contract: %v", err)
		}
	}
	if got := f.repo.rows[run.ID].Status; got != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", got)
	}
	if got := seriesCount(t, r, "konduite.execution.completed", completed); got != 1 {
		t.Fatalf("completed = %d, want 1 despite the resent reports", got)
	}
}

func TestApplyStatusCountsAFailedReportOnce(t *testing.T) {
	r := sdkmetric.NewManualReader()
	f := newFixtureWith(t, "contribute", WithMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))))
	f.repo.runtime = uuid.New()
	f.repo.mode, f.repo.runtimeMode = ModeAuto, ModeAuto
	run := f.start(t)
	failed := statusFrame(t, f.messageID, f.agentID, contracts.ExecutionStatusStatusFailed)
	for i := range 2 {
		if _, err := f.svc.ApplyStatus(context.Background(), f.repo.runtime, failed); err != nil {
			t.Fatalf("report %d: %v", i, err)
		}
	}
	if got := f.repo.rows[run.ID].Status; got != StatusFailed {
		t.Fatalf("status = %s, want failed", got)
	}
	if got := seriesCount(t, r, "konduite.execution.completed", map[string]string{"provider": "claude", "state": "failed"}); got != 1 {
		t.Fatalf("completed(failed) = %d, want 1 despite the resent report", got)
	}
}

func TestApplyStatusAcksAReportForNoRunAndRejectsABadPayload(t *testing.T) {
	f := newFixtureWith(t, "contribute")
	f.repo.runtime = uuid.New()
	ctx := context.Background()

	fr := statusFrame(t, uuid.New(), uuid.New(), contracts.ExecutionStatusStatusRunning)
	if _, err := f.svc.ApplyStatus(ctx, f.repo.runtime, fr); err != nil {
		t.Fatalf("a report for an unknown run must be acked so it is not resent: %v", err)
	}
	f.start(t)
	other := statusFrame(t, f.messageID, f.agentID, contracts.ExecutionStatusStatusRunning)
	if _, err := f.svc.ApplyStatus(ctx, uuid.New(), other); err != nil {
		t.Fatalf("a report from another runtime is acked and ignored: %v", err)
	}
	if got := f.repo.rows[firstID(f.repo.rows)].Status; got != StatusAwaitingApproval {
		t.Fatalf("another runtime moved the run to %s", got)
	}

	bad := contracts.Frame{ID: uuid.NewString(), Type: FrameStatus, Version: 1, Data: json.RawMessage(`{"message_id":"x"}`)}
	if _, err := f.svc.ApplyStatus(ctx, f.repo.runtime, bad); err == nil {
		t.Fatal("a payload that fails its schema must be an error")
	}
}

func firstID(rows map[uuid.UUID]Execution) uuid.UUID {
	for id := range rows {
		return id
	}
	return uuid.Nil
}

func mustMarshal(t *testing.T, f contracts.Frame) []byte {
	t.Helper()
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
