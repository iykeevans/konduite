package decisions_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
	"github.com/iykeevans/konduite/backend/internal/decisions"
)

type response struct {
	Data json.RawMessage `json:"data"`
	Meta struct {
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

type decisionJSON struct {
	ID                 string  `json:"id"`
	Status             string  `json:"status"`
	Outcome            string  `json:"outcome"`
	AcceptedProposalID *string `json:"accepted_proposal_id"`
	Proposals          []struct {
		ID string `json:"id"`
	} `json:"proposals"`
	History []struct {
		Action string `json:"action"`
	} `json:"history"`
}

func router(f fixture, user *auth.Principal) http.Handler {
	v1 := chi.NewRouter()
	decisions.NewHandler(f.svc).Routes(v1)
	r := chi.NewRouter()
	r.Mount("/api/v1", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if user != nil {
			req = req.WithContext(auth.WithPrincipal(req.Context(), *user))
		}
		v1.ServeHTTP(w, req)
	}))
	return r
}

func call(t *testing.T, h http.Handler, method, target, body string) (*httptest.ResponseRecorder, response) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	h.ServeHTTP(rec, req)
	var resp response
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("response is not JSON: %v (body %q)", err, rec.Body.String())
	}
	return rec, resp
}

func TestHandlerDecisionLifecycle(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	h := router(f, &owner)
	base := "/api/v1/projects/" + f.project.String() + "/decisions"

	rec, resp := call(t, h, http.MethodPost, base, `{"title":"Pick a queue","description":"NATS or Kafka"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d (%s)", rec.Code, rec.Body)
	}
	var created decisionJSON
	if err := json.Unmarshal(resp.Data, &created); err != nil {
		t.Fatal(err)
	}
	if loc := rec.Header().Get("Location"); loc != "/api/v1/decisions/"+created.ID {
		t.Fatalf("Location = %q", loc)
	}

	rec, resp = call(t, h, http.MethodPost, "/api/v1/decisions/"+created.ID+"/proposals", `{"title":"NATS"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("propose status = %d (%s)", rec.Code, rec.Body)
	}
	var proposal struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Data, &proposal); err != nil {
		t.Fatal(err)
	}

	rec, _ = call(t, h, http.MethodPost, "/api/v1/decisions/"+created.ID+"/resolution",
		`{"status":"accepted","proposal_id":"`+proposal.ID+`","outcome":"Go with NATS"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve status = %d (%s)", rec.Code, rec.Body)
	}
	rec, _ = call(t, h, http.MethodPost, "/api/v1/decisions/"+created.ID+"/resolution", `{"status":"withdrawn"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second resolve status = %d, want 409", rec.Code)
	}

	rec, resp = call(t, h, http.MethodGet, "/api/v1/decisions/"+created.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	var got decisionJSON
	if err := json.Unmarshal(resp.Data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != "accepted" || got.Outcome != "Go with NATS" || got.AcceptedProposalID == nil ||
		*got.AcceptedProposalID != proposal.ID || len(got.Proposals) != 1 || len(got.History) != 3 {
		t.Fatalf("got = %+v", got)
	}
}

func TestHandlerListPagesWithCursor(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	h := router(f, &owner)
	for _, title := range []string{"one", "two", "three"} {
		f.open(t, owner, title)
	}
	base := "/api/v1/projects/" + f.project.String() + "/decisions"

	_, resp := call(t, h, http.MethodGet, base+"?limit=2", "")
	var page []decisionJSON
	if err := json.Unmarshal(resp.Data, &page); err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || !resp.Meta.HasMore || resp.Meta.NextCursor == "" {
		t.Fatalf("page = %d, meta = %+v", len(page), resp.Meta)
	}
	_, resp = call(t, h, http.MethodGet, base+"?limit=2&cursor="+resp.Meta.NextCursor, "")
	if err := json.Unmarshal(resp.Data, &page); err != nil || len(page) != 1 || resp.Meta.HasMore {
		t.Fatalf("second page = %d, meta = %+v, err %v", len(page), resp.Meta, err)
	}
}

func TestHandlerRejectsBadInput(t *testing.T) {
	f := newFixture(t)
	owner := f.user(authz.RoleOwner)
	d := f.open(t, owner, "Seed")
	h := router(f, &owner)
	base := "/api/v1/projects/" + f.project.String() + "/decisions"
	tests := []struct {
		name, method, target, body string
		want                       int
	}{
		{"malformed project id", http.MethodGet, "/api/v1/projects/nope/decisions", "", http.StatusNotFound},
		{"malformed decision id", http.MethodGet, "/api/v1/decisions/nope", "", http.StatusNotFound},
		{"unknown decision", http.MethodGet, "/api/v1/decisions/" + f.project.String(), "", http.StatusNotFound},
		{"bad status filter", http.MethodGet, base + "?status=bogus", "", http.StatusUnprocessableEntity},
		{"bad cursor", http.MethodGet, base + "?cursor=!!", "", http.StatusUnprocessableEntity},
		{"bad limit", http.MethodGet, base + "?limit=0", "", http.StatusUnprocessableEntity},
		{"not json", http.MethodPost, base, "nope", http.StatusUnprocessableEntity},
		{"empty title", http.MethodPost, base, `{"title":""}`, http.StatusUnprocessableEntity},
		{"bad proposal id", http.MethodPost, "/api/v1/decisions/" + d.ID.String() + "/resolution",
			`{"status":"accepted","proposal_id":"nope","outcome":"x"}`, http.StatusUnprocessableEntity},
		{"foreign proposal id", http.MethodPost, "/api/v1/decisions/" + d.ID.String() + "/resolution",
			`{"status":"accepted","proposal_id":"` + d.ID.String() + `","outcome":"x"}`, http.StatusUnprocessableEntity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := call(t, h, tc.method, tc.target, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

func TestHandlerRequiresAPrincipal(t *testing.T) {
	f := newFixture(t)
	h := router(f, nil)
	rec, _ := call(t, h, http.MethodGet, "/api/v1/projects/"+f.project.String()+"/decisions", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
