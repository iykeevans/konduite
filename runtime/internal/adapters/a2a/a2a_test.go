package a2a

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

func ptr[T any](v T) *T { return &v }

func TestCardFromAgent(t *testing.T) {
	tests := []struct {
		name          string
		agent         contracts.AnnouncedAgent
		wantStreaming bool
		wantSkills    []string
		wantVersion   string
	}{
		{
			name:          "streaming agent",
			agent:         contracts.AnnouncedAgent{Provider: "codex", Name: "reviewer", Version: ptr("1.2"), Capabilities: &contracts.AgentCapabilities{SupportsStreaming: ptr(true), SupportsCancel: ptr(true)}},
			wantStreaming: true,
			wantSkills:    []string{"cancel"},
			wantVersion:   "1.2",
		},
		{
			name:        "no capabilities",
			agent:       contracts.AnnouncedAgent{Provider: "echo", Name: "echo"},
			wantVersion: "0",
		},
		{
			name:        "resume and cancel",
			agent:       contracts.AnnouncedAgent{Provider: "claude_code", Name: "dev", Capabilities: &contracts.AgentCapabilities{SupportsResume: ptr(true), SupportsCancel: ptr(true), SupportsStreaming: ptr(false)}},
			wantSkills:  []string{"cancel", "resume"},
			wantVersion: "0",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			card := CardFromAgent(tc.agent)
			if card.Name != tc.agent.Name || card.Version != tc.wantVersion {
				t.Fatalf("name/version = %q/%q", card.Name, card.Version)
			}
			if card.Capabilities.Streaming != tc.wantStreaming {
				t.Errorf("streaming = %v", card.Capabilities.Streaming)
			}
			var ids []string
			for _, s := range card.Skills {
				ids = append(ids, s.ID)
			}
			if !slices.Equal(ids, tc.wantSkills) {
				t.Errorf("skills = %v, want %v", ids, tc.wantSkills)
			}
			if _, err := json.Marshal(card); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMessageRoundTrip(t *testing.T) {
	in := adapters.AgentInput{MessageID: "m1", ConversationID: "c1", Content: "hello"}
	msg, err := ToMessage(in)
	if err != nil {
		t.Fatal(err)
	}
	if msg.MessageID != "m1" || msg.ContextID != "c1" || msg.Role != RoleUser || len(msg.Parts) != 1 || msg.Parts[0].Text != "hello" {
		t.Fatalf("msg = %+v", msg)
	}
	back, err := FromMessage(msg)
	if err != nil || back != in {
		t.Fatalf("back = %+v, %v", back, err)
	}
}

func TestToMessageRequiresID(t *testing.T) {
	if _, err := ToMessage(adapters.AgentInput{}); !errors.Is(err, adapters.ErrMissingMessageID) {
		t.Fatalf("err = %v", err)
	}
}

func TestToReply(t *testing.T) {
	msg := Message{MessageID: "r1", ContextID: "c1", Role: RoleAgent, Parts: []Part{{Text: "a"}, {Text: "b"}}}
	r, err := ToReply("m1", msg)
	if err != nil || r.InReplyTo != "m1" || r.ConversationID != "c1" || r.Content != "a\nb" {
		t.Fatalf("reply = %+v, %v", r, err)
	}
	if _, err := ToReply("m1", Message{Role: RoleUser, Parts: []Part{{Text: "x"}}}); !errors.Is(err, ErrNotAgentMessage) {
		t.Fatalf("user role err = %v", err)
	}
	if _, err := ToReply("", msg); !errors.Is(err, adapters.ErrMissingMessageID) {
		t.Fatalf("missing id err = %v", err)
	}
}

func TestFromMessageRejectsNonText(t *testing.T) {
	_, err := FromMessage(Message{MessageID: "m", Role: RoleUser, Parts: []Part{{Data: json.RawMessage(`{"x":1}`)}}})
	if !errors.Is(err, ErrUnsupportedPart) {
		t.Fatalf("err = %v", err)
	}
	if _, err := FromMessage(Message{MessageID: "m", Role: RoleUser}); !errors.Is(err, ErrUnsupportedPart) {
		t.Fatalf("empty parts err = %v", err)
	}
}
