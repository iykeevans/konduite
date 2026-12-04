-- name: InsertDecision :one
INSERT INTO decisions (workspace_id, project_id, title, description, created_by)
SELECT p.workspace_id, p.id, @title, @description, @created_by
FROM projects p
WHERE p.id = @project_id
RETURNING *;

-- name: GetDecision :one
SELECT * FROM decisions WHERE id = $1;

-- name: LockDecision :one
SELECT * FROM decisions WHERE id = $1 FOR UPDATE;

-- name: ListDecisions :many
SELECT *
FROM decisions
WHERE project_id = @project_id
  AND (@status::text = '' OR status = @status::text)
  AND (
    sqlc.narg(after_created_at)::timestamptz IS NULL
    OR (created_at, id) < (sqlc.narg(after_created_at)::timestamptz, sqlc.narg(after_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: InsertDecisionProposal :one
INSERT INTO decision_proposals (decision_id, title, body, proposed_by)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: ListDecisionProposals :many
SELECT * FROM decision_proposals WHERE decision_id = $1 ORDER BY created_at, id;

-- name: ResolveDecision :one
UPDATE decisions
SET status = @status, outcome = @outcome, accepted_proposal_id = @accepted_proposal_id,
    resolved_by = @resolved_by, resolved_at = now(), updated_at = now()
WHERE id = @id
RETURNING *;

-- name: InsertDecisionHistory :exec
INSERT INTO decision_history (decision_id, action, actor_type, actor_id, details)
VALUES ($1, $2, $3, $4, $5);

-- name: ListDecisionHistory :many
SELECT * FROM decision_history WHERE decision_id = $1 ORDER BY seq;
