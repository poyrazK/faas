-- filename: 20261224195654100_sandbox_session_egress.sql
-- migration-compat: expand

-- +goose Up
-- ADR-20261214155209 amendment 5: a sandbox session VM's transmitted bytes
-- count as the account's egress. vmmd already reports every VM's cumulative
-- counters; schedd dropped a sandbox VM's because it has no instances row.
-- schedd now records them here (counter_* is the VM's last counter, tx_bytes
-- and internal_tx_bytes what the session sent across counter resets), and
-- apid moves the part not sent to Gregale's own addresses into usage_minutes
-- (metered_tx_bytes is its cursor).
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS sandbox_session_egress (
    sandbox_id uuid PRIMARY KEY REFERENCES sandbox_sessions(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    node_id text NOT NULL,
    counter_tx_bytes bigint NOT NULL,
    counter_internal_tx_bytes bigint NOT NULL,
    tx_bytes bigint NOT NULL DEFAULT 0 CHECK (tx_bytes >= 0),
    internal_tx_bytes bigint NOT NULL DEFAULT 0 CHECK (internal_tx_bytes >= 0),
    metered_tx_bytes bigint NOT NULL DEFAULT 0 CHECK (metered_tx_bytes >= 0),
    observed_at timestamptz NOT NULL DEFAULT now(),
    CHECK (metered_tx_bytes <= tx_bytes)
);
COMMENT ON TABLE sandbox_session_egress IS 'ADR-20261214155209 amendment 5: bytes a sandbox session VM transmitted, recorded by schedd from vmmd''s counters; apid meters the part not sent to Gregale''s own addresses into usage_minutes (metered_tx_bytes).';

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS sandbox_session_egress;
