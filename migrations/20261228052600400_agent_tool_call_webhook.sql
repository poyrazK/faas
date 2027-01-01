-- filename: 20261228052600400_agent_tool_call_webhook.sql
-- migration-compat: expand

-- ADR-20261227160000 §2: account receivers may name
-- agent_run.tool_call_requested. The CHECK is added NOT VALID and the next
-- migration validates it. The marker makes replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent_run.tool_call_requested' IN definition) = 0 THEN
        widened := replace(definition, '''agent_run.finished''::text',
            '''agent_run.finished''::text, ''agent_run.tool_call_requested''::text');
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
-- Receivers that name the event keep it, and queued deliveries stay.
SELECT 1;
