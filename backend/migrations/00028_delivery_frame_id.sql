-- +goose Up
-- The frame id a delivery was pushed under. It is set when the delivery is
-- sent and is the same on every resend, because the runtime acks a frame by
-- id and dedupes by it. Null until the first push.
ALTER TABLE message_deliveries ADD COLUMN frame_id uuid;

-- Acks look rows up by (runtime, frame id).
CREATE INDEX message_deliveries_runtime_frame_idx ON message_deliveries (runtime_id, frame_id)
    WHERE frame_id IS NOT NULL;

-- A connecting runtime is owed every delivery it has not acknowledged, sent or
-- not, so the pending-only index becomes an unacknowledged index.
DROP INDEX message_deliveries_runtime_pending_idx;
CREATE INDEX message_deliveries_runtime_unacked_idx ON message_deliveries (runtime_id, conversation_id, sequence_number, id)
    WHERE status IN ('pending', 'sent') AND runtime_id IS NOT NULL;

-- +goose Down
DROP INDEX message_deliveries_runtime_unacked_idx;
CREATE INDEX message_deliveries_runtime_pending_idx ON message_deliveries (runtime_id, conversation_id, sequence_number)
    WHERE status = 'pending' AND runtime_id IS NOT NULL;
DROP INDEX message_deliveries_runtime_frame_idx;
ALTER TABLE message_deliveries DROP COLUMN frame_id;
