-- name: UpsertPushSubscription :one
INSERT INTO push_subscriptions (user_id, endpoint, p256dh, auth)
VALUES (@user_id, @endpoint, @p256dh, @auth)
ON CONFLICT (endpoint) DO UPDATE SET user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth
RETURNING id;

-- name: DeleteOwnPushSubscription :execrows
DELETE FROM push_subscriptions WHERE id = @id AND user_id = @user_id;

-- name: DropPushSubscription :exec
DELETE FROM push_subscriptions WHERE id = @id;

-- name: ListPushSubscriptions :many
SELECT * FROM push_subscriptions WHERE user_id = @user_id ORDER BY created_at DESC LIMIT 20;

-- name: GetPushNotification :one
SELECT n.workspace_id, n.user_id, n.kind, n.created_at, n.read_at,
       m.content, c.id AS conversation_id, c.project_id, c.title
FROM notifications n
LEFT JOIN messages m ON n.resource_type = 'message' AND m.id = n.resource_id
LEFT JOIN conversations c ON c.id = m.conversation_id AND c.workspace_id = n.workspace_id
WHERE n.id = @id;
