package supervisor_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/supervisor"
)

const wait = 5 * time.Second

func disc(code websocket.StatusCode) error {
	return &connection.Disconnected{Code: code, Err: errors.New("closed")}
}

func TestBackoffDelay(t *testing.T) {
	b := supervisor.Backoff{Base: 500 * time.Millisecond, Max: 30 * time.Second}
	tests := []struct {
		attempt int
		rnd     float64
		want    time.Duration
	}{
		{0, 1, 500 * time.Millisecond},
		{1, 1, time.Second},
		{2, 1, 2 * time.Second},
		{5, 1, 16 * time.Second},
		{6, 1, 30 * time.Second},
		{60, 1, 30 * time.Second},
		{2, 0.5, time.Second},
		{2, 0, 0},
	}
	for _, tc := range tests {
		b.Rand = func() float64 { return tc.rnd }
		if got := b.Delay(tc.attempt); got != tc.want {
			t.Errorf("Delay(%d) with jitter %v = %v, want %v", tc.attempt, tc.rnd, got, tc.want)
		}
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want supervisor.Action
	}{
		{"server going away", disc(websocket.StatusGoingAway), supervisor.Reconnect},
		{"server error", disc(websocket.StatusInternalError), supervisor.Reconnect},
		{"hello timeout", disc(connection.StatusHelloTimeout), supervisor.Reconnect},
		{"connection lost", disc(-1), supervisor.Reconnect},
		{"policy violation", disc(websocket.StatusPolicyViolation), supervisor.Reconnect},
		{"replaced", disc(connection.StatusReplaced), supervisor.Stop},
		{"runtime gone", disc(connection.StatusRuntimeNotFound), supervisor.Stop},
		{"revoked", disc(connection.StatusRevoked), supervisor.Stop},
		{"wrapped revoked", fmt.Errorf("x: %w", disc(connection.StatusRevoked)), supervisor.Stop},
		{"token refused", connection.ErrUnauthorized, supervisor.Stop},
		{"handler error", errors.New("record frame"), supervisor.Reconnect},
		{"dial error", errors.New("connection refused"), supervisor.Reconnect},
	}
	for _, tc := range tests {
		if got := supervisor.Classify(tc.err); got != tc.want {
			t.Errorf("%s: Classify = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStopErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"replaced", disc(connection.StatusReplaced), supervisor.ErrReplaced},
		{"runtime gone", disc(connection.StatusRuntimeNotFound), supervisor.ErrLoginRequired},
		{"revoked", disc(connection.StatusRevoked), supervisor.ErrLoginRequired},
		{"token refused", connection.ErrUnauthorized, supervisor.ErrLoginRequired},
	}
	for _, tc := range tests {
		r := newRig(t)
		r.dials <- dialResult{sess: r.session(tc.err)}
		if err := r.run(t); !errors.Is(err, tc.want) {
			t.Errorf("%s: Run = %v, want %v", tc.name, err, tc.want)
		}
		if r.dialed() != 1 {
			t.Errorf("%s: dialled %d times, want 1", tc.name, r.dialed())
		}
	}
}

func TestDialTokenRefusedStopsWithoutRedial(t *testing.T) {
	r := newRig(t)
	r.dials <- dialResult{err: connection.ErrUnauthorized}
	if err := r.run(t); !errors.Is(err, supervisor.ErrLoginRequired) {
		t.Fatalf("Run = %v, want ErrLoginRequired", err)
	}
	if r.dialed() != 1 {
		t.Errorf("dialled %d times, want 1", r.dialed())
	}
}

func TestTokenLoginErrorStops(t *testing.T) {
	r := newRig(t)
	r.tokenErr = supervisor.ErrLoginRequired
	if err := r.run(t); !errors.Is(err, supervisor.ErrLoginRequired) {
		t.Fatalf("Run = %v, want ErrLoginRequired", err)
	}
	if r.dialed() != 0 {
		t.Errorf("dialled %d times without a token", r.dialed())
	}
}

func TestEveryDialGetsAFreshToken(t *testing.T) {
	r := newRig(t)
	for range 3 {
		r.dials <- dialResult{sess: r.session(disc(websocket.StatusGoingAway))}
	}
	r.dials <- dialResult{sess: r.session(disc(connection.StatusReplaced))}
	_ = r.run(t)
	got := r.tokensSeen()
	want := []string{"tok-1", "tok-2", "tok-3", "tok-4"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("dial tokens = %v, want %v", got, want)
	}
}

func TestBackoffGrowsWhileSessionsDieYoungAndResetsAfterAStableOne(t *testing.T) {
	r := newRig(t)
	young := func() *fakeSession { return r.session(disc(websocket.StatusGoingAway)) }
	stable := r.session(disc(websocket.StatusGoingAway))
	stable.lives = 31 * time.Second
	for _, s := range []*fakeSession{young(), young(), young(), stable, young()} {
		r.dials <- dialResult{sess: s}
	}
	r.dials <- dialResult{sess: r.session(disc(connection.StatusReplaced))}
	_ = r.run(t)

	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 500 * time.Millisecond, time.Second}
	if got := r.waits(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("waits = %v, want %v", got, want)
	}
}

func TestDialFailuresBackOffToo(t *testing.T) {
	r := newRig(t)
	r.dials <- dialResult{err: errors.New("connection refused")}
	r.dials <- dialResult{err: errors.New("connection refused")}
	r.dials <- dialResult{sess: r.session(disc(connection.StatusReplaced))}
	_ = r.run(t)
	want := []time.Duration{500 * time.Millisecond, time.Second}
	if got := r.waits(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("waits = %v, want %v", got, want)
	}
}

func TestTransientTokenErrorRetries(t *testing.T) {
	r := newRig(t)
	r.tokenErrs = []error{errors.New("network down")}
	r.dials <- dialResult{sess: r.session(disc(connection.StatusReplaced))}
	_ = r.run(t)
	if got := r.waits(); len(got) != 1 {
		t.Errorf("waits = %v, want one backoff", got)
	}
}

func TestCancelDuringBackoffReturnsNil(t *testing.T) {
	r := newRig(t)
	r.clock.hold = true
	r.dials <- dialResult{sess: r.session(disc(websocket.StatusGoingAway))}
	done := r.start()
	select {
	case <-r.clock.asked:
	case <-time.After(wait):
		t.Fatal("never backed off")
	}
	r.cancel()
	if err := result(t, done); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if r.dialed() != 1 {
		t.Errorf("dialled %d times", r.dialed())
	}
}

func TestCancelDuringRunEndsTheSessionAndReturnsNil(t *testing.T) {
	r := newRig(t)
	s := r.session(nil)
	s.block = true
	r.dials <- dialResult{sess: s}
	done := r.start()
	<-s.running
	r.cancel()
	if err := result(t, done); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if !s.sawCancel() {
		t.Error("session context was not cancelled")
	}
}

func TestSendFollowsTheCurrentSession(t *testing.T) {
	r := newRig(t)
	if err := r.sup.Send(t.Context(), contracts.Frame{}); !errors.Is(err, connection.ErrClosed) {
		t.Fatalf("Send before any session = %v, want ErrClosed", err)
	}
	first := r.session(disc(websocket.StatusGoingAway))
	first.block = true
	second := r.session(nil)
	second.block = true
	r.dials <- dialResult{sess: first}
	r.dials <- dialResult{sess: second}
	done := r.start()

	<-first.running
	_ = r.sup.Send(t.Context(), contracts.Frame{ID: "a"})
	first.release <- struct{}{}
	<-second.running
	_ = r.sup.Send(t.Context(), contracts.Frame{ID: "b"})
	r.cancel()
	_ = result(t, done)

	if got := first.sentIDs(); fmt.Sprint(got) != "[a]" {
		t.Errorf("first session sent %v, want [a]", got)
	}
	if got := second.sentIDs(); fmt.Sprint(got) != "[b]" {
		t.Errorf("second session sent %v, want [b]", got)
	}
	if err := r.sup.Send(t.Context(), contracts.Frame{}); !errors.Is(err, connection.ErrClosed) {
		t.Errorf("Send after Run = %v, want ErrClosed", err)
	}
}

type dialResult struct {
	sess *fakeSession
	err  error
}

type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	hold  bool
	asked chan time.Duration
	log   []time.Duration
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	c.log = append(c.log, d)
	hold, now := c.hold, c.now
	c.mu.Unlock()
	select {
	case c.asked <- d:
	default:
	}
	ch := make(chan time.Time, 1)
	if !hold {
		ch <- now
	}
	return ch
}

type rig struct {
	sup    *supervisor.Supervisor
	clock  *fakeClock
	dials  chan dialResult
	cancel context.CancelFunc
	ctx    context.Context

	mu        sync.Mutex
	tokenErr  error
	tokenErrs []error
	n         int
	tokens    []string
	count     int
}

type fakeSession struct {
	rig     *rig
	result  error
	lives   time.Duration
	block   bool
	running chan struct{}
	release chan struct{}

	mu       sync.Mutex
	sent     []string
	canceled bool
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{dials: make(chan dialResult, 16)}
	r.clock = &fakeClock{now: time.Unix(1000, 0), asked: make(chan time.Duration, 64)}
	r.ctx, r.cancel = context.WithCancel(t.Context())
	t.Cleanup(r.cancel)
	r.sup = supervisor.New(supervisor.Options{
		Token: func(context.Context) (string, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.tokenErr != nil {
				return "", r.tokenErr
			}
			if len(r.tokenErrs) > 0 {
				err := r.tokenErrs[0]
				r.tokenErrs = r.tokenErrs[1:]
				return "", err
			}
			r.n++
			return fmt.Sprintf("tok-%d", r.n), nil
		},
		Dial: func(_ context.Context, token string) (supervisor.Session, error) {
			r.mu.Lock()
			r.tokens = append(r.tokens, token)
			r.count++
			r.mu.Unlock()
			select {
			case d := <-r.dials:
				if d.err != nil {
					return nil, d.err
				}
				return d.sess, nil
			default:
				r.cancel()
				return nil, errors.New("test ran out of scripted dials")
			}
		},
		Backoff: supervisor.Backoff{Base: 500 * time.Millisecond, Max: 30 * time.Second, Rand: func() float64 { return 1 }},
		Clock:   r.clock,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return r
}

func (r *rig) session(result error) *fakeSession {
	return &fakeSession{rig: r, result: result, running: make(chan struct{}, 1), release: make(chan struct{}, 1)}
}

func (r *rig) start() <-chan error {
	done := make(chan error, 1)
	go func() { done <- r.sup.Run(r.ctx) }()
	return done
}

func (r *rig) run(t *testing.T) error {
	t.Helper()
	return result(t, r.start())
}

func (r *rig) dialed() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func (r *rig) tokensSeen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.tokens...)
}

func (r *rig) waits() []time.Duration {
	r.clock.mu.Lock()
	defer r.clock.mu.Unlock()
	return append([]time.Duration(nil), r.clock.log...)
}

func result(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(wait):
		t.Fatal("Run did not return")
		return nil
	}
}

func (s *fakeSession) Run(ctx context.Context) error {
	s.running <- struct{}{}
	s.rig.clock.advance(s.lives)
	if s.block {
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.canceled = true
			s.mu.Unlock()
			return nil
		case <-s.release:
		}
	}
	return s.result
}

func (s *fakeSession) Send(_ context.Context, f contracts.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, f.ID)
	return nil
}

func (s *fakeSession) sentIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent...)
}

func (s *fakeSession) sawCancel() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canceled
}
