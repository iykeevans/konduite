// Package runtimetest runs a runtime for tests. It wires the same pieces as
// `agenthub start`: the WebSocket connection, the durable inbox, the
// execution dispatcher and the echo adapter. The caller supplies the server
// URL, a token source and the approval mode. Faults are injected at the
// inbox's ack send, so the code that records, acks and dedupes is the real
// code.
package runtimetest

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
	"github.com/iykeevans/konduite/runtime/internal/agentmap"
	"github.com/iykeevans/konduite/runtime/internal/connection"
	"github.com/iykeevans/konduite/runtime/internal/execution"
	"github.com/iykeevans/konduite/runtime/internal/inbox"
)

// ErrAckDropped is what a DropAcks fault returns from the ack send. The
// inbox has recorded the frame by then, and the connection closes without
// the ack leaving.
var ErrAckDropped = errors.New("runtimetest: ack dropped by fault injection")

// Fault says how the runtime misbehaves when it acks a pushed frame.
type Fault int

const (
	// Healthy sends every ack.
	Healthy Fault = iota
	// DropAcks records the frame, then fails the ack send, so the
	// connection closes before the ack leaves.
	DropAcks
	// MuteAcks records and dispatches the frame but never acks it.
	MuteAcks
)

// Mode is a runtime's approval mode. The aliases let a test outside the
// runtime module set it without importing an internal package.
type Mode = execution.Mode

// Approval modes for Options.Approval.
const (
	ModeAuto     = execution.ModeAuto
	ModeRequired = execution.ModeRequired
)

// Agent is an agent this runtime hosts, as the server knows it.
type Agent struct {
	ID       string
	Provider string
	Name     string
}

// Options configure a Runtime. ServerURL, Token, Hello, Agents and InboxPath
// are required.
type Options struct {
	// ServerURL is the API's http(s) base URL.
	ServerURL string
	// Token returns a runtime access token for each dial.
	Token func(ctx context.Context) (string, error)
	Hello contracts.RuntimeHello
	// Agents lists the agents this runtime hosts; the dispatcher resolves
	// delivery targets through it.
	Agents func(ctx context.Context) ([]Agent, error)
	// InboxPath is the bbolt file for the inbox.
	InboxPath string
	// Approval is ModeAuto or ModeRequired. Empty means auto.
	Approval Mode
	// Observe, when set, sees every frame before the inbox handles it.
	Observe func(contracts.Frame)
	// Blocking serves the echo provider with a Blocking adapter, whose runs
	// stay open until canceled, instead of the echo adapter that finishes at
	// once. The echo counts are then not used for those agents.
	Blocking bool
	// Acked, when set, is called with the event id of each runtime.event_ack
	// that was sent, so a test can wait for an ack instead of polling.
	Acked  func(eventID string)
	Logger *slog.Logger
}

// Runtime is one runtime process. Connect dials; Close stops everything.
type Runtime struct {
	opts    Options
	inbox   *inbox.Inbox
	disp    *execution.Dispatcher
	echo    *echo.Adapter
	block   *Blocking       // set when Options.Blocking is
	life    context.Context // lives until Close; each connection is a child of it
	stop    context.CancelFunc
	handler connection.Handler

	mu     sync.Mutex
	fault  Fault
	conn   *connection.Conn
	cancel context.CancelFunc
	done   chan struct{}
	closed websocket.StatusCode

	inflight int           // frames the inbox is handling now
	idle     chan struct{} // closed when inflight drops to zero
}

// New opens the inbox and builds the dispatcher. It does not connect.
func New(opts Options) (*Runtime, error) {
	if opts.Token == nil || opts.Agents == nil || opts.ServerURL == "" || opts.InboxPath == "" {
		return nil, errors.New("runtimetest: ServerURL, Token, Agents and InboxPath are required")
	}
	if opts.Approval == "" {
		opts.Approval = execution.ModeAuto
	}
	in, err := inbox.Open(filepath.Clean(opts.InboxPath))
	if err != nil {
		return nil, err
	}
	runCtx, stop := context.WithCancel(context.Background())
	ad := echo.New()
	var served adapters.AgentAdapter = ad
	r := &Runtime{opts: opts, inbox: in, echo: ad, life: runCtx, stop: stop}
	if opts.Blocking {
		r.block = NewBlocking()
		served = r.block
	}
	r.disp = execution.New(execution.Options{
		Resolver: agentmap.New(func(ctx context.Context) ([]agentmap.Agent, error) {
			list, err := opts.Agents(ctx)
			out := make([]agentmap.Agent, len(list))
			for i, a := range list {
				out[i] = agentmap.Agent{ID: a.ID, Provider: a.Provider, Name: a.Name}
			}
			return out, err
		}),
		Adapters: map[execution.Key]adapters.AgentAdapter{{Provider: echo.Provider}: served},
		Mode:     opts.Approval,
		Run:      runCtx,
		Logger:   opts.Logger,
		Holds:    in,
		Reports:  in,
		Runs:     in,
		Report:   r.sendReport,
	})
	if err := r.disp.Restore(); err != nil {
		_ = in.Close()
		return nil, err
	}
	r.handler = in.AckAfter(map[string]bool{cancelFrame: true}, r.sendAck, r.disp.CancelFrame,
		in.Handler(map[string]bool{deliverFrame: true, decisionFrame: true}, r.sendAck, r.disp.Dispatch))
	return r, nil
}

// SetFault changes how the next acks leave the runtime.
func (r *Runtime) SetFault(f Fault) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fault = f
}

// Connect dials with a fresh token and sends runtime.hello. The connection
// runs in the background until it ends; Disconnected reports that.
func (r *Runtime) Connect(ctx context.Context) error {
	tok, err := r.opts.Token(ctx)
	if err != nil {
		return err
	}
	conn, err := connection.Dial(ctx, connection.Options{
		ServerURL: r.opts.ServerURL,
		Token:     tok,
		Hello:     r.opts.Hello,
		Handler:   r.handle,
		Running:   r.disp.RunningSet,
	})
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(r.life)
	done := make(chan struct{})
	r.mu.Lock()
	r.conn, r.cancel, r.done = conn, cancel, done
	r.mu.Unlock()
	go func() {
		if err := r.disp.ResendReports(runCtx); err != nil && r.opts.Logger != nil {
			r.opts.Logger.Warn("pending status reports not resent", "err", err)
		}
	}()
	go func() {
		defer close(done)
		err := conn.Run(runCtx)
		if err != nil && r.opts.Logger != nil {
			r.opts.Logger.Warn("connection ended", "err", err)
		}
		var d *connection.Disconnected
		if errors.As(err, &d) {
			r.mu.Lock()
			r.closed = d.Code
			r.mu.Unlock()
		}
	}()
	return nil
}

// Disconnected is closed when the current connection has ended for any
// reason, including Disconnect.
func (r *Runtime) Disconnected() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.done
}

// Disconnect closes the current connection. The server sees a normal close.
func (r *Runtime) Disconnect() {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CloseStatus is the close code of the last connection that ended with a
// disconnect error: the server's code, or -1 when it dropped without one.
func (r *Runtime) CloseStatus() websocket.StatusCode {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// Invocations reports how many times the echo adapter ran for a message.
func (r *Runtime) Invocations(messageID string) int { return r.echo.Invocations(messageID) }

// Crash drops the connection and closes the inbox without stopping the runs or
// letting them record an outcome, as a killed process would. What the inbox holds
// at that moment is what a new Runtime on the same InboxPath finds. Close still
// has to be called to stop the leaked runs.
func (r *Runtime) Crash() {
	r.Disconnect()
	_ = r.inbox.Close()
}

// Close stops running executions, waits for them and closes the inbox.
func (r *Runtime) Close() error {
	r.Disconnect()
	r.stop()
	// A frame still in the handler can start an execution, and WaitGroup.Add
	// must not race with Wait.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = r.Quiesce(ctx)
	r.disp.Wait()
	return r.inbox.Close()
}

// Quiesce waits until the inbox is not handling a frame. The ack goes out
// before the dispatch, so a caller that has seen an ack must call Quiesce
// before it counts adapter invocations.
func (r *Runtime) Quiesce(ctx context.Context) error {
	r.mu.Lock()
	if r.inflight == 0 {
		r.mu.Unlock()
		return nil
	}
	idle := r.idle
	r.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Runtime) handle(ctx context.Context, f contracts.Frame) error {
	r.mu.Lock()
	if r.inflight == 0 {
		r.idle = make(chan struct{})
	}
	r.inflight++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.inflight--
		if r.inflight == 0 {
			close(r.idle)
		}
		r.mu.Unlock()
	}()
	if r.opts.Observe != nil {
		r.opts.Observe(f)
	}
	return r.handler(ctx, f)
}

const (
	deliverFrame  = "message.deliver"
	decisionFrame = "execution.decision"
	cancelFrame   = "execution.cancel"
)

// Blocking returns the blocking adapter, or nil when Options.Blocking is unset.
func (r *Runtime) Blocking() *Blocking { return r.block }

// sendReport sends a status frame on the current connection. With none it
// fails, and the report stays stored for the next connect.
func (r *Runtime) sendReport(ctx context.Context, f contracts.Frame) error {
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return errors.New("runtimetest: not connected")
	}
	return conn.Send(ctx, f)
}

// Held lists the runs the runtime holds for approval.
func (r *Runtime) Held() []execution.HeldExecution { return r.disp.Held() }

// PendingReports is how many status reports the server has not acked.
func (r *Runtime) PendingReports() (int, error) {
	recs, err := r.inbox.Reports()
	return len(recs), err
}

func (r *Runtime) sendAck(ctx context.Context, f contracts.Frame) error {
	r.mu.Lock()
	fault, conn := r.fault, r.conn
	r.mu.Unlock()
	switch fault {
	case DropAcks:
		return ErrAckDropped
	case MuteAcks:
		return nil
	}
	if err := conn.Send(ctx, f); err != nil {
		return err
	}
	if r.opts.Acked != nil {
		var ack contracts.RuntimeEventAck
		if json.Unmarshal(f.Data, &ack) == nil {
			r.opts.Acked(ack.EventID)
		}
	}
	return nil
}
