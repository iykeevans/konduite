package execution_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/execution"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

// decisionFrameID is the id of the decision frames these tests send. The
// frame id is the decision's id, so every test that resends one reuses it.
const decisionFrameID = "d0000000-0000-4000-8000-000000000001"

// decision builds an execution.decision frame for the message and agent the
// held delivery names.
func decision(t *testing.T, messageID, agentID string, outcome contracts.ExecutionDecisionDecision) contracts.Frame {
	t.Helper()
	f, err := connection.NewFrame("execution.decision", contracts.ExecutionDecision{
		ExecutionID: "00000000-0000-4000-8000-000000000002",
		MessageID:   messageID,
		AgentID:     agentID,
		Decision:    outcome,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.ID = decisionFrameID
	return f
}

func TestServerApprovalReleasesTheHeldRun(t *testing.T) {
	r := newRig(t, execution.ModeRequired, known)
	if err := r.h(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Dispatch(context.Background(), decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionApproved)); err != nil {
		t.Fatalf("Dispatch(decision) = %v", err)
	}
	r.terminal(t)
	if got := r.echo.Invocations("m1"); got != 1 {
		t.Fatalf("invocations = %d, want 1", got)
	}
	if len(r.d.Held()) != 0 {
		t.Fatal("still held after the approval")
	}
}

func TestServerDenialDropsTheHeldRun(t *testing.T) {
	r := newRig(t, execution.ModeRequired, known)
	if err := r.h(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if err := r.d.Dispatch(context.Background(), decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionDenied)); err != nil {
		t.Fatalf("Dispatch(decision) = %v", err)
	}
	if len(r.d.Held()) != 0 || len(r.d.InFlight()) != 0 {
		t.Fatalf("held = %+v, inflight = %v after a denial", r.d.Held(), r.d.InFlight())
	}
	if got := r.echo.TotalInvocations(); got != 0 {
		t.Fatalf("ran after a denial: %d", got)
	}
}

func TestDecisionForAnUnheldRunIsIgnoredNotFailed(t *testing.T) {
	r := newRig(t, execution.ModeRequired, known)
	err := r.d.Dispatch(context.Background(), decision(t, "m-unknown", known.ID, contracts.ExecutionDecisionDecisionApproved))
	if err != nil {
		t.Fatalf("Dispatch(decision for no held run) = %v, want nil (acked, nothing to do)", err)
	}
	if got := r.echo.TotalInvocations(); got != 0 {
		t.Fatalf("invocations = %d", got)
	}
}

func TestDecisionIsAckedOnceAndAppliedOnce(t *testing.T) {
	r := newRig(t, execution.ModeRequired, known)
	if err := r.h(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	dec := decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionApproved)
	if err := r.h(context.Background(), dec); err != nil {
		t.Fatal(err)
	}
	if err := r.h(context.Background(), dec); err != nil {
		t.Fatalf("resent decision = %v", err)
	}
	r.terminal(t)
	if got := r.echo.Invocations("m1"); got != 1 {
		t.Fatalf("invocations = %d, want 1 across a resend", got)
	}
	if got := drainAcks(r, 3); len(got) != 3 || got[0] != "f1" || got[1] != decisionFrameID || got[2] != decisionFrameID {
		t.Fatalf("acks = %v, want f1, then the decision acked on each send", got)
	}
}

func drainAcks(r *rig, n int) []string {
	var out []string
	for range n {
		out = append(out, <-r.acks)
	}
	return out
}

// newHoldingDispatcher returns a Dispatcher whose holds are stored in in, with
// its own echo adapter and an event channel for its terminal events.
func newHoldingDispatcher(t *testing.T, in *inbox.Inbox) (*execution.Dispatcher, *echo.Adapter, chan adapters.ExecutionEvent) {
	t.Helper()
	ad := echo.New()
	ev := make(chan adapters.ExecutionEvent, 16)
	d := execution.New(execution.Options{
		Resolver: resolver(known),
		Adapters: map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: ad},
		Mode:     execution.ModeRequired,
		Run:      context.Background(),
		Logger:   discard,
		OnEvent:  func(_ adapters.AgentInput, e adapters.ExecutionEvent) { ev <- e },
		Holds:    in,
	})
	t.Cleanup(d.Wait)
	return d, ad, ev
}

func TestHeldRunSurvivesARestartAndIsStillApprovable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "inbox.db")
	first, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	d1, _, _ := newHoldingDispatcher(t, first)
	if err := d1.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second, err := inbox.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	d2, ad2, ev2 := newHoldingDispatcher(t, second)
	if err := d2.Restore(); err != nil {
		t.Fatalf("Restore() = %v", err)
	}
	held := d2.Held()
	if len(held) != 1 || held[0].MessageID != "m1" {
		t.Fatalf("after restart held = %+v, want the m1 run", held)
	}
	if !slices.Contains(d2.InFlight(), "f1") {
		t.Fatalf("in flight after restart = %v, want f1 reported for reconciliation", d2.InFlight())
	}
	if err := d2.Dispatch(context.Background(), decision(t, "m1", known.ID, contracts.ExecutionDecisionDecisionApproved)); err != nil {
		t.Fatalf("decision after restart = %v", err)
	}
	waitTerminal(t, ev2)
	if got := ad2.Invocations("m1"); got != 1 {
		t.Fatalf("invocations after restart approval = %d, want 1", got)
	}
	if recs, err := second.Holds(); err != nil || len(recs) != 0 {
		t.Fatalf("hold records after approval = %d, %v; want none", len(recs), err)
	}
}

func TestRestoreLeavesARecordWhoseAdapterIsGone(t *testing.T) {
	in, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	f, err := connection.NewFrame("message.deliver", contracts.MessageDeliver{
		MessageID: "m1", ConversationID: "conv-1", MessageType: contracts.MessageDeliverMessageTypeTask, Content: "x",
		Deliveries: []contracts.DeliveryTarget{{
			DeliveryID: "d1", RecipientID: known.ID, RecipientType: contracts.MessageDeliverDeliveriesElemRecipientTypeAgent,
		}},
		Sender:         contracts.DeliveredMessageSender{ID: "user-1", Type: contracts.MessageDeliverSenderTypeUser},
		SequenceNumber: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.ID = "f1"
	raw, err := json.Marshal(map[string]any{"frame": f, "provider": "removed-adapter", "name": "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if err := in.PutHold("d1", raw); err != nil {
		t.Fatal(err)
	}
	d, _, _ := newHoldingDispatcher(t, in)
	if err := d.Restore(); err != nil {
		t.Fatalf("Restore() = %v, want nil: one bad record must not stop the others", err)
	}
	if len(d.Held()) != 0 {
		t.Fatal("restored a run with no adapter")
	}
	if recs, _ := in.Holds(); len(recs) != 1 {
		t.Fatalf("record was dropped; the owner can still deny it, want 1 kept, got %d", len(recs))
	}
}

func waitTerminal(t *testing.T, ev <-chan adapters.ExecutionEvent) {
	t.Helper()
	for {
		select {
		case e := <-ev:
			if e.Type.Terminal() {
				return
			}
		case <-time.After(wait):
			t.Fatal("no terminal event")
		}
	}
}
