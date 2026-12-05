package decisions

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

const maxBodyBytes = 16 << 10

// Handler serves /api/v1/projects/{projectID}/decisions and
// /api/v1/decisions/{decisionID}.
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

// Routes mounts the decision routes. They must sit behind the Supabase auth
// middleware (api.Deps.Routes) and are registered by full path, never with
// r.Route, so they can share the /projects/{projectID} prefix with the
// projects package.
func (h *Handler) Routes(r chi.Router) {
	r.With(h.idem.Handler).Post("/projects/{projectID}/decisions", h.create)
	r.Get("/projects/{projectID}/decisions", h.list)
	r.Get("/decisions/{decisionID}", h.get)
	r.With(h.idem.Handler).Post("/decisions/{decisionID}/proposals", h.addProposal)
	r.Post("/decisions/{decisionID}/resolution", h.resolve)
}

type decisionResponse struct {
	ID                 uuid.UUID  `json:"id"`
	WorkspaceID        uuid.UUID  `json:"workspace_id"`
	ProjectID          uuid.UUID  `json:"project_id"`
	Title              string     `json:"title"`
	Description        string     `json:"description"`
	Status             Status     `json:"status"`
	Outcome            string     `json:"outcome"`
	AcceptedProposalID *uuid.UUID `json:"accepted_proposal_id"`
	CreatedBy          uuid.UUID  `json:"created_by"`
	ResolvedBy         *uuid.UUID `json:"resolved_by"`
	ResolvedAt         *time.Time `json:"resolved_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func toResponse(d Decision) decisionResponse { return decisionResponse(d) }

type proposalResponse struct {
	ID         uuid.UUID `json:"id"`
	DecisionID uuid.UUID `json:"decision_id"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	ProposedBy uuid.UUID `json:"proposed_by"`
	CreatedAt  time.Time `json:"created_at"`
}

func toProposalResponse(p Proposal) proposalResponse {
	return proposalResponse(p)
}

type historyResponse struct {
	Action    string         `json:"action"`
	ActorType string         `json:"actor_type"`
	ActorID   uuid.UUID      `json:"actor_id"`
	Details   map[string]any `json:"details"`
	CreatedAt time.Time      `json:"created_at"`
}

type detailResponse struct {
	decisionResponse
	Proposals []proposalResponse `json:"proposals"`
	History   []historyResponse  `json:"history"`
}

type createRequest struct {
	Title       string `json:"title"`
	Description string `json:"description"`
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
	d, err := h.svc.Create(r.Context(), p, projectID, CreateInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/decisions/"+d.ID.String())
	httpx.JSON(w, http.StatusCreated, toResponse(d))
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
	in := ListInput{Status: Status(r.URL.Query().Get("status")), Limit: page.Limit}
	var cur listCursor
	if err := page.DecodeCursor(&cur); err != nil {
		httpx.Error(w, r, errs.Invalid("invalid pagination parameters", map[string]string{"cursor": "is not a valid cursor"}))
		return
	}
	if cur.ID != uuid.Nil {
		in.After = &Cursor{CreatedAt: cur.CreatedAt, ID: cur.ID}
	}
	res, err := h.svc.List(r.Context(), p, projectID, in)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]decisionResponse, len(res.Items))
	for i, d := range res.Items {
		items[i] = toResponse(d)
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
	id, err := pathID(r, "decisionID", "decision not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	d, err := h.svc.Get(r.Context(), p, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	res := detailResponse{
		decisionResponse: toResponse(d.Decision),
		Proposals:        make([]proposalResponse, len(d.Proposals)),
		History:          make([]historyResponse, len(d.History)),
	}
	for i, pr := range d.Proposals {
		res.Proposals[i] = toProposalResponse(pr)
	}
	for i, e := range d.History {
		res.History[i] = historyResponse{
			Action: e.Action, ActorType: e.ActorType, ActorID: e.ActorID, Details: e.Details, CreatedAt: e.CreatedAt,
		}
	}
	httpx.JSON(w, http.StatusOK, res)
}

type proposalRequest struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

func (h *Handler) addProposal(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "decisionID", "decision not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req proposalRequest
	if err := decode(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	pr, err := h.svc.AddProposal(r.Context(), p, id, ProposalInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, toProposalResponse(pr))
}

type resolveRequest struct {
	Status     Status     `json:"status"`
	ProposalID *uuid.UUID `json:"proposal_id"`
	Outcome    string     `json:"outcome"`
}

func (h *Handler) resolve(w http.ResponseWriter, r *http.Request) {
	p, ok := principal(w, r)
	if !ok {
		return
	}
	id, err := pathID(r, "decisionID", "decision not found")
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	var req resolveRequest
	if err := decode(w, r, &req); err != nil {
		httpx.Error(w, r, err)
		return
	}
	d, err := h.svc.Resolve(r.Context(), p, id, ResolveInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(d))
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
