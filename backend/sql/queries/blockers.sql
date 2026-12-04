-- name: InsertBlocker :one
INSERT INTO blockers (workspace_id, project_id, conversation_id, title, description, raised_by_type, raised_by_id)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: GetBlocker :one
SELECT * FROM blockers WHERE id = $1;

-- name: GetBlockerForUpdate :one
SELECT * FROM blockers WHERE id = $1 FOR UPDATE;

-- name: ConversationInProject :one
SELECT EXISTS (
    SELECT 1 FROM conversations WHERE id = @conversation_id AND project_id = @project_id
);

-- Newest first; the cursor is the (created_at, id) of the last row seen.
-- name: ListProjectBlockers :many
SELECT * FROM blockers
WHERE project_id = @project_id
  AND (@status::text = '' OR status = @status::text)
  AND (
    @after_id::uuid = '00000000-0000-0000-0000-000000000000'
    OR (created_at, id) < (@after_created_at::timestamptz, @after_id::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: ResolveBlocker :one
UPDATE blockers
SET status = 'resolved', resolution = $2, resolved_by_type = $3, resolved_by_id = $4,
    resolved_at = now(), updated_at = now()
WHERE id = $1
RETURNING *;
