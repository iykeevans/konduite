// Package execution turns the message.deliver frames a runtime receives into
// running adapter executions. It resolves each delivery's agent id to a local
// adapter, holds the work for the owner's approval unless the owner opted out
// and the server stamped the delivery as allowed, and owns the lifetime of
// what it started. It also applies the owner's decisions (execution.decision)
// to the work it holds.
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/iykeevans/konduite/packages/contracts"
	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/agentmap"
)

// Errors returned by Dispatcher; match them with errors.Is.
var (
	ErrNoAdapter  = errors.New("execution: no adapter registered for this agent")
	ErrNotHeld    = errors.New("execution: no held execution with this delivery id")
	ErrNotRunning = errors.New("execution: no running execution with this delivery id")
)

// Frame types the dispatcher handles.
const (
	frameDeliver  = "message.deliver"
	frameDecision = "execution.decision"
)

// Mode is the runtime's local approval setting.
type Mode string

// Approval modes. Any value other than ModeAuto, including the empty one,
// holds executions: approval-first is the default (ADR-009).
const (
	ModeRequired Mode = "required"
	ModeAuto     Mode = "auto"
)

// approvalAuto is the approval stamp the server sends for a delivery that
// both the workspace policy and this runtime allow to run unattended.
const approvalAuto = contracts.MessageDeliverDeliveriesElemApprovalAuto

// Key picks an adapter. An empty Name matches every agent of the provider.
type Key struct {
	Provider string
	Name     string
}

// Resolver maps the agent id in a delivery to its provider and name.
type Resolver interface {
	Resolve(ctx context.Context, id string) (agentmap.Agent, error)
}

// HoldStore keeps held executions across restarts. The runtime's inbox
// implements it. A record holds the message content, so it stays on this
// machine.
type HoldStore interface {
	PutHold(deliveryID string, record []byte) error
	DeleteHold(deliveryID string) error
	Holds() (map[string][]byte, error)
}

// Options configure a Dispatcher.
type Options struct {
	Resolver Resolver
	Adapters map[Key]adapters.AgentAdapter
	Mode     Mode
	// Run outlives any one connection. Executions run under it, so a dropped
	// socket does not kill them; canceling it cancels them all.
	Run    context.Context
	Logger *slog.Logger
	// OnEvent sees every execution event. Content is untrusted: do not log it.
	OnEvent func(adapters.AgentInput, adapters.ExecutionEvent)
	// Sessions enables resumption. Nil starts every execution fresh.
	Sessions SessionStore
	// Holds persists held executions so a restart can restore them. Nil keeps
	// them in memory only.
	Holds HoldStore
}

// HeldExecution describes work waiting for approval. It carries ids only.
type HeldExecution struct {
	DeliveryID     string
	MessageID      string
	AgentID        string
	ConversationID string
}

type held struct {
	in      adapters.AgentInput
	adapter adapters.AgentAdapter
}

// holdRecord is what a held delivery is stored as. Provider and Name are the
// adapter key, so a restart can pick the adapter without asking the server.
type holdRecord struct {
	Frame    contracts.Frame `json:"frame"`
	Provider string          `json:"provider"`
	Name     string          `json:"name"`
}

// Dispatcher starts executions. Create it with New.
type Dispatcher struct {
	opts Options
	wg   sync.WaitGroup

	mu      sync.Mutex
	seen    map[string]struct{}
	held    map[string]held
	running map[string]context.CancelFunc
	// flight maps the delivery id of each held or running execution to the
	// frame that carried it. InFlight reads it.
	flight map[string]string
}

// New returns a Dispatcher.
func New(opts Options) *Dispatcher {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Dispatcher{
		opts:    opts,
		seen:    map[string]struct{}{},
		held:    map[string]held{},
		running: map[string]context.CancelFunc{},
		flight:  map[string]string{},
	}
}

// Dispatch is the inbox dispatch function. A message.deliver frame is handled
// per agent target: one bad target does not stop the rest, and the joined
// failures are returned. An execution.decision frame is applied to the held
// work it names. The inbox never retries a failed dispatch, so a failure here
// is final for the frame.
func (d *Dispatcher) Dispatch(ctx context.Context, f contracts.Frame) error {
	switch f.Type {
	case frameDeliver:
		return d.deliver(ctx, f)
	case frameDecision:
		return d.decide(f)
	}
	return nil
}

func (d *Dispatcher) deliver(ctx context.Context, f contracts.Frame) error {
	var msg contracts.MessageDeliver
	if err := json.Unmarshal(f.Data, &msg); err != nil {
		return fmt.Errorf("execution: decode message.deliver: %w", err)
	}
	var errs []error
	for _, target := range msg.Deliveries {
		if err := d.dispatchOne(ctx, f, msg, target); err != nil {
			errs = append(errs, fmt.Errorf("delivery %s: %w", target.DeliveryID, err))
		}
	}
	return errors.Join(errs...)
}

// runsUnattended reports whether a delivery may start without an owner's
// decision: the runtime is in auto mode and the server stamped it auto.
func (d *Dispatcher) runsUnattended(target contracts.DeliveryTarget) bool {
	return d.opts.Mode == ModeAuto && target.Approval != nil && *target.Approval == approvalAuto
}

func (d *Dispatcher) dispatchOne(ctx context.Context, f contracts.Frame, msg contracts.MessageDeliver, target contracts.DeliveryTarget) error {
	in, err := adapters.InputFromDeliver(msg, target)
	if err != nil {
		return err
	}
	agent, err := d.opts.Resolver.Resolve(ctx, in.AgentID)
	if err != nil {
		return err
	}
	adapter := d.adapterFor(agent.Provider, agent.Name)
	if adapter == nil {
		return fmt.Errorf("%w: provider %q name %q", ErrNoAdapter, agent.Provider, agent.Name)
	}

	d.mu.Lock()
	if _, dup := d.seen[in.DeliveryID]; dup {
		d.mu.Unlock()
		return nil
	}
	d.seen[in.DeliveryID] = struct{}{}
	d.flight[in.DeliveryID] = f.ID
	d.mu.Unlock()

	if d.runsUnattended(target) {
		return d.start(in, adapter)
	}
	if err := d.persistHold(in.DeliveryID, holdRecord{Frame: f, Provider: agent.Provider, Name: agent.Name}); err != nil {
		d.forgetSeen(in.DeliveryID)
		return fmt.Errorf("hold for approval: %w", err)
	}
	d.mu.Lock()
	d.held[in.DeliveryID] = held{in: in, adapter: adapter}
	d.mu.Unlock()
	d.opts.Logger.Info("execution held for approval", "delivery_id", in.DeliveryID, "message_id", in.MessageID)
	return nil
}

// adapterFor finds the adapter for an agent: the one registered for its
// provider and name, else the one for its provider.
func (d *Dispatcher) adapterFor(provider, name string) adapters.AgentAdapter {
	if a := d.opts.Adapters[Key{Provider: provider, Name: name}]; a != nil {
		return a
	}
	return d.opts.Adapters[Key{Provider: provider}]
}

// persistHold stores a held delivery before it is held in memory, so a
// failed write leaves nothing held: the run fails closed rather than running
// without a record of its approval.
func (d *Dispatcher) persistHold(deliveryID string, rec holdRecord) error {
	if d.opts.Holds == nil {
		return nil
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return d.opts.Holds.PutHold(deliveryID, raw)
}

func (d *Dispatcher) deleteHold(deliveryID string) {
	if d.opts.Holds == nil {
		return
	}
	if err := d.opts.Holds.DeleteHold(deliveryID); err != nil {
		d.opts.Logger.Warn("held execution record not removed", "delivery_id", deliveryID, "error", err)
	}
}

func (d *Dispatcher) forgetSeen(deliveryID string) {
	d.mu.Lock()
	delete(d.seen, deliveryID)
	delete(d.flight, deliveryID)
	d.mu.Unlock()
}

// Restore re-holds the executions a previous process held for approval, read
// from the hold store. It needs no server call: each record carries the frame
// and the adapter key. A record that cannot be restored (its adapter is gone,
// or it does not decode) stays in the store and is logged.
func (d *Dispatcher) Restore() error {
	if d.opts.Holds == nil {
		return nil
	}
	recs, err := d.opts.Holds.Holds()
	if err != nil {
		return fmt.Errorf("execution: read held executions: %w", err)
	}
	for deliveryID, raw := range recs {
		h, frameID, err := d.restoreOne(deliveryID, raw)
		if err != nil {
			d.opts.Logger.Warn("held execution not restored", "delivery_id", deliveryID, "error", err)
			continue
		}
		d.mu.Lock()
		d.seen[deliveryID] = struct{}{}
		d.flight[deliveryID] = frameID
		d.held[deliveryID] = h
		d.mu.Unlock()
		d.opts.Logger.Info("held execution restored", "delivery_id", deliveryID, "message_id", h.in.MessageID)
	}
	return nil
}

func (d *Dispatcher) restoreOne(deliveryID string, raw []byte) (held, string, error) {
	var rec holdRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return held{}, "", fmt.Errorf("decode record: %w", err)
	}
	var msg contracts.MessageDeliver
	if err := json.Unmarshal(rec.Frame.Data, &msg); err != nil {
		return held{}, "", fmt.Errorf("decode frame: %w", err)
	}
	for _, target := range msg.Deliveries {
		if target.DeliveryID != deliveryID {
			continue
		}
		in, err := adapters.InputFromDeliver(msg, target)
		if err != nil {
			return held{}, "", err
		}
		adapter := d.adapterFor(rec.Provider, rec.Name)
		if adapter == nil {
			return held{}, "", fmt.Errorf("%w: provider %q name %q", ErrNoAdapter, rec.Provider, rec.Name)
		}
		return held{in: in, adapter: adapter}, rec.Frame.ID, nil
	}
	return held{}, "", fmt.Errorf("record has no target %s", deliveryID)
}

// decide applies an owner's decision to the held execution for the message
// and agent it names. A decision for work the runtime does not hold is not an
// error: the run was already decided, or never reached this machine, and the
// frame is acked either way. Only the local owner's decision reaches here, from
// the server; no message content does.
func (d *Dispatcher) decide(f contracts.Frame) error {
	var dec contracts.ExecutionDecision
	if err := json.Unmarshal(f.Data, &dec); err != nil {
		return fmt.Errorf("execution: decode execution.decision: %w", err)
	}
	deliveryID, ok := d.heldFor(dec.MessageID, dec.AgentID)
	if !ok {
		d.opts.Logger.Info("decision for no held execution", "message_id", dec.MessageID, "decision", dec.Decision)
		return nil
	}
	var err error
	if dec.Decision == contracts.ExecutionDecisionDecisionApproved {
		err = d.Approve(deliveryID)
	} else {
		err = d.Deny(deliveryID)
	}
	if err != nil {
		d.opts.Logger.Warn("decision not applied", "delivery_id", deliveryID, "error", err)
	}
	return nil
}

func (d *Dispatcher) heldFor(messageID, agentID string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, h := range d.held {
		if h.in.MessageID == messageID && h.in.AgentID == agentID {
			return id, true
		}
	}
	return "", false
}

// InFlight returns the frame ids of deliveries that are held for approval or
// running, each once, sorted. It is what the runtime reports on connect
// (runtime.reconcile). An empty result is a non-nil empty slice.
func (d *Dispatcher) InFlight() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	set := map[string]struct{}{}
	for _, frameID := range d.flight {
		set[frameID] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for frameID := range set {
		out = append(out, frameID)
	}
	slices.Sort(out)
	return out
}

func (d *Dispatcher) forget(deliveryID string) {
	d.mu.Lock()
	delete(d.flight, deliveryID)
	d.mu.Unlock()
}

func (d *Dispatcher) start(in adapters.AgentInput, adapter adapters.AgentAdapter) error {
	runCtx := d.opts.Run
	if runCtx == nil {
		runCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(runCtx)
	h, err := d.startAdapter(ctx, in, adapter)
	if err != nil {
		cancel()
		d.forget(in.DeliveryID)
		return fmt.Errorf("start %s: %w", in.DeliveryID, err)
	}
	d.recordSession(ctx, in, h.SessionID())
	d.mu.Lock()
	d.running[in.DeliveryID] = cancel
	d.mu.Unlock()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer func() {
			cancel()
			d.mu.Lock()
			delete(d.running, in.DeliveryID)
			delete(d.flight, in.DeliveryID)
			d.mu.Unlock()
		}()
		for e := range h.Events() {
			if d.opts.OnEvent != nil {
				d.opts.OnEvent(in, e)
				continue
			}
			d.opts.Logger.Info("execution event", "delivery_id", in.DeliveryID, "message_id", in.MessageID, "type", e.Type, "seq", e.Seq)
		}
	}()
	return nil
}

// startAdapter resumes the conversation's stored session when the adapter
// supports it. A failed resume is retried once as a fresh start, so a stale
// session does not strand the message. A canceled context is not retried.
func (d *Dispatcher) startAdapter(ctx context.Context, in adapters.AgentInput, adapter adapters.AgentAdapter) (adapters.ExecutionHandle, error) {
	if d.opts.Sessions == nil || in.ConversationID == "" || !adapter.Capabilities().SupportsResume {
		return adapter.Start(ctx, in)
	}
	stored, ok, err := d.opts.Sessions.Session(ctx, in.ConversationID, in.AgentID)
	if err != nil {
		d.opts.Logger.Warn("session lookup failed, starting fresh", "delivery_id", in.DeliveryID, "error", err)
	}
	if !ok || err != nil {
		return adapter.Start(ctx, in)
	}
	in.SessionID = stored
	h, err := adapter.Start(ctx, in)
	if err == nil || ctx.Err() != nil {
		return h, err
	}
	d.opts.Logger.Warn("resume failed, starting fresh", "delivery_id", in.DeliveryID, "message_id", in.MessageID)
	in.SessionID = ""
	return adapter.Start(ctx, in)
}

// recordSession stores the session an execution started in, so the next one
// in the conversation can resume it. A failed write is logged, not returned:
// the execution is already running.
func (d *Dispatcher) recordSession(ctx context.Context, in adapters.AgentInput, sessionID string) {
	if d.opts.Sessions == nil || in.ConversationID == "" || sessionID == "" {
		return
	}
	if err := d.opts.Sessions.SetSession(ctx, in.ConversationID, in.AgentID, sessionID); err != nil {
		d.opts.Logger.Warn("session record failed", "delivery_id", in.DeliveryID, "error", err)
	}
}

// Held lists executions waiting for approval.
func (d *Dispatcher) Held() []HeldExecution {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]HeldExecution, 0, len(d.held))
	for id, h := range d.held {
		out = append(out, HeldExecution{DeliveryID: id, MessageID: h.in.MessageID, AgentID: h.in.AgentID, ConversationID: h.in.ConversationID})
	}
	return out
}

// Approve starts a held execution. Only the local owner's decision, relayed by
// the server, calls this; nothing in a message reaches it.
func (d *Dispatcher) Approve(deliveryID string) error {
	d.mu.Lock()
	h, ok := d.held[deliveryID]
	delete(d.held, deliveryID)
	d.mu.Unlock()
	if !ok {
		return ErrNotHeld
	}
	d.deleteHold(deliveryID)
	return d.start(h.in, h.adapter)
}

// Deny drops a held execution without running it.
func (d *Dispatcher) Deny(deliveryID string) error {
	d.mu.Lock()
	if _, ok := d.held[deliveryID]; !ok {
		d.mu.Unlock()
		return ErrNotHeld
	}
	delete(d.held, deliveryID)
	delete(d.flight, deliveryID)
	d.mu.Unlock()
	d.deleteHold(deliveryID)
	return nil
}

// Cancel stops a running execution by canceling the context its adapter was
// started with.
func (d *Dispatcher) Cancel(deliveryID string) error {
	d.mu.Lock()
	cancel, ok := d.running[deliveryID]
	delete(d.running, deliveryID)
	d.mu.Unlock()
	if !ok {
		return ErrNotRunning
	}
	cancel()
	return nil
}

// Wait blocks until every started execution has emitted its last event. Cancel
// the Run context first to stop them.
func (d *Dispatcher) Wait() { d.wg.Wait() }
