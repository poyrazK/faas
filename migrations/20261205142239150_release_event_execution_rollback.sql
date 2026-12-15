-- migration-compat: expand
-- filename: 20261205142239150_release_event_execution_rollback.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

-- Replay-safe: a re-run re-adds the constraint.
ALTER TABLE release_event_execution_watches DROP CONSTRAINT IF EXISTS release_event_execution_rollback_state_check;
ALTER TABLE release_event_execution_watches
    ADD COLUMN IF NOT EXISTS max_terminal_failed_events integer CHECK (max_terminal_failed_events >= 0),
    ADD COLUMN IF NOT EXISTS rollback_due_at timestamptz,
    ADD COLUMN IF NOT EXISTS rollback_blocked_at timestamptz,
    ADD COLUMN IF NOT EXISTS rollback_blocked_code text NOT NULL DEFAULT '',
    ADD CONSTRAINT release_event_execution_rollback_state_check CHECK (
        (rollback_blocked_at IS NULL) = (rollback_blocked_code = '') AND
        (max_terminal_failed_events IS NOT NULL OR (rollback_due_at IS NULL AND rollback_blocked_at IS NULL)) AND
        octet_length(rollback_blocked_code) <= 128
    );

CREATE INDEX IF NOT EXISTS release_event_execution_rollbacks_due_idx
    ON release_event_execution_watches(rollback_due_at, window_id)
    WHERE rollback_due_at IS NOT NULL AND rollback_blocked_at IS NULL;

-- Freeze consent with the watch when the production release window opens.
CREATE OR REPLACE FUNCTION capture_release_event_execution_rollback_policy() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    SELECT (i.release_config#>>'{event_execution_watch,max_terminal_failed_events}')::integer
    INTO NEW.max_terminal_failed_events
    FROM release_event_windows w JOIN deployment_event_subscription_intents i ON i.deployment_id = w.deployment_id
    WHERE w.id = NEW.window_id AND i.release_config#>>'{event_execution_watch,on_breach}' = 'rollback';
    RETURN NEW;
END;
$$;
CREATE OR REPLACE TRIGGER capture_release_event_execution_rollback_policy BEFORE INSERT ON release_event_execution_watches
    FOR EACH ROW EXECUTE FUNCTION capture_release_event_execution_rollback_policy();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER capture_release_event_execution_rollback_policy ON release_event_execution_watches;
DROP FUNCTION capture_release_event_execution_rollback_policy();
DROP INDEX release_event_execution_rollbacks_due_idx;
ALTER TABLE release_event_execution_watches
    DROP CONSTRAINT release_event_execution_rollback_state_check,
    DROP COLUMN max_terminal_failed_events,
    DROP COLUMN rollback_due_at,
    DROP COLUMN rollback_blocked_at,
    DROP COLUMN rollback_blocked_code;
-- +goose StatementEnd
