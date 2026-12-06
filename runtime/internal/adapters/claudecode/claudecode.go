// Package claudecode runs delivered messages through the Claude Code CLI in
// headless print mode. The CLI sits behind Runner so tests never start a real
// process.
package claudecode

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// Provider is the name announced in runtime.hello.
const Provider = "claude_code"

// Binary is the CLI looked up on PATH.
const Binary = "claude"

// DefaultGrace is how long a run may take to exit after SIGINT before it is killed.
const DefaultGrace = 5 * time.Second

// runArgs omit the prompt: it is written to stdin, so message text never
// reaches argv. No permission-bypass flag is passed, so the CLI's own
// permission checks stay in force.
var runArgs = []string{"-p", "--output-format", "stream-json", "--verbose"}

// Process is one running CLI invocation.
type Process interface {
	// Stdout is read to EOF before Wait is called.
	Stdout() io.Reader
	Wait() error
	Interrupt() error
	Kill() error
}

// Runner starts the CLI. The OS runner shells out; tests inject a fake.
type Runner interface {
	LookPath(name string) (string, error)
	Version(ctx context.Context, path string) (string, error)
	Start(path string, args []string, dir string, stdin io.Reader) (Process, error)
}

// Adapter runs messages through Claude Code. Build it with New or NewSystem.
type Adapter struct {
	runner  Runner
	grace   time.Duration
	workDir string
	log     *slog.Logger
	store   sessionStore
}

// New returns an adapter that drives the CLI through r.
func New(r Runner) *Adapter {
	return &Adapter{runner: r, grace: DefaultGrace, log: slog.New(slog.DiscardHandler)}
}

// WithWorkDir sets the directory a run starts in when the input has none.
func (a *Adapter) WithWorkDir(dir string) *Adapter {
	a.workDir = dir
	return a
}

// WithLogger sets where run lifecycle lines go. They carry ids and outcomes,
// never message or provider text.
func (a *Adapter) WithLogger(l *slog.Logger) *Adapter {
	if l != nil {
		a.log = l
	}
	return a
}

// NewSystem returns an adapter that runs the claude binary from PATH.
func NewSystem() *Adapter {
	return New(osRunner{})
}

// Provider returns "claude_code".
func (a *Adapter) Provider() string { return Provider }

// Capabilities declares cancel, streaming and session listing. Resume is not
// implemented, so it is not declared.
func (a *Adapter) Capabilities() adapters.Capabilities {
	return adapters.Capabilities{SupportsCancel: true, SupportsStreaming: true, SupportsSessionList: true}
}

// Detect reports the CLI as installed when claude is on PATH and runs
// `--version`. A missing binary is not an error.
func (a *Adapter) Detect(ctx context.Context) (adapters.Detection, error) {
	if err := ctx.Err(); err != nil {
		return adapters.Detection{}, err
	}
	path, err := a.runner.LookPath(Binary)
	if errors.Is(err, exec.ErrNotFound) {
		return adapters.Detection{}, nil
	}
	if err != nil {
		return adapters.Detection{}, fmt.Errorf("claudecode: look up %s: %w", Binary, err)
	}
	out, err := a.runner.Version(ctx, path)
	if err != nil {
		return adapters.Detection{}, fmt.Errorf("claudecode: %s --version: %w", Binary, err)
	}
	return adapters.Detection{Installed: true, Version: firstField(out), Path: path}, nil
}

// Start runs the message. Canceling ctx interrupts the CLI, kills it after the
// grace period, and ends the execution with a canceled event.
func (a *Adapter) Start(ctx context.Context, in adapters.AgentInput) (adapters.ExecutionHandle, error) {
	if in.MessageID == "" {
		return nil, adapters.ErrMissingMessageID
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if in.SessionID != "" {
		return nil, adapters.ErrResumeUnsupported
	}
	path, err := a.runner.LookPath(Binary)
	if err != nil {
		return nil, fmt.Errorf("claudecode: look up %s: %w", Binary, err)
	}
	id, err := newExecutionID()
	if err != nil {
		return nil, err
	}
	dir := in.WorkDir
	if dir == "" {
		dir = a.workDir
	}
	proc, err := a.runner.Start(path, runArgs, dir, strings.NewReader(in.Content))
	if err != nil {
		return nil, fmt.Errorf("claudecode: start %s: %w", Binary, err)
	}
	h := &handle{id: id, events: make(chan adapters.ExecutionEvent, 8)}
	a.log.Info("claudecode run started", "execution_id", id, "message_id", in.MessageID, "delivery_id", in.DeliveryID)
	go a.run(ctx, proc, h, in.MessageID, in.DeliveryID)
	return h, nil
}

func (a *Adapter) run(ctx context.Context, p Process, h *handle, msgID, deliveryID string) {
	r := &execution{h: h, msgID: msgID}
	defer close(h.events)
	began := time.Now()
	defer func() {
		a.log.Info("claudecode run finished", "execution_id", h.id, "message_id", msgID, "delivery_id", deliveryID,
			"outcome", string(r.outcome), "events", r.seq, "duration", time.Since(began))
	}()

	done := make(chan struct{})
	go a.stopOnCancel(ctx, p, done)

	r.send(adapters.EventStarted, "", nil)
	reader := bufio.NewReader(p.Stdout())
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			r.handleLine(line)
		}
		if readErr != nil {
			break
		}
	}
	waitErr := p.Wait()
	close(done)

	switch {
	case r.terminal:
	case ctx.Err() != nil:
		r.send(adapters.EventCanceled, "", ctx.Err())
	case waitErr != nil:
		r.send(adapters.EventFailed, "", fmt.Errorf("claudecode: %s exited with an error", Binary))
	default:
		r.send(adapters.EventFailed, "", errors.New("claudecode: run ended without a result"))
	}
}

func (a *Adapter) stopOnCancel(ctx context.Context, p Process, done <-chan struct{}) {
	select {
	case <-done:
		return
	case <-ctx.Done():
	}
	_ = p.Interrupt()
	timer := time.NewTimer(a.grace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		_ = p.Kill()
	}
}

// execution holds the state of one run. Only the run goroutine touches it.
type execution struct {
	h        *handle
	msgID    string
	seq      int
	terminal bool
	outcome  adapters.EventType
}

func (r *execution) send(t adapters.EventType, content string, err error) {
	if r.terminal {
		return
	}
	r.seq++
	if t.Terminal() {
		r.terminal = true
		r.outcome = t
	}
	r.h.events <- adapters.ExecutionEvent{
		ExecutionID: r.h.id,
		InReplyTo:   r.msgID,
		Seq:         r.seq,
		Type:        t,
		Content:     content,
		Err:         err,
	}
}

func (r *execution) handleLine(line []byte) {
	if r.terminal {
		return
	}
	ev, ok := decodeLine(line)
	if !ok {
		return
	}
	if ev.sessionID != "" {
		r.h.setSession(ev.sessionID)
	}
	if ev.text != "" {
		r.send(adapters.EventOutput, ev.text, nil)
	}
	if ev.result != nil {
		if ev.result.success {
			r.send(adapters.EventCompleted, "", nil)
		} else {
			r.send(adapters.EventFailed, "", errors.New("claudecode: run did not succeed"))
		}
	}
}

type handle struct {
	id     string
	events chan adapters.ExecutionEvent

	mu      sync.Mutex
	session string
}

func (h *handle) ID() string { return h.id }

func (h *handle) SessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.session
}

func (h *handle) Events() <-chan adapters.ExecutionEvent { return h.events }

func (h *handle) setSession(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.session = id
}

func newExecutionID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("claudecode: execution id: %w", err)
	}
	return "claude-" + hex.EncodeToString(raw[:]), nil
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}
