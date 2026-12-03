-- migration-compat: expand
-- filename: 20261201120000000_release_event_execution_watch.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE release_event_execution_watches (
    window_id uuid PRIMARY KEY REFERENCES release_event_windows(id) ON DELETE CASCADE,
    deadline_at timestamptz NOT NULL,
    min_events integer NOT NULL CHECK (min_events > 0),
    max_failed_events integer NOT NULL CHECK (max_failed_events >= 0),
    progress jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(progress) = 'object'),
    next_check_at timestamptz NOT NULL,
    finished_at timestamptz
);
CREATE INDEX release_event_execution_watches_due_idx ON release_event_execution_watches (next_check_at, window_id) WHERE finished_at IS NULL;

ALTER TABLE event_execution_roots ADD COLUMN release_event_watch_id uuid;
CREATE INDEX event_execution_roots_release_watch_idx ON event_execution_roots (release_event_watch_id, accepted_at, root_invocation_id)
    WHERE release_event_watch_id IS NOT NULL;

ALTER TABLE invocation_attempt_history ADD COLUMN answered_by_deployment_id uuid;

CREATE FUNCTION start_release_event_execution_watch() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE policy jsonb;
BEGIN
    SELECT release_config->'event_execution_watch' INTO policy
    FROM deployment_event_subscription_intents WHERE deployment_id = NEW.deployment_id;
    IF jsonb_typeof(policy) IS DISTINCT FROM 'object' OR EXISTS (
        SELECT 1 FROM release_event_windows WHERE deployment_id = NEW.deployment_id AND id <> NEW.id
    ) THEN
        RETURN NULL;
    END IF;
    INSERT INTO release_event_execution_watches(window_id, deadline_at, min_events, max_failed_events, next_check_at)
    VALUES (NEW.id, NEW.opened_at + make_interval(secs => coalesce(nullif((policy->>'window_seconds')::integer, 0), 1800)),
            (policy->>'min_events')::integer, (policy->>'max_failed_events')::integer, NEW.opened_at);
    RETURN NULL;
END;
$$;
CREATE TRIGGER start_release_event_execution_watch AFTER INSERT ON release_event_windows
    FOR EACH ROW EXECUTE FUNCTION start_release_event_execution_watch();

DO $$
DECLARE previous_check text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT previous_check FROM pg_constraint
    WHERE conrelid = 'app_webhook_event_outbox'::regclass AND conname = 'app_webhook_event_outbox_event_chk';
    ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT app_webhook_event_outbox_event_chk;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_event_chk CHECK ((%s) OR event = %L)',
        regexp_replace(previous_check, '^CHECK \((.*)\)$', '\1'), 'deployment.event_execution_failed');
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER start_release_event_execution_watch ON release_event_windows;
DROP FUNCTION start_release_event_execution_watch();
DROP INDEX event_execution_roots_release_watch_idx;
ALTER TABLE event_execution_roots DROP COLUMN release_event_watch_id;
ALTER TABLE invocation_attempt_history DROP COLUMN answered_by_deployment_id;
DROP TABLE release_event_execution_watches;
DELETE FROM app_webhook_event_outbox WHERE event = 'deployment.event_execution_failed';
DO $$
DECLARE widened_check text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT widened_check FROM pg_constraint
    WHERE conrelid = 'app_webhook_event_outbox'::regclass AND conname = 'app_webhook_event_outbox_event_chk';
    ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT app_webhook_event_outbox_event_chk;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_event_chk CHECK ((%s) AND event <> %L)',
        regexp_replace(widened_check, '^CHECK \((.*)\)$', '\1'), 'deployment.event_execution_failed');
END;
$$;
-- +goose StatementEnd
