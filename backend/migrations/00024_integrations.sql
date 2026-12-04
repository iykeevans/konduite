-- +goose Up
-- A third-party app installed into a workspace. external_id is the
-- provider's own tenant id (a Slack team id), so one Slack team can be
-- installed into one workspace only. token_ciphertext is AES-GCM output
-- (nonce || ciphertext); the plaintext token is never stored.
CREATE TABLE integrations (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    provider         text NOT NULL CHECK (provider IN ('slack')),
    external_id      text NOT NULL CHECK (length(external_id) BETWEEN 1 AND 64),
    external_name    text NOT NULL DEFAULT '' CHECK (length(external_name) <= 256),
    bot_user_id      text NOT NULL DEFAULT '' CHECK (length(bot_user_id) <= 64),
    scopes           text NOT NULL DEFAULT '',
    token_ciphertext bytea NOT NULL,
    installed_by     uuid NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, external_id)
);
CREATE INDEX integrations_workspace_idx ON integrations (workspace_id);

-- One row per started OAuth install. Only the SHA-256 of the state is stored.
-- The callback deletes the row as it reads it, so a state works once.
CREATE TABLE integration_oauth_states (
    state_hash   bytea PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id      uuid NOT NULL,
    provider     text NOT NULL CHECK (provider IN ('slack')),
    expires_at   timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX integration_oauth_states_expires_idx ON integration_oauth_states (expires_at);

-- +goose Down
DROP TABLE integration_oauth_states;
DROP TABLE integrations;
