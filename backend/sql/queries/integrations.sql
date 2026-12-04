-- name: InsertOAuthState :exec
INSERT INTO integration_oauth_states (state_hash, workspace_id, user_id, provider, expires_at)
VALUES (@state_hash, @workspace_id, @user_id, @provider, @expires_at);

-- name: PurgeExpiredOAuthStates :exec
DELETE FROM integration_oauth_states WHERE expires_at <= now();

-- name: ConsumeOAuthState :one
DELETE FROM integration_oauth_states
WHERE state_hash = @state_hash AND provider = @provider AND expires_at > now()
RETURNING workspace_id, user_id;

-- name: UpsertIntegration :one
-- Reinstalling into the same workspace replaces the token; a team that is
-- installed in another workspace matches no row.
INSERT INTO integrations (workspace_id, provider, external_id, external_name, bot_user_id, scopes, token_ciphertext, installed_by)
VALUES (@workspace_id, @provider, @external_id, @external_name, @bot_user_id, @scopes, @token_ciphertext, @installed_by)
ON CONFLICT (provider, external_id) DO UPDATE
SET external_name = EXCLUDED.external_name,
    bot_user_id = EXCLUDED.bot_user_id,
    scopes = EXCLUDED.scopes,
    token_ciphertext = EXCLUDED.token_ciphertext,
    installed_by = EXCLUDED.installed_by,
    updated_at = now()
WHERE integrations.workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: GetIntegration :one
SELECT * FROM integrations WHERE id = $1;

-- name: DeleteIntegration :one
DELETE FROM integrations WHERE id = $1 RETURNING workspace_id, provider, external_id, external_name;
