-- filename: 20261225174250400_agent_customer_schedules.sql
-- migration-compat: expand
-- ADR-20261222164500 amendment 8: runs a customer schedules, and emails when
-- a run it started finishes. apid writes all three tables. Every
-- statement commits on its own, so no lock is held while the next is awaited.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- due_at is the planned time of the next run, next_at when it is tried: they
-- differ while a refusal that may pass is retried.
CREATE TABLE IF NOT EXISTS agent_customer_schedules (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id     uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id      uuid NOT NULL,
    agent_id       uuid NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
    cron           text NOT NULL CHECK (char_length(cron) BETWEEN 1 AND 100),
    timezone       text NOT NULL CHECK (char_length(timezone) BETWEEN 1 AND 64),
    inputs         jsonb NOT NULL CHECK (jsonb_typeof(inputs) = 'object'),
    state          text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'paused')),
    paused_reason  text NOT NULL DEFAULT '' CHECK (paused_reason IN ('', 'customer', 'refused', 'failing')),
    due_at         timestamptz NOT NULL,
    next_at        timestamptz NOT NULL,
    lease_until    timestamptz,
    last_run_id    uuid,
    last_refusal   text NOT NULL DEFAULT '' CHECK (char_length(last_refusal) <= 64),
    refusals       integer NOT NULL DEFAULT 0 CHECK (refusals >= 0),
    failures       integer NOT NULL DEFAULT 0 CHECK (failures >= 0),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_customer_schedules_paused CHECK ((state = 'paused') = (paused_reason <> '')),
    CONSTRAINT agent_customer_schedules_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_customer_schedules_tenant_idx ON agent_customer_schedules (account_id, tenant_id);
CREATE INDEX IF NOT EXISTS agent_customer_schedules_due_idx ON agent_customer_schedules (next_at) WHERE state = 'active';

-- Where a customer hears that its runs finished: one address, which gets
-- nothing but the confirmation until its owner confirms it. An empty address
-- keeps the day's counts, so removing and adding one passes no limit.
CREATE TABLE IF NOT EXISTS agent_customer_emails (
    tenant_id          uuid PRIMARY KEY,
    account_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    email              text NOT NULL DEFAULT '' CHECK (char_length(email) <= 254),
    runs               text NOT NULL DEFAULT 'scheduled' CHECK (runs IN ('scheduled', 'all')),
    confirm_sha256     text UNIQUE CHECK (confirm_sha256 ~ '^[0-9a-f]{64}$'),
    confirm_expires_at timestamptz,
    confirmed_at       timestamptz,
    stop_token         text UNIQUE,
    count_day          date NOT NULL DEFAULT (now() AT TIME ZONE 'UTC')::date,
    confirms_sent      integer NOT NULL DEFAULT 0 CHECK (confirms_sent >= 0),
    notices_sent       integer NOT NULL DEFAULT 0 CHECK (notices_sent >= 0),
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_customer_emails_confirmed CHECK (confirmed_at IS NULL OR (email <> '' AND stop_token IS NOT NULL)),
    CONSTRAINT agent_customer_emails_confirm CHECK ((confirm_sha256 IS NULL) = (confirm_expires_at IS NULL)),
    CONSTRAINT agent_customer_emails_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_customer_emails_account_idx ON agent_customer_emails (account_id, count_day);

-- The runs whose customer waits for an email, from admission until it is
-- sent or given up.
CREATE TABLE IF NOT EXISTS agent_run_notices (
    run_id      uuid PRIMARY KEY REFERENCES agent_runs(id) ON DELETE CASCADE,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    tenant_id   uuid NOT NULL,
    attempts    integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_at     timestamptz NOT NULL DEFAULT now(),
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT agent_run_notices_tenant_fkey FOREIGN KEY (account_id, tenant_id) REFERENCES platform_tenants(account_id, id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS agent_run_notices_next_idx ON agent_run_notices (next_at);
CREATE INDEX IF NOT EXISTS agent_run_notices_tenant_idx ON agent_run_notices (account_id, tenant_id);

-- +goose Down
SET lock_timeout = '5s';
DROP TABLE IF EXISTS agent_run_notices;
DROP TABLE IF EXISTS agent_customer_emails;
DROP TABLE IF EXISTS agent_customer_schedules;
