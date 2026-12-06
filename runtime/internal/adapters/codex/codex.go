// Package codex is the adapter for the Codex CLI. It runs `codex exec --json`
// per message and turns its JSONL stream into execution events. The CLI sits
// behind Runner so tests replay recorded output instead of starting codex.
package codex

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// Provider is the name the Codex adapter announces in runtime.hello.
const Provider = "codex"

const (
	binary          = "codex"
	maxVersionRunes = 64
	maxLineBytes    = 4 << 20
)

// ErrInvalidSessionID is returned by Start for a session id that would be read
// as a command-line flag.
var ErrInvalidSessionID = errors.New("codex: invalid session id")

var errExecutionFailed = errors.New("codex: execution failed")

// Spec describes one process to start.
type Spec struct {
	Name string
	Args []string
	Dir  string
}

// Process is a started CLI process. Stdout must be read to EOF before Wait.
type Process interface {
	Stdout() io.Reader
	Wait() error
}

// Runner starts processes. Canceling ctx must stop the process.
type Runner interface {
	Run(ctx context.Context, spec Spec) (Process, error)
}

// Adapter runs messages through the Codex CLI. Create it with New.
type Adapter struct {
	runner  Runner
	log     *slog.Logger
	metrics *metrics
}

// New returns a Codex adapter that starts processes with runner.
func New(runner Runner, opts ...Option) *Adapter {
	o := options{log: slog.Default(), meterProvider: otel.GetMeterProvider()}
	for _, opt := range opts {
		opt(&o)
	}
	return &Adapter{runner: runner, log: o.log, metrics: newMetrics(o.meterProvider)}
}

// NewExec returns a Codex adapter that runs the codex binary from PATH.
func NewExec(opts ...Option) *Adapter {
	return New(execRunner{}, opts...)
}

// Option configures an Adapter.
type Option func(*options)

type options struct {
	log           *slog.Logger
	meterProvider metric.MeterProvider
}

// WithLogger sets where the adapter logs. Logs carry ids and outcomes, never
// message text or agent output.
func WithLogger(l *slog.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.log = l
		}
	}
}

// WithMeterProvider sets where metrics go. The default is the global provider.
func WithMeterProvider(mp metric.MeterProvider) Option {
	return func(o *options) {
		if mp != nil {
			o.meterProvider = mp
		}
	}
}

const meterName = "github.com/iykeevans/konduite/runtime/internal/adapters/codex"

const outcomeStartFailed = "start_failed"

// metrics carry only a bounded outcome: message and session ids would make
// every series unbounded.
type metrics struct {
	executions metric.Int64Counter
	duration   metric.Float64Histogram
}

func newMetrics(mp metric.MeterProvider) *metrics {
	m := mp.Meter(meterName)
	executions, _ := m.Int64Counter("konduite.runtime.codex.executions",
		metric.WithDescription("Codex executions that ended, by outcome."))
	duration, _ := m.Float64Histogram("konduite.runtime.codex.execution.duration",
		metric.WithDescription("Seconds from start to the terminal event of a Codex execution, by outcome."),
		metric.WithUnit("s"))
	return &metrics{executions: executions, duration: duration}
}

func (m *metrics) observe(outcome string, elapsed time.Duration) {
	attrs := metric.WithAttributes(attribute.String("outcome", outcome))
	m.executions.Add(context.Background(), 1, attrs)
	m.duration.Record(context.Background(), elapsed.Seconds(), attrs)
}

// Provider returns "codex".
func (a *Adapter) Provider() string { return Provider }

// Detect runs `codex --version`. A missing binary is not an error; it means
// the provider is not installed here.
func (a *Adapter) Detect(ctx context.Context) (adapters.Detection, error) {
	if err := ctx.Err(); err != nil {
		return adapters.Detection{}, err
	}
	p, err := a.runner.Run(ctx, Spec{Name: binary, Args: []string{"--version"}})
	if errors.Is(err, exec.ErrNotFound) {
		return adapters.Detection{}, nil
	}
	if err != nil {
		return adapters.Detection{}, err
	}
	out, readErr := io.ReadAll(io.LimitReader(p.Stdout(), 4096))
	waitErr := p.Wait()
	if err := ctx.Err(); err != nil {
		return adapters.Detection{}, err
	}
	if readErr != nil || waitErr != nil {
		return adapters.Detection{}, nil
	}
	return adapters.Detection{Installed: true, Version: firstLine(out)}, nil
}

// Capabilities says Codex resumes sessions, can be canceled and streams. It
// does not list sessions.
func (a *Adapter) Capabilities() adapters.Capabilities {
	return adapters.Capabilities{SupportsResume: true, SupportsCancel: true, SupportsStreaming: true}
}

// Start runs one message. A non-empty in.SessionID resumes that session.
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
	p, err := a.runner.Run(ctx, Spec{Name: binary, Args: buildArgs(in), Dir: in.WorkDir})
	if err != nil {
		a.metrics.observe(outcomeStartFailed, time.Since(began))
		a.log.Warn("codex execution not started", "message_id", in.MessageID, "error", err)
		return nil, err
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	h := &handle{
		adapter:   a,
		began:     began,
		id:        "codex-" + hex.EncodeToString(raw[:]),
		messageID: in.MessageID,
		sessionID: in.SessionID,
		events:    make(chan adapters.ExecutionEvent, 16),
	}
	a.log.Info("codex execution started", "execution_id", h.id, "message_id", in.MessageID, "resume", in.SessionID != "")
	go h.run(ctx, p)
	return h, nil
}

// buildArgs puts options first, -C before resume (so it overrides the session's
// settings), and the prompt last after `--` so its text is never read as a flag.
func buildArgs(in adapters.AgentInput) []string {
	args := []string{"exec", "--json", "--sandbox", "read-only"}
	if in.WorkDir != "" {
		args = append(args, "-C", in.WorkDir)
	}
	if in.SessionID != "" {
		args = append(args, "resume", in.SessionID)
	}
	return append(args, "--", in.Content)
}

type handle struct {
	adapter   *Adapter
	began     time.Time
	id        string
	messageID string
	events    chan adapters.ExecutionEvent

	mu        sync.Mutex
	sessionID string
}

func (h *handle) ID() string { return h.id }

// SessionID is empty until a fresh run reports its thread id.
func (h *handle) SessionID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessionID
}

func (h *handle) Events() <-chan adapters.ExecutionEvent { return h.events }

func (h *handle) setSessionID(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sessionID == "" {
		h.sessionID = id
	}
}

func (h *handle) run(ctx context.Context, p Process) {
	defer close(h.events)
	seq := 0
	emit := func(t adapters.EventType, content string, err error) {
		seq++
		h.events <- adapters.ExecutionEvent{
			ExecutionID: h.id,
			InReplyTo:   h.messageID,
			Seq:         seq,
			Type:        t,
			Content:     content,
			Err:         err,
		}
	}
	emit(adapters.EventStarted, "", nil)

	failed := false
	scanner := bufio.NewScanner(p.Stdout())
	scanner.Buffer(make([]byte, 0, 64*1024), maxLineBytes)
	for scanner.Scan() {
		o := parseLine(scanner.Bytes())
		if o.session != "" {
			h.setSessionID(o.session)
		}
		if o.output != "" {
			emit(adapters.EventOutput, o.output, nil)
		}
		failed = failed || o.failed
	}
	scanErr := scanner.Err()
	waitErr := p.Wait()

	elapsed := time.Since(h.began)
	switch {
	case ctx.Err() != nil:
		h.finished("canceled", elapsed)
		emit(adapters.EventCanceled, "", ctx.Err())
	case failed || scanErr != nil || waitErr != nil:
		h.finished("failed", elapsed)
		emit(adapters.EventFailed, "", errExecutionFailed)
	default:
		h.finished("completed", elapsed)
		emit(adapters.EventCompleted, "", nil)
	}
}

func (h *handle) finished(outcome string, elapsed time.Duration) {
	h.adapter.metrics.observe(outcome, elapsed)
	h.adapter.log.Info("codex execution finished", "execution_id", h.id, "message_id", h.messageID, "outcome", outcome, "duration", elapsed)
}

type outcome struct {
	session string
	output  string
	failed  bool
}

type wireEvent struct {
	Type     string `json:"type"`
	ThreadID string `json:"thread_id"`
	Item     struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"item"`
}

// parseLine reads one JSONL line. Unknown and malformed lines yield nothing,
// and their content is never returned or logged.
func parseLine(line []byte) outcome {
	var ev wireEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return outcome{}
	}
	switch ev.Type {
	case "thread.started":
		return outcome{session: ev.ThreadID}
	case "item.completed":
		if ev.Item.Type == "agent_message" {
			return outcome{output: ev.Item.Text}
		}
	case "turn.failed":
		return outcome{failed: true}
	}
	return outcome{}
}

func firstLine(b []byte) string {
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimSpace(line)
	if utf8.RuneCountInString(line) > maxVersionRunes {
		line = string([]rune(line)[:maxVersionRunes])
	}
	return line
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, spec Spec) (Process, error) {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...) //nolint:gosec // name is the fixed codex binary; message text only reaches argv after `--`
	cmd.Dir = spec.Dir
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProcess{cmd: cmd, stdout: stdout}, nil
}

type execProcess struct {
	cmd    *exec.Cmd
	stdout io.Reader
}

func (p *execProcess) Stdout() io.Reader { return p.stdout }
func (p *execProcess) Wait() error       { return p.cmd.Wait() }
