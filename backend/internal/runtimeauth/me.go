package runtimeauth

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

// MeRoutes mounts GET /v1/runtime/me, which tells a client who it acts as.
// owner is UserMiddleware.
func MeRoutes(owner func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r.With(owner).Get("/v1/runtime/me", func(w http.ResponseWriter, r *http.Request) {
			p, ok := auth.PrincipalFrom(r.Context())
			if !ok {
				httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
				return
			}
			httpx.JSON(w, http.StatusOK, map[string]any{"user_id": p.ID, "workspace_id": p.WorkspaceScope})
		})
	}
}
