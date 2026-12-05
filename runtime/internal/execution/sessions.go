package execution

import (
	"context"
	"sync"
)

// SessionStore maps a conversation and agent to the provider session the
// agent last ran in there, so the next execution can resume it. Session ids
// can hold prompt text: implementations and callers must not log them.
type SessionStore interface {
	Session(ctx context.Context, conversationID, agentID string) (string, bool, error)
	SetSession(ctx context.Context, conversationID, agentID, sessionID string) error
}

type sessionKey struct {
	conversationID string
	agentID        string
}

// MemorySessions is a SessionStore that lives only as long as the process.
type MemorySessions struct {
	mu       sync.Mutex
	sessions map[sessionKey]string
}

// NewMemorySessions returns an empty MemorySessions.
func NewMemorySessions() *MemorySessions {
	return &MemorySessions{sessions: map[sessionKey]string{}}
}

// Session returns the stored session for the pair, if any.
func (m *MemorySessions) Session(_ context.Context, conversationID, agentID string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[sessionKey{conversationID, agentID}]
	return sess, ok, nil
}

// SetSession replaces the stored session for the pair.
func (m *MemorySessions) SetSession(_ context.Context, conversationID, agentID, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[sessionKey{conversationID, agentID}] = sessionID
	return nil
}
