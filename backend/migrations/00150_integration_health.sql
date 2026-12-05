-- +goose Up
-- Builds on 00145: integrations.health stays the stored status and gains
-- degraded. The facts behind it sit beside it. last_error_code is a fixed
-- code the server chose, never provider text.
ALTER TABLE integrations
    ADD COLUMN revoked_at      timestamptz,
    ADD COLUMN last_event_at   timestamptz,
    ADD COLUMN last_error_at   timestamptz,
    ADD COLUMN last_error_code text CHECK (last_error_code IS NULL OR last_error_code ~ '^[a-z_]{1,32}$');

UPDATE integrations SET revoked_at = updated_at WHERE health = 'revoked';

ALTER TABLE integrations
    DROP CONSTRAINT integrations_health_check,
    ADD CONSTRAINT integrations_health_check CHECK (health IN ('healthy', 'degraded', 'revoked')),
    ADD CONSTRAINT integrations_revoked_at_check CHECK ((health = 'revoked') = (revoked_at IS NOT NULL)),
    ADD CONSTRAINT integrations_last_error_check CHECK ((last_error_at IS NULL) = (last_error_code IS NULL));

-- +goose Down
UPDATE integrations SET health = 'healthy' WHERE health = 'degraded';
ALTER TABLE integrations
    DROP CONSTRAINT integrations_last_error_check,
    DROP CONSTRAINT integrations_revoked_at_check,
    DROP CONSTRAINT integrations_health_check,
    ADD CONSTRAINT integrations_health_check CHECK (health IN ('healthy', 'revoked')),
    DROP COLUMN last_error_code,
    DROP COLUMN last_error_at,
    DROP COLUMN last_event_at,
    DROP COLUMN revoked_at;
