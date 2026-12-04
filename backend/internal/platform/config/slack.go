package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
)

// Secret holds a credential. It formats and marshals as "[redacted]" so
// logging a Config can't leak it.
type Secret struct {
	value []byte
}

// Bytes returns the secret.
func (s Secret) Bytes() []byte { return s.value }

// Value returns the secret as a string.
func (s Secret) Value() string { return string(s.value) }

// String hides the secret from %v and %s.
func (Secret) String() string { return "[redacted]" }

// GoString hides the secret from %#v.
func (s Secret) GoString() string { return s.String() }

// MarshalJSON hides the secret from JSON log handlers.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }

// Slack is the Slack app's OAuth settings. They are all unset (the Slack
// routes are off) or all set.
type Slack struct {
	ClientID      string // SLACK_CLIENT_ID
	ClientSecret  Secret // SLACK_CLIENT_SECRET
	RedirectURL   string // SLACK_REDIRECT_URL: the API's public /integrations/slack/callback URL
	EncryptionKey Secret // INTEGRATION_ENCRYPTION_KEY: base64 32-byte AES-256 key for tokens at rest
}

// Enabled reports whether Slack OAuth is configured.
func (s Slack) Enabled() bool { return s.ClientID != "" }

func slackSettings(getenv func(string) string, problems *[]error) Slack {
	s := Slack{
		ClientID:     getenv("SLACK_CLIENT_ID"),
		ClientSecret: Secret{value: []byte(getenv("SLACK_CLIENT_SECRET"))},
		RedirectURL:  getenv("SLACK_REDIRECT_URL"),
	}
	rawKey := getenv("INTEGRATION_ENCRYPTION_KEY")
	if s.ClientID == "" && len(s.ClientSecret.value) == 0 && s.RedirectURL == "" && rawKey == "" {
		return Slack{}
	}
	if s.ClientID == "" {
		*problems = append(*problems, errors.New("SLACK_CLIENT_ID: required when any Slack setting is set"))
	}
	if len(s.ClientSecret.value) == 0 {
		*problems = append(*problems, errors.New("SLACK_CLIENT_SECRET: required when any Slack setting is set"))
	}
	if u, err := url.Parse(s.RedirectURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		*problems = append(*problems, errors.New("SLACK_REDIRECT_URL: required when any Slack setting is set, an http(s) URL ending in /integrations/slack/callback"))
	}
	key, err := base64.StdEncoding.DecodeString(rawKey)
	if err != nil || len(key) != 32 {
		*problems = append(*problems, fmt.Errorf("INTEGRATION_ENCRYPTION_KEY: required when any Slack setting is set, a base64 32-byte key (openssl rand -base64 32)"))
		return s
	}
	s.EncryptionKey = Secret{value: key}
	return s
}
