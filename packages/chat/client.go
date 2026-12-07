// Package chat lets a person use Konduite conversations through a runtime
// credential: it calls the /v1/runtime/me routes, where the backend treats the
// caller as the person who registered the runtime. It holds no credential of
// its own. Everything it returns was written by other people and agents and is
// untrusted.
package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	base             = "/v1/runtime/me"
	maxResponseBytes = 8 << 20
)

// TokenSource returns a current runtime access token. It is called for every
// request, so the source owns caching and refresh.
type TokenSource func(ctx context.Context) (string, error)

// Client calls the API as the runtime's owner.
type Client struct {
	BaseURL string
	Token   TokenSource
	HTTP    *http.Client
}

// APIError is a non-2xx answer from the API.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("%s (%d)", msg, e.Status)
}

// Me is who the client acts as.
type Me struct {
	UserID      string `json:"user_id"`
	WorkspaceID string `json:"workspace_id"`
}

// Participant is a member of a conversation.
type Participant struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Conversation is a conversation. Participants is filled only by
// Client.Conversation.
type Conversation struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	ProjectID    *string       `json:"project_id,omitempty"`
	LastSeq      int64         `json:"last_seq"`
	Participants []Participant `json:"participants,omitempty"`
}

// Sender is who wrote a message.
type Sender struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Message is one message.
type Message struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	Seq            int64     `json:"sequence_number"`
	Sender         Sender    `json:"sender"`
	Content        string    `json:"content"`
	Untrusted      bool      `json:"untrusted"`
	CreatedAt      time.Time `json:"created_at"`
}

// Me returns the person the credential acts as.
func (c *Client) Me(ctx context.Context) (Me, error) {
	var me Me
	_, err := c.do(ctx, http.MethodGet, base, nil, nil, "", &me)
	return me, err
}

// Conversations returns every conversation the person can see in the
// runtime's workspace.
func (c *Client) Conversations(ctx context.Context) ([]Conversation, error) {
	var all []Conversation
	query := url.Values{"limit": {"100"}}
	for {
		var page []Conversation
		next, err := c.do(ctx, http.MethodGet, base+"/conversations", query, nil, "", &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next == "" {
			return all, nil
		}
		query.Set("cursor", next)
	}
}

// Conversation returns one conversation with its participants.
func (c *Client) Conversation(ctx context.Context, id string) (Conversation, error) {
	var conv Conversation
	_, err := c.do(ctx, http.MethodGet, base+"/conversations/"+url.PathEscape(id), nil, nil, "", &conv)
	return conv, err
}

// Messages returns the messages numbered after afterSeq, oldest first.
func (c *Client) Messages(ctx context.Context, conversationID string, afterSeq int64) ([]Message, error) {
	var all []Message
	query := url.Values{"limit": {"100"}, "after_seq": {strconv.FormatInt(afterSeq, 10)}}
	for {
		var page []Message
		next, err := c.do(ctx, http.MethodGet, messagesPath(conversationID), query, nil, "", &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next == "" {
			return all, nil
		}
		// The API refuses after_seq together with a cursor.
		query = url.Values{"limit": {"100"}, "cursor": {next}}
	}
}

// Send posts a text message as the person.
func (c *Client) Send(ctx context.Context, conversationID, content string) (Message, error) {
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		return Message{}, err
	}
	var msg Message
	_, err := c.do(ctx, http.MethodPost, messagesPath(conversationID), nil,
		map[string]string{"content": content, "message_type": "text"}, hex.EncodeToString(key), &msg)
	return msg, err
}

func messagesPath(conversationID string) string {
	return base + "/conversations/" + url.PathEscape(conversationID) + "/messages"
}

// do sends one request, decodes the envelope's data into out and returns its
// next cursor.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, idempotencyKey string, out any) (string, error) {
	token, err := c.Token(ctx)
	if err != nil {
		return "", fmt.Errorf("runtime credential: %w", err)
	}
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		payload = bytes.NewReader(raw)
	}
	target := strings.TrimRight(c.BaseURL, "/") + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, payload)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return "", fmt.Errorf("%s %s: %w", uerr.Op, uerr.URL, uerr.Err)
		}
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return "", err
	}
	var env struct {
		Data json.RawMessage `json:"data"`
		Meta struct {
			NextCursor string `json:"next_cursor"`
		} `json:"meta"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	decodeErr := json.Unmarshal(raw, &env)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", &APIError{Status: resp.StatusCode, Code: env.Error.Code, Message: env.Error.Message}
	}
	if decodeErr != nil {
		return "", fmt.Errorf("decode response: %w", decodeErr)
	}
	return env.Meta.NextCursor, json.Unmarshal(env.Data, out)
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}
