package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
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
	res, err := c.cfg.HTTPClient.Do(req) //nolint:gosec // URL built from server config in the callers above
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return fmt.Errorf("slack request failed: %w", ue.Err)
		}
		return errors.New("slack request failed")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("slack responded %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxSlackResponseBytes)).Decode(dst); err != nil {
		return errors.New("slack returned an unreadable response")
	}
	return nil
}

// sanitize keeps a Slack error code (snake_case words) and drops anything else.
func sanitize(code string) string {
	if code == "" || len(code) > 64 || strings.Trim(code, "abcdefghijklmnopqrstuvwxyz_0123456789") != "" {
		return "unknown_error"
	}
	return code
}
