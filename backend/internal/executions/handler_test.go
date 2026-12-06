package executions

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iykeevans/konduite/backend/internal/auth"
)

func routerFor(f *fixture) http.Handler {
	r := chi.NewRouter()
	NewHandler(f.svc).Routes(r)
	return r
}

func withUser(f *fixture, req *http.Request) *http.Request {
	return req.WithContext(auth.WithPrincipal(req.Context(), f.user))
}

func serve(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestStartStatusCodes(t *testing.T) {
	f := newFixture(t, "contribute")
	h := routerFor(f)
	body := `{"message_id":"` + f.messageID.String() + `","agent_id":"` + f.agentID.String() + `"}`

	first := serve(h, withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions", strings.NewReader(body))))
	if first.Code != http.StatusCreated {
		t.Fatalf("first POST = %d, want 201: %s", first.Code, first.Body)
	}
	if first.Header().Get("Location") == "" {
		t.Error("first POST has no Location header")
	}
	second := serve(h, withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions", strings.NewReader(body))))
	if second.Code != http.StatusOK {
		t.Fatalf("retry POST = %d, want 200", second.Code)
	}
}

func TestStartMalformedBodyIs422(t *testing.T) {
	f := newFixture(t, "contribute")
	rec := serve(routerFor(f), withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions", strings.NewReader(`{"message_id":"nope"`))))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
}

func TestGetReturnsExecutionWithReceiptSlot(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	rec := serve(routerFor(f), withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/executions/"+e.ID.String(), nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200", rec.Code)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	got := envelope.Data
	if got["status"] != string(StatusAwaitingApproval) {
		t.Errorf("status = %v, want awaiting_approval", got["status"])
	}
	if _, ok := got["receipt"]; !ok {
		t.Error("response has no receipt key")
	}
}

func TestMalformedExecutionIDIs404(t *testing.T) {
	f := newFixture(t, "contribute")
	rec := serve(routerFor(f), withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/executions/not-a-uuid", nil)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestCancelReturns409WhenFinished(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	f.setStatus(e.ID, StatusSucceeded)
	rec := serve(routerFor(f), withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions/"+e.ID.String()+"/cancel", nil)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestApproveAndDenyRoutes(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		role   string
		status int
		want   Status
	}{
		{"owner approves", "approve", "owner", http.StatusOK, StatusQueued},
		{"owner denies", "deny", "owner", http.StatusOK, StatusCancelled},
		{"member is refused", "approve", "member", http.StatusForbidden, ""},
		{"non-member looks missing", "approve", "none", http.StatusNotFound, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			e := f.start(t)
			f.az.role = tt.role
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions/"+e.ID.String()+"/"+tt.path, nil)
			rec := serve(routerFor(f), withUser(f, req))
			if rec.Code != tt.status {
				t.Fatalf("status = %d, want %d", rec.Code, tt.status)
			}
			if tt.want == "" {
				return
			}
			var envelope struct {
				Data map[string]any `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.Data["status"] != string(tt.want) {
				t.Fatalf("status = %v, want %s", envelope.Data["status"], tt.want)
			}
		})
	}
}

func TestApproveAfterDenyIs409(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	f.setStatus(e.ID, StatusCancelled)
	rec := serve(routerFor(f), withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions/"+e.ID.String()+"/approve", nil)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestEventsPagingAndParamValidation(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	if _, _, err := f.repo.Decide(t.Context(), e.ID, ApproveDecision, f.user.ID); err != nil {
		t.Fatal(err)
	}
	for _, to := range []Status{StatusRunning, StatusSucceeded} {
		if _, _, _, err := f.repo.Transition(t.Context(), e.ID, to); err != nil {
			t.Fatal(err)
		}
	}
	h := routerFor(f)

	page := serve(h, withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/executions/"+e.ID.String()+"/events?limit=2", nil)))
	if page.Code != http.StatusOK {
		t.Fatalf("events = %d, want 200", page.Code)
	}
	var envelope struct {
		Data eventsResponse `json:"data"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	got := envelope.Data
	if len(got.Items) != 2 || got.NextAfterSeq == nil || *got.NextAfterSeq != 2 {
		t.Fatalf("first page = %+v, want 2 items and next_after_seq 2", got)
	}

	for _, q := range []string{"limit=0", "limit=201", "after_seq=-1", "after_seq=x"} {
		rec := serve(h, withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/executions/"+e.ID.String()+"/events?"+q, nil)))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("?%s = %d, want 422", q, rec.Code)
		}
	}
}

func getJSON(t *testing.T, f *fixture, path string) map[string]any {
	t.Helper()
	rec := serve(routerFor(f), withUser(f, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", path, rec.Code)
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Data
}

func TestGetExposesFailureReasonOnlyOnFailedRuns(t *testing.T) {
	lost := ReasonRuntimeLost
	tests := []struct {
		name   string
		status Status
		reason *FailureReason
		want   any
	}{
		{"failed with a reason", StatusFailed, &lost, "runtime_lost"},
		{"failed without a reason", StatusFailed, nil, nil},
		{"running", StatusRunning, nil, nil},
		{"succeeded ignores a stray reason", StatusSucceeded, &lost, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, "contribute")
			e := f.start(t)
			e.Status, e.FailureReason = tc.status, tc.reason
			f.repo.rows[e.ID] = e
			got := getJSON(t, f, "/executions/"+e.ID.String())
			v, ok := got["failure_reason"]
			if !ok {
				t.Fatal("response has no failure_reason key")
			}
			if v != tc.want {
				t.Errorf("failure_reason = %v, want %v", v, tc.want)
			}
		})
	}
}

func TestEventsExposeReason(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
	lost := ReasonRuntimeLost
	from := StatusAwaitingApproval
	f.repo.history[e.ID] = append(f.repo.history[e.ID], Event{Seq: 2, From: &from, To: StatusFailed, OccurredAt: e.CreatedAt, Reason: &lost})
	got := getJSON(t, f, "/executions/"+e.ID.String()+"/events")
	items := got["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2", len(items))
	}
	first, second := items[0].(map[string]any), items[1].(map[string]any)
	if v, ok := first["reason"]; !ok || v != nil {
		t.Errorf("creation reason = %v (present %v), want null", v, ok)
	}
	if second["reason"] != "runtime_lost" {
		t.Errorf("failed reason = %v, want runtime_lost", second["reason"])
	}
}
