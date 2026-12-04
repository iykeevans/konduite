package activity_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/activity"
	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
)

type pageResponse struct {
	Data []struct {
		ID         string                    `json:"id"`
		Kind       string                    `json:"kind"`
		OccurredAt time.Time                 `json:"occurred_at"`
		Actor      struct{ Type, ID string } `json:"actor"`
		Resource   struct{ Type, ID string } `json:"resource"`
		Details    json.RawMessage           `json:"details"`
	} `json:"data"`
	Meta struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"meta"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

func router(svc *activity.Service, caller *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	activity.NewHandler(svc).Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if caller != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *caller))
		}
		v1.ServeHTTP(w, req)
	}))
	return r
}

func get(t *testing.T, h http.Handler, target string) (*httptest.ResponseRecorder, pageResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil))
	var resp pageResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v (%q)", err, rec.Body.String())
	}
	return rec, resp
}

func TestHandlerPagesTheFeedWithOpaqueCursors(t *testing.T) {
	src := &fakeSource{name: "a"}
	for i := range 5 {
		src.items = append(src.items, activity.Item{
			ID: uuid.New(), Kind: "message.created", OccurredAt: t0.Add(time.Duration(i) * time.Second),
			ActorType: "user", ActorID: uuid.New(), ResourceType: "message", ResourceID: uuid.New(),
			Details: map[string]any{"conversation_id": "c"},
		})
	}
	h := router(activity.NewService(&stubAuthz{}, src), &caller)
	base := "/api/v1/projects/" + uuid.NewString() + "/activity"

	seen := map[string]bool{}
	target := base + "?limit=2"
	for range 3 {
		rec, resp := get(t, h, target)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
		}
		for _, it := range resp.Data {
			if seen[it.ID] || it.Kind != "message.created" || it.Actor.Type != "user" || it.Resource.Type != "message" {
				t.Fatalf("bad or repeated item %+v", it)
			}
			seen[it.ID] = true
		}
		if !resp.Meta.HasMore {
			break
		}
		target = base + "?limit=2&cursor=" + url.QueryEscape(resp.Meta.NextCursor)
	}
	if len(seen) != 5 {
		t.Fatalf("saw %d items, want 5", len(seen))
	}
}

func TestHandlerStatuses(t *testing.T) {
	project := uuid.NewString()
	tests := []struct {
		name   string
		svc    *activity.Service
		caller *auth.Principal
		target string
		status int
	}{
		{"no principal", activity.NewService(&stubAuthz{}), nil, "/api/v1/projects/" + project + "/activity", http.StatusUnauthorized},
		{"malformed project id", activity.NewService(&stubAuthz{}), &caller, "/api/v1/projects/nope/activity", http.StatusNotFound},
		{"hidden project", activity.NewService(&stubAuthz{err: errs.NotFound("project not found")}), &caller, "/api/v1/projects/" + project + "/activity", http.StatusNotFound},
		{"limit zero", activity.NewService(&stubAuthz{}), &caller, "/api/v1/projects/" + project + "/activity?limit=0", http.StatusUnprocessableEntity},
		{"bad cursor", activity.NewService(&stubAuthz{}), &caller, "/api/v1/projects/" + project + "/activity?cursor=%21%21", http.StatusUnprocessableEntity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _ := get(t, router(tt.svc, tt.caller), tt.target)
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tt.status, rec.Body)
			}
		})
	}
}
