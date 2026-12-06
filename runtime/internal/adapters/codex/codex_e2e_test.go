//go:build integration

package codex

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// TestRealCodexRunAndResume drives the installed codex CLI through one run and
// one resume. It spends model tokens and needs a logged-in CLI, so it runs only
// when KONDUITE_CODEX_E2E=1 and codex is on PATH. It is skipped, never faked.
func TestRealCodexRunAndResume(t *testing.T) {
	if os.Getenv("KONDUITE_CODEX_E2E") != "1" {
		t.Skip("set KONDUITE_CODEX_E2E=1 to run against the real codex CLI")
	}
	if _, err := exec.LookPath(binary); err != nil {
		t.Skip("codex not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	a := NewExec()

	workDir := t.TempDir()
	if out, err := exec.Command("git", "-C", workDir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	run := func(in adapters.AgentInput) (adapters.ExecutionHandle, []adapters.ExecutionEvent) {
		h, err := a.Start(ctx, in)
		if err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		var events []adapters.ExecutionEvent
		for ev := range h.Events() {
			events = append(events, ev)
		}
		return h, events
	}

	h, events := run(adapters.AgentInput{MessageID: "e2e-1", WorkDir: workDir, Content: "Reply with the single word: pong"})
	if last := events[len(events)-1]; last.Type != adapters.EventCompleted {
		t.Fatalf("last event = %s, want completed", last.Type)
	}
	if h.SessionID() == "" {
		t.Fatal("SessionID() empty after a fresh run, want the thread id")
	}

	_, events = run(adapters.AgentInput{MessageID: "e2e-2", SessionID: h.SessionID(), WorkDir: workDir, Content: "Reply with the single word: pong"})
	if last := events[len(events)-1]; last.Type != adapters.EventCompleted {
		t.Fatalf("resume last event = %s, want completed", last.Type)
	}
}
