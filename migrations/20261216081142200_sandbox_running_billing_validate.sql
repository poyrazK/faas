-- filename: 20261216081142200_sandbox_running_billing_validate.sql
-- migration-compat: expand
--
-- ADR-20261214155209 amendment 1, step 2: prove the wider usage checks added
-- by 20261216081142100 and drop the v2 ones they replace. Existing rows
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
SELECT 1;
