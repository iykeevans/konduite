package messages

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/trust"
)

// Conversations resolves a conversation and checks the caller's right to it.
// *conversations.Service satisfies it.
type Conversations interface {
	// Get returns the conversation if p may read it.
	Get(ctx context.Context, p auth.Principal, id uuid.UUID) (conversations.Conversation, error)
	// Changeable returns the conversation if p may contribute to it.
	Changeable(ctx context.Context, p auth.Principal, id uuid.UUID) (conversations.Conversation, error)
}

// PostInput is what a user sends. An empty Type is text; an empty
// IdempotencyKey gets a fresh one, so such a post cannot be deduplicated.
type PostInput struct {
	IdempotencyKey string
	ParentID       *uuid.UUID
	Type           Type
	Content        string
	Metadata       json.RawMessage
}

// ListInput asks for a page of messages after AfterSeq, in sequence order.
type ListInput struct {
	AfterSeq int64
	ParentID *uuid.UUID
	Limit    int
}

// Page is a page of messages. Next is the sequence number to pass as
// AfterSeq for the following page, nil on the last page.
type Page struct {
	Items []Message
	Next  *int64
}

// Service posts and lists a conversation's messages, checking authorization
// on every call.
type Service struct {
	repo  Repository
	convs Conversations
}

// NewService returns a Service backed by repo.
func NewService(repo Repository, convs Conversations) *Service {
	return &Service{repo: repo, convs: convs}
}

// Post stores a message from p in the conversation. p is the sender: a user,
// or an agent that participates in the conversation (its project grant is
// checked too). A user who is not yet a participant joins; an agent must
// already be one. created is false when p already posted with the same
// idempotency key, and the original message is returned unchanged.
func (s *Service) Post(ctx context.Context, p auth.Principal, conversationID uuid.UUID, in PostInput) (Message, bool, error) {
	return s.post(ctx, p, conversationID, in, "")
}

// PostFromSlack is Post for content that arrived from Slack. p is the
// workspace member the Slack sender is linked to, and their own authorization
// still decides whether the message lands. The only difference is the trust
// origin stored with the row. Only the Slack inbound processor calls this;
// the HTTP handler cannot reach it.
func (s *Service) PostFromSlack(ctx context.Context, p auth.Principal, conversationID uuid.UUID, in PostInput) (Message, bool, error) {
	return s.post(ctx, p, conversationID, in, trust.Slack)
}

// post stores the message. An empty origin means the sender's own kind.
func (s *Service) post(ctx context.Context, p auth.Principal, conversationID uuid.UUID, in PostInput, origin trust.Origin) (Message, bool, error) {
	kind, ok := senderKind(p)
	if !ok {
		return Message{}, false, errs.NotFound("conversation not found")
	}
	if in.Type == "" {
		in.Type = TypeText
	}
	if in.IdempotencyKey == "" {
		in.IdempotencyKey = uuid.NewString()
	}
	if origin == "" {
		origin = originOf(kind)
	}
	n := NewMessage{
		ConversationID: conversationID,
		Sender:         Sender{Kind: kind, ID: p.ID},
		Origin:         origin,
		IdempotencyKey: in.IdempotencyKey,
		ParentID:       in.ParentID,
		Type:           in.Type,
		Content:        in.Content,
		Metadata:       in.Metadata,
	}
	err := n.Validate()
	if in.Type == TypeSystem {
		err = withField(err, "message_type", "must be text or task")
	}
	if err != nil {
		return Message{}, false, err
	}
	notFound := errs.NotFound("conversation not found")
	c, err := s.convs.Changeable(ctx, p, conversationID)
	if err != nil {
		return Message{}, false, err
	}
	m, created, err := s.repo.Post(ctx, Posting{Message: n, WorkspaceID: c.WorkspaceID, ProjectID: c.ProjectID})
	switch {
	case errors.Is(err, ErrConversationNotFound):
		return Message{}, false, notFound
	case errors.Is(err, ErrParentNotFound):
		return Message{}, false, errs.Invalid("invalid message", map[string]string{"parent_id": "not found in this conversation"})
	}
	if err == nil && !created && !sameRequest(m, n) {
		return Message{}, false, errs.IdempotencyKeyReused("Idempotency-Key was already used with a different message")
	}
	return m, created, err
}

// senderKind maps a principal to the participant kind it posts as. Other
// kinds cannot post.
func senderKind(p auth.Principal) (conversations.ParticipantKind, bool) {
	switch p.Kind {
	case auth.KindUser:
		return conversations.KindUser, true
	case auth.KindAgent:
		return conversations.KindAgent, true
	}
	return "", false
}

func sameRequest(m Message, n NewMessage) bool {
	if m.Content != n.Content || m.Type != n.Type || !sameParent(m.ParentID, n.ParentID) {
		return false
	}
	return sameJSON(m.Metadata, n.Metadata)
}

func sameParent(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameJSON compares two JSON objects by value; an absent object is {}.
func sameJSON(a, b json.RawMessage) bool {
	var x, y map[string]any
	if len(a) > 0 && json.Unmarshal(a, &x) != nil {
		return false
	}
	if len(b) > 0 && json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y) || (len(x) == 0 && len(y) == 0)
}

// List returns a page of the conversation's messages in sequence order. p
// must be able to read the conversation.
func (s *Service) List(ctx context.Context, p auth.Principal, conversationID uuid.UUID, in ListInput) (Page, error) {
	if in.AfterSeq < 0 {
		return Page{}, errs.Invalid("invalid message query", map[string]string{"after_seq": "must be zero or more"})
	}
	if _, err := s.convs.Get(ctx, p, conversationID); err != nil {
		return Page{}, err
	}
	items, err := s.repo.List(ctx, ListFilter{ConversationID: conversationID, AfterSeq: in.AfterSeq, ParentID: in.ParentID, Limit: in.Limit + 1})
	if err != nil {
		return Page{}, err
	}
	if len(items) <= in.Limit {
		return Page{Items: items}, nil
	}
	items = items[:in.Limit]
	next := items[len(items)-1].SequenceNumber
	return Page{Items: items, Next: &next}, nil
}

func withField(err error, field, msg string) error {
	fields := map[string]string{}
	if e, ok := errs.As(err); ok && e.Kind == errs.KindInvalid {
		fields = e.Fields
	}
	fields[field] = msg
	return errs.Invalid("invalid message", fields)
}
