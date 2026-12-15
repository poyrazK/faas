-- Legacy schedule workers do not update checked_run_id when replacing last_run_id.
-- migration-compat: contract
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_restore_drill_schedules
    ADD COLUMN check_definitions jsonb,
    ADD COLUMN checked_run_id uuid,
    ADD CONSTRAINT managed_postgres_restore_drill_schedules_checked_slot
        CHECK (check_definitions IS NULL OR last_run_id IS NOT DISTINCT FROM checked_run_id) NOT VALID;

ALTER TABLE managed_postgres_restore_drills
    ADD COLUMN schedule_revision uuid;

-- +goose Down
ALTER TABLE managed_postgres_restore_drills
    DROP COLUMN schedule_revision;

ALTER TABLE managed_postgres_restore_drill_schedules
    DROP CONSTRAINT managed_postgres_restore_drill_schedules_checked_slot,
    DROP COLUMN checked_run_id,
    DROP COLUMN check_definitions;
