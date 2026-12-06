package audit_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type allowOnly uuid.UUID

func (a allowOnly) Check(p auth.Principal) error {
	if p.Kind == auth.KindUser && p.ID == uuid.UUID(a) {
		return nil
	}
	return errs.NotFound("not found")
}

func newPlatformRouter(repo audit.Repository, gate audit.PlatformGate, user *auth.Principal) http.Handler {
	h := audit.NewHandler(audit.NewService(repo, authz.New(memberships{})).WithPlatformGate(gate))
	v1 := chi.NewRouter()
	h.Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *user))
		}
		v1.ServeHTTP(w, req)
	}))
	return r
}

func TestPlatformAuditLogsAreAdminOnly(t *testing.T) {
	admin := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	other := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	const target = "/api/v1/admin/audit-logs"
	tests := []struct {
		name string
		gate audit.PlatformGate
		user *auth.Principal
		want int
	}{
		{"admin", allowOnly(admin.ID), &admin, http.StatusOK},
		{"non-admin is 404", allowOnly(admin.ID), &other, http.StatusNotFound},
		{"no principal", allowOnly(admin.ID), nil, http.StatusUnauthorized},
		{"no gate configured denies", nil, &admin, http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeReader{}
			rec := get(t, newPlatformRouter(repo, tt.gate, tt.user), target)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			if tt.want != http.StatusOK && repo.platformCalls != 0 {
				t.Fatal("repository was queried for a denied caller")
			}
		})
	}
}

func TestPlatformAuditLogsPassFiltersAndPage(t *testing.T) {
	admin := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rows := make([]audit.Log, 2)
	for i := range rows {
		rows[i] = audit.Log{ID: uuid.New(), ActorType: "user", Action: audit.DeadLetterReplayed, ResourceType: "dead_letter", Metadata: json.RawMessage(`{}`), CreatedAt: at}
	}
	repo := &fakeReader{rows: rows}
	h := newPlatformRouter(repo, allowOnly(admin.ID), &admin)
	rec := get(t, h, "/api/v1/admin/audit-logs?limit=1&action=deadletter.replayed")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 1 || !resp.Meta.HasMore || resp.Meta.NextCursor == "" {
		t.Fatalf("page = %d items, meta %+v", len(resp.Data), resp.Meta)
	}
	if f := repo.filter; f.Limit != 2 || f.Action == nil || *f.Action != audit.DeadLetterReplayed {
		t.Fatalf("filter = %+v", f)
	}
	if rec := get(t, h, "/api/v1/admin/audit-logs?limit=101"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("limit 101 status = %d, want 422", rec.Code)
	}
}
