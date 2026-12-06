// Package execution turns the message.deliver frames a runtime receives into
// running adapter executions. It resolves each delivery's agent id to a local
// adapter, holds the work for the owner's approval unless the owner opted out
// and the server stamped the delivery as allowed, and owns the lifetime of
// what it started. It also applies the owner's decisions (execution.decision)
// to the work it holds.
package execution

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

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

// inRun is a started execution: how to stop it and the input it started with.
type inRun struct {
	cancel context.CancelFunc
	in     adapters.AgentInput
	// finished closes once the adapter's last event is read and the final
	// status is reported.
	finished chan struct{}
}

// Frame types the dispatcher handles.
const (
	frameDeliver   = "message.deliver"
	frameDecision  = "execution.decision"
	frameStatus    = "execution.status"
	frameStatusAck = "execution.status_ack"
	frameCancel    = "execution.cancel"

	frameSessionUpdated = "runtime.session.updated"
	maxSessionIDRunes   = 256
)

// DefaultHoldTTL is how long a held run waits for a decision when Options sets
// no HoldTTL: the server's pending-delivery TTL, after which it has given up on
// the delivery anyway.
const DefaultHoldTTL = 7 * 24 * time.Hour

// reportNamespace seeds the id of a status report. Changing it changes every
// id, so a report persisted before the change would be resent under a new id.
var reportNamespace = uuid.MustParse("c3a8f1d2-5b7e-4a90-8f64-2d1e9b0a7c55")

// DefaultStopTimeout is how long a cancel waits for the adapter to stop when
// Options sets no StopTimeout. A cancel that outlasts it is reported and
// completed anyway, so a hung adapter cannot keep the server resending the
// cancel forever.
const DefaultStopTimeout = 10 * time.Second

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

// ReportStore keeps status reports until the server acks them. The runtime's
// inbox implements it.
type ReportStore interface {
	PutReport(frameID string, record []byte) error
	DeleteReport(frameID string) error
	Reports() (map[string][]byte, error)
}

// RunStore keeps a record of each execution from before its adapter starts
// until its final report is stored. The runtime's inbox implements it. A record
// holds ids only, so a restart can tell which runs the previous process lost.
type RunStore interface {
	PutRun(deliveryID string, record []byte) error
	DeleteRun(deliveryID string) error
	Runs() (map[string][]byte, error)
}

// runRecord is what a started execution is stored as.
type runRecord struct {
	MessageID string `json:"message_id"`
	AgentID   string `json:"agent_id"`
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
	// SessionReport sends a runtime.session.updated frame for the provider
	// session an execution runs in. Best effort: a failure is logged and not
	// resent, since the next execution reports the session again. Nil reports
	// nothing.
	SessionReport func(context.Context, contracts.Frame) error
	// Holds persists held executions so a restart can restore them. Nil keeps
	// them in memory only.
	Holds HoldStore
	// Report sends a status frame to the server. A failure is not an error for
	// the run: the report stays in Reports and goes out again on the next
	// connect (ResendReports). Nil reports nothing.
	Report func(context.Context, contracts.Frame) error
	// Reports keeps status reports until the server acks them. Nil keeps none,
	// so a report that fails to send is lost.
	Reports ReportStore
	// Runs persists started executions so a restart can report the ones it
	// lost (Restore). Nil keeps no record, and a crash loses the run silently.
	Runs RunStore
	// Post writes a run's summary to its conversation as the agent. key is
	// stable per run and status, so a retry cannot duplicate it. A failure is
	// logged and not retried. Nil posts nothing.
	Post func(ctx context.Context, in adapters.AgentInput, content, key string) error
	// HoldTTL is how long a run may wait for a decision before ExpireHolds
	// drops it. Zero means DefaultHoldTTL.
	HoldTTL time.Duration
	// StopTimeout bounds how long CancelFrame waits for a canceled adapter to
	// emit its last event before it reports cancelled and completes anyway.
	// Zero means DefaultStopTimeout.
	StopTimeout time.Duration
	// Now is the clock for hold ages. Nil means time.Now.
	Now func() time.Time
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
	agent   agentmap.Agent
	heldAt  time.Time
}

// holdRecord is what a held delivery is stored as. Provider and Name are the
// adapter key, so a restart can pick the adapter without asking the server.
type holdRecord struct {
	Frame    contracts.Frame `json:"frame"`
	Provider string          `json:"provider"`
	Name     string          `json:"name"`
	// HeldAt dates the hold for expiry. A record written before it existed has
	// none and is dated when it is restored.
	HeldAt time.Time `json:"held_at,omitempty"`
}

// Dispatcher starts executions. Create it with New.
type Dispatcher struct {
	opts Options
	wg   sync.WaitGroup

	mu      sync.Mutex
	seen    map[string]struct{}
	held    map[string]held
	running map[string]inRun
	// flight maps the delivery id of each held or running execution to the
	// frame that carried it. InFlight reads it.
	flight map[string]string
	// cancelling maps the frame id of each cancel being applied to the done
	// callbacks waiting on it, so a resend while the stop is in progress adds
	// its callback and does not stop the run again.
	cancelling map[string][]func()
}

// New returns a Dispatcher.
func New(opts Options) *Dispatcher {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.HoldTTL <= 0 {
		opts.HoldTTL = DefaultHoldTTL
	}
	if opts.StopTimeout <= 0 {
		opts.StopTimeout = DefaultStopTimeout
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Dispatcher{
		opts:    opts,
		seen:    map[string]struct{}{},
		held:    map[string]held{},
		running: map[string]inRun{},
		flight:  map[string]string{},

		cancelling: map[string][]func(){},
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
	case frameStatusAck:
		return d.statusAcked(f)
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
		return d.start(in, adapter, agent)
	}
	now := d.opts.Now()
	if err := d.persistHold(in.DeliveryID, holdRecord{Frame: f, Provider: agent.Provider, Name: agent.Name, HeldAt: now}); err != nil {
		d.forgetSeen(in.DeliveryID)
		return fmt.Errorf("hold for approval: %w", err)
	}
	d.mu.Lock()
	d.held[in.DeliveryID] = held{in: in, adapter: adapter, agent: agent, heldAt: now}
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
	if err := d.restoreRuns(); err != nil {
		return err
	}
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
	d.ExpireHolds()
	return nil
}

// ExpireHolds drops every hold older than HoldTTL: the record is deleted, the
// run is forgotten and reported cancelled, so the server stops waiting for an
// approval nobody gave. A late decision for it is then ignored like any
// decision for a run the runtime does not hold. It returns how many it
// dropped. Run it at start and on a timer (RunExpiry).
func (d *Dispatcher) ExpireHolds() int {
	cutoff := d.opts.Now().Add(-d.opts.HoldTTL)
	type expired struct {
		deliveryID string
		in         adapters.AgentInput
	}
	var gone []expired
	d.mu.Lock()
	for id, h := range d.held {
		if h.heldAt.Before(cutoff) {
			gone = append(gone, expired{id, h.in})
			delete(d.held, id)
			delete(d.flight, id)
		}
	}
	d.mu.Unlock()
	for _, e := range gone {
		d.deleteHold(e.deliveryID)
		d.opts.Logger.Info("held execution expired", "delivery_id", e.deliveryID, "message_id", e.in.MessageID)
		d.report(e.in, contracts.ExecutionStatusStatusCancelled)
	}
	return len(gone)
}

// RunExpiry calls ExpireHolds every interval until ctx ends.
func (d *Dispatcher) RunExpiry(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.ExpireHolds()
		}
	}
}

// report records a status for the run and sends it. The record is written
// before the send, so a dropped connection cannot lose it; the server's
// execution.status_ack removes it. The frame id derives from the delivery id
// and the status, so a resend dedupes on the server.
func (d *Dispatcher) report(in adapters.AgentInput, status contracts.ExecutionStatusStatus) {
	d.reportRun(in.DeliveryID, in.MessageID, in.AgentID, status, nil)
}

// reportID is the frame id of a status report, derived from the delivery id and
// the status, so a resend reuses it.
func reportID(deliveryID string, status contracts.ExecutionStatusStatus) string {
	return uuid.NewSHA1(reportNamespace, []byte(deliveryID+"|"+string(status))).String()
}

func (d *Dispatcher) reportRun(deliveryID, messageID, agentID string, status contracts.ExecutionStatusStatus, reason *contracts.ExecutionStatusReason) {
	if d.opts.Report == nil {
		return
	}
	raw, err := json.Marshal(contracts.ExecutionStatus{MessageID: messageID, AgentID: agentID, Status: status, Reason: reason})
	if err != nil {
		d.opts.Logger.Warn("status report not built", "delivery_id", deliveryID, "error", err)
		return
	}
	f := contracts.Frame{
		ID:      reportID(deliveryID, status),
		Type:    frameStatus,
		Version: 1,
		SentAt:  d.opts.Now().UTC(),
		Data:    raw,
	}
	if d.opts.Reports != nil {
		rec, err := json.Marshal(f)
		if err == nil {
			err = d.opts.Reports.PutReport(f.ID, rec)
		}
		if err != nil {
			d.opts.Logger.Warn("status report not stored", "delivery_id", deliveryID, "error", err)
		}
	}
	if err := d.opts.Report(d.runContext(), f); err != nil {
		d.opts.Logger.Debug("status report not sent, will resend on connect", "delivery_id", deliveryID, "status", status, "error", err)
	}
}

// ResendReports sends every report the server has not acked. Call it after a
// connection is up. Reports go out in no particular order; the server applies
// the state machine, so a late running after a finish changes nothing.
func (d *Dispatcher) ResendReports(ctx context.Context) error {
	if d.opts.Reports == nil || d.opts.Report == nil {
		return nil
	}
	recs, err := d.opts.Reports.Reports()
	if err != nil {
		return fmt.Errorf("execution: read pending reports: %w", err)
	}
	var errs []error
	for id, raw := range recs {
		var f contracts.Frame
		if err := json.Unmarshal(raw, &f); err != nil {
			d.opts.Logger.Warn("pending report unreadable, dropped", "frame_id", id, "error", err)
			_ = d.opts.Reports.DeleteReport(id)
			continue
		}
		if err := d.opts.Report(ctx, f); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// statusAcked drops the report the server acknowledged.
func (d *Dispatcher) statusAcked(f contracts.Frame) error {
	if d.opts.Reports == nil {
		return nil
	}
	var ack contracts.ExecutionStatusAck
	if err := json.Unmarshal(f.Data, &ack); err != nil {
		return fmt.Errorf("execution: decode execution.status_ack: %w", err)
	}
	if err := d.opts.Reports.DeleteReport(ack.EventID); err != nil {
		d.opts.Logger.Warn("acked report not removed", "frame_id", ack.EventID, "error", err)
	}
	return nil
}

func (d *Dispatcher) runContext() context.Context {
	if d.opts.Run != nil {
		return d.opts.Run
	}
	return context.Background()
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
		heldAt := rec.HeldAt
		if heldAt.IsZero() {
			heldAt = d.opts.Now()
			rec.HeldAt = heldAt
			if err := d.persistHold(deliveryID, rec); err != nil {
				return held{}, "", fmt.Errorf("date held record: %w", err)
			}
		}
		return held{in: in, adapter: adapter, agent: agentmap.Agent{ID: in.AgentID, Provider: rec.Provider, Name: rec.Name}, heldAt: heldAt}, rec.Frame.ID, nil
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
	deliveryID, _, ok := d.heldFor(dec.MessageID, dec.AgentID)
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

func (d *Dispatcher) heldFor(messageID, agentID string) (string, held, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, h := range d.held {
		if h.in.MessageID == messageID && h.in.AgentID == agentID {
			return id, h, true
		}
	}
	return "", held{}, false
}

// runningDelivery returns the delivery id of the running execution for the
// message and agent, or "" when none is running.
func (d *Dispatcher) runningDelivery(messageID, agentID string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, r := range d.running {
		if r.in.MessageID == messageID && r.in.AgentID == agentID {
			return id
		}
	}
	return ""
}

// CancelFrame applies a user's cancel of a run the server already moved to
// cancelled, and calls done once it is applied. The work runs off the caller's
// goroutine, so the connection's read loop is never held by a slow adapter.
//
// A running execution has its context canceled and is waited for (up to
// StopTimeout) until its last event is read; a held one is dropped without
// running. Either way the runtime then reports cancelled, which the server takes
// as a no-op when it already has that status. A run this runtime does not hold
// (it finished, or the runtime restarted and lost it) has nothing to stop, and
// is reported cancelled the same way, so applying a cancel twice is harmless.
// A second call with the same frame id while the first is stopping only
// queues its done: the adapter is stopped once.
//
// done is called exactly once per call that returned nil, after the report is
// stored. A decode error is returned and done is not called.
func (d *Dispatcher) CancelFrame(_ context.Context, f contracts.Frame, done func()) error {
	var c contracts.ExecutionCancel
	if err := json.Unmarshal(f.Data, &c); err != nil {
		return fmt.Errorf("execution: decode execution.cancel: %w", err)
	}
	d.mu.Lock()
	if waiting, ok := d.cancelling[f.ID]; ok {
		d.cancelling[f.ID] = append(waiting, done)
		d.mu.Unlock()
		return nil
	}
	d.cancelling[f.ID] = []func(){done}
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		d.applyCancel(f.ID, c)
		d.mu.Lock()
		waiting := d.cancelling[f.ID]
		delete(d.cancelling, f.ID)
		d.mu.Unlock()
		for _, w := range waiting {
			w()
		}
	}()
	return nil
}

func (d *Dispatcher) applyCancel(frameID string, c contracts.ExecutionCancel) {
	if r, ok := d.stopRun(d.runningDelivery(c.MessageID, c.AgentID)); ok {
		d.awaitStopped(r)
		d.report(r.in, contracts.ExecutionStatusStatusCancelled)
		return
	}
	deliveryID, h, ok := d.heldFor(c.MessageID, c.AgentID)
	if !ok {
		d.opts.Logger.Info("cancel for no running or held execution", "message_id", c.MessageID)
		d.report(adapters.AgentInput{DeliveryID: "cancel-" + frameID, MessageID: c.MessageID, AgentID: c.AgentID}, contracts.ExecutionStatusStatusCancelled)
		return
	}
	if err := d.Deny(deliveryID); err != nil {
		d.opts.Logger.Warn("held execution not dropped", "delivery_id", deliveryID, "error", err)
	}
	d.report(h.in, contracts.ExecutionStatusStatusCancelled)
}

// awaitStopped waits for a canceled run to finish, for at most StopTimeout.
func (d *Dispatcher) awaitStopped(r inRun) {
	timer := time.NewTimer(d.opts.StopTimeout)
	defer timer.Stop()
	select {
	case <-r.finished:
	case <-timer.C:
		d.opts.Logger.Warn("adapter did not stop in time, reporting cancelled anyway", "delivery_id", r.in.DeliveryID, "timeout", d.opts.StopTimeout)
	case <-d.runContext().Done():
	}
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

func (d *Dispatcher) start(in adapters.AgentInput, adapter adapters.AgentAdapter, agent agentmap.Agent) error {
	runCtx := d.opts.Run
	if runCtx == nil {
		runCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(runCtx)
	d.putRun(in)
	h, err := d.startAdapter(ctx, in, adapter)
	if err != nil {
		cancel()
		d.forget(in.DeliveryID)
		d.report(in, contracts.ExecutionStatusStatusFailed)
		d.summarize(in, contracts.ExecutionStatusStatusFailed, "")
		d.deleteRun(in.DeliveryID)
		return fmt.Errorf("start %s: %w", in.DeliveryID, err)
	}
	d.mu.Lock()
	finished := make(chan struct{})
	d.running[in.DeliveryID] = inRun{cancel: cancel, in: in, finished: finished}
	d.mu.Unlock()
	d.report(in, contracts.ExecutionStatusStatusRunning)
	sessionID := h.SessionID()
	d.recordSession(ctx, in, sessionID)
	d.reportSession(agent, sessionID, contracts.RuntimeSessionUpdatedStatusActive)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer close(finished)
		defer func() {
			cancel()
			d.mu.Lock()
			delete(d.running, in.DeliveryID)
			delete(d.flight, in.DeliveryID)
			d.mu.Unlock()
		}()
		final := contracts.ExecutionStatusStatusFailed
		var result string
		for e := range h.Events() {
			switch e.Type {
			case adapters.EventOutput:
				result = e.Content
			case adapters.EventCompleted:
				final = contracts.ExecutionStatusStatusSucceeded
			case adapters.EventCanceled:
				final = contracts.ExecutionStatusStatusCancelled
			}
			if d.opts.OnEvent != nil {
				d.opts.OnEvent(in, e)
				continue
			}
			d.opts.Logger.Info("execution event", "delivery_id", in.DeliveryID, "message_id", in.MessageID, "type", e.Type, "seq", e.Seq)
		}
		d.report(in, final)
		d.reportSession(agent, sessionID, contracts.RuntimeSessionUpdatedStatusIdle)
		d.summarize(in, final, result)
		d.deleteRun(in.DeliveryID)
	}()
	return nil
}

func (d *Dispatcher) reportSession(agent agentmap.Agent, sessionID string, status contracts.RuntimeSessionUpdatedStatus) {
	if d.opts.SessionReport == nil || sessionID == "" || utf8.RuneCountInString(sessionID) > maxSessionIDRunes {
		return
	}
	raw, err := json.Marshal(contracts.RuntimeSessionUpdated{
		Provider:   agent.Provider,
		AgentName:  agent.Name,
		SessionID:  sessionID,
		Status:     status,
		ObservedAt: d.opts.Now().UTC(),
	})
	if err != nil {
		d.opts.Logger.Warn("session report not built", "provider", agent.Provider, "error", err)
		return
	}
	f := contracts.Frame{ID: uuid.NewString(), Type: frameSessionUpdated, Version: 1, SentAt: d.opts.Now().UTC(), Data: raw}
	if err := d.opts.SessionReport(d.runContext(), f); err != nil {
		d.opts.Logger.Debug("session report not sent", "provider", agent.Provider, "error", err)
	}
}

// putRun records the run before its adapter starts. A failed write is logged,
// not fatal: the run is already approved, and the server's reconcile still
// fails a run this runtime no longer reports.
func (d *Dispatcher) putRun(in adapters.AgentInput) {
	if d.opts.Runs == nil {
		return
	}
	raw, err := json.Marshal(runRecord{MessageID: in.MessageID, AgentID: in.AgentID})
	if err == nil {
		err = d.opts.Runs.PutRun(in.DeliveryID, raw)
	}
	if err != nil {
		d.opts.Logger.Warn("run record not stored", "delivery_id", in.DeliveryID, "error", err)
	}
}

func (d *Dispatcher) deleteRun(deliveryID string) {
	if d.opts.Runs == nil {
		return
	}
	if err := d.opts.Runs.DeleteRun(deliveryID); err != nil {
		d.opts.Logger.Warn("run record not removed", "delivery_id", deliveryID, "error", err)
	}
}

// restoreRuns reports every run the previous process started and never
// finished as failed with reason runtime_restarted, then clears its record. The
// report goes through the report store like any other, so it survives until
// the server acks it. A run whose final report is already stored needs
// nothing: the crash came between that store and the record's removal.
func (d *Dispatcher) restoreRuns() error {
	if d.opts.Runs == nil {
		return nil
	}
	recs, err := d.opts.Runs.Runs()
	if err != nil {
		return fmt.Errorf("execution: read run records: %w", err)
	}
	pending := map[string]struct{}{}
	if d.opts.Reports != nil {
		stored, err := d.opts.Reports.Reports()
		if err != nil {
			return fmt.Errorf("execution: read pending reports: %w", err)
		}
		for id := range stored {
			pending[id] = struct{}{}
		}
	}
	restarted := contracts.ExecutionStatusReasonRuntimeRestarted
	for deliveryID, raw := range recs {
		var rec runRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			d.opts.Logger.Warn("run record unreadable, dropped", "delivery_id", deliveryID, "error", err)
			d.deleteRun(deliveryID)
			continue
		}
		if !hasFinalReport(pending, deliveryID) {
			d.reportRun(deliveryID, rec.MessageID, rec.AgentID, contracts.ExecutionStatusStatusFailed, &restarted)
			d.opts.Logger.Warn("run lost when the runtime stopped, reported failed", "delivery_id", deliveryID, "message_id", rec.MessageID)
		}
		d.deleteRun(deliveryID)
	}
	return nil
}

func hasFinalReport(pending map[string]struct{}, deliveryID string) bool {
	for _, st := range []contracts.ExecutionStatusStatus{
		contracts.ExecutionStatusStatusSucceeded, contracts.ExecutionStatusStatusFailed, contracts.ExecutionStatusStatusCancelled,
	} {
		if _, ok := pending[reportID(deliveryID, st)]; ok {
			return true
		}
	}
	return false
}

// RunningSet lists the runs this runtime is running or still owes a status
// report for, by message and agent id, each once. It is what the runtime
// reports on connect so the server can fail every other run it has as running.
// A run that finished while offline is in it until its report is acked, so the
// server applies the report instead of failing the run first. complete is false
// when the pending reports cannot be read: the server must then fail nothing.
func (d *Dispatcher) RunningSet() (runs []contracts.RuntimeReconcileRunningElem, complete bool) {
	seen := map[contracts.RuntimeReconcileRunningElem]struct{}{}
	add := func(messageID, agentID string) {
		e := contracts.RuntimeReconcileRunningElem{MessageID: messageID, AgentID: agentID}
		if _, ok := seen[e]; !ok {
			seen[e] = struct{}{}
			runs = append(runs, e)
		}
	}
	d.mu.Lock()
	for _, r := range d.running {
		add(r.in.MessageID, r.in.AgentID)
	}
	d.mu.Unlock()
	if d.opts.Reports != nil {
		stored, err := d.opts.Reports.Reports()
		if err != nil {
			d.opts.Logger.Warn("pending reports unreadable, running set not reported", "error", err)
			return nil, false
		}
		for _, raw := range stored {
			var f contracts.Frame
			var st contracts.ExecutionStatus
			if json.Unmarshal(raw, &f) != nil || json.Unmarshal(f.Data, &st) != nil {
				continue
			}
			add(st.MessageID, st.AgentID)
		}
	}
	slices.SortFunc(runs, func(a, b contracts.RuntimeReconcileRunningElem) int {
		if c := cmp.Compare(a.MessageID, b.MessageID); c != 0 {
			return c
		}
		return cmp.Compare(a.AgentID, b.AgentID)
	})
	return runs, true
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
	return d.start(h.in, h.adapter, h.agent)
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
	if _, ok := d.stopRun(deliveryID); !ok {
		return ErrNotRunning
	}
	return nil
}

// stopRun cancels a running execution and forgets it. It returns the run, and
// false when nothing is running under that id.
func (d *Dispatcher) stopRun(deliveryID string) (inRun, bool) {
	d.mu.Lock()
	r, ok := d.running[deliveryID]
	delete(d.running, deliveryID)
	d.mu.Unlock()
	if !ok {
		return inRun{}, false
	}
	r.cancel()
	return r, true
}

// Wait blocks until every started execution has emitted its last event. Cancel
// the Run context first to stop them.
func (d *Dispatcher) Wait() { d.wg.Wait() }
