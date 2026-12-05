-- filename: 20261205130126100_managed_postgres_activity_platform_cause.sql
-- migration-compat: expand
-- ADR-20261125231222 amendment 1: a compute start that a platform boot of a
-- bound app explains (a snapshot refresh after a node roll) is recorded with
-- cause platform instead of external. Both cause CHECKs are widened under a
-- new name NOT VALID and validated before the old one is dropped. This
-- release never notices a platform cause, but the previous apid, still
-- running beside it or after a rollback, only skips request when it records
-- the week's notices: its INSERT must not fail on a platform row. Every step
-- is re-runnable.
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
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_awake_notices'::regclass
                 AND conname = 'managed_postgres_awake_notices_cause_v2_check') THEN
    ALTER TABLE managed_postgres_awake_notices ADD CONSTRAINT managed_postgres_awake_notices_cause_v2_check
      CHECK (cause IN ('app_wake', 'cron', 'request', 'platform', 'app_start', 'running_app', 'external')) NOT VALID;
  END IF;
END
$platform_cause$;
-- +goose StatementEnd

SET lock_timeout = '5s';
ALTER TABLE managed_postgres_compute_starts VALIDATE CONSTRAINT managed_postgres_compute_starts_cause_v2_check;
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_compute_starts DROP CONSTRAINT IF EXISTS managed_postgres_compute_starts_cause_check;
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_awake_notices VALIDATE CONSTRAINT managed_postgres_awake_notices_cause_v2_check;
SET lock_timeout = '5s';
ALTER TABLE managed_postgres_awake_notices DROP CONSTRAINT IF EXISTS managed_postgres_awake_notices_cause_check;

-- +goose Down
SELECT 1;
