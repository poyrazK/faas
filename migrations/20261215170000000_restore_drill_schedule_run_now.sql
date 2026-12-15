-- +goose Up
-- An immediate run records the revision even for schedules without row checks.
-- The evidence query requires a checked slot and the gate verifies row verdicts.
ALTER TABLE managed_postgres_restore_drills
    DROP CONSTRAINT managed_postgres_restore_drills_scheduled_checks;

-- +goose Down
UPDATE managed_postgres_restore_drills SET schedule_revision = NULL
WHERE schedule_revision IS NOT NULL AND row_check_state IS NULL;
ALTER TABLE managed_postgres_restore_drills
    ADD CONSTRAINT managed_postgres_restore_drills_scheduled_checks
        CHECK (schedule_revision IS NULL OR row_check_state IS NOT NULL);
