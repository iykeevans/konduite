-- name: LockIntegrationHealth :one
SELECT id, workspace_id, provider, external_id, health, revoked_at, last_event_at, last_error_at, last_error_code
FROM integrations
WHERE id = @integration_id
FOR UPDATE;

-- name: SaveIntegrationHealth :exec
UPDATE integrations
SET health = @health,
    revoked_at = @revoked_at,
    last_event_at = @last_event_at,
    last_error_at = @last_error_at,
    last_error_code = @last_error_code,
    updated_at = now()
WHERE id = @integration_id;

-- name: ListIntegrationsWithHealth :many
SELECT id, provider, external_id, external_name, created_at,
       revoked_at, last_event_at, last_error_at, last_error_code
FROM integrations
WHERE workspace_id = @workspace_id
ORDER BY created_at, id;

-- name: ListWorkspaceManagers :many
SELECT user_id FROM workspace_members
WHERE workspace_id = @workspace_id AND role IN ('owner', 'admin')
ORDER BY user_id;
