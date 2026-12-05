package runtimeauth

import (
	"context"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/store"
)

// StoreAgents returns the Agents backed by the agents table.
func StoreAgents(q *store.Queries) Agents {
	return storeAgents{q: q}
}

type storeAgents struct {
	q *store.Queries
}

// AgentBelongs implements Agents.
func (s storeAgents) AgentBelongs(ctx context.Context, agentID, runtimeID, workspaceID uuid.UUID) (bool, error) {
	return s.q.AgentBelongsToRuntime(ctx, store.AgentBelongsToRuntimeParams{
		AgentID:     agentID,
		RuntimeID:   runtimeID,
		WorkspaceID: workspaceID,
	})
}
