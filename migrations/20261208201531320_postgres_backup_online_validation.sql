-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules
    VALIDATE CONSTRAINT native_postgres_backup_schedule_verification_policy;

ALTER TABLE project_environments
    VALIDATE CONSTRAINT project_environments_promotion_backup_policy_check,
    VALIDATE CONSTRAINT project_environments_backup_warn_before_check;

-- +goose Down
-- Validation does not change the constraint's write contract.
SELECT 1;
