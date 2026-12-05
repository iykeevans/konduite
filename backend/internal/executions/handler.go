package executions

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
)

const (
	maxBodyBytes     = 4 << 10
	defaultEventPage = 50
	maxEventPage     = 200
)

// Handler serves /api/v1/executions.
type Handler struct {
	svc *Service
}

// NewHandler returns a Handler backed by svc.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Routes mounts the execution routes. They sit behind the Supabase auth
// middleware and are registered by full path, like the other domains.
func (h *Handler) Routes(r chi.Router) {
	r.Post("/executions", h.start)
	r.Get("/workspaces/{workspaceID}/executions", h.list)
	r.Get("/executions/{executionID}", h.get)
	r.Get("/executions/{executionID}/events", h.events)
	r.Post("/executions/{executionID}/cancel", h.cancel)
	r.Post("/executions/{executionID}/approve", h.approve)
	r.Post("/executions/{executionID}/deny", h.deny)
}

type startRequest struct {
	MessageID uuid.UUID `json:"message_id"`
	AgentID   uuid.UUID `json:"agent_id"`
}

type receiptResponse struct {
	Status         string     `json:"status"`
	AcknowledgedAt *time.Time `json:"acknowledged_at"`
}

type executionResponse struct {
	ID             uuid.UUID        `json:"id"`
	WorkspaceID    uuid.UUID        `json:"workspace_id"`
	ConversationID uuid.UUID        `json:"conversation_id"`
	MessageID      uuid.UUID        `json:"message_id"`
	AgentID        uuid.UUID        `json:"agent_id"`
	CorrelationID  uuid.UUID        `json:"correlation_id"`
	Status         Status           `json:"status"`
	RequestedBy    uuid.UUID        `json:"requested_by"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
	StartedAt      *time.Time       `json:"started_at"`
	FinishedAt     *time.Time       `json:"finished_at"`
	Receipt        *receiptResponse `json:"receipt"`
	FailureReason  *FailureReason   `json:"failure_reason"`
}

type eventResponse struct {
	Seq        int32          `json:"seq"`
	FromStatus *Status        `json:"from_status"`
	ToStatus   Status         `json:"to_status"`
	OccurredAt time.Time      `json:"occurred_at"`
	Reason     *FailureReason `json:"reason"`
}

type eventsResponse struct {
	Items        []eventResponse `json:"items"`
	NextAfterSeq *int32          `json:"next_after_seq"`
}

func toResponse(e Execution, receipt *Receipt) executionResponse {
	out := executionResponse{
		ID: e.ID, WorkspaceID: e.WorkspaceID, ConversationID: e.ConversationID,
		MessageID: e.MessageID, AgentID: e.AgentID, CorrelationID: e.CorrelationID,
		Status: e.Status, RequestedBy: e.RequestedBy, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt,
		StartedAt: e.StartedAt, FinishedAt: e.FinishedAt,
	}
	if e.Status == StatusFailed {
		out.FailureReason = e.FailureReason
	}
	if receipt != nil {
		out.Receipt = &receiptResponse{Status: receipt.Status, AcknowledgedAt: receipt.AcknowledgedAt}
	}
	return out
}

func (h *Handler) start(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	var req startRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		httpx.Error(w, r, errs.Invalid("request body must be a JSON object", nil))
		return
	}
	e, created, err := h.svc.Start(r.Context(), p, StartInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/executions/"+e.ID.String())
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.JSON(w, status, toResponse(e, nil))
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	workspaceID, err := uuid.Parse(chi.URLParam(r, "workspaceID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("workspace not found"))
		return
	}
	page, err := httpx.ParsePage(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	q := r.URL.Query()
	fields := map[string]string{}
	in := ListInput{WorkspaceID: workspaceID, Limit: page.Limit}
	if q.Has("project_id") {
		if id, err := uuid.Parse(q.Get("project_id")); err != nil {
			fields["project_id"] = "must be a UUID"
		} else {
			in.ProjectID = &id
		}
	}
	if q.Has("agent_id") {
		if id, err := uuid.Parse(q.Get("agent_id")); err != nil {
			fields["agent_id"] = "must be a UUID"
		} else {
			in.AgentID = &id
		}
	}
	if s := q.Get("status"); s != "" {
		if st := Status(s); knownStatus(st) {
			in.Status = &st
		} else {
			fields["status"] = "must be one of queued, awaiting_approval, running, succeeded, failed, cancelled"
		}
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
		httpx.Error(w, r, errs.Invalid("invalid execution query", fields))
		return
	}
	res, err := h.svc.List(r.Context(), p, in)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]executionResponse, 0, len(res.Items))
	for _, e := range res.Items {
		items = append(items, toResponse(e, nil))
	}
	var next string
	if res.Next != nil {
		next = httpx.EncodeCursor(res.Next)
	}
	httpx.JSONPage(w, items, next)
}

func knownStatus(s Status) bool {
	switch s {
	case StatusQueued, StatusAwaitingApproval, StatusRunning, StatusSucceeded, StatusFailed, StatusCancelled:
		return true
	}
	return false
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	e, receipt, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(e, receipt))
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	afterSeq, limit, err := eventParams(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	rows, err := h.svc.Events(r.Context(), p, id, afterSeq, limit+1)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	resp := eventsResponse{Items: []eventResponse{}}
	if len(rows) > limit {
		rows = rows[:limit]
		next := rows[limit-1].Seq
		resp.NextAfterSeq = &next
	}
	for _, row := range rows {
		resp.Items = append(resp.Items, eventResponse{Seq: row.Seq, FromStatus: row.From, ToStatus: row.To, OccurredAt: row.OccurredAt, Reason: row.Reason})
	}
	httpx.JSON(w, http.StatusOK, resp)
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	e, err := h.svc.Cancel(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(e, nil))
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.Approve)
}

func (h *Handler) deny(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.Deny)
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, decide func(context.Context, auth.Principal, uuid.UUID) (Execution, error)) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	e, err := decide(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(e, nil))
}

// eventParams reads after_seq (default 0) and limit (default 50, at most
// 200). A bad value is 422, the API's rule for query parameters.
func eventParams(r *http.Request) (int32, int, error) {
	fields := map[string]string{}
	var afterSeq int32
	if s := r.URL.Query().Get("after_seq"); s != "" {
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil || n < 0 {
			fields["after_seq"] = "must be a non-negative integer"
		} else {
			afterSeq = int32(n)
		}
	}
	limit := defaultEventPage
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxEventPage {
			fields["limit"] = "must be between 1 and 200"
		} else {
			limit = n
		}
	}
	if len(fields) > 0 {
		return 0, 0, errs.Invalid("invalid list parameters", fields)
	}
	return afterSeq, limit, nil
}

// pathID reads executionID. A malformed id gets the same 404 as a missing one.
func pathID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "executionID"))
	if err != nil {
		return uuid.Nil, errs.NotFound("execution not found")
	}
	return id, nil
}

func principal(w http.ResponseWriter, r *http.Request) (auth.Principal, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
	}
	return p, ok
}
