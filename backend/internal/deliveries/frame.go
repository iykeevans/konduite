package deliveries

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/store"
	"github.com/iykeevans/konduite/packages/contracts"
)

// Frame types on the runtime connection.
const (
	// FrameDeliver is the server's push of one message to one runtime.
	FrameDeliver = "message.deliver"
	// FrameEventAck is the runtime's receipt for a pushed frame.
	FrameEventAck = "runtime.event_ack"
	// FrameReconcile is the runtime's report, once per connection, of the
	// frames it holds for approval or is running.
	FrameReconcile = "runtime.reconcile"
	// FrameDecision is the server's push of an owner's approval or denial of
	// a run the runtime holds. Its frame id is the decision row's id.
	FrameDecision = "execution.decision"
	// FrameCancel is the server's push of a user's cancel of a run the runtime
	// may be running or holding. Its frame id is the cancel row's id.
	FrameCancel = "execution.cancel"
)

// Approval stamp values, as the runtime hears them on a delivery.
const (
	stampAuto     = "auto"
	stampRequired = "required"

	statusAwaitingApproval = "awaiting_approval"
)

// frameNamespace seeds FrameID. Changing it changes every frame id, so a
// resend after the change would not match what a runtime already recorded.
var frameNamespace = uuid.MustParse("5b0f3a52-8e0c-4f0e-9a64-7d2f6c1b9e31")

// FrameID is the id of a frame that carries a set of deliveries to a runtime.
// It is derived from the delivery ids, not random, and is recorded on each
// row when the frame is first sent. Every resend reuses the recorded id, so
// the runtime dedupes by it and the ack finds the rows through
// message_deliveries.frame_id. Rows added to a message later, for example a
// participant who joined before a dead-letter replay, form a new frame with
// a new id: reusing the old one would make the runtime drop them as a
// duplicate.
func FrameID(runtimeID uuid.UUID, deliveryIDs []uuid.UUID) uuid.UUID {
	ids := make([]string, len(deliveryIDs))
	for i, id := range deliveryIDs {
		ids[i] = id.String()
	}
	slices.Sort(ids)
	return uuid.NewSHA1(frameNamespace, []byte(runtimeID.String()+"|"+strings.Join(ids, ",")))
}

// DeliverFrame builds the frame for one message from the runtime's delivery
// rows for it, and returns the ids of those rows. Every row must be for the
// same message and carry the same frame id: either none yet, which gets a
// derived one, or the id the rows were first sent under.
func DeliverFrame(runtimeID uuid.UUID, rows []store.ListUnackedDeliveriesRow) (contracts.Frame, []uuid.UUID, error) {
	if len(rows) == 0 {
		return contracts.Frame{}, nil, errors.New("deliveries: no rows for a frame")
	}
	first := rows[0]
	data := contracts.MessageDeliver{
		MessageID:      first.MessageID.String(),
		ConversationID: first.ConversationID.String(),
		SequenceNumber: int(first.SequenceNumber),
		Sender: contracts.DeliveredMessageSender{
			Type: contracts.MessageDeliverSenderType(first.SenderType),
			ID:   first.SenderID.String(),
		},
		MessageType: contracts.MessageDeliverMessageType(first.MessageType),
		Content:     first.Content,
		Deliveries:  make([]contracts.DeliveryTarget, 0, len(rows)),
	}
	if first.ParentID != nil {
		parent := first.ParentID.String()
		data.ParentID = &parent
	}
	if len(first.Metadata) > 0 {
		if err := json.Unmarshal(first.Metadata, &data.Metadata); err != nil {
			return contracts.Frame{}, nil, err
		}
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		if r.MessageID != first.MessageID || !sameFrame(r.FrameID, first.FrameID) {
			return contracts.Frame{}, nil, errors.New("deliveries: rows of different messages or frames in one frame")
		}
		stamp := contracts.MessageDeliverDeliveriesElemApproval(approvalStamp(r.WorkspaceMode, r.RuntimeMode, r.ExecutionStatus))
		data.Deliveries = append(data.Deliveries, contracts.DeliveryTarget{
			DeliveryID:    r.ID.String(),
			RecipientID:   r.RecipientID.String(),
			RecipientType: contracts.MessageDeliverDeliveriesElemRecipientType(r.RecipientType),
			Approval:      &stamp,
		})
		ids = append(ids, r.ID)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return contracts.Frame{}, nil, err
	}
	frameID := FrameID(runtimeID, ids)
	if first.FrameID != nil {
		frameID = *first.FrameID
	}
	return contracts.Frame{
		ID:      frameID.String(),
		Type:    FrameDeliver,
		Version: 1,
		SentAt:  time.Now().UTC(),
		Data:    raw,
	}, ids, nil
}

// approvalStamp is the approval mode a delivery carries (ADR-009): auto only
// when the workspace policy and the runtime both say auto. That is the stricter
// of the two, the same rule as executions.Effective, which this package cannot
// import without a cycle. A missing setting is required. A run still awaiting
// approval is required too, whatever the modes say now: the router decided it
// under the modes of its time, and a mode flipped since must not release it.
func approvalStamp(workspace, runtime, execution *string) string {
	if deref(execution) == statusAwaitingApproval {
		return stampRequired
	}
	if deref(workspace) == stampAuto && deref(runtime) == stampAuto {
		return stampAuto
	}
	return stampRequired
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// DecisionFrame builds the execution.decision frame for one unacked decision.
// The frame id is the decision's id, so every resend dedupes on the runtime.
func DecisionFrame(row store.ExecutionDecision) (contracts.Frame, error) {
	raw, err := json.Marshal(contracts.ExecutionDecision{
		ExecutionID: row.ExecutionID.String(),
		MessageID:   row.MessageID.String(),
		AgentID:     row.AgentID.String(),
		Decision:    contracts.ExecutionDecisionDecision(row.Decision),
	})
	if err != nil {
		return contracts.Frame{}, err
	}
	return contracts.Frame{
		ID:      row.ID.String(),
		Type:    FrameDecision,
		Version: 1,
		SentAt:  time.Now().UTC(),
		Data:    raw,
	}, nil
}

func sameFrame(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// CancelFrame builds the execution.cancel frame for one unacked cancel. The
// frame id is the cancel's id, so every resend dedupes on the runtime.
func CancelFrame(row store.ExecutionCancel) (contracts.Frame, error) {
	raw, err := json.Marshal(contracts.ExecutionCancel{
		ExecutionID: row.ExecutionID.String(),
		MessageID:   row.MessageID.String(),
		AgentID:     row.AgentID.String(),
	})
	if err != nil {
		return contracts.Frame{}, err
	}
	return contracts.Frame{
		ID:      row.ID.String(),
		Type:    FrameCancel,
		Version: 1,
		SentAt:  time.Now().UTC(),
		Data:    raw,
	}, nil
}
