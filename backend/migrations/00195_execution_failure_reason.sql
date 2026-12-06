-- +goose Up
-- Why a run failed when something other than its adapter ended it:
-- runtime_lost (the server gave up on a run its runtime no longer has) or
-- runtime_restarted (the runtime reported its process died mid-run).
ALTER TABLE agent_executions ADD COLUMN failure_reason text
    CHECK (failure_reason IN ('runtime_lost', 'runtime_restarted'));
ALTER TABLE agent_execution_events ADD COLUMN reason text
    CHECK (reason IN ('runtime_lost', 'runtime_restarted'));

-- +goose Down
ALTER TABLE agent_execution_events DROP COLUMN reason;
ALTER TABLE agent_executions DROP COLUMN failure_reason;
