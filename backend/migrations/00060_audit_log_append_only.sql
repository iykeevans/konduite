-- +goose Up
-- Rows are never edited or removed. The one allowed change is ON DELETE SET NULL
-- clearing workspace_id when a workspace is deleted.

-- +goose StatementBegin
CREATE FUNCTION audit_logs_append_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE'
       AND NEW.workspace_id IS NULL
       AND (NEW.id, NEW.actor_type, NEW.actor_id, NEW.action, NEW.resource_type, NEW.resource_id, NEW.metadata, NEW.created_at)
           IS NOT DISTINCT FROM
           (OLD.id, OLD.actor_type, OLD.actor_id, OLD.action, OLD.resource_type, OLD.resource_id, OLD.metadata, OLD.created_at)
    THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'audit_logs is append-only' USING ERRCODE = 'restrict_violation';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_logs_append_only
BEFORE UPDATE OR DELETE ON audit_logs
FOR EACH ROW EXECUTE FUNCTION audit_logs_append_only();

DROP INDEX audit_logs_workspace_created_idx;
CREATE INDEX audit_logs_workspace_created_idx ON audit_logs (workspace_id, created_at DESC, id DESC);
CREATE INDEX audit_logs_workspace_action_idx ON audit_logs (workspace_id, action);

-- +goose Down
DROP INDEX audit_logs_workspace_action_idx;
DROP INDEX audit_logs_workspace_created_idx;
CREATE INDEX audit_logs_workspace_created_idx ON audit_logs (workspace_id, created_at DESC);
DROP TRIGGER audit_logs_append_only ON audit_logs;
DROP FUNCTION audit_logs_append_only();
