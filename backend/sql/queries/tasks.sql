-- name: InsertTask :one
INSERT INTO tasks (workspace_id, project_id, conversation_id, title, description, status, created_by, assignee_type, assignee_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, sqlc.narg(assignee_type), sqlc.narg(assignee_id))
RETURNING *;

-- name: GetTask :one
SELECT * FROM tasks WHERE id = $1;

-- name: LockTask :one
SELECT * FROM tasks WHERE id = $1 FOR UPDATE;

-- Keyset page ordered by (created_at, id); a zero after_id with the epoch
-- time starts from the beginning.
-- name: ListProjectTasks :many
SELECT * FROM tasks
WHERE project_id = @project_id
  AND (created_at, id) > (@after_created_at::timestamptz, @after_id::uuid)
  AND (@status::text = '' OR status = @status::text)
  AND (@conversation_id::uuid = '00000000-0000-0000-0000-000000000000' OR conversation_id = @conversation_id::uuid)
ORDER BY created_at, id
LIMIT @row_limit;

-- name: UpdateTask :one
UPDATE tasks
SET title = $2, description = $3, status = $4, conversation_id = $5,
    assignee_type = sqlc.narg(assignee_type), assignee_id = sqlc.narg(assignee_id), updated_at = now()
WHERE id = $1
RETURNING *;

-- name: GetProjectWorkspace :one
SELECT workspace_id FROM projects WHERE id = $1;

-- name: AssigneeUserCanWorkOnProject :one
SELECT EXISTS (
    SELECT 1
    FROM projects p
    JOIN workspace_members wm ON wm.workspace_id = p.workspace_id AND wm.user_id = @user_id
    LEFT JOIN project_members pm ON pm.project_id = p.id AND pm.user_id = @user_id
    WHERE p.id = @project_id
      AND (wm.role = ANY(@implicit_roles::text[]) OR pm.user_id IS NOT NULL)
);
