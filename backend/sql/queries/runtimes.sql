-- name: InsertRuntime :one
INSERT INTO agent_runtime_instances (workspace_id, owner_id, name)
VALUES ($1, $2, $3)
RETURNING *;

-- name: InsertRuntimeCredential :one
INSERT INTO runtime_credentials (runtime_id, secret_hash)
VALUES ($1, $2)
RETURNING id, runtime_id, created_at;

-- name: GetRuntimeCredential :one
SELECT c.id, c.secret_hash, r.id AS runtime_id, r.workspace_id, r.owner_id
FROM runtime_credentials c
JOIN agent_runtime_instances r ON r.id = c.runtime_id
WHERE c.id = $1;

-- name: TouchRuntimeCredential :exec
UPDATE runtime_credentials SET last_used_at = now() WHERE id = $1;

-- name: DeleteRuntimeCredentials :execrows
DELETE FROM runtime_credentials WHERE runtime_id = $1;

-- name: GetRuntime :one
SELECT r.id, r.workspace_id, r.owner_id, r.name, r.created_at, r.updated_at,
       c.last_used_at AS credential_last_used_at,
       (c.id IS NULL)::boolean AS revoked
FROM agent_runtime_instances r
LEFT JOIN runtime_credentials c ON c.runtime_id = r.id
WHERE r.id = $1;

-- name: ListRuntimes :many
SELECT r.id, r.workspace_id, r.owner_id, r.name, r.created_at, r.updated_at,
       c.last_used_at AS credential_last_used_at,
       (c.id IS NULL)::boolean AS revoked
FROM agent_runtime_instances r
LEFT JOIN runtime_credentials c ON c.runtime_id = r.id
WHERE r.workspace_id = @workspace_id
  AND (sqlc.narg(after_created_at)::timestamptz IS NULL
       OR (r.created_at, r.id) < (sqlc.narg(after_created_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY r.created_at DESC, r.id DESC
LIMIT @row_limit;

-- name: LockRuntimePresence :one
SELECT workspace_id, status FROM agent_runtime_instances WHERE id = $1 FOR NO KEY UPDATE;

-- name: MarkRuntimeOnline :exec
UPDATE agent_runtime_instances
SET status = 'online', last_heartbeat_at = now()
WHERE id = $1;

-- name: SetRuntimeApprovalMode :exec
UPDATE agent_runtime_instances SET approval_mode = sqlc.narg('approval_mode') WHERE id = @id;

-- name: GetAgentRuntimeMode :one
-- The runtime that holds the agent, and the approval mode it last reported.
SELECT r.id AS runtime_id, r.approval_mode FROM agents a
JOIN agent_runtime_instances r ON r.id = a.runtime_id
WHERE a.id = @agent_id;

-- name: TouchRuntimeHeartbeat :exec
UPDATE agent_runtime_instances SET last_heartbeat_at = now() WHERE id = $1;

-- name: MarkRuntimeOffline :one
UPDATE agent_runtime_instances
SET status = 'offline'
WHERE id = $1 AND status = 'online'
RETURNING workspace_id;

-- name: MarkStaleRuntimesOffline :many
UPDATE agent_runtime_instances
SET status = 'offline'
WHERE status = 'online'
  AND last_heartbeat_at < now() - make_interval(secs => @timeout_seconds::double precision)
RETURNING id, workspace_id;
