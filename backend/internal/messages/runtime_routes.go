package messages

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RuntimeRoutes mounts the route an agent posts through, with the same
// handler as the user route. It sits outside the Supabase middleware
// (api.Deps.PublicRoutes), so agent wraps it to mint the agent principal from
// the runtime's access token (runtimeauth.Middleware).
func (h *Handler) RuntimeRoutes(agent func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r.With(agent).Post("/v1/runtime/conversations/{id}/messages", h.post)
	}
}
