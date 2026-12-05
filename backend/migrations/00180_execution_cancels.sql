-- +goose Up
-- Cancels of runs a runtime may be running or holding, pushed to it as
-- execution.cancel. The row id is the frame id. sent_at and acked_at drive the
-- push and the resend on reconnect, the same way execution_decisions does.
CREATE TABLE execution_cancels (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    runtime_id   uuid NOT NULL REFERENCES agent_runtime_instances (id) ON DELETE CASCADE,
    execution_id uuid NOT NULL REFERENCES agent_executions (id) ON DELETE CASCADE,
    message_id   uuid NOT NULL,
    agent_id     uuid NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    sent_at      timestamptz,
    acked_at     timestamptz
);
CREATE INDEX execution_cancels_unacked_idx ON execution_cancels (runtime_id, created_at, id)
    WHERE acked_at IS NULL;

-- +goose Down
DROP TABLE execution_cancels;
