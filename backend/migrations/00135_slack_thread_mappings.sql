-- +goose Up
-- Links a Slack thread root to the Konduite message for it, per integration
-- and channel. thread_ts is the Slack ts of the root message: a reply carries
-- it as thread_ts, so an inbound reply finds its root here and an outbound
-- reply posts with it. Only top-level messages get a row; replies never do.
-- UNIQUE (integration_id, channel_id, thread_ts) is the lookup key and
-- UNIQUE (integration_id, message_id) keeps one Slack root per message, so a
-- retried write inserts nothing new. The ids are Slack's, not secrets, and
-- are length-checked only: a CHECK on their shape would fail a valid event.
CREATE TABLE slack_thread_mappings (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    integration_id uuid NOT NULL,
    workspace_id   uuid NOT NULL,
    channel_id     text NOT NULL CHECK (length(channel_id) BETWEEN 1 AND 32),
    thread_ts      text NOT NULL CHECK (length(thread_ts) BETWEEN 1 AND 32),
    message_id     uuid NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT slack_thread_mappings_thread_key UNIQUE (integration_id, channel_id, thread_ts),
    CONSTRAINT slack_thread_mappings_message_key UNIQUE (integration_id, message_id),
    CONSTRAINT slack_thread_mappings_integration_fk FOREIGN KEY (integration_id, workspace_id)
        REFERENCES integrations (id, workspace_id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE slack_thread_mappings;
