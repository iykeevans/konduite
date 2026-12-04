-- +goose Up
-- One row per user and event, written by the notifications consumer. It keeps
-- ids only, never message text: the dashboard loads the resource by id, so
-- untrusted content stays out of this table. user_id has no foreign key
-- (users live in Supabase Auth). UNIQUE (user_id, event_id) is the dedupe: a
-- redelivered or replayed event inserts nothing. kind has no CHECK so a new
-- notification rule needs no migration.
CREATE TABLE notifications (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    user_id       uuid NOT NULL,
    event_id      uuid NOT NULL,
    event_type    text NOT NULL,
    kind          text NOT NULL,
    resource_type text NOT NULL,
    resource_id   uuid NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    read_at       timestamptz,
    CONSTRAINT notifications_user_event_key UNIQUE (user_id, event_id)
);
CREATE INDEX notifications_user_list_idx ON notifications (user_id, workspace_id, created_at DESC, id DESC);
CREATE INDEX notifications_user_unread_idx ON notifications (user_id, workspace_id) WHERE read_at IS NULL;

-- +goose Down
DROP TABLE notifications;
