// Package mcpserver serves Konduite's agent tools over the Model Context
// Protocol. It calls the REST API as one agent through the runtime routes and
// holds no credential of its own: a TokenSource supplies the runtime's access
// token per request. Permission is decided by the backend (authz.Can); this
// package only relays the answer, and treats everything it reads as untrusted.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

// AgentHeader names the agent a runtime request acts as.
const AgentHeader = "X-Agent-ID"

const maxResponseBytes = 1 << 20

// TokenSource returns a current runtime access token. It is called for every
// request, so the source owns caching and refresh. The token is only ever
// placed in the Authorization header.
type TokenSource func(ctx context.Context) (string, error)

// Client calls the Konduite API as one agent.
type Client struct {
	// BaseURL is the API origin, for example https://api.example.com.
	BaseURL string
	// AgentID is the agent the server acts as, sent as X-Agent-ID.
	AgentID string
	Token   TokenSource
	HTTP    *http.Client
}

// APIError is a non-2xx answer from the API. Message comes from the response
// body and never includes what was sent.
type APIError struct {
	Status  int
	Code    string
	Message string
	Fields  map[string]string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if len(e.Fields) > 0 {
		keys := make([]string, 0, len(e.Fields))
		for k := range e.Fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = k + ": " + e.Fields[k]
		}
		msg += " [" + strings.Join(parts, "; ") + "]"
	}
	if e.Code != "" {
		return fmt.Sprintf("%s (%d %s)", msg, e.Status, e.Code)
	}
	return fmt.Sprintf("%s (%d)", msg, e.Status)
}

type request struct {
	method string
	path   string
	query  url.Values
	body   any
	// idempotencyKey, when set, is sent as Idempotency-Key.
	idempotencyKey string
}

// do sends r and returns the raw 2xx response body.
func (c *Client) do(ctx context.Context, r request) ([]byte, error) {
	token, err := c.Token(ctx)
	if err != nil {
		return nil, fmt.Errorf("runtime credential: %w", err)
	}
	var payload io.Reader
	if r.body != nil {
		raw, err := json.Marshal(r.body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(raw)
	}
	target := strings.TrimRight(c.BaseURL, "/") + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(AgentHeader, c.AgentID)
	req.Header.Set("Accept", "application/json")
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", r.idempotencyKey)
	}

	resp, err := c.httpClient().Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			return nil, fmt.Errorf("%s %s: %w", uerr.Op, uerr.URL, uerr.Err)
		}
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, apiError(resp.StatusCode, raw)
	}
	return raw, nil
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// apiError reads the Konduite envelope {"error":{code,message}}.
func apiError(status int, raw []byte) error {
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Details struct {
				Fields map[string]string `json:"fields"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &body)
	return &APIError{Status: status, Code: body.Error.Code, Message: body.Error.Message, Fields: body.Error.Details.Fields}
}
