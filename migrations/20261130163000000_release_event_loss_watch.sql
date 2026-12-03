-- migration-compat: expand
-- filename: 20261130163000000_release_event_loss_watch.sql

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE TABLE release_event_loss_watches (
    window_id uuid PRIMARY KEY REFERENCES release_event_windows(id) ON DELETE CASCADE,
    deadline_at timestamptz NOT NULL,
    min_events integer NOT NULL CHECK (min_events > 0),
    max_event_loss integer NOT NULL CHECK (max_event_loss >= 0),
    baseline jsonb CHECK (baseline IS NULL OR jsonb_typeof(baseline) = 'array'),
    progress jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(progress) = 'object'),
    cursor_at timestamptz NOT NULL,
    cursor_id bigint NOT NULL DEFAULT 0 CHECK (cursor_id >= 0),
    next_check_at timestamptz NOT NULL,
    finished_at timestamptz
);
CREATE INDEX release_event_loss_watches_due_idx ON release_event_loss_watches (next_check_at, window_id)
WHERE finished_at IS NULL;

-- The subscription cutover trigger inserts the window after applying the
-- active subscriptions, while it still holds the event acceptance fence.
CREATE FUNCTION start_release_event_loss_watch() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE policy jsonb;
DECLARE predecessor jsonb;
BEGIN
    SELECT release_config->'event_loss_watch' INTO policy FROM deployment_event_subscription_intents
    WHERE deployment_id = NEW.deployment_id;
    IF jsonb_typeof(policy) IS DISTINCT FROM 'object' OR EXISTS (
        SELECT 1 FROM release_event_windows WHERE deployment_id = NEW.deployment_id AND id <> NEW.id
    ) THEN
        RETURN NULL;
    END IF;
    SELECT release_config->'subscriptions' INTO predecessor FROM deployment_event_subscription_intents
    WHERE deployment_id = NEW.previous_deployment_id AND app_id = NEW.app_id;
    IF jsonb_typeof(predecessor) IS DISTINCT FROM 'array' THEN
        predecessor := NULL;
    END IF;
    INSERT INTO release_event_loss_watches(window_id, deadline_at, min_events, max_event_loss, baseline, cursor_at, next_check_at)
    VALUES (NEW.id, NEW.opened_at + make_interval(secs => coalesce(nullif((policy->>'window_seconds')::integer, 0), 1800)),
            (policy->>'min_events')::integer, (policy->>'max_event_loss')::integer, predecessor, NEW.opened_at, NEW.opened_at);
    RETURN NULL;
END;
$$;
CREATE TRIGGER start_release_event_loss_watch AFTER INSERT ON release_event_windows
    FOR EACH ROW EXECUTE FUNCTION start_release_event_loss_watch();

DO $$
DECLARE previous_check text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT previous_check FROM pg_constraint
    WHERE conrelid = 'app_webhook_event_outbox'::regclass AND conname = 'app_webhook_event_outbox_event_chk';
    ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT app_webhook_event_outbox_event_chk;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_event_chk CHECK ((%s) OR event = %L)',
        regexp_replace(previous_check, '^CHECK \((.*)\)$', '\1'), 'deployment.event_loss_detected');
END;
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
DROP TRIGGER start_release_event_loss_watch ON release_event_windows;
DROP FUNCTION start_release_event_loss_watch();
DROP TABLE release_event_loss_watches;
DELETE FROM app_webhook_event_outbox WHERE event = 'deployment.event_loss_detected';
DO $$
DECLARE widened_check text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT widened_check FROM pg_constraint
    WHERE conrelid = 'app_webhook_event_outbox'::regclass AND conname = 'app_webhook_event_outbox_event_chk';
    ALTER TABLE app_webhook_event_outbox DROP CONSTRAINT app_webhook_event_outbox_event_chk;
    EXECUTE format(
        'ALTER TABLE app_webhook_event_outbox ADD CONSTRAINT app_webhook_event_outbox_event_chk CHECK ((%s) AND event <> %L)',
        regexp_replace(widened_check, '^CHECK \((.*)\)$', '\1'), 'deployment.event_loss_detected');
END;
$$;
-- +goose StatementEnd
