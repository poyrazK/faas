-- filename: 20261223080832200_tenant_connection_events.sql
-- migration-compat: expand

-- ADR-20261027090017 amendment 1: account receivers may name the events of a
-- customer's connection. agent_run.approval_requested joins them: the API has
-- accepted it since ADR-20261027090016 amendment 2, but this CHECK refused
-- it. The CHECK is added NOT VALID and 20261223080832300 validates it. The
-- marker makes replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('tenant_connection.connected' IN definition) = 0 THEN
        widened := replace(definition, '''agent_run.finished''::text',
            '''agent_run.finished''::text, ''agent_run.approval_requested''::text, '
            || '''tenant_connection.connected''::text, ''tenant_connection.reconnect_required''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;
END;
$do$;

-- One pending delivery per subscribed receiver, in the transaction that
-- changed the connection. It carries no token.
CREATE OR REPLACE FUNCTION publish_tenant_connection_event() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE name text := CASE NEW.state WHEN 'active' THEN 'tenant_connection.connected' ELSE 'tenant_connection.reconnect_required' END;
DECLARE event_id uuid := gen_random_uuid();
BEGIN
    INSERT INTO app_webhook_deliveries (webhook_id, app_id, account_id, event, payload, source_event_id)
    SELECT w.id, NULL, w.account_id, name, jsonb_strip_nulls(jsonb_build_object(
        'connection_id', NEW.id, 'tenant', NEW.platform_tenant_id, 'provider', NEW.provider,
        'scopes', to_jsonb(NEW.scopes), 'state', NEW.state, 'reason', NULLIF(NEW.reason, ''))), event_id
      FROM app_webhooks w
     WHERE w.account_id = NEW.account_id AND w.scope = 'account' AND w.enabled AND name = ANY(w.event_filter);
    RETURN NULL;
END;
$$;
-- A link nobody opened in time is not news: nothing was connected.
DROP TRIGGER IF EXISTS tenant_connections_event ON tenant_connections;
CREATE TRIGGER tenant_connections_event AFTER UPDATE OF state ON tenant_connections
    FOR EACH ROW WHEN ((OLD.state = 'pending' AND NEW.state = 'active')
        OR (OLD.state <> NEW.state AND NEW.state = 'reconnect_required' AND NEW.reason <> 'sign_in_expired'))
    EXECUTE FUNCTION publish_tenant_connection_event();
-- +goose StatementEnd

-- +goose Down
-- Receivers that name the events keep them, and queued deliveries stay.
DROP TRIGGER IF EXISTS tenant_connections_event ON tenant_connections;
DROP FUNCTION IF EXISTS publish_tenant_connection_event();
