package idempotency_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
)

type memStore struct {
	mu   sync.Mutex
	rows map[[2]string]*row
}

type row struct {
	claim idempotency.Claim
	done  bool
	resp  idempotency.Response
}

func newMemStore() *memStore { return &memStore{rows: map[[2]string]*row{}} }

func k(p uuid.UUID, key string) [2]string { return [2]string{p.String(), key} }

func (m *memStore) Claim(_ context.Context, c idempotency.Claim) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[k(c.PrincipalID, c.Key)]; ok && r.claim.ExpiresAt.After(c.Now) {
		return false, nil
	}
	m.rows[k(c.PrincipalID, c.Key)] = &row{claim: c}
	return true, nil
}

func (m *memStore) Get(_ context.Context, p uuid.UUID, key string) (idempotency.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[k(p, key)]
	if !ok {
		return idempotency.Record{}, idempotency.ErrNotFound
	}
	return idempotency.Record{Route: r.claim.Route, RequestHash: r.claim.RequestHash, Done: r.done, Response: r.resp}, nil
}

func (m *memStore) Complete(_ context.Context, p uuid.UUID, key string, claim uuid.UUID, resp idempotency.Response) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[k(p, key)]; ok && r.claim.ClaimID == claim {
		r.done, r.resp = true, resp
	}
	return nil
}

func (m *memStore) Release(_ context.Context, p uuid.UUID, key string, claim uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[k(p, key)]; ok && r.claim.ClaimID == claim {
		delete(m.rows, k(p, key))
	}
	return nil
}

func (m *memStore) DeleteExpired(context.Context, time.Time) (int64, error) { return 0, nil }

type env struct {
	h     http.Handler
	calls atomic.Int32
	store *memStore
	// respond decides what the wrapped handler answers.
	respond func(w http.ResponseWriter, r *http.Request)
}

func newEnv(t *testing.T, principal *auth.Principal) *env {
	t.Helper()
	e := &env{store: newMemStore()}
	e.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"n":` + string(rune('0'+e.calls.Load())) + `}}`))
	}
	g, err := idempotency.New(e.store, idempotency.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if principal != nil {
				req = req.WithContext(auth.WithPrincipal(req.Context(), *principal))
			}
			next.ServeHTTP(w, req)
		})
	})
	r.With(g.Handler).Post("/things/{id}", func(w http.ResponseWriter, req *http.Request) {
		e.calls.Add(1)
		e.respond(w, req)
	})
	e.h = r
	return e
}

func (e *env) post(t *testing.T, path, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set(idempotency.Header, key)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func user() *auth.Principal { return &auth.Principal{Kind: auth.KindUser, ID: uuid.New()} }

func TestRequestsWithoutAKeyOrPrincipalPassThrough(t *testing.T) {
	e := newEnv(t, user())
	e.post(t, "/things/1", "", `{}`)
	e.post(t, "/things/1", "", `{}`)
	if got := e.calls.Load(); got != 2 {
		t.Errorf("handler calls without a key = %d, want 2", got)
	}

	anon := newEnv(t, nil)
	anon.post(t, "/things/1", "k", `{}`)
	anon.post(t, "/things/1", "k", `{}`)
	if got := anon.calls.Load(); got != 2 {
		t.Errorf("handler calls without a principal = %d, want 2", got)
	}
}

func TestANilGuardPassesThrough(t *testing.T) {
	var g *idempotency.Guard
	called := false
	g.Handler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil))
	if !called {
		t.Error("nil guard did not call the handler")
	}
}

func TestARetryGetsTheStoredResponseWithoutRunningTheHandler(t *testing.T) {
	e := newEnv(t, user())
	first := e.post(t, "/things/1", "k1", `{"a":1}`)
	again := e.post(t, "/things/1", "k1", `{"a":1}`)

	if e.calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", e.calls.Load())
	}
	if first.Header().Get(idempotency.ReplayedHeader) != "" {
		t.Error("first response is marked replayed")
	}
	if again.Code != http.StatusCreated || again.Body.String() != first.Body.String() ||
		again.Header().Get("Content-Type") != "application/json" ||
		again.Header().Get(idempotency.ReplayedHeader) != "true" {
		t.Errorf("replay = %d %q %v, want the first response marked replayed", again.Code, again.Body, again.Header())
	}
}

func TestAKeyReusedForADifferentRequestIsRefused(t *testing.T) {
	tests := []struct {
		name, path, body string
	}{
		{"different body", "/things/1", `{"a":2}`},
		{"different path value", "/things/2", `{"a":1}`},
		{"different query", "/things/1?x=1", `{"a":1}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, user())
			e.post(t, "/things/1", "k", `{"a":1}`)
			rec := e.post(t, tt.path, "k", tt.body)
			if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"idempotency_key_reused"`) {
				t.Errorf("response = %d %s, want 422 idempotency_key_reused", rec.Code, rec.Body)
			}
			if e.calls.Load() != 1 {
				t.Errorf("handler calls = %d, want 1", e.calls.Load())
			}
		})
	}
}

func TestADuplicateWhileTheFirstIsRunningGets409WithRetryAfter(t *testing.T) {
	e := newEnv(t, user())
	started, release := make(chan struct{}), make(chan struct{})
	e.respond = func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusCreated)
	}
	done := make(chan *httptest.ResponseRecorder)
	go func() { done <- e.post(t, "/things/1", "k", `{}`) }()
	<-started

	dup := e.post(t, "/things/1", "k", `{}`)
	if dup.Code != http.StatusConflict || dup.Header().Get("Retry-After") == "" ||
		!strings.Contains(dup.Body.String(), `"idempotency_in_progress"`) {
		t.Errorf("duplicate = %d %v %s, want 409 with Retry-After", dup.Code, dup.Header(), dup.Body)
	}
	close(release)
	if first := <-done; first.Code != http.StatusCreated {
		t.Errorf("first status = %d", first.Code)
	}
	if again := e.post(t, "/things/1", "k", `{}`); again.Code != http.StatusCreated || again.Header().Get(idempotency.ReplayedHeader) != "true" {
		t.Errorf("retry after completion = %d %v, want the replay", again.Code, again.Header())
	}
}

func TestServerErrorsAndPanicsReleaseTheKey(t *testing.T) {
	tests := []struct {
		name    string
		respond func(w http.ResponseWriter, r *http.Request)
	}{
		{"500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }},
		{"503", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }},
		{"panic", func(http.ResponseWriter, *http.Request) { panic("boom") }},
		{"response over the storage limit", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte("x"), idempotency.MaxResponseBytes+1))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, user())
			e.respond = tt.respond
			func() {
				defer func() { _ = recover() }()
				e.post(t, "/things/1", "k", `{}`)
			}()
			e.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) }
			rec := e.post(t, "/things/1", "k", `{}`)
			if e.calls.Load() != 2 || rec.Code != http.StatusCreated || rec.Header().Get(idempotency.ReplayedHeader) != "" {
				t.Errorf("calls = %d, retry = %d %v; want the retry to run the handler", e.calls.Load(), rec.Code, rec.Header())
			}
		})
	}
}

func TestClientErrorsAreStoredAndReplayed(t *testing.T) {
	e := newEnv(t, user())
	e.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnprocessableEntity) }
	e.post(t, "/things/1", "k", `{}`)
	rec := e.post(t, "/things/1", "k", `{}`)
	if e.calls.Load() != 1 || rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("calls = %d, retry status = %d, want 1 and 422 replayed", e.calls.Load(), rec.Code)
	}
}

func TestKeysAreScopedPerPrincipal(t *testing.T) {
	st := newMemStore()
	g, err := idempotency.New(st, idempotency.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	h := g.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	send := func(p auth.Principal) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), http.MethodPost, "/x", strings.NewReader(`{}`))
		req.Header.Set(idempotency.Header, "shared")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	a, b := *user(), *user()
	send(a)
	if rec := send(b); calls.Load() != 2 || rec.Header().Get(idempotency.ReplayedHeader) != "" {
		t.Errorf("another principal's request was served from the first's key (calls %d)", calls.Load())
	}
	send(a)
	if calls.Load() != 2 {
		t.Errorf("same principal retry ran the handler again (calls %d)", calls.Load())
	}
}

func TestAnExpiredClaimIsTakenOver(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st := newMemStore()
	g, err := idempotency.New(st, idempotency.Options{Now: func() time.Time { return now }, Retention: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	h := g.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	p := *user()
	send := func() {
		req := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), http.MethodPost, "/x", strings.NewReader(`{}`))
		req.Header.Set(idempotency.Header, "k")
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	send()
	now = now.Add(2 * time.Hour)
	send()
	if calls.Load() != 2 {
		t.Errorf("calls = %d, want 2 after the key expired", calls.Load())
	}
}

func TestInvalidKeysAreRefused(t *testing.T) {
	e := newEnv(t, user())
	rec := e.post(t, "/things/1", strings.Repeat("k", idempotency.MaxKeyLen+1), `{}`)
	if rec.Code != http.StatusUnprocessableEntity || e.calls.Load() != 0 {
		t.Errorf("long key = %d (calls %d), want 422 without running the handler", rec.Code, e.calls.Load())
	}
}

func TestConcurrentDuplicatesRunTheHandlerOnce(t *testing.T) {
	e := newEnv(t, user())
	release := make(chan struct{})
	e.respond = func(w http.ResponseWriter, _ *http.Request) {
		<-release
		w.WriteHeader(http.StatusCreated)
	}
	const n = 8
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- e.post(t, "/things/1", "k", `{}`).Code
		}()
	}
	for len(codes) < n-1 {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()
	close(codes)
	created, conflicts := 0, 0
	for c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicts++
		}
	}
	if e.calls.Load() != 1 || created != 1 || conflicts != n-1 {
		t.Errorf("calls %d, created %d, conflicts %d; want 1, 1, %d", e.calls.Load(), created, conflicts, n-1)
	}
}
