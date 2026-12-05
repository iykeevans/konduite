package projectagents

import (
	"github.com/google/uuid"

	"github.com/iykeevans/konduite/backend/internal/events"
	"github.com/iykeevans/konduite/packages/contracts"
)

// GrantedEvent is the agent.access.granted event for g, to enqueue in the
// transaction that stored it. grantedBy is the user who made the change.
func GrantedEvent(g Grant, grantedBy uuid.UUID) events.Event {
	perms := make([]contracts.AgentAccessGrantedPermissionsElem, len(g.Permissions))
	for i, p := range g.Permissions {
		perms[i] = contracts.AgentAccessGrantedPermissionsElem(p)
	}
	return events.Event{
		Type:        "agent.access.granted",
		Version:     1,
		WorkspaceID: g.WorkspaceID,
		ProjectID:   &g.ProjectID,
		AggregateID: g.AgentID,
		Data: contracts.AgentAccessGranted{
			AgentID:     g.AgentID.String(),
			ProjectID:   g.ProjectID.String(),
			Permissions: perms,
			GrantedBy:   grantedBy.String(),
		},
	}
}

// RevokedEvent is the agent.access.revoked event for an agent's access to a
// project in workspaceID.
func RevokedEvent(workspaceID, projectID, agentID, revokedBy uuid.UUID) events.Event {
	return events.Event{
		Type:        "agent.access.revoked",
		Version:     1,
		WorkspaceID: workspaceID,
		ProjectID:   &projectID,
		AggregateID: agentID,
		Data: contracts.AgentAccessRevoked{
			AgentID:   agentID.String(),
			ProjectID: projectID.String(),
			RevokedBy: revokedBy.String(),
		},
	}
}
