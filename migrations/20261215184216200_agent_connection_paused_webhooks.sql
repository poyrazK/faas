-- filename: 20261215184216200_agent_connection_paused_webhooks.sql
-- migration-compat: expand

-- ADR-20261213183141 §4: account receivers may name agent.connection.paused,
-- the event the failure breaker's notifier queues. Replacing the CHECK locks
-- app_webhooks briefly; it is added NOT VALID and 20261215184216300
-- validates it. The marker makes replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent.connection.paused' IN definition) = 0 THEN
        widened := replace(definition, '''agent.approval.denied''::text',
            '''agent.approval.denied''::text, ''agent.connection.paused''::text');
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
-- Forward-only: keep receivers that name the event and their deliveries.
SELECT 1;
