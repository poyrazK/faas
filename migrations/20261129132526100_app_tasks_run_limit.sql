-- filename: 20261129132526100_app_tasks_run_limit.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-230: an account's own app tasks past its plan's concurrency cap wait
-- queued instead of being refused. run_limit is the cap apid admitted the
-- task under: schedd claims a queued task only while fewer than run_limit of
-- the account's counted tasks are restoring or running. NULL (release
-- commands, crons, platform probes, tasks admitted before this column) is
-- not gated at claim.
ALTER TABLE app_tasks ADD COLUMN IF NOT EXISTS run_limit integer;
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'app_tasks_run_limit_chk' AND conrelid = 'app_tasks'::regclass) THEN
        ALTER TABLE app_tasks ADD CONSTRAINT app_tasks_run_limit_chk
            CHECK (run_limit IS NULL OR (run_limit > 0 AND kind = 'manual')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
ALTER TABLE app_tasks DROP CONSTRAINT IF EXISTS app_tasks_run_limit_chk;
ALTER TABLE app_tasks DROP COLUMN IF EXISTS run_limit;
-- +goose StatementEnd
