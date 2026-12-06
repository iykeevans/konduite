package execution_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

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

// cancelDone applies the cancel and returns a channel that gets a value, once per
// done call, when the dispatcher says the frame is applied.
func cancelDone(t *testing.T, d *execution.Dispatcher, f contracts.Frame) <-chan struct{} {
	t.Helper()
	done := make(chan struct{}, 4)
	if err := d.CancelFrame(context.Background(), f, func() { done <- struct{}{} }); err != nil {
		t.Fatal(err)
	}
	return done
}

func awaitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(wait):
		t.Fatal("the cancel was never completed")
	}
}

func notDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Fatal("the cancel completed before the adapter stopped")
	case <-time.After(50 * time.Millisecond):
	}
}

// slowRig is a rig whose adapter stays stopping until the test releases it.
func slowRig(t *testing.T, stopTimeout time.Duration) (*reportRig, *runtimetest.Blocking, func()) {
	t.Helper()
	block := runtimetest.NewBlocking()
	release := block.GateStops()
	r := newReportRigWith(t, execution.ModeAuto, 0, block, stopTimeout)
	// Registered after the rig, so it runs before the rig waits for the run.
	t.Cleanup(release)
	if err := r.d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if first, _ := r.out.next(t); first != contracts.ExecutionStatusStatusRunning {
		t.Fatalf("first report %s, want running", first)
	}
	return r, block, release
}

func TestCancelCompletesOnlyAfterTheAdapterStopped(t *testing.T) {
	r, block, release := slowRig(t, time.Minute)

	done := cancelDone(t, r.d, cancelFrame(t))
	notDone(t, done)
	r.out.none(t)

	release()
	awaitDone(t, done)
	if got, _ := r.out.next(t); got != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("report %s, want cancelled", got)
	}
	if got := block.Cancels(); got != 1 {
		t.Fatalf("adapter stopped %d times, want once", got)
	}
}

func TestCancelWhileStoppingDoesNotStopTwiceAndBothAreCompleted(t *testing.T) {
	r, block, release := slowRig(t, time.Minute)

	first := cancelDone(t, r.d, cancelFrame(t))
	second := cancelDone(t, r.d, cancelFrame(t))
	notDone(t, first)
	notDone(t, second)

	release()
	awaitDone(t, first)
	awaitDone(t, second)
	r.d.Wait()
	if got := block.Cancels(); got != 1 {
		t.Fatalf("adapter stopped %d times, want once", got)
	}
}

func TestSlowStopDoesNotBlockOtherFrames(t *testing.T) {
	r, _, _ := slowRig(t, time.Minute)

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		_ = r.d.CancelFrame(context.Background(), cancelFrame(t), func() {})
	}()
	select {
	case <-returned:
	case <-time.After(wait):
		t.Fatal("CancelFrame blocked on a slow adapter; the read loop would stall")
	}
	other := deliver(t, "f2", known.ID)
	if err := r.d.Dispatch(context.Background(), other); err != nil {
		t.Fatalf("a frame behind a slow stop failed: %v", err)
	}
}

func TestCancelStillCompletesAndReportsAfterTheStopTimeout(t *testing.T) {
	r, _, _ := slowRig(t, 20*time.Millisecond)

	done := cancelDone(t, r.d, cancelFrame(t))
	awaitDone(t, done)
	if got, _ := r.out.next(t); got != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("report %s, want cancelled after the timeout", got)
	}
}

func TestResentCancelAfterARestartIsAppliedAndReportedCancelled(t *testing.T) {
	// A fresh dispatcher holds no run: the first one died with the process.
	r := newReportRig(t, execution.ModeAuto, 0, nil)
	done := cancelDone(t, r.d, cancelFrame(t))
	awaitDone(t, done)
	got, first := r.out.next(t)
	if got != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("report %s, want cancelled", got)
	}

	again := cancelDone(t, r.d, cancelFrame(t))
	awaitDone(t, again)
	_, second := r.out.next(t)
	if first.ID != second.ID {
		t.Fatalf("resent report has frame id %s, want the first's %s so the server dedupes it", second.ID, first.ID)
	}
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

	awaitDone(t, cancelDone(t, r.d, cancelFrame(t)))
	if second, _ := r.out.next(t); second != contracts.ExecutionStatusStatusCancelled {
		t.Fatalf("second report %s, want cancelled", second)
	}

	// A resend of the same cancel finds nothing running and stops nothing.
	awaitDone(t, cancelDone(t, r.d, cancelFrame(t)))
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
	awaitDone(t, cancelDone(t, r.d, cancelFrame(t)))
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
