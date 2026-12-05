package codex

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/adaptertest"
)

var _ adapters.AgentAdapter = (*Adapter)(nil)

// fakeRunner stands in for the codex binary. Each Run call records its spec
// and gets a process that replays lines on stdout.
type fakeRunner struct {
	mu        sync.Mutex
	calls     []Spec
	runErr    error
	detectOut string
	lines     []string
	hang      bool
	exitErr   error
}

func (f *fakeRunner) Run(ctx context.Context, spec Spec) (Process, error) {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.mu.Unlock()

	if f.runErr != nil {
		return nil, f.runErr
	}
	if len(spec.Args) > 0 && spec.Args[0] == "--version" {
		return &fakeProcess{out: strings.NewReader(f.detectOut + "\n")}, nil
	}

	pr, pw := io.Pipe()
	go func() {
		for _, line := range f.lines {
			if _, err := io.WriteString(pw, line+"\n"); err != nil {
				return
			}
		}
		if f.hang {
			<-ctx.Done()
		}
		_ = pw.Close()
	}()
	return &fakeProcess{out: pr, wait: func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return f.exitErr
	}}, nil
}

func (f *fakeRunner) recorded() []Spec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Spec(nil), f.calls...)
}

type fakeProcess struct {
	out  io.Reader
	wait func() error
}

func (p *fakeProcess) Stdout() io.Reader { return p.out }

func (p *fakeProcess) Wait() error {
	if p.wait == nil {
		return nil
	}
	return p.wait()
}

// happyLines is a run that finishes with one agent message.
var happyLines = []string{
	`{"type":"thread.started","thread_id":"t-1"}`,
	`{"type":"turn.started"}`,
	`{"type":"item.completed","item":{"id":"i1","type":"agent_message","text":"done"}}`,
	`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}`,
}

func TestContract(t *testing.T) {
	adaptertest.Run(t, func() adapters.AgentAdapter {
		return New(&fakeRunner{detectOut: "codex-cli 0.1.0", lines: happyLines})
	})
}

func TestProviderAndCapabilities(t *testing.T) {
	a := New(&fakeRunner{})
	if got := a.Provider(); got != "codex" {
		t.Errorf("Provider() = %q, want codex", got)
	}
	want := adapters.Capabilities{SupportsResume: true, SupportsCancel: true, SupportsStreaming: true}
	if got := a.Capabilities(); got != want {
		t.Errorf("Capabilities() = %+v, want %+v", got, want)
	}
	if _, ok := any(a).(adapters.SessionLister); ok {
		t.Error("implements SessionLister, want no session listing")
	}
}

func TestBuildArgs(t *testing.T) {
	tests := []struct {
		name string
		in   adapters.AgentInput
		want []string
	}{
		{
			name: "fresh run",
			in:   adapters.AgentInput{Content: "hi"},
			want: []string{"exec", "--json", "--sandbox", "read-only", "--", "hi"},
		},
		{
			name: "work dir goes before the prompt",
			in:   adapters.AgentInput{Content: "hi", WorkDir: "/w"},
			want: []string{"exec", "--json", "--sandbox", "read-only", "-C", "/w", "--", "hi"},
		},
		{
			name: "resume names the session before the prompt",
			in:   adapters.AgentInput{Content: "hi", WorkDir: "/w", SessionID: "s1"},
			want: []string{"exec", "--json", "--sandbox", "read-only", "-C", "/w", "resume", "s1", "--", "hi"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := buildArgs(tt.in); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("buildArgs() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParseLine(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		session string
		output  string
		failed  bool
	}{
		{name: "thread started carries the session", line: `{"type":"thread.started","thread_id":"t1"}`, session: "t1"},
		{name: "agent message is output", line: `{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`, output: "done"},
		{name: "empty agent message is ignored", line: `{"type":"item.completed","item":{"type":"agent_message","text":""}}`},
		{name: "command execution is ignored", line: `{"type":"item.started","item":{"type":"command_execution","command":"ls"}}`},
		{name: "turn completed is left to process exit", line: `{"type":"turn.completed"}`},
		{name: "turn failed fails the run", line: `{"type":"turn.failed"}`, failed: true},
		{name: "malformed line is skipped", line: `not json`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseLine([]byte(tt.line))
			if got.session != tt.session || got.output != tt.output || got.failed != tt.failed {
				t.Errorf("parseLine() = %+v, want session=%q output=%q failed=%v", got, tt.session, tt.output, tt.failed)
			}
		})
	}
}

func drain(t *testing.T, h adapters.ExecutionHandle) []adapters.ExecutionEvent {
	t.Helper()
	var events []adapters.ExecutionEvent
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				return events
			}
			events = append(events, ev)
		case <-timeout:
			t.Fatal("events channel not closed")
		}
	}
}

func TestExecutionOutcome(t *testing.T) {
	tests := []struct {
		name     string
		runner   *fakeRunner
		cancel   bool
		wantLast adapters.EventType
		wantOut  []string
	}{
		{name: "clean exit completes", runner: &fakeRunner{lines: happyLines}, wantLast: adapters.EventCompleted, wantOut: []string{"done"}},
		{name: "turn failed fails", runner: &fakeRunner{lines: []string{`{"type":"turn.failed"}`}}, wantLast: adapters.EventFailed},
		{name: "non-zero exit fails", runner: &fakeRunner{lines: happyLines, exitErr: errors.New("exit status 1")}, wantLast: adapters.EventFailed, wantOut: []string{"done"}},
		{name: "cancel kills the run", runner: &fakeRunner{lines: happyLines[:1], hang: true}, cancel: true, wantLast: adapters.EventCanceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h, err := New(tt.runner).Start(ctx, adapters.AgentInput{MessageID: "m1", Content: "hi"})
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			if tt.cancel {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}
			events := drain(t, h)
			if last := events[len(events)-1]; last.Type != tt.wantLast {
				t.Errorf("last event = %s, want %s", last.Type, tt.wantLast)
			}
			var out []string
			for _, ev := range events {
				if ev.Type == adapters.EventOutput {
					out = append(out, ev.Content)
				}
				if ev.Seq <= 0 {
					t.Errorf("Seq = %d, want positive", ev.Seq)
				}
			}
			if !reflect.DeepEqual(out, tt.wantOut) {
				t.Errorf("output = %q, want %q", out, tt.wantOut)
			}
		})
	}
}

func TestSessionIDFromThreadStarted(t *testing.T) {
	h, err := New(&fakeRunner{lines: happyLines}).Start(context.Background(), adapters.AgentInput{MessageID: "m1", Content: "hi"})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	drain(t, h)
	if got := h.SessionID(); got != "t-1" {
		t.Errorf("SessionID() = %q, want t-1", got)
	}
}

func TestResumeKeepsInputSession(t *testing.T) {
	h, err := New(&fakeRunner{lines: happyLines}).Start(context.Background(), adapters.AgentInput{MessageID: "m1", Content: "hi", SessionID: "s1"})
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	drain(t, h)
	if got := h.SessionID(); got != "s1" {
		t.Errorf("SessionID() = %q, want s1", got)
	}
}

func TestStartRejectsSessionIDThatReadsAsFlag(t *testing.T) {
	r := &fakeRunner{lines: happyLines}
	_, err := New(r).Start(context.Background(), adapters.AgentInput{MessageID: "m1", Content: "hi", SessionID: "--sandbox"})
	if !errors.Is(err, ErrInvalidSessionID) {
		t.Fatalf("Start() error = %v, want ErrInvalidSessionID", err)
	}
	if n := len(r.recorded()); n != 0 {
		t.Errorf("runner called %d times, want 0", n)
	}
}

func TestStartErrors(t *testing.T) {
	boom := errors.New("spawn failed")
	tests := []struct {
		name string
		in   adapters.AgentInput
		run  error
		want error
	}{
		{name: "runner failure is returned", in: adapters.AgentInput{MessageID: "m1"}, run: boom, want: boom},
		{name: "missing message id", in: adapters.AgentInput{}, want: adapters.ErrMissingMessageID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(&fakeRunner{runErr: tt.run}).Start(context.Background(), tt.in)
			if !errors.Is(err, tt.want) {
				t.Errorf("Start() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name          string
		runner        *fakeRunner
		wantInstalled bool
		wantVersion   string
		wantErr       bool
	}{
		{name: "installed reports version", runner: &fakeRunner{detectOut: "codex-cli 0.1.0"}, wantInstalled: true, wantVersion: "codex-cli 0.1.0"},
		{name: "not on PATH is not an error", runner: &fakeRunner{runErr: exec.ErrNotFound}},
		{name: "other failures are errors", runner: &fakeRunner{runErr: errors.New("permission denied")}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := New(tt.runner).Detect(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Detect() error = %v, wantErr %v", err, tt.wantErr)
			}
			if d.Installed != tt.wantInstalled || d.Version != tt.wantVersion {
				t.Errorf("Detect() = %+v, want installed=%v version=%q", d, tt.wantInstalled, tt.wantVersion)
			}
		})
	}
}
