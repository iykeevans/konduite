-- +goose Up
-- Whether a runtime is connected and when it last proved it. The gateway sets
-- online on connect, heartbeats refresh last_heartbeat_at, and the worker's
-- sweep marks a runtime offline once its heartbeat is stale.
ALTER TABLE agent_runtime_instances
    ADD COLUMN status text NOT NULL DEFAULT 'offline' CHECK (status IN ('online', 'offline')),
    ADD COLUMN last_heartbeat_at timestamptz;

CREATE INDEX agent_runtime_instances_online_heartbeat_idx ON agent_runtime_instances (last_heartbeat_at)
    WHERE status = 'online';

-- +goose Down
DROP INDEX agent_runtime_instances_online_heartbeat_idx;
ALTER TABLE agent_runtime_instances DROP COLUMN last_heartbeat_at, DROP COLUMN status;
