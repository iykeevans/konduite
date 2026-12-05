package messages

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RuntimeRoutes mounts the routes an agent posts and reads messages through,
// with the same handlers as the user routes. They sit outside the Supabase
// middleware (api.Deps.PublicRoutes), so agent wraps them to mint the agent
// principal from the runtime's access token (runtimeauth.Middleware).
func (h *Handler) RuntimeRoutes(agent func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r = r.With(agent)
		r.Post("/v1/runtime/conversations/{id}/messages", h.post)
		r.Get("/v1/runtime/conversations/{id}/messages", h.list)
	}
}
