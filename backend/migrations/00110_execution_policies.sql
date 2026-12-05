-- +goose Up
-- The workspace's execution approval mode (ADR-009). A workspace without a row
-- is required: the gate stays on until someone opts out.
CREATE TABLE execution_policies (
    workspace_id uuid PRIMARY KEY REFERENCES workspaces (id) ON DELETE CASCADE,
    mode         text NOT NULL CHECK (mode IN ('required', 'auto')),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE execution_policies;
