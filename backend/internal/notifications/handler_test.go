package notifications_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/notifications"
)

type response struct {
	Data json.RawMessage `json:"data"`
	Meta *struct {
		NextCursor string `json:"next_cursor"`
		HasMore    bool   `json:"has_more"`
	} `json:"meta"`
	Error struct {
		Code    string `json:"code"`
		Details struct {
			Fields map[string]string `json:"fields"`
		} `json:"details"`
	} `json:"error"`
}

type notificationJSON struct {
	ID           string  `json:"id"`
	WorkspaceID  string  `json:"workspace_id"`
	Kind         string  `json:"kind"`
	EventType    string  `json:"event_type"`
	ResourceType string  `json:"resource_type"`
	ResourceID   string  `json:"resource_id"`
	CreatedAt    string  `json:"created_at"`
	ReadAt       *string `json:"read_at"`
	UserID       *string `json:"user_id"`
}

func router(f fixture, user *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	notifications.NewHandler(f.svc).Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *user))
		}
		v1.ServeHTTP(w, req)
	}))
	return r
}

func do(t *testing.T, h http.Handler, method, target, body string) (*httptest.ResponseRecorder, response) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var resp response
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec, resp
}

func TestHandlerListsOwnNotificationsWithPaging(t *testing.T) {
	f := newFixture(t)
	f.repo.add(f.workspace, f.alice.ID)
	f.repo.add(f.workspace, f.alice.ID)
	f.repo.add(f.workspace, f.bob.ID)
	h := router(f, &f.alice)

	rec, resp := do(t, h, http.MethodGet, "/api/v1/notifications?workspace_id="+f.workspace.String()+"&limit=1", "")
	if rec.Code != http.StatusOK || resp.Meta == nil || !resp.Meta.HasMore || resp.Meta.NextCursor == "" {
		t.Fatalf("status %d, meta %+v, body %s", rec.Code, resp.Meta, rec.Body)
	}
	var first []notificationJSON
	if err := json.Unmarshal(resp.Data, &first); err != nil || len(first) != 1 {
		t.Fatalf("data = %s, %v", resp.Data, err)
	}
	if first[0].Kind != "message" || first[0].WorkspaceID != f.workspace.String() || first[0].ReadAt != nil || first[0].UserID != nil {
		t.Fatalf("notification = %+v", first[0])
	}

	rec, resp = do(t, h, http.MethodGet, "/api/v1/notifications?workspace_id="+f.workspace.String()+"&limit=1&cursor="+resp.Meta.NextCursor, "")
	var second []notificationJSON
	if err := json.Unmarshal(resp.Data, &second); err != nil || rec.Code != http.StatusOK || len(second) != 1 || second[0].ID == first[0].ID || resp.Meta.HasMore {
		t.Fatalf("status %d, data %s, %v", rec.Code, resp.Data, err)
	}
}

func TestHandlerListValidatesQuery(t *testing.T) {
	f := newFixture(t)
	h := router(f, &f.alice)
	for name, target := range map[string]string{
		"missing workspace": "/api/v1/notifications",
		"bad workspace":     "/api/v1/notifications?workspace_id=nope",
		"bad unread":        "/api/v1/notifications?workspace_id=" + f.workspace.String() + "&unread=maybe",
		"bad cursor":        "/api/v1/notifications?workspace_id=" + f.workspace.String() + "&cursor=!!",
		"limit":             "/api/v1/notifications?workspace_id=" + f.workspace.String() + "&limit=0",
	} {
		rec, resp := do(t, h, http.MethodGet, target, "")
		if rec.Code != http.StatusUnprocessableEntity || resp.Error.Code == "" {
			t.Errorf("%s: status %d body %s", name, rec.Code, rec.Body)
		}
	}
}

func TestHandlerRequiresAPrincipal(t *testing.T) {
	f := newFixture(t)
	rec, _ := do(t, router(f, nil), http.MethodGet, "/api/v1/notifications?workspace_id="+f.workspace.String(), "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestHandlerMarkReadAndForeignOrMalformedIDs(t *testing.T) {
	f := newFixture(t)
	mine := f.repo.add(f.workspace, f.alice.ID)
	bobs := f.repo.add(f.workspace, f.bob.ID)
	h := router(f, &f.alice)

	rec, resp := do(t, h, http.MethodPost, "/api/v1/notifications/"+mine.ID.String()+"/read", "")
	var got notificationJSON
	if err := json.Unmarshal(resp.Data, &got); err != nil || rec.Code != http.StatusOK || got.ReadAt == nil {
		t.Fatalf("status %d, data %s, %v", rec.Code, resp.Data, err)
	}
	for _, id := range []string{bobs.ID.String(), "nope"} {
		if rec, _ := do(t, h, http.MethodPost, "/api/v1/notifications/"+id+"/read", ""); rec.Code != http.StatusNotFound {
			t.Errorf("id %s: status %d, want 404", id, rec.Code)
		}
	}
}

func TestHandlerMarkAllRead(t *testing.T) {
	f := newFixture(t)
	f.repo.add(f.workspace, f.alice.ID)
	f.repo.add(f.workspace, f.alice.ID)
	h := router(f, &f.alice)

	rec, resp := do(t, h, http.MethodPost, "/api/v1/notifications/read-all", `{"workspace_id":"`+f.workspace.String()+`"}`)
	var got struct {
		Marked int64 `json:"marked"`
	}
	if err := json.Unmarshal(resp.Data, &got); err != nil || rec.Code != http.StatusOK || got.Marked != 2 {
		t.Fatalf("status %d, data %s, %v", rec.Code, resp.Data, err)
	}
	for body, want := range map[string]int{`{}`: http.StatusUnprocessableEntity, `nope`: http.StatusUnprocessableEntity,
		`{"workspace_id":"` + f.stranger.ID.String() + `"}`: http.StatusNotFound} {
		if rec, _ := do(t, h, http.MethodPost, "/api/v1/notifications/read-all", body); rec.Code != want {
			t.Errorf("body %s: status %d, want %d", body, rec.Code, want)
		}
	}
}
