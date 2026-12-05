-- +goose Up
-- A request for an owner's approval of a named action on a project (COL-005).
-- The kind is checked against the Go registry, not here, so a new kind needs
-- no migration. payload describes the action as structured fields: the size
-- limits are enforced here so a bad write fails even outside the service.
-- It never grants approval. requested_by and decided_by have no foreign key,
-- like the other user and agent ids.
CREATE TABLE approval_requests (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id      uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    project_id        uuid NOT NULL,
    kind              text NOT NULL CHECK (length(kind) BETWEEN 1 AND 64),
    status            text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied', 'cancelled', 'expired')),
    payload           jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (jsonb_typeof(payload) = 'object' AND octet_length(payload::text) <= 2048),
    requested_by_type text NOT NULL CHECK (requested_by_type IN ('user', 'agent')),
    requested_by_id   uuid NOT NULL,
    decided_by        uuid,
    decided_at        timestamptz,
    expires_at        timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT approval_requests_project_fkey FOREIGN KEY (project_id, workspace_id) REFERENCES projects (id, workspace_id) ON DELETE CASCADE,
    CONSTRAINT approval_requests_decided_check CHECK ((status IN ('pending')) = (decided_at IS NULL))
);
CREATE INDEX approval_requests_project_created_idx ON approval_requests (project_id, created_at DESC, id DESC);
CREATE INDEX approval_requests_pending_idx ON approval_requests (workspace_id, expires_at) WHERE status = 'pending';

-- +goose Down
DROP TABLE approval_requests;
