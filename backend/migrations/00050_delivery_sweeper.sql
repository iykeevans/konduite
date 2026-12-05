-- +goose Up
-- Bookkeeping for the offline-delivery sweeper (MSG-009). attempts counts
-- pushes, bumped when a row is marked sent, so time a runtime spends offline
-- never uses one up. A failed row says why in failure_reason; the reason is
-- what lets a late ack revive a max_attempts failure but not an expired one.
ALTER TABLE message_deliveries
    ADD COLUMN attempts       integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    ADD COLUMN last_sent_at   timestamptz,
    ADD COLUMN failed_at      timestamptz,
    ADD COLUMN failure_reason text CHECK (failure_reason IN ('max_attempts', 'expired'));

CREATE INDEX message_deliveries_sweep_sent_idx ON message_deliveries (last_sent_at)
    WHERE status = 'sent' AND runtime_id IS NOT NULL;
CREATE INDEX message_deliveries_sweep_pending_idx ON message_deliveries (created_at)
    WHERE status = 'pending' AND runtime_id IS NOT NULL;

-- +goose Down
DROP INDEX message_deliveries_sweep_pending_idx;
DROP INDEX message_deliveries_sweep_sent_idx;
ALTER TABLE message_deliveries
    DROP COLUMN failure_reason,
    DROP COLUMN failed_at,
    DROP COLUMN last_sent_at,
    DROP COLUMN attempts;
