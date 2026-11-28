-- migration-compat: expand
-- ADR-20261129090000: sandbox lifecycle webhooks. A session records why it
-- paused; a per-session webhook is an app_webhooks row of scope
-- sandbox_session; account receivers may subscribe to sandbox.* events; and
-- a trigger queues each transition's deliveries in the transaction that
-- makes it, as deployments_lifecycle_webhooks does.
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE sandbox_sessions ADD COLUMN IF NOT EXISTS pause_reason text;
ALTER TABLE sandbox_sessions ADD CONSTRAINT sandbox_sessions_pause_reason_chk
    CHECK (pause_reason IS NULL OR pause_reason IN ('requested', 'idle', 'run_limit', 'evacuated', 'vm_lost')) NOT VALID;

ALTER TABLE app_webhooks ADD COLUMN IF NOT EXISTS sandbox_session_id uuid;
ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_sandbox_session_fk
    FOREIGN KEY (sandbox_session_id) REFERENCES sandbox_sessions(id) ON DELETE CASCADE NOT VALID;

-- +goose StatementBegin
DO $do$
DECLARE definition text;
BEGIN
 IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_sandbox_scope_chk') THEN RETURN; END IF;
 SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint WHERE conrelid='app_webhooks'::regclass AND conname='app_webhooks_scope_chk';
 IF position('sandbox.created' IN definition) > 0 THEN RETURN; END IF;
 definition := replace(definition, '''agent.approval.denied''::text]',
   '''agent.approval.denied''::text, ''sandbox.created''::text, ''sandbox.ready''::text, ''sandbox.paused''::text, '
   '''sandbox.idle_paused''::text, ''sandbox.resumed''::text, ''sandbox.closed''::text, ''sandbox.expired''::text, ''sandbox.failed''::text]');
 definition := replace(definition, 'cardinality(event_filter) <= 12', 'cardinality(event_filter) <= 20');
 IF position('sandbox.created' IN definition) = 0 OR position('cardinality(event_filter) <= 20' IN definition) = 0
    OR left(definition, 6) <> 'CHECK ' THEN
  RAISE EXCEPTION 'unexpected account receiver constraint';
 END IF;
 definition := 'CHECK ((' || substr(definition, 7) || ') OR ((scope = ''sandbox_session''::text) AND (app_id IS NULL) '
   'AND (platform_tenant_id IS NULL) AND (sandbox_session_id IS NOT NULL) AND (cardinality(event_filter) >= 1) '
   'AND (cardinality(event_filter) <= 8) AND (array_position(event_filter, NULL::text) IS NULL) '
   'AND (event_filter <@ ARRAY[''sandbox.created''::text, ''sandbox.ready''::text, ''sandbox.paused''::text, '
   '''sandbox.idle_paused''::text, ''sandbox.resumed''::text, ''sandbox.closed''::text, ''sandbox.expired''::text, '
   '''sandbox.failed''::text])))';
 EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_sandbox_scope_chk ' || definition || ' NOT VALID';
END;
$do$;
-- +goose StatementEnd

-- +goose StatementBegin
-- The event a transition announces, or NULL: one event per transition. A
-- resume returned to paused, a freeze and a thaw announce nothing.
CREATE OR REPLACE FUNCTION sandbox_lifecycle_event(old_state text, new_state text, pause_reason text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN old_state IS NULL THEN 'sandbox.created'
        WHEN old_state = new_state THEN NULL
        WHEN new_state = 'ready' AND old_state = 'resuming' THEN 'sandbox.resumed'
        WHEN new_state = 'ready' AND old_state IN ('queued', 'starting') THEN 'sandbox.ready'
        WHEN new_state = 'paused' AND old_state <> 'resuming' AND pause_reason = 'idle' THEN 'sandbox.idle_paused'
        WHEN new_state = 'paused' AND old_state <> 'resuming' THEN 'sandbox.paused'
        WHEN new_state IN ('closed', 'expired', 'failed') THEN 'sandbox.' || new_state
    END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
-- Fans one transition out to the account's subscribed receivers and the
-- session's own webhook. The ADR-076 dispatcher signs, sends and retries.
CREATE OR REPLACE FUNCTION enqueue_sandbox_lifecycle_webhooks()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    old_state text;
    event_name text;
    event_payload jsonb;
BEGIN
    IF TG_OP = 'UPDATE' THEN
        old_state := OLD.state;
    END IF;
    event_name := sandbox_lifecycle_event(old_state, NEW.state, NEW.pause_reason);
    IF event_name IS NULL THEN
        RETURN NEW;
    END IF;
    event_payload := jsonb_strip_nulls(jsonb_build_object(
        'sandbox_id', NEW.id,
        'kind', NEW.kind,
        'preset', NEW.preset,
        'state', NEW.state,
        'previous_state', old_state,
        'tenant', NEW.tenant_id,
        'forked_from', NEW.forked_from,
        'occurred_at', now()
    )) || jsonb_build_object('labels', NEW.labels);
    IF event_name IN ('sandbox.paused', 'sandbox.idle_paused') AND NEW.pause_reason IS NOT NULL THEN
        event_payload := event_payload || jsonb_build_object('reason', NEW.pause_reason);
    END IF;
    IF NEW.state IN ('closed', 'expired', 'failed') THEN
        event_payload := event_payload || jsonb_build_object('outcome', jsonb_strip_nulls(jsonb_build_object(
            'code', NEW.outcome_code, 'message', NEW.outcome_message)));
        event_payload := event_payload || coalesce((
            SELECT jsonb_build_object('usage', jsonb_build_object(
                'measured_ms', u.measured_ms, 'frozen_ms', u.frozen_ms, 'billable_mb_ms', u.billable_mb_ms,
                'peak_private_mb', u.peak_private_mb, 'final', u.final))
              FROM sandbox_session_usage u WHERE u.sandbox_id = NEW.id), '{}'::jsonb);
    END IF;

    INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
    SELECT h.id, NULL, h.account_id, event_name, event_payload, NEW.id
      FROM app_webhooks h
     WHERE h.account_id = NEW.account_id
       AND h.enabled
       AND event_name = ANY(h.event_filter)
       AND ((h.scope = 'account' AND h.app_id IS NULL)
            OR (h.scope = 'sandbox_session' AND h.sandbox_session_id = NEW.id));
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- A session's own webhook row is written after the session in its admission
-- transaction, so sandbox.created fires at commit.
DROP TRIGGER IF EXISTS sandbox_sessions_created_webhooks ON sandbox_sessions;
CREATE CONSTRAINT TRIGGER sandbox_sessions_created_webhooks
AFTER INSERT ON sandbox_sessions DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION enqueue_sandbox_lifecycle_webhooks();

DROP TRIGGER IF EXISTS sandbox_sessions_lifecycle_webhooks ON sandbox_sessions;
CREATE TRIGGER sandbox_sessions_lifecycle_webhooks
AFTER UPDATE OF state ON sandbox_sessions
FOR EACH ROW EXECUTE FUNCTION enqueue_sandbox_lifecycle_webhooks();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS sandbox_sessions_lifecycle_webhooks ON sandbox_sessions;
DROP TRIGGER IF EXISTS sandbox_sessions_created_webhooks ON sandbox_sessions;
DROP FUNCTION IF EXISTS enqueue_sandbox_lifecycle_webhooks();
DROP FUNCTION IF EXISTS sandbox_lifecycle_event(text, text, text);
ALTER TABLE app_webhooks DROP CONSTRAINT IF EXISTS app_webhooks_sandbox_scope_chk;
ALTER TABLE app_webhooks DROP CONSTRAINT IF EXISTS app_webhooks_sandbox_session_fk;
ALTER TABLE app_webhooks DROP COLUMN IF EXISTS sandbox_session_id;
ALTER TABLE sandbox_sessions DROP CONSTRAINT IF EXISTS sandbox_sessions_pause_reason_chk;
ALTER TABLE sandbox_sessions DROP COLUMN IF EXISTS pause_reason;
