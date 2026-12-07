package webpush

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

const maxBodyBytes = 8 << 10

// Handler serves the subscription routes.
type Handler struct {
	svc       *Service
	publicKey string
}

// NewHandler returns a Handler publishing publicKey, the VAPID public key.
func NewHandler(svc *Service, publicKey string) *Handler {
	return &Handler{svc: svc, publicKey: publicKey}
}

// Routes mounts the routes behind the Supabase middleware.
func (h *Handler) Routes(r chi.Router) {
	r.Get("/push/vapid-key", h.key)
	r.Post("/push/subscriptions", h.register)
	r.Delete("/push/subscriptions/{id}", h.delete)
}

func (h *Handler) key(w http.ResponseWriter, _ *http.Request) {
	httpx.JSON(w, http.StatusOK, map[string]string{"public_key": h.publicKey})
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	var req struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		httpx.Error(w, r, errs.Invalid("request body must be a JSON object", nil))
		return
	}
	id, err := h.svc.Register(r.Context(), p, Subscription{Endpoint: req.Endpoint, P256dh: req.Keys.P256dh, Auth: req.Keys.Auth})
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("subscription not found"))
		return
	}
	if err := h.svc.Delete(r.Context(), p, id); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
