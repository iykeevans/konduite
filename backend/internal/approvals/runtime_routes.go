package approvals

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RuntimeRoutes mounts the routes an agent asks for approvals and reads them
// through, with the same handlers as the user routes. They sit outside the
// Supabase middleware (api.Deps.PublicRoutes); agent mints the agent principal
// from the runtime's access token (runtimeauth.Middleware). An agent may only
// approve what it can see, and only owners and admins decide, so an agent
// never decides.
func (h *Handler) RuntimeRoutes(agent func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r = r.With(agent)
		r.With(h.idem.Handler).Post("/v1/runtime/projects/{projectID}/approvals", h.create)
		r.Get("/v1/runtime/approvals/{approvalID}", h.get)
	}
}
