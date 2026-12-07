package runtimeauth_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/runtimeauth"
)

func TestUserMiddlewareActsAsTheRuntimeOwnerInItsWorkspace(t *testing.T) {
	ws, owner := uuid.New(), uuid.New()
	verify := fakeVerifier{
		"tok":          {RuntimeID: uuid.New(), WorkspaceID: ws, OwnerID: owner},
		"tok-no-owner": {RuntimeID: uuid.New(), WorkspaceID: ws},
		"tok-no-ws":    {RuntimeID: uuid.New(), OwnerID: owner},
	}.verify

	tests := []struct {
		name   string
		header string
		want   int
	}{
		{"valid token", "Bearer tok", http.StatusOK},
		{"no token", "", http.StatusUnauthorized},
		{"revoked runtime's token", "Bearer tok-revoked", http.StatusUnauthorized},
		{"token without an owner", "Bearer tok-no-owner", http.StatusUnauthorized},
		{"token without a workspace would be unscoped", "Bearer tok-no-ws", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got auth.Principal
			h := runtimeauth.UserMiddleware(verify)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, _ = auth.PrincipalFrom(r.Context())
			}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			// The owner comes from the token; a header must not pick the caller.
			req.Header.Set(runtimeauth.AgentHeader, uuid.NewString())
			rec := httptest.NewRecorder()

			h.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			var want auth.Principal
			if tt.want == http.StatusOK {
				want = auth.Principal{Kind: auth.KindUser, ID: owner, WorkspaceScope: ws}
			}
			if got != want {
				t.Errorf("principal = %+v, want %+v", got, want)
			}
		})
	}
}
