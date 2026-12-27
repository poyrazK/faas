-- filename: 20261227143748100_sandbox_telemetry_export.sql
-- migration-compat: expand

-- ADR-20261226103000: an account's OpenTelemetry destinations for sandbox
-- metrics and lifecycle events, and the rows waiting to be sent to each.
-- apid creates no destination until FAAS_SANDBOX_TELEMETRY is on, so until
-- then publish_sandbox_event adds nothing.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_telemetry_destinations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    name text NOT NULL,
    endpoint text NOT NULL,
    header_names text[] DEFAULT '{}'::text[] NOT NULL,
    headers_sealed bytea,
    signals text[] NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    started_total bigint DEFAULT 0 NOT NULL,
    dropped_total bigint DEFAULT 0 NOT NULL,
    lease_until timestamptz,
    next_attempt_at timestamptz DEFAULT now() NOT NULL,
    failing_since timestamptz,
    last_success_at timestamptz,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    updated_at timestamptz DEFAULT now() NOT NULL,
    UNIQUE (account_id, name),
    CONSTRAINT sandbox_telemetry_destinations_chk CHECK (
        name ~ '^[a-z0-9][a-z0-9-]{0,62}$'
        AND endpoint LIKE 'https://%' AND char_length(endpoint) <= 2048
        AND cardinality(signals) > 0 AND signals <@ ARRAY['metrics', 'logs']
        AND (cardinality(header_names) > 0) = (headers_sealed IS NOT NULL)
        AND started_total >= 0 AND dropped_total >= 0 AND char_length(last_error) <= 512)
);
CREATE TABLE IF NOT EXISTS sandbox_telemetry_outbox (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    destination_id uuid NOT NULL REFERENCES sandbox_telemetry_destinations(id) ON DELETE CASCADE,
    kind text NOT NULL,
    payload jsonb NOT NULL,
    observed_at timestamptz NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT sandbox_telemetry_outbox_chk CHECK (kind IN ('metric', 'event', 'start') AND jsonb_typeof(payload) = 'object')
);
CREATE INDEX IF NOT EXISTS sandbox_telemetry_destinations_due_idx ON sandbox_telemetry_destinations (next_attempt_at) WHERE enabled;
CREATE INDEX IF NOT EXISTS sandbox_telemetry_outbox_destination_idx ON sandbox_telemetry_outbox (destination_id, kind, id);
CREATE INDEX IF NOT EXISTS sandbox_telemetry_outbox_created_idx ON sandbox_telemetry_outbox (created_at);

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
    -- event_id goes last, so a data key of that name can never replace it.
    SELECT w.id, NULL, w.account_id, p_type,
           payload || jsonb_build_object('event_id', event_id::text), event_id
      FROM app_webhooks w
     WHERE w.account_id = p_account AND w.scope = 'account' AND w.enabled
       AND p_type = ANY(w.event_filter)
    ON CONFLICT DO NOTHING;
    -- ADR-20261226103000: the account's OpenTelemetry destinations. One that
    -- takes metrics counts started sessions from 'start' rows, whether or not
    -- events reach it. Only a delete conflicts with KEY SHARE: a destination
    -- being deleted is skipped, so it never delays or fails this change.
    INSERT INTO sandbox_telemetry_outbox (destination_id, kind, payload, observed_at)
    SELECT d.id, k.kind,
           CASE k.kind WHEN 'event' THEN jsonb_build_object('type', p_type, 'event_id', event_id::text, 'data', payload)
                       ELSE '{}'::jsonb END, now()
      FROM sandbox_telemetry_destinations d
     CROSS JOIN (VALUES ('event'), ('start')) AS k(kind)
     WHERE d.account_id = p_account AND d.enabled
       AND ((k.kind = 'event' AND 'logs' = ANY(d.signals) AND p_type <> 'sandbox.action.finished')
         OR (k.kind = 'start' AND 'metrics' = ANY(d.signals) AND p_type = 'sandbox.ready'))
       FOR KEY SHARE OF d SKIP LOCKED;
END;
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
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
    -- event_id goes last, so a data key of that name can never replace it.
    SELECT w.id, NULL, w.account_id, p_type,
           payload || jsonb_build_object('event_id', event_id::text), event_id
      FROM app_webhooks w
     WHERE w.account_id = p_account AND w.scope = 'account' AND w.enabled
       AND p_type = ANY(w.event_filter)
    ON CONFLICT DO NOTHING;
END;
$$;
-- +goose StatementEnd
DROP TABLE sandbox_telemetry_outbox;
DROP TABLE sandbox_telemetry_destinations;
