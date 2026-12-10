-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environments
    ADD COLUMN IF NOT EXISTS promotion_backup_warn_before_seconds bigint NOT NULL DEFAULT 0;

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'project_environments'::regclass AND conname = 'project_environments_backup_warn_before_check'
    ) THEN
        ALTER TABLE project_environments ADD CONSTRAINT project_environments_backup_warn_before_check
                CHECK (promotion_backup_warn_before_seconds BETWEEN 0 AND 9223372036) NOT VALID;
    END IF;
END;
$install$;
-- +goose StatementEnd

CREATE TABLE IF NOT EXISTS project_environment_backup_alert_schedules (
    environment_id uuid PRIMARY KEY REFERENCES project_environments(id) ON DELETE CASCADE,
    evaluate_at timestamp with time zone NOT NULL
);

CREATE INDEX IF NOT EXISTS project_environment_backup_alert_due_idx
    ON project_environment_backup_alert_schedules (evaluate_at, environment_id);

CREATE TABLE IF NOT EXISTS project_environment_backup_alerts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    environment_id uuid NOT NULL REFERENCES project_environments(id) ON DELETE CASCADE,
    org_id uuid NOT NULL,
    policy_revision bigint NOT NULL,
    warn_before_seconds bigint NOT NULL,
    database_id uuid NOT NULL,
    archive_id uuid NOT NULL,
    stage text NOT NULL CHECK (stage IN ('warning', 'expired')),
    opened_at timestamp with time zone NOT NULL,
    resolved_at timestamp with time zone,
    email_status text NOT NULL DEFAULT 'pending' CHECK (email_status IN ('pending', 'sent', 'failed', 'skipped')),
    available_at timestamp with time zone NOT NULL,
    attempts smallint NOT NULL DEFAULT 0,
    lease_token uuid,
    CONSTRAINT project_environment_backup_alert_identity
        UNIQUE (environment_id, org_id, policy_revision, warn_before_seconds, database_id, archive_id, stage)
);

CREATE INDEX IF NOT EXISTS project_environment_backup_alert_delivery_idx
    ON project_environment_backup_alerts (available_at, id)
    WHERE email_status = 'pending' AND resolved_at IS NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE project_environment_backup_alerts;
DROP TABLE project_environment_backup_alert_schedules;
ALTER TABLE project_environments DROP COLUMN promotion_backup_warn_before_seconds;
