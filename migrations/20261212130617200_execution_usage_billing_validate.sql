-- filename: 20261212130617200_execution_usage_billing_validate.sql
-- migration-compat: expand
--
-- ADR-171 amendment 1, step 2: prove the wider usage checks added by
-- 20261212130617100 and drop the narrow ones they replace. Existing app and
-- job rows satisfy both; only after this may a writer use meter_kind
-- 'execution'.

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE usage_minutes VALIDATE CONSTRAINT usage_minutes_meter_kind_check_v2;
ALTER TABLE usage_minutes VALIDATE CONSTRAINT usage_minutes_app_or_job_chk_v2;
ALTER TABLE usage_minutes VALIDATE CONSTRAINT usage_minutes_job_execution_class_check_v2;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_meter_kind_check;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_app_or_job_chk;
ALTER TABLE usage_minutes DROP CONSTRAINT IF EXISTS usage_minutes_job_execution_class_check;
ALTER TABLE usage_daily VALIDATE CONSTRAINT usage_daily_meter_kind_check_v2;
ALTER TABLE usage_daily VALIDATE CONSTRAINT usage_daily_job_identity_check_v2;
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_meter_kind_check;
ALTER TABLE usage_daily DROP CONSTRAINT IF EXISTS usage_daily_job_identity_check;

-- +goose Down
SELECT 1;
