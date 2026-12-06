package decisions

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RuntimeRoutes mounts the routes an agent opens, proposes and resolves
// decisions through, with the same handlers as the user routes. They sit
// outside the Supabase middleware (api.Deps.PublicRoutes), so agent wraps them
// to mint the agent principal from the runtime's access token
// (runtimeauth.Middleware).
func (h *Handler) RuntimeRoutes(agent func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r = r.With(agent)
		r.With(h.idem.Handler).Post("/v1/runtime/projects/{projectID}/decisions", h.create)
		r.With(h.idem.Handler).Post("/v1/runtime/decisions/{decisionID}/proposals", h.addProposal)
		r.Post("/v1/runtime/decisions/{decisionID}/resolution", h.resolve)
	}
}
