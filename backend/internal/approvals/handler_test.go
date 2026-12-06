package approvals

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
)

type httpResponse struct {
	Data  json.RawMessage `json:"data"`
	Error struct {
		Code string `json:"code"`
	} `json:"error"`
}

type approvalJSON struct {
	ID              string            `json:"id"`
	ProjectID       string            `json:"project_id"`
	Kind            string            `json:"kind"`
	Status          string            `json:"status"`
	Payload         map[string]string `json:"payload"`
	RequestedByType string            `json:"requested_by_type"`
	RequestedByID   string            `json:"requested_by_id"`
	DecidedBy       *string           `json:"decided_by"`
}

// userRouter mounts the user routes under /api/v1 with caller as the verified
// principal, or none.
func userRouter(h *harness, caller *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	NewHandler(h.svc).Routes(v1)
	return asPrincipal("/api/v1", v1, caller)
}

// runtimeRouter mounts the agent routes; agent stands in for the runtime
// token middleware.
func runtimeRouter(h *harness, caller *auth.Principal) http.Handler {
	r := chi.NewRouter()
	NewHandler(h.svc).RuntimeRoutes(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if caller != nil {
				req = req.WithContext(auth.WithPrincipal(req.Context(), *caller))
			}
			next.ServeHTTP(w, req)
		})
	})(r)
	return r
}

func asPrincipal(prefix string, next http.Handler, caller *auth.Principal) http.Handler {
	r := chi.NewRouter()
	r.Mount(prefix, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if caller != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *caller))
		}
		next.ServeHTTP(w, req)
	}))
	return r
}

func do(t *testing.T, h http.Handler, method, target, body string) (*httptest.ResponseRecorder, httpResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	var resp httpResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v (body %q)", err, rec.Body.String())
	}
	return rec, resp
}

func dataOf[T any](t *testing.T, resp httpResponse) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(resp.Data, &v); err != nil {
		t.Fatalf("data: %v (%s)", err, resp.Data)
	}
	return v
}

func (h *harness) listURL() string { return "/api/v1/projects/" + h.project.String() + "/approvals" }

func TestCreateOverHTTP(t *testing.T) {
	h := newHarness(t)
	rec, resp := do(t, userRouter(h, &h.developer), http.MethodPost, h.listURL(),
		`{"kind":"data_export","payload":{"format":"csv"}}`)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (%s)", rec.Code, rec.Body)
	}
	a := dataOf[approvalJSON](t, resp)
	if a.Kind != "data_export" || a.Status != "pending" || a.ProjectID != h.project.String() ||
		a.RequestedByType != "user" || a.RequestedByID != h.developer.ID.String() ||
		a.Payload["format"] != "csv" || a.DecidedBy != nil {
		t.Fatalf("data = %+v, want a pending request by the signed-in user", a)
	}
	if loc := rec.Header().Get("Location"); loc != "/api/v1/approvals/"+a.ID {
		t.Fatalf("Location = %q", loc)
	}
}

func TestCreateOverHTTPRejects(t *testing.T) {
	h := newHarness(t)
	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	tests := []struct {
		name   string
		caller *auth.Principal
		target string
		body   string
		status int
		code   string
	}{
		{"no principal", nil, h.listURL(), `{"kind":"data_export"}`, 401, "unauthenticated"},
		{"stranger", &stranger, h.listURL(), `{"kind":"data_export"}`, 404, "not_found"},
		{"malformed project id", &h.owner, "/api/v1/projects/nope/approvals", `{"kind":"data_export"}`, 404, "not_found"},
		{"not json", &h.owner, h.listURL(), `nope`, 422, "invalid"},
		{"unknown kind", &h.owner, h.listURL(), `{"kind":"delete_everything"}`, 422, "invalid"},
		{"bad payload key", &h.owner, h.listURL(), `{"kind":"data_export","payload":{"Bad":"x"}}`, 422, "invalid"},
		{"non-string payload value", &h.owner, h.listURL(), `{"kind":"data_export","payload":{"a":1}}`, 422, "invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, resp := do(t, userRouter(h, tt.caller), http.MethodPost, tt.target, tt.body)
			if rec.Code != tt.status || resp.Error.Code != tt.code {
				t.Fatalf("got %d %q, want %d %q", rec.Code, resp.Error.Code, tt.status, tt.code)
			}
		})
	}
	if len(h.repo.rows) != 0 {
		t.Fatalf("%d requests stored by rejected calls", len(h.repo.rows))
	}
}

func TestDecisionRoutesOverHTTP(t *testing.T) {
	h := newHarness(t)
	for _, tt := range []struct {
		action string
		caller *auth.Principal
		want   string
	}{
		{"approve", &h.owner, "approved"},
		{"deny", &h.owner, "denied"},
		{"cancel", &h.developer, "cancelled"},
	} {
		t.Run(tt.action, func(t *testing.T) {
			r := h.create(t, h.developer)
			rec, resp := do(t, userRouter(h, tt.caller), http.MethodPost, "/api/v1/approvals/"+r.ID.String()+"/"+tt.action, "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body)
			}
			if a := dataOf[approvalJSON](t, resp); a.Status != tt.want {
				t.Fatalf("status = %q, want %q", a.Status, tt.want)
			}
		})
	}
}

func TestDecisionRoutesOverHTTPRefuse(t *testing.T) {
	h := newHarness(t)
	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	pending := h.create(t, h.developer)
	approved := h.create(t, h.developer)
	if _, err := h.svc.Approve(t.Context(), h.owner, approved.ID); err != nil {
		t.Fatal(err)
	}
	expired := h.create(t, h.developer)
	tests := []struct {
		name   string
		caller *auth.Principal
		path   string
		status int
		code   string
	}{
		{"no principal", nil, pending.ID.String() + "/approve", 401, "unauthenticated"},
		{"member without the role", &h.developer, pending.ID.String() + "/approve", 403, "forbidden"},
		{"agent", &h.agent, pending.ID.String() + "/approve", 404, "not_found"},
		{"stranger", &stranger, pending.ID.String() + "/deny", 404, "not_found"},
		{"unknown id", &h.owner, uuid.NewString() + "/approve", 404, "not_found"},
		{"malformed id", &h.owner, "nope/approve", 404, "not_found"},
		{"deny after approve", &h.owner, approved.ID.String() + "/deny", 409, "conflict"},
		{"owner cancels a request it did not make", &h.owner, pending.ID.String() + "/cancel", 403, "forbidden"},
		{"expired", &h.owner, expired.ID.String() + "/approve", 409, "conflict"},
	}
	h.now = expired.ExpiresAt
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, resp := do(t, userRouter(h, tt.caller), http.MethodPost, "/api/v1/approvals/"+tt.path, "")
			if rec.Code != tt.status || resp.Error.Code != tt.code {
				t.Fatalf("got %d %q, want %d %q", rec.Code, resp.Error.Code, tt.status, tt.code)
			}
		})
	}
	if got, _ := h.repo.Get(t.Context(), pending.ID); got.Status != StatusPending {
		t.Fatalf("refused calls left status %s, want pending", got.Status)
	}
}

func TestGetAndListOverHTTP(t *testing.T) {
	h := newHarness(t)
	r := h.create(t, h.developer)
	stranger := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}

	rec, resp := do(t, userRouter(h, &h.owner), http.MethodGet, "/api/v1/approvals/"+r.ID.String(), "")
	if rec.Code != http.StatusOK || dataOf[approvalJSON](t, resp).ID != r.ID.String() {
		t.Fatalf("GET = %d %s, want 200 with the request", rec.Code, rec.Body)
	}
	if rec, _ := do(t, userRouter(h, &stranger), http.MethodGet, "/api/v1/approvals/"+r.ID.String(), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("stranger GET = %d, want 404", rec.Code)
	}

	rec, resp = do(t, userRouter(h, &h.owner), http.MethodGet, h.listURL()+"?status=pending", "")
	if items := dataOf[[]approvalJSON](t, resp); rec.Code != http.StatusOK || len(items) != 1 {
		t.Fatalf("list = %d %s, want one pending request", rec.Code, rec.Body)
	}
	for _, q := range []string{"?limit=0", "?limit=101", "?limit=abc", "?status=bogus"} {
		if rec, resp := do(t, userRouter(h, &h.owner), http.MethodGet, h.listURL()+q, ""); rec.Code != 422 || resp.Error.Code != "invalid" {
			t.Fatalf("list%s = %d %q, want 422 invalid", q, rec.Code, resp.Error.Code)
		}
	}
	if rec, _ := do(t, userRouter(h, &stranger), http.MethodGet, h.listURL(), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("stranger list = %d, want 404", rec.Code)
	}
}

func TestRuntimeRoutesLetAnAgentAskAndReadButNotDecide(t *testing.T) {
	h := newHarness(t)
	rec, resp := do(t, runtimeRouter(h, &h.agent), http.MethodPost,
		"/v1/runtime/projects/"+h.project.String()+"/approvals", `{"kind":"external_action","payload":{"target":"slack"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (%s)", rec.Code, rec.Body)
	}
	a := dataOf[approvalJSON](t, resp)
	if a.RequestedByType != "agent" || a.RequestedByID != h.agent.ID.String() {
		t.Fatalf("data = %+v, want requested by the agent", a)
	}

	rec, resp = do(t, runtimeRouter(h, &h.agent), http.MethodGet, "/v1/runtime/approvals/"+a.ID, "")
	if rec.Code != http.StatusOK || dataOf[approvalJSON](t, resp).Status != "pending" {
		t.Fatalf("GET = %d %s, want 200 pending", rec.Code, rec.Body)
	}
	for _, action := range []string{"approve", "deny", "cancel"} {
		rec := httptest.NewRecorder()
		runtimeRouter(h, &h.agent).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/runtime/approvals/"+a.ID+"/"+action, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("runtime %s = %d, want 404: the route is not mounted", action, rec.Code)
		}
	}
	if got, _ := h.repo.Get(t.Context(), uuid.MustParse(a.ID)); got.Status != StatusPending {
		t.Fatalf("status = %s, want pending: an agent never decides", got.Status)
	}
}
