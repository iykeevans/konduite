-- name: ClaimIdempotencyKey :one
-- Returns a row only when the caller now owns the key: it was free or its
-- previous claim had expired.
INSERT INTO idempotency_keys (principal_id, key, claim_id, method, route, request_hash, state, expires_at)
VALUES (@principal_id, @key, @claim_id, @method, @route, @request_hash, 'in_progress', @expires_at)
ON CONFLICT (principal_id, key) DO UPDATE SET
    claim_id = EXCLUDED.claim_id,
    method = EXCLUDED.method,
    route = EXCLUDED.route,
    request_hash = EXCLUDED.request_hash,
    state = 'in_progress',
    response_status = NULL,
    response_content_type = NULL,
    response_body = NULL,
    created_at = now(),
    expires_at = EXCLUDED.expires_at
WHERE idempotency_keys.expires_at <= @now
RETURNING claim_id;

-- name: GetIdempotencyKey :one
SELECT route, request_hash, state, response_status, response_content_type, response_body
FROM idempotency_keys
WHERE principal_id = $1 AND key = $2;

-- name: CompleteIdempotencyKey :execrows
UPDATE idempotency_keys
SET state = 'done', response_status = @status, response_content_type = @content_type, response_body = @body
WHERE principal_id = @principal_id AND key = @key AND claim_id = @claim_id;

-- name: ReleaseIdempotencyKey :exec
DELETE FROM idempotency_keys
WHERE principal_id = $1 AND key = $2 AND claim_id = $3;

-- name: DeleteExpiredIdempotencyKeys :execrows
DELETE FROM idempotency_keys WHERE expires_at <= $1;
