-- filename: 20261129121830100_request_execution_paths.sql
-- migration-compat: expand
-- Which wake, if any, a request waited for. The receiver accepts only these
-- values; the checks hold every other writer to them. Each check is added NOT
-- VALID and validated in its own statement, so no step blocks telemetry
-- writes while it scans (the defaults pass every check).

-- +goose NO TRANSACTION

-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    SET LOCAL lock_timeout = '5s';
    ALTER TABLE request_telemetry
        ADD COLUMN IF NOT EXISTS execution_path text NOT NULL DEFAULT '',
        ADD COLUMN IF NOT EXISTS execution_wake_id text NOT NULL DEFAULT '',
        ADD COLUMN IF NOT EXISTS wake_wait_ms integer NOT NULL DEFAULT 0;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conrelid = 'request_telemetry'::regclass
                     AND conname = 'request_telemetry_execution_path_check') THEN
        ALTER TABLE request_telemetry ADD CONSTRAINT request_telemetry_execution_path_check
            CHECK (execution_path IN ('', 'warm', 'snapshot_restore', 'fresh_boot')) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conrelid = 'request_telemetry'::regclass
                     AND conname = 'request_telemetry_execution_wake_id_check') THEN
        ALTER TABLE request_telemetry ADD CONSTRAINT request_telemetry_execution_wake_id_check
            CHECK (execution_wake_id = '' OR
                   execution_wake_id ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$') NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint
                   WHERE conrelid = 'request_telemetry'::regclass
                     AND conname = 'request_telemetry_wake_wait_ms_check') THEN
        ALTER TABLE request_telemetry ADD CONSTRAINT request_telemetry_wake_wait_ms_check
            CHECK (wake_wait_ms BETWEEN 0 AND 86400000) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE request_telemetry VALIDATE CONSTRAINT request_telemetry_execution_path_check;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE request_telemetry VALIDATE CONSTRAINT request_telemetry_execution_wake_id_check;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE request_telemetry VALIDATE CONSTRAINT request_telemetry_wake_wait_ms_check;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DO $$
BEGIN
    SET LOCAL lock_timeout = '5s';
    ALTER TABLE request_telemetry
        DROP CONSTRAINT IF EXISTS request_telemetry_wake_wait_ms_check,
        DROP CONSTRAINT IF EXISTS request_telemetry_execution_wake_id_check,
        DROP CONSTRAINT IF EXISTS request_telemetry_execution_path_check,
        DROP COLUMN IF EXISTS wake_wait_ms,
        DROP COLUMN IF EXISTS execution_wake_id,
        DROP COLUMN IF EXISTS execution_path;
END $$;
-- +goose StatementEnd
