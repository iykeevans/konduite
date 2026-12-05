-- +goose Up
-- Health of one installed integration, kept beside it so the integration row
-- stays the install record. Status is derived from these columns (see
-- integrations.Health), never stored. last_error_code is a fixed code the
-- server chose, never provider text. The row is created on install and
-- cascades away with the integration.
CREATE TABLE integration_health (
    integration_id  uuid PRIMARY KEY REFERENCES integrations (id) ON DELETE CASCADE,
    revoked_at      timestamptz,
    last_event_at   timestamptz,
    last_error_at   timestamptz,
    last_error_code text CHECK (last_error_code IS NULL OR last_error_code ~ '^[a-z_]{1,32}$'),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((last_error_at IS NULL) = (last_error_code IS NULL))
);

-- Backfill a clean row for installs that already exist.
INSERT INTO integration_health (integration_id)
SELECT id FROM integrations;

-- +goose Down
DROP TABLE integration_health;
