package tasks

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

// RuntimeRoutes mounts the routes an agent lists, creates and updates tasks
// through, with the same handlers as the user routes. They sit outside the
// Supabase middleware (api.Deps.PublicRoutes), so agent wraps them to mint the
// agent principal from the runtime's access token (runtimeauth.Middleware).
func (h *Handler) RuntimeRoutes(agent func(http.Handler) http.Handler) func(chi.Router) {
	return func(r chi.Router) {
		r = r.With(agent)
		r.With(h.idem.Handler).Post("/v1/runtime/projects/{projectID}/tasks", h.create)
		r.Get("/v1/runtime/projects/{projectID}/tasks", h.list)
		r.Patch("/v1/runtime/tasks/{taskID}", h.update)
	}
}
