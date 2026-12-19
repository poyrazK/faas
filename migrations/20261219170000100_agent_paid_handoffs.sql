-- filename: 20261219170000100_agent_paid_handoffs.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3c: paid handoffs to agents in other accounts.
-- A handoff to a priced skill snapshots the card's price when offered and
-- reserves it against the mission budget and the allowance's monthly
-- limit. Completion records a charge, which the receiving app's consumer
-- statements bill as a fixed-price line to the calling organization's
-- consumer. Charges are billing records and outlive the handoff.
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE agent_allowances
    ADD COLUMN IF NOT EXISTS monthly_limit_cents bigint NOT NULL DEFAULT 0
        CHECK (monthly_limit_cents BETWEEN 0 AND 10000000);
ALTER TABLE agent_handoffs
    ADD COLUMN IF NOT EXISTS skill text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS price_cents bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT agent_handoffs_price_check
        CHECK (price_cents BETWEEN 0 AND 100000 AND (price_cents = 0 OR (listing_id IS NOT NULL AND skill <> '')));
CREATE INDEX IF NOT EXISTS agent_handoffs_priced_open_idx ON agent_handoffs (allowance_id)
    WHERE price_cents > 0 AND finished_at IS NULL;
CREATE TABLE IF NOT EXISTS agent_task_charges (
    handoff_id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    consumer_id uuid NOT NULL REFERENCES api_consumers(id) ON DELETE CASCADE,
    caller_account_id uuid NOT NULL,
    caller_org_id uuid NOT NULL,
    allowance_id uuid NOT NULL,
    mission_id uuid,
    skill text NOT NULL CHECK (char_length(skill) BETWEEN 1 AND 64),
    price_cents bigint NOT NULL CHECK (price_cents BETWEEN 1 AND 100000),
    charged_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS agent_task_charges_consumer_idx ON agent_task_charges (account_id, app_id, consumer_id, charged_at);
CREATE INDEX IF NOT EXISTS agent_task_charges_allowance_idx ON agent_task_charges (allowance_id, charged_at);
CREATE INDEX IF NOT EXISTS agent_task_charges_mission_idx ON agent_task_charges (mission_id) WHERE mission_id IS NOT NULL;
ALTER TABLE api_consumer_usage_statements
    ADD COLUMN IF NOT EXISTS agent_tasks jsonb NOT NULL DEFAULT '[]'::jsonb
        CHECK (jsonb_typeof(agent_tasks) = 'array');
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
ALTER TABLE api_consumer_usage_statements DROP COLUMN IF EXISTS agent_tasks;
DROP TABLE IF EXISTS agent_task_charges;
DROP INDEX IF EXISTS agent_handoffs_priced_open_idx;
ALTER TABLE agent_handoffs
    DROP CONSTRAINT IF EXISTS agent_handoffs_price_check,
    DROP COLUMN IF EXISTS price_cents,
    DROP COLUMN IF EXISTS skill;
ALTER TABLE agent_allowances DROP COLUMN IF EXISTS monthly_limit_cents;
-- +goose StatementEnd
