package integrations

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

type mappingJSON struct {
	ID             uuid.UUID  `json:"id"`
	IntegrationID  uuid.UUID  `json:"integration_id"`
	Kind           string     `json:"kind"`
	ExternalID     string     `json:"external_id"`
	ConversationID *uuid.UUID `json:"conversation_id,omitempty"`
	UserID         *uuid.UUID `json:"user_id,omitempty"`
	Mode           string     `json:"mode,omitempty"`
	CreatedBy      uuid.UUID  `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func toMappingJSON(m Mapping) mappingJSON {
	return mappingJSON{
		ID: m.ID, IntegrationID: m.IntegrationID, Kind: string(m.Kind), ExternalID: m.ExternalID,
		ConversationID: m.ConversationID, UserID: m.UserID, Mode: string(m.Mode),
		CreatedBy: m.CreatedBy, CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
}

type createMappingRequest struct {
	Kind           string     `json:"kind"`
	ExternalID     string     `json:"external_id"`
	ConversationID *uuid.UUID `json:"conversation_id"`
	UserID         *uuid.UUID `json:"user_id"`
	Mode           string     `json:"mode"`
}

type updateMappingRequest struct {
	Mode string `json:"mode"`
}

func (h *Handler) mappingRoutes(r chi.Router) {
	r.Get("/integrations/{integrationID}/mappings", h.listMappings)
	r.Post("/integrations/{integrationID}/mappings", h.createMapping)
	r.Patch("/integrations/{integrationID}/mappings/{mappingID}", h.updateMapping)
	r.Delete("/integrations/{integrationID}/mappings/{mappingID}", h.deleteMapping)
}

func mappingRequest(w http.ResponseWriter, r *http.Request) (auth.Principal, uuid.UUID, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		httpx.Error(w, r, errs.Unauthenticated("missing or invalid access token"))
		return p, uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "integrationID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("integration not found"))
		return p, uuid.Nil, false
	}
	return p, id, true
}

func mappingID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "mappingID"))
	if err != nil {
		httpx.Error(w, r, errs.NotFound("mapping not found"))
		return uuid.Nil, false
	}
	return id, true
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(v); err != nil {
		httpx.Error(w, r, errs.Invalid("request body must be a JSON object", nil))
		return false
	}
	return true
}

func (h *Handler) listMappings(w http.ResponseWriter, r *http.Request) {
	p, integrationID, ok := mappingRequest(w, r)
	if !ok {
		return
	}
	list, err := h.svc.ListMappings(r.Context(), p, integrationID)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	out := make([]mappingJSON, len(list))
	for i, m := range list {
		out[i] = toMappingJSON(m)
	}
	httpx.JSONPage(w, out, "")
}

func (h *Handler) createMapping(w http.ResponseWriter, r *http.Request) {
	p, integrationID, ok := mappingRequest(w, r)
	if !ok {
		return
	}
	var req createMappingRequest
	if !decodeBody(w, r, &req) {
		return
	}
	m, err := h.svc.CreateMapping(r.Context(), p, integrationID, MappingInput(req))
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, toMappingJSON(m))
}

func (h *Handler) updateMapping(w http.ResponseWriter, r *http.Request) {
	p, integrationID, ok := mappingRequest(w, r)
	if !ok {
		return
	}
	id, ok := mappingID(w, r)
	if !ok {
		return
	}
	var req updateMappingRequest
	if !decodeBody(w, r, &req) {
		return
	}
	m, err := h.svc.UpdateMappingMode(r.Context(), p, integrationID, id, req.Mode)
	if err != nil {
		httpx.Error(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, toMappingJSON(m))
}

func (h *Handler) deleteMapping(w http.ResponseWriter, r *http.Request) {
	p, integrationID, ok := mappingRequest(w, r)
	if !ok {
		return
	}
	id, ok := mappingID(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteMapping(r.Context(), p, integrationID, id); err != nil {
		httpx.Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
