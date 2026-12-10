-- filename: 20261210174942100_sandbox_events.sql
-- migration-compat: expand

-- ADR-20261210083328: sandbox sessions, sandbox jobs, sandbox actions and
-- browser recordings publish gregale.sandboxes events in the transaction of
-- their state change, kept only when a subscription or workflow receives
-- them, and queue one account webhook delivery per account receiver whose
-- filter names the type. Data is IDs, short facts and the session's labels:
-- never outcome or failure messages, logs, commands, or an action's input or
-- output.
--
-- No transaction: each statement commits on its own, so no step holds locks
-- on more than one existing table (migration-lint lock-fanout). Every step
-- is re-runnable. 20261210174942200 validates the widened receiver CHECK.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains', 'gregale.sandboxes') $$;
-- +goose StatementEnd

-- publish_sandbox_event publishes one gregale.sandboxes event (the envelope
-- of publish_platform_event, which it cannot call because the event's id is
-- also the deliveries' source_event_id) and queues one delivery for each
-- enabled account receiver whose filter names the type (ADR-224 dispatcher).
-- Null fields of data are dropped; an empty labels object is dropped too.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_event(p_account uuid, p_type text, p_data jsonb) RETURNS void
    LANGUAGE plpgsql
    AS $$
DECLARE
    event_id uuid := gen_random_uuid();
    payload jsonb := jsonb_strip_nulls(p_data);
BEGIN
    IF payload->'labels' = '{}'::jsonb THEN
        payload := payload - 'labels';
    END IF;
    INSERT INTO events (actor, kind, subject, data, at)
    VALUES ('platform', 'event.published', p_account,
            jsonb_build_object(
                'specversion', '1.0',
                'id', event_id::text,
                'source', 'gregale.sandboxes',
                'type', p_type,
                'time', now(),
                'datacontenttype', 'application/json',
                'accountid', p_account::text)
            || jsonb_build_object('data', payload),
            now());
    INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
    SELECT w.id, NULL, w.account_id, p_type, payload, event_id
      FROM app_webhooks w
     WHERE w.account_id = p_account AND w.scope = 'account' AND w.enabled
       AND p_type = ANY(w.event_filter)
    ON CONFLICT DO NOTHING;
END;
$$;
-- +goose StatementEnd

-- Sessions: first ready, paused, resumed and ended. frozen and the thaw back
-- to ready are idle bookkeeping between calls and publish nothing.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_session_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    typ text;
    base jsonb;
BEGIN
    IF NEW.state IS NOT DISTINCT FROM OLD.state THEN
        RETURN NULL;
    END IF;
    IF NEW.state = 'ready' AND OLD.state IN ('queued', 'starting') THEN
        typ := 'sandbox.ready';
    ELSIF NEW.state = 'ready' AND OLD.state IN ('paused', 'resuming') THEN
        typ := 'sandbox.resumed';
    ELSIF NEW.state = 'paused' AND OLD.state <> 'resuming' THEN
        -- A resume whose lease ran out goes back to paused
        -- (ReturnExpiredResumingSandboxSessions): still the same pause.
        typ := 'sandbox.paused';
    ELSIF NEW.state IN ('closed', 'expired', 'failed') AND OLD.state NOT IN ('closed', 'expired', 'failed') THEN
        typ := 'sandbox.ended';
    ELSE
        RETURN NULL;
    END IF;
    base := jsonb_build_object('sandbox_id', NEW.id, 'labels', NEW.labels);
    IF typ = 'sandbox.ended' THEN
        base := base || jsonb_build_object('state', NEW.state, 'outcome_code', NEW.outcome_code);
    ELSE
        base := base || jsonb_build_object('kind', NEW.kind, 'preset', NEW.preset, 'forked_from', NEW.forked_from);
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, typ, base);
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_sessions_platform_events
AFTER UPDATE OF state ON sandbox_sessions
FOR EACH ROW EXECUTE FUNCTION publish_sandbox_session_events();

-- Jobs: a terminal state. The exit code, signal and failure code come from
-- the worker's last checkpoint; the failure message never does.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_job_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state IS NOT DISTINCT FROM OLD.state
       OR NEW.state NOT IN ('succeeded', 'failed', 'cancelled')
       OR OLD.state IN ('succeeded', 'failed', 'cancelled') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.job.finished', jsonb_build_object(
        'sandbox_id', NEW.sandbox_id,
        'job_id', NEW.id,
        'state', NEW.state,
        'exit_code', CASE WHEN jsonb_typeof(NEW.progress->'exit_code') = 'number' THEN NEW.progress->'exit_code' END,
        'signal', CASE WHEN jsonb_typeof(NEW.progress->'signal') = 'number' THEN NEW.progress->'signal' END,
        'failure_code', NULLIF(NEW.progress->'failure'->>'code', ''),
        'failure_phase', NULLIF(NEW.progress->'failure'->>'phase', ''),
        'labels', (SELECT s.labels FROM sandbox_sessions s WHERE s.id = NEW.sandbox_id)));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_jobs_platform_events
AFTER UPDATE OF state ON sandbox_jobs
FOR EACH ROW EXECUTE FUNCTION publish_sandbox_job_events();

-- Actions: done after running. Never the action's input or output.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_action_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    -- An action ended while still pending (EndOpenSandboxActions, as its
    -- session ends or is claimed again) never ran: nothing finished.
    IF NEW.state <> 'done' OR OLD.state IN ('done', 'pending') THEN
        RETURN NULL;
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.action.finished', jsonb_build_object(
        'sandbox_id', NEW.session_id,
        'action_id', NEW.id,
        'kind', NEW.kind,
        'exit_code', NEW.exit_code,
        'labels', (SELECT s.labels FROM sandbox_sessions s WHERE s.id = NEW.session_id)));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_actions_platform_events
AFTER UPDATE OF state ON sandbox_actions
FOR EACH ROW EXECUTE FUNCTION publish_sandbox_action_events();

-- Browser recordings: finished.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION publish_sandbox_recording_events() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.state <> 'finished' OR OLD.state = 'finished' THEN
        RETURN NULL;
    END IF;
    PERFORM publish_sandbox_event(NEW.account_id, 'sandbox.recording.finished', jsonb_build_object(
        'sandbox_id', NEW.sandbox_id,
        'recording_id', NEW.id,
        'labels', (SELECT s.labels FROM sandbox_sessions s WHERE s.id = NEW.sandbox_id)));
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER sandbox_browser_recordings_platform_events
AFTER UPDATE OF state ON sandbox_browser_recordings
FOR EACH ROW EXECUTE FUNCTION publish_sandbox_recording_events();

-- Account receivers may name the seven sandbox types, and up to 24 events
-- (AccountWebhookEventFilterMax). Replacing the CHECK locks app_webhooks
-- briefly; it is added NOT VALID and 20261210174942200 validates it. The
-- marker makes replay a no-op.
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('sandbox.ended' IN definition) = 0 THEN
        widened := replace(definition, '''agent.approval.denied''::text',
            '''agent.approval.denied''::text, ''sandbox.ready''::text, ''sandbox.paused''::text, ''sandbox.resumed''::text, '
            || '''sandbox.ended''::text, ''sandbox.job.finished''::text, ''sandbox.action.finished''::text, '
            || '''sandbox.recording.finished''::text');
        widened := replace(widened, 'cardinality(event_filter) <= 12', 'cardinality(event_filter) <= 24');
        IF widened = definition OR position('cardinality(event_filter) <= 24' IN widened) = 0
           OR position('sandbox.recording.finished' IN widened) = 0 THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;
END;
$do$;
-- +goose StatementEnd
RESET lock_timeout;

-- +goose Down
-- Forward-only for the receiver CHECK: keep subscriptions and queued
-- deliveries. The triggers and functions go.
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_browser_recordings_platform_events ON sandbox_browser_recordings;
DROP TRIGGER IF EXISTS sandbox_actions_platform_events ON sandbox_actions;
DROP TRIGGER IF EXISTS sandbox_jobs_platform_events ON sandbox_jobs;
DROP TRIGGER IF EXISTS sandbox_sessions_platform_events ON sandbox_sessions;
DROP FUNCTION IF EXISTS publish_sandbox_recording_events();
DROP FUNCTION IF EXISTS publish_sandbox_action_events();
DROP FUNCTION IF EXISTS publish_sandbox_job_events();
DROP FUNCTION IF EXISTS publish_sandbox_session_events();
DROP FUNCTION IF EXISTS publish_sandbox_event(uuid, text, jsonb);
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform_event_drops_unreceived(source text) RETURNS boolean
    LANGUAGE sql IMMUTABLE
    AS $$ SELECT source IN ('gregale.storage', 'gregale.deployments', 'gregale.product',
                            'gregale.issues', 'gregale.jobs', 'gregale.builds', 'gregale.apps',
                            'gregale.alerts', 'gregale.budgets', 'gregale.postgres',
                            'gregale.domains') $$;
-- +goose StatementEnd
RESET lock_timeout;
