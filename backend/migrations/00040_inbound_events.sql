-- +goose Up
-- inbound_events (00001) gets its first writer: the Slack Events API endpoint.
-- Each row is a provider event after its signature was verified; the existing
-- UNIQUE (provider, external_event_id) is the dedupe, so a provider retry
-- cannot enqueue a second event. payload is the provider's JSON with the
-- verification token removed, is untrusted text and grants nothing. Nothing
-- wrote to the table before, so the new NOT NULL columns need no backfill;
-- this fails loudly if a row exists. Purging old payloads is a later ticket.
ALTER TABLE inbound_events
    ADD COLUMN workspace_id   uuid NOT NULL,
    ADD COLUMN integration_id uuid NOT NULL,
    ADD COLUMN event_type     text NOT NULL,
    ADD CONSTRAINT inbound_events_provider_check CHECK (provider IN ('slack')),
    ADD CONSTRAINT inbound_events_external_id_check CHECK (external_event_id ~ '^[A-Za-z0-9_-]{1,64}$'),
    ADD CONSTRAINT inbound_events_event_type_check CHECK (event_type ~ '^[a-z0-9_.:]{1,64}$'),
    ADD CONSTRAINT inbound_events_integration_fk FOREIGN KEY (integration_id, workspace_id)
        REFERENCES integrations (id, workspace_id) ON DELETE CASCADE;
CREATE INDEX inbound_events_created_idx ON inbound_events (created_at);
CREATE INDEX inbound_events_workspace_idx ON inbound_events (workspace_id);

-- +goose Down
DROP INDEX inbound_events_workspace_idx;
DROP INDEX inbound_events_created_idx;
ALTER TABLE inbound_events
    DROP CONSTRAINT inbound_events_integration_fk,
    DROP CONSTRAINT inbound_events_event_type_check,
    DROP CONSTRAINT inbound_events_external_id_check,
    DROP CONSTRAINT inbound_events_provider_check,
    DROP COLUMN event_type,
    DROP COLUMN integration_id,
    DROP COLUMN workspace_id;
