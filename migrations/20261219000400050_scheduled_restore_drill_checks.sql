-- Legacy schedule workers may advance last_run_id independently.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE managed_postgres_restore_drill_schedules
    ADD COLUMN IF NOT EXISTS check_definitions jsonb,
    ADD COLUMN IF NOT EXISTS checked_run_id uuid;

ALTER TABLE managed_postgres_restore_drills
    ADD COLUMN IF NOT EXISTS schedule_revision uuid;

-- +goose Down
ALTER TABLE managed_postgres_restore_drills
    DROP COLUMN schedule_revision;

ALTER TABLE managed_postgres_restore_drill_schedules
    DROP COLUMN checked_run_id,
    DROP COLUMN check_definitions;
