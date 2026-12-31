-- filename: 20261231120408200_agent_charge_disputes.sql
-- migration-compat: expand
-- ADR-20261230092924: a customer disputes a run's charge once, and the seller
-- accepts, which waives the charge, or rejects it with a reply. Receivers may
-- name both events. The CHECK is added NOT VALID and the next migration
-- validates it. The marker makes replay a no-op.

-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_run_charge_disputes (
    run_id      uuid PRIMARY KEY REFERENCES agent_run_charges(run_id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    state       text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'accepted', 'rejected')),
    -- The customer's words, redacted like a run's recorded content, which can
    -- lengthen them.
    reason      text NOT NULL CHECK (char_length(reason) BETWEEN 1 AND 2000),
    reply       text NOT NULL DEFAULT '' CHECK (char_length(reply) <= 500),
    created_at  timestamptz NOT NULL DEFAULT now(),
    decided_at  timestamptz,
    CONSTRAINT agent_run_charge_disputes_decided_check CHECK ((state = 'open') = (decided_at IS NULL)),
    CONSTRAINT agent_run_charge_disputes_rejected_check CHECK (state <> 'rejected' OR reply <> '')
);
-- A seller's disputes in one state, newest first.
CREATE INDEX IF NOT EXISTS agent_run_charge_disputes_account_idx ON agent_run_charge_disputes (account_id, state, created_at, run_id);

-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent_charge.disputed' IN definition) = 0 THEN
        widened := replace(definition, '''agent_customer_limit.reached''::text',
            '''agent_customer_limit.reached''::text, ''agent_charge.disputed''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        definition := widened;
        widened := replace(definition, '''platform_tenant.agent_limit.reached''::text',
            '''platform_tenant.agent_limit.reached''::text, ''platform_tenant.agent_charge.dispute_decided''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        -- A tenant's receiver may name all 12 events, each once.
        definition := widened;
        widened := replace(definition, '(cardinality(event_filter) <= 11)', '(cardinality(event_filter) <= 12)'
            || ' AND ((cardinality(event_filter) < 12) OR (event_filter[12] <> ALL (event_filter[1:11])))');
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
DROP TABLE IF EXISTS agent_run_charge_disputes;
