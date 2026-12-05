package integrations

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

const maxBodyBytes = 4 << 10

// Handler serves the integration routes.
type Handler struct {
	svc     *Service
	webBase string
}

// NewHandler returns a Handler. webBase is the web app's base URL, where the
// browser lands after the Slack callback.
func NewHandler(svc *Service, webBase string) *Handler {
	return &Handler{svc: svc, webBase: strings.TrimRight(webBase, "/")}
}

// Routes mounts the routes that need a signed-in user. They sit behind the
// Supabase auth middleware (api.Deps.Routes).
func (h *Handler) Routes(r chi.Router) {
	r.Get("/integrations", h.list)
	r.Post("/integrations/slack/connect", h.connect)
	r.Delete("/integrations/{integrationID}", h.disconnect)
	h.mappingRoutes(r)
}

// CallbackRoutes mounts the Slack redirect target at the root, outside the
// auth middleware: Slack sends the browser here with no session. The
// one-time state in the query is what authenticates the request.
func (h *Handler) CallbackRoutes(r chi.Router) {
	r.Get("/integrations/slack/callback", h.callback)
}

// integrationJSON is one installed integration with its health. Times that
// have not happened are null. The token and the provider's team id are not
// included.
type integrationJSON struct {
	ID            uuid.UUID  `json:"id"`
	Provider      string     `json:"provider"`
	ExternalName  string     `json:"external_name"`
	Status        Status     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	RevokedAt     *time.Time `json:"revoked_at"`
	LastEventAt   *time.Time `json:"last_event_at"`
	LastErrorAt   *time.Time `json:"last_error_at"`
	LastErrorCode *string    `json:"last_error_code"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	workspaceID, err := uuid.Parse(r.URL.Query().Get("workspace_id"))
	if err != nil {
		httpx.Error(w, r, errs.Invalid("invalid workspace", map[string]string{"workspace_id": "must be a workspace id"}))
		return
	}
	items, err := h.svc.ListHealth(r.Context(), p, workspaceID)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]integrationJSON, 0, len(items))
	for _, it := range items {
		j := integrationJSON{
			ID: it.ID, Provider: it.Provider, ExternalName: it.ExternalName, Status: it.Health.Status(),
			CreatedAt: it.CreatedAt, RevokedAt: it.Health.RevokedAt, LastEventAt: it.Health.LastEventAt,
			LastErrorAt: it.Health.LastErrorAt,
		}
		if it.Health.LastErrorCode != "" {
			code := it.Health.LastErrorCode
			j.LastErrorCode = &code
		}
		out = append(out, j)
	}
	httpx.JSONPage(w, out, "")
}

type connectRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

func (h *Handler) connect(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	var req connectRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		httpx.Error(w, r, errs.Invalid("request body must be a JSON object", nil))
		return
	}
	workspaceID, err := uuid.Parse(req.WorkspaceID)
	if err != nil {
		httpx.Error(w, r, errs.Invalid("invalid workspace", map[string]string{"workspace_id": "must be a workspace id"}))
		return
	}
	u, err := h.svc.Connect(r.Context(), p, workspaceID)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, http.StatusOK, map[string]string{"authorize_url": u})
}

func (h *Handler) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("error") != "" {
		// The user declined on Slack's page. Spend the state so it can't be replayed.
		_ = h.svc.Cancel(r.Context(), q.Get("state"))
		h.redirect(w, r, "denied")
		return
	}
	if _, err := h.svc.Complete(r.Context(), q.Get("code"), q.Get("state")); err != nil {
		httpx.Error(w, r, err)
		return
	}
	h.redirect(w, r, "connected")
}

func (h *Handler) redirect(w http.ResponseWriter, r *http.Request, result string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, h.webBase+"/settings/integrations?slack="+result, http.StatusSeeOther)
}

func (h *Handler) disconnect(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "integrationID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("integration not found"))
		return
	}
	if err := h.svc.Disconnect(r.Context(), p, id); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
