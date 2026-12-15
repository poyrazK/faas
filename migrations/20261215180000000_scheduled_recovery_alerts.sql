-- +goose Up
-- An infinite legacy deadline keeps older evaluators from claiming strict policies.
ALTER TABLE managed_postgres_recovery_alert_policies
    ADD COLUMN scheduled_evaluate_at timestamptz,
    ADD CONSTRAINT managed_postgres_recovery_alert_policies_evaluator_mode
        CHECK ((scheduled_evaluate_at IS NOT NULL) = (evaluate_at = 'infinity'::timestamptz));

CREATE INDEX managed_postgres_recovery_alert_policies_effective_due
    ON managed_postgres_recovery_alert_policies (LEAST(evaluate_at, scheduled_evaluate_at), source_database_id);

ALTER TABLE managed_postgres_restore_drill_schedules
    ADD COLUMN revision_started_at timestamptz;

ALTER TABLE managed_postgres_recovery_alerts
    ADD COLUMN scheduled_checks boolean NOT NULL DEFAULT false,
    ADD COLUMN schedule_revision uuid,
    ADD COLUMN failed_check_names text[];

-- +goose Down
UPDATE managed_postgres_recovery_alerts
SET resolved_at = CURRENT_TIMESTAMP, resolution = 'condition_cleared'
WHERE scheduled_checks AND resolved_at IS NULL;

ALTER TABLE managed_postgres_recovery_alerts
    DROP COLUMN failed_check_names,
    DROP COLUMN schedule_revision,
    DROP COLUMN scheduled_checks;

ALTER TABLE managed_postgres_restore_drill_schedules DROP COLUMN revision_started_at;

DROP INDEX managed_postgres_recovery_alert_policies_effective_due;
ALTER TABLE managed_postgres_recovery_alert_policies DROP CONSTRAINT managed_postgres_recovery_alert_policies_evaluator_mode;
UPDATE managed_postgres_recovery_alert_policies
SET evaluate_at = scheduled_evaluate_at WHERE scheduled_evaluate_at IS NOT NULL;
ALTER TABLE managed_postgres_recovery_alert_policies DROP COLUMN scheduled_evaluate_at;
