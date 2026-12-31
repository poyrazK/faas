-- filename: 20261231090227100_agent_conversation_webhooks.sql
-- migration-compat: expand

-- ADR-20261224213000 amendment 7: account receivers may name
-- agent_conversation.replied and agent_conversation.message_failed. The CHECK
-- is added NOT VALID and the next migration validates it. The marker makes
-- replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent_conversation.replied' IN definition) = 0 THEN
        widened := replace(definition, '''agent_run.finished''::text',
            '''agent_run.finished''::text, ''agent_conversation.replied''::text, ''agent_conversation.message_failed''::text');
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
-- Receivers that name the events keep them, and queued deliveries stay.
SELECT 1;
