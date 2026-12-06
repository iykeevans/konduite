package execution_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/execution"
)

type post struct {
	in      adapters.AgentInput
	content string
	key     string
}

type posts struct {
	mu  sync.Mutex
	err error
	got chan post
}

func newPosts() *posts { return &posts{got: make(chan post, 8)} }

func (p *posts) send(_ context.Context, in adapters.AgentInput, content, key string) error {
	p.mu.Lock()
	err := p.err
	p.mu.Unlock()
	p.got <- post{in, content, key}
	return err
}

func (p *posts) next(t *testing.T) post {
	t.Helper()
	select {
	case v := <-p.got:
		return v
	case <-time.After(wait):
		t.Fatal("no summary posted")
		return post{}
	}
}

func (p *posts) none(t *testing.T) {
	t.Helper()
	select {
	case v := <-p.got:
		t.Fatalf("unexpected summary %q", v.content)
	case <-time.After(100 * time.Millisecond):
	}
}

// scripted ends every run with the given events.
type scripted struct{ events []adapters.ExecutionEvent }

func (scripted) Provider() string { return "echo" }
func (scripted) Detect(context.Context) (adapters.Detection, error) {
	return adapters.Detection{}, nil
}
func (scripted) Capabilities() adapters.Capabilities { return adapters.Capabilities{} }

type scriptedHandle struct{ ch chan adapters.ExecutionEvent }

func (scriptedHandle) ID() string                               { return "s1" }
func (scriptedHandle) SessionID() string                        { return "" }
func (h scriptedHandle) Events() <-chan adapters.ExecutionEvent { return h.ch }

func (s scripted) Start(context.Context, adapters.AgentInput) (adapters.ExecutionHandle, error) {
	ch := make(chan adapters.ExecutionEvent, len(s.events))
	for i, e := range s.events {
		e.Seq = i + 1
		ch <- e
	}
	close(ch)
	return scriptedHandle{ch}, nil
}

func summaryDispatcher(t *testing.T, ad adapters.AgentAdapter, p *posts) *execution.Dispatcher {
	t.Helper()
	runCtx, stop := context.WithCancel(context.Background())
	d := execution.New(execution.Options{
		Resolver: resolver(known),
		Adapters: map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: ad},
		Mode:     execution.ModeAuto,
		Run:      runCtx,
		Logger:   discard,
		Post:     p.send,
	})
	t.Cleanup(func() { stop(); d.Wait() })
	return d
}

func TestSucceededRunPostsOneSummaryWithResult(t *testing.T) {
	p := newPosts()
	d := summaryDispatcher(t, echo.New(), p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	got := p.next(t)
	if got.in.MessageID != "m1" || got.in.AgentID != known.ID || got.in.ConversationID != "conv-1" {
		t.Fatalf("summary for %+v, want m1/%s in conv-1", got.in, known.ID)
	}
	if !strings.HasPrefix(got.content, "Succeeded") || !strings.Contains(got.content, "do the thing") {
		t.Fatalf("summary %q should say it succeeded and carry the result", got.content)
	}
	if got.key == "" {
		t.Fatal("summary has no idempotency key")
	}
	p.none(t)
}

func TestSummaryKeyIsStableForTheSameRun(t *testing.T) {
	key := func() string {
		p := newPosts()
		d := summaryDispatcher(t, echo.New(), p)
		if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
			t.Fatal(err)
		}
		return p.next(t).key
	}
	if a, b := key(), key(); a != b {
		t.Fatalf("keys %s and %s differ for one delivery", a, b)
	}
}

func TestFailedStartPostsFailedSummaryWithoutErrorText(t *testing.T) {
	p := newPosts()
	d := summaryDispatcher(t, failingAdapter{}, p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err == nil {
		t.Fatal("Dispatch succeeded, want the start error")
	}
	got := p.next(t)
	if !strings.HasPrefix(got.content, "Failed") || strings.Contains(got.content, "cannot start") {
		t.Fatalf("summary %q: want Failed and no error text", got.content)
	}
}

func TestFailedRunPostsFailedWithoutResultOrError(t *testing.T) {
	p := newPosts()
	d := summaryDispatcher(t, scripted{[]adapters.ExecutionEvent{
		{Type: adapters.EventOutput, Content: "half done"},
		{Type: adapters.EventFailed, Err: errors.New("secret-token-123")},
	}}, p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	got := p.next(t)
	if !strings.HasPrefix(got.content, "Failed") || strings.Contains(got.content, "secret-token-123") {
		t.Fatalf("summary %q: want Failed and no error text", got.content)
	}
}

func TestCancelledRunPostsCancelled(t *testing.T) {
	p := newPosts()
	d := summaryDispatcher(t, scripted{[]adapters.ExecutionEvent{{Type: adapters.EventCanceled}}}, p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	if got := p.next(t); !strings.HasPrefix(got.content, "Cancelled") {
		t.Fatalf("summary %q, want Cancelled", got.content)
	}
}

func TestLongResultIsCut(t *testing.T) {
	p := newPosts()
	d := summaryDispatcher(t, scripted{[]adapters.ExecutionEvent{
		{Type: adapters.EventOutput, Content: strings.Repeat("é", 5000)},
		{Type: adapters.EventCompleted},
	}}, p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	got := p.next(t)
	if n := len([]rune(got.content)); n > execution.MaxSummaryRunes {
		t.Fatalf("summary is %d runes, limit %d", n, execution.MaxSummaryRunes)
	}
}

func TestLastOutputIsTheResult(t *testing.T) {
	p := newPosts()
	d := summaryDispatcher(t, scripted{[]adapters.ExecutionEvent{
		{Type: adapters.EventOutput, Content: "first"},
		{Type: adapters.EventOutput, Content: "final answer"},
		{Type: adapters.EventCompleted},
	}}, p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	got := p.next(t)
	if !strings.Contains(got.content, "final answer") || strings.Contains(got.content, "first") {
		t.Fatalf("summary %q should carry only the last output", got.content)
	}
}

func TestPostFailureDoesNotBreakTheRun(t *testing.T) {
	p := newPosts()
	p.err = errors.New("offline")
	e := echo.New()
	d := summaryDispatcher(t, e, p)
	if err := d.Dispatch(context.Background(), deliver(t, "f1", known.ID)); err != nil {
		t.Fatal(err)
	}
	p.next(t)
	d.Wait()
	if e.Invocations("m1") != 1 {
		t.Fatalf("invocations %d, want 1", e.Invocations("m1"))
	}
}
