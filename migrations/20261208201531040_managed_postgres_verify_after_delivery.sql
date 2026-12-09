-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules
    ADD COLUMN IF NOT EXISTS verification_policy_subject text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS verification_pending boolean NOT NULL DEFAULT false;

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'native_postgres_backup_schedules'::regclass AND conname = 'native_postgres_backup_schedule_verification_policy'
    ) THEN
        ALTER TABLE native_postgres_backup_schedules ADD CONSTRAINT native_postgres_backup_schedule_verification_policy
                CHECK (NOT verification_pending OR verification_policy_subject <> '') NOT VALID;
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules
    DROP CONSTRAINT native_postgres_backup_schedule_verification_policy,
    DROP COLUMN verification_pending,
    DROP COLUMN verification_policy_subject;
