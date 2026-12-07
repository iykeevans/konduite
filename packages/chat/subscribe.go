package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	defaultMinRetry = time.Second
	maxRetry        = 30 * time.Second
	dialTimeout     = 15 * time.Second
)

// Incoming is a message someone else posted in a conversation the person
// participates in.
type Incoming struct {
	Conversation Conversation
	Message      Message
}

// SubscribeOptions tunes Subscribe. The zero value follows every conversation.
type SubscribeOptions struct {
	// ConversationID, when set, follows only that conversation.
	ConversationID string
	// Ready is called each time the socket is connected and caught up.
	Ready func()
	// MinRetry is the first reconnect delay.
	MinRetry time.Duration
}

// Subscribe calls handle, in order and from this goroutine, for messages
// posted after it starts, until ctx ends. It waits on the dashboard socket and
// never polls; after a reconnect it fetches what it missed. It returns only
// ctx's error, or an *APIError when the credential is refused.
func (c *Client) Subscribe(ctx context.Context, opts SubscribeOptions, handle func(Incoming)) error {
	if opts.MinRetry <= 0 {
		opts.MinRetry = defaultMinRetry
	}
	s := &subscription{client: c, opts: opts, handle: handle, seen: map[string]int64{}, member: map[string]Conversation{}}
	delay := opts.MinRetry
	for {
		connected, err := s.run(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) && (apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden) {
			return err
		}
		if connected {
			delay = opts.MinRetry
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxRetry)
	}
}

type subscription struct {
	client *Client
	opts   SubscribeOptions
	handle func(Incoming)
	userID string
	seeded bool
	// seen is the last message number handled, per conversation.
	seen   map[string]int64
	member map[string]Conversation
}

// run holds one socket until it fails. connected reports whether it got as far
// as being caught up.
func (s *subscription) run(ctx context.Context) (connected bool, err error) {
	if s.userID == "" {
		me, err := s.client.Me(ctx)
		if err != nil {
			return false, err
		}
		s.userID = me.UserID
	}
	ws, err := s.dial(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = ws.CloseNow() }()
	// Catch up only once the socket is live, so nothing falls between.
	if err := s.catchUp(ctx); err != nil {
		return false, err
	}
	if s.opts.Ready != nil {
		s.opts.Ready()
	}
	for {
		_, raw, err := ws.Read(ctx)
		if err != nil {
			return true, err
		}
		var frame struct {
			Type  string `json:"type"`
			Event struct {
				Type string `json:"type"`
				Data struct {
					ConversationID string `json:"conversation_id"`
					Seq            int64  `json:"sequence_number"`
				} `json:"data"`
			} `json:"event"`
		}
		if err := json.Unmarshal(raw, &frame); err != nil || frame.Event.Type != "message.created" {
			continue
		}
		id, seq := frame.Event.Data.ConversationID, frame.Event.Data.Seq
		if !s.follows(id) {
			continue
		}
		if _, ok := s.seen[id]; !ok {
			s.seen[id] = seq - 1
		}
		if seq <= s.seen[id] {
			continue
		}
		if err := s.fetch(ctx, id); err != nil {
			return true, err
		}
	}
}

func (s *subscription) dial(ctx context.Context) (*websocket.Conn, error) {
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	if _, err := s.client.do(ctx, http.MethodPost, base+"/ws/tickets", nil, nil, "", &ticket); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	url := "ws" + strings.TrimPrefix(strings.TrimRight(s.client.BaseURL, "/"), "http") + "/api/v1/ws"
	ws, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: s.client.HTTP}) //nolint:bodyclose // coder/websocket owns the handshake body
	if err != nil {
		return nil, err
	}
	auth, err := json.Marshal(map[string]string{"type": "auth", "ticket": ticket.Ticket})
	if err == nil {
		err = ws.Write(ctx, websocket.MessageText, auth)
	}
	var raw []byte
	if err == nil {
		_, raw, err = ws.Read(ctx)
	}
	if err == nil && !strings.Contains(string(raw), `"ready"`) {
		err = fmt.Errorf("unexpected first frame from the server")
	}
	if err != nil {
		_ = ws.CloseNow()
		return nil, err
	}
	return ws, nil
}

func (s *subscription) follows(conversationID string) bool {
	return s.opts.ConversationID == "" || s.opts.ConversationID == conversationID
}

// catchUp records where each conversation stands the first time, and fetches
// what was missed every time after.
func (s *subscription) catchUp(ctx context.Context) error {
	conversations, err := s.client.Conversations(ctx)
	if err != nil {
		return err
	}
	for _, c := range conversations {
		if !s.follows(c.ID) {
			continue
		}
		if !s.seeded {
			s.seen[c.ID] = c.LastSeq
			continue
		}
		if c.LastSeq > s.seen[c.ID] {
			if err := s.fetch(ctx, c.ID); err != nil {
				return err
			}
		}
	}
	s.seeded = true
	return nil
}

func (s *subscription) fetch(ctx context.Context, conversationID string) error {
	messages, err := s.client.Messages(ctx, conversationID, s.seen[conversationID])
	if err != nil || len(messages) == 0 {
		return err
	}
	conv, joined, err := s.joined(ctx, conversationID)
	if err != nil {
		return err
	}
	for _, m := range messages {
		s.seen[conversationID] = m.Seq
		if joined && (m.Sender.Type != "user" || m.Sender.ID != s.userID) {
			s.handle(Incoming{Conversation: conv, Message: m})
		}
	}
	return nil
}

// joined remembers only a yes: someone not in a conversation may be added.
func (s *subscription) joined(ctx context.Context, conversationID string) (Conversation, bool, error) {
	if c, ok := s.member[conversationID]; ok {
		return c, true, nil
	}
	c, err := s.client.Conversation(ctx, conversationID)
	if err != nil {
		return Conversation{}, false, err
	}
	in := slices.ContainsFunc(c.Participants, func(p Participant) bool { return p.Type == "user" && p.ID == s.userID })
	if in {
		s.member[conversationID] = c
	}
	return c, in, nil
}
