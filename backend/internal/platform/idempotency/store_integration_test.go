//go:build integration

package idempotency_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/dbtest"
	"github.com/iykeevans/konduite/backend/internal/platform/idempotency"
)

func claim(p uuid.UUID, key string, now time.Time) idempotency.Claim {
	return idempotency.Claim{
		PrincipalID: p, Key: key, ClaimID: uuid.New(), Method: "POST", Route: "POST /x",
		RequestHash: []byte("hash"), ExpiresAt: now.Add(time.Hour), Now: now,
	}
}

func TestConcurrentClaimsOfOneKeyHaveOneWinner(t *testing.T) {
	st := idempotency.NewPostgresStore(dbtest.New(t))
	p, now := uuid.New(), time.Now()
	const n = 12
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := st.Claim(t.Context(), claim(p, "k", now))
			if err != nil {
				t.Error(err)
			}
			if ok {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Errorf("winners = %d, want 1", winners.Load())
	}
}

func TestClaimCompleteGetRelease(t *testing.T) {
	st := idempotency.NewPostgresStore(dbtest.New(t))
	p, now := uuid.New(), time.Now()
	c := claim(p, "k", now)
	if ok, err := st.Claim(t.Context(), c); err != nil || !ok {
		t.Fatalf("Claim = %v, %v", ok, err)
	}
	rec, err := st.Get(t.Context(), p, "k")
	if err != nil || rec.Done || rec.Route != "POST /x" || string(rec.RequestHash) != "hash" {
		t.Fatalf("Get in progress = %+v, %v", rec, err)
	}

	want := idempotency.Response{Status: 201, ContentType: "application/json", Body: []byte(`{"data":1}`)}
	if err := st.Complete(t.Context(), p, "k", c.ClaimID, want); err != nil {
		t.Fatal(err)
	}
	rec, err = st.Get(t.Context(), p, "k")
	if err != nil || !rec.Done || rec.Response.Status != 201 || rec.Response.ContentType != "application/json" || string(rec.Response.Body) != `{"data":1}` {
		t.Fatalf("Get done = %+v, %v", rec, err)
	}

	if err := st.Release(t.Context(), p, "k", c.ClaimID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(t.Context(), p, "k"); err != idempotency.ErrNotFound {
		t.Errorf("Get after release = %v, want ErrNotFound", err)
	}
}

func TestAnExpiredClaimCanBeTakenOverAndTheOldOwnerCannotTouchIt(t *testing.T) {
	st := idempotency.NewPostgresStore(dbtest.New(t))
	p, now := uuid.New(), time.Now()
	old := claim(p, "k", now)
	if ok, _ := st.Claim(t.Context(), old); !ok {
		t.Fatal("first claim refused")
	}
	if ok, _ := st.Claim(t.Context(), claim(p, "k", now.Add(30*time.Minute))); ok {
		t.Fatal("claim before expiry succeeded")
	}
	next := claim(p, "k", now.Add(2*time.Hour))
	if ok, err := st.Claim(t.Context(), next); err != nil || !ok {
		t.Fatalf("claim after expiry = %v, %v", ok, err)
	}

	if err := st.Complete(t.Context(), p, "k", old.ClaimID, idempotency.Response{Status: 201}); err != nil {
		t.Fatal(err)
	}
	if err := st.Release(t.Context(), p, "k", old.ClaimID); err != nil {
		t.Fatal(err)
	}
	rec, err := st.Get(t.Context(), p, "k")
	if err != nil || rec.Done {
		t.Errorf("old owner changed the new claim: %+v, %v", rec, err)
	}
}

func TestKeysAreScopedPerPrincipalInTheStore(t *testing.T) {
	st := idempotency.NewPostgresStore(dbtest.New(t))
	now := time.Now()
	for _, p := range []uuid.UUID{uuid.New(), uuid.New()} {
		if ok, err := st.Claim(t.Context(), claim(p, "same", now)); err != nil || !ok {
			t.Errorf("claim for %s = %v, %v", p, ok, err)
		}
	}
}

func TestDeleteExpiredRemovesOnlyExpiredKeys(t *testing.T) {
	st := idempotency.NewPostgresStore(dbtest.New(t))
	p, now := uuid.New(), time.Now()
	for _, key := range []string{"old1", "old2"} {
		c := claim(p, key, now)
		c.ExpiresAt = now.Add(-time.Minute)
		if ok, err := st.Claim(t.Context(), c); err != nil || !ok {
			t.Fatal(ok, err)
		}
	}
	if ok, err := st.Claim(t.Context(), claim(p, "fresh", now)); err != nil || !ok {
		t.Fatal(ok, err)
	}
	n, err := st.DeleteExpired(t.Context(), now)
	if err != nil || n != 2 {
		t.Fatalf("DeleteExpired = %d, %v, want 2", n, err)
	}
	if _, err := st.Get(t.Context(), p, "fresh"); err != nil {
		t.Errorf("fresh key gone: %v", err)
	}
}

func TestConcurrentDuplicateRequestsWriteOneRowThroughTheMiddleware(t *testing.T) {
	pool := dbtest.New(t)
	g, err := idempotency.New(idempotency.NewPostgresStore(pool), idempotency.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var writes atomic.Int32
	h := g.Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writes.Add(1)
		time.Sleep(50 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	p := auth.Principal{Kind: auth.KindUser, ID: uuid.New()}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), p), http.MethodPost, "/x", strings.NewReader(`{}`))
			req.Header.Set(idempotency.Header, "k")
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()
	}
	wg.Wait()
	if writes.Load() != 1 {
		t.Errorf("handler ran %d times, want 1", writes.Load())
	}
}
