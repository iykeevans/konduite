package agentsessions

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

// RuntimeVerifier checks a runtime access token and returns the runtime it
// was issued to.
type RuntimeVerifier func(ctx context.Context, token string) (Runtime, error)

// Handler serves /api/v1/agents/{agentID}/sessions and the runtime's own
// /v1/runtime/sessions.
type Handler struct {
	svc    *Service
	verify RuntimeVerifier
}

// NewHandler returns a Handler backed by svc that checks runtime access
// tokens with verify.
func NewHandler(svc *Service, verify RuntimeVerifier) *Handler {
	return &Handler{svc: svc, verify: verify}
}

// Routes mounts the user-facing route. It must sit behind the Supabase auth
// middleware (api.Deps.Routes).
func (h *Handler) Routes(r chi.Router) {
	r.Get("/agents/{agentID}/sessions", h.listForAgent)
}

// RuntimeRoutes mounts the route a runtime calls with its own access token. It
// must not sit behind the Supabase auth middleware (api.Deps.PublicRoutes).
func (h *Handler) RuntimeRoutes(r chi.Router) {
	r.Get("/v1/runtime/sessions", h.listForRuntime)
}

type sessionResponse struct {
	ID                uuid.UUID  `json:"id"`
	AgentID           uuid.UUID  `json:"agent_id"`
	RuntimeID         uuid.UUID  `json:"runtime_id"`
	ProviderSessionID string     `json:"provider_session_id"`
	Status            Status     `json:"status"`
	Title             *string    `json:"title"`
	ProjectID         *uuid.UUID `json:"project_id"`
	ConversationID    *uuid.UUID `json:"conversation_id"`
	StartedAt         time.Time  `json:"started_at"`
	LastActivityAt    time.Time  `json:"last_activity_at"`
	EndedAt           *time.Time `json:"ended_at"`
}

type runtimeSessionResponse struct {
	sessionResponse
	AgentProvider string `json:"agent_provider"`
	AgentName     string `json:"agent_name"`
}

func toResponse(s Session) sessionResponse {
	return sessionResponse{
		ID: s.ID, AgentID: s.AgentID, RuntimeID: s.RuntimeID, ProviderSessionID: s.ProviderSessionID, Status: s.Status,
		Title: s.Title, ProjectID: s.ProjectID, ConversationID: s.ConversationID,
		StartedAt: s.StartedAt, LastActivityAt: s.LastActivityAt, EndedAt: s.EndedAt,
	}
}

func (h *Handler) listForAgent(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	agentID, err := uuid.Parse(chi.URLParam(r, "agentID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("agent not found"))
		return
	}
	limit, after, err := parsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	res, err := h.svc.ListForAgent(r.Context(), p, agentID, limit, after)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]sessionResponse, len(res.Items))
	for i, s := range res.Items {
		out[i] = toResponse(s)
	}
	httpx.JSONPage(w, out, nextCursor(res))
}

func (h *Handler) listForRuntime(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		httpx.Error(w, r, errs.Unauthenticated("missing runtime access token"))
		return
	}
	rt, err := h.verify(r.Context(), token)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	limit, after, err := parsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	res, err := h.svc.ListForRuntime(r.Context(), rt, limit, after)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]runtimeSessionResponse, len(res.Items))
	for i, s := range res.Items {
		out[i] = runtimeSessionResponse{sessionResponse: toResponse(s), AgentProvider: s.AgentProvider, AgentName: s.AgentName}
	}
	httpx.JSONPage(w, out, nextCursor(res))
}

func parsePage(r *http.Request) (int, *Position, error) {
	page, err := httpx.ParsePage(r)
	if err != nil {
		return 0, nil, err
	}
	if page.Cursor == "" {
		return page.Limit, nil, nil
	}
	var pos Position
	if err := page.DecodeCursor(&pos); err != nil || pos.ID == uuid.Nil || pos.ActivityAt.IsZero() {
		return 0, nil, errs.Invalid("invalid pagination parameters", map[string]string{"cursor": "is not a valid cursor"})
	}
	return page.Limit, &pos, nil
}

func nextCursor(p Page) string {
	if p.Next == nil {
		return ""
	}
	return httpx.EncodeCursor(p.Next)
}
