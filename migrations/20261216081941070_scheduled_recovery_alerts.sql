-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- An infinite legacy deadline keeps older evaluators from claiming strict policies.
ALTER TABLE managed_postgres_recovery_alert_policies ADD COLUMN IF NOT EXISTS scheduled_evaluate_at timestamptz;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'managed_postgres_recovery_alert_policies'::regclass
          AND conname = 'managed_postgres_recovery_alert_policies_evaluator_mode'
    ) THEN
        ALTER TABLE managed_postgres_recovery_alert_policies
            ADD CONSTRAINT managed_postgres_recovery_alert_policies_evaluator_mode
            CHECK ((scheduled_evaluate_at IS NOT NULL) = (evaluate_at = 'infinity'::timestamptz)) NOT VALID;
    END IF;
END;
$$;
-- +goose StatementEnd

ALTER TABLE managed_postgres_restore_drill_schedules
    ADD COLUMN IF NOT EXISTS revision_started_at timestamptz;

ALTER TABLE managed_postgres_recovery_alerts
    ADD COLUMN IF NOT EXISTS scheduled_checks boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS schedule_revision uuid,
    ADD COLUMN IF NOT EXISTS failed_check_names text[];

-- +goose Down
UPDATE managed_postgres_recovery_alerts
SET resolved_at = CURRENT_TIMESTAMP, resolution = 'condition_cleared'
WHERE scheduled_checks AND resolved_at IS NULL;

ALTER TABLE managed_postgres_recovery_alerts
    DROP COLUMN failed_check_names,
    DROP COLUMN schedule_revision,
    DROP COLUMN scheduled_checks;

ALTER TABLE managed_postgres_restore_drill_schedules DROP COLUMN revision_started_at;

ALTER TABLE managed_postgres_recovery_alert_policies DROP CONSTRAINT managed_postgres_recovery_alert_policies_evaluator_mode;
UPDATE managed_postgres_recovery_alert_policies
SET evaluate_at = scheduled_evaluate_at WHERE scheduled_evaluate_at IS NOT NULL;
ALTER TABLE managed_postgres_recovery_alert_policies DROP COLUMN scheduled_evaluate_at;
