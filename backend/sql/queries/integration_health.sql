-- name: EnsureIntegrationHealth :exec
INSERT INTO integration_health (integration_id)
SELECT id FROM integrations WHERE id = @integration_id
ON CONFLICT (integration_id) DO NOTHING;

-- name: LockIntegrationHealth :one
SELECT h.integration_id, i.workspace_id, h.revoked_at, h.last_event_at, h.last_error_at, h.last_error_code
FROM integration_health h
JOIN integrations i ON i.id = h.integration_id
WHERE h.integration_id = @integration_id
FOR UPDATE OF h;

-- name: SaveIntegrationHealth :exec
UPDATE integration_health
SET revoked_at = @revoked_at,
    last_event_at = @last_event_at,
    last_error_at = @last_error_at,
    last_error_code = @last_error_code,
    updated_at = now()
WHERE integration_id = @integration_id;

-- name: ListIntegrationsWithHealth :many
SELECT i.id, i.provider, i.external_id, i.external_name, i.created_at,
       h.revoked_at, h.last_event_at, h.last_error_at, h.last_error_code
FROM integrations i
LEFT JOIN integration_health h ON h.integration_id = i.id
WHERE i.workspace_id = @workspace_id
ORDER BY i.created_at, i.id;

-- name: ListWorkspaceManagers :many
SELECT user_id FROM workspace_members
WHERE workspace_id = @workspace_id AND role IN ('owner', 'admin')
ORDER BY user_id;
