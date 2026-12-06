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

-- Project runs are visible to the viewer only where authz allows project.view:
-- workspace owner/admin, or any project_members row. Keep this in step with
-- ListConversations and authz.projectAllowed.
-- name: ListAgentExecutions :many
SELECT x.* FROM agent_executions x
WHERE x.workspace_id = @workspace_id
  AND (sqlc.narg(project_id)::uuid IS NULL OR x.project_id = sqlc.narg(project_id)::uuid)
  AND (sqlc.narg(agent_id)::uuid IS NULL OR x.agent_id = sqlc.narg(agent_id)::uuid)
  AND (sqlc.narg(status)::text IS NULL OR x.status = sqlc.narg(status)::text)
  AND (x.project_id IS NULL
       OR EXISTS (SELECT 1 FROM workspace_members wm
                  WHERE wm.workspace_id = x.workspace_id AND wm.user_id = @viewer_id
                    AND wm.role IN ('owner', 'admin'))
       OR EXISTS (SELECT 1 FROM project_members pm
                  WHERE pm.project_id = x.project_id AND pm.user_id = @viewer_id))
  AND (sqlc.narg(after_created_at)::timestamptz IS NULL
       OR (x.created_at, x.id) < (sqlc.narg(after_created_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY x.created_at DESC, x.id DESC
LIMIT @row_limit;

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

-- name: InsertExecutionDecision :one
INSERT INTO execution_decisions (workspace_id, runtime_id, execution_id, message_id, agent_id, decision)
VALUES (@workspace_id, @runtime_id, @execution_id, @message_id, @agent_id, @decision)
RETURNING *;

-- name: ListUnackedExecutionDecisions :many
-- A runtime's decisions the runtime has not acked, oldest first, keyset-paged on
-- (created_at, id). Without include_sent it lists only decisions never sent on
-- this connection; the connect pass sets it so every unacked one is resent. A
-- decision waits until the runtime has the delivery it answers (not pending), so
-- the runtime never sees a decision before the run it decides, and stops once
-- that delivery failed (the runtime never got the run) or, for an approval,
-- once the run left queued (it started, finished or was cancelled). A denial
-- keeps going until acked: the runtime must drop the hold it still has.
SELECT e.* FROM execution_decisions e
WHERE e.runtime_id = @runtime_id
  AND e.acked_at IS NULL
  AND (@include_sent::boolean OR e.sent_at IS NULL)
  AND EXISTS (SELECT 1 FROM message_deliveries d
              WHERE d.runtime_id = e.runtime_id AND d.message_id = e.message_id
                AND d.recipient_id = e.agent_id AND d.status IN ('sent', 'acknowledged'))
  AND (e.decision = 'denied'
       OR EXISTS (SELECT 1 FROM agent_executions x WHERE x.id = e.execution_id AND x.status = 'queued'))
  AND (e.created_at, e.id) > (@after_created_at::timestamptz, @after_id::uuid)
ORDER BY created_at, id
LIMIT @row_limit;

-- name: MarkExecutionDecisionsSent :exec
UPDATE execution_decisions
SET sent_at = COALESCE(sent_at, now())
WHERE id = ANY(@ids::uuid[]) AND runtime_id = @runtime_id AND acked_at IS NULL;

-- name: AcknowledgeExecutionDecision :execrows
UPDATE execution_decisions SET acked_at = now()
WHERE id = @id AND runtime_id = @runtime_id AND acked_at IS NULL;

-- name: ListRuntimeAwaitingApproval :many
SELECT e.* FROM agent_executions e
JOIN agents a ON a.id = e.agent_id
WHERE a.runtime_id = @runtime_id AND e.status = 'awaiting_approval'
ORDER BY e.created_at, e.id
LIMIT @row_limit;

-- name: InsertExecutionCancel :one
INSERT INTO execution_cancels (workspace_id, runtime_id, execution_id, message_id, agent_id)
VALUES (@workspace_id, @runtime_id, @execution_id, @message_id, @agent_id)
RETURNING *;

-- name: ListUnackedExecutionCancels :many
-- A runtime's cancels it has not acked, oldest first, keyset-paged on
-- (created_at, id). Without include_sent it lists only cancels never sent on
-- this connection; the connect pass sets it so every unacked one is resent.
SELECT c.* FROM execution_cancels c
WHERE c.runtime_id = @runtime_id
  AND c.acked_at IS NULL
  AND (@include_sent::boolean OR c.sent_at IS NULL)
  AND (c.created_at, c.id) > (@after_created_at::timestamptz, @after_id::uuid)
ORDER BY c.created_at, c.id
LIMIT @row_limit;

-- name: MarkExecutionCancelsSent :exec
UPDATE execution_cancels
SET sent_at = COALESCE(sent_at, now())
WHERE id = ANY(@ids::uuid[]) AND runtime_id = @runtime_id AND acked_at IS NULL;

-- name: AcknowledgeExecutionCancel :execrows
UPDATE execution_cancels SET acked_at = now()
WHERE id = @id AND runtime_id = @runtime_id AND acked_at IS NULL;

-- name: SetAgentExecutionFailureReason :exec
UPDATE agent_executions SET failure_reason = @reason WHERE id = @id;

-- name: SetAgentExecutionEventReason :exec
UPDATE agent_execution_events SET reason = @reason WHERE execution_id = @execution_id AND seq = @seq;

-- name: ListRunningExecutionsForRuntime :many
-- Runs of a runtime's agents that are running now, locked so a concurrent status
-- report cannot move one while the caller fails it.
SELECT x.* FROM agent_executions x
JOIN agents a ON a.id = x.agent_id AND a.workspace_id = x.workspace_id
WHERE a.runtime_id = @runtime_id AND x.status = 'running'
ORDER BY x.id
FOR UPDATE OF x;

-- name: ClaimRuntimeLostExecutions :many
-- Running runs whose runtime has been offline longer than the TTL, on the
-- database clock. A runtime that never sent a heartbeat is dated by the run's
-- last change. Online runtimes are never matched: they reconcile their own runs.
SELECT x.* FROM agent_executions x
JOIN agents a ON a.id = x.agent_id AND a.workspace_id = x.workspace_id
JOIN agent_runtime_instances r ON r.id = a.runtime_id
WHERE x.status = 'running'
  AND r.status = 'offline'
  AND COALESCE(r.last_heartbeat_at, x.updated_at) < now() - make_interval(secs => @ttl_secs::double precision)
ORDER BY x.updated_at, x.id
LIMIT @row_limit
FOR UPDATE OF x SKIP LOCKED;
