-- +goose Up
-- untrusted is true for content a person, an agent or a runtime wrote (see
-- internal/trust). The default is true so a write that forgets to set it
-- fails closed.
ALTER TABLE messages ADD COLUMN untrusted boolean NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE messages DROP COLUMN untrusted;
