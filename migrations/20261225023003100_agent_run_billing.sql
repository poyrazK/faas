-- filename: 20261225023003100_agent_run_billing.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261214155209 amendment 3: hosted agent runs bill their measured
-- compute into the sandbox running-time meter. agent_run_billing is apid's
-- cursor: one row per run whose usage record a billing pass has metered,
-- with the sandbox_running_billing_mode it was metered under and how much
-- of it was billed. A run is metered once. Runs recorded before this
-- migration are seeded as metered under off, so nothing measured before
-- billing existed is billed.
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS agent_run_billing (
    run_id uuid PRIMARY KEY,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    mode text NOT NULL CHECK (mode IN ('off', 'shadow', 'live')),
    metered_mb_ms bigint NOT NULL CHECK (metered_mb_ms >= 0),
    billed_mb_ms bigint NOT NULL CHECK (billed_mb_ms >= 0 AND billed_mb_ms <= metered_mb_ms),
    metered_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON TABLE agent_run_billing IS 'ADR-20261214155209 amendment 3: agent runs whose measured compute (agent_run_usage) apid has metered into usage_minutes (meter_kind sandbox), once each; apid is the only writer.';
INSERT INTO agent_run_billing (run_id, account_id, mode, metered_mb_ms, billed_mb_ms)
SELECT run_id, account_id, 'off', billable_mb_ms, 0 FROM agent_run_usage
ON CONFLICT (run_id) DO NOTHING;
COMMENT ON TABLE agent_run_usage IS 'ADR-20261027090011 measured private memory of agent run VMs, written by agentd from vmmd''s usage frame; apid meters each record once (agent_run_billing, ADR-20261214155209 amendment 3).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS agent_run_billing;
COMMENT ON TABLE agent_run_usage IS 'ADR-20261027090011 measured private memory of agent run VMs, written by agentd from vmmd''s usage frame; not billed yet.';
