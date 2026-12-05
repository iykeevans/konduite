-- name: GetAgentGrant :one
SELECT workspace_id, permissions FROM agent_project_access WHERE agent_id = $1 AND project_id = $2;

-- name: ListProjectAgentGrants :many
SELECT g.agent_id, g.project_id, g.workspace_id, g.permissions, g.granted_by, g.granted_at, g.updated_at,
       a.runtime_id, a.provider, a.name, a.display_name
FROM agent_project_access g
JOIN agents a ON a.id = g.agent_id
WHERE g.project_id = @project_id
  AND (g.granted_at, g.agent_id) > (@after_granted_at::timestamptz, @after_agent_id::uuid)
ORDER BY g.granted_at, g.agent_id
LIMIT @row_limit;

-- name: LockAgentGrant :one
SELECT permissions, granted_by, granted_at, updated_at FROM agent_project_access WHERE agent_id = $1 AND project_id = $2 FOR UPDATE;

-- name: InsertAgentGrant :one
INSERT INTO agent_project_access (agent_id, project_id, workspace_id, granted_by, permissions)
VALUES ($1, $2, $3, $4, $5)
RETURNING granted_at, updated_at;

-- name: UpdateAgentGrantPermissions :one
UPDATE agent_project_access SET permissions = $3, updated_at = now()
WHERE agent_id = $1 AND project_id = $2
RETURNING granted_by, granted_at, updated_at;

-- name: DeleteAgentGrant :one
DELETE FROM agent_project_access WHERE agent_id = $1 AND project_id = $2
RETURNING permissions;

-- name: GetAgentIdentity :one
SELECT a.runtime_id, a.provider, a.name, a.display_name, r.owner_id AS runtime_owner_id
FROM agents a
JOIN agent_runtime_instances r ON r.id = a.runtime_id
WHERE a.id = @id AND a.workspace_id = @workspace_id;

-- name: IsAgentConversationParticipant :one
SELECT EXISTS (
    SELECT 1
    FROM conversation_participants cp
    JOIN conversations c ON c.id = cp.conversation_id
    JOIN agents a ON a.id = cp.participant_id
    WHERE cp.conversation_id = @conversation_id
      AND cp.participant_type = 'agent'
      AND cp.participant_id = @agent_id
      AND c.workspace_id = @workspace_id
      AND a.workspace_id = @workspace_id
) AS is_participant;

-- name: AgentBelongsToRuntime :one
SELECT EXISTS (
    SELECT 1 FROM agents
    WHERE id = @agent_id AND runtime_id = @runtime_id AND workspace_id = @workspace_id
) AS belongs;
