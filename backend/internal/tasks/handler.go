package tasks

import (
	"bytes"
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

const maxBodyBytes = 16 << 10

// Handler serves /api/v1/projects/{projectID}/tasks and
// /api/v1/tasks/{taskID}.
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

// Routes mounts the task routes. They must sit behind the Supabase auth
// middleware (api.Deps.Routes) and are registered by full path, never with
// r.Route, so they can share the /projects/{projectID} prefix with the
// projects package.
func (h *Handler) Routes(r chi.Router) {
	r.With(h.idem.Handler).Post("/projects/{projectID}/tasks", h.create)
	r.Get("/projects/{projectID}/tasks", h.list)
	r.Get("/tasks/{taskID}", h.get)
	r.Patch("/tasks/{taskID}", h.update)
}

type taskResponse struct {
	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	ProjectID      uuid.UUID  `json:"project_id"`
	ConversationID *uuid.UUID `json:"conversation_id"`
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Status         string     `json:"status"`
	Assignee       *assignee  `json:"assignee"`
	CreatedBy      uuid.UUID  `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type assignee struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

func (a *assignee) domain() *Assignee {
	if a == nil {
		return nil
	}
	return &Assignee{Type: a.Type, ID: a.ID}
}

func toResponse(t Task) taskResponse {
	r := taskResponse{
		ID: t.ID, WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID, ConversationID: t.ConversationID,
		Title: t.Title, Description: t.Description, Status: t.Status, CreatedBy: t.CreatedBy,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	if t.Assignee != nil {
		r.Assignee = &assignee{Type: t.Assignee.Type, ID: t.Assignee.ID}
	}
	return r
}

type createRequest struct {
	Title          string     `json:"title"`
	Description    string     `json:"description"`
	Status         string     `json:"status"`
	ConversationID *uuid.UUID `json:"conversation_id"`
	Assignee       *assignee  `json:"assignee"`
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
	task, err := h.svc.Create(r.Context(), p, projectID, CreateInput{
		Title: req.Title, Description: req.Description, Status: req.Status,
		ConversationID: req.ConversationID, Assignee: req.Assignee.domain(),
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/tasks/"+task.ID.String())
	httpx.JSON(w, http.StatusCreated, toResponse(task))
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
	in := ListInput{Limit: page.Limit, Status: r.URL.Query().Get("status")}
	if raw := r.URL.Query().Get("conversation_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			httpx.Error(w, r, errs.Invalid("invalid list parameters", map[string]string{"conversation_id": "must be a UUID"}))
			return
		}
		in.ConversationID = &id
	}
	var cur Cursor
	if err := page.DecodeCursor(&cur); err != nil {
		httpx.Error(w, r, errs.Invalid("invalid pagination parameters", map[string]string{"cursor": "is not a valid cursor"}))
		return
	}
	if page.Cursor != "" {
		in.After = &cur
	}
	res, err := h.svc.List(r.Context(), p, projectID, in)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]taskResponse, len(res.Items))
	for i, t := range res.Items {
		items[i] = toResponse(t)
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(res.Next)
	}
	httpx.JSONPage(w, items, next)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "taskID", "task not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	task, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(task))
}

type updateRequest struct {
	Title          *string          `json:"title"`
	Description    *string          `json:"description"`
	Status         *string          `json:"status"`
	ConversationID optionalUUID     `json:"conversation_id"`
	Assignee       optionalAssignee `json:"assignee"`
}

// optionalUUID tells an absent field from an explicit null, which
// encoding/json does for a pointer only by collapsing both to nil.
type optionalUUID OptionalUUID

func (o *optionalUUID) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.ID = nil
		return nil
	}
	var id uuid.UUID
	if err := json.Unmarshal(b, &id); err != nil {
		return err
	}
	o.ID = &id
	return nil
}

type optionalAssignee struct {
	set bool
	val *assignee
}

func (o *optionalAssignee) UnmarshalJSON(b []byte) error {
	o.set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.val = nil
		return nil
	}
	return json.Unmarshal(b, &o.val)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "taskID", "task not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req updateRequest
	if err := decode(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	task, err := h.svc.Update(r.Context(), p, id, UpdateInput{
		Title: req.Title, Description: req.Description, Status: req.Status,
		ConversationID: OptionalUUID(req.ConversationID),
		Assignee:       OptionalAssignee{Set: req.Assignee.set, Value: req.Assignee.val.domain()},
	})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(task))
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
