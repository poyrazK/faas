-- filename: 20261227145927300_agent_customer_webhooks.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 9: a customer's own webhook, and events for
-- its runs, paused schedules and limits, for it and for the seller. The CHECK
-- is added NOT VALID and 20261227145927400 validates it. The marker makes
-- replay a no-op.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- customer_owned: the tenant set the receiver itself. It has one, which takes
-- none of the seller's webhook quota.
ALTER TABLE app_webhooks ADD COLUMN IF NOT EXISTS customer_owned boolean NOT NULL DEFAULT false;
DROP INDEX CONCURRENTLY IF EXISTS app_webhooks_customer_owned_idx;
CREATE UNIQUE INDEX CONCURRENTLY app_webhooks_customer_owned_idx ON app_webhooks (platform_tenant_id) WHERE customer_owned;

-- +goose StatementBegin
DO $do$
DECLARE definition text;
DECLARE widened text;
BEGIN
    SELECT pg_get_constraintdef(oid) INTO STRICT definition FROM pg_constraint
    WHERE conrelid = 'app_webhooks'::regclass AND conname = 'app_webhooks_scope_chk';
    IF position('agent_schedule.paused' IN definition) = 0 THEN
        widened := replace(definition, '''agent_run.finished''::text',
            '''agent_run.finished''::text, ''agent_schedule.paused''::text, ''agent_customer_limit.reached''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        definition := widened;
        widened := replace(definition, '''platform_tenant.statement.finalized''::text',
            '''platform_tenant.statement.finalized''::text, ''platform_tenant.agent_run.finished''::text, '
            || '''platform_tenant.agent_schedule.paused''::text, ''platform_tenant.agent_limit.reached''::text');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        -- A tenant's receiver may name all 11 events, each once.
        definition := widened;
        widened := replace(definition, '(cardinality(event_filter) <= 8)', '(cardinality(event_filter) <= 11)'
            || ' AND ((cardinality(event_filter) < 9) OR (event_filter[9] <> ALL (event_filter[1:8])))'
            || ' AND ((cardinality(event_filter) < 10) OR (event_filter[10] <> ALL (event_filter[1:9])))'
            || ' AND ((cardinality(event_filter) < 11) OR (event_filter[11] <> ALL (event_filter[1:10])))');
        IF widened = definition THEN
            RAISE EXCEPTION 'app_webhooks_scope_chk has an unexpected shape: %', definition;
        END IF;
        ALTER TABLE app_webhooks DROP CONSTRAINT app_webhooks_scope_chk;
        EXECUTE 'ALTER TABLE app_webhooks ADD CONSTRAINT app_webhooks_scope_chk ' || widened || ' NOT VALID';
    END IF;
END;
$do$;
-- +goose StatementEnd

-- A limit is announced once in its period: the UTC day, or month, that
-- starts on period_start. agent is empty for a limit on all of them.
CREATE TABLE IF NOT EXISTS agent_customer_limit_events (
    account_id    uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id     uuid NOT NULL,
    limit_name    text NOT NULL CHECK (char_length(limit_name) BETWEEN 1 AND 64),
    agent         text NOT NULL DEFAULT '' CHECK (char_length(agent) <= 64),
    period_start  date NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, limit_name, agent, period_start),
    CONSTRAINT agent_customer_limit_events_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_customer_limit_events_account_idx ON agent_customer_limit_events (account_id, tenant_id);

RESET statement_timeout;

-- +goose Down
-- Receivers that name the events keep them, and queued deliveries stay.
SET lock_timeout = '5s';
DROP TABLE IF EXISTS agent_customer_limit_events;
DROP INDEX CONCURRENTLY IF EXISTS app_webhooks_customer_owned_idx;
ALTER TABLE app_webhooks DROP COLUMN IF EXISTS customer_owned;
