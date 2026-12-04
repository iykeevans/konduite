package integrations_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/integrations"
)

// These tests run against an httptest server standing in for slack.com.

func newSlackServer(t *testing.T, handler http.HandlerFunc) *integrations.SlackClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return integrations.NewSlackClient(integrations.SlackConfig{
		ClientID: "cid", ClientSecret: "csecret", RedirectURL: "https://api.example.com/integrations/slack/callback",
		APIBase: srv.URL, AuthorizeBase: "https://slack.example/oauth/v2/authorize",
	})
}

func TestSlackClientAuthorizeURL(t *testing.T) {
	c := newSlackServer(t, nil)
	u, err := url.Parse(c.AuthorizeURL("st ate"))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "slack.example" || q.Get("client_id") != "cid" || q.Get("state") != "st ate" ||
		q.Get("redirect_uri") != "https://api.example.com/integrations/slack/callback" || q.Get("scope") == "" {
		t.Errorf("url = %s", u)
	}
	if q.Has("client_secret") {
		t.Error("client secret in the authorize URL")
	}
}

func TestSlackClientExchangeCode(t *testing.T) {
	c := newSlackServer(t, func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if r.URL.Path != "/oauth.v2.access" || r.Method != http.MethodPost || !ok || id != "cid" || secret != "csecret" {
			t.Errorf("request %s %s basic=%v/%s/%s", r.Method, r.URL, ok, id, secret)
		}
		if r.URL.RawQuery != "" {
			t.Errorf("secrets or code in the query string: %q", r.URL.RawQuery)
		}
		_ = r.ParseForm()
		if r.PostForm.Get("code") != "the-code" || r.PostForm.Get("redirect_uri") == "" {
			t.Errorf("form = %v", r.PostForm)
		}
		_, _ = w.Write([]byte(`{"ok":true,"access_token":"xoxb-1","scope":"chat:write,channels:read","bot_user_id":"U1","team":{"id":"T1","name":"Acme"}}`))
	})

	got, err := c.ExchangeCode(t.Context(), "the-code")
	if err != nil {
		t.Fatal(err)
	}
	want := integrations.Install{TeamID: "T1", TeamName: "Acme", BotUserID: "U1", Scope: "chat:write,channels:read", AccessToken: "xoxb-1"}
	if got != want {
		t.Errorf("install = %+v, want %+v", got, want)
	}
}

func TestSlackClientExchangeCodeErrorsNeverEchoTheBody(t *testing.T) {
	tests := map[string]http.HandlerFunc{
		"slack error": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid_code","access_token":"xoxb-leak"}`))
		},
		"http error": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "xoxb-leak", http.StatusBadGateway)
		},
		"not json": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("xoxb-leak")) },
	}
	for name, h := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := newSlackServer(t, h).ExchangeCode(t.Context(), "c")
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), "xoxb-leak") {
				t.Errorf("error leaks the response: %v", err)
			}
		})
	}
}

func TestSlackClientRevoke(t *testing.T) {
	var gotAuth string
	c := newSlackServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/auth.revoke" || r.URL.RawQuery != "" {
			t.Errorf("request %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"ok":true,"revoked":true}`))
	})
	if err := c.Revoke(t.Context(), "xoxb-1"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer xoxb-1" {
		t.Errorf("Authorization = %q", gotAuth)
	}

	failing := newSlackServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":false,"error":"token_revoked"}`))
	})
	if err := failing.Revoke(t.Context(), "xoxb-1"); err == nil {
		t.Error("Revoke with ok=false returned nil")
	}
}
