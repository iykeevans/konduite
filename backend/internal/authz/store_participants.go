package authz

import (
	"context"

	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/auth"
	"github.com/iykeevans/konduite/backend/internal/store"
)

// StoreParticipants returns the ConversationParticipants backed by
// conversation_participants and agents. Pass it to WithConversationParticipants.
func StoreParticipants(q *store.Queries) ConversationParticipants {
	return storeParticipants{q: q}
}

type storeParticipants struct {
	q *store.Queries
}

// IsParticipant implements ConversationParticipants.
func (s storeParticipants) IsParticipant(ctx context.Context, workspaceID, conversationID uuid.UUID, p auth.Principal) (bool, error) {
	if p.Kind != auth.KindAgent {
		return false, nil
	}
	return s.q.IsAgentConversationParticipant(ctx, store.IsAgentConversationParticipantParams{
		ConversationID: conversationID,
		AgentID:        p.ID,
		WorkspaceID:    workspaceID,
	})
}
