-- filename: 20270101120000100_agent_purchase_approvals.sql
-- migration-compat: expand
-- ADR-20261231203032 slice 4: a run approval can ask about a purchase, and
-- account receivers may name the purchase events. Both CHECKs are added NOT
-- VALID and the next migration validates them. The markers make replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_run_approvals'::regclass
                      AND conname = 'agent_run_approvals_reason_v3_check') THEN
        ALTER TABLE agent_run_approvals ADD CONSTRAINT agent_run_approvals_reason_v3_check
            CHECK (reason IN ('policy', 'taint', 'rule', 'limit', 'purchase')) NOT VALID;
    END IF;
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent_purchase.paid' IN definition) = 0 THEN
        widened := replace(definition, '''agent_charge.disputed''::text',
            '''agent_charge.disputed''::text, ''agent_purchase.paid''::text, ''agent_purchase.refused''::text, '
            || '''agent_purchase.unknown''::text, ''agent_purchase.not_paid''::text');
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
SET LOCAL lock_timeout = '5s';
UPDATE agent_run_approvals SET reason = 'policy' WHERE reason = 'purchase';
ALTER TABLE agent_run_approvals DROP CONSTRAINT IF EXISTS agent_run_approvals_reason_v3_check;
