package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	defaultSlackAPI       = "https://slack.com/api"
	defaultSlackAuthorize = "https://slack.com/oauth/v2/authorize"
	maxSlackResponseBytes = 64 << 10
	// slackBotScopes is the least the app asks for until messaging lands.
	slackBotScopes = "chat:write,channels:read"
)

// SlackConfig configures SlackClient. APIBase and AuthorizeBase default to
// slack.com; tests point them at a local server.
type SlackConfig struct {
	ClientID      string
	ClientSecret  string
	RedirectURL   string
	APIBase       string
	AuthorizeBase string
	HTTPClient    *http.Client
}

// SlackClient is the Slack interface over Slack's real HTTP API.
type SlackClient struct {
	cfg SlackConfig
}

// NewSlackClient returns a SlackClient.
func NewSlackClient(cfg SlackConfig) *SlackClient {
	if cfg.APIBase == "" {
		cfg.APIBase = defaultSlackAPI
	}
	if cfg.AuthorizeBase == "" {
		cfg.AuthorizeBase = defaultSlackAuthorize
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &SlackClient{cfg: cfg}
}

// AuthorizeURL implements Slack.
func (c *SlackClient) AuthorizeURL(state string) string {
	q := url.Values{}
	q.Set("client_id", c.cfg.ClientID)
	q.Set("scope", slackBotScopes)
	q.Set("redirect_uri", c.cfg.RedirectURL)
	q.Set("state", state)
	return c.cfg.AuthorizeBase + "?" + q.Encode()
}

type accessResponse struct {
	OK          bool   `json:"ok"`
	Error       string `json:"error"`
	AccessToken string `json:"access_token"`
	Scope       string `json:"scope"`
	BotUserID   string `json:"bot_user_id"`
	Team        struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"team"`
}

// ExchangeCode implements Slack. The credentials go in a Basic auth header
// and the code in the body, never in the URL. Errors carry Slack's error
// code only, never the response body, which can hold a token.
func (c *SlackClient) ExchangeCode(ctx context.Context, code string) (Install, error) {
	form := url.Values{"code": {code}, "redirect_uri": {c.cfg.RedirectURL}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.APIBase+"/oauth.v2.access", strings.NewReader(form.Encode())) //nolint:gosec // APIBase is server config, not request input
	if err != nil {
		return Install{}, err
	}
	req.SetBasicAuth(c.cfg.ClientID, c.cfg.ClientSecret)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var resp accessResponse
	if err := c.do(req, &resp); err != nil {
		return Install{}, err
	}
	if !resp.OK {
		return Install{}, fmt.Errorf("slack oauth.v2.access: %s", sanitize(resp.Error))
	}
	return Install{
		TeamID: resp.Team.ID, TeamName: resp.Team.Name, BotUserID: resp.BotUserID,
		Scope: resp.Scope, AccessToken: resp.AccessToken,
	}, nil
}

// Revoke implements Slack.
func (c *SlackClient) Revoke(ctx context.Context, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.APIBase+"/auth.revoke", nil) //nolint:gosec // APIBase is server config, not request input
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var resp accessResponse
	if err := c.do(req, &resp); err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("slack auth.revoke: %s", sanitize(resp.Error))
	}
	return nil
}

func (c *SlackClient) do(req *http.Request, dst any) error {
	status, _, body, err := c.send(req)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("slack responded %d", status)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errors.New("slack returned an unreadable response")
	}
	return nil
}

// send performs req and reads at most maxSlackResponseBytes of the body. The
// transport error keeps only the URL error's cause, which never has the token.
func (c *SlackClient) send(req *http.Request) (int, http.Header, []byte, error) {
	res, err := c.cfg.HTTPClient.Do(req) //nolint:gosec // URL built from server config in the callers above
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return 0, nil, nil, fmt.Errorf("slack request failed: %w", ue.Err)
		}
		return 0, nil, nil, errors.New("slack request failed")
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxSlackResponseBytes))
	if err != nil {
		return 0, nil, nil, errors.New("slack returned an unreadable response")
	}
	return res.StatusCode, res.Header, body, nil
}

// sanitize keeps a Slack error code (snake_case words) and drops anything else.
func sanitize(code string) string {
	if code == "" || len(code) > 64 || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz_0123456789") != "" {
		return "unknown_error"
	}
	return code
}

// SlackAPIError is a refusal Slack returned with HTTP 200 and ok false. Code
// is Slack's error code only, never the response body.
type SlackAPIError struct {
	Code string
}

func (e *SlackAPIError) Error() string { return "slack chat.postMessage: " + e.Code }

type postMessageBody struct {
	Channel  string         `json:"channel"`
	Text     string         `json:"text"`
	ThreadTS string         `json:"thread_ts,omitempty"`
	Metadata originMetadata `json:"metadata"`
}

// originMetadata is the Slack message metadata that marks a post as
// Konduite's own. Slack returns it on the echo event, where skipReason
// recognises OriginEventType. It carries ids only.
type originMetadata struct {
	EventType    string        `json:"event_type"`
	EventPayload originPayload `json:"event_payload"`
}

type originPayload struct {
	MessageID string `json:"message_id"`
}

type postMessageResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	TS    string `json:"ts"`
}

// PostMessage posts text to channel as the bot whose token is given, marked
// with the konduite_origin metadata, and returns Slack's ts for the message. The token travels in the Authorization
// header and the text in a JSON body, never in the URL.
func (c *SlackClient) PostMessage(ctx context.Context, token, channel, text, threadTS string, messageID uuid.UUID) (string, error) {
	raw, err := json.Marshal(postMessageBody{
		Channel: channel, Text: text, ThreadTS: threadTS,
		Metadata: originMetadata{EventType: OriginEventType, EventPayload: originPayload{MessageID: messageID.String()}},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.APIBase+"/chat.postMessage", bytes.NewReader(raw)) //nolint:gosec // APIBase is server config, not request input
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	status, header, body, err := c.send(req)
	if err != nil {
		return "", err
	}
	if status == http.StatusTooManyRequests {
		return "", &RateLimitedError{RetryAfter: ParseRetryAfter(header.Get("Retry-After"))}
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("slack responded %d", status)
	}
	var resp postMessageResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", errors.New("slack returned an unreadable response")
	}
	if !resp.OK && resp.Error == "ratelimited" {
		return "", &RateLimitedError{RetryAfter: ParseRetryAfter(header.Get("Retry-After"))}
	}
	if !resp.OK {
		return "", &SlackAPIError{Code: sanitize(resp.Error)}
	}
	if resp.TS == "" {
		return "", errors.New("slack chat.postMessage returned no ts")
	}
	return resp.TS, nil
}
