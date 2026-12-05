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
	if got["status"] != string(StatusQueued) {
		t.Errorf("status = %v, want queued", got["status"])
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

func TestEventsPagingAndParamValidation(t *testing.T) {
	f := newFixture(t, "contribute")
	e := f.start(t)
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
