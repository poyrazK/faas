-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Evaluate the default once for existing rows so adding the column is cheap.
ALTER TABLE native_postgres_backup_schedules
    ADD COLUMN IF NOT EXISTS configuration_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000';
ALTER TABLE native_postgres_backup_schedules
    ALTER COLUMN configuration_id SET DEFAULT gen_random_uuid(),
    ADD COLUMN IF NOT EXISTS refresh_run boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS native_postgres_backup_refreshes (
    database_id uuid NOT NULL REFERENCES managed_postgres_databases(id) ON DELETE CASCADE,
    id uuid NOT NULL,
    owner_id text NOT NULL,
    org_id text NOT NULL,
    policy_subject text NOT NULL,
    configuration_id uuid NOT NULL,
    plan_digest text NOT NULL,
    bucket_account_id uuid NOT NULL,
    bucket_app_id uuid NOT NULL,
    bucket_id uuid NOT NULL,
    archive_id uuid NOT NULL DEFAULT gen_random_uuid(),
    verification_id uuid NOT NULL DEFAULT gen_random_uuid(),
    state text NOT NULL DEFAULT 'delivering'
        CHECK (state IN ('delivering','awaiting_verification','verifying','passed','failed')),
    created_at timestamp with time zone NOT NULL DEFAULT clock_timestamp(),
    delivered_at timestamp with time zone,
    archive_key text,
    manifest_sha256 text,
    error_code text NOT NULL DEFAULT '',
    finished_at timestamp with time zone,
    PRIMARY KEY (database_id, id),
    CHECK ((finished_at IS NOT NULL) = (state IN ('passed','failed')))
);

CREATE UNIQUE INDEX IF NOT EXISTS native_postgres_backup_refresh_archive_idx
    ON native_postgres_backup_refreshes (database_id, archive_id);
CREATE UNIQUE INDEX IF NOT EXISTS native_postgres_backup_refresh_verifier_idx
    ON native_postgres_backup_refreshes (database_id, verification_id);
CREATE UNIQUE INDEX IF NOT EXISTS native_postgres_backup_refresh_active_idx
    ON native_postgres_backup_refreshes (database_id) WHERE finished_at IS NULL;
CREATE INDEX IF NOT EXISTS native_postgres_backup_refresh_prune_idx
    ON native_postgres_backup_refreshes (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE native_postgres_backup_refreshes;
ALTER TABLE native_postgres_backup_schedules DROP COLUMN configuration_id, DROP COLUMN refresh_run;
