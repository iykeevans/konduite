package messages_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/messages"
)

// The runtime route posts with the same handler and idempotency rules as the
// user route, and reports the agent as the sender.
func TestRuntimeRoutePostsAsTheAgentWithIdempotency(t *testing.T) {
	f := newAgentFixture(t)
	r := chi.NewRouter()
	messages.NewHandler(f.svc).RuntimeRoutes(injectPrincipal(f.agent))(r)

	post := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
			"/v1/runtime/conversations/"+f.open.String()+"/messages", strings.NewReader(`{"content":"echo: hi"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(messages.IdempotencyKeyHeader, key)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	first := post("echo-1")
	if first.Code != http.StatusCreated {
		t.Fatalf("first post = %d, want 201: %s", first.Code, first.Body)
	}
	if !strings.Contains(first.Body.String(), `"type":"agent"`) {
		t.Errorf("body = %s, want the agent as sender", first.Body)
	}
	if again := post("echo-1"); again.Code != http.StatusOK {
		t.Errorf("retry = %d, want 200 with the original", again.Code)
	}
}

// An agent reads a conversation it participates in, and gets the same 404 as
// for a missing conversation when it is not a participant.
func TestRuntimeRouteReadsOnlyConversationsTheAgentIsIn(t *testing.T) {
	f := newAgentFixture(t)
	read := func(p auth.Principal, conv string) *httptest.ResponseRecorder {
		r := chi.NewRouter()
		messages.NewHandler(f.svc).RuntimeRoutes(injectPrincipal(p))(r)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/runtime/conversations/"+conv+"/messages", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	if rec := read(f.agent, f.open.String()); rec.Code != http.StatusOK {
		t.Errorf("participant read = %d, want 200: %s", rec.Code, rec.Body)
	}
	if rec := read(f.outside, f.open.String()); rec.Code != http.StatusNotFound {
		t.Errorf("non-participant read = %d, want 404", rec.Code)
	}
}

// Without a principal from the agent middleware the route never reaches the
// handler.
func TestRuntimeRouteWithoutAnAgentIsUnauthenticated(t *testing.T) {
	f := newAgentFixture(t)
	r := chi.NewRouter()
	messages.NewHandler(f.svc).RuntimeRoutes(func(next http.Handler) http.Handler { return next })(r)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/v1/runtime/conversations/"+f.open.String()+"/messages", strings.NewReader(`{"content":"hi"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
	if len(f.repo.postings) != 0 {
		t.Errorf("stored %d messages without a principal", len(f.repo.postings))
	}
}

func injectPrincipal(p auth.Principal) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
		})
	}
}
