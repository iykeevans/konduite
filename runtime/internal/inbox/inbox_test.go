package inbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

const testType = "test.event"

var ackable = map[string]bool{testType: true}

type rig struct {
	in         *inbox.Inbox
	path       string
	mu         sync.Mutex
	acks       []string
	dispatched []string
	sendErr    error
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{path: filepath.Join(t.TempDir(), "state.db")}
	r.open(t)
	return r
}

func (r *rig) open(t *testing.T) {
	t.Helper()
	in, err := inbox.Open(r.path)
	if err != nil {
		t.Fatal(err)
	}
	r.in = in
	t.Cleanup(func() { _ = in.Close() })
}

func (r *rig) handler(dispatchErr error) connection.Handler {
	send := func(_ context.Context, f contracts.Frame) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.sendErr != nil {
			return r.sendErr
		}
		if f.Type != "runtime.event_ack" {
			return errors.New("unexpected frame " + f.Type)
		}
		var ack contracts.RuntimeEventAck
		if err := json.Unmarshal(f.Data, &ack); err != nil {
			return err
		}
		r.acks = append(r.acks, ack.EventID)
		return nil
	}
	dispatch := func(_ context.Context, f contracts.Frame) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.dispatched = append(r.dispatched, f.ID)
		return dispatchErr
	}
	return r.in.Handler(ackable, send, dispatch)
}

func frame(id, typ string) contracts.Frame {
	return contracts.Frame{ID: id, Type: typ, Version: 1, SentAt: time.Now().UTC(), Data: json.RawMessage(`{}`)}
}

func TestNewEventIsRecordedAckedAndDispatched(t *testing.T) {
	r := newRig(t)
	h := r.handler(nil)
	if err := h(context.Background(), frame("e1", testType)); err != nil {
		t.Fatal(err)
	}
	if len(r.acks) != 1 || r.acks[0] != "e1" || len(r.dispatched) != 1 {
		t.Fatalf("acks=%v dispatched=%v", r.acks, r.dispatched)
	}
	pending, err := r.in.Pending(context.Background())
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
}

func TestDuplicateIsReackedNotDispatched(t *testing.T) {
	r := newRig(t)
	h := r.handler(nil)
	for range 2 {
		if err := h(context.Background(), frame("e1", testType)); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.acks) != 2 || len(r.dispatched) != 1 {
		t.Fatalf("acks=%v dispatched=%v", r.acks, r.dispatched)
	}
}

func TestOtherFrameTypesPassThroughUnacked(t *testing.T) {
	r := newRig(t)
	h := r.handler(nil)
	if err := h(context.Background(), frame("x1", "other.type")); err != nil {
		t.Fatal(err)
	}
	if len(r.acks) != 0 || len(r.dispatched) != 1 {
		t.Fatalf("acks=%v dispatched=%v", r.acks, r.dispatched)
	}
}

func TestFailedCommitSendsNoAck(t *testing.T) {
	r := newRig(t)
	h := r.handler(nil)
	if err := r.in.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h(context.Background(), frame("e1", testType)); err == nil {
		t.Fatal("expected an error when the record cannot be committed")
	}
	if len(r.acks) != 0 || len(r.dispatched) != 0 {
		t.Fatalf("acks=%v dispatched=%v", r.acks, r.dispatched)
	}
}

func TestAckSendFailureKeepsRecordPending(t *testing.T) {
	r := newRig(t)
	r.sendErr = errors.New("connection closed")
	h := r.handler(nil)
	if err := h(context.Background(), frame("e1", testType)); err == nil {
		t.Fatal("expected the send error")
	}
	if len(r.dispatched) != 0 {
		t.Fatalf("dispatched=%v", r.dispatched)
	}
	pending, err := r.in.Pending(context.Background())
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
}

func TestRestartReturnsReceivedRecordsFromPending(t *testing.T) {
	r := newRig(t)
	h := r.handler(errors.New("crash before finishing"))
	if err := h(context.Background(), frame("e1", testType)); err == nil {
		t.Fatal("expected dispatch error")
	}
	if err := h(context.Background(), frame("e1", testType)); err != nil {
		t.Fatal(err)
	}
	if len(r.dispatched) != 1 {
		t.Fatalf("a re-sent event must not dispatch again: %v", r.dispatched)
	}
	if err := r.in.Close(); err != nil {
		t.Fatal(err)
	}
	r.open(t)

	pending, err := r.in.Pending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].ID != "e1" || pending[0].Type != testType {
		t.Fatalf("pending=%v", pending)
	}
}

func TestSecondOpenOnSamePathIsRefusedWhileLocked(t *testing.T) {
	inbox.SetLockTimeout(t, 50*time.Millisecond)
	r := newRig(t)
	if _, err := inbox.Open(r.path); err == nil {
		t.Fatal("expected the state file lock to refuse a second opener")
	}
}

func TestDuplicateAfterFailedAckIsDispatched(t *testing.T) {
	r := newRig(t)
	h := r.handler(nil)
	r.sendErr = errors.New("connection closed")
	if err := h(context.Background(), frame("e1", testType)); err == nil {
		t.Fatal("expected the send error")
	}
	r.sendErr = nil
	if err := h(context.Background(), frame("e1", testType)); err != nil {
		t.Fatal(err)
	}
	if len(r.acks) != 1 || len(r.dispatched) != 1 {
		t.Fatalf("acks=%v dispatched=%v", r.acks, r.dispatched)
	}
	pending, err := r.in.Pending(context.Background())
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending=%v err=%v", pending, err)
	}
}

func TestOpenPrunesOldDoneRecordsButKeepsUnfinishedOnes(t *testing.T) {
	r := newRig(t)
	clock := time.Now().UTC()
	inbox.SetNow(t, func() time.Time { return clock })
	if err := r.handler(nil)(context.Background(), frame("done", testType)); err != nil {
		t.Fatal(err)
	}
	if err := r.handler(errors.New("boom"))(context.Background(), frame("stuck", testType)); err == nil {
		t.Fatal("expected dispatch error")
	}
	if err := r.in.Close(); err != nil {
		t.Fatal(err)
	}

	// A resend can arrive up to the server's pending TTL (7 days by default)
	// after the last push, so a done record must survive past a week.
	clock = clock.Add(8 * 24 * time.Hour)
	r.open(t)
	r.dispatched = nil
	h := r.handler(nil)
	if err := h(context.Background(), frame("done", testType)); err != nil {
		t.Fatal(err)
	}
	if err := h(context.Background(), frame("stuck", testType)); err != nil {
		t.Fatal(err)
	}
	if len(r.dispatched) != 0 {
		t.Fatalf("dispatched=%v after 8 days, want the done record kept so a resend is not run twice", r.dispatched)
	}

	if err := r.in.Close(); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(7 * 24 * time.Hour)
	r.open(t)
	r.dispatched = nil
	h = r.handler(nil)
	if err := h(context.Background(), frame("done", testType)); err != nil {
		t.Fatal(err)
	}
	if err := h(context.Background(), frame("stuck", testType)); err != nil {
		t.Fatal(err)
	}
	if len(r.dispatched) != 1 || r.dispatched[0] != "done" {
		t.Fatalf("dispatched=%v after 15 days, want only the pruned record to run again", r.dispatched)
	}
}
