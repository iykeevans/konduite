// Package adaptertest is the contract suite every AgentAdapter must pass.
package adaptertest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

const deadline = 5 * time.Second

func input(id string) adapters.AgentInput {
	return adapters.AgentInput{
		MessageID:      id,
		DeliveryID:     "d-" + id,
		AgentID:        "a1",
		ConversationID: "c1",
		Kind:           adapters.KindText,
		Content:        "hello",
	}
}

func drain(t *testing.T, h adapters.ExecutionHandle) []adapters.ExecutionEvent {
	t.Helper()
	var events []adapters.ExecutionEvent
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-timer.C:
			t.Fatalf("events channel not closed within %s", deadline)
		}
	}
}

// Run checks the AgentAdapter contract. newAdapter must return a fresh
// adapter on every call.
func Run(t *testing.T, newAdapter func() adapters.AgentAdapter) {
	t.Helper()

	t.Run("provider is stable and not empty", func(t *testing.T) {
		a := newAdapter()
		p := a.Provider()
		if p == "" {
			t.Fatal("Provider() is empty")
		}
		if again := a.Provider(); again != p {
			t.Errorf("Provider() changed from %q to %q", p, again)
		}
	})

	t.Run("start without a message id fails", func(t *testing.T) {
		_, err := newAdapter().Start(context.Background(), input(""))
		if !errors.Is(err, adapters.ErrMissingMessageID) {
			t.Fatalf("Start() error = %v, want ErrMissingMessageID", err)
		}
	})

	t.Run("one terminal event, last, then the channel closes", func(t *testing.T) {
		h, err := newAdapter().Start(context.Background(), input("m1"))
		if err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		events := drain(t, h)
		if len(events) == 0 {
			t.Fatal("no events")
		}
		terminals := 0
		for i, ev := range events {
			if ev.Type.Terminal() {
				terminals++
				if i != len(events)-1 {
					t.Errorf("terminal event %s at %d of %d, want last", ev.Type, i, len(events))
				}
			}
		}
		if terminals != 1 {
			t.Errorf("terminal events = %d, want 1", terminals)
		}
	})

	t.Run("events carry the execution id, the reply target and a rising seq", func(t *testing.T) {
		h, err := newAdapter().Start(context.Background(), input("m2"))
		if err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		if h.ID() == "" {
			t.Error("ID() is empty")
		}
		last := 0
		for _, ev := range drain(t, h) {
			if ev.ExecutionID != h.ID() {
				t.Errorf("ExecutionID = %q, want %q", ev.ExecutionID, h.ID())
			}
			if ev.InReplyTo != "m2" {
				t.Errorf("InReplyTo = %q, want m2", ev.InReplyTo)
			}
			if ev.Seq <= last {
				t.Errorf("Seq = %d after %d, want increasing", ev.Seq, last)
			}
			last = ev.Seq
		}
	})

	t.Run("a canceled context passed to start returns its error", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := newAdapter().Start(ctx, input("m3"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start() error = %v, want context.Canceled", err)
		}
	})

	t.Run("canceling a running execution reaches a terminal event", func(t *testing.T) {
		a := newAdapter()
		if !a.Capabilities().SupportsCancel {
			t.Skip("adapter does not support cancel")
		}
		ctx, cancel := context.WithCancel(context.Background())
		h, err := a.Start(ctx, input("m4"))
		if err != nil {
			cancel()
			t.Fatalf("Start() error = %v", err)
		}
		cancel()
		events := drain(t, h)
		if n := len(events); n == 0 || !events[n-1].Type.Terminal() {
			t.Fatalf("last event is not terminal: %+v", events)
		}
	})

	t.Run("resume follows the capability", func(t *testing.T) {
		a := newAdapter()
		in := input("m5")
		in.SessionID = "s1"
		h, err := a.Start(context.Background(), in)
		if !a.Capabilities().SupportsResume {
			if !errors.Is(err, adapters.ErrResumeUnsupported) {
				t.Fatalf("Start() error = %v, want ErrResumeUnsupported", err)
			}
			return
		}
		if err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		if h.SessionID() != "s1" {
			t.Errorf("SessionID() = %q, want s1", h.SessionID())
		}
		drain(t, h)
	})

	t.Run("session listing matches the capability", func(t *testing.T) {
		a := newAdapter()
		_, ok := a.(adapters.SessionLister)
		if want := a.Capabilities().SupportsSessionList; ok != want {
			t.Errorf("implements SessionLister = %v, SupportsSessionList = %v", ok, want)
		}
	})

	t.Run("capabilities validate for the wire", func(t *testing.T) {
		if err := newAdapter().Capabilities().Validate(); err != nil {
			t.Errorf("Validate() error = %v", err)
		}
	})

	t.Run("concurrent starts each get their own execution", func(t *testing.T) {
		a := newAdapter()
		const n = 16
		var wg sync.WaitGroup
		ids := make([]string, n)
		for i := range n {
			wg.Go(func() {
				msg := fmt.Sprintf("c%d", i)
				h, err := a.Start(context.Background(), input(msg))
				if err != nil {
					t.Errorf("Start() error = %v", err)
					return
				}
				ids[i] = h.ID()
				for _, ev := range drain(t, h) {
					if ev.InReplyTo != msg {
						t.Errorf("InReplyTo = %q, want %s", ev.InReplyTo, msg)
					}
				}
			})
		}
		wg.Wait()
		seen := map[string]bool{}
		for _, id := range ids {
			if seen[id] {
				t.Errorf("execution id %q reused", id)
			}
			seen[id] = true
		}
	})

	t.Run("detect respects the context", func(t *testing.T) {
		a := newAdapter()
		if _, err := a.Detect(context.Background()); err != nil {
			t.Fatalf("Detect() error = %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := a.Detect(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Detect() with canceled ctx error = %v, want context.Canceled", err)
		}
	})
}
