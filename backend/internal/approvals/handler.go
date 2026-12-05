package approvals

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
)

const (
	maxBodyBytes     = 4 << 10
	defaultListLimit = 50
)

// Handler serves /api/v1/projects/{projectID}/approvals and
// /api/v1/approvals/{approvalID}.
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

// Routes mounts the user routes. They sit behind the Supabase auth middleware
// and are registered by full path, like the other domain packages.
func (h *Handler) Routes(r chi.Router) {
	r.With(h.idem.Handler).Post("/projects/{projectID}/approvals", h.create)
	r.Get("/projects/{projectID}/approvals", h.list)
	r.Get("/approvals/{approvalID}", h.get)
	r.Post("/approvals/{approvalID}/approve", h.approve)
	r.Post("/approvals/{approvalID}/deny", h.deny)
	r.Post("/approvals/{approvalID}/cancel", h.cancel)
}

type requestResponse struct {
	ID              uuid.UUID         `json:"id"`
	WorkspaceID     uuid.UUID         `json:"workspace_id"`
	ProjectID       uuid.UUID         `json:"project_id"`
	Kind            string            `json:"kind"`
	Status          Status            `json:"status"`
	Payload         map[string]string `json:"payload"`
	RequestedByType string            `json:"requested_by_type"`
	RequestedByID   uuid.UUID         `json:"requested_by_id"`
	DecidedBy       *uuid.UUID        `json:"decided_by"`
	DecidedAt       *time.Time        `json:"decided_at"`
	ExpiresAt       time.Time         `json:"expires_at"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// toResponse relies on requestResponse and Request having the same fields in
// the same order: the conversion ignores the json tags.
func toResponse(r Request) requestResponse { return requestResponse(r) }

type createRequest struct {
	Kind    string            `json:"kind"`
	Payload map[string]string `json:"payload"`
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	projectID, err := pathID(r, "projectID", "project not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req createRequest
	if err := decode(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	out, err := h.svc.Create(r.Context(), p, projectID, CreateInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/approvals/"+out.ID.String())
	httpx.JSON(w, http.StatusCreated, toResponse(out))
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
	limit := defaultListLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		// A value that does not parse is 0, which the service refuses with 422.
		limit, _ = strconv.Atoi(raw)
	}
	rows, err := h.svc.List(r.Context(), p, projectID, Status(r.URL.Query().Get("status")), limit)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]requestResponse, len(rows))
	for i, row := range rows {
		items[i] = toResponse(row)
	}
	httpx.JSON(w, http.StatusOK, items)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "approvalID", "approval request not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(out))
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.Approve)
}

func (h *Handler) deny(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.Deny)
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.Cancel)
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, act func(context.Context, auth.Principal, uuid.UUID) (Request, error)) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "approvalID", "approval request not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out, err := act(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(out))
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
