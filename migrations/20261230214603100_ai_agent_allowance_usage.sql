-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261223163000 §3: an account's AI calls today on a plan whose only use
-- of the AI gateway is the agent allowance. The row belongs to the account, so
-- a new integration does not start a new day. outboundd is the only writer of
-- both tables.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS outbound_ai_agent_allowance_usage (
    account_id    uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    usage_date    date NOT NULL,
    request_count bigint NOT NULL DEFAULT 0 CHECK (request_count >= 0)
);
-- +goose StatementEnd

-- The account's open calls. They are kept apart from
-- outbound_admission_leases, whose rows go with the integration while its
-- streams still run.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS outbound_ai_agent_allowance_leases (
    lease_id   uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    usage_date date NOT NULL,
    expires_at timestamptz NOT NULL
);
-- +goose StatementEnd
CREATE INDEX IF NOT EXISTS outbound_ai_agent_allowance_leases_account_idx
    ON outbound_ai_agent_allowance_leases (account_id);

-- +goose Down
DROP TABLE IF EXISTS outbound_ai_agent_allowance_leases;
DROP TABLE IF EXISTS outbound_ai_agent_allowance_usage;
