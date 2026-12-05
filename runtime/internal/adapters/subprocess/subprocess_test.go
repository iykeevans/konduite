package subprocess

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/adaptertest"
)

// helperFlag marks a child process that the tests start by re-running this
// test binary. Without it TestHelperProcess does nothing.
const helperFlag = "konduite-helper"

// TestHelperProcess is the child process for every test below. It speaks the
// same stdin/stdout protocol a real third-party agent does.
func TestHelperProcess(_ *testing.T) {
	mode := helperMode(os.Args)
	if mode == "" {
		return
	}
	os.Exit(runHelper(mode))
}

func helperMode(args []string) string {
	for i, a := range args {
		if a == helperFlag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func runHelper(mode string) int {
	if mode == "block" {
		time.Sleep(time.Hour)
		return 0
	}
	var req map[string]any
	_ = json.NewDecoder(os.Stdin).Decode(&req)
	enc := json.NewEncoder(os.Stdout)
	str := func(k string) string { s, _ := req[k].(string); return s }

	switch mode {
	case "echo":
		_ = enc.Encode(map[string]string{"type": "output", "content": str("content")})
		_ = enc.Encode(map[string]string{"type": "completed"})
	case "fields":
		_ = enc.Encode(map[string]string{"type": "output", "content": fmt.Sprintf("%s|%s|%v|%s", str("message_id"), str("kind"), req["untrusted"], str("session_id"))})
		_ = enc.Encode(map[string]string{"type": "completed"})
	case "linger":
		_ = enc.Encode(map[string]string{"type": "completed"})
		time.Sleep(time.Hour)
	case "noterminal":
		_ = enc.Encode(map[string]string{"type": "output", "content": "partial"})
	case "exitfail":
		return 3
	case "badtype":
		_ = enc.Encode(map[string]string{"type": "bogus"})
	case "huge":
		_ = enc.Encode(map[string]string{"type": "output", "content": strings.Repeat("x", 2<<20)})
		_ = enc.Encode(map[string]string{"type": "completed"})
	case "env":
		_ = enc.Encode(map[string]string{"type": "output", "content": os.Getenv("KONDUITE_TEST_ALLOWED") + "|" + os.Getenv("KONDUITE_TEST_SECRET")})
		_ = enc.Encode(map[string]string{"type": "completed"})
	default:
		return 2
	}
	return 0
}

func helperSpec(mode string, caps adapters.Capabilities, envAllow ...string) Spec {
	return Spec{
		Provider:     "helper",
		Command:      os.Args[0],
		Args:         []string{"-test.run=^TestHelperProcess$", "--", helperFlag, mode},
		EnvAllow:     envAllow,
		Capabilities: caps,
	}
}

func helperAdapter(mode string, caps adapters.Capabilities, envAllow ...string) *Adapter {
	return mustNew(helperSpec(mode, caps, envAllow...))
}

func mustNew(s Spec) *Adapter {
	a, err := New(s)
	if err != nil {
		panic(err)
	}
	return a
}

func input(id string) adapters.AgentInput {
	return adapters.AgentInput{
		MessageID:      id,
		DeliveryID:     "d-" + id,
		AgentID:        "a1",
		ConversationID: "c1",
		Kind:           adapters.KindText,
		Content:        "hello",
		Untrusted:      true,
	}
}

func drainEvents(t *testing.T, h adapters.ExecutionHandle) []adapters.ExecutionEvent {
	t.Helper()
	var out []adapters.ExecutionEvent
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				return out
			}
			out = append(out, ev)
		case <-timeout:
			t.Fatal("events channel not closed within 10s")
			return out
		}
	}
}

func TestContract(t *testing.T) {
	adaptertest.Run(t, func() adapters.AgentAdapter {
		return helperAdapter("echo", adapters.Capabilities{
			SupportsCancel:    true,
			SupportsResume:    true,
			SupportsStreaming: true,
			SessionScope:      "project",
		})
	})
}

// TestExampleAdapterPassesContract builds the documented reference agent and
// runs it through the same suite as every adapter, so the example cannot drift
// from the protocol.
// buildExample compiles the reference agent. It also runs the binary once: on
// macOS the first run of a fresh executable can take seconds while it is
// scanned, and that cost must not count against the contract's deadlines.
func buildExample(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "custom-adapter")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../../examples/custom-adapter") // #nosec G204 -- fixed arguments to the Go tool
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build example: %v\n%s", err, out)
	}
	warm := exec.CommandContext(t.Context(), bin) // #nosec G204 -- the binary this test just built
	warm.Stdin = strings.NewReader(`{"content":"warm"}`)
	if out, err := warm.CombinedOutput(); err != nil {
		t.Fatalf("run example: %v\n%s", err, out)
	}
	return bin
}

func TestExampleAdapterPassesContract(t *testing.T) {
	bin := buildExample(t)
	adaptertest.Run(t, func() adapters.AgentAdapter {
		return mustNew(Spec{
			Provider:     "acme",
			Command:      bin,
			Capabilities: adapters.Capabilities{SupportsCancel: true, SupportsStreaming: true},
		})
	})
}

func TestExampleAdapterEchoesContent(t *testing.T) {
	h, err := mustNew(Spec{Provider: "acme", Command: buildExample(t)}).Start(context.Background(), input("m8"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	events := drainEvents(t, h)
	if len(events) < 3 || events[1].Content != "custom agent received: hello" {
		t.Fatalf("events = %+v, want the reference reply", events)
	}
}

func TestNewValidatesSpec(t *testing.T) {
	long := strings.Repeat("a", 65)
	tests := []struct {
		name    string
		mutate  func(*Spec)
		wantErr bool
	}{
		{"valid", func(*Spec) {}, false},
		{"provider with uppercase", func(s *Spec) { s.Provider = "Acme" }, true},
		{"provider empty", func(s *Spec) { s.Provider = "" }, true},
		{"provider starts with digit", func(s *Spec) { s.Provider = "1acme" }, true},
		{"provider longer than 64", func(s *Spec) { s.Provider = "a" + strings.Repeat("b", 64) }, true},
		{"provider with dash", func(s *Spec) { s.Provider = "acme-bot" }, true},
		{"command empty", func(s *Spec) { s.Command = "" }, true},
		{"command has NUL", func(s *Spec) { s.Command = "bin\x00x" }, true},
		{"env name invalid", func(s *Spec) { s.EnvAllow = []string{"1BAD"} }, true},
		{"env name with equals", func(s *Spec) { s.EnvAllow = []string{"A=B"} }, true},
		{"env name valid", func(s *Spec) { s.EnvAllow = []string{"ACME_API_KEY"} }, false},
		{"session scope too long", func(s *Spec) { s.Capabilities.SessionScope = long }, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := helperSpec("echo", adapters.Capabilities{})
			s.Provider = "acme"
			tc.mutate(&s)
			_, err := New(s)
			if (err != nil) != tc.wantErr {
				t.Fatalf("New() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestSessionListingIsNeverClaimed(t *testing.T) {
	a := helperAdapter("echo", adapters.Capabilities{SupportsCancel: true})
	if a.Capabilities().SupportsSessionList {
		t.Fatal("SupportsSessionList = true, want false")
	}
	if _, ok := any(a).(adapters.SessionLister); ok {
		t.Fatal("adapter implements SessionLister")
	}
}

func TestChildReceivesTheInputAndReportsOutput(t *testing.T) {
	h, err := helperAdapter("fields", adapters.Capabilities{SupportsResume: true}).Start(context.Background(), input("m1"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	events := drainEvents(t, h)
	want := []adapters.EventType{adapters.EventStarted, adapters.EventOutput, adapters.EventCompleted}
	if len(events) != len(want) {
		t.Fatalf("events = %+v, want types %v", events, want)
	}
	for i, ev := range events {
		if ev.Type != want[i] {
			t.Errorf("event %d type = %s, want %s", i, ev.Type, want[i])
		}
	}
	if got := events[1].Content; got != "m1|text|true|" {
		t.Errorf("child saw %q, want m1|text|true|", got)
	}
}

func TestResumePassesSessionToChild(t *testing.T) {
	in := input("m2")
	in.SessionID = "s-9"
	h, err := helperAdapter("fields", adapters.Capabilities{SupportsResume: true}).Start(context.Background(), in)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if h.SessionID() != "s-9" {
		t.Errorf("SessionID() = %q, want s-9", h.SessionID())
	}
	events := drainEvents(t, h)
	if got := events[1].Content; got != "m2|text|true|s-9" {
		t.Errorf("child saw %q, want the session id", got)
	}
}

func TestBadChildOutputEndsInFailedEvent(t *testing.T) {
	tests := []struct {
		name string
		mode string
	}{
		{"exits without a terminal line", "noterminal"},
		{"exits non-zero", "exitfail"},
		{"unknown message type", "badtype"},
		{"output over the size limit", "huge"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, err := helperAdapter(tc.mode, adapters.Capabilities{}).Start(context.Background(), input("m3"))
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			events := drainEvents(t, h)
			if n := len(events); n == 0 || events[n-1].Type != adapters.EventFailed {
				t.Fatalf("last event = %+v, want failed", events)
			}
			if events[len(events)-1].Err == nil {
				t.Error("failed event has no error")
			}
		})
	}
}

func TestCancelKillsChildAndEmitsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h, err := helperAdapter("block", adapters.Capabilities{SupportsCancel: true}).Start(ctx, input("m4"))
	if err != nil {
		cancel()
		t.Fatalf("Start() error = %v", err)
	}
	cancel()
	events := drainEvents(t, h)
	if n := len(events); n == 0 || events[n-1].Type != adapters.EventCanceled {
		t.Fatalf("last event = %+v, want canceled", events)
	}
}

func TestCompletedChildIsNotHeldOpen(t *testing.T) {
	h, err := helperAdapter("linger", adapters.Capabilities{}).Start(context.Background(), input("m5"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	events := drainEvents(t, h)
	if n := len(events); n == 0 || events[n-1].Type != adapters.EventCompleted {
		t.Fatalf("last event = %+v, want completed", events)
	}
}

func TestChildSeesOnlyAllowedEnvironment(t *testing.T) {
	t.Setenv("KONDUITE_TEST_ALLOWED", "yes")
	t.Setenv("KONDUITE_TEST_SECRET", "hunter2")
	h, err := helperAdapter("env", adapters.Capabilities{}, "KONDUITE_TEST_ALLOWED").Start(context.Background(), input("m6"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	events := drainEvents(t, h)
	if got := events[1].Content; got != "yes|" {
		t.Errorf("child env = %q, want only the allowed variable", got)
	}
}

func TestStartRejectsBeforeRunningChild(t *testing.T) {
	a := helperAdapter("echo", adapters.Capabilities{})
	if _, err := a.Start(context.Background(), input("")); err == nil {
		t.Error("Start() without a message id returned no error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Start(ctx, input("m7")); err == nil {
		t.Error("Start() with a canceled context returned no error")
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name          string
		command       string
		wantInstalled bool
	}{
		{"command on this machine", os.Args[0], true},
		{"command missing", "konduite-no-such-agent-binary", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := helperSpec("echo", adapters.Capabilities{})
			s.Command = tc.command
			a, err := New(s)
			if err != nil {
				t.Fatalf("New() error = %v", err)
			}
			det, err := a.Detect(context.Background())
			if err != nil {
				t.Fatalf("Detect() error = %v", err)
			}
			if det.Installed != tc.wantInstalled {
				t.Errorf("Installed = %v, want %v", det.Installed, tc.wantInstalled)
			}
		})
	}
}
