package runtimetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
	"github.com/iykeevans/konduite/runtime/internal/adapters/echo"
)

// Blocking is a stand-in for the echo provider whose executions do not finish
// on their own. Each one runs until its context is canceled, then emits a
// canceled event, so a test can see a run stay open, be stopped, and be stopped
// only once. It counts starts per message and cancels across all of them.
type Blocking struct {
	mu      sync.Mutex
	starts  map[string]int
	cancels int
	stopped chan struct{}
	gate    chan struct{}
}

// NewBlocking returns a Blocking adapter with nothing recorded.
func NewBlocking() *Blocking {
	return &Blocking{starts: map[string]int{}, stopped: make(chan struct{}, 64)}
}

// Stopped gets one value for each run that a cancel stopped, so a test can wait
// for the stop instead of sleeping. A value is dropped when nobody reads and
// the buffer is full.
func (b *Blocking) Stopped() <-chan struct{} { return b.stopped }

// GateStops makes every run wait, after its context is canceled, until the
// returned release is called before it counts the stop and emits its canceled
// event. It models an adapter that takes time to stop. Call it before the runs
// start; release is safe to call more than once.
func (b *Blocking) GateStops() (release func()) {
	gate := make(chan struct{})
	b.mu.Lock()
	b.gate = gate
	b.mu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) }
}

// Provider returns the echo provider's name, so agents announced as echo run
// on this adapter.
func (b *Blocking) Provider() string { return echo.Provider }

// Detect always reports the adapter as installed.
func (b *Blocking) Detect(ctx context.Context) (adapters.Detection, error) {
	if err := ctx.Err(); err != nil {
		return adapters.Detection{}, err
	}
	return adapters.Detection{Installed: true}, nil
}

// Capabilities says the adapter can be canceled and streams.
func (b *Blocking) Capabilities() adapters.Capabilities {
	return adapters.Capabilities{SupportsCancel: true, SupportsStreaming: true}
}

type blockingHandle struct {
	id     string
	events chan adapters.ExecutionEvent
}

func (h *blockingHandle) ID() string                             { return h.id }
func (h *blockingHandle) SessionID() string                      { return "" }
func (h *blockingHandle) Events() <-chan adapters.ExecutionEvent { return h.events }

// Start records the run, emits started and returns. A goroutine waits for the
// run's context and then emits the canceled event, which closes the channel.
func (b *Blocking) Start(ctx context.Context, in adapters.AgentInput) (adapters.ExecutionHandle, error) {
	if in.MessageID == "" {
		return nil, adapters.ErrMissingMessageID
	}
	b.mu.Lock()
	b.starts[in.MessageID]++
	b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	h := &blockingHandle{id: "block-" + hex.EncodeToString(raw[:]), events: make(chan adapters.ExecutionEvent, 3)}
	h.events <- adapters.ExecutionEvent{ExecutionID: h.id, InReplyTo: in.MessageID, Seq: 1, Type: adapters.EventStarted}
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		gate := b.gate
		b.mu.Unlock()
		if gate != nil {
			<-gate
		}
		b.mu.Lock()
		b.cancels++
		b.mu.Unlock()
		select {
		case b.stopped <- struct{}{}:
		default:
		}
		h.events <- adapters.ExecutionEvent{ExecutionID: h.id, InReplyTo: in.MessageID, Seq: 2, Type: adapters.EventCanceled, Err: ctx.Err()}
		close(h.events)
	}()
	return h, nil
}

// Starts reports how many times a run started for messageID.
func (b *Blocking) Starts(messageID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts[messageID]
}

// Cancels reports how many runs were stopped by their context.
func (b *Blocking) Cancels() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cancels
}
