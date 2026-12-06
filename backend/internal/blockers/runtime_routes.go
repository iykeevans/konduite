package blockers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RuntimeRoutes mounts the routes an agent raises and resolves blockers
// through, with the same handlers as the user routes. They sit outside the
// Supabase middleware (api.Deps.PublicRoutes), so agent wraps them to mint the
// agent principal from the runtime's access token (runtimeauth.Middleware).
func (h *Handler) RuntimeRoutes(agent func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r = r.With(agent)
		r.With(h.idem.Handler).Post("/v1/runtime/projects/{projectID}/blockers", h.raise)
		r.Post("/v1/runtime/blockers/{blockerID}/resolve", h.resolve)
	}
}
