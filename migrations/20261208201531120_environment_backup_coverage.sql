-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environment_backup_alert_schedules
    ADD COLUMN IF NOT EXISTS last_attempted_at timestamptz,
    ADD COLUMN IF NOT EXISTS last_successful_check_at timestamptz,
    ADD COLUMN IF NOT EXISTS evaluated_org_id uuid,
    ADD COLUMN IF NOT EXISTS evaluated_policy_revision bigint,
    ADD COLUMN IF NOT EXISTS evaluated_warn_before_seconds bigint,
    ADD COLUMN IF NOT EXISTS evaluation_status text,
    ADD COLUMN IF NOT EXISTS fresh_until timestamptz;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environment_backup_alert_schedules
    DROP COLUMN IF EXISTS fresh_until,
    DROP COLUMN IF EXISTS evaluation_status,
    DROP COLUMN IF EXISTS evaluated_warn_before_seconds,
    DROP COLUMN IF EXISTS evaluated_policy_revision,
    DROP COLUMN IF EXISTS evaluated_org_id,
    DROP COLUMN IF EXISTS last_successful_check_at,
    DROP COLUMN IF EXISTS last_attempted_at;
