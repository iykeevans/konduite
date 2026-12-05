// Package supervisor keeps the runtime connected (RT-006). It runs one
// connection after another: fetch a fresh access token, dial, run until the
// connection ends, decide from how it ended whether to reconnect, wait with
// jittered exponential backoff, repeat. Resending what was never acked is the
// server's job on every connect, and the inbox dedupes by frame id, so the
// supervisor carries no delivery state.
package supervisor

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/connection"
)

// ErrReplaced is returned by Run when the server closed the connection
// because another process took over this runtime.
var ErrReplaced = errors.New("another agenthub took over this runtime")

// ErrLoginRequired is returned by Run when the credential no longer works and
// reconnecting cannot help.
var ErrLoginRequired = errors.New("the runtime credential is no longer valid: run agenthub login")

const stableAfter = 30 * time.Second

// Session is one open connection.
type Session interface {
	Run(ctx context.Context) error
	Send(ctx context.Context, f contracts.Frame) error
}

// Clock is the time source, replaceable in tests.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Backoff computes full-jitter exponential delays.
type Backoff struct {
	Base time.Duration
	Max  time.Duration
	// Rand returns a number in [0, 1); nil uses math/rand.
	Rand func() float64
}

// DefaultBackoff starts at 500ms and caps at 30s.
func DefaultBackoff() Backoff { return Backoff{Base: 500 * time.Millisecond, Max: 30 * time.Second} }

// Delay is a random duration between 0 and min(Max, Base*2^attempt).
func (b Backoff) Delay(attempt int) time.Duration {
	ceiling := b.Max
	if attempt < 62 {
		if c := b.Base << attempt; c > 0 && c < ceiling {
			ceiling = c
		}
	}
	rnd := b.Rand
	if rnd == nil {
		rnd = rand.Float64
	}
	return time.Duration(rnd() * float64(ceiling))
}

// Action is what to do after a connection ends.
type Action int

// Reconnect and Stop are the two outcomes of Classify.
const (
	Reconnect Action = iota
	Stop
)

func (a Action) String() string {
	if a == Stop {
		return "stop"
	}
	return "reconnect"
}

// stopError maps a connection result to the error Run returns, or nil to
// reconnect.
func stopError(err error) error {
	if errors.Is(err, ErrLoginRequired) {
		return err
	}
	if errors.Is(err, connection.ErrUnauthorized) {
		return ErrLoginRequired
	}
	var d *connection.Disconnected
	if errors.As(err, &d) {
		switch d.Code {
		case connection.StatusReplaced:
			return ErrReplaced
		case connection.StatusRuntimeNotFound, connection.StatusRevoked:
			return ErrLoginRequired
		}
	}
	return nil
}

// Classify decides what to do with the error a connection ended with.
func Classify(err error) Action {
	if stopError(err) != nil {
		return Stop
	}
	return Reconnect
}

// Options configure New. Dial, Token and Backoff are required.
type Options struct {
	// Dial opens a connection with the given access token. The caller's
	// closure supplies the hello, handler and timings.
	Dial func(ctx context.Context, token string) (Session, error)
	// Token returns a fresh access token. An error wrapping ErrLoginRequired
	// stops the supervisor; any other error is retried with backoff.
	Token   func(ctx context.Context) (string, error)
	Backoff Backoff
	Clock   Clock
	Logger  *slog.Logger
}

// Supervisor owns the reconnect loop and the current session.
type Supervisor struct {
	opts Options

	mu  sync.RWMutex
	cur Session
}

// New returns a Supervisor.
func New(opts Options) *Supervisor {
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Supervisor{opts: opts}
}

// Send sends f on the current session, or returns connection.ErrClosed when
// there is none.
func (s *Supervisor) Send(ctx context.Context, f contracts.Frame) error {
	s.mu.RLock()
	cur := s.cur
	s.mu.RUnlock()
	if cur == nil {
		return connection.ErrClosed
	}
	return cur.Send(ctx, f)
}

func (s *Supervisor) set(c Session) {
	s.mu.Lock()
	s.cur = c
	s.mu.Unlock()
}

// Run connects and reconnects until ctx ends (nil) or the connection ends in a
// way that reconnecting cannot fix (ErrReplaced, ErrLoginRequired).
func (s *Supervisor) Run(ctx context.Context) error {
	defer s.set(nil)
	log := s.opts.Logger
	attempt := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		ran, err := s.once(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if stop := stopError(err); stop != nil {
			return stop
		}
		if ran >= stableAfter {
			attempt = 0
		}
		delay := s.opts.Backoff.Delay(attempt)
		attempt++
		level := slog.LevelWarn
		var d *connection.Disconnected
		if errors.As(err, &d) && d.Code == websocket.StatusPolicyViolation {
			level = slog.LevelError
		}
		log.Log(ctx, level, "disconnected from the server, reconnecting", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-s.opts.Clock.After(delay):
		}
	}
}

func (s *Supervisor) once(ctx context.Context) (time.Duration, error) {
	token, err := s.opts.Token(ctx)
	if err != nil {
		return 0, err
	}
	sess, err := s.opts.Dial(ctx, token)
	if err != nil {
		return 0, err
	}
	s.set(sess)
	defer s.set(nil)
	s.opts.Logger.Info("connected to the server")
	start := s.opts.Clock.Now()
	err = sess.Run(ctx)
	return s.opts.Clock.Now().Sub(start), err
}
