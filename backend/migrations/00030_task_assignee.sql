-- +goose Up
-- assignee_id points at a user (Supabase Auth, no foreign key like created_by)
-- or at an agent, so it cannot be a foreign key either; the repository checks
-- the assignee can work on the project when it is set.
ALTER TABLE tasks
    ADD COLUMN assignee_type text CHECK (assignee_type IN ('user', 'agent')),
    ADD COLUMN assignee_id   uuid,
    ADD CONSTRAINT tasks_assignee_both_or_neither CHECK ((assignee_type IS NULL) = (assignee_id IS NULL));
CREATE INDEX tasks_assignee_idx ON tasks (assignee_type, assignee_id) WHERE assignee_id IS NOT NULL;

-- +goose Down
DROP INDEX tasks_assignee_idx;
ALTER TABLE tasks
    DROP CONSTRAINT tasks_assignee_both_or_neither,
    DROP COLUMN assignee_id,
    DROP COLUMN assignee_type;
