// Package agentmap resolves the agent uuid a message.deliver frame names to
// the (provider, name) the runtime knows its local agents by.
package agentmap

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrUnknownAgent means the server does not list the agent for this runtime,
// even after a refresh.
var ErrUnknownAgent = errors.New("agentmap: unknown agent")

// Agent is one of this runtime's agents as the server knows it.
type Agent struct {
	ID       string
	Provider string
	Name     string
}

// Lister fetches this runtime's agents, for example from GET /v1/runtime/agents.
type Lister func(ctx context.Context) ([]Agent, error)

// Option configures a Resolver.
type Option func(*Resolver)

// WithClock replaces the time source.
func WithClock(now func() time.Time) Option { return func(r *Resolver) { r.now = now } }

// WithMinRefresh sets the shortest gap between two lookups of the server.
func WithMinRefresh(d time.Duration) Option { return func(r *Resolver) { r.minRefresh = d } }

// Resolver caches the id to agent map. A hit costs no round trip; a miss
// reloads the list, at most once per minimum refresh interval.
type Resolver struct {
	list       Lister
	now        func() time.Time
	minRefresh time.Duration

	mu        sync.Mutex
	byID      map[string]Agent
	refreshed time.Time
}

// New returns a Resolver that loads lazily on first use.
func New(list Lister, opts ...Option) *Resolver {
	r := &Resolver{list: list, now: time.Now, minRefresh: 5 * time.Second}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Resolve returns the agent with the given id. The cap on refreshes keeps a
// stream of frames for an unknown agent from hammering the server.
func (r *Resolver) Resolve(ctx context.Context, id string) (Agent, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.byID[id]; ok {
		return a, nil
	}
	if r.byID != nil && r.now().Sub(r.refreshed) < r.minRefresh {
		return Agent{}, ErrUnknownAgent
	}
	agents, err := r.list(ctx)
	if err != nil {
		return Agent{}, err
	}
	m := make(map[string]Agent, len(agents))
	for _, a := range agents {
		m[a.ID] = a
	}
	r.byID, r.refreshed = m, r.now()
	if a, ok := m[id]; ok {
		return a, nil
	}
	return Agent{}, ErrUnknownAgent
}
