-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_restore_drills
    VALIDATE CONSTRAINT managed_postgres_restore_drills_confirm_row_checks;
ALTER TABLE managed_postgres_restore_drill_schedules
    VALIDATE CONSTRAINT managed_postgres_restore_drill_schedules_checked_slot;
ALTER TABLE managed_postgres_recovery_alert_policies
    VALIDATE CONSTRAINT managed_postgres_recovery_alert_policies_evaluator_mode;

-- +goose Down
-- Earlier migrations own the constraints and remove them during rollback.
SELECT 1;
