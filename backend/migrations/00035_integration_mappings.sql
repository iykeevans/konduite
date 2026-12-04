-- +goose Up
-- Links a provider entity to a platform entity inside one integration.
-- kind 'channel': a Slack channel id <-> a conversation, with a mode
-- ('mirror' copies messages across, 'trigger' lets a Slack message start
-- work). kind 'user': a Slack user id <-> a workspace member, no mode.
-- Composite foreign keys keep the integration, conversation and member in the
-- same workspace. external_id is untrusted provider input and grants nothing.
ALTER TABLE integrations ADD CONSTRAINT integrations_id_workspace_key UNIQUE (id, workspace_id);
ALTER TABLE conversations ADD CONSTRAINT conversations_id_workspace_key UNIQUE (id, workspace_id);

CREATE TABLE integration_mappings (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    integration_id  uuid NOT NULL,
    workspace_id    uuid NOT NULL,
    kind            text NOT NULL CHECK (kind IN ('channel', 'user')),
    external_id     text NOT NULL CHECK (external_id ~ '^[A-Z0-9]{2,32}$'),
    conversation_id uuid,
    user_id         uuid,
    mode            text CHECK (mode IN ('mirror', 'trigger')),
    created_by      uuid NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT integration_mappings_shape CHECK (
        (kind = 'channel' AND conversation_id IS NOT NULL AND user_id IS NULL AND mode IS NOT NULL)
        OR (kind = 'user' AND user_id IS NOT NULL AND conversation_id IS NULL AND mode IS NULL)
    ),
    CONSTRAINT integration_mappings_external_key UNIQUE (integration_id, kind, external_id),
    CONSTRAINT integration_mappings_integration_fk FOREIGN KEY (integration_id, workspace_id)
        REFERENCES integrations (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT integration_mappings_conversation_fk FOREIGN KEY (conversation_id, workspace_id)
        REFERENCES conversations (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT integration_mappings_member_fk FOREIGN KEY (workspace_id, user_id)
        REFERENCES workspace_members (workspace_id, user_id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX integration_mappings_conversation_idx ON integration_mappings (integration_id, conversation_id) WHERE kind = 'channel';
CREATE UNIQUE INDEX integration_mappings_user_idx ON integration_mappings (integration_id, user_id) WHERE kind = 'user';

-- +goose Down
DROP TABLE integration_mappings;
ALTER TABLE conversations DROP CONSTRAINT conversations_id_workspace_key;
ALTER TABLE integrations DROP CONSTRAINT integrations_id_workspace_key;
