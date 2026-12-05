-- +goose Up
-- The runtime's local approval mode as its last hello reported it (ADR-009).
-- NULL means the runtime did not say, which counts as required.
ALTER TABLE agent_runtime_instances
    ADD COLUMN approval_mode text CHECK (approval_mode IN ('required', 'auto'));

-- Owner decisions on runs a runtime holds, pushed to it as execution.decision.
-- The row id is the frame id. sent_at and acked_at drive the push and the
-- resend on reconnect, the same way message_deliveries does.
CREATE TABLE execution_decisions (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    runtime_id   uuid NOT NULL REFERENCES agent_runtime_instances (id) ON DELETE CASCADE,
    execution_id uuid NOT NULL REFERENCES agent_executions (id) ON DELETE CASCADE,
    message_id   uuid NOT NULL,
    agent_id     uuid NOT NULL,
    decision     text NOT NULL CHECK (decision IN ('approved', 'denied')),
    created_at   timestamptz NOT NULL DEFAULT now(),
    sent_at      timestamptz,
    acked_at     timestamptz
);
CREATE INDEX execution_decisions_unacked_idx ON execution_decisions (runtime_id, created_at, id)
    WHERE acked_at IS NULL;

-- +goose Down
DROP TABLE execution_decisions;
ALTER TABLE agent_runtime_instances DROP COLUMN approval_mode;
