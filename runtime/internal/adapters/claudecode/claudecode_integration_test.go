//go:build integration

package claudecode

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// These tests drive the real claude CLI and spend model tokens, so they run
// only when KONDUITE_CLAUDE_INTEGRATION=1 and claude is on PATH. They skip
// otherwise; a skip is not a pass.
func requireClaude(t *testing.T) {
	t.Helper()
	if os.Getenv("KONDUITE_CLAUDE_INTEGRATION") != "1" {
		t.Skip("set KONDUITE_CLAUDE_INTEGRATION=1 to run against the real claude CLI")
	}
	if _, err := exec.LookPath(Binary); err != nil {
		t.Skip("claude not on PATH")
	}
}

func realInput(id, content string) adapters.AgentInput {
	return adapters.AgentInput{MessageID: id, DeliveryID: "d-" + id, AgentID: "a1", ConversationID: "c1", Kind: adapters.KindText, Content: content}
}

func TestRealDetect(t *testing.T) {
	requireClaude(t)
	d, err := NewSystem().Detect(context.Background())
	if err != nil {
		t.Fatalf("Detect() error = %v", err)
	}
	if !d.Installed || d.Version == "" || d.Path == "" {
		t.Errorf("Detect() = %+v, want installed with version and path", d)
	}
}

func TestRealRunCompletes(t *testing.T) {
	requireClaude(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a := NewSystem().WithWorkDir(t.TempDir())
	h, err := a.Start(ctx, realInput("m-real", "Reply with exactly the word: pong"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	var out strings.Builder
	var last adapters.ExecutionEvent
	var types []adapters.EventType
	for ev := range h.Events() {
		types = append(types, ev.Type)
		if ev.Type == adapters.EventOutput {
			out.WriteString(ev.Content)
		}
		last = ev
	}
	if last.Type != adapters.EventCompleted {
		t.Fatalf("terminal event = %q (%v), events %v, want completed", last.Type, last.Err, types)
	}
	if !strings.Contains(strings.ToLower(out.String()), "pong") {
		t.Errorf("output = %q, want it to contain pong", out.String())
	}
	if h.SessionID() == "" {
		t.Error("SessionID() is empty after a real run")
	}
}

func TestRealCancel(t *testing.T) {
	requireClaude(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := NewSystem().WithWorkDir(t.TempDir())
	h, err := a.Start(ctx, realInput("m-cancel", "Count from 1 to 500, one number per line, slowly."))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	cancel()
	deadline := time.After(30 * time.Second)
	var last adapters.ExecutionEvent
	for done := false; !done; {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				done = true
				break
			}
			last = ev
		case <-deadline:
			t.Fatal("run did not end within 30s of cancel")
		}
	}
	if last.Type != adapters.EventCanceled {
		t.Errorf("terminal event = %q, want canceled", last.Type)
	}
}

func runToEnd(t *testing.T, h adapters.ExecutionHandle) (string, adapters.ExecutionEvent) {
	t.Helper()
	var out strings.Builder
	var last adapters.ExecutionEvent
	deadline := time.After(2 * time.Minute)
	for {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				return out.String(), last
			}
			if ev.Type == adapters.EventOutput {
				out.WriteString(ev.Content)
			}
			last = ev
		case <-deadline:
			t.Fatal("run did not end within 2m")
		}
	}
}

func TestRealResumeCarriesContext(t *testing.T) {
	requireClaude(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	a := NewSystem().WithWorkDir(t.TempDir())
	h1, err := a.Start(ctx, realInput("m-r1", "Remember the secret word: tangerine. Reply only OK."))
	if err != nil {
		t.Fatalf("first Start() error = %v", err)
	}
	if _, last := runToEnd(t, h1); last.Type != adapters.EventCompleted {
		t.Fatalf("first run terminal = %q (%v), want completed", last.Type, last.Err)
	}
	session := h1.SessionID()
	if session == "" {
		t.Fatal("first run reported no session id")
	}

	in := realInput("m-r2", "What was the secret word? Reply with only the word.")
	in.SessionID = session
	h2, err := a.Start(ctx, in)
	if err != nil {
		t.Fatalf("resume Start() error = %v", err)
	}
	out, last := runToEnd(t, h2)
	if last.Type != adapters.EventCompleted {
		t.Fatalf("resumed run terminal = %q (%v), want completed", last.Type, last.Err)
	}
	if !strings.Contains(strings.ToLower(out), "tangerine") {
		t.Errorf("resumed output = %q, want it to contain tangerine", out)
	}
	if got := h2.SessionID(); got != session {
		t.Errorf("resumed SessionID() = %q, want %q", got, session)
	}
}

func TestRealResumeUnknownSession(t *testing.T) {
	requireClaude(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	in := realInput("m-stale", "hello")
	in.SessionID = "11111111-2222-4333-8444-555555555555"
	h, err := NewSystem().WithWorkDir(t.TempDir()).Start(ctx, in)
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("Start() = (%v, %v), want ErrSessionNotFound", h, err)
	}
}

func TestRealCancelMidRun(t *testing.T) {
	requireClaude(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := NewSystem().WithWorkDir(t.TempDir())
	h, err := a.Start(ctx, realInput("m-cancel-mid", "Write the numbers 1 to 2000, one per line, no commentary."))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	up := time.After(60 * time.Second)
	for h.SessionID() == "" {
		select {
		case <-tick.C:
		case <-up:
			t.Fatal("CLI reported no session within 60s")
		}
	}
	cancel()
	canceledAt := time.Now()
	_, last := runToEnd(t, h)
	if last.Type != adapters.EventCanceled {
		t.Errorf("terminal event = %q, want canceled", last.Type)
	}
	if took := time.Since(canceledAt); took >= DefaultGrace {
		t.Errorf("run ended %v after cancel, want under the %v grace (SIGINT should stop it)", took, DefaultGrace)
	}
}
