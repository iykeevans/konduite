package activity

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

// Handler serves /api/v1/projects/{projectID}/activity.
type Handler struct {
	svc *Service
}

// NewHandler returns a Handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the activity route behind the Supabase auth middleware, by
// full path so it can share /projects/{projectID} with other packages.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/projects/{projectID}/activity", h.list)
}

type actorResponse struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

type itemResponse struct {
	ID         uuid.UUID      `json:"id"`
	Kind       string         `json:"kind"`
	OccurredAt time.Time      `json:"occurred_at"`
	Actor      actorResponse  `json:"actor"`
	Resource   actorResponse  `json:"resource"`
	Details    map[string]any `json:"details"`
}

type cursor struct {
	OccurredAt time.Time `json:"occurred_at"`
	ID         uuid.UUID `json:"id"`
}

func toResponse(i Item) itemResponse {
	details := i.Details
	if details == nil {
		details = map[string]any{}
	}
	return itemResponse{
		ID: i.ID, Kind: i.Kind, OccurredAt: i.OccurredAt,
		Actor:    actorResponse{Type: i.ActorType, ID: i.ActorID},
		Resource: actorResponse{Type: i.ResourceType, ID: i.ResourceID},
		Details:  details,
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return
	}
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("project not found"))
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
	res, err := h.svc.List(r.Context(), p, projectID, Position(cur), page.Limit)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]itemResponse, len(res.Items))
	for i, it := range res.Items {
		items[i] = toResponse(it)
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(cursor(*res.Next))
	}
	httpx.JSONPage(w, items, next)
}
