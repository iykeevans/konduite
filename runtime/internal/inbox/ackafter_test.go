package inbox_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/connection"
)

const lateType = "test.late"

// lateRig runs frames of lateType through AckAfter. started collects the done
// callbacks run was handed, so a test decides when the work finishes.
type lateRig struct {
	*rig
	smu     sync.Mutex
	started []func()
	passed  []string
}

func (r *rig) sendAck(_ context.Context, f contracts.Frame) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sendErr != nil {
		return r.sendErr
	}
	var ack contracts.RuntimeEventAck
	if err := json.Unmarshal(f.Data, &ack); err != nil {
		return err
	}
	r.acks = append(r.acks, ack.EventID)
	return nil
}

func (r *rig) late(t *testing.T) (*lateRig, connection.Handler) {
	t.Helper()
	lr := &lateRig{rig: r}
	h := r.in.AckAfter(map[string]bool{lateType: true}, r.sendAck,
		func(_ context.Context, _ contracts.Frame, done func()) error {
			lr.smu.Lock()
			defer lr.smu.Unlock()
			lr.started = append(lr.started, done)
			return nil
		},
		func(_ context.Context, f contracts.Frame) error {
			lr.passed = append(lr.passed, f.ID)
			return nil
		})
	return lr, h
}

func (lr *lateRig) finish() {
	lr.smu.Lock()
	done := lr.started[0]
	lr.smu.Unlock()
	done()
}

func (lr *lateRig) ackCount() int {
	lr.mu.Lock()
	defer lr.mu.Unlock()
	return len(lr.acks)
}

func TestAckAfterAcksOnlyOnceTheWorkIsDone(t *testing.T) {
	r := newRig(t)
	lr, h := r.late(t)
	if err := h(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	if lr.ackCount() != 0 || len(lr.started) != 1 {
		t.Fatalf("acks=%v started=%d: the ack must wait for the work", r.acks, len(lr.started))
	}
	pending, _ := r.in.Pending(context.Background())
	if len(pending) != 1 {
		t.Fatalf("pending=%v, want the unfinished frame", pending)
	}

	lr.finish()
	if lr.ackCount() != 1 || r.acks[0] != "c1" {
		t.Fatalf("acks=%v, want c1 acked after done", r.acks)
	}
	pending, _ = r.in.Pending(context.Background())
	if len(pending) != 0 {
		t.Fatalf("pending=%v after done", pending)
	}
}

func TestAckAfterCrashBeforeDoneRunsAgainOnResend(t *testing.T) {
	r := newRig(t)
	_, h := r.late(t)
	if err := h(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	// The process dies here: the work never finished and nothing was acked.
	if err := r.in.Close(); err != nil {
		t.Fatal(err)
	}
	r.open(t)
	lr2, h2 := r.late(t)
	if err := h2(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	if len(lr2.started) != 1 {
		t.Fatalf("resend started %d times, want the work applied again", len(lr2.started))
	}
	lr2.finish()
	if lr2.ackCount() != 1 {
		t.Fatalf("acks=%v, want one ack after the resent work finished", r.acks)
	}
}

func TestAckAfterResendOfFinishedFrameIsReackedNotRerun(t *testing.T) {
	r := newRig(t)
	lr, h := r.late(t)
	if err := h(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	lr.finish()
	if err := h(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	if len(lr.started) != 1 || lr.ackCount() != 2 {
		t.Fatalf("started=%d acks=%v, want one run and a re-ack", len(lr.started), r.acks)
	}
}

func TestAckAfterOtherFramesGoToNext(t *testing.T) {
	r := newRig(t)
	lr, h := r.late(t)
	if err := h(context.Background(), frame("x1", "other.type")); err != nil {
		t.Fatal(err)
	}
	if len(lr.passed) != 1 || len(lr.started) != 0 || lr.ackCount() != 0 {
		t.Fatalf("passed=%v started=%d acks=%v", lr.passed, len(lr.started), r.acks)
	}
}

func TestAckAfterFailedAckSendStillMarksDone(t *testing.T) {
	r := newRig(t)
	lr, h := r.late(t)
	if err := h(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.sendErr = context.Canceled
	r.mu.Unlock()
	lr.finish()
	r.mu.Lock()
	r.sendErr = nil
	r.mu.Unlock()
	if err := h(context.Background(), frame("c1", lateType)); err != nil {
		t.Fatal(err)
	}
	if len(lr.started) != 1 || lr.ackCount() != 1 {
		t.Fatalf("started=%d acks=%v: the resend must only be acked", len(lr.started), r.acks)
	}
}
