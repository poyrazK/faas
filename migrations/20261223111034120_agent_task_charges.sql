-- filename: 20261223111034120_agent_task_charges.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3c: one charge per completed paid handoff, for
-- the receiving account's app and the calling organization's consumer.
-- Charges are billing records and outlive the handoff.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_task_charges (
    handoff_id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    consumer_id uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    -- An A2A caller (slice 5a) has no allowance; a consumer-key caller
    -- has no Gregale account either.
    caller_account_id uuid,
    caller_org_id uuid,
    allowance_id uuid,
    mission_id uuid,
    skill text NOT NULL CHECK (char_length(skill) BETWEEN 1 AND 64),
    price_cents bigint NOT NULL CHECK (price_cents BETWEEN 1 AND 100000),
    charged_at timestamptz NOT NULL,
    CHECK ((allowance_id IS NULL) = (caller_org_id IS NULL)),
    CHECK (allowance_id IS NULL OR caller_account_id IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS agent_task_charges_consumer_idx ON agent_task_charges (account_id, app_id, consumer_id, charged_at);
CREATE INDEX IF NOT EXISTS agent_task_charges_allowance_idx ON agent_task_charges (allowance_id, charged_at);
CREATE INDEX IF NOT EXISTS agent_task_charges_mission_idx ON agent_task_charges (mission_id) WHERE mission_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_task_charges;
