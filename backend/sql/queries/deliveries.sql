-- name: GetMessageForRouting :one
SELECT m.id, m.conversation_id, m.sequence_number, m.sender_type, m.sender_id,
       c.workspace_id, c.project_id
FROM messages m
JOIN conversations c ON c.id = m.conversation_id
WHERE m.id = $1;

-- name: ListRoutingParticipants :many
SELECT p.participant_type, p.participant_id,
       a.runtime_id AS agent_runtime_id, r.id AS known_runtime_id
FROM conversation_participants p
LEFT JOIN agents a
    ON p.participant_type = 'agent' AND a.id = p.participant_id AND a.workspace_id = @workspace_id
LEFT JOIN agent_runtime_instances r
    ON p.participant_type = 'runtime' AND r.id = p.participant_id AND r.workspace_id = @workspace_id
WHERE p.conversation_id = @conversation_id
ORDER BY p.joined_at, p.id;

-- name: InsertDelivery :one
INSERT INTO message_deliveries (
    workspace_id, message_id, conversation_id, sequence_number,
    recipient_type, recipient_id, runtime_id
) VALUES (
    @workspace_id, @message_id, @conversation_id, @sequence_number,
    @recipient_type, @recipient_id, @runtime_id
)
ON CONFLICT (message_id, recipient_id) DO NOTHING
RETURNING *;

-- name: ListMessageDeliveries :many
SELECT * FROM message_deliveries
WHERE message_id = $1
ORDER BY created_at, id;

-- name: ListUnackedDeliveries :many
-- One runtime's unacknowledged deliveries in conversation order, with the
-- message each one carries, and the two approval modes the delivery's
-- approval stamp is computed from (ADR-009), and the status of the run the delivery asks for. Keyset-paged on (conversation, sequence, id).
SELECT d.id, d.message_id, d.conversation_id, d.sequence_number,
       d.recipient_type, d.recipient_id, d.frame_id,
       m.sender_type, m.sender_id, m.message_type, m.parent_id, m.content, m.metadata,
       p.mode AS workspace_mode, r.approval_mode AS runtime_mode,
       x.status AS execution_status
FROM message_deliveries d
JOIN messages m ON m.id = d.message_id AND m.conversation_id = d.conversation_id
JOIN agent_runtime_instances r ON r.id = d.runtime_id
LEFT JOIN execution_policies p ON p.workspace_id = d.workspace_id
LEFT JOIN agent_executions x ON x.message_id = d.message_id AND x.agent_id = d.recipient_id
WHERE d.runtime_id = @runtime_id
  AND d.runtime_id IS NOT NULL
  AND d.status = ANY(@statuses::text[])
  AND (d.conversation_id, d.sequence_number, d.id) > (@after_conversation::uuid, @after_sequence::bigint, @after_id::uuid)
ORDER BY d.conversation_id, d.sequence_number, d.id
LIMIT @row_limit;

-- name: MarkDeliveriesSent :exec
UPDATE message_deliveries
SET status = 'sent', sent_at = COALESCE(sent_at, now()), last_sent_at = now(),
    attempts = attempts + 1, frame_id = @frame_id
WHERE id = ANY(@ids::uuid[]) AND runtime_id = @runtime_id AND status IN ('pending', 'sent');

-- name: AcknowledgeDeliveries :many
-- A row the sweeper failed for max_attempts is revived by a late ack: the
-- runtime did get it. An expired row never reached a runtime, so it stays failed.
UPDATE message_deliveries
SET status = 'acknowledged', acknowledged_at = now(), failed_at = NULL, failure_reason = NULL
WHERE runtime_id = @runtime_id AND frame_id = @frame_id
  AND (status IN ('pending', 'sent') OR (status = 'failed' AND failure_reason = 'max_attempts'))
RETURNING *;

-- name: ClaimStaleDeliveries :many
-- Locks one batch of runtime deliveries the sweeper must act on, on the
-- database clock: sent rows whose ack is overdue, and pending rows that have
-- waited past the TTL (counted from the last push, else from creation).
SELECT d.id, d.workspace_id, d.message_id, d.conversation_id, d.sequence_number, d.recipient_type,
       d.recipient_id, d.runtime_id, d.attempts,
       (d.status = 'sent')::boolean AS ack_overdue, c.project_id
FROM message_deliveries d
JOIN conversations c ON c.id = d.conversation_id
WHERE d.runtime_id IS NOT NULL
  AND ((d.status = 'sent' AND d.last_sent_at < now() - make_interval(secs => @ack_timeout_secs::float8))
    OR (d.status = 'pending' AND COALESCE(d.last_sent_at, d.created_at) < now() - make_interval(secs => @pending_ttl_secs::float8)))
ORDER BY d.created_at, d.id
LIMIT @row_limit
FOR UPDATE OF d SKIP LOCKED;

-- name: RequeueDelivery :exec
UPDATE message_deliveries SET status = 'pending' WHERE id = @id AND status = 'sent';

-- name: FailDelivery :exec
UPDATE message_deliveries
SET status = 'failed', failed_at = now(), failure_reason = @reason
WHERE id = @id AND status IN ('pending', 'sent');

-- name: GetMessageSenderUser :one
-- The user a message's sender answers to: the user itself, or the owner of
-- the runtime an agent or runtime sender belongs to. No row when none is left.
SELECT s.user_id FROM (SELECT CASE m.sender_type
    WHEN 'user' THEN m.sender_id
    WHEN 'agent' THEN (SELECT r.owner_id FROM agents a
                       JOIN agent_runtime_instances r ON r.id = a.runtime_id AND r.workspace_id = a.workspace_id
                       WHERE a.id = m.sender_id AND a.workspace_id = c.workspace_id)
    WHEN 'runtime' THEN (SELECT r.owner_id FROM agent_runtime_instances r
                         WHERE r.id = m.sender_id AND r.workspace_id = c.workspace_id)
END::uuid AS user_id
FROM messages m
JOIN conversations c ON c.id = m.conversation_id
WHERE m.id = @message_id) s
WHERE s.user_id IS NOT NULL;
