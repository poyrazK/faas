-- filename: 20261223182833700_agent_dev_run_checks.sql
-- migration-compat: expand
-- ADR-20261223120000 §7: agents.state 'dev' is the hidden agent that dev runs
-- of a name belong to; agent_runs.trigger marks those runs 'dev', or 'test' for
-- a release's test case (§5). Every existing row satisfies the wider CHECKs,
-- and no moment is without one.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agents'::regclass AND conname = 'agents_state_v2_check') THEN
        ALTER TABLE agents ADD CONSTRAINT agents_state_v2_check CHECK (state IN ('active', 'deleted', 'dev')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agents'::regclass AND conname = 'agents_adopted_check') THEN
        ALTER TABLE agents ADD CONSTRAINT agents_adopted_check
            CHECK ((adopted_version IS NULL) = (adopted_at IS NULL) AND (adopted_version IS NULL OR adopted_version >= 1)) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_versions'::regclass AND conname = 'agent_versions_tests_check') THEN
        ALTER TABLE agent_versions ADD CONSTRAINT agent_versions_tests_check CHECK (jsonb_typeof(tests) = 'array') NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_trigger_v2_check') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_trigger_v2_check
            CHECK (trigger IN ('api', 'stored_workflow', 'workflow', 'trigger', 'dev', 'test')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_source_check') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_source_check
            CHECK ((source_sha256 IS NULL AND source_bytes IS NULL)
                OR (source_sha256 IS NOT NULL AND source_bytes IS NOT NULL AND checkout_repository IS NULL
                    AND source_sha256 ~ '^[0-9a-f]{64}$' AND source_bytes >= 1)) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE agents VALIDATE CONSTRAINT agents_state_v2_check;
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_state_check;
ALTER TABLE agents VALIDATE CONSTRAINT agents_adopted_check;
ALTER TABLE agent_versions VALIDATE CONSTRAINT agent_versions_tests_check;
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_trigger_v2_check;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_trigger_check;
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_source_check;
DROP INDEX CONCURRENTLY IF EXISTS agents_account_name_dev_idx;
CREATE UNIQUE INDEX CONCURRENTLY agents_account_name_dev_idx ON agents (account_id, name) WHERE state = 'dev';
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_source_idx;
CREATE INDEX CONCURRENTLY agent_runs_source_idx ON agent_runs (account_id, source_sha256)
    WHERE source_sha256 IS NOT NULL AND finished_at IS NULL;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_source_idx;
DROP INDEX CONCURRENTLY IF EXISTS agents_account_name_dev_idx;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agents'::regclass AND conname = 'agents_state_check') THEN
        ALTER TABLE agents ADD CONSTRAINT agents_state_check CHECK (state IN ('active', 'deleted')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_trigger_check') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_trigger_check
            CHECK (trigger IN ('api', 'stored_workflow', 'workflow', 'trigger')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_state_v2_check;
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_adopted_check;
ALTER TABLE agent_versions DROP CONSTRAINT IF EXISTS agent_versions_tests_check;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_trigger_v2_check;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_source_check;
RESET lock_timeout;
