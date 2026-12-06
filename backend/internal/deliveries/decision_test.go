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

func strp(s string) *string { return &s }

func TestApprovalStampIsAutoOnlyWhenTheWorkspaceAndRuntimeBothAllowIt(t *testing.T) {
	tests := []struct {
		name      string
		workspace *string
		runtime   *string
		execution *string
		want      string
	}{
		{"both auto", strp("auto"), strp("auto"), nil, "auto"},
		{"both auto and the run is queued", strp("auto"), strp("auto"), strp("queued"), "auto"},
		{"both auto but the run still awaits approval", strp("auto"), strp("auto"), strp("awaiting_approval"), "required"},
		{"workspace required", strp("required"), strp("auto"), nil, "required"},
		{"runtime required", strp("auto"), strp("required"), nil, "required"},
		{"runtime reported nothing", strp("auto"), nil, nil, "required"},
		{"no workspace policy", nil, strp("auto"), nil, "required"},
		{"unrecognised workspace value", strp("sometimes"), strp("auto"), nil, "required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := approvalStamp(tt.workspace, tt.runtime, tt.execution); got != tt.want {
				t.Fatalf("approvalStamp = %q, want %q", got, tt.want)
			}
		})
	}
}

func stampRow(msg, conv uuid.UUID) store.ListUnackedDeliveriesRow {
	return store.ListUnackedDeliveriesRow{
		ID: uuid.New(), MessageID: msg, ConversationID: conv, SequenceNumber: 4,
		RecipientType: "agent", RecipientID: uuid.New(), SenderType: "user", SenderID: uuid.New(),
		Content: "do it", Metadata: json.RawMessage(`{}`),
	}
}

func TestDeliverFrameStampsEachTargetWithTheEffectiveApprovalMode(t *testing.T) {
	rt, msg, conv := uuid.New(), uuid.New(), uuid.New()
	a := stampRow(msg, conv)
	a.MessageType, a.WorkspaceMode, a.RuntimeMode = "task", strp("auto"), strp("auto")
	b := stampRow(msg, conv)
	b.MessageType, b.WorkspaceMode, b.RuntimeMode = "task", strp("auto"), strp("required")
	b.FrameID = a.FrameID
	f, _, err := DeliverFrame(rt, []store.ListUnackedDeliveriesRow{a, b})
	if err != nil {
		t.Fatal(err)
	}
	var d contracts.MessageDeliver
	if err := json.Unmarshal(f.Data, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Deliveries) != 2 {
		t.Fatalf("got %d targets, want 2", len(d.Deliveries))
	}
	if got := *d.Deliveries[0].Approval; got != contracts.MessageDeliverDeliveriesElemApprovalAuto {
		t.Errorf("first target approval = %q, want auto", got)
	}
	if got := *d.Deliveries[1].Approval; got != contracts.MessageDeliverDeliveriesElemApprovalRequired {
		t.Errorf("second target approval = %q, want required", got)
	}
}

func TestDecisionFrameCarriesIdsAndStatusAndMatchesItsContract(t *testing.T) {
	row := store.ExecutionDecision{
		ID: uuid.New(), ExecutionID: uuid.New(), MessageID: uuid.New(), AgentID: uuid.New(), Decision: "denied",
	}
	f, err := DecisionFrame(row)
	if err != nil {
		t.Fatal(err)
	}
	if f.ID != row.ID.String() || f.Type != FrameDecision {
		t.Fatalf("frame id %q type %q, want the decision id and %s", f.ID, f.Type, FrameDecision)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validate.Frame(raw); err != nil {
		t.Fatalf("frame does not validate: %v", err)
	}
	var d contracts.ExecutionDecision
	if err := json.Unmarshal(f.Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.ExecutionID != row.ExecutionID.String() || d.MessageID != row.MessageID.String() || d.AgentID != row.AgentID.String() {
		t.Errorf("payload ids do not match the row: %+v", d)
	}
	if d.Decision != contracts.ExecutionDecisionDecisionDenied {
		t.Errorf("decision = %q, want denied", d.Decision)
	}
}

func decisionRow(runtime uuid.UUID, msg uuid.UUID, agent uuid.UUID, outcome string) store.ExecutionDecision {
	return store.ExecutionDecision{
		ID: uuid.New(), RuntimeID: runtime, ExecutionID: uuid.New(), MessageID: msg, AgentID: agent,
		Decision: outcome, CreatedAt: time.Now(),
	}
}

func TestConnectedPushesDecisionsAfterTheDeliveriesOfThePass(t *testing.T) {
	rt := uuid.New()
	rows := msgRows(1, "agent")
	st := newFakeStore(rows...)
	st.decisions = []store.ExecutionDecision{decisionRow(rt, rows[0].MessageID, rows[0].RecipientID, "approved")}
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	newPusher(st, nil).attach(ctx, rt, conn)

	first, second := recvFrame(t, conn), recvFrame(t, conn)
	if first.Type != FrameDeliver {
		t.Fatalf("first frame is %s, want the delivery before its decision", first.Type)
	}
	if second.Type != FrameDecision || second.ID != st.decisions[0].ID.String() {
		t.Fatalf("second frame is %s %s, want the decision", second.Type, second.ID)
	}
	if st.decisions[0].SentAt == nil {
		t.Error("decision was sent but not marked sent")
	}
}

func TestReconnectResendsUnackedDecisionsAndSkipsAckedOnes(t *testing.T) {
	rt := uuid.New()
	sent := time.Now()
	acked := time.Now()
	st := newFakeStore()
	pending := decisionRow(rt, uuid.New(), uuid.New(), "approved")
	pending.SentAt = &sent
	done := decisionRow(rt, uuid.New(), uuid.New(), "denied")
	done.SentAt, done.AckedAt = &sent, &acked
	st.decisions = []store.ExecutionDecision{pending, done}
	conn := &fakeConn{sent: make(chan contracts.Frame, 8)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	newPusher(st, nil).attach(ctx, rt, conn)

	f := recvFrame(t, conn)
	if f.ID != pending.ID.String() {
		t.Fatalf("resent frame %s, want the unacked decision %s", f.ID, pending.ID)
	}
	select {
	case extra := <-conn.sent:
		t.Fatalf("unexpected extra frame %s", extra.ID)
	case <-time.After(100 * time.Millisecond):
	}
}
