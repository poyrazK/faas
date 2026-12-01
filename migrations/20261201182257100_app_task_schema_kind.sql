-- filename: 20261201182257100_app_task_schema_kind.sql
-- migration-compat: expand
-- ADR-20261201151132: an app task of kind 'schema' runs a migration script
-- on demand with one managed PostgreSQL migration credential. The widened
-- kind check replaces app_tasks_kind_chk online under a new name,
-- app_tasks_kind_v2_chk: added NOT VALID, validated, then the old one
-- dropped, each step committing on its own and guarded so a rerun converges.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_tasks'::regclass AND conname = 'app_tasks_kind_v2_chk') THEN
  ALTER TABLE app_tasks ADD CONSTRAINT app_tasks_kind_v2_chk
    CHECK (kind IN ('manual', 'release', 'cron', 'schema')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_tasks VALIDATE CONSTRAINT app_tasks_kind_v2_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_tasks DROP CONSTRAINT IF EXISTS app_tasks_kind_chk;
-- +goose StatementEnd

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM app_tasks WHERE kind = 'schema') THEN
  RAISE EXCEPTION 'delete schema app tasks before rolling back this migration';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'app_tasks'::regclass AND conname = 'app_tasks_kind_chk') THEN
  ALTER TABLE app_tasks ADD CONSTRAINT app_tasks_kind_chk
    CHECK (kind IN ('manual', 'release', 'cron')) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_tasks VALIDATE CONSTRAINT app_tasks_kind_chk;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE app_tasks DROP CONSTRAINT IF EXISTS app_tasks_kind_v2_chk;
-- +goose StatementEnd
