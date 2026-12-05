-- filename: 20261205090802100_managed_postgres_activity_platform_cause.sql
-- migration-compat: expand
-- ADR-20261125231222 amendment 1: a compute start that a platform boot of a
-- bound app explains (a snapshot refresh after a node roll) is recorded with
-- cause platform instead of external. The cause CHECK is widened under a new
-- name NOT VALID and validated before the old one is dropped; the previous
-- release never writes platform. Every step is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $platform_cause$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_compute_starts'::regclass
                 AND conname = 'managed_postgres_compute_starts_cause_v2_check') THEN
    ALTER TABLE managed_postgres_compute_starts ADD CONSTRAINT managed_postgres_compute_starts_cause_v2_check
      CHECK (cause IN ('app_wake', 'cron', 'request', 'platform', 'app_start', 'running_app', 'external')) NOT VALID;
  END IF;
END
$platform_cause$;
-- +goose StatementEnd

SET lock_timeout = '5s';
ALTER TABLE managed_postgres_compute_starts VALIDATE CONSTRAINT managed_postgres_compute_starts_cause_v2_check;
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_compute_starts DROP CONSTRAINT IF EXISTS managed_postgres_compute_starts_cause_check;

-- +goose Down
SELECT 1;
