// Package runtimeauth lets an agent act through the runtime routes. The
// runtime's access token names the runtime and its workspace; the agent is
// named by AgentHeader and must belong to both. The principal is minted only
// here, so the message route never trusts an agent id from a body or from
// content.
package runtimeauth

import (
	"context"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
)

// AgentHeader names the agent a runtime request acts as.
const AgentHeader = "X-Agent-ID"

// Verifier checks a runtime access token and returns its claims.
// runtimes.Service.VerifyActive has this shape, so a revoked runtime is
// rejected at once.
type Verifier func(ctx context.Context, accessToken string) (runtimes.Claims, error)

// Agents reports whether an agent is of a runtime in a workspace.
type Agents interface {
	AgentBelongs(ctx context.Context, agentID, runtimeID, workspaceID uuid.UUID) (bool, error)
}

// MintAgent returns the agent principal for agentID when accessToken verifies
// and the agent belongs to the token's runtime and workspace. A bad or revoked
// token gets errs.Unauthenticated; an agent that is not the runtime's, or not
// in its workspace, gets errs.NotFound, so the caller cannot probe other
// runtimes' agents. A failed lookup is returned as is, never as an allow.
// Other code, such as an MCP server, reuses this to act as an agent.
func MintAgent(ctx context.Context, verify Verifier, agents Agents, accessToken string, agentID uuid.UUID) (auth.Principal, error) {
	claims, err := verify(ctx, accessToken)
	if err != nil {
		return auth.Principal{}, err
	}
	if agentID == uuid.Nil {
		return auth.Principal{}, errs.Invalid("invalid agent", map[string]string{AgentHeader: "must be an agent id"})
	}
	ok, err := agents.AgentBelongs(ctx, agentID, claims.RuntimeID, claims.WorkspaceID)
	if err != nil {
		return auth.Principal{}, fmt.Errorf("runtimeauth: look up agent: %w", err)
	}
	if !ok {
		return auth.Principal{}, errs.NotFound("agent not found")
	}
	return auth.Principal{Kind: auth.KindAgent, ID: agentID}, nil
}

// Middleware mints the agent principal for each request and stores it in the
// request context for auth.PrincipalFrom. It mounts on runtime routes, which
// sit outside the Supabase middleware.
func Middleware(verify Verifier, agents Agents) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := auth.BearerToken(r.Header.Get("Authorization"))
			if !ok {
				w.Header().Set("WWW-Authenticate", "Bearer")
				httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
				return
			}
			// An unparseable header leaves agentID nil, which MintAgent rejects
			// after the token is verified.
			agentID, _ := uuid.Parse(r.Header.Get(AgentHeader))
			p, err := MintAgent(r.Context(), verify, agents, token, agentID)
			if err != nil {
				httpx.Error(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), p)))
		})
	}
}
