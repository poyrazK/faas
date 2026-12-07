-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules
    ADD COLUMN verification_policy_subject text NOT NULL DEFAULT '',
    ADD COLUMN verification_pending boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT native_postgres_backup_schedule_verification_policy
        CHECK (NOT verification_pending OR verification_policy_subject <> '') NOT VALID;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules
    DROP CONSTRAINT native_postgres_backup_schedule_verification_policy,
    DROP COLUMN verification_pending,
    DROP COLUMN verification_policy_subject;
