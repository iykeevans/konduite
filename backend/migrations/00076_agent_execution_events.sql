-- +goose Up
-- The status history of an execution, one row per transition, written in the
-- same transaction as the status change. seq is 1 for the creation row and
-- counts up, so a client can page with after_seq. Statuses only: no content.
CREATE TABLE agent_execution_events (
    execution_id uuid NOT NULL REFERENCES agent_executions (id) ON DELETE CASCADE,
    seq          integer NOT NULL CHECK (seq > 0),
    from_status  text CHECK (from_status IN ('queued', 'awaiting_approval', 'running', 'succeeded', 'failed', 'cancelled')),
    to_status    text NOT NULL CHECK (to_status IN ('queued', 'awaiting_approval', 'running', 'succeeded', 'failed', 'cancelled')),
    occurred_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (execution_id, seq)
);

-- +goose Down
DROP TABLE agent_execution_events;
