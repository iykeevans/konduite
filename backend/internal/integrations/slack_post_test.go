package integrations

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// realEcho posts through the real SlackClient to a fake Slack server and
// returns the message event Slack would send back for that post: the request's
// metadata is echoed as Slack does.
func realEcho(t *testing.T, messageID uuid.UUID, text string) (event map[string]any, metadata string) {
	t.Helper()
	var sent []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700000000.000100","channel":"C1"}`))
	}))
	defer srv.Close()
	if _, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", text, "", messageID); err != nil {
		t.Fatalf("PostMessage() = %v", err)
	}
	var body struct {
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(sent, &body); err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"type": "message", "user": "U1", "channel": "C1", "text": text, "ts": "1700000000.000100",
		"metadata": body.Metadata,
	}, string(body.Metadata)
}

func TestOutboundPostIsRecognisedAsAnEchoByInbound(t *testing.T) {
	messageID := uuid.New()
	event, metadata := realEcho(t, messageID, "plain-text-body")
	raw, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var e slackEvent
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	if got := skipReason(e); got != "konduite_origin" {
		t.Errorf("skipReason(echo of the real post) = %q, want konduite_origin", got)
	}
	if !strings.Contains(metadata, messageID.String()) {
		t.Errorf("metadata %s lacks the message id", metadata)
	}
	if strings.Contains(metadata, "plain-text-body") || strings.Contains(metadata, "xoxb") {
		t.Errorf("metadata %s carries text or token; ids only", metadata)
	}
}

func TestPostMessageSendsBearerTokenAndJSONBody(t *testing.T) {
	var gotAuth, gotType, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotType, gotPath = r.Header.Get("Authorization"), r.Header.Get("Content-Type"), r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		if r.URL.RawQuery != "" {
			t.Errorf("query string %q: token and text must not travel in the URL", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"ok":true,"ts":"1700000000.000100","channel":"C1"}`))
	}))
	defer srv.Close()

	c := NewSlackClient(SlackConfig{APIBase: srv.URL})
	ts, err := c.PostMessage(t.Context(), "xoxb-token", "C1", "hi &lt;!here&gt;", "", uuid.Nil)
	if err != nil {
		t.Fatalf("PostMessage() = %v", err)
	}
	if ts != "1700000000.000100" {
		t.Fatalf("ts = %q", ts)
	}
	if gotPath != "/chat.postMessage" || gotAuth != "Bearer xoxb-token" || !strings.HasPrefix(gotType, "application/json") {
		t.Fatalf("request path=%q auth=%q type=%q", gotPath, gotAuth, gotType)
	}
	if gotBody["channel"] != "C1" || gotBody["text"] != "hi &lt;!here&gt;" {
		t.Fatalf("body = %v", gotBody)
	}
}

func TestPostMessageSlackRefusalIsTypedWithCodeOnly(t *testing.T) {
	cases := []struct{ name, body, wantCode string }{
		{"known code", `{"ok":false,"error":"channel_not_found"}`, "channel_not_found"},
		{"hostile code is dropped", `{"ok":false,"error":"xoxb-leaked-token here"}`, "unknown_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", "hi", "", uuid.Nil)
			var apiErr *SlackAPIError
			if !errors.As(err, &apiErr) || apiErr.Code != tc.wantCode {
				t.Fatalf("err = %v, want SlackAPIError code %q", err, tc.wantCode)
			}
			if strings.Contains(err.Error(), "xoxb") {
				t.Fatalf("error leaks the token: %v", err)
			}
		})
	}
}

func TestPostMessageRateLimitCarriesRetryAfter(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		retryAfter string
		body       string
		want       time.Duration
	}{
		{"429 with header", http.StatusTooManyRequests, "7", `{"ok":false,"error":"ratelimited"}`, 7 * time.Second},
		{"429 without header uses the default", http.StatusTooManyRequests, "", ``, defaultRetryAfter},
		{"429 with junk header uses the default", http.StatusTooManyRequests, "soon", ``, defaultRetryAfter},
		{"huge header is capped", http.StatusTooManyRequests, "999999", ``, maxRetryAfter},
		{"ratelimited in a 200 body", http.StatusOK, "3", `{"ok":false,"error":"ratelimited"}`, 3 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", "hi", "", uuid.Nil)
			var rl *RateLimitedError
			if !errors.As(err, &rl) || rl.RetryAfter != tc.want {
				t.Fatalf("err = %v, want RateLimitedError after %v", err, tc.want)
			}
		})
	}
}

func TestPostMessageOtherHTTPFailureIsPlainTransient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	_, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", "hi", "", uuid.Nil)
	var apiErr *SlackAPIError
	var rl *RateLimitedError
	if err == nil || errors.As(err, &apiErr) || errors.As(err, &rl) {
		t.Fatalf("err = %v, want a plain transient error", err)
	}
}
