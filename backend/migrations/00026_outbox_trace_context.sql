-- +goose Up
-- W3C trace context captured when the event was enqueued, so the relay can
-- continue the originating request's trace when it publishes the row.
ALTER TABLE outbox_events ADD COLUMN trace_context jsonb;

-- +goose Down
ALTER TABLE outbox_events DROP COLUMN trace_context;
