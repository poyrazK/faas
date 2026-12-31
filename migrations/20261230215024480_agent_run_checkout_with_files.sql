-- filename: 20261230215024480_agent_run_checkout_with_files.sql
-- migration-compat: expand
-- ADR-20261229103500 §4: a run of a team that a pull request started has both
-- the pull request's checkout and the files of its task. Every existing row
-- satisfies the wider CHECK, and no moment is without one.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_source_v2_check') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_source_v2_check
            CHECK ((source_sha256 IS NULL AND source_bytes IS NULL)
                OR (source_sha256 IS NOT NULL AND source_bytes IS NOT NULL
                    AND source_sha256 ~ '^[0-9a-f]{64}$' AND source_bytes >= 1)) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE agent_runs VALIDATE CONSTRAINT agent_runs_source_v2_check;
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_source_check;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'agent_runs'::regclass AND conname = 'agent_runs_source_check') THEN
        ALTER TABLE agent_runs ADD CONSTRAINT agent_runs_source_check
            CHECK ((source_sha256 IS NULL AND source_bytes IS NULL)
                OR (source_sha256 IS NOT NULL AND source_bytes IS NOT NULL AND checkout_repository IS NULL
                    AND source_sha256 ~ '^[0-9a-f]{64}$' AND source_bytes >= 1)) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE agent_runs DROP CONSTRAINT IF EXISTS agent_runs_source_v2_check;
RESET lock_timeout;
