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

-- name: InsertIntegrationMapping :one
INSERT INTO integration_mappings (integration_id, workspace_id, kind, external_id, conversation_id, user_id, mode, created_by)
VALUES (@integration_id, @workspace_id, @kind, @external_id, @conversation_id, @user_id, @mode, @created_by)
RETURNING *;

-- name: ListIntegrationMappings :many
SELECT * FROM integration_mappings WHERE integration_id = $1 ORDER BY kind, external_id;

-- name: GetIntegrationMapping :one
SELECT * FROM integration_mappings WHERE id = @id AND integration_id = @integration_id FOR UPDATE;

-- name: UpdateIntegrationMappingMode :one
UPDATE integration_mappings
SET mode = @mode, updated_at = now()
WHERE id = @id AND integration_id = @integration_id AND kind = 'channel'
RETURNING *;

-- name: DeleteIntegrationMapping :one
DELETE FROM integration_mappings WHERE id = @id AND integration_id = @integration_id RETURNING *;

-- name: GetIntegrationByExternal :one
SELECT id, workspace_id, (revoked_at IS NOT NULL)::boolean AS revoked FROM integrations WHERE provider = @provider AND external_id = @external_id;

-- name: InsertInboundEvent :one
-- A retry or replay of an event the provider already delivered matches the
-- unique key and returns no row.
INSERT INTO inbound_events (provider, external_event_id, workspace_id, integration_id, event_type, payload)
VALUES (@provider, @external_event_id, @workspace_id, @integration_id, @event_type, @payload)
ON CONFLICT (provider, external_event_id) DO NOTHING
RETURNING id;

-- name: GetInboundEvent :one
SELECT e.id, e.workspace_id, e.integration_id, e.event_type, e.payload, e.processed_at,
       (i.revoked_at IS NOT NULL)::boolean AS integration_revoked
FROM inbound_events e JOIN integrations i ON i.id = e.integration_id
WHERE e.id = $1;

-- name: GetMappingByExternalID :one
SELECT conversation_id, user_id, mode FROM integration_mappings
WHERE integration_id = @integration_id AND kind = @kind AND external_id = @external_id;

-- name: ExistsOwnSlackPost :one
-- True when Konduite posted the message at this ts into this channel: a sent
-- delivery whose message is in the conversation the channel is mapped to.
SELECT EXISTS (
    SELECT 1
    FROM integration_outbound_deliveries d
    JOIN messages m ON m.id = d.message_id
    JOIN integration_mappings im ON im.integration_id = d.integration_id
        AND im.kind = 'channel' AND im.conversation_id = m.conversation_id
    WHERE d.integration_id = @integration_id
      AND d.status = 'sent'
      AND d.external_ts = @ts
      AND im.external_id = @channel_id
) AS own;

-- name: MarkInboundEventProcessed :execrows
UPDATE inbound_events SET processed_at = now() WHERE id = $1 AND processed_at IS NULL;

-- name: ListChannelMappingsForConversation :many
SELECT integration_id, workspace_id, external_id FROM integration_mappings
WHERE conversation_id = @conversation_id AND kind = 'channel'
ORDER BY integration_id;

-- name: InsertIntegrationOutboundDelivery :one
-- A redelivered event matches the unique key and returns no row.
INSERT INTO integration_outbound_deliveries (integration_id, workspace_id, message_id)
VALUES (@integration_id, @workspace_id, @message_id)
ON CONFLICT (integration_id, message_id) DO NOTHING
RETURNING id;

-- name: GetIntegrationOutboundDelivery :one
SELECT id, status FROM integration_outbound_deliveries
WHERE integration_id = @integration_id AND message_id = @message_id;

-- name: MarkIntegrationOutboundSent :execrows
UPDATE integration_outbound_deliveries
SET status = 'sent', external_ts = @external_ts, sent_at = now(), attempts = attempts + 1,
    last_error = NULL, updated_at = now()
WHERE id = @id AND status = 'pending';

-- name: MarkIntegrationOutboundFailed :execrows
UPDATE integration_outbound_deliveries
SET status = 'failed', attempts = attempts + 1, last_error = @last_error, updated_at = now()
WHERE id = @id AND status = 'pending';

-- name: RecordIntegrationOutboundAttempt :execrows
UPDATE integration_outbound_deliveries
SET attempts = attempts + 1, last_error = @last_error, updated_at = now()
WHERE id = @id AND status = 'pending';

-- name: InsertSlackThreadRoot :execrows
-- A root already mapped (a retry, or a second writer) matches a unique key and inserts nothing.
INSERT INTO slack_thread_mappings (integration_id, workspace_id, channel_id, thread_ts, message_id)
VALUES (@integration_id, @workspace_id, @channel_id, @thread_ts, @message_id)
ON CONFLICT DO NOTHING;

-- name: GetSlackThreadRootInConversation :one
-- The root only counts when it is in the conversation the channel feeds, so a
-- reply cannot attach to a message from another conversation.
SELECT t.message_id FROM slack_thread_mappings t
JOIN messages m ON m.id = t.message_id
WHERE t.integration_id = @integration_id AND t.channel_id = @channel_id
  AND t.thread_ts = @thread_ts AND m.conversation_id = @conversation_id;

-- name: GetSlackThreadTS :one
SELECT thread_ts FROM slack_thread_mappings
WHERE integration_id = @integration_id AND message_id = @message_id;
