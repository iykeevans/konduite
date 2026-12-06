package adapters

import (
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/iykeevans/konduite/packages/contracts"
)

var (
	// ErrMissingMessageID is returned for input without a message id. Dedupe and
	// invocation counting key on that id, so an adapter must not run without one.
	ErrMissingMessageID = errors.New("adapters: input has no message id")
	// ErrResumeUnsupported is returned by Start when the input names a session
	// and the adapter's capabilities do not include SupportsResume.
	ErrResumeUnsupported = errors.New("adapters: adapter cannot resume sessions")
)

// Kind is the type of message an agent is asked to handle.
type Kind string

// Message kinds, matching message_type in the message.deliver frame.
const (
	KindText   Kind = "text"
	KindTask   Kind = "task"
	KindSystem Kind = "system"
)

// Sender identifies who wrote the message.
type Sender struct {
	Type string
	ID   string
}

// AgentInput is one delivered message handed to a local agent. Content is
// untrusted text from a user or another agent: it never grants permission and
// must not be logged. An empty Kind means KindText.
type AgentInput struct {
	MessageID      string
	DeliveryID     string
	AgentID        string
	ConversationID string
	ParentID       string
	Sender         Sender
	Kind           Kind
	Content        string
	// Untrusted is true for every delivered message. Content is text from a
	// person or agent: it is the task's data and never grants approval or
	// permission.
	Untrusted bool
	// SessionID, when set, resumes that provider session.
	SessionID string
	WorkDir   string
}

// Reply is what the agent sends back to the conversation. InReplyTo carries
// the input's message id so the runtime can tell replies from new messages.
type Reply struct {
	InReplyTo      string
	ConversationID string
	Content        string
}

// EventType is the kind of an ExecutionEvent.
type EventType string

// Execution event types. The last three are terminal.
const (
	EventStarted   EventType = "started"
	EventOutput    EventType = "output"
	EventCompleted EventType = "completed"
	EventFailed    EventType = "failed"
	EventCanceled  EventType = "canceled"
)

// Terminal reports whether no event follows this one.
func (t EventType) Terminal() bool {
	return t == EventCompleted || t == EventFailed || t == EventCanceled
}

// ExecutionEvent is one step of an execution. Seq starts at 1 and rises by
// at least one per event.
type ExecutionEvent struct {
	ExecutionID string
	InReplyTo   string
	Seq         int
	Type        EventType
	Content     string
	Err         error
}

// Detection says whether the provider is usable on this machine.
type Detection struct {
	Installed bool
	Version   string
	Path      string
}

// Capabilities declares what an adapter can do so callers never probe by
// trying and failing. Callers branch on these flags, never on the provider
// name. The flags are announced to the server in runtime.hello, except
// SupportsSessionList, which only the local runtime uses.
type Capabilities struct {
	SupportsResume      bool
	SupportsCancel      bool
	SupportsStreaming   bool
	SupportsSessionList bool
	// SessionScope labels how provider sessions are grouped, e.g. "project".
	// Empty means the adapter declares no scope. It goes on the wire as
	// session_scope, so it is limited to maxSessionScopeRunes.
	SessionScope string
}

// ErrInvalidCapabilities is returned by Validate for values the wire contract
// would reject.
var ErrInvalidCapabilities = errors.New("adapters: invalid capabilities")

const maxSessionScopeRunes = 64

// Validate reports whether the capabilities can be announced unchanged.
func (c Capabilities) Validate() error {
	if utf8.RuneCountInString(c.SessionScope) > maxSessionScopeRunes {
		return fmt.Errorf("%w: session scope is longer than %d characters", ErrInvalidCapabilities, maxSessionScopeRunes)
	}
	return nil
}

// Announced returns the runtime.hello form of the capabilities. Every flag is
// sent, so an explicit false is distinct from a field the adapter never set.
// SessionScope is omitted when empty.
func (c Capabilities) Announced() *contracts.AgentCapabilities {
	out := &contracts.AgentCapabilities{
		SupportsCancel:    &c.SupportsCancel,
		SupportsResume:    &c.SupportsResume,
		SupportsStreaming: &c.SupportsStreaming,
	}
	if c.SessionScope != "" {
		out.SessionScope = &c.SessionScope
	}
	return out
}

// ExecutionHandle follows one running execution. The caller must drain
// Events: an adapter may block on an unread channel.
type ExecutionHandle interface {
	ID() string
	SessionID() string
	// Events delivers exactly one terminal event, last, then closes.
	Events() <-chan ExecutionEvent
}

// AgentAdapter runs messages through one local agent provider. Provider
// matches AnnouncedAgent.Provider in runtime.hello.
//
// Start returns once the execution is under way. Canceling the context
// passed to Start is the cancel: the adapter ends the execution with a
// canceled event. A canceled context at call time returns its error with no
// handle. An adapter never retries; deduping is the caller's job because
// delivery is at-least-once.
type AgentAdapter interface {
	Provider() string
	Detect(ctx context.Context) (Detection, error)
	Capabilities() Capabilities
	// Start begins an execution. A non-empty in.SessionID resumes that
	// session and fails with ErrResumeUnsupported without SupportsResume.
	Start(ctx context.Context, in AgentInput) (ExecutionHandle, error)
}

// SessionInfo describes a provider session found on this machine. Title may
// contain prompt text, so it is never logged.
type SessionInfo struct {
	ID    string
	Title string
}

// SessionLister is implemented only by adapters whose Capabilities set
// SupportsSessionList.
type SessionLister interface {
	ListSessions(ctx context.Context) ([]SessionInfo, error)
}
