package projectagents

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

const maxBodyBytes = 16 << 10

// Handler serves /api/v1/projects/{projectID}/agents.
type Handler struct {
	svc *Service
}

// NewHandler returns a Handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the project agent routes behind the Supabase auth
// middleware, by full path so they can share /projects/{projectID} with the
// projects package.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/projects/{projectID}/agents", h.list)
	r.Put("/projects/{projectID}/agents/{agentID}", h.put)
	r.Delete("/projects/{projectID}/agents/{agentID}", h.revoke)
}

type grantResponse struct {
	AgentID     uuid.UUID `json:"agent_id"`
	ProjectID   uuid.UUID `json:"project_id"`
	RuntimeID   uuid.UUID `json:"runtime_id"`
	Provider    string    `json:"provider"`
	Name        string    `json:"name"`
	DisplayName *string   `json:"display_name"`
	Permissions []string  `json:"permissions"`
	GrantedBy   uuid.UUID `json:"granted_by"`
	GrantedAt   time.Time `json:"granted_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func toResponse(g Grant) grantResponse {
	out := grantResponse{
		AgentID: g.AgentID, ProjectID: g.ProjectID, RuntimeID: g.RuntimeID, Provider: g.Provider, Name: g.Name,
		Permissions: make([]string, len(g.Permissions)), GrantedBy: g.GrantedBy, GrantedAt: g.GrantedAt, UpdatedAt: g.UpdatedAt,
	}
	for i, p := range g.Permissions {
		out.Permissions[i] = string(p)
	}
	if g.DisplayName != "" {
		out.DisplayName = &g.DisplayName
	}
	return out
}

type cursor struct {
	GrantedAt time.Time `json:"granted_at"`
	AgentID   uuid.UUID `json:"agent_id"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, projectID, ok := principalAndProject(w, r)
	if !ok {
		return
	}
	page, err := httpx.ParsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var cur cursor
	if err := page.DecodeCursor(&cur); err != nil {
		httpx.Error(w, r, errs.Invalid("invalid pagination parameters", map[string]string{"cursor": "is not a valid cursor"}))
		return
	}
	res, err := h.svc.List(r.Context(), p, projectID, Cursor(cur), page.Limit)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]grantResponse, len(res.Items))
	for i, g := range res.Items {
		items[i] = toResponse(g)
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(cursor(*res.Next))
	}
	httpx.JSONPage(w, items, next)
}

type putRequest struct {
	Permissions []string `json:"permissions"`
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	p, projectID, ok := principalAndProject(w, r)
	if !ok {
		return
	}
	agentID, err := pathID(r, "agentID", "agent not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req putRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		httpx.Error(w, r, errs.Invalid("request body must be a JSON object", nil))
		return
	}
	g, created, err := h.svc.Put(r.Context(), p, projectID, agentID, req.Permissions)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.JSON(w, status, toResponse(g))
}

func (h *Handler) revoke(w http.ResponseWriter, r *http.Request) {
	p, projectID, ok := principalAndProject(w, r)
	if !ok {
		return
	}
	agentID, err := pathID(r, "agentID", "agent not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	if err := h.svc.Revoke(r.Context(), p, projectID, agentID); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func principalAndProject(w http.ResponseWriter, r *http.Request) (auth.Principal, uuid.UUID, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return auth.Principal{}, uuid.Nil, false
	}
	projectID, err := pathID(r, "projectID", "project not found")
	if err != nil {
		httpx.Error(w, r, err)
		return auth.Principal{}, uuid.Nil, false
	}
	return p, projectID, true
}

// A malformed id gets the same 404 as a missing or hidden one.
func pathID(r *http.Request, param, notFound string) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, param))
	if err != nil {
		return uuid.Nil, errs.NotFound(notFound)
	}
	return id, nil
}
