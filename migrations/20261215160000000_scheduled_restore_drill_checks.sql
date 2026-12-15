-- +goose Up
ALTER TABLE managed_postgres_restore_drill_schedules
    ADD COLUMN check_definitions jsonb,
    ADD COLUMN checked_run_id uuid,
    ADD CONSTRAINT managed_postgres_restore_drill_schedules_checked_slot
        CHECK (check_definitions IS NULL OR last_run_id IS NOT DISTINCT FROM checked_run_id);

ALTER TABLE managed_postgres_restore_drills
    ADD COLUMN schedule_revision uuid,
    ADD CONSTRAINT managed_postgres_restore_drills_scheduled_checks
        CHECK (schedule_revision IS NULL OR row_check_state IS NOT NULL);

-- +goose Down
ALTER TABLE managed_postgres_restore_drills
    DROP CONSTRAINT managed_postgres_restore_drills_scheduled_checks,
    DROP COLUMN schedule_revision;

ALTER TABLE managed_postgres_restore_drill_schedules
    DROP CONSTRAINT managed_postgres_restore_drill_schedules_checked_slot,
    DROP COLUMN checked_run_id,
    DROP COLUMN check_definitions;
