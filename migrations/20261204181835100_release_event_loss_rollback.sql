-- migration-compat: expand
-- filename: 20261204181835100_release_event_loss_rollback.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

ALTER TABLE release_event_loss_watches
    ADD COLUMN rollback_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN rollback_due_at timestamptz,
    ADD COLUMN rollback_operation_id uuid,
    ADD COLUMN rollback_blocked_at timestamptz,
    ADD COLUMN rollback_blocked_code text NOT NULL DEFAULT '',
    ADD CONSTRAINT release_event_loss_rollback_state_check CHECK (
        (rollback_blocked_at IS NULL) = (rollback_blocked_code = '') AND
        (rollback_operation_id IS NULL OR
            (rollback_operation_id = window_id AND rollback_due_at IS NOT NULL AND rollback_blocked_at IS NULL)) AND
        (rollback_enabled OR (rollback_due_at IS NULL AND rollback_blocked_at IS NULL)) AND
        octet_length(rollback_blocked_code) <= 128
    );

CREATE INDEX release_event_loss_rollbacks_due_idx
    ON release_event_loss_watches(rollback_due_at, window_id)
    WHERE rollback_due_at IS NOT NULL AND rollback_operation_id IS NULL AND rollback_blocked_at IS NULL;

-- Capture consent at cutover. Orders created with earlier schedulers still read
-- the same checked rollback receipt and readiness handoff.
CREATE FUNCTION capture_release_event_loss_rollback_policy() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    SELECT coalesce(i.release_config#>>'{event_loss_watch,on_breach}' = 'rollback', false)
    INTO NEW.rollback_enabled
    FROM release_event_windows w JOIN deployment_event_subscription_intents i ON i.deployment_id = w.deployment_id
    WHERE w.id = NEW.window_id;
    NEW.rollback_enabled := coalesce(NEW.rollback_enabled, false);
    RETURN NEW;
END;
$$;
CREATE TRIGGER capture_release_event_loss_rollback_policy BEFORE INSERT ON release_event_loss_watches
    FOR EACH ROW EXECUTE FUNCTION capture_release_event_loss_rollback_policy();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER capture_release_event_loss_rollback_policy ON release_event_loss_watches;
DROP FUNCTION capture_release_event_loss_rollback_policy();
DROP INDEX release_event_loss_rollbacks_due_idx;
ALTER TABLE release_event_loss_watches
    DROP CONSTRAINT release_event_loss_rollback_state_check,
    DROP COLUMN rollback_enabled,
    DROP COLUMN rollback_due_at,
    DROP COLUMN rollback_operation_id,
    DROP COLUMN rollback_blocked_at,
    DROP COLUMN rollback_blocked_code;
-- +goose StatementEnd
