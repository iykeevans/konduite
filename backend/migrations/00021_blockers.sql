-- +goose Up
-- raised_by_id and resolved_by_id have no foreign key: they point at a user or
-- an agent depending on the type column, like conversation_participants.
--
-- The composite FK keeps a blocker in its project's workspace even if a
-- handler gets the pairing wrong. conversation_id is optional; the repository
-- checks that the conversation belongs to the same project.
CREATE TABLE blockers (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     uuid NOT NULL,
    project_id       uuid NOT NULL,
    conversation_id  uuid REFERENCES conversations (id) ON DELETE SET NULL,
    title            text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description      text NOT NULL DEFAULT '' CHECK (length(description) <= 10000),
    status           text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'resolved')),
    raised_by_type   text NOT NULL CHECK (raised_by_type IN ('user', 'agent')),
    raised_by_id     uuid NOT NULL,
    resolution       text NOT NULL DEFAULT '' CHECK (length(resolution) <= 10000),
    resolved_by_type text CHECK (resolved_by_type IN ('user', 'agent')),
    resolved_by_id   uuid,
    resolved_at      timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT blockers_project_fkey FOREIGN KEY (project_id, workspace_id)
        REFERENCES projects (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT blockers_resolved_check CHECK (
        (status = 'open' AND resolved_at IS NULL AND resolved_by_id IS NULL AND resolved_by_type IS NULL)
        OR (status = 'resolved' AND resolved_at IS NOT NULL AND resolved_by_id IS NOT NULL AND resolved_by_type IS NOT NULL)
    )
);
CREATE INDEX blockers_project_created_idx ON blockers (project_id, created_at DESC, id DESC);
CREATE INDEX blockers_conversation_idx ON blockers (conversation_id) WHERE conversation_id IS NOT NULL;

-- +goose Down
DROP TABLE blockers;
