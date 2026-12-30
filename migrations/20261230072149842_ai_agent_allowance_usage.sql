-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261223163000 §3: how many AI calls an account made today on a plan
-- whose only use of the AI gateway is the agent allowance. The row belongs to
-- the account, so a new integration does not start a new day. outboundd is
-- the only writer.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS outbound_ai_agent_allowance_usage (
    account_id    uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    usage_date    date NOT NULL,
    request_count bigint NOT NULL DEFAULT 0 CHECK (request_count >= 0)
);
-- +goose StatementEnd

-- +goose Down
DROP TABLE IF EXISTS outbound_ai_agent_allowance_usage;
