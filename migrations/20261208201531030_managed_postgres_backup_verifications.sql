-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE native_postgres_backup_schedules ADD COLUMN IF NOT EXISTS last_manifest_sha256 text, ADD COLUMN IF NOT EXISTS last_manifest_archive_key text;

CREATE TABLE IF NOT EXISTS native_postgres_backup_verifications (
    database_id uuid NOT NULL,
    id uuid NOT NULL,
    owner_id text NOT NULL,
    org_id text NOT NULL,
    policy_subject text NOT NULL,
    bucket_account_id uuid NOT NULL,
    bucket_app_id uuid NOT NULL,
    bucket_id uuid NOT NULL,
    archive_key text NOT NULL,
    manifest_sha256 text NOT NULL,
    delivered_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    retry_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lease_token uuid,
    lease_until timestamptz,
    state text NOT NULL DEFAULT 'queued',
    error_code text NOT NULL DEFAULT '',
    cleanup_code text NOT NULL DEFAULT '',
    captured_at timestamptz,
    checked_at timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (database_id, id),
    CHECK (state IN ('queued', 'restoring', 'checking', 'cleaning_up', 'passed', 'failed')),
    CHECK ((lease_token IS NULL) = (lease_until IS NULL)),
    CHECK ((finished_at IS NOT NULL) = (state IN ('passed', 'failed'))),
    CHECK (state <> 'passed' OR (checked_at IS NOT NULL AND error_code = '')),
    CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$')
);

CREATE UNIQUE INDEX IF NOT EXISTS native_postgres_backup_verifications_active_idx
    ON native_postgres_backup_verifications (database_id) WHERE finished_at IS NULL;
CREATE INDEX IF NOT EXISTS native_postgres_backup_verifications_due_idx
    ON native_postgres_backup_verifications (retry_at, database_id) WHERE finished_at IS NULL;
CREATE INDEX IF NOT EXISTS native_postgres_backup_verifications_latest_idx
    ON native_postgres_backup_verifications (database_id, created_at DESC, id DESC);

CREATE INDEX IF NOT EXISTS native_postgres_backup_verifications_expiry_idx
    ON native_postgres_backup_verifications (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down
SET LOCAL lock_timeout = '5s';

DROP TABLE native_postgres_backup_verifications;
ALTER TABLE native_postgres_backup_schedules DROP COLUMN last_manifest_sha256, DROP COLUMN last_manifest_archive_key;
