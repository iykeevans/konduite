-- name: InsertApprovalRequest :one
INSERT INTO approval_requests (workspace_id, project_id, kind, payload, requested_by_type, requested_by_id, expires_at)
VALUES (@workspace_id, @project_id, @kind, @payload, @requested_by_type, @requested_by_id, @expires_at)
RETURNING *;

-- name: GetApprovalRequest :one
SELECT * FROM approval_requests WHERE id = $1;

-- name: LockApprovalRequest :one
SELECT * FROM approval_requests WHERE id = $1 FOR UPDATE;

-- name: ListApprovalRequests :many
SELECT *
FROM approval_requests
WHERE project_id = @project_id
  AND (
    @status::text = ''
    OR (@status::text = 'pending' AND status = 'pending' AND expires_at > @now::timestamptz)
    OR (@status::text = 'expired' AND (status = 'expired' OR (status = 'pending' AND expires_at <= @now::timestamptz)))
    OR (@status::text NOT IN ('', 'pending', 'expired') AND status = @status::text)
  )
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: DecideApprovalRequest :one
UPDATE approval_requests
SET status = @status, decided_by = sqlc.narg(decided_by)::uuid, decided_at = now(), updated_at = now()
WHERE id = @id AND status = 'pending'
RETURNING *;

-- name: GetApprovalProjectWorkspace :one
SELECT workspace_id FROM projects WHERE id = $1;
