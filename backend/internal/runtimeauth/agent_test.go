package runtimeauth_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/runtimeauth"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
)

// fakeVerifier maps an access token to the claims it verifies to. A token not
// in the map is a bad or revoked token, which fails the way runtimes does.
type fakeVerifier map[string]runtimes.Claims

func (f fakeVerifier) verify(_ context.Context, token string) (runtimes.Claims, error) {
	c, ok := f[token]
	if !ok {
		return runtimes.Claims{}, errs.Unauthenticated("invalid runtime access token")
	}
	return c, nil
}

// fakeAgents holds (agent, runtime, workspace) rows.
type fakeAgents map[[3]uuid.UUID]bool

func (f fakeAgents) AgentBelongs(_ context.Context, agent, runtime, ws uuid.UUID) (bool, error) {
	return f[[3]uuid.UUID{agent, runtime, ws}], nil
}

func TestMintAgentOnlyFromATokenForTheAgentsRuntimeAndWorkspace(t *testing.T) {
	ws, otherWS := uuid.New(), uuid.New()
	rt, otherRT := uuid.New(), uuid.New()
	agent := uuid.New()
	verifier := fakeVerifier{
		"tok-rt":       {RuntimeID: rt, WorkspaceID: ws},
		"tok-other-rt": {RuntimeID: otherRT, WorkspaceID: ws},
		"tok-other-ws": {RuntimeID: rt, WorkspaceID: otherWS},
	}
	agents := fakeAgents{{agent, rt, ws}: true}
	verify := verifier.verify

	tests := []struct {
		name  string
		token string
		agent uuid.UUID
		want  errs.Kind
	}{
		{"agent of the token's runtime and workspace", "tok-rt", agent, ""},
		{"agent of another runtime", "tok-other-rt", agent, errs.KindNotFound},
		{"agent of another workspace", "tok-other-ws", agent, errs.KindNotFound},
		{"unknown agent", "tok-rt", uuid.New(), errs.KindNotFound},
		{"missing agent id", "tok-rt", uuid.Nil, errs.KindInvalid},
		{"bad token", "tok-bogus", agent, errs.KindUnauthenticated},
		{"revoked runtime's token", "tok-revoked", agent, errs.KindUnauthenticated},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := runtimeauth.MintAgent(t.Context(), verify, agents, tt.token, tt.agent)
			if kind := kindOf(err); kind != tt.want || (tt.want == "" && err != nil) {
				t.Fatalf("err = %v, want kind %q", err, tt.want)
			}
			if tt.want == "" && (p.Kind != auth.KindAgent || p.ID != tt.agent) {
				t.Errorf("principal = %+v, want an agent principal with the agent's id", p)
			}
		})
	}
}

// A failed lookup is a plain error (a 500), never a rejection or an allow.
func TestMintAgentFailedLookupIsNotAnAllow(t *testing.T) {
	boom := errors.New("db down")
	verify := fakeVerifier{"tok": {RuntimeID: uuid.New(), WorkspaceID: uuid.New()}}.verify
	failing := failingAgents{boom}

	_, err := runtimeauth.MintAgent(t.Context(), verify, failing, "tok", uuid.New())

	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the lookup error", err)
	}
	if kindOf(err) != "" {
		t.Errorf("err kind = %q, want a plain 500", kindOf(err))
	}
}

type failingAgents struct{ err error }

func (f failingAgents) AgentBelongs(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (bool, error) {
	return false, f.err
}

func TestMiddlewareStoresTheAgentPrincipalOrRejects(t *testing.T) {
	rt, ws, agent := uuid.New(), uuid.New(), uuid.New()
	verify := fakeVerifier{"tok": {RuntimeID: rt, WorkspaceID: ws}}.verify
	agents := fakeAgents{{agent, rt, ws}: true}
	var got auth.Principal
	h := runtimeauth.Middleware(verify, agents)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFrom(r.Context())
		got = p
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name   string
		auth   string
		agent  string
		status int
	}{
		{"valid token and agent", "Bearer tok", agent.String(), http.StatusNoContent},
		{"no bearer token", "", agent.String(), http.StatusUnauthorized},
		{"unknown agent", "Bearer tok", uuid.NewString(), http.StatusNotFound},
		{"agent header not a uuid", "Bearer tok", "not-a-uuid", http.StatusUnprocessableEntity},
		{"agent header missing", "Bearer tok", "", http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got = auth.Principal{}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/runtime/x", nil)
			if tt.auth != "" {
				req.Header.Set("Authorization", tt.auth)
			}
			if tt.agent != "" {
				req.Header.Set(runtimeauth.AgentHeader, tt.agent)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if tt.status == http.StatusNoContent && (got.Kind != auth.KindAgent || got.ID != agent) {
				t.Errorf("principal = %+v, want the agent", got)
			}
		})
	}
}

func kindOf(err error) errs.Kind {
	if e, ok := errs.As(err); ok {
		return e.Kind
	}
	return ""
}
