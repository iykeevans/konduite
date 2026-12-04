-- +goose Up
-- created_by has no foreign key, like the user ids in 00001.
-- workspace_id duplicates projects.workspace_id so events and audit rows need
-- no join; the repository sets it from the project.
-- A conversation may be deleted without losing the task, so that link is
-- cleared rather than cascaded.
CREATE TABLE tasks (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    project_id      uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    conversation_id uuid REFERENCES conversations (id) ON DELETE SET NULL,
    title           text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description     text NOT NULL DEFAULT '' CHECK (length(description) <= 5000),
    status          text NOT NULL DEFAULT 'todo' CHECK (status IN ('todo', 'in_progress', 'done', 'cancelled')),
    created_by      uuid NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tasks_project_created_idx ON tasks (project_id, created_at, id);
CREATE INDEX tasks_conversation_id_idx ON tasks (conversation_id) WHERE conversation_id IS NOT NULL;

-- +goose Down
DROP TABLE tasks;
