-- +goose Up
-- One row per (integration, message) for a message posted to a Slack channel.
-- UNIQUE (integration_id, message_id) is the dedupe: a redelivered
-- message.created finds the row and never posts twice. status is pending until
-- Slack accepts the post (sent, with its ts) or refuses it for good (failed,
-- with a Slack error code). last_error never holds message text or a token.
CREATE TABLE integration_outbound_deliveries (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    integration_id uuid NOT NULL,
    workspace_id   uuid NOT NULL,
    message_id     uuid NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    status         text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed')),
    external_ts    text,
    attempts       integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error     text CHECK (last_error ~ '^[a-z0-9_]{1,64}$'),
    sent_at        timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT integration_outbound_deliveries_key UNIQUE (integration_id, message_id),
    CONSTRAINT integration_outbound_deliveries_integration_fk FOREIGN KEY (integration_id, workspace_id)
        REFERENCES integrations (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT integration_outbound_deliveries_sent_check CHECK (
        (status = 'sent') = (external_ts IS NOT NULL AND sent_at IS NOT NULL)
    )
);

-- +goose Down
DROP TABLE integration_outbound_deliveries;
