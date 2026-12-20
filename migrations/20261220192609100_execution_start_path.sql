-- filename: 20261220192609100_execution_start_path.sql
-- migration-compat: expand
-- ADR-171 amendment 6: a Run records how its VM started, so the Run API can
-- say whether it restored from a template or cold booted. Null for runs that
-- never started and for runs started by a schedd older than this column.
-- The CHECK is validated by 20261220192609200.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE executions ADD COLUMN IF NOT EXISTS start_path text;
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='executions'::regclass
        AND conname='executions_start_path_check') THEN
        ALTER TABLE executions ADD CONSTRAINT executions_start_path_check
            CHECK (start_path IS NULL OR start_path IN ('template', 'cold_boot')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE executions DROP CONSTRAINT IF EXISTS executions_start_path_check;
ALTER TABLE executions DROP COLUMN IF EXISTS start_path;
