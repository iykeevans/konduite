// Package agentsessions keeps the provider sessions a runtime reports for its
// agents. Runtimes report them with runtime.session.* frames; users and the
// runtime read them over REST.
//
// A session's title and provider session id come from local provider files and
// may contain prompt text. They are capped, never logged and never put on the
// event bus, and they grant nothing.
package agentsessions

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/authz"
)

// Status is where a session stands. ended is final.
type Status string

// Session statuses.
const (
	StatusActive Status = "active"
	StatusIdle   Status = "idle"
	StatusEnded  Status = "ended"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	return s == StatusActive || s == StatusIdle || s == StatusEnded
}

const (
	// MaxTitleLength caps a stored title, in characters.
	MaxTitleLength = 200
	maxClockSkew   = time.Minute
)

// Session is a stored session record. (AgentID, ProviderSessionID) identifies
// it. ProjectID and ConversationID are set only by the server.
type Session struct {
	ID                uuid.UUID
	WorkspaceID       uuid.UUID
	AgentID           uuid.UUID
	RuntimeID         uuid.UUID
	ProviderSessionID string
	Status            Status
	Title             *string
	ProjectID         *uuid.UUID
	ConversationID    *uuid.UUID
	StartedAt         time.Time
	LastActivityAt    time.Time
	EndedAt           *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
	// AgentProvider and AgentName are filled by the runtime listing only.
	AgentProvider string
	AgentName     string
}

// Observation is what a runtime saw, from a runtime.session.* frame. The agent
// is named by provider and name inside the reporting runtime; it carries no
// tenant ids.
type Observation struct {
	Provider   string
	AgentName  string
	SessionID  string
	Status     Status
	Title      *string
	ObservedAt time.Time
}

// Action is what a recorded observation does to the stored row.
type Action int

// Actions Decide returns.
const (
	ActionNone Action = iota
	ActionInsert
	ActionUpdate
)

// Decision is the write an observation calls for.
type Decision struct {
	Action     Action
	Status     Status
	Title      *string
	ActivityAt time.Time
	// StatusChanged is true for a new session and for a status change; only
	// those emit an event.
	StatusChanged bool
}

// Decide turns an observation into a write against cur, the stored row (nil
// when there is none). An observation applies only when it is not older than
// the stored activity time, an ended session never reopens, and a repeat of
// what is stored writes nothing. A nil title keeps the stored one.
func Decide(cur *Session, obs Observation) Decision {
	if cur == nil {
		return Decision{Action: ActionInsert, Status: obs.Status, Title: obs.Title, ActivityAt: obs.ObservedAt, StatusChanged: true}
	}
	if cur.Status == StatusEnded || obs.ObservedAt.Before(cur.LastActivityAt) {
		return Decision{}
	}
	title := cur.Title
	if obs.Title != nil {
		title = obs.Title
	}
	if obs.Status == cur.Status && sameTitle(title, cur.Title) && obs.ObservedAt.Equal(cur.LastActivityAt) {
		return Decision{}
	}
	return Decision{
		Action: ActionUpdate, Status: obs.Status, Title: title, ActivityAt: obs.ObservedAt,
		StatusChanged: obs.Status != cur.Status,
	}
}

func sameTitle(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// NormalizeTitle returns nil for a missing or blank title and caps the rest at
// MaxTitleLength characters.
func NormalizeTitle(t *string) *string {
	if t == nil || strings.TrimSpace(*t) == "" {
		return nil
	}
	s := *t
	if utf8.RuneCountInString(s) > MaxTitleLength {
		s = string([]rune(s)[:MaxTitleLength])
	}
	return &s
}

// ClampObserved pulls an observation time more than a minute ahead of now back
// to now, so a runtime with a wrong clock cannot freeze a session against
// every later observation.
func ClampObserved(at, now time.Time) time.Time {
	if at.After(now.Add(maxClockSkew)) {
		return now
	}
	return at
}

// Outcome is what recording an observation did.
type Outcome string

// Outcomes of Record.
const (
	OutcomeCreated Outcome = "created"
	OutcomeUpdated Outcome = "updated"
	OutcomeIgnored Outcome = "ignored"
)

// ErrAgentNotFound is returned by Record when the reporting runtime has no
// agent with the observation's provider and name.
var ErrAgentNotFound = errors.New("agentsessions: agent not found")

// ErrNotFound is returned for an agent that does not exist.
var ErrNotFound = errors.New("agentsessions: not found")

// Recorder stores observations. It resolves the agent inside runtimeID, which
// must come from the verified connection, never from the frame.
type Recorder interface {
	Record(ctx context.Context, runtimeID uuid.UUID, obs Observation) (Outcome, error)
}

// Runtime is the runtime a verified access token names.
type Runtime struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
}

// AgentRef is the part of an agent the service needs to authorize a read.
type AgentRef struct {
	ID          uuid.UUID
	WorkspaceID uuid.UUID
}

// Position is where a page of sessions ends, in most-recent-activity-first
// order.
type Position struct {
	ActivityAt time.Time `json:"t"`
	ID         uuid.UUID `json:"id"`
}

// Page is one page of sessions. Next is nil on the last page.
type Page struct {
	Items []Session
	Next  *Position
}

// Repository reads sessions.
type Repository interface {
	// Agent returns ErrNotFound when there is no such agent.
	Agent(ctx context.Context, id uuid.UUID) (AgentRef, error)
	ListByAgent(ctx context.Context, agentID uuid.UUID, after *Position, limit int) ([]Session, error)
	ListByRuntime(ctx context.Context, rt Runtime, after *Position, limit int) ([]Session, error)
}

// Authorizer is the authz.Authorizer method the service needs.
type Authorizer interface {
	Can(ctx context.Context, p auth.Principal, action authz.Action, r authz.Resource) error
}
