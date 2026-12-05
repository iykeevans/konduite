package agentsessions_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/agentsessions"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

const goodToken = "good-token"

type page struct {
	Data []map[string]any `json:"data"`
	Meta struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"meta"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func (w world) router(caller *uuid.UUID) http.Handler {
	h := agentsessions.NewHandler(w.svc, func(_ context.Context, token string) (agentsessions.Runtime, error) {
		if token == goodToken {
			return w.rt, nil
		}
		return agentsessions.Runtime{}, errs.Unauthenticated("invalid runtime access token")
	})
	v1 := chi.NewRouter()
	h.Routes(v1)
	r := chi.NewRouter()
	h.RuntimeRoutes(r)
	r.Mount("/api/v1", http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if caller != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), user(*caller)))
		}
		v1.ServeHTTP(rw, req)
	}))
	return r
}

func get(t *testing.T, h http.Handler, target, token string) (*httptest.ResponseRecorder, page) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, strings.NewReader(""))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	h.ServeHTTP(rec, req)
	var p page
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("response is not JSON: %v (%q)", err, rec.Body)
	}
	return rec, p
}

func TestListAgentSessionsOverHTTP(t *testing.T) {
	w := newWorld(3)
	title := "fix the build"
	w.repo.sessions[0].Title = &title
	w.repo.sessions[0].ProviderSessionID = "prov-1"
	w.repo.sessions[0].Status = agentsessions.StatusActive
	base := "/api/v1/agents/" + w.agent.ID.String() + "/sessions"

	rec, p := get(t, w.router(&w.member), base, "")
	if rec.Code != http.StatusOK || len(p.Data) != 3 {
		t.Fatalf("status %d with %d rows (%s)", rec.Code, len(p.Data), rec.Body)
	}
	first := p.Data[0]
	if first["title"] != title || first["provider_session_id"] != "prov-1" || first["status"] != "active" ||
		first["agent_id"] != w.agent.ID.String() {
		t.Errorf("first row = %v", first)
	}
	for _, k := range []string{"id", "runtime_id", "project_id", "conversation_id", "started_at", "last_activity_at", "ended_at"} {
		if _, ok := first[k]; !ok {
			t.Errorf("row has no %q", k)
		}
	}

	rec, p = get(t, w.router(&w.member), base+"?limit=2", "")
	if rec.Code != http.StatusOK || len(p.Data) != 2 || p.Meta.NextCursor == "" || !p.Meta.HasMore {
		t.Fatalf("first page: status %d, %d rows, cursor %q", rec.Code, len(p.Data), p.Meta.NextCursor)
	}
	rec, p = get(t, w.router(&w.member), base+"?limit=2&cursor="+p.Meta.NextCursor, "")
	if rec.Code != http.StatusOK || w.repo.byAgentAfter == nil {
		t.Errorf("second page: status %d, position passed %v", rec.Code, w.repo.byAgentAfter)
	}
}

func TestListAgentSessionsHidesWhatTheCallerCannotSee(t *testing.T) {
	w := newWorld(1)
	base := "/api/v1/agents/" + w.agent.ID.String() + "/sessions"
	tests := []struct {
		name   string
		caller *uuid.UUID
		target string
		want   int
	}{
		{name: "other workspace", caller: &w.outsider, target: base, want: http.StatusNotFound},
		{name: "missing agent", caller: &w.member, target: "/api/v1/agents/" + uuid.NewString() + "/sessions", want: http.StatusNotFound},
		{name: "malformed id", caller: &w.member, target: "/api/v1/agents/nope/sessions", want: http.StatusNotFound},
		{name: "no principal", caller: nil, target: base, want: http.StatusUnauthorized},
		{name: "bad limit", caller: &w.member, target: base + "?limit=0", want: http.StatusUnprocessableEntity},
		{name: "bad cursor", caller: &w.member, target: base + "?cursor=!!!!", want: http.StatusUnprocessableEntity},
		{name: "cursor without a position", caller: &w.member, target: base + "?cursor=e30", want: http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, p := get(t, w.router(tt.caller), tt.target, "")
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tt.want, rec.Body)
			}
			if len(p.Data) != 0 {
				t.Error("an error response carried data")
			}
		})
	}
}

func TestListRuntimeSessionsOverHTTP(t *testing.T) {
	w := newWorld(2)
	w.repo.sessions[0].AgentProvider, w.repo.sessions[0].AgentName = "claude_code", "claude"

	rec, p := get(t, w.router(nil), "/v1/runtime/sessions", goodToken)
	if rec.Code != http.StatusOK || len(p.Data) != 2 {
		t.Fatalf("status %d with %d rows (%s)", rec.Code, len(p.Data), rec.Body)
	}
	if p.Data[0]["agent_provider"] != "claude_code" || p.Data[0]["agent_name"] != "claude" {
		t.Errorf("row = %v, want the agent's provider and name", p.Data[0])
	}

	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"no token", "", http.StatusUnauthorized},
		{"forged token", "forged", http.StatusUnauthorized},
		{"revoked token", "revoked", http.StatusUnauthorized},
	} {
		rec, _ := get(t, w.router(nil), "/v1/runtime/sessions", tc.token)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}
