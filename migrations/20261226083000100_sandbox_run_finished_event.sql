-- filename: 20261226083000100_sandbox_run_finished_event.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261210083328 amendment 2: a hosted run on a browser or desktop session
-- publishes sandbox.run.finished when it ends. Never the goal, the answer or
-- the error's text: the receiver reads the run.
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_run_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state NOT IN ('succeeded', 'failed', 'cancelled')
       OR OLD.state IN ('succeeded', 'failed', 'cancelled') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.run.finished', jsonb_build_object(
        'sandbox_id', NEW.session_id,
        'run_id', NEW.id,
        'state', NEW.state,
        'error_code', NEW.error_code,
        'steps', NEW.steps,
        'result_url', '/v1/sandboxes/' || NEW.session_id::text || '/runs/' || NEW.id::text,
        'labels', (SELECT s.labels FROM sandbox_sessions s WHERE s.id = NEW.session_id)));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_desktop_runs_platform_events
AFTER UPDATE OF state ON sandbox_desktop_runs
FOR EACH ROW EXECUTE FUNCTION publish_sandbox_run_events();

-- Account receivers may name it. The CHECK is added NOT VALID; the next
-- migration validates it. The marker makes replay a no-op.
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('sandbox.run.finished' IN definition) = 0 THEN
        widened := replace(definition, '''sandbox.recording.finished''::text',
            '''sandbox.recording.finished''::text, ''sandbox.run.finished''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;
END;
$do$;
-- +goose StatementEnd

-- +goose Down
-- Keep the receivers' filters and queued deliveries.
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_desktop_runs_platform_events ON sandbox_desktop_runs;
DROP FUNCTION IF EXISTS publish_sandbox_run_events();
