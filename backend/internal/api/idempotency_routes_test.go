package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/blockers"
	"github.com/iykeevans/konduite/backend/internal/conversations"
	"github.com/iykeevans/konduite/backend/internal/decisions"
	"github.com/iykeevans/konduite/backend/internal/members"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
	"github.com/iykeevans/konduite/backend/internal/projects"
	"github.com/iykeevans/konduite/backend/internal/runtimes"
	"github.com/iykeevans/konduite/backend/internal/tasks"
	"github.com/iykeevans/konduite/backend/internal/workspaces"
)

type keyStore struct {
	mu   sync.Mutex
	rows map[string]idempotency.Record
}

func (s *keyStore) Claim(_ context.Context, c idempotency.Claim) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.rows[c.Key]; ok {
		return false, nil
	}
	s.rows[c.Key] = idempotency.Record{Route: c.Route, RequestHash: c.RequestHash}
	return true, nil
}

func (s *keyStore) Get(_ context.Context, _ uuid.UUID, key string) (idempotency.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rows[key], nil
}

func (s *keyStore) Complete(_ context.Context, _ uuid.UUID, key string, _ uuid.UUID, r idempotency.Response) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.rows[key]
	rec.Done, rec.Response = true, r
	s.rows[key] = rec
	return nil
}

func (s *keyStore) Release(_ context.Context, _ uuid.UUID, key string, _ uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, key)
	return nil
}

func (*keyStore) DeleteExpired(context.Context, time.Time) (int64, error) { return 0, nil }

// Each request sends an unparseable body, which every handler rejects before
// it touches its service, so the handlers can be built without one.
func TestOnlyCreateRoutesWithoutSecretsHonorIdempotencyKeys(t *testing.T) {
	g, err := idempotency.New(&keyStore{rows: map[string]idempotency.Record{}}, idempotency.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	p := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithPrincipal(req.Context(), p)))
		})
	})
	workspaces.NewHandler(nil).WithIdempotency(g).Routes(r)
	projects.NewHandler(nil).WithIdempotency(g).Routes(r)
	tasks.NewHandler(nil).WithIdempotency(g).Routes(r)
	conversations.NewHandler(nil).WithIdempotency(g).Routes(r)
	blockers.NewHandler(nil).WithIdempotency(g).Routes(r)
	decisions.NewHandler(nil).WithIdempotency(g).Routes(r)
	members.NewHandler(nil).Routes(r)
	runtimes.NewHandler(nil).Routes(r)

	id := uuid.NewString()
	tests := []struct {
		path   string
		opt_in bool
	}{
		{"/workspaces", true},
		{"/workspaces/" + id + "/projects", true},
		{"/projects/" + id + "/tasks", true},
		{"/conversations", true},
		{"/projects/" + id + "/blockers", true},
		{"/projects/" + id + "/decisions", true},
		{"/decisions/" + id + "/proposals", true},
		{"/workspaces/" + id + "/invitations", false},
		{"/runtimes/register", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			key := uuid.NewString()
			send := func() *httptest.ResponseRecorder {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tt.path, strings.NewReader("{"))
				req.Header.Set(idempotency.Header, key)
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				return rec
			}
			send()
			replayed := send().Header().Get(idempotency.ReplayedHeader) == "true"
			if replayed != tt.opt_in {
				t.Errorf("replayed = %v, want %v", replayed, tt.opt_in)
			}
		})
	}
}
