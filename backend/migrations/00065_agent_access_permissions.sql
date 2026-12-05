-- +goose Up
-- What an agent may do in a project. Existing grants become view-only. An
-- agent can never hold update, delete, members.manage or agents.manage, so
-- the CHECK allows only the two actions below.
ALTER TABLE agent_project_access
    ADD COLUMN permissions text[] NOT NULL DEFAULT '{project.view}',
    ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now(),
    ADD CONSTRAINT agent_project_access_permissions_check CHECK (
        cardinality(permissions) > 0
        AND permissions <@ ARRAY['project.view', 'project.contribute']::text[]
    );

-- +goose Down
ALTER TABLE agent_project_access
    DROP CONSTRAINT agent_project_access_permissions_check,
    DROP COLUMN updated_at,
    DROP COLUMN permissions;
