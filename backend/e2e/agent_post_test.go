//go:build integration

package e2e_test

import (
	"net/http"
	"testing"

	"github.com/iykeevans/konduite/backend/internal/messages"
	"github.com/iykeevans/konduite/backend/internal/runtimeauth"
)

// An agent that is not in the conversation cannot see it, so it cannot post:
// the runtime route answers as it would for a missing conversation.
func TestAgentOutsideTheConversationCannotPost(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	outsider := s.registerConnected("runtime-c")
	conv := s.conversation(a.agent, b.agent)

	tok, err := s.rts.Exchange(within(t), outsider.RefreshCredential)
	if err != nil {
		t.Fatal(err)
	}
	code := s.call(tok.Token, http.MethodPost, s.srv.URL+"/v1/runtime/conversations/"+conv.String()+"/messages",
		map[string]any{"content": "hi", "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: "x", runtimeauth.AgentHeader: outsider.agent.String()}, nil)
	if code != http.StatusNotFound {
		t.Errorf("outside agent post = %d, want 404", code)
	}
	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1 AND sender_id = $2`, conv, outsider.agent); n != 0 {
		t.Errorf("outside agent stored %d messages, want 0", n)
	}
}

// A runtime token names one runtime. Presenting another runtime's agent id
// with it is the same 404 as an unknown agent: no probing across runtimes.
func TestRuntimeTokenCannotActAsAnotherRuntimesAgent(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	tok, err := s.rts.Exchange(within(t), a.RefreshCredential)
	if err != nil {
		t.Fatal(err)
	}
	code := s.call(tok.Token, http.MethodPost, s.srv.URL+"/v1/runtime/conversations/"+conv.String()+"/messages",
		map[string]any{"content": "spoof", "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: "spoof-1", runtimeauth.AgentHeader: b.agent.String()}, nil)
	if code != http.StatusNotFound {
		t.Errorf("runtime A posting as runtime B's agent = %d, want 404", code)
	}
}

// Revoking the runtime kills its access token at once, so the agent route
// answers 401 even though the token has not expired.
func TestRevokedRuntimeTokenCannotPost(t *testing.T) {
	s := newStack(t)
	a, b := s.registerConnected("runtime-a"), s.registerConnected("runtime-b")
	conv := s.conversation(a.agent, b.agent)

	tok, err := s.rts.Exchange(within(t), a.RefreshCredential)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.rts.Revoke(within(t), a.RefreshCredential); err != nil {
		t.Fatal(err)
	}
	code := s.call(tok.Token, http.MethodPost, s.srv.URL+"/v1/runtime/conversations/"+conv.String()+"/messages",
		map[string]any{"content": "late", "message_type": "text"},
		map[string]string{messages.IdempotencyKeyHeader: "late-1", runtimeauth.AgentHeader: a.agent.String()}, nil)
	if code != http.StatusUnauthorized {
		t.Errorf("revoked runtime's token = %d, want 401", code)
	}
	if n := s.countRows(`SELECT count(*) FROM messages WHERE conversation_id = $1 AND sender_id = $2`, conv, a.agent); n != 0 {
		t.Errorf("revoked runtime stored %d messages, want 0", n)
	}
}
