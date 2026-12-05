-- name: LockAnnouncedAgent :one
SELECT id, workspace_id FROM agents
WHERE runtime_id = @runtime_id AND provider = @provider AND name = @name
FOR NO KEY UPDATE;

-- name: GetAgentSessionForUpdate :one
SELECT * FROM agent_sessions
WHERE agent_id = @agent_id AND provider_session_id = @provider_session_id
FOR NO KEY UPDATE;

-- name: InsertAgentSession :one
INSERT INTO agent_sessions (workspace_id, agent_id, runtime_id, provider_session_id, status, title, started_at, last_activity_at, ended_at)
VALUES (@workspace_id, @agent_id, @runtime_id, @provider_session_id, @status, @title, @observed_at, @observed_at,
        CASE WHEN @status::text = 'ended' THEN @observed_at::timestamptz END)
RETURNING *;

-- name: UpdateAgentSession :one
UPDATE agent_sessions
SET status = @status,
    title = @title,
    last_activity_at = @observed_at,
    ended_at = CASE WHEN @status::text = 'ended' THEN @observed_at::timestamptz END,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: ListAgentSessions :many
SELECT * FROM agent_sessions
WHERE agent_id = @agent_id
  AND (sqlc.narg(after_activity_at)::timestamptz IS NULL
       OR (last_activity_at, id) < (sqlc.narg(after_activity_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY last_activity_at DESC, id DESC
LIMIT @row_limit;

-- name: ListRuntimeSessions :many
SELECT s.*, a.provider AS agent_provider, a.name AS agent_name
FROM agent_sessions s
JOIN agents a ON a.id = s.agent_id AND a.workspace_id = s.workspace_id
WHERE s.runtime_id = @runtime_id AND s.workspace_id = @workspace_id
  AND (sqlc.narg(after_activity_at)::timestamptz IS NULL
       OR (s.last_activity_at, s.id) < (sqlc.narg(after_activity_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY s.last_activity_at DESC, s.id DESC
LIMIT @row_limit;
