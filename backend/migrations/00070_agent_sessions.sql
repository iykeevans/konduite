-- +goose Up
-- Provider sessions a runtime reports for its agents. (agent_id,
-- provider_session_id) is the dedupe key. title and provider_session_id come
-- from local provider files and may contain prompt text: they are capped here
-- and never logged or published. project_id and conversation_id are set only by
-- the server, never taken from a frame.
CREATE TABLE agent_sessions (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id        uuid NOT NULL,
    agent_id            uuid NOT NULL,
    runtime_id          uuid NOT NULL,
    provider_session_id text NOT NULL CHECK (length(provider_session_id) BETWEEN 1 AND 256),
    status              text NOT NULL CHECK (status IN ('active', 'idle', 'ended')),
    title               text CHECK (length(title) <= 200),
    project_id          uuid,
    conversation_id     uuid REFERENCES conversations (id) ON DELETE SET NULL,
    started_at          timestamptz NOT NULL,
    last_activity_at    timestamptz NOT NULL,
    ended_at            timestamptz,
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now(),
    UNIQUE (agent_id, provider_session_id),
    CHECK ((status = 'ended') = (ended_at IS NOT NULL)),
    FOREIGN KEY (agent_id, workspace_id) REFERENCES agents (id, workspace_id) ON DELETE CASCADE,
    FOREIGN KEY (runtime_id, workspace_id) REFERENCES agent_runtime_instances (id, workspace_id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, workspace_id) REFERENCES projects (id, workspace_id) ON DELETE SET NULL (project_id)
);
CREATE INDEX agent_sessions_agent_activity_idx ON agent_sessions (agent_id, last_activity_at DESC, id DESC);
CREATE INDEX agent_sessions_runtime_activity_idx ON agent_sessions (runtime_id, last_activity_at DESC, id DESC);

-- +goose Down
DROP TABLE agent_sessions;
