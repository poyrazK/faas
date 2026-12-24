-- filename: 20261224130500100_execution_network_allowlist.sql
-- migration-compat: expand
-- ADR-20261224160000: a run may reach the domain names it lists. Every existing
-- row satisfies the wider CHECKs, and no moment is without one.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
ALTER TABLE executions ADD COLUMN IF NOT EXISTS network_allow text[] NOT NULL DEFAULT '{}';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'executions'::regclass AND conname = 'executions_network_policy_check') THEN
        ALTER TABLE executions ADD CONSTRAINT executions_network_policy_check
            CHECK ((network_mode = 'none' AND cardinality(network_allow) = 0)
                OR (network_mode = 'allowlist' AND cardinality(network_allow) BETWEEN 1 AND 20)) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE executions VALIDATE CONSTRAINT executions_network_policy_check;
ALTER TABLE executions DROP CONSTRAINT IF EXISTS executions_network_mode_check;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'executions'::regclass AND conname = 'executions_network_mode_check') THEN
        ALTER TABLE executions ADD CONSTRAINT executions_network_mode_check CHECK (network_mode = 'none') NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE executions DROP CONSTRAINT IF EXISTS executions_network_policy_check;
ALTER TABLE executions DROP COLUMN IF EXISTS network_allow;
RESET lock_timeout;
