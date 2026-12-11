-- filename: 20261211103342100_sandbox_event_webhook_event_id.sql
-- migration-compat: expand

-- ADR-20261210083328 amendment 1: a sandbox event's account webhook payload
-- carries `event_id`, the bus event's id (and the delivery's
-- source_event_id), like every other account event that records one
-- (execution.finished, execution.pipeline.finished). A receiver that takes
-- the same events from a subscription and a webhook matches them by it; the
-- delivery ID (X-Faas-Delivery-Id, the CloudEvents id) stays per delivery.
-- The bus event's data is unchanged: its envelope already has the id.
-- Replaces one function body; touches no table.

-- +goose Up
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
    SELECT w.id, NULL, w.account_id, p_type, payload, event_id
      FROM app_webhooks w
     WHERE w.account_id = p_account AND w.scope = 'account' AND w.enabled
       AND p_type = ANY(w.event_filter)
    ON CONFLICT DO NOTHING;
END;
$$;
-- +goose StatementEnd
