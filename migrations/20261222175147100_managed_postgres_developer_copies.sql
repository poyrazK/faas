-- filename: 20261222175147100_managed_postgres_developer_copies.sql
-- migration-compat: expand
-- ADR-20261222125255: a developer session may own a copy of a managed
-- database. It is recorded as a preview database whose environment is the
-- session app and whose pull request number is 0, so the preview owner CHECK
-- now admits 0. The wider CHECK is added NOT VALID, validated in its own
-- statement so databases keep being written, and only then replaces the old
-- one. Every step is re-runnable.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $owner$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_databases'::regclass AND conname = 'managed_postgres_preview_owner_chk') THEN
    ALTER TABLE managed_postgres_databases ADD CONSTRAINT managed_postgres_preview_owner_chk
      CHECK ((preview_source_database_id IS NULL AND preview_environment_id IS NULL AND preview_pr_number IS NULL)
        OR (preview_source_database_id IS NOT NULL AND preview_source_database_id <> id
          AND preview_environment_id ~ '^[A-Za-z0-9-]{1,64}$'
          AND preview_pr_number >= 0 AND previews = 'off')) NOT VALID;
  END IF;
END
$owner$;
-- +goose StatementEnd

ALTER TABLE managed_postgres_databases VALIDATE CONSTRAINT managed_postgres_preview_owner_chk;

ALTER TABLE managed_postgres_databases DROP CONSTRAINT IF EXISTS managed_postgres_preview_fields_chk;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
-- Developer copies may exist, so the narrower CHECK holds for new rows only.
SET lock_timeout = '5s';

-- +goose StatementBegin
DO $fields$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'managed_postgres_databases'::regclass AND conname = 'managed_postgres_preview_fields_chk') THEN
    ALTER TABLE managed_postgres_databases ADD CONSTRAINT managed_postgres_preview_fields_chk
      CHECK ((preview_source_database_id IS NULL AND preview_environment_id IS NULL AND preview_pr_number IS NULL)
        OR (preview_source_database_id IS NOT NULL AND preview_source_database_id <> id
          AND preview_environment_id ~ '^[A-Za-z0-9-]{1,64}$'
          AND preview_pr_number > 0 AND previews = 'off')) NOT VALID;
  END IF;
END
$fields$;
-- +goose StatementEnd

ALTER TABLE managed_postgres_databases DROP CONSTRAINT IF EXISTS managed_postgres_preview_owner_chk;

RESET lock_timeout;
