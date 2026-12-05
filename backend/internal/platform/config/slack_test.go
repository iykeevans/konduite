package config_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/platform/config"
)

func slackEnv(extra map[string]string) func(string) string {
	vars := map[string]string{
		"DATABASE_URL":               dbURL,
		"SUPABASE_URL":               supabaseURL,
		"SLACK_CLIENT_ID":            "123.456",
		"SLACK_CLIENT_SECRET":        "client-secret-value",
		"SLACK_REDIRECT_URL":         "https://api.example.com/integrations/slack/callback",
		"SLACK_SIGNING_SECRET":       "signing-secret-value",
		"SLACK_APP_ID":               "A0123ABC",
		"INTEGRATION_ENCRYPTION_KEY": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32)),
		"WEB_BASE_URL":               "https://app.example.com",
	}
	for k, v := range extra {
		vars[k] = v
	}
	return env(vars)
}

func TestLoadLeavesSlackOffWhenNothingIsSet(t *testing.T) {
	c, err := config.Load(env(map[string]string{"DATABASE_URL": dbURL, "SUPABASE_URL": supabaseURL}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Slack.Enabled() {
		t.Error("Slack enabled with no variables set")
	}
}

func TestLoadReadsSlackSettings(t *testing.T) {
	c, err := config.Load(slackEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Slack.Enabled() || c.Slack.ClientID != "123.456" || c.Slack.RedirectURL != "https://api.example.com/integrations/slack/callback" ||
		c.WebBaseURL != "https://app.example.com" {
		t.Errorf("slack = %+v", c.Slack)
	}
	if got := c.Slack.EncryptionKey.Bytes(); !bytes.Equal(got, bytes.Repeat([]byte{9}, 32)) {
		t.Errorf("encryption key = %x", got)
	}
	if c.Slack.SigningSecret.Value() != "signing-secret-value" || c.Slack.AppID != "A0123ABC" {
		t.Error("signing secret or app id not loaded")
	}
	if c.Slack.ClientSecret.Value() != "client-secret-value" {
		t.Error("client secret not loaded")
	}
}

func TestLoadRequiresEverySlackSettingOnceOneIsSet(t *testing.T) {
	for _, missing := range []string{"SLACK_CLIENT_ID", "SLACK_CLIENT_SECRET", "SLACK_REDIRECT_URL", "SLACK_SIGNING_SECRET", "SLACK_APP_ID", "INTEGRATION_ENCRYPTION_KEY"} {
		t.Run(missing, func(t *testing.T) {
			_, err := config.Load(slackEnv(map[string]string{missing: ""}))
			if err == nil || !strings.Contains(err.Error(), missing) {
				t.Errorf("err = %v, want it to name %s", err, missing)
			}
		})
	}
}

func TestLoadRejectsABadIntegrationKeyWithoutEchoingIt(t *testing.T) {
	bad := base64.StdEncoding.EncodeToString([]byte("short-key-material-do-not-leak"))
	_, err := config.Load(slackEnv(map[string]string{"INTEGRATION_ENCRYPTION_KEY": bad}))
	if err == nil || !strings.Contains(err.Error(), "INTEGRATION_ENCRYPTION_KEY") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), bad) || strings.Contains(err.Error(), "do-not-leak") {
		t.Errorf("error echoes the key: %v", err)
	}
}

func TestLoadRedactsSlackSecrets(t *testing.T) {
	c, err := config.Load(slackEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	out := fmt.Sprintf("%v %+v %#v %s", c, c, c, b)
	for _, secret := range []string{"client-secret-value", "signing-secret-value", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))} {
		if strings.Contains(out, secret) {
			t.Errorf("formatted config leaks %q", secret)
		}
	}
}
