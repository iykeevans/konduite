-- +goose Up
-- created_by, proposed_by, resolved_by and actor_id have no foreign key,
-- like the user ids in 00001.

CREATE TABLE decisions (
    id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id         uuid NOT NULL REFERENCES workspaces (id) ON DELETE CASCADE,
    project_id           uuid NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    title                text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    description          text NOT NULL DEFAULT '' CHECK (length(description) <= 4000),
    status               text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'accepted', 'rejected', 'withdrawn')),
    outcome              text NOT NULL DEFAULT '' CHECK (length(outcome) <= 2000),
    accepted_proposal_id uuid,
    created_by           uuid NOT NULL,
    resolved_by          uuid,
    resolved_at          timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'open') = (resolved_at IS NULL AND resolved_by IS NULL)),
    CHECK ((status = 'accepted') = (accepted_proposal_id IS NOT NULL))
);
CREATE INDEX decisions_project_created_idx ON decisions (project_id, created_at DESC, id DESC);

CREATE TABLE decision_proposals (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    decision_id uuid NOT NULL REFERENCES decisions (id) ON DELETE CASCADE,
    title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
    body        text NOT NULL DEFAULT '' CHECK (length(body) <= 4000),
    proposed_by uuid NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    UNIQUE (id, decision_id)
);
CREATE INDEX decision_proposals_decision_idx ON decision_proposals (decision_id, created_at, id);

-- The composite key stops a decision from accepting another decision's proposal.
ALTER TABLE decisions
    ADD CONSTRAINT decisions_accepted_proposal_fkey
    FOREIGN KEY (accepted_proposal_id, id) REFERENCES decision_proposals (id, decision_id);

-- Append-only. seq orders entries within a decision.
CREATE TABLE decision_history (
    seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    decision_id uuid NOT NULL REFERENCES decisions (id) ON DELETE CASCADE,
    action      text NOT NULL CHECK (action IN ('created', 'proposal_added', 'accepted', 'rejected', 'withdrawn')),
    actor_type  text NOT NULL,
    actor_id    uuid NOT NULL,
    details     jsonb NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX decision_history_decision_idx ON decision_history (decision_id, seq);

-- +goose Down
DROP TABLE decision_history;
ALTER TABLE decisions DROP CONSTRAINT decisions_accepted_proposal_fkey;
DROP TABLE decision_proposals;
DROP TABLE decisions;
