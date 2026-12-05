// Package echo is the built-in adapter that replies to every message with its
// own content. It counts invocations per message id so tests can assert that
// each message reached the agent exactly once.
package echo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	"github.com/iykeevans/konduite/runtime/internal/adapters"
)

// Provider is the name the echo adapter announces in runtime.hello.
const Provider = "echo"

// Adapter echoes messages back. The zero value is not usable; call New.
type Adapter struct {
	mu    sync.Mutex
	calls map[string]int
	total int
}

// New returns an echo adapter with no invocations recorded.
func New() *Adapter {
	return &Adapter{calls: make(map[string]int)}
}

// Provider returns "echo".
func (a *Adapter) Provider() string { return Provider }

// Detect always reports echo as installed, since it is built in.
func (a *Adapter) Detect(ctx context.Context) (adapters.Detection, error) {
	if err := ctx.Err(); err != nil {
		return adapters.Detection{}, err
	}
	return adapters.Detection{Installed: true}, nil
}

// Capabilities says echo can be canceled and streams, but has no sessions.
func (a *Adapter) Capabilities() adapters.Capabilities {
	return adapters.Capabilities{SupportsCancel: true, SupportsStreaming: true}
}

type handle struct {
	id     string
	events chan adapters.ExecutionEvent
}

func (h *handle) ID() string                             { return h.id }
func (h *handle) SessionID() string                      { return "" }
func (h *handle) Events() <-chan adapters.ExecutionEvent { return h.events }

// Start counts the call before checking ctx, so a duplicate dispatch shows
// up in the counts even if it was canceled. The events are buffered, so an
// unread channel never blocks echo.
func (a *Adapter) Start(ctx context.Context, in adapters.AgentInput) (adapters.ExecutionHandle, error) {
	if in.MessageID == "" {
		return nil, adapters.ErrMissingMessageID
	}
	a.mu.Lock()
	a.calls[in.MessageID]++
	a.total++
	a.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if in.SessionID != "" {
		return nil, adapters.ErrResumeUnsupported
	}

	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	h := &handle{id: "echo-" + hex.EncodeToString(raw[:]), events: make(chan adapters.ExecutionEvent, 3)}
	send := func(t adapters.EventType, content string) {
		h.events <- adapters.ExecutionEvent{
			ExecutionID: h.id,
			InReplyTo:   in.MessageID,
			Seq:         len(h.events) + 1,
			Type:        t,
			Content:     content,
		}
	}
	send(adapters.EventStarted, "")
	if ctx.Err() != nil {
		h.events <- adapters.ExecutionEvent{ExecutionID: h.id, InReplyTo: in.MessageID, Seq: 2, Type: adapters.EventCanceled, Err: ctx.Err()}
	} else {
		send(adapters.EventOutput, in.Content)
		send(adapters.EventCompleted, "")
	}
	close(h.events)
	return h, nil
}

// Invocations reports how many times Start ran for messageID.
func (a *Adapter) Invocations(messageID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls[messageID]
}

// TotalInvocations reports how many times Start ran across all messages.
func (a *Adapter) TotalInvocations() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.total
}
