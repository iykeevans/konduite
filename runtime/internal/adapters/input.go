package adapters

import (
	"errors"

	"github.com/iykeevans/konduite/packages/contracts"
)

// Errors returned by InputFromDeliver.
var (
	ErrNotAgentTarget = errors.New("adapters: delivery target is not an agent")
	ErrInvalidTarget  = errors.New("adapters: delivery target has no delivery or agent id")
	ErrUnknownKind    = errors.New("adapters: unknown message type")
)

// InputFromDeliver builds the input for one agent target of a message.deliver
// frame. A frame with several agent targets yields one input per target.
func InputFromDeliver(frame contracts.MessageDeliver, target contracts.DeliveryTarget) (AgentInput, error) {
	if frame.MessageID == "" {
		return AgentInput{}, ErrMissingMessageID
	}
	if target.RecipientType != contracts.MessageDeliverDeliveriesElemRecipientTypeAgent {
		return AgentInput{}, ErrNotAgentTarget
	}
	if target.DeliveryID == "" || target.RecipientID == "" {
		return AgentInput{}, ErrInvalidTarget
	}
	var kind Kind
	switch frame.MessageType {
	case contracts.MessageDeliverMessageTypeText:
		kind = KindText
	case contracts.MessageDeliverMessageTypeTask:
		kind = KindTask
	case contracts.MessageDeliverMessageTypeSystem:
		kind = KindSystem
	default:
		return AgentInput{}, ErrUnknownKind
	}
	in := AgentInput{
		MessageID:      frame.MessageID,
		DeliveryID:     target.DeliveryID,
		AgentID:        target.RecipientID,
		ConversationID: frame.ConversationID,
		Sender:         Sender{Type: string(frame.Sender.Type), ID: frame.Sender.ID},
		Kind:           kind,
		Content:        frame.Content,
		Untrusted:      true,
	}
	if frame.ParentID != nil {
		in.ParentID = *frame.ParentID
	}
	return in, nil
}
