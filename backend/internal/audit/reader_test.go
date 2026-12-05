package audit_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/audit"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

type memberships map[[2]uuid.UUID]authz.Role

func (m memberships) Role(_ context.Context, ws, user uuid.UUID) (authz.Role, error) {
	if r, ok := m[[2]uuid.UUID{ws, user}]; ok {
		return r, nil
	}
	return "", authz.ErrNotMember
}

type fakeReader struct {
	rows   []audit.Log
	filter audit.Filter
	calls  int

	platformCalls int
}

func (f *fakeReader) ListPlatform(_ context.Context, flt audit.Filter) ([]audit.Log, error) {
	f.platformCalls++
	f.filter = flt
	n := min(flt.Limit, len(f.rows))
	return f.rows[:n], nil
}

func (f *fakeReader) List(_ context.Context, flt audit.Filter) ([]audit.Log, error) {
	f.calls++
	f.filter = flt
	n := min(flt.Limit, len(f.rows))
	return f.rows[:n], nil
}

type listResponse struct {
	Data []struct {
		ID       string          `json:"id"`
		Action   string          `json:"action"`
		Metadata json.RawMessage `json:"metadata"`
	} `json:"data"`
	Meta struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"meta"`
}

func newReaderRouter(repo audit.Repository, m memberships, user *auth.Principal) http.Handler {
	h := audit.NewHandler(audit.NewService(repo, authz.New(m)))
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

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	return rec
}

func TestListAuditLogsRoleMatrixUsesRealAuthorizer(t *testing.T) {
	ws := uuid.New()
	roles := []authz.Role{authz.RoleOwner, authz.RoleAdmin, authz.RoleDeveloper, authz.RoleProjectManager}
	want := map[authz.Role]int{
		authz.RoleOwner: http.StatusOK, authz.RoleAdmin: http.StatusOK,
		authz.RoleDeveloper: http.StatusForbidden, authz.RoleProjectManager: http.StatusForbidden,
	}
	for _, role := range roles {
		t.Run(string(role), func(t *testing.T) {
			u := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
			repo := &fakeReader{}
			h := newReaderRouter(repo, memberships{{ws, u.ID}: role}, &u)
			rec := get(t, h, "/api/v1/workspaces/"+ws.String()+"/audit-logs")
			if rec.Code != want[role] {
				t.Fatalf("status = %d, want %d", rec.Code, want[role])
			}
			if want[role] != http.StatusOK && repo.calls != 0 {
				t.Fatal("repository was queried for a denied caller")
			}
		})
	}
}

func TestListAuditLogsRejectsOutsidersAndBadInput(t *testing.T) {
	ws := uuid.New()
	owner := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	outsider := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	m := memberships{{ws, owner.ID}: authz.RoleOwner}
	base := "/api/v1/workspaces/" + ws.String() + "/audit-logs"
	tests := []struct {
		name   string
		user   *auth.Principal
		target string
		want   int
	}{
		{"no principal", nil, base, http.StatusUnauthorized},
		{"non-member is 404", &outsider, base, http.StatusNotFound},
		{"malformed workspace id", &owner, "/api/v1/workspaces/nope/audit-logs", http.StatusNotFound},
		{"limit over max is 422", &owner, base + "?limit=101", http.StatusUnprocessableEntity},
		{"limit zero is 422", &owner, base + "?limit=0", http.StatusUnprocessableEntity},
		{"bad cursor is 422", &owner, base + "?cursor=%25%25", http.StatusUnprocessableEntity},
		{"bad actor id is 422", &owner, base + "?actor_id=x", http.StatusUnprocessableEntity},
		{"bad resource id is 422", &owner, base + "?resource_id=x", http.StatusUnprocessableEntity},
		{"valid filters", &owner, base + "?action=task.created&resource_type=task&actor_id=" + uuid.NewString(), http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := get(t, newReaderRouter(&fakeReader{}, m, tt.user), tt.target)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tt.want, rec.Body.String())
			}
		})
	}
}

func TestListAuditLogsPassesFiltersAndPages(t *testing.T) {
	ws := uuid.New()
	owner := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	rows := make([]audit.Log, 3)
	for i := range rows {
		rows[i] = audit.Log{ID: uuid.New(), ActorType: "user", Action: "task.created", ResourceType: "task", Metadata: json.RawMessage(`{}`), CreatedAt: at}
	}
	repo := &fakeReader{rows: rows}
	h := newReaderRouter(repo, memberships{{ws, owner.ID}: authz.RoleOwner}, &owner)
	actor := uuid.New()
	rec := get(t, h, "/api/v1/workspaces/"+ws.String()+"/audit-logs?limit=2&action=task.created&resource_type=task&actor_id="+actor.String())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 2 || !resp.Meta.HasMore || resp.Meta.NextCursor == "" {
		t.Fatalf("page = %d items, meta %+v", len(resp.Data), resp.Meta)
	}
	f := repo.filter
	if f.WorkspaceID != ws || f.Limit != 3 || f.Action == nil || *f.Action != "task.created" ||
		f.ResourceType == nil || *f.ResourceType != "task" || f.ActorID == nil || *f.ActorID != actor {
		t.Fatalf("filter = %+v", f)
	}

	rec = get(t, h, "/api/v1/workspaces/"+ws.String()+"/audit-logs?limit=2&cursor="+resp.Meta.NextCursor)
	if rec.Code != http.StatusOK {
		t.Fatalf("second page status = %d", rec.Code)
	}
	if repo.filter.After == nil || repo.filter.After.ID != rows[1].ID || !repo.filter.After.CreatedAt.Equal(at) {
		t.Fatalf("cursor did not carry the last row: %+v", repo.filter.After)
	}
}
