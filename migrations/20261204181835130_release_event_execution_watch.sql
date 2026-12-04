-- migration-compat: expand
-- filename: 20261204181835130_release_event_execution_watch.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE IF NOT EXISTS release_event_execution_watches (
    window_id uuid PRIMARY KEY REFERENCES release_event_windows(id) ON DELETE CASCADE,
    deadline_at timestamptz NOT NULL,
    min_events integer NOT NULL CHECK (min_events > 0),
    max_failed_events integer NOT NULL CHECK (max_failed_events >= 0),
    progress jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(progress) = 'object'),
    next_check_at timestamptz NOT NULL,
    finished_at timestamptz
);
CREATE INDEX IF NOT EXISTS release_event_execution_watches_due_idx ON release_event_execution_watches (next_check_at, window_id) WHERE finished_at IS NULL;

ALTER TABLE event_execution_roots ADD COLUMN IF NOT EXISTS release_event_watch_id uuid;

ALTER TABLE invocation_attempt_history ADD COLUMN IF NOT EXISTS answered_by_deployment_id uuid;

CREATE OR REPLACE FUNCTION start_release_event_execution_watch() RETURNS trigger LANGUAGE plpgsql AS $$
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
CREATE OR REPLACE TRIGGER start_release_event_execution_watch AFTER INSERT ON release_event_windows
    FOR EACH ROW EXECUTE FUNCTION start_release_event_execution_watch();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER start_release_event_execution_watch ON release_event_windows;
DROP FUNCTION start_release_event_execution_watch();
ALTER TABLE event_execution_roots DROP COLUMN release_event_watch_id;
ALTER TABLE invocation_attempt_history DROP COLUMN answered_by_deployment_id;
DROP TABLE release_event_execution_watches;
-- +goose StatementEnd
