-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environments
    ADD COLUMN IF NOT EXISTS promotion_backup_max_age_seconds bigint NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS promotion_backup_policy_revision bigint NOT NULL DEFAULT 0;

-- +goose StatementBegin
DO $install$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'project_environments'::regclass AND conname = 'project_environments_promotion_backup_policy_check'
    ) THEN
        ALTER TABLE project_environments ADD CONSTRAINT project_environments_promotion_backup_policy_check CHECK (
                promotion_backup_max_age_seconds BETWEEN 0 AND 9223372036
                AND promotion_backup_policy_revision >= 0
                AND (promotion_backup_max_age_seconds = 0 OR (protected AND promotion_backup_policy_revision > 0))
            ) NOT VALID;
    END IF;
END;
$install$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE project_environments
    DROP COLUMN promotion_backup_max_age_seconds,
    DROP COLUMN promotion_backup_policy_revision;
