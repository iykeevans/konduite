-- +goose Up
-- Claims and stored responses for requests sent with an Idempotency-Key.
-- principal_id is a plain uuid (no FK), like every user id column. claim_id
-- identifies one claim so a handler that outlives its expired claim cannot
-- overwrite the next owner's row.
CREATE TABLE idempotency_keys (
    principal_id          uuid        NOT NULL,
    key                   text        NOT NULL CHECK (char_length(key) BETWEEN 1 AND 255),
    claim_id              uuid        NOT NULL,
    method                text        NOT NULL,
    route                 text        NOT NULL,
    request_hash          bytea       NOT NULL,
    state                 text        NOT NULL CHECK (state IN ('in_progress', 'done')),
    response_status       integer,
    response_content_type text,
    response_body         bytea       CHECK (response_body IS NULL OR octet_length(response_body) <= 65536),
    created_at            timestamptz NOT NULL DEFAULT now(),
    expires_at            timestamptz NOT NULL,
    PRIMARY KEY (principal_id, key),
    CHECK ((state = 'done') = (response_status IS NOT NULL))
);

CREATE INDEX idempotency_keys_expires_at_idx ON idempotency_keys (expires_at);

-- +goose Down
DROP TABLE idempotency_keys;
