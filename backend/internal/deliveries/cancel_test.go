package deliveries

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

func cancelRow(runtime uuid.UUID) store.ExecutionCancel {
	return store.ExecutionCancel{
		ID: uuid.New(), RuntimeID: runtime, ExecutionID: uuid.New(), MessageID: uuid.New(), AgentID: uuid.New(),
		CreatedAt: time.Now(),
	}
}

func TestCancelFrameCarriesIdsAndMatchesItsContract(t *testing.T) {
	row := cancelRow(uuid.New())
	f, err := CancelFrame(row)
	if err != nil {
		t.Fatal(err)
	}
	if f.ID != row.ID.String() || f.Type != FrameCancel {
		t.Fatalf("frame id %q type %q, want the cancel id and %s", f.ID, f.Type, FrameCancel)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validate.Frame(raw); err != nil {
		t.Fatalf("frame does not validate: %v", err)
	}
	var c contracts.ExecutionCancel
	if err := json.Unmarshal(f.Data, &c); err != nil {
		t.Fatal(err)
	}
	if c.ExecutionID != row.ExecutionID.String() || c.MessageID != row.MessageID.String() || c.AgentID != row.AgentID.String() {
		t.Errorf("payload ids do not match the row: %+v", c)
	}
}

func TestConnectedPushesCancelsAfterTheDecisionsOfThePass(t *testing.T) {
	rt := uuid.New()
	rows := msgRows(1, "agent")
	st := newFakeStore(rows...)
	st.decisions = []store.ExecutionDecision{decisionRow(rt, rows[0].MessageID, rows[0].RecipientID, "approved")}
	cancel := cancelRow(rt)
	st.cancels = []store.ExecutionCancel{cancel}
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	newPusher(st, nil).attach(ctx, rt, conn)

	recvFrame(t, conn)
	recvFrame(t, conn)
	third := recvFrame(t, conn)
	if third.Type != FrameCancel || third.ID != cancel.ID.String() {
		t.Fatalf("third frame is %s %s, want the cancel %s", third.Type, third.ID, cancel.ID)
	}
	if st.cancels[0].SentAt == nil {
		t.Error("cancel was sent but not marked sent")
	}
}

func TestReconnectResendsUnackedCancelsAndSkipsAckedOnes(t *testing.T) {
	rt := uuid.New()
	sent := time.Now()
	acked := time.Now()
	st := newFakeStore()
	pending := cancelRow(rt)
	pending.SentAt = &sent
	done := cancelRow(rt)
	done.SentAt, done.AckedAt = &sent, &acked
	st.cancels = []store.ExecutionCancel{pending, done}
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	newPusher(st, nil).attach(ctx, rt, conn)

	f := recvFrame(t, conn)
	if f.ID != pending.ID.String() {
		t.Fatalf("resent frame %s, want the unacked cancel %s", f.ID, pending.ID)
	}
	select {
	case extra := <-conn.sent:
		t.Fatalf("unexpected extra frame %s", extra.ID)
	case <-time.After(100 * time.Millisecond):
	}
}
