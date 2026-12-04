-- +goose Up
-- Set when the agent sends a message; null until it first does.
ALTER TABLE agents ADD COLUMN last_active_at timestamptz;

-- +goose Down
ALTER TABLE agents DROP COLUMN last_active_at;
