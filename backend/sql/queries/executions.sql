-- name: InsertAgentExecution :one
INSERT INTO agent_executions (workspace_id, project_id, conversation_id, message_id, agent_id, correlation_id, status, requested_by)
VALUES (@workspace_id, sqlc.narg('project_id')::uuid, @conversation_id, @message_id, @agent_id, @correlation_id, @status, @requested_by)
ON CONFLICT (message_id, agent_id) DO NOTHING
RETURNING *;

-- name: GetAgentExecutionByMessageAgent :one
SELECT * FROM agent_executions
WHERE message_id = @message_id AND agent_id = @agent_id;

-- name: GetAgentExecution :one
SELECT * FROM agent_executions WHERE id = @id;

-- name: GetAgentExecutionForUpdate :one
SELECT * FROM agent_executions WHERE id = @id FOR UPDATE;

-- name: UpdateAgentExecutionStatus :one
UPDATE agent_executions
SET status = @status,
    started_at = COALESCE(started_at, sqlc.narg('started_at')::timestamptz),
    finished_at = sqlc.narg('finished_at')::timestamptz,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: InsertAgentExecutionEvent :exec
INSERT INTO agent_execution_events (execution_id, seq, from_status, to_status)
VALUES (@execution_id, @seq, sqlc.narg('from_status')::text, @to_status);

-- name: ListAgentExecutionEvents :many
SELECT * FROM agent_execution_events
WHERE execution_id = @execution_id AND seq > @after_seq
ORDER BY seq
LIMIT @row_limit;

-- name: GetExecutionReceipt :one
SELECT status, acknowledged_at FROM message_deliveries
WHERE message_id = @message_id AND recipient_id = @recipient_id;

-- name: NextAgentExecutionSeq :one
SELECT COALESCE(MAX(seq), 0)::integer + 1 FROM agent_execution_events WHERE execution_id = @execution_id;

-- name: GetExecutionPolicyMode :one
SELECT mode FROM execution_policies WHERE workspace_id = @workspace_id;
