-- +goose Up
-- One run of one agent on one task message. UNIQUE (message_id, agent_id)
-- makes starting a run idempotent: a second start returns the first.
-- correlation_id is minted by the server and tags the execution's events.
-- project_id is copied from the conversation so events can be scoped to the
-- project the way conversations are; it is never taken from a request.
-- requested_by is a user id with no foreign key, like the other created_by
-- columns. receipt acks are not stored here: they stay on
-- message_deliveries, so the receipt and the execution status move
-- separately.
CREATE TABLE agent_executions (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    project_id      uuid,
    conversation_id uuid NOT NULL,
    message_id      uuid NOT NULL,
    agent_id        uuid NOT NULL,
    correlation_id  uuid NOT NULL,
    status          text NOT NULL CHECK (status IN ('queued', 'awaiting_approval', 'running', 'succeeded', 'failed', 'cancelled')),
    requested_by    uuid NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    started_at      timestamptz,
    finished_at     timestamptz,
    CONSTRAINT agent_executions_message_agent_key UNIQUE (message_id, agent_id),
    CONSTRAINT agent_executions_correlation_key UNIQUE (correlation_id),
    CONSTRAINT agent_executions_message_fkey FOREIGN KEY (message_id, conversation_id) REFERENCES messages (id, conversation_id) ON DELETE CASCADE,
    CONSTRAINT agent_executions_agent_fkey FOREIGN KEY (agent_id, workspace_id) REFERENCES agents (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT agent_executions_conversation_fkey FOREIGN KEY (conversation_id, workspace_id) REFERENCES conversations (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT agent_executions_project_fkey FOREIGN KEY (project_id, workspace_id) REFERENCES projects (id, workspace_id) ON DELETE SET NULL (project_id),
    CONSTRAINT agent_executions_finished_check CHECK ((status IN ('succeeded', 'failed', 'cancelled')) = (finished_at IS NOT NULL))
);
CREATE INDEX agent_executions_conversation_idx ON agent_executions (conversation_id, created_at DESC, id DESC);

-- +goose Down
DROP TABLE agent_executions;
