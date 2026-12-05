// Package subprocess runs a third-party agent as a child process declared in the
// runtime config file. The child reads one JSON request on stdin and writes JSON
// lines on stdout; docs/adapters/custom-adapters.md is the protocol reference.
// Child output is untrusted text and is never logged here.
package subprocess

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// Protocol names the request format the child is sent.
const Protocol = "konduite.adapter/v1"

const (
	// maxOutputBytes caps everything a child writes to stdout. A child that
	// exceeds it is killed and its execution fails.
	maxOutputBytes = 1 << 20
	// killGrace bounds how long Wait blocks on pipes a killed child left open.
	killGrace = 5 * time.Second
	// maxProviderLen is the schema limit on provider names in runtime.hello.
	maxProviderLen = 64
)

var (
	// ErrInvalidSpec is returned by New for a spec the wire contract or the OS would reject.
	ErrInvalidSpec = errors.New("subprocess: invalid adapter spec")
	// ErrChildFailed is the failure reported when the child says it failed or exits non-zero.
	ErrChildFailed = errors.New("subprocess: agent reported a failure")
	// ErrOutputTooLarge is the failure for a child whose stdout exceeds the cap.
	ErrOutputTooLarge = errors.New("subprocess: agent output exceeds the size limit")
	// ErrUnknownMessage is the failure for a stdout line with an unrecognized type.
	ErrUnknownMessage = errors.New("subprocess: agent sent an unknown message type")
	// ErrNoResult is the failure for a child that exits without a terminal line.
	ErrNoResult = errors.New("subprocess: agent exited without a result")
)

var (
	providerPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	envPattern      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// Spec describes one custom adapter. Args and EnvAllow hold names and values
// from the config file, never credentials: a secret reaches the child through
// the environment variable named in EnvAllow.
type Spec struct {
	Provider     string
	Command      string
	Args         []string
	EnvAllow     []string
	Capabilities adapters.Capabilities
}

// Adapter runs executions as child processes. It implements adapters.AgentAdapter.
type Adapter struct {
	spec Spec
}

// New validates the spec and returns an adapter. Session listing is never
// offered, so SupportsSessionList is ignored.
func New(spec Spec) (*Adapter, error) {
	if !providerPattern.MatchString(spec.Provider) || len(spec.Provider) > maxProviderLen {
		return nil, fmt.Errorf("%w: provider %q must match ^[a-z][a-z0-9_]*$ and be at most %d characters", ErrInvalidSpec, spec.Provider, maxProviderLen)
	}
	if spec.Command == "" || strings.ContainsRune(spec.Command, 0) {
		return nil, fmt.Errorf("%w: provider %q needs a command", ErrInvalidSpec, spec.Provider)
	}
	for _, name := range spec.EnvAllow {
		if !envPattern.MatchString(name) {
			return nil, fmt.Errorf("%w: provider %q env_allow entry %q is not a variable name", ErrInvalidSpec, spec.Provider, name)
		}
	}
	if err := spec.Capabilities.Validate(); err != nil {
		return nil, fmt.Errorf("%w: provider %q: %w", ErrInvalidSpec, spec.Provider, err)
	}
	spec.Args = append([]string(nil), spec.Args...)
	spec.EnvAllow = append([]string(nil), spec.EnvAllow...)
	spec.Capabilities.SupportsSessionList = false
	return &Adapter{spec: spec}, nil
}

// Provider returns the configured provider name.
func (a *Adapter) Provider() string { return a.spec.Provider }

// Capabilities returns the configured capabilities.
func (a *Adapter) Capabilities() adapters.Capabilities { return a.spec.Capabilities }

// Detect reports the adapter as installed when its command resolves on PATH
// or is an executable path. The resolved path stays local.
func (a *Adapter) Detect(ctx context.Context) (adapters.Detection, error) {
	if err := ctx.Err(); err != nil {
		return adapters.Detection{}, err
	}
	path, err := exec.LookPath(a.spec.Command)
	if err != nil {
		return adapters.Detection{}, nil
	}
	return adapters.Detection{Installed: true, Path: path}, nil
}

// Start runs the child for one message. Canceling ctx kills the child and
// ends the execution with a canceled event.
func (a *Adapter) Start(ctx context.Context, in adapters.AgentInput) (adapters.ExecutionHandle, error) {
	if in.MessageID == "" {
		return nil, adapters.ErrMissingMessageID
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if in.SessionID != "" && !a.spec.Capabilities.SupportsResume {
		return nil, adapters.ErrResumeUnsupported
	}
	id, err := newExecutionID()
	if err != nil {
		return nil, err
	}

	runCtx, stop := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, a.spec.Command, a.spec.Args...) // #nosec G204 -- the command is declared by the local user in the runtime config
	cmd.Env = a.env()
	cmd.Stderr = io.Discard
	cmd.WaitDelay = killGrace
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stop()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stop()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stop()
		return nil, fmt.Errorf("subprocess: start provider %s: %w", a.spec.Provider, err)
	}

	h := &handle{
		id:        id,
		inReplyTo: in.MessageID,
		sessionID: in.SessionID,
		events:    make(chan adapters.ExecutionEvent, 4),
	}
	go h.run(ctx, stop, cmd, stdin, stdout, newRequest(in))
	return h, nil
}

// env is the child's whole environment: PATH and HOME, plus only the
// variables the config names in env_allow.
func (a *Adapter) env() []string {
	env := make([]string, 0, 2+len(a.spec.EnvAllow))
	for _, name := range append([]string{"PATH", "HOME"}, a.spec.EnvAllow...) {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

type handle struct {
	id        string
	inReplyTo string
	sessionID string
	events    chan adapters.ExecutionEvent
	seq       int
}

func (h *handle) ID() string                             { return h.id }
func (h *handle) SessionID() string                      { return h.sessionID }
func (h *handle) Events() <-chan adapters.ExecutionEvent { return h.events }

func (h *handle) emit(t adapters.EventType, content string, err error) {
	h.seq++
	h.events <- adapters.ExecutionEvent{
		ExecutionID: h.id,
		InReplyTo:   h.inReplyTo,
		Seq:         h.seq,
		Type:        t,
		Content:     content,
		Err:         err,
	}
}

// run reads the child's stdout until a terminal line, then reaps the child.
// The first terminal line wins; a child that exits without one fails.
func (h *handle) run(parent context.Context, stop context.CancelFunc, cmd *exec.Cmd, stdin io.WriteCloser, stdout io.Reader, req request) {
	defer close(h.events)
	h.emit(adapters.EventStarted, "", nil)

	go func() {
		_ = json.NewEncoder(stdin).Encode(req)
		_ = stdin.Close()
	}()

	var (
		final    adapters.EventType
		finalErr error
		readErr  error
	)
	dec := json.NewDecoder(&capReader{r: stdout, max: maxOutputBytes})
	for final == "" {
		var msg message
		if err := dec.Decode(&msg); err != nil {
			readErr = err
			break
		}
		switch msg.Type {
		case "output":
			h.emit(adapters.EventOutput, msg.Content, nil)
		case "completed":
			final = adapters.EventCompleted
		case "failed":
			final, finalErr = adapters.EventFailed, ErrChildFailed
		default:
			final, finalErr = adapters.EventFailed, ErrUnknownMessage
		}
	}

	// Stopping kills a child that is still running, such as one that lingers
	// after its terminal line. The exit status only matters when no terminal
	// line arrived.
	stop()
	waitErr := cmd.Wait()
	if final == "" {
		switch {
		case parent.Err() != nil:
			final, finalErr = adapters.EventCanceled, parent.Err()
		case errors.Is(readErr, ErrOutputTooLarge):
			final, finalErr = adapters.EventFailed, ErrOutputTooLarge
		case readErr != nil && !errors.Is(readErr, io.EOF):
			final, finalErr = adapters.EventFailed, ErrNoResult
		case waitErr != nil:
			final, finalErr = adapters.EventFailed, ErrChildFailed
		default:
			final, finalErr = adapters.EventFailed, ErrNoResult
		}
	}
	h.emit(final, "", finalErr)
}

// capReader fails once more than max bytes have been read, so a runaway child
// cannot grow the runtime's memory.
type capReader struct {
	r   io.Reader
	max int64
	n   int64
}

func (c *capReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		return 0, ErrOutputTooLarge
	}
	return n, err
}

// request is the JSON object written to the child's stdin.
type request struct {
	Protocol       string `json:"protocol"`
	MessageID      string `json:"message_id"`
	DeliveryID     string `json:"delivery_id"`
	AgentID        string `json:"agent_id"`
	ConversationID string `json:"conversation_id"`
	ParentID       string `json:"parent_id,omitempty"`
	SenderType     string `json:"sender_type"`
	SenderID       string `json:"sender_id"`
	Kind           string `json:"kind"`
	Content        string `json:"content"`
	Untrusted      bool   `json:"untrusted"`
	SessionID      string `json:"session_id,omitempty"`
	WorkDir        string `json:"work_dir,omitempty"`
}

func newRequest(in adapters.AgentInput) request {
	kind := in.Kind
	if kind == "" {
		kind = adapters.KindText
	}
	return request{
		Protocol:       Protocol,
		MessageID:      in.MessageID,
		DeliveryID:     in.DeliveryID,
		AgentID:        in.AgentID,
		ConversationID: in.ConversationID,
		ParentID:       in.ParentID,
		SenderType:     in.Sender.Type,
		SenderID:       in.Sender.ID,
		Kind:           string(kind),
		Content:        in.Content,
		Untrusted:      true,
		SessionID:      in.SessionID,
		WorkDir:        in.WorkDir,
	}
}

// message is one stdout line from the child.
type message struct {
	Type    string `json:"type"`
	Content string `json:"content"`
}

func newExecutionID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "sub-" + hex.EncodeToString(raw[:]), nil
}
