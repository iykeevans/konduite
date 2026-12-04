// Package a2a translates between Konduite's agent model and A2A concepts: an
// announced agent becomes an Agent Card and a delivered message becomes an A2A
// Message. Nothing outside this package imports it, so internal messaging
// never depends on A2A. Content from an A2A peer is untrusted text and carries
// no permission.
package a2a

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// Message roles.
const (
	RoleUser  = "user"
	RoleAgent = "agent"
)

var (
	// ErrUnsupportedPart is returned for a message with no parts or any non-text part.
	ErrUnsupportedPart = errors.New("a2a: message has no parts or has non-text parts")
	// ErrNotAgentMessage is returned by ToReply for a message whose role is not agent.
	ErrNotAgentMessage = errors.New("a2a: reply is not an agent message")
)

// Card is the subset of an A2A Agent Card Konduite can fill from an announced agent.
type Card struct {
	Name         string           `json:"name"`
	Description  string           `json:"description"`
	Version      string           `json:"version"`
	Capabilities CardCapabilities `json:"capabilities"`
	Skills       []Skill          `json:"skills"`
}

// CardCapabilities mirrors the A2A capabilities object.
type CardCapabilities struct {
	Streaming bool `json:"streaming"`
}

// Skill is an A2A skill.
type Skill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Part is one A2A message part. Only Text is accepted from peers; Data exists
// so non-text parts can be recognized and refused.
type Part struct {
	Text string          `json:"text,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Message is an A2A message. ContextID maps to the Konduite conversation.
type Message struct {
	MessageID string `json:"messageId"`
	ContextID string `json:"contextId,omitempty"`
	Role      string `json:"role"`
	Parts     []Part `json:"parts"`
}

// CardFromAgent maps announced capabilities to an Agent Card. Cancel and
// resume have no A2A capability flag, so they are exposed as skills.
func CardFromAgent(a contracts.AnnouncedAgent) Card {
	card := Card{
		Name:        a.Name,
		Description: "Konduite agent running on the " + a.Provider + " adapter",
		Version:     "0",
		Skills:      []Skill{},
	}
	if a.Version != nil && *a.Version != "" {
		card.Version = *a.Version
	}
	c := a.Capabilities
	if c == nil {
		return card
	}
	card.Capabilities.Streaming = c.SupportsStreaming != nil && *c.SupportsStreaming
	if c.SupportsCancel != nil && *c.SupportsCancel {
		card.Skills = append(card.Skills, Skill{ID: "cancel", Name: "Cancel", Description: "Cancel a running task"})
	}
	if c.SupportsResume != nil && *c.SupportsResume {
		card.Skills = append(card.Skills, Skill{ID: "resume", Name: "Resume", Description: "Resume an earlier session"})
	}
	return card
}

// ToMessage turns a delivered input into an A2A user message.
func ToMessage(in adapters.AgentInput) (Message, error) {
	if in.MessageID == "" {
		return Message{}, adapters.ErrMissingMessageID
	}
	return Message{
		MessageID: in.MessageID,
		ContextID: in.ConversationID,
		Role:      RoleUser,
		Parts:     []Part{{Text: in.Content}},
	}, nil
}

// FromMessage turns an A2A message into an input. It refuses messages with no
// parts or any non-text part.
func FromMessage(m Message) (adapters.AgentInput, error) {
	if m.MessageID == "" {
		return adapters.AgentInput{}, adapters.ErrMissingMessageID
	}
	text, err := joinText(m.Parts)
	if err != nil {
		return adapters.AgentInput{}, err
	}
	return adapters.AgentInput{MessageID: m.MessageID, ConversationID: m.ContextID, Content: text}, nil
}

// ToReply turns an A2A agent message into a reply to inReplyTo.
func ToReply(inReplyTo string, m Message) (adapters.Reply, error) {
	if inReplyTo == "" {
		return adapters.Reply{}, adapters.ErrMissingMessageID
	}
	if m.Role != RoleAgent {
		return adapters.Reply{}, ErrNotAgentMessage
	}
	text, err := joinText(m.Parts)
	if err != nil {
		return adapters.Reply{}, err
	}
	return adapters.Reply{InReplyTo: inReplyTo, ConversationID: m.ContextID, Content: text}, nil
}

func joinText(parts []Part) (string, error) {
	if len(parts) == 0 {
		return "", ErrUnsupportedPart
	}
	texts := make([]string, len(parts))
	for i, p := range parts {
		if len(p.Data) > 0 {
			return "", ErrUnsupportedPart
		}
		texts[i] = p.Text
	}
	return strings.Join(texts, "\n"), nil
}
