-- +goose Up
ALTER TABLE native_postgres_backup_schedules
    ADD COLUMN verification_policy_subject text NOT NULL DEFAULT '',
    ADD COLUMN verification_pending boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT native_postgres_backup_schedule_verification_policy
        CHECK (NOT verification_pending OR verification_policy_subject <> '');

CREATE INDEX native_postgres_backup_schedules_verification_pending_idx
    ON native_postgres_backup_schedules (last_success_at, database_id)
    WHERE verification_pending;

-- +goose Down
DROP INDEX native_postgres_backup_schedules_verification_pending_idx;
ALTER TABLE native_postgres_backup_schedules
    DROP CONSTRAINT native_postgres_backup_schedule_verification_policy,
    DROP COLUMN verification_pending,
    DROP COLUMN verification_policy_subject;
