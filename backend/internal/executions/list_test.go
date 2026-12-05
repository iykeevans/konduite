package executions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestListWorkspaceExecutions(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	f.setStatus(e.ID, StatusRunning)
	other := uuid.New()
	f.repo.rows[other] = Execution{ID: other, WorkspaceID: uuid.New(), Status: StatusQueued, CreatedAt: time.Now()}
	h := routerFor(f)
	base := "/workspaces/" + f.workspaceID.String() + "/executions"

	tests := []struct {
		name   string
		role   string
		query  string
		status int
		want   int
		field  string
	}{
		{"lists this workspace only", "member", "", http.StatusOK, 1, ""},
		{"status filter matches", "member", "?status=running", http.StatusOK, 1, ""},
		{"status filter excludes", "member", "?status=failed", http.StatusOK, 0, ""},
		{"agent filter excludes", "member", "?agent_id=" + uuid.NewString(), http.StatusOK, 0, ""},
		{"non-member looks missing", "none", "", http.StatusNotFound, 0, ""},
		{"unknown status is 422", "member", "?status=bogus", http.StatusUnprocessableEntity, 0, "status"},
		{"bad project id is 422", "member", "?project_id=x", http.StatusUnprocessableEntity, 0, "project_id"},
		{"bad agent id is 422", "member", "?agent_id=x", http.StatusUnprocessableEntity, 0, "agent_id"},
		{"limit zero is 422", "member", "?limit=0", http.StatusUnprocessableEntity, 0, "limit"},
		{"limit over 100 is 422", "member", "?limit=101", http.StatusUnprocessableEntity, 0, "limit"},
		{"bad cursor is 422", "member", "?cursor=!!", http.StatusUnprocessableEntity, 0, "cursor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f.az.role = tt.role
			rec := serve(h, withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, base+tt.query, nil)))
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tt.status, rec.Body)
			}
			if tt.status == http.StatusUnprocessableEntity {
				if !strings.Contains(rec.Body.String(), `"`+tt.field+`"`) {
					t.Fatalf("body %s does not name field %s", rec.Body, tt.field)
				}
				return
			}
			if tt.status != http.StatusOK {
				return
			}
			var env struct {
				Data []map[string]any `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatal(err)
			}
			if len(env.Data) != tt.want {
				t.Fatalf("got %d items, want %d: %s", len(env.Data), tt.want, rec.Body)
			}
		})
	}
}

func TestListWorkspaceExecutionsPages(t *testing.T) {
	f := newFixture(t, "contribute")
	for i := range 3 {
		id := uuid.New()
		f.repo.rows[id] = Execution{ID: id, WorkspaceID: f.workspaceID, Status: StatusQueued, CreatedAt: time.Now().Add(time.Duration(i) * time.Second)}
	}
	h := routerFor(f)
	base := "/workspaces/" + f.workspaceID.String() + "/executions?limit=2"
	var seen []string
	cursor := ""
	for range 5 {
		url := base
		if cursor != "" {
			url += "&cursor=" + cursor
		}
		rec := serve(h, withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", rec.Code, rec.Body)
		}
		var env struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
			Meta struct {
				NextCursor string `json:"next_cursor"`
				HasMore    bool   `json:"has_more"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		for _, d := range env.Data {
			seen = append(seen, d.ID)
		}
		if !env.Meta.HasMore {
			break
		}
		cursor = env.Meta.NextCursor
	}
	if len(seen) != 3 {
		t.Fatalf("paged through %d items, want 3: %v", len(seen), seen)
	}
}

func (r *fakeRepo) List(_ context.Context, f ListFilter) ([]Execution, error) {
	var all []Execution
	for _, e := range r.rows {
		if e.WorkspaceID != f.WorkspaceID {
			continue
		}
		if f.Status != nil && e.Status != *f.Status {
			continue
		}
		if f.AgentID != nil && e.AgentID != *f.AgentID {
			continue
		}
		if f.ProjectID != nil && (e.ProjectID == nil || *e.ProjectID != *f.ProjectID) {
			continue
		}
		if f.After != nil && (e.CreatedAt.After(f.After.CreatedAt) || (e.CreatedAt.Equal(f.After.CreatedAt) && e.ID.String() >= f.After.ID.String())) {
			continue
		}
		all = append(all, e)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].CreatedAt.After(all[j].CreatedAt)
		}
		return all[i].ID.String() > all[j].ID.String()
	})
	if len(all) > f.Limit {
		all = all[:f.Limit]
	}
	return all, nil
}
