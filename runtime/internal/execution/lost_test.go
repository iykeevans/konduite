package execution_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/execution"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
	"github.com/iykeevans/konduite/runtime/runtimetest"
)

// restartedOn is a dispatcher over an inbox another dispatcher already wrote
// to: the next process after a crash, which shares only the file.
func restartedOn(t *testing.T, in *inbox.Inbox) (*execution.Dispatcher, *sink) {
	t.Helper()
	out := newSink()
	runCtx, stop := context.WithCancel(context.Background())
	d := execution.New(execution.Options{
		Resolver: resolver(known),
		Adapters: map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: echo.New()},
		Mode:     execution.ModeAuto,
		Run:      runCtx,
		Logger:   discard,
		Holds:    in,
		Reports:  in,
		Runs:     in,
		Report:   out.send,
	})
	t.Cleanup(func() { stop(); d.Wait() })
	return d, out
}

func startBlocked(t *testing.T) (*reportRig, *runtimetest.Blocking) {
	t.Helper()
	block := runtimetest.NewBlocking()
	r := newReportRig(t, execution.ModeAuto, 0, block)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if first, _ := r.out.next(t); first != contracts.ExecutionStatusStatusRunning {
		t.Fatalf("first report %s, want running", first)
	}
	return r, block
}

func TestRunningRecordLivesExactlyAsLongAsTheRun(t *testing.T) {
	r, _ := startBlocked(t)
	recs, err := r.in.Runs()
	if err != nil || len(recs) != 1 {
		t.Fatalf("run records while running = %d, %v; want 1", len(recs), err)
	}
	for _, raw := range recs {
		var ref struct {
			MessageID string `json:"message_id"`
			AgentID   string `json:"agent_id"`
		}
		if err := json.Unmarshal(raw, &ref); err != nil || ref.MessageID != "m1" || ref.AgentID != known.ID {
			t.Fatalf("record = %s, want ids of the m1 run", raw)
		}
		if len(raw) > 200 {
			t.Fatalf("record %s: ids only, never message content", raw)
		}
	}
	if err := r.d.Dispatch(context.Background(), cancelFrame(t)); err != nil {
		t.Fatal(err)
	}
	r.d.Wait()
	if recs, err := r.in.Runs(); err != nil || len(recs) != 0 {
		t.Fatalf("run records after the run ended = %d, %v; want none", len(recs), err)
	}
}

func TestAFailedStartLeavesNoRunRecord(t *testing.T) {
	r := newReportRig(t, execution.ModeAuto, 0, failingAdapter{})
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err == nil {
		t.Fatal("Dispatch succeeded, want the start error")
	}
	if recs, err := r.in.Runs(); err != nil || len(recs) != 0 {
		t.Fatalf("run records = %d, %v; want none", len(recs), err)
	}
}

func TestRestoreReportsALostRunFailedAsRestartedAndClearsIt(t *testing.T) {
	first, _ := startBlocked(t)
	if first.d.InFlight() == nil {
		t.Fatal("setup: nothing in flight")
	}
	// The first process crashed here: its run record is all that is left.
	second, out := restartedOn(t, first.in)
	if err := second.Restore(); err != nil {
		t.Fatal(err)
	}
	var f contracts.Frame
	select {
	case f = <-out.got:
	case <-time.After(wait):
		t.Fatal("no report for the run the crash lost")
	}
	var st contracts.ExecutionStatus
	if err := json.Unmarshal(f.Data, &st); err != nil {
		t.Fatal(err)
	}
	if st.Status != contracts.ExecutionStatusStatusFailed || st.Reason == nil || *st.Reason != contracts.ExecutionStatusReasonRuntimeRestarted {
		t.Fatalf("report = %+v, want failed with reason runtime_restarted", st)
	}
	if st.MessageID != "m1" || st.AgentID != known.ID {
		t.Fatalf("report names %s/%s, want m1/%s", st.MessageID, st.AgentID, known.ID)
	}
	if recs, err := first.in.Runs(); err != nil || len(recs) != 0 {
		t.Fatalf("run records after restore = %d, %v; want none", len(recs), err)
	}
	if recs, err := first.in.Reports(); err != nil || len(recs) == 0 {
		t.Fatalf("pending reports = %d, %v; the failed report must wait for its ack", len(recs), err)
	}
	if err := second.Restore(); err != nil {
		t.Fatal(err)
	}
	out.none(t)
}

func TestRestoreDoesNotFailARunWhoseFinalReportIsAlreadyPending(t *testing.T) {
	r := newReportRig(t, execution.ModeAuto, 0, nil)
	r.out.setFail(true)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	r.d.Wait()
	// Crash after the final report was stored but before the run record went:
	// put the record back, as it would have been left.
	if err := r.in.PutRun("m1-d0", []byte(`{"message_id":"m1","agent_id":"`+known.ID+`"}`)); err != nil {
		t.Fatal(err)
	}
	second, out := restartedOn(t, r.in)
	if err := second.Restore(); err != nil {
		t.Fatal(err)
	}
	out.none(t)
	if recs, err := r.in.Runs(); err != nil || len(recs) != 0 {
		t.Fatalf("run records = %d, %v; want the stale one cleared", len(recs), err)
	}
	if recs, _ := r.in.Reports(); len(recs) != 2 {
		t.Fatalf("pending reports = %d, want only the original running and succeeded", len(recs))
	}
}

func TestRunningSetHasRunningRunsAndRunsWithUnackedReports(t *testing.T) {
	r, _ := startBlocked(t)
	got, complete := r.d.RunningSet()
	if !complete || len(got) != 1 || got[0].MessageID != "m1" || got[0].AgentID != known.ID {
		t.Fatalf("RunningSet while running = %+v, %v; want the m1 run", got, complete)
	}

	// A run that finished while offline is not lost: its report is still owed.
	done := newReportRig(t, execution.ModeAuto, 0, nil)
	done.out.setFail(true)
	if err := done.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	done.d.Wait()
	got, complete = done.d.RunningSet()
	if !complete || len(got) != 1 || got[0].MessageID != "m1" {
		t.Fatalf("RunningSet with unacked reports = %+v, %v; want the m1 run once", got, complete)
	}

	recs, err := done.in.Reports()
	if err != nil {
		t.Fatal(err)
	}
	for id := range recs {
		if err := done.d.Dispatch(context.Background(), statusAck(t, id)); err != nil {
			t.Fatal(err)
		}
	}
	got, complete = done.d.RunningSet()
	if !complete || len(got) != 0 {
		t.Fatalf("RunningSet after the acks = %+v, %v; want empty and complete", got, complete)
	}
}
