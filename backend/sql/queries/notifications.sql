-- name: InsertNotification :one
INSERT INTO notifications (
    workspace_id, user_id, event_id, event_type, kind, resource_type, resource_id
) VALUES (
    @workspace_id, @user_id, @event_id, @event_type, @kind, @resource_type, @resource_id
)
ON CONFLICT (user_id, event_id) DO NOTHING
RETURNING *;

-- name: ListNotifications :many
SELECT * FROM notifications
WHERE user_id = @user_id
  AND workspace_id = @workspace_id
  AND (NOT @unread_only::boolean OR read_at IS NULL)
  AND (sqlc.narg(after_created_at)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(after_created_at)::timestamptz, sqlc.narg(after_id)::uuid))
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: MarkNotificationRead :one
UPDATE notifications SET read_at = COALESCE(read_at, now())
WHERE id = @id AND user_id = @user_id
RETURNING *;

-- name: MarkAllNotificationsRead :execrows
UPDATE notifications SET read_at = now()
WHERE user_id = @user_id AND workspace_id = @workspace_id AND read_at IS NULL;

-- name: GetNotification :one
SELECT * FROM notifications WHERE id = @id AND user_id = @user_id;
