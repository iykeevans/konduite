package execution_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/execution"
	"github.com/iykeevans/konduite/runtime/runtimetest"
)

// cancelFrame is the execution.cancel frame the server pushes for the m1 run
// of the known agent. Its frame id is fixed, as a resend would reuse it.
func cancelFrame(t *testing.T) contracts.Frame {
	t.Helper()
	raw, err := json.Marshal(contracts.ExecutionCancel{ExecutionID: "e1", MessageID: "m1", AgentID: known.ID})
	if err != nil {
		t.Fatal(err)
	}
	return contracts.Frame{ID: "c1", Type: "execution.cancel", Version: 1, Data: raw}
}

func TestCancelStopsARunningExecutionOnceAndReportsCancelled(t *testing.T) {
	block := runtimetest.NewBlocking()
	r := newReportRig(t, execution.ModeAuto, 0, block)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if first, _ := r.out.next(t); first != contracts.ExecutionStatusStatusRunning {
		t.Fatalf("first report %s, want running", first)
	}

	if err := r.d.Dispatch(context.Background(), cancelFrame(t)); err != nil {
		t.Fatal(err)
	}
	if second, _ := r.out.next(t); second != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("second report %s, want cancelled", second)
	}

	// A resend of the same cancel finds nothing running and changes nothing.
	if err := r.d.Dispatch(context.Background(), cancelFrame(t)); err != nil {
		t.Fatal(err)
	}
	r.d.Wait()
	if got := block.Cancels(); got != 1 {
		t.Fatalf("adapter canceled %d times, want once", got)
	}
	if got := block.Starts("m1"); got != 1 {
		t.Fatalf("adapter started %d times, want once", got)
	}
}

func TestCancelDropsAHeldExecutionWithoutRunningIt(t *testing.T) {
	block := runtimetest.NewBlocking()
	r := newReportRig(t, execution.ModeRequired, 0, block)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Dispatch(context.Background(), cancelFrame(t)); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.out.next(t); got != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("report %s, want cancelled", got)
	}
	if held := r.d.Held(); len(held) != 0 {
		t.Fatalf("still held after cancel: %+v", held)
	}
	if got := block.Starts("m1"); got != 0 {
		t.Fatalf("held run started %d times after cancel, want none", got)
	}
}

func TestCancelForARunTheRuntimeDoesNotHoldReportsNothing(t *testing.T) {
	r := newReportRig(t, execution.ModeAuto, 0, nil)
	if err := r.d.Dispatch(context.Background(), cancelFrame(t)); err != nil {
		t.Fatal(err)
	}
	r.out.none(t)
}
