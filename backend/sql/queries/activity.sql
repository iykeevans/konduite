-- Messages in the project's conversations, newest first. A zero
-- before_created_at starts from the newest.
-- name: ListProjectMessageActivity :many
SELECT m.id, m.conversation_id, m.sender_type, m.sender_id, m.message_type, m.parent_id, m.created_at
FROM messages m
JOIN conversations c ON c.id = m.conversation_id
WHERE c.project_id = @project_id
  AND (@before_created_at::timestamptz = '0001-01-01 00:00:00+00'
       OR (m.created_at, m.id) < (@before_created_at::timestamptz, @before_id::uuid))
ORDER BY m.created_at DESC, m.id DESC
LIMIT @row_limit;
