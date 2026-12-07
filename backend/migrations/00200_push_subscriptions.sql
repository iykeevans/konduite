-- +goose Up
-- One row per browser that asked for web push. The endpoint is a capability
-- URL: anyone holding it and the keys can push to that browser, so it is never
-- logged. user_id has no foreign key (users live in Supabase Auth).
CREATE TABLE push_subscriptions (
    id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    uuid NOT NULL,
    endpoint   text NOT NULL CHECK (length(endpoint) BETWEEN 1 AND 2048),
    p256dh     text NOT NULL CHECK (length(p256dh) BETWEEN 1 AND 255),
    auth       text NOT NULL CHECK (length(auth) BETWEEN 1 AND 255),
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT push_subscriptions_endpoint_key UNIQUE (endpoint)
);
CREATE INDEX push_subscriptions_user_idx ON push_subscriptions (user_id);

-- +goose Down
DROP TABLE push_subscriptions;
