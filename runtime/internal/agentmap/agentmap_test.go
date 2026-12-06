package agentmap_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/agentmap"
)

type source struct {
	agents []agentmap.Agent
	err    error
	calls  int
}

func (s *source) list(context.Context) ([]agentmap.Agent, error) {
	s.calls++
	return s.agents, s.err
}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func TestResolve(t *testing.T) {
	claude := agentmap.Agent{ID: "a1", Provider: "claude", Name: "main"}
	codex := agentmap.Agent{ID: "a2", Provider: "codex", Name: "main"}
	boom := errors.New("boom")

	tests := []struct {
		name      string
		initial   []agentmap.Agent
		later     []agentmap.Agent
		srvErr    error
		id        string
		want      agentmap.Agent
		wantErr   error
		wantCalls int
	}{
		{name: "known agent", initial: []agentmap.Agent{claude, codex}, id: "a2", want: codex, wantCalls: 1},
		{name: "unknown agent", initial: []agentmap.Agent{claude}, id: "zz", wantErr: agentmap.ErrUnknownAgent, wantCalls: 1},
		{name: "registered after connect, refreshed on miss", initial: []agentmap.Agent{claude}, later: []agentmap.Agent{claude, codex}, id: "a2", want: codex, wantCalls: 2},
		{name: "still unknown after refresh", initial: []agentmap.Agent{claude}, later: []agentmap.Agent{claude}, id: "a2", wantErr: agentmap.ErrUnknownAgent, wantCalls: 2},
		{name: "source failure is returned", srvErr: boom, id: "a1", wantErr: boom, wantCalls: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := &source{agents: tc.initial, err: tc.srvErr}
			clk := &clock{now: time.Unix(1000, 0)}
			r := agentmap.New(src.list, agentmap.WithClock(clk.Now), agentmap.WithMinRefresh(time.Second))
			if tc.later != nil {
				if _, err := r.Resolve(context.Background(), "a1"); err != nil {
					t.Fatal(err)
				}
				src.agents = tc.later
				clk.now = clk.now.Add(time.Minute)
			}
			got, err := r.Resolve(context.Background(), tc.id)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
			if src.calls != tc.wantCalls {
				t.Fatalf("calls = %d want %d", src.calls, tc.wantCalls)
			}
		})
	}
}

func TestHitDoesNotCallSource(t *testing.T) {
	src := &source{agents: []agentmap.Agent{{ID: "a1", Provider: "claude", Name: "main"}}}
	r := agentmap.New(src.list)
	for range 3 {
		if _, err := r.Resolve(context.Background(), "a1"); err != nil {
			t.Fatal(err)
		}
	}
	if src.calls != 1 {
		t.Fatalf("calls = %d want 1", src.calls)
	}
}

func TestMissRefreshIsRateLimited(t *testing.T) {
	src := &source{}
	clk := &clock{now: time.Unix(1000, 0)}
	r := agentmap.New(src.list, agentmap.WithClock(clk.Now), agentmap.WithMinRefresh(time.Minute))
	for range 5 {
		if _, err := r.Resolve(context.Background(), "nope"); !errors.Is(err, agentmap.ErrUnknownAgent) {
			t.Fatalf("err = %v", err)
		}
	}
	if src.calls != 1 {
		t.Fatalf("calls = %d want 1 within the window", src.calls)
	}
	clk.now = clk.now.Add(2 * time.Minute)
	_, _ = r.Resolve(context.Background(), "nope")
	if src.calls != 2 {
		t.Fatalf("calls = %d want 2 after the window", src.calls)
	}
}
