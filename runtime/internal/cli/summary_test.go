package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

func TestSummaryPosterRepliesAsTheAgent(t *testing.T) {
	const (
		agent = "7a1d3a52-6c52-4f6e-9a54-4d3a1d7f3b11"
		conv  = "1c2d3a52-6c52-4f6e-9a54-4d3a1d7f3b11"
		msg   = "2d3e3a52-6c52-4f6e-9a54-4d3a1d7f3b11"
	)
	var path, gotAgent, gotKey, auth string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, gotAgent, gotKey, auth = r.URL.Path, r.Header.Get("X-Agent-ID"), r.Header.Get("Idempotency-Key"), r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
		_, _ = io.WriteString(w, `{"data":{}}`)
	}))
	t.Cleanup(srv.Close)

	post := summaryPoster(srv.URL, func(context.Context) (string, error) { return "tok", nil }, srv.Client())
	in := adapters.AgentInput{AgentID: agent, ConversationID: conv, MessageID: msg}
	if err := post(t.Context(), in, "Succeeded.", "k1"); err != nil {
		t.Fatal(err)
	}
	if path != "/v1/runtime/conversations/"+conv+"/messages" || gotAgent != agent || gotKey != "k1" || auth != "Bearer tok" {
		t.Fatalf("path %s agent %s key %s auth %s", path, gotAgent, gotKey, auth)
	}
	if body["content"] != "Succeeded." || body["parent_id"] != msg {
		t.Fatalf("body %v", body)
	}
}
