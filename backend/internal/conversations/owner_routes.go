package conversations

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// OwnerRoutes mounts the read routes for a runtime acting as its owner. They
// sit outside the Supabase middleware (api.Deps.PublicRoutes), so owner wraps
// them to mint the principal.
func (h *Handler) OwnerRoutes(owner func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r = r.With(owner)
		r.Get("/v1/runtime/me/conversations", h.list)
		r.Get("/v1/runtime/me/conversations/{id}", h.get)
	}
}
