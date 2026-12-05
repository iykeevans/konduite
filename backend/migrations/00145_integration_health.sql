-- +goose Up
-- Slack reports a revoked or invalid bot token on API calls. The integration
-- then stops calling Slack until it is reinstalled, so it is marked revoked
-- rather than deleted: the mappings and the audit trail stay. The default
-- keeps every existing row healthy. degraded is added with health monitoring.
ALTER TABLE integrations
    ADD COLUMN health text NOT NULL DEFAULT 'healthy',
    ADD CONSTRAINT integrations_health_check CHECK (health IN ('healthy', 'revoked'));

-- +goose Down
ALTER TABLE integrations
    DROP CONSTRAINT integrations_health_check,
    DROP COLUMN health;
