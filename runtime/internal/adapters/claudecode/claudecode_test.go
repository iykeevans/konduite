package claudecode

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/adaptertest"
)

var _ adapters.AgentAdapter = (*Adapter)(nil)

const (
	initLine = `{"type":"system","subtype":"init","session_id":"sess-1"}`
	textLine = `{"type":"assistant","message":{"content":[{"type":"text","text":"hi there"}]}}`
	resultOK = `{"type":"result","subtype":"success","is_error":false,"result":"hi there","session_id":"sess-1"}`
)

func newFake(lines ...string) (*Adapter, *fakeRunner) {
	r := &fakeRunner{path: "/usr/local/bin/claude", version: "2.1.337 (Claude Code)", lines: lines}
	a := New(r)
	a.grace = 20 * time.Millisecond
	return a, r
}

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

func collect(t *testing.T, h adapters.ExecutionHandle) []adapters.ExecutionEvent {
	t.Helper()
	var out []adapters.ExecutionEvent
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				return out
			}
			out = append(out, ev)
		case <-timeout:
			t.Fatal("events channel not closed within 5s")
		}
	}
}

func TestContract(t *testing.T) {
	adaptertest.Run(t, func() adapters.AgentAdapter {
		a, _ := newFake(initLine, textLine, resultOK)
		return a
	})
}

func TestCapabilities(t *testing.T) {
	a, _ := newFake()
	want := adapters.Capabilities{SupportsResume: true, SupportsCancel: true, SupportsStreaming: true, SupportsSessionList: true}
	if got := a.Capabilities(); got != want {
		t.Errorf("Capabilities() = %+v, want %+v", got, want)
	}
	if err := a.Capabilities().Validate(); err != nil {
		t.Errorf("Validate() error = %v", err)
	}
}

func TestProvider(t *testing.T) {
	a, _ := newFake()
	if got := a.Provider(); got != "claude_code" {
		t.Errorf("Provider() = %q, want claude_code", got)
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*fakeRunner)
		want    adapters.Detection
		wantErr bool
	}{
		{
			name: "installed with version",
			want: adapters.Detection{Installed: true, Version: "2.1.337", Path: "/usr/local/bin/claude"},
		},
		{
			name:   "not on PATH is not an error",
			mutate: func(r *fakeRunner) { r.lookErr = exec.ErrNotFound },
			want:   adapters.Detection{},
		},
		{
			name:    "version command fails",
			mutate:  func(r *fakeRunner) { r.versionErr = errors.New("exit status 1") },
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, r := newFake()
			if tt.mutate != nil {
				tt.mutate(r)
			}
			got, err := a.Detect(context.Background())
			if (err != nil) != tt.wantErr {
				t.Fatalf("Detect() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("Detect() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestStreamMapping(t *testing.T) {
	const secret = "secret prompt text"
	tests := []struct {
		name      string
		lines     []string
		exitErr   error
		wantTypes []adapters.EventType
		wantOut   []string
		leak      string
	}{
		{
			name:      "text streams then completes",
			lines:     []string{initLine, textLine, resultOK},
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventOutput, adapters.EventCompleted},
			wantOut:   []string{"hi there"},
		},
		{
			name:      "tool use blocks are not output",
			lines:     []string{initLine, `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{}},{"type":"text","text":"done"}]}}`, resultOK},
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventOutput, adapters.EventCompleted},
			wantOut:   []string{"done"},
		},
		{
			name:      "error result fails and does not echo its text",
			lines:     []string{initLine, `{"type":"result","subtype":"error_during_execution","is_error":true,"result":"` + secret + `"}`},
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventFailed},
			leak:      secret,
		},
		{
			name:      "exit 0 without a result fails",
			lines:     []string{initLine, textLine},
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventOutput, adapters.EventFailed},
			wantOut:   []string{"hi there"},
		},
		{
			name:      "non-zero exit without a result fails",
			lines:     []string{initLine},
			exitErr:   errors.New("exit status 1"),
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventFailed},
		},
		{
			name:      "unparseable and unknown lines are skipped",
			lines:     []string{"not json", `{"type":"stream_event"}`, textLine, resultOK},
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventOutput, adapters.EventCompleted},
			wantOut:   []string{"hi there"},
		},
		{
			name:      "nothing is emitted after the result",
			lines:     []string{resultOK, textLine},
			wantTypes: []adapters.EventType{adapters.EventStarted, adapters.EventCompleted},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, r := newFake(tt.lines...)
			r.exitErr = tt.exitErr
			h, err := a.Start(context.Background(), input("m1"))
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			events := collect(t, h)
			var types []adapters.EventType
			var outs []string
			for i, ev := range events {
				types = append(types, ev.Type)
				if ev.Type == adapters.EventOutput {
					outs = append(outs, ev.Content)
				}
				if ev.Type.Terminal() && i != len(events)-1 {
					t.Errorf("terminal %s at %d of %d, want last", ev.Type, i, len(events))
				}
				if tt.leak != "" && ev.Err != nil && strings.Contains(ev.Err.Error(), tt.leak) {
					t.Errorf("error %q echoes provider text", ev.Err)
				}
			}
			if !reflect.DeepEqual(types, tt.wantTypes) {
				t.Errorf("event types = %v, want %v", types, tt.wantTypes)
			}
			if !reflect.DeepEqual(outs, tt.wantOut) {
				t.Errorf("output = %q, want %q", outs, tt.wantOut)
			}
		})
	}
}

func TestSessionIDFromInit(t *testing.T) {
	a, _ := newFake(initLine, textLine, resultOK)
	h, err := a.Start(context.Background(), input("m1"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	collect(t, h)
	if got := h.SessionID(); got != "sess-1" {
		t.Errorf("SessionID() = %q, want sess-1", got)
	}
}

func TestInvocation(t *testing.T) {
	a, r := newFake(resultOK)
	in := input("m1")
	in.WorkDir = "/work/project"
	in.Content = "do the thing"
	h, err := a.Start(context.Background(), in)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	collect(t, h)
	wantArgs := []string{"-p", "--output-format", "stream-json", "--verbose"}
	if !reflect.DeepEqual(r.args, wantArgs) {
		t.Errorf("args = %q, want %q", r.args, wantArgs)
	}
	if r.dir != "/work/project" {
		t.Errorf("dir = %q, want /work/project", r.dir)
	}
	if r.stdin != "do the thing" {
		t.Errorf("stdin = %q, want the message content", r.stdin)
	}
}

func TestStartRejects(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	dashed := input("m1")
	dashed.SessionID = "--dangerously-skip-permissions"
	tests := []struct {
		name    string
		ctx     context.Context
		in      adapters.AgentInput
		wantErr error
	}{
		{name: "missing message id", ctx: context.Background(), in: input(""), wantErr: adapters.ErrMissingMessageID},
		{name: "canceled context", ctx: canceled, in: input("m1"), wantErr: context.Canceled},
		{name: "session id read as a flag", ctx: context.Background(), in: dashed, wantErr: ErrInvalidSessionID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, r := newFake(resultOK)
			_, err := a.Start(tt.ctx, tt.in)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Start() error = %v, want %v", err, tt.wantErr)
			}
			if n := r.startCount(); n != 0 {
				t.Errorf("process started %d times, want 0", n)
			}
		})
	}
}

func TestCancelInterruptsThenKills(t *testing.T) {
	tests := []struct {
		name      string
		ignoreInt bool
		wantInt   int
		wantKill  int
	}{
		{name: "interrupt ends the run", wantInt: 1, wantKill: 0},
		{name: "ignored interrupt is killed after the grace period", ignoreInt: true, wantInt: 1, wantKill: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, r := newFake(initLine)
			r.hang = true
			r.ignoreInt = tt.ignoreInt
			r.exitErr = errors.New("signal: interrupt")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h, err := a.Start(ctx, input("m1"))
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			first := <-h.Events()
			if first.Type != adapters.EventStarted {
				t.Fatalf("first event = %s, want started", first.Type)
			}
			cancel()
			events := collect(t, h)
			last := events[len(events)-1]
			if last.Type != adapters.EventCanceled {
				t.Fatalf("last event = %s, want canceled", last.Type)
			}
			if !errors.Is(last.Err, context.Canceled) {
				t.Errorf("canceled Err = %v, want context.Canceled", last.Err)
			}
			interrupts, kills := r.process(0).counts()
			if interrupts != tt.wantInt || kills != tt.wantKill {
				t.Errorf("interrupts, kills = %d, %d; want %d, %d", interrupts, kills, tt.wantInt, tt.wantKill)
			}
		})
	}
}

func TestDefaultWorkDir(t *testing.T) {
	tests := []struct {
		name    string
		def     string
		inDir   string
		wantDir string
	}{
		{"input wins", "/default", "/work/project", "/work/project"},
		{"default fills empty input", "/default", "", "/default"},
		{"neither set", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, r := newFake(resultOK)
			a.WithWorkDir(tt.def)
			in := input("m1")
			in.WorkDir = tt.inDir
			h, err := a.Start(context.Background(), in)
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
			collect(t, h)
			if r.dir != tt.wantDir {
				t.Errorf("dir = %q, want %q", r.dir, tt.wantDir)
			}
		})
	}
}

func TestLogsOmitContent(t *testing.T) {
	var buf bytes.Buffer
	a, _ := newFake(initLine, textLine, resultOK)
	a.WithLogger(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	in := input("m-log")
	in.Content = "SECRET-PROMPT"
	h, err := a.Start(context.Background(), in)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	collect(t, h)
	got := buf.String()
	for _, want := range []string{"claudecode run started", "claudecode run finished", "m-log", "completed"} {
		if !strings.Contains(got, want) {
			t.Errorf("log missing %q:\n%s", want, got)
		}
	}
	for _, leak := range []string{"SECRET-PROMPT", "hi there"} {
		if strings.Contains(got, leak) {
			t.Errorf("log leaks %q:\n%s", leak, got)
		}
	}
}

const (
	resumeMissing = `{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"stale-1","errors":["No conversation found with session ID: stale-1"],"startup_failure_reason":"resume_target_not_found"}`
	resumeOther   = `{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"s1","startup_failure_reason":"something_else"}`
)

func TestResumePassesSessionID(t *testing.T) {
	a, r := newFake(initLine, textLine, resultOK)
	in := input("m1")
	in.SessionID = "sess-1"
	h, err := a.Start(context.Background(), in)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if got := h.SessionID(); got != "sess-1" {
		t.Errorf("SessionID() = %q, want sess-1 before any output", got)
	}
	evs := collect(t, h)
	want := []string{"-p", "--output-format", "stream-json", "--verbose", "--resume", "sess-1"}
	if !reflect.DeepEqual(r.args, want) {
		t.Errorf("args = %q, want %q", r.args, want)
	}
	types := make([]adapters.EventType, len(evs))
	for i, e := range evs {
		types[i] = e.Type
	}
	wantTypes := []adapters.EventType{adapters.EventStarted, adapters.EventOutput, adapters.EventCompleted}
	if !reflect.DeepEqual(types, wantTypes) {
		t.Errorf("events = %v, want %v", types, wantTypes)
	}
}

func TestFreshRunHasNoResumeFlag(t *testing.T) {
	a, r := newFake(initLine, resultOK)
	h, err := a.Start(context.Background(), input("m1"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	collect(t, h)
	for _, arg := range r.args {
		if arg == "--resume" {
			t.Errorf("args = %q, want no --resume", r.args)
		}
	}
}

func TestResumeUnknownSessionFailsStart(t *testing.T) {
	a, r := newFake(resumeMissing)
	r.exitErr = errors.New("exit status 1")
	in := input("m1")
	in.SessionID = "stale-1"
	h, err := a.Start(context.Background(), in)
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("Start() error = %v, want ErrSessionNotFound", err)
	}
	if h != nil {
		t.Errorf("handle = %v, want nil", h)
	}
	if strings.Contains(err.Error(), "stale-1") {
		t.Errorf("error %q holds the session id", err)
	}
}

func TestResumeOtherFailureIsAnEvent(t *testing.T) {
	a, r := newFake(resumeOther)
	r.exitErr = errors.New("exit status 1")
	in := input("m1")
	in.SessionID = "s1"
	h, err := a.Start(context.Background(), in)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	evs := collect(t, h)
	if last := evs[len(evs)-1]; last.Type != adapters.EventFailed {
		t.Errorf("terminal event = %q, want failed", last.Type)
	}
}

func TestResumeCanceledWhileWaitingForInit(t *testing.T) {
	a, r := newFake()
	r.hang = true
	ctx, cancel := context.WithCancel(context.Background())
	in := input("m1")
	in.SessionID = "s1"
	errc := make(chan error, 1)
	go func() {
		_, err := a.Start(ctx, in)
		errc <- err
	}()
	for r.startCount() == 0 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Start() error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return after cancel")
	}
}

func TestFreshStartDoesNotFailOnResumeMarker(t *testing.T) {
	a, _ := newFake(resumeMissing)
	h, err := a.Start(context.Background(), input("m1"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	evs := collect(t, h)
	if last := evs[len(evs)-1]; last.Type != adapters.EventFailed {
		t.Errorf("terminal event = %q, want failed", last.Type)
	}
}

func TestCancelWithAbortResultIsCanceled(t *testing.T) {
	a, r := newFake(initLine)
	r.hang = true
	r.onInt = []string{`{"type":"result","subtype":"error_during_execution","is_error":true,"terminal_reason":"aborted_streaming"}`}
	r.exitErr = errors.New("exit status 1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h, err := a.Start(ctx, input("m1"))
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	<-h.Events()
	cancel()
	events := collect(t, h)
	if last := events[len(events)-1]; last.Type != adapters.EventCanceled {
		t.Errorf("last event = %s, want canceled", last.Type)
	}
}
