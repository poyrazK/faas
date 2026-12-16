-- filename: 20261216175027200_sandbox_running_billing_validate.sql
-- migration-compat: expand
--
-- ADR-20261214155209 amendment 1, step 2: prove the wider usage checks added
-- by 20261216175027100 and drop the v2 ones they replace. Existing rows
-- satisfy both; only after this may the sweep write meter_kind 'sandbox'.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE usage_minutes VALIDATE CONSTRAINT usage_minutes_meter_kind_check_v3;
ALTER TABLE usage_minutes VALIDATE CONSTRAINT usage_minutes_app_or_job_chk_v3;
ALTER TABLE usage_minutes VALIDATE CONSTRAINT usage_minutes_job_execution_class_check_v3;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_meter_kind_check_v2;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_app_or_job_chk_v2;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_job_execution_class_check_v2;
ALTER TABLE usage_daily VALIDATE CONSTRAINT usage_daily_meter_kind_check_v3;
ALTER TABLE usage_daily VALIDATE CONSTRAINT usage_daily_job_identity_check_v3;
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_meter_kind_check_v2;
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_job_identity_check_v2;

-- +goose Down
-- The v2 checks come back NOT VALID before 20261216175027100's down drops
-- the v3 ones, so usage rows are never unchecked.
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_meter_kind_check_v2') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_meter_kind_check_v2
    CHECK (meter_kind IN ('app', 'job', 'execution')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_app_or_job_chk_v2') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_app_or_job_chk_v2
    CHECK (
            (meter_kind = 'app' AND app_id IS NOT NULL AND job_id IS NULL AND execution_id IS NULL)
         OR (meter_kind = 'job' AND app_id IS NULL AND job_id IS NOT NULL AND execution_id IS NULL)
         OR (meter_kind = 'execution' AND app_id IS NULL AND job_id IS NULL AND execution_id IS NOT NULL)
        ) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_minutes'::regclass AND conname = 'usage_minutes_job_execution_class_check_v2') THEN
    ALTER TABLE usage_minutes ADD CONSTRAINT usage_minutes_job_execution_class_check_v2
    CHECK (
            (meter_kind = 'app' AND job_execution_class IS NULL AND job_run_id IS NULL)
         OR (meter_kind = 'job' AND job_execution_class IN ('standard', 'flexible'))
         OR (meter_kind = 'execution' AND job_execution_class IS NULL AND job_run_id IS NULL)
        ) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_daily'::regclass AND conname = 'usage_daily_meter_kind_check_v2') THEN
    ALTER TABLE usage_daily ADD CONSTRAINT usage_daily_meter_kind_check_v2
    CHECK (meter_kind IN ('app', 'job', 'execution')) NOT VALID;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'usage_daily'::regclass AND conname = 'usage_daily_job_identity_check_v2') THEN
    ALTER TABLE usage_daily ADD CONSTRAINT usage_daily_job_identity_check_v2
    CHECK (
            (meter_kind IN ('app', 'execution') AND job_id IS NULL)
         OR (meter_kind = 'job' AND job_id IS NOT NULL)
        ) NOT VALID;
  END IF;
END $$;
-- +goose StatementEnd
