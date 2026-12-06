package integrations_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/integrations"
)

func TestListIntegrationHealthByRole(t *testing.T) {
	when := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		caller   func(fixture) auth.Principal
		wantCode int
	}{
		{name: "owner can read", caller: func(f fixture) auth.Principal { return f.member(authz.RoleOwner) }, wantCode: http.StatusOK},
		{name: "admin can read", caller: func(f fixture) auth.Principal { return f.admin }, wantCode: http.StatusOK},
		{name: "developer cannot read", caller: func(f fixture) auth.Principal { return f.member(authz.RoleDeveloper) }, wantCode: http.StatusForbidden},
		{name: "non-member gets 404", caller: func(_ fixture) auth.Principal {
			return auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
		}, wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			seedIntegration(t, f, when)
			p := tt.caller(f)
			rec := do(t, router(f, &p), http.MethodGet, "/api/v1/integrations?workspace_id="+f.workspace.String(), "")
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d, body %s", rec.Code, tt.wantCode, rec.Body)
			}
		})
	}
}

func TestListIntegrationHealthReportsStatusAndNeverTheToken(t *testing.T) {
	f := newFixture(t)
	when := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	seedIntegration(t, f, when)
	h := router(f, &f.admin)

	rec := do(t, h, http.MethodGet, "/api/v1/integrations?workspace_id="+f.workspace.String(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), botToken) {
		t.Fatal("list response leaked the bot token")
	}
	var resp struct {
		Data []struct {
			Status        string  `json:"status"`
			LastErrorCode *string `json:"last_error_code"`
			RevokedAt     *string `json:"revoked_at"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 1 {
		t.Fatalf("got %d integrations, want 1", len(resp.Data))
	}
	if got := resp.Data[0]; got.Status != "degraded" || got.LastErrorCode == nil || *got.LastErrorCode != "post_failed" || got.RevokedAt != nil {
		t.Fatalf("item = %+v, want degraded with post_failed and no revocation", got)
	}
}

func TestListIntegrationHealthRejectsAMissingWorkspace(t *testing.T) {
	f := newFixture(t)
	rec := do(t, router(f, &f.admin), http.MethodGet, "/api/v1/integrations?workspace_id=nope", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422, body %s", rec.Code, rec.Body)
	}
}

// seedIntegration stores one installed Slack integration that has a failed
// forward, so its status is degraded.
func seedIntegration(t *testing.T, f fixture, when time.Time) {
	t.Helper()
	id := uuid.New()
	f.repo.stored[id] = integrations.Stored{Integration: integrations.Integration{
		ID: id, WorkspaceID: f.workspace, Provider: integrations.ProviderSlack, ExternalID: "T123",
		ExternalName: "Acme", CreatedAt: when,
	}}
	f.repo.health[id] = integrations.Health{LastErrorAt: &when, LastErrorCode: integrations.ErrCodePostFailed}
}
