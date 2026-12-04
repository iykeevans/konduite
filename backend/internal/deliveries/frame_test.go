package deliveries_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/deliveries"
	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/packages/contracts/validate"
)

func TestFrameIDDependsOnTheRuntimeAndTheSetOfDeliveriesNotTheirOrder(t *testing.T) {
	rt, other := uuid.New(), uuid.New()
	a, b := uuid.New(), uuid.New()
	if deliveries.FrameID(rt, []uuid.UUID{a, b}) != deliveries.FrameID(rt, []uuid.UUID{b, a}) {
		t.Error("the same deliveries in another order gave another frame id")
	}
	if deliveries.FrameID(rt, []uuid.UUID{a, b}) == deliveries.FrameID(other, []uuid.UUID{a, b}) {
		t.Error("two runtimes share a frame id")
	}
	if deliveries.FrameID(rt, []uuid.UUID{a}) == deliveries.FrameID(rt, []uuid.UUID{a, b}) {
		t.Error("a bigger set of deliveries kept the smaller set's frame id")
	}
}

func row(msg, conv uuid.UUID, recipient string, content string) store.ListUnackedDeliveriesRow {
	return store.ListUnackedDeliveriesRow{
		ID: uuid.New(), MessageID: msg, ConversationID: conv, SequenceNumber: 4,
		RecipientType: recipient, RecipientID: uuid.New(),
		SenderType: "user", SenderID: uuid.New(), MessageType: "text",
		Content: content, Metadata: json.RawMessage(`{"k":"v"}`),
	}
}

func TestDeliverFrameCoversEveryRowOfOneMessageAndMatchesItsContract(t *testing.T) {
	rt, msg, conv := uuid.New(), uuid.New(), uuid.New()
	parent := uuid.New()
	rows := []store.ListUnackedDeliveriesRow{row(msg, conv, "agent", "hello"), row(msg, conv, "runtime", "hello")}
	rows[0].ParentID = &parent

	f, ids, err := deliveries.DeliverFrame(rt, rows)
	if err != nil {
		t.Fatal(err)
	}
	if f.ID != deliveries.FrameID(rt, ids).String() || f.Type != "message.deliver" || f.Version != 1 {
		t.Errorf("frame = %s %s v%d", f.ID, f.Type, f.Version)
	}
	if len(ids) != 2 || ids[0] != rows[0].ID || ids[1] != rows[1].ID {
		t.Errorf("delivery ids = %v", ids)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validate.Frame(raw); err != nil {
		t.Fatalf("frame breaks its contract: %v", err)
	}
	var got contracts.MessageDeliver
	if err := json.Unmarshal(f.Data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Content != "hello" || got.SequenceNumber != 4 || len(got.Deliveries) != 2 ||
		got.ParentID == nil || *got.ParentID != parent.String() || got.Deliveries[0].DeliveryID != rows[0].ID.String() {
		t.Errorf("data = %+v", got)
	}
}

func TestDeliverFrameReusesTheFrameIdRowsWereSentUnder(t *testing.T) {
	rt, msg, conv := uuid.New(), uuid.New(), uuid.New()
	rows := []store.ListUnackedDeliveriesRow{row(msg, conv, "agent", "x")}
	sentAs := uuid.New()
	rows[0].FrameID = &sentAs
	f, _, err := deliveries.DeliverFrame(rt, rows)
	if err != nil {
		t.Fatal(err)
	}
	if f.ID != sentAs.String() {
		t.Errorf("resent frame id = %s, want the recorded %s", f.ID, sentAs)
	}
}

func TestDeliverFrameRefusesRowsSentUnderDifferentFrames(t *testing.T) {
	msg, conv := uuid.New(), uuid.New()
	old := uuid.New()
	rows := []store.ListUnackedDeliveriesRow{row(msg, conv, "agent", "x"), row(msg, conv, "runtime", "x")}
	rows[0].FrameID = &old
	if _, _, err := deliveries.DeliverFrame(uuid.New(), rows); err == nil {
		t.Error("a sent row and an unsent row made one frame")
	}
}

func TestDeliverFrameRefusesRowsOfDifferentMessages(t *testing.T) {
	conv := uuid.New()
	_, _, err := deliveries.DeliverFrame(uuid.New(), []store.ListUnackedDeliveriesRow{
		row(uuid.New(), conv, "agent", "a"), row(uuid.New(), conv, "agent", "b"),
	})
	if err == nil {
		t.Error("rows of two messages made one frame")
	}
}

func TestDeliverFrameKeepsTheLongestAllowedContentUnderTheRuntimesFrameLimit(t *testing.T) {
	// 64K characters that all JSON-escape to six bytes still fit in the
	// runtime's 1 MiB read limit.
	worst := strings.Repeat("\u0001", 65536)
	f, _, err := deliveries.DeliverFrame(uuid.New(), []store.ListUnackedDeliveriesRow{row(uuid.New(), uuid.New(), "agent", worst)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) >= 1<<20 {
		t.Errorf("worst-case frame is %d bytes, want under 1 MiB", len(raw))
	}
	if _, err := validate.Frame(raw); err != nil {
		t.Errorf("worst-case frame breaks its contract: %v", err)
	}
}
