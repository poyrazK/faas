-- filename: 20270101132411100_agent_private_access.sql
-- migration-compat: expand
-- ADR-20261230130000: a ticket for one connection to a connector's service
-- may belong to a hosted agent run instead of a sandbox session.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE sandbox_connector_dials ALTER COLUMN sandbox_id DROP NOT NULL;
ALTER TABLE sandbox_connector_dials ADD COLUMN IF NOT EXISTS agent_run_id uuid REFERENCES agent_runs(id) ON DELETE CASCADE;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'sandbox_connector_dials'::regclass
                    AND conname = 'sandbox_connector_dials_caller_check') THEN
        ALTER TABLE sandbox_connector_dials ADD CONSTRAINT sandbox_connector_dials_caller_check
            CHECK (num_nonnulls(sandbox_id, agent_run_id) = 1) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
-- migration-lint: allow index-build sandbox_connector_dials: tickets live for seconds and every dial prunes the expired ones, so the table holds a handful of rows
CREATE INDEX IF NOT EXISTS sandbox_connector_dials_agent_run_idx ON sandbox_connector_dials (agent_run_id);

-- +goose Down
SET LOCAL lock_timeout = '5s';
DELETE FROM sandbox_connector_dials WHERE sandbox_id IS NULL;
DROP INDEX IF EXISTS sandbox_connector_dials_agent_run_idx;
ALTER TABLE sandbox_connector_dials DROP CONSTRAINT IF EXISTS sandbox_connector_dials_caller_check;
ALTER TABLE sandbox_connector_dials DROP COLUMN IF EXISTS agent_run_id;
ALTER TABLE sandbox_connector_dials ALTER COLUMN sandbox_id SET NOT NULL;
