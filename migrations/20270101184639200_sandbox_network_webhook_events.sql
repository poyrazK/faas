-- filename: 20270101184639200_sandbox_network_webhook_events.sql
-- migration-compat: expand

-- Account receivers may name sandbox.upload_limit_reached and
-- sandbox.connections_refused (ADR-20270101090000). The CHECK is added NOT
-- VALID and the next migration validates it. The marker makes replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('sandbox.upload_limit_reached' IN definition) = 0 THEN
        widened := replace(definition, '''sandbox.ended''::text', '''sandbox.ended''::text, ''sandbox.upload_limit_reached''::text, ''sandbox.connections_refused''::text');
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
-- Receivers that name the event keep it.
SELECT 1;
