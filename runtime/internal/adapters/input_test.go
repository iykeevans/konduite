package adapters_test

import (
	"errors"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

func TestInputFromDeliver(t *testing.T) {
	parent := "p1"
	frame := func(mut func(*contracts.MessageDeliver)) contracts.MessageDeliver {
		f := contracts.MessageDeliver{
			MessageID:      "m1",
			ConversationID: "c1",
			MessageType:    contracts.MessageDeliverMessageTypeText,
			Content:        "hello",
			Sender:         contracts.DeliveredMessageSender{ID: "u1", Type: contracts.MessageDeliverSenderTypeUser},
		}
		if mut != nil {
			mut(&f)
		}
		return f
	}
	agent := contracts.DeliveryTarget{
		DeliveryID:    "d1",
		RecipientID:   "a1",
		RecipientType: contracts.MessageDeliverDeliveriesElemRecipientTypeAgent,
	}
	user := adapters.Sender{Type: "user", ID: "u1"}

	tests := []struct {
		name    string
		frame   contracts.MessageDeliver
		target  contracts.DeliveryTarget
		want    adapters.AgentInput
		wantErr error
	}{
		{
			name:   "a text message to an agent",
			frame:  frame(nil),
			target: agent,
			want: adapters.AgentInput{
				MessageID: "m1", DeliveryID: "d1", AgentID: "a1", ConversationID: "c1",
				Sender: user, Kind: adapters.KindText, Content: "hello", Untrusted: true,
			},
		},
		{
			name: "a task keeps its parent",
			frame: frame(func(f *contracts.MessageDeliver) {
				f.MessageType = contracts.MessageDeliverMessageTypeTask
				f.ParentID = &parent
			}),
			target: agent,
			want: adapters.AgentInput{
				MessageID: "m1", DeliveryID: "d1", AgentID: "a1", ConversationID: "c1", ParentID: "p1",
				Sender: user, Kind: adapters.KindTask, Content: "hello", Untrusted: true,
			},
		},
		{
			name: "a system message from a runtime",
			frame: frame(func(f *contracts.MessageDeliver) {
				f.MessageType = contracts.MessageDeliverMessageTypeSystem
				f.Sender.Type = contracts.MessageDeliverSenderTypeRuntime
			}),
			target: agent,
			want: adapters.AgentInput{
				MessageID: "m1", DeliveryID: "d1", AgentID: "a1", ConversationID: "c1",
				Sender: adapters.Sender{Type: "runtime", ID: "u1"}, Kind: adapters.KindSystem, Content: "hello", Untrusted: true,
			},
		},
		{
			name:   "empty content passes through",
			frame:  frame(func(f *contracts.MessageDeliver) { f.Content = "" }),
			target: agent,
			want: adapters.AgentInput{
				MessageID: "m1", DeliveryID: "d1", AgentID: "a1", ConversationID: "c1",
				Sender: user, Kind: adapters.KindText, Untrusted: true,
			},
		},
		{
			name:    "no message id",
			frame:   frame(func(f *contracts.MessageDeliver) { f.MessageID = "" }),
			target:  agent,
			wantErr: adapters.ErrMissingMessageID,
		},
		{
			name:  "a runtime target is not an agent",
			frame: frame(nil),
			target: contracts.DeliveryTarget{
				DeliveryID: "d2", RecipientID: "r1",
				RecipientType: contracts.MessageDeliverDeliveriesElemRecipientTypeRuntime,
			},
			wantErr: adapters.ErrNotAgentTarget,
		},
		{
			name:  "an agent target without ids",
			frame: frame(nil),
			target: contracts.DeliveryTarget{
				RecipientType: contracts.MessageDeliverDeliveriesElemRecipientTypeAgent,
			},
			wantErr: adapters.ErrInvalidTarget,
		},
		{
			name:    "an unknown message type",
			frame:   frame(func(f *contracts.MessageDeliver) { f.MessageType = "mystery" }),
			target:  agent,
			wantErr: adapters.ErrUnknownKind,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := adapters.InputFromDeliver(tt.frame, tt.target)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}
