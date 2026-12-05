// Package idempotency makes opted-in routes safe to retry. A request that
// carries an Idempotency-Key header claims (principal, key) before the
// handler runs; a retry with the same request gets the stored response, and
// the same key with a different request is refused.
//
// Never opt in a route whose response holds a secret (invitation tokens,
// runtime tokens, ws tickets, Slack connect URLs): the response is stored in
// the database for the retention period.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/platform/errs"
	"github.com/iykeevans/konduite/backend/internal/platform/httpx"
)

const (
	// Header is the request header that opts one request in.
	Header = "Idempotency-Key"
	// ReplayedHeader is set on a response served from the store.
	ReplayedHeader = "Idempotent-Replayed"
	// Retention is how long a key is remembered.
	Retention = 24 * time.Hour
	// PruneInterval is how often the worker deletes expired keys.
	PruneInterval = time.Hour
	// MaxKeyLen is the longest accepted key.
	MaxKeyLen = 255
	// MaxResponseBytes is the largest response that is stored. A larger one
	// releases the key, so a retry runs again.
	MaxResponseBytes = 64 << 10
	maxRequestBytes  = 1 << 20
	retryAfter       = "1"
	claimAttempts    = 3
)

// ErrNotFound is returned by Store.Get for an unknown key.
var ErrNotFound = errors.New("idempotency key not found")

// Claim describes one request trying to own a key.
type Claim struct {
	PrincipalID uuid.UUID
	Key         string
	ClaimID     uuid.UUID
	Method      string
	Route       string
	RequestHash []byte
	ExpiresAt   time.Time
	Now         time.Time
}

// Record is a stored claim.
type Record struct {
	Route       string
	RequestHash []byte
	Done        bool
	Response    Response
}

// Response is what a finished request answered.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
}

// Store persists claims and responses.
type Store interface {
	// Claim reports whether the caller now owns the key: it was free or its
	// previous claim had expired.
	Claim(ctx context.Context, c Claim) (bool, error)
	Get(ctx context.Context, principalID uuid.UUID, key string) (Record, error)
	// Complete and Release act only while claimID still owns the key.
	Complete(ctx context.Context, principalID uuid.UUID, key string, claimID uuid.UUID, r Response) error
	Release(ctx context.Context, principalID uuid.UUID, key string, claimID uuid.UUID) error
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// Options tune a Guard. The zero value is valid.
type Options struct {
	Now            func() time.Time
	Retention      time.Duration
	Logger         *slog.Logger
	MeterProvider  metric.MeterProvider
	NewClaimID     func() uuid.UUID
	completionWait time.Duration
}

// Guard is the middleware factory. A nil *Guard passes every request through,
// so handlers built without one behave as before.
type Guard struct {
	store     Store
	now       func() time.Time
	retention time.Duration
	log       *slog.Logger
	newID     func() uuid.UUID
	wait      time.Duration
	requests  metric.Int64Counter
}

// New returns a Guard backed by store.
func New(store Store, opts Options) (*Guard, error) {
	g := &Guard{store: store, now: opts.Now, retention: opts.Retention, log: opts.Logger, newID: opts.NewClaimID, wait: opts.completionWait}
	if g.now == nil {
		g.now = time.Now
	}
	if g.retention <= 0 {
		g.retention = Retention
	}
	if g.log == nil {
		g.log = slog.Default()
	}
	if g.newID == nil {
		g.newID = uuid.New
	}
	if g.wait <= 0 {
		g.wait = 5 * time.Second
	}
	mp := opts.MeterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	c, err := mp.Meter("konduite/idempotency").Int64Counter("konduite.idempotency.requests",
		metric.WithDescription("Requests that carried an Idempotency-Key, by outcome."))
	if err != nil {
		return nil, err
	}
	g.requests = c
	return g, nil
}

func (g *Guard) count(ctx context.Context, outcome string) {
	g.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// Handler wraps next. Requests without the header, or without a principal,
// pass straight through.
func (g *Guard) Handler(next http.Handler) http.Handler {
	if g == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get(Header)
		p, ok := auth.PrincipalFrom(r.Context())
		if key == "" || !ok {
			next.ServeHTTP(w, r)
			return
		}
		if n := utf8.RuneCountInString(key); n > MaxKeyLen || !utf8.ValidString(key) {
			httpx.Error(w, r, errs.Invalid("invalid Idempotency-Key", map[string]string{Header: "must be at most 255 characters"}))
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
		if err != nil {
			httpx.Error(w, r, errs.Invalid("request body must be at most 1 MiB", nil))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		g.serve(w, r, next, p.ID, key, body)
	})
}

func (g *Guard) serve(w http.ResponseWriter, r *http.Request, next http.Handler, principal uuid.UUID, key string, body []byte) {
	ctx := r.Context()
	route := r.Method + " " + routePattern(r)
	hash := requestHash(r, body)
	claim := Claim{
		PrincipalID: principal, Key: key, ClaimID: g.newID(), Method: r.Method, Route: route,
		RequestHash: hash, ExpiresAt: g.now().Add(g.retention), Now: g.now(),
	}
	for range claimAttempts {
		claimed, err := g.store.Claim(ctx, claim)
		if err != nil {
			httpx.Error(w, r, err)
			return
		}
		if claimed {
			g.count(ctx, "claimed")
			g.run(w, r, next, claim)
			return
		}
		rec, err := g.store.Get(ctx, principal, key)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			httpx.Error(w, r, err)
			return
		}
		g.answer(w, r, rec, route, hash)
		return
	}
	g.inProgress(w, r)
}

func (g *Guard) answer(w http.ResponseWriter, r *http.Request, rec Record, route string, hash []byte) {
	ctx := r.Context()
	switch {
	case rec.Route != route || !bytes.Equal(rec.RequestHash, hash):
		g.count(ctx, "reused")
		httpx.Error(w, r, errs.IdempotencyKeyReused("Idempotency-Key was already used with a different request"))
	case !rec.Done:
		g.inProgress(w, r)
	default:
		g.count(ctx, "replayed")
		if rec.Response.ContentType != "" {
			w.Header().Set("Content-Type", rec.Response.ContentType)
		}
		w.Header().Set(ReplayedHeader, "true")
		w.WriteHeader(rec.Response.Status)
		_, _ = w.Write(rec.Response.Body)
	}
}

func (g *Guard) inProgress(w http.ResponseWriter, r *http.Request) {
	g.count(r.Context(), "in_progress")
	w.Header().Set("Retry-After", retryAfter)
	httpx.Fail(w, http.StatusConflict, "idempotency_in_progress", "a request with this Idempotency-Key is still being processed", nil)
}

func (g *Guard) run(w http.ResponseWriter, r *http.Request, next http.Handler, c Claim) {
	rec := &recorder{ResponseWriter: w, status: http.StatusOK}
	finished := false
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), g.wait)
		defer cancel()
		if finished && rec.status < http.StatusInternalServerError && !rec.overflow {
			err := g.store.Complete(ctx, c.PrincipalID, c.Key, c.ClaimID, Response{
				Status: rec.status, ContentType: rec.Header().Get("Content-Type"), Body: rec.body.Bytes(),
			})
			if err == nil {
				return
			}
			g.log.ErrorContext(ctx, "store idempotent response", "error", err)
		}
		g.count(ctx, "released")
		if err := g.store.Release(ctx, c.PrincipalID, c.Key, c.ClaimID); err != nil {
			g.log.ErrorContext(ctx, "release idempotency key", "error", err)
		}
	}()
	next.ServeHTTP(rec, r)
	finished = true
}

func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	return r.URL.Path
}

// requestHash covers everything that makes two requests the same: method,
// the concrete path (so {id} values count), query and body.
func requestHash(r *http.Request, body []byte) []byte {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(r.Method), []byte(r.URL.Path), []byte(r.URL.RawQuery), body} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write(part)
	}
	return h.Sum(nil)
}

type recorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	body        bytes.Buffer
	overflow    bool
}

func (r *recorder) WriteHeader(status int) {
	if !r.wroteHeader {
		r.wroteHeader = true
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wroteHeader = true
	if r.body.Len()+len(b) > MaxResponseBytes {
		r.overflow = true
	} else {
		r.body.Write(b)
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// RunPruner deletes expired keys every interval until ctx ends. A failed
// prune is logged and retried on the next tick.
func RunPruner(ctx context.Context, s Store, interval time.Duration, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			n, err := s.DeleteExpired(ctx, time.Now())
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				logger.Error("idempotency prune failed", "error", err)
				continue
			}
			if n > 0 {
				logger.Info("expired idempotency keys deleted", "count", n)
			}
		}
	}
}
