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
-- message each one carries. Keyset-paged on (conversation, sequence, id).
SELECT d.id, d.message_id, d.conversation_id, d.sequence_number,
       d.recipient_type, d.recipient_id, d.frame_id,
       m.sender_type, m.sender_id, m.message_type, m.parent_id, m.content, m.metadata
FROM message_deliveries d
JOIN messages m ON m.id = d.message_id AND m.conversation_id = d.conversation_id
WHERE d.runtime_id = @runtime_id
  AND d.runtime_id IS NOT NULL
  AND d.status = ANY(@statuses::text[])
  AND (d.conversation_id, d.sequence_number, d.id) > (@after_conversation::uuid, @after_sequence::bigint, @after_id::uuid)
ORDER BY d.conversation_id, d.sequence_number, d.id
LIMIT @row_limit;

-- name: MarkDeliveriesSent :exec
UPDATE message_deliveries
SET status = 'sent', sent_at = COALESCE(sent_at, now()), frame_id = @frame_id
WHERE id = ANY(@ids::uuid[]) AND runtime_id = @runtime_id AND status IN ('pending', 'sent');

-- name: AcknowledgeDeliveries :many
UPDATE message_deliveries
SET status = 'acknowledged', acknowledged_at = now()
WHERE runtime_id = @runtime_id AND frame_id = @frame_id AND status IN ('pending', 'sent')
RETURNING *;
