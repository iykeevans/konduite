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

	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/runmetrics"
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

// ErrInvalidSessionID is returned by Start for a session id that would be read
// as a command-line flag.
var ErrInvalidSessionID = errors.New("claudecode: invalid session id")

// ErrSessionNotFound is returned by Start when the CLI has no conversation for
// the session id being resumed. The caller can start fresh instead.
var ErrSessionNotFound = errors.New("claudecode: session to resume not found")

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

	mp          metric.MeterProvider
	metricsOnce sync.Once
	metrics     *runmetrics.Metrics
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

// WithMeterProvider sets where execution metrics go. The default is the global
// provider, read when the first run starts so one installed after New still
// applies. Metrics carry only a bounded outcome, never ids or text.
func (a *Adapter) WithMeterProvider(mp metric.MeterProvider) *Adapter {
	if mp != nil {
		a.mp = mp
	}
	return a
}

func (a *Adapter) observe(outcome string, elapsed time.Duration) {
	a.metricsOnce.Do(func() { a.metrics = runmetrics.New(a.mp, Provider) })
	a.metrics.Observe(outcome, elapsed)
}

// NewSystem returns an adapter that runs the claude binary from PATH.
func NewSystem() *Adapter {
	return New(osRunner{})
}

// Provider returns "claude_code".
func (a *Adapter) Provider() string { return Provider }

// Capabilities declares resume, cancel, streaming and session listing.
func (a *Adapter) Capabilities() adapters.Capabilities {
	return adapters.Capabilities{SupportsResume: true, SupportsCancel: true, SupportsStreaming: true, SupportsSessionList: true}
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

// Start runs the message. A non-empty in.SessionID resumes that session with
// --resume; Start then waits for the CLI's first stream line so an unknown
// session returns ErrSessionNotFound instead of a failed execution. Canceling
// ctx interrupts the CLI, kills it after the grace period, and ends the
// execution with a canceled event.
func (a *Adapter) Start(ctx context.Context, in adapters.AgentInput) (adapters.ExecutionHandle, error) {
	if in.MessageID == "" {
		return nil, adapters.ErrMissingMessageID
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(in.SessionID, "-") {
		return nil, ErrInvalidSessionID
	}
	began := time.Now()
	h, err := a.launch(ctx, in, began)
	if err != nil {
		a.observe(runmetrics.StartFailed, time.Since(began))
		a.log.Warn("claudecode run not started", "message_id", in.MessageID, "delivery_id", in.DeliveryID, "error", err)
		return nil, err
	}
	return h, nil
}

func (a *Adapter) launch(ctx context.Context, in adapters.AgentInput, began time.Time) (adapters.ExecutionHandle, error) {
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
	args := runArgs
	if in.SessionID != "" {
		args = append(append([]string(nil), runArgs...), "--resume", in.SessionID)
	}
	proc, err := a.runner.Start(path, args, dir, strings.NewReader(in.Content))
	if err != nil {
		return nil, fmt.Errorf("claudecode: start %s: %w", Binary, err)
	}
	h := &handle{id: id, session: in.SessionID, events: make(chan adapters.ExecutionEvent, 8)}
	done := make(chan struct{})
	go a.stopOnCancel(ctx, proc, done)
	reader := bufio.NewReader(proc.Stdout())
	var pre [][]byte
	if in.SessionID != "" {
		var perr error
		if pre, perr = peekFirst(ctx, proc, reader, done); perr != nil {
			return nil, perr
		}
	}
	a.log.Info("claudecode run started", "execution_id", id, "message_id", in.MessageID, "delivery_id", in.DeliveryID, "resume", in.SessionID != "")
	go a.run(ctx, proc, h, reader, pre, done, in.MessageID, in.DeliveryID, began)
	return h, nil
}

// peekFirst reads stream lines until the CLI reports a session (init) or a
// result, and returns them for the run to replay. A result that says the
// resume target is missing becomes ErrSessionNotFound. The process is waited
// on whenever an error is returned.
func peekFirst(ctx context.Context, p Process, r *bufio.Reader, done chan struct{}) ([][]byte, error) {
	var pre [][]byte
	for {
		line, readErr := r.ReadBytes('\n')
		if len(line) > 0 {
			pre = append(pre, line)
			if ev, ok := decodeLine(line); ok {
				if ev.resumeNotFound {
					_ = p.Wait()
					close(done)
					return nil, ErrSessionNotFound
				}
				if ev.sessionID != "" || ev.result != nil {
					return pre, nil
				}
			}
		}
		if readErr != nil {
			if ctx.Err() != nil {
				_ = p.Wait()
				close(done)
				return nil, ctx.Err()
			}
			return pre, nil
		}
	}
}

func (a *Adapter) run(ctx context.Context, p Process, h *handle, reader *bufio.Reader, pre [][]byte, done chan struct{}, msgID, deliveryID string, began time.Time) {
	r := &execution{h: h, msgID: msgID, ctxErr: ctx.Err}
	defer close(h.events)
	defer func() {
		elapsed := time.Since(began)
		a.observe(string(r.outcome), elapsed)
		a.log.Info("claudecode run finished", "execution_id", h.id, "message_id", msgID, "delivery_id", deliveryID,
			"outcome", string(r.outcome), "events", r.seq, "duration", elapsed)
	}()

	r.send(adapters.EventStarted, "", nil)
	for _, line := range pre {
		r.handleLine(line)
	}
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
	ctxErr   func() error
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
		} else if err := r.ctxErr(); err != nil {
			r.send(adapters.EventCanceled, "", err)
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
	if h.session == "" {
		h.session = id
	}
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
