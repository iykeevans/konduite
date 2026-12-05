package blockers

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
)

const maxBodyBytes = 64 << 10

// Handler serves /api/v1/projects/{projectID}/blockers and
// /api/v1/blockers/{blockerID}.
type Handler struct {
	svc  *Service
	idem *idempotency.Guard
}

// NewHandler returns a Handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// WithIdempotency makes the create routes honor an Idempotency-Key header.
func (h *Handler) WithIdempotency(g *idempotency.Guard) *Handler {
	h.idem = g
	return h
}

// Routes mounts the blocker routes. They must sit behind the Supabase auth
// middleware (api.Deps.Routes) and are registered by full path so they can
// share the /projects prefix with the projects package.
func (h *Handler) Routes(r chi.Router) {
	r.With(h.idem.Handler).Post("/projects/{projectID}/blockers", h.raise)
	r.Get("/projects/{projectID}/blockers", h.list)
	r.Get("/blockers/{blockerID}", h.get)
	r.Post("/blockers/{blockerID}/resolve", h.resolve)
}

type actorResponse struct {
	Type ActorKind `json:"type"`
	ID   uuid.UUID `json:"id"`
}

type blockerResponse struct {
	ID             uuid.UUID      `json:"id"`
	WorkspaceID    uuid.UUID      `json:"workspace_id"`
	ProjectID      uuid.UUID      `json:"project_id"`
	ConversationID *uuid.UUID     `json:"conversation_id"`
	Title          string         `json:"title"`
	Description    string         `json:"description"`
	Status         string         `json:"status"`
	RaisedBy       actorResponse  `json:"raised_by"`
	Resolution     string         `json:"resolution"`
	ResolvedBy     *actorResponse `json:"resolved_by"`
	ResolvedAt     *time.Time     `json:"resolved_at"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

func toResponse(b Blocker) blockerResponse {
	res := blockerResponse{
		ID: b.ID, WorkspaceID: b.WorkspaceID, ProjectID: b.ProjectID, ConversationID: b.ConversationID,
		Title: b.Title, Description: b.Description, Status: b.Status,
		RaisedBy:   actorResponse{Type: b.RaisedBy.Kind, ID: b.RaisedBy.ID},
		Resolution: b.Resolution, ResolvedAt: b.ResolvedAt, CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt,
	}
	if b.ResolvedBy != nil {
		res.ResolvedBy = &actorResponse{Type: b.ResolvedBy.Kind, ID: b.ResolvedBy.ID}
	}
	return res
}

type raiseRequest struct {
	Title          string  `json:"title"`
	Description    string  `json:"description"`
	ConversationID *string `json:"conversation_id"`
}

func (h *Handler) raise(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	projectID, err := pathID(r, "projectID", "project not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req raiseRequest
	if err := decode(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	in := RaiseInput{Title: req.Title, Description: req.Description}
	if req.ConversationID != nil {
		id, err := uuid.Parse(*req.ConversationID)
		if err != nil {
			httpx.Error(w, r, errs.Invalid("invalid blocker", map[string]string{"conversation_id": "must be a UUID"}))
			return
		}
		in.ConversationID = &id
	}
	b, err := h.svc.Raise(r.Context(), p, projectID, in)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/blockers/"+b.ID.String())
	httpx.JSON(w, http.StatusCreated, toResponse(b))
}

type listCursor struct {
	CreatedAt time.Time `json:"created_at"`
	ID        uuid.UUID `json:"id"`
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	projectID, err := pathID(r, "projectID", "project not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	page, err := httpx.ParsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	in := ListInput{Status: r.URL.Query().Get("status"), Limit: page.Limit}
	if page.Cursor != "" {
		var c listCursor
		if err := page.DecodeCursor(&c); err != nil || c.ID == uuid.Nil {
			httpx.Error(w, r, errs.Invalid("invalid pagination parameters", map[string]string{"cursor": "is not a valid cursor"}))
			return
		}
		in.After = &Cursor{CreatedAt: c.CreatedAt, ID: c.ID}
	}
	res, err := h.svc.List(r.Context(), p, projectID, in)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]blockerResponse, len(res.Items))
	for i, b := range res.Items {
		items[i] = toResponse(b)
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(listCursor{CreatedAt: res.Next.CreatedAt, ID: res.Next.ID})
	}
	httpx.JSONPage(w, items, next)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "blockerID", "blocker not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	b, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(b))
}

type resolveRequest struct {
	Resolution string `json:"resolution"`
}

func (h *Handler) resolve(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "blockerID", "blocker not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req resolveRequest
	if r.ContentLength != 0 {
		if err := decode(w, r, &req); err != nil {
			httpx.Error(w, r, err)
			return
		}
	}
	b, _, err := h.svc.Resolve(r.Context(), p, id, ResolveInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(b))
}

func principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
	}
	return p, ok
}

// A malformed id gets the same 404 as a resource the caller cannot see.
func pathID(r *http.Request, param, notFound string) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, param))
	if err != nil {
		return uuid.Nil, errs.NotFound(notFound)
	}
	return id, nil
}

func decode(w http.ResponseWriter, r *http.Request, dst any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(dst); err != nil {
		return errs.Invalid("request body must be a JSON object", nil)
	}
	return nil
}
