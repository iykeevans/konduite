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
)

func TestPostMessageSendsBearerTokenAndJSONBody(t *testing.T) {
	var gotAuth, gotType, gotPath string
	var gotBody map[string]string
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
	ts, err := c.PostMessage(t.Context(), "xoxb-token", "C1", "hi &lt;!here&gt;", "")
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
			_, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", "hi", "")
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
			_, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", "hi", "")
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
	_, err := NewSlackClient(SlackConfig{APIBase: srv.URL}).PostMessage(t.Context(), "xoxb-token", "C1", "hi", "")
	var apiErr *SlackAPIError
	var rl *RateLimitedError
	if err == nil || errors.As(err, &apiErr) || errors.As(err, &rl) {
		t.Fatalf("err = %v, want a plain transient error", err)
	}
}
