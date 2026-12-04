package notifications

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

const maxBodyBytes = 4 << 10

// Handler serves /api/v1/notifications.
type Handler struct {
	svc *Service
}

// NewHandler returns a Handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the notification routes. They must sit behind the Supabase
// auth middleware (api.Deps.Routes).
func (h *Handler) Routes(r chi.Router) {
	r.Get("/notifications", h.list)
	r.Post("/notifications/read-all", h.markAllRead)
	r.Post("/notifications/{id}/read", h.markRead)
}

type notificationResponse struct {
	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	Kind         string     `json:"kind"`
	EventType    string     `json:"event_type"`
	ResourceType string     `json:"resource_type"`
	ResourceID   uuid.UUID  `json:"resource_id"`
	CreatedAt    time.Time  `json:"created_at"`
	ReadAt       *time.Time `json:"read_at"`
}

func toResponse(n Notification) notificationResponse {
	return notificationResponse{
		ID: n.ID, WorkspaceID: n.WorkspaceID, Kind: n.Kind, EventType: n.EventType,
		ResourceType: n.ResourceType, ResourceID: n.ResourceID, CreatedAt: n.CreatedAt, ReadAt: n.ReadAt,
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	page, err := httpx.ParsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	q := r.URL.Query()
	fields := map[string]string{}
	in := ListInput{WorkspaceID: parseUUID(q.Get("workspace_id"), "workspace_id", fields), Limit: page.Limit}
	if raw := q.Get("unread"); raw != "" {
		unread, err := strconv.ParseBool(raw)
		if err != nil {
			fields["unread"] = "must be true or false"
		}
		in.UnreadOnly = unread
	}
	if page.Cursor != "" {
		var pos Position
		if err := page.DecodeCursor(&pos); err != nil || pos.ID == uuid.Nil || pos.CreatedAt.IsZero() {
			fields["cursor"] = "is not a valid cursor"
		} else {
			in.After = &pos
		}
	}
	if len(fields) > 0 {
		httpx.Error(w, r, errs.Invalid("invalid notification query", fields))
		return
	}
	res, err := h.svc.List(r.Context(), p, in)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]notificationResponse, 0, len(res.Items))
	for _, n := range res.Items {
		items = append(items, toResponse(n))
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(res.Next)
	}
	httpx.JSONPage(w, items, next)
}

func (h *Handler) markRead(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("notification not found"))
		return
	}
	n, err := h.svc.MarkRead(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(n))
}

func (h *Handler) markAllRead(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var req struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		httpx.Error(w, r, errs.Invalid("request body must be a JSON object", nil))
		return
	}
	fields := map[string]string{}
	workspaceID := parseUUID(req.WorkspaceID, "workspace_id", fields)
	if len(fields) > 0 {
		httpx.Error(w, r, errs.Invalid("invalid request", fields))
		return
	}
	marked, err := h.svc.MarkAllRead(r.Context(), p, workspaceID)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]int64{"marked": marked})
}

func principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
	}
	return p, ok
}

// parseUUID leaves an empty value as uuid.Nil so the service reports it as
// required, and records a malformed one in fields.
func parseUUID(s, field string, fields map[string]string) uuid.UUID {
	if s == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		fields[field] = "must be a UUID"
	}
	return id
}
