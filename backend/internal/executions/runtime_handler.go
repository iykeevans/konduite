package executions

import (
	"context"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

// maxRuntimeAwaiting caps one page of GET /v1/runtime/approvals.
const maxRuntimeAwaiting = 200

// RuntimeVerifier checks a runtime access token and returns the runtime it
// names. A bad token and a revoked runtime both fail with the same
// unauthenticated error.
type RuntimeVerifier func(ctx context.Context, token string) (RuntimeCaller, error)

// RuntimeHandler serves the runtime's approval routes, which the local owner
// drives with `agenthub approvals`. They sit outside the user auth chain and
// take the runtime access token instead.
type RuntimeHandler struct {
	svc    *Service
	verify RuntimeVerifier
}

// NewRuntimeHandler returns a RuntimeHandler that checks tokens with verify.
func NewRuntimeHandler(svc *Service, verify RuntimeVerifier) *RuntimeHandler {
	return &RuntimeHandler{svc: svc, verify: verify}
}

// RuntimeRoutes mounts the runtime approval routes by full path.
func (h *RuntimeHandler) RuntimeRoutes(r chi.Router) {
	r.Get("/v1/runtime/approvals", h.list)
	r.Post("/v1/runtime/executions/{executionID}/approve", h.approve)
	r.Post("/v1/runtime/executions/{executionID}/deny", h.deny)
}

func (h *RuntimeHandler) list(w http.ResponseWriter, r *http.Request) {
	rt, ok := h.runtime(w, r)
	if !ok {
		return
	}
	runs, err := h.svc.RuntimeAwaiting(r.Context(), rt, maxRuntimeAwaiting)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	items := make([]executionResponse, len(runs))
	for i, e := range runs {
		items[i] = toResponse(e, nil)
	}
	httpx.JSON(w, http.StatusOK, items)
}

func (h *RuntimeHandler) approve(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.RuntimeApprove)
}

func (h *RuntimeHandler) deny(w http.ResponseWriter, r *http.Request) {
	h.decide(w, r, h.svc.RuntimeDeny)
}

func (h *RuntimeHandler) decide(w http.ResponseWriter, r *http.Request, decide func(context.Context, RuntimeCaller, uuid.UUID) (Execution, error)) {
	rt, ok := h.runtime(w, r)
	if !ok {
		return
	}
	id, err := pathID(r)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	e, err := decide(r.Context(), rt, id)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toResponse(e, nil))
}

// runtime reads the bearer token and verifies it. A missing token and a bad
// one both get 401.
func (h *RuntimeHandler) runtime(w http.ResponseWriter, r *http.Request) (RuntimeCaller, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		httpx.Error(w, r, errs.Unauthenticated("missing runtime access token"))
		return RuntimeCaller{}, false
	}
	rt, err := h.verify(r.Context(), token)
	if err != nil {
		httpx.Error(w, r, err)
		return RuntimeCaller{}, false
	}
	if rt.RuntimeID == uuid.Nil || rt.OwnerID == uuid.Nil {
		httpx.Error(w, r, errs.Unauthenticated("invalid runtime access token"))
		return RuntimeCaller{}, false
	}
	return rt, true
}
