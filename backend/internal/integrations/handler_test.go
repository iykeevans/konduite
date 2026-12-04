package integrations_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/integrations"
)

const webBase = "https://app.example.com"

// router mounts the handler the way cmd/api does: Routes behind a stand-in
// for the Supabase middleware, CallbackRoutes with no authentication.
func router(f fixture, user *auth.Principal) http.Handler {
	h := integrations.NewHandler(f.svc, webBase)
	v1 := chi.NewRouter()
	h.Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *user))
		}
		v1.ServeHTTP(w, req)
	}))
	h.CallbackRoutes(r)
	return r
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	return rec
}

func connect(t *testing.T, f fixture) string {
	t.Helper()
	rec := do(t, router(f, &f.admin), http.MethodPost, "/api/v1/integrations/slack/connect", `{"workspace_id":"`+f.workspace.String()+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("connect status = %d, body %s", rec.Code, rec.Body)
	}
	var resp struct {
		Data struct {
			AuthorizeURL string `json:"authorize_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Data.AuthorizeURL
}

func TestConnectReturnsTheAuthorizeURLWithoutCaching(t *testing.T) {
	f := newFixture(t)
	rec := do(t, router(f, &f.admin), http.MethodPost, "/api/v1/integrations/slack/connect", `{"workspace_id":"`+f.workspace.String()+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if u := connect(t, f); !strings.Contains(u, "state=") {
		t.Errorf("authorize_url = %q", u)
	}
}

func TestConnectRejectsBadRequests(t *testing.T) {
	f := newFixture(t)
	dev := f.member("developer")
	tests := []struct {
		name string
		user *auth.Principal
		body string
		want int
	}{
		{"no principal", nil, `{"workspace_id":"` + f.workspace.String() + `"}`, http.StatusUnauthorized},
		{"not json", &f.admin, `nope`, http.StatusUnprocessableEntity},
		{"missing workspace", &f.admin, `{}`, http.StatusUnprocessableEntity},
		{"malformed workspace", &f.admin, `{"workspace_id":"x"}`, http.StatusUnprocessableEntity},
		{"unknown workspace", &f.admin, `{"workspace_id":"` + uuid.NewString() + `"}`, http.StatusNotFound},
		{"developer", &dev, `{"workspace_id":"` + f.workspace.String() + `"}`, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, router(f, tt.user), http.MethodPost, "/api/v1/integrations/slack/connect", tt.body)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d (body %s)", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

func TestCallbackInstallsAndRedirectsToTheWebApp(t *testing.T) {
	f := newFixture(t)
	state := stateOf(t, connect(t, f))

	rec := do(t, router(f, nil), http.MethodGet, "/integrations/slack/callback?code=abc&state="+state, "")

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	loc := rec.Header().Get("Location")
	if loc != webBase+"/settings/integrations?slack=connected" {
		t.Errorf("Location = %q", loc)
	}
	if strings.Contains(loc, state) || strings.Contains(loc, "abc") {
		t.Error("redirect carries the state or code")
	}
	if len(f.repo.stored) != 1 {
		t.Errorf("stored %d integrations, want 1", len(f.repo.stored))
	}
}

func TestCallbackIgnoresAnyTenantIDInTheURL(t *testing.T) {
	f := newFixture(t)
	state := stateOf(t, connect(t, f))
	other := uuid.NewString()

	rec := do(t, router(f, nil), http.MethodGet,
		"/integrations/slack/callback?code=abc&state="+state+"&workspace_id="+other+"&workspaceId="+other+"&team_id=T-evil", "")

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	for _, s := range f.repo.stored {
		if s.WorkspaceID != f.workspace || s.ExternalID != "T123" {
			t.Errorf("stored %+v, want the state's workspace and Slack's team", s.Integration)
		}
	}
}

func TestCallbackRejectsReplayedAndUnknownState(t *testing.T) {
	f := newFixture(t)
	state := stateOf(t, connect(t, f))
	h := router(f, nil)
	do(t, h, http.MethodGet, "/integrations/slack/callback?code=abc&state="+state, "")

	for name, target := range map[string]string{
		"replay":        "/integrations/slack/callback?code=abc&state=" + state,
		"unknown":       "/integrations/slack/callback?code=abc&state=zzz",
		"missing state": "/integrations/slack/callback?code=abc",
		"missing code":  "/integrations/slack/callback?state=" + state,
	} {
		t.Run(name, func(t *testing.T) {
			rec := do(t, h, http.MethodGet, target, "")
			if rec.Code != http.StatusUnprocessableEntity {
				t.Errorf("status = %d, want 422 (body %s)", rec.Code, rec.Body)
			}
		})
	}
	if len(f.repo.stored) != 1 {
		t.Errorf("stored %d integrations, want 1", len(f.repo.stored))
	}
}

func TestCallbackWhenTheUserDeniedTheAppSpendsTheStateAndRedirects(t *testing.T) {
	f := newFixture(t)
	state := stateOf(t, connect(t, f))
	h := router(f, nil)

	rec := do(t, h, http.MethodGet, "/integrations/slack/callback?error=access_denied&state="+state, "")

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != webBase+"/settings/integrations?slack=denied" {
		t.Errorf("status %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(f.repo.states) != 0 {
		t.Error("state still valid after a denial")
	}
	if len(f.slack.codes) != 0 {
		t.Error("Slack was called")
	}
}

func TestDisconnectReturns204AndThen404(t *testing.T) {
	f := newFixture(t)
	state := stateOf(t, connect(t, f))
	do(t, router(f, nil), http.MethodGet, "/integrations/slack/callback?code=abc&state="+state, "")
	var id uuid.UUID
	for k := range f.repo.stored {
		id = k
	}
	h := router(f, &f.admin)

	if rec := do(t, h, http.MethodDelete, "/api/v1/integrations/"+id.String(), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/integrations/"+id.String(), ""); rec.Code != http.StatusNotFound {
		t.Errorf("second delete status = %d, want 404", rec.Code)
	}
	if rec := do(t, h, http.MethodDelete, "/api/v1/integrations/not-a-uuid", ""); rec.Code != http.StatusNotFound {
		t.Errorf("malformed id status = %d, want 404", rec.Code)
	}
	if rec := do(t, router(f, nil), http.MethodDelete, "/api/v1/integrations/"+id.String(), ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated status = %d, want 401", rec.Code)
	}
}
