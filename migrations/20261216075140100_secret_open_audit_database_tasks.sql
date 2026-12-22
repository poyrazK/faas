-- filename: 20261216075140100_secret_open_audit_database_tasks.sql
-- migration-compat: expand
-- ADR-20261204214006 amendment 2: secretd opens a database task's login for
-- the node that holds the task's start lease. A database task belongs to an
-- account, not an app or a job, so the open is recorded under
-- postgres_database_task_id; every row names exactly one subject. The new
-- check replaces the app-or-job check without blocking writes: added
-- NOT VALID, validated, then the old check dropped, each in its own
-- statement.
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
ALTER TABLE secret_open_audit ADD COLUMN IF NOT EXISTS postgres_database_task_id uuid;
-- +goose StatementBegin
DO $$ BEGIN
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='secret_open_audit'::regclass AND conname='secret_open_audit_one_subject_check') THEN
  ALTER TABLE secret_open_audit ADD CONSTRAINT secret_open_audit_one_subject_check
   CHECK (num_nonnulls(app_id, job_id, postgres_database_task_id) = 1) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE secret_open_audit VALIDATE CONSTRAINT secret_open_audit_one_subject_check;
ALTER TABLE secret_open_audit DROP CONSTRAINT IF EXISTS secret_open_audit_subject_check;
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS secret_open_audit_postgres_database_task_idx;
CREATE INDEX CONCURRENTLY secret_open_audit_postgres_database_task_idx
    ON secret_open_audit (postgres_database_task_id, opened_at) WHERE postgres_database_task_id IS NOT NULL;
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- Audit rows are never deleted: once a task's open is recorded, roll back
-- the release that wrote it instead.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM secret_open_audit WHERE postgres_database_task_id IS NOT NULL) THEN
  RAISE EXCEPTION 'secret_open_audit holds database task opens; they cannot be dropped';
 END IF;
 IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='secret_open_audit'::regclass AND conname='secret_open_audit_subject_check') THEN
  ALTER TABLE secret_open_audit ADD CONSTRAINT secret_open_audit_subject_check
   CHECK ((app_id IS NULL) <> (job_id IS NULL)) NOT VALID;
 END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE secret_open_audit VALIDATE CONSTRAINT secret_open_audit_subject_check;
ALTER TABLE secret_open_audit DROP CONSTRAINT IF EXISTS secret_open_audit_one_subject_check;
DROP INDEX CONCURRENTLY IF EXISTS secret_open_audit_postgres_database_task_idx;
ALTER TABLE secret_open_audit DROP COLUMN IF EXISTS postgres_database_task_id;
RESET lock_timeout;
