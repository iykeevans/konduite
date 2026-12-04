package integrations_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
)

func TestMappingRoutes(t *testing.T) {
	f := newMapFixture(t)
	base := "/api/v1/integrations/" + f.integration.ID.String() + "/mappings"
	h := router(f.fixture, &f.admin)

	rec := do(t, h, http.MethodPost, base, `{"kind":"channel","external_id":"C0123ABC","conversation_id":"`+f.conv.String()+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body %s", rec.Code, rec.Body)
	}
	var created struct {
		Data struct {
			ID   string `json:"id"`
			Mode string `json:"mode"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Data.Mode != "mirror" {
		t.Errorf("mode = %q, want mirror", created.Data.Mode)
	}

	if rec = do(t, h, http.MethodGet, base, ""); rec.Code != http.StatusOK {
		t.Errorf("list status = %d", rec.Code)
	}
	if rec = do(t, h, http.MethodPatch, base+"/"+created.Data.ID, `{"mode":"trigger"}`); rec.Code != http.StatusOK {
		t.Errorf("patch status = %d, body %s", rec.Code, rec.Body)
	}
	if rec = do(t, h, http.MethodPost, base, `{"kind":"channel","external_id":"C0123ABC","conversation_id":"`+f.conv.String()+`"}`); rec.Code != http.StatusConflict {
		t.Errorf("duplicate status = %d, want 409", rec.Code)
	}
	if rec = do(t, h, http.MethodDelete, base+"/"+created.Data.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete status = %d", rec.Code)
	}
}

func TestMappingRouteErrors(t *testing.T) {
	f := newMapFixture(t)
	base := "/api/v1/integrations/" + f.integration.ID.String() + "/mappings"
	tests := []struct {
		name   string
		user   *auth.Principal
		method string
		target string
		body   string
		want   int
	}{
		{"unauthenticated", nil, http.MethodGet, base, "", http.StatusUnauthorized},
		{"developer cannot list", &f.dev, http.MethodGet, base, "", http.StatusForbidden},
		{"developer cannot create", &f.dev, http.MethodPost, base, `{"kind":"channel"}`, http.StatusForbidden},
		{"bad integration id", &f.admin, http.MethodGet, "/api/v1/integrations/nope/mappings", "", http.StatusNotFound},
		{"unknown integration", &f.admin, http.MethodGet, "/api/v1/integrations/" + uuid.NewString() + "/mappings", "", http.StatusNotFound},
		{"bad mapping id", &f.admin, http.MethodDelete, base + "/nope", "", http.StatusNotFound},
		{"bad body", &f.admin, http.MethodPost, base, `[]`, http.StatusUnprocessableEntity},
		{"invalid mapping", &f.admin, http.MethodPost, base, `{"kind":"channel","external_id":"c1"}`, http.StatusUnprocessableEntity},
		{"bad mode", &f.admin, http.MethodPatch, base + "/" + uuid.NewString(), `{"mode":"x"}`, http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := do(t, router(f.fixture, tt.user), tt.method, tt.target, tt.body)
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d, body %s", rec.Code, tt.want, rec.Body)
			}
		})
	}
}
