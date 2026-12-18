-- filename: 20261213194411100_postgres_database_task_logins.sql
-- migration-compat: expand
--
-- ADR-20261204214006 §4: a database task runs as its database's console
-- login. apid issues the login once the task is recorded and keeps it here
-- sealed to the runtime domain, the task VM's only secret; schedd hands the
-- ciphertext to vmmd. When the task ends, apid's sweep turns the login off,
-- stamps login_disabled_at and drops the ciphertext. apid is the only writer
-- of these three columns. The partial index holds the ended tasks whose
-- login is not yet off, oldest first.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
ALTER TABLE postgres_database_tasks ADD COLUMN IF NOT EXISTS credential_ciphertext bytea;
ALTER TABLE postgres_database_tasks ADD COLUMN IF NOT EXISTS login_issued_at timestamptz;
ALTER TABLE postgres_database_tasks ADD COLUMN IF NOT EXISTS login_disabled_at timestamptz;
COMMENT ON COLUMN postgres_database_tasks.credential_ciphertext IS
    'The task''s console login as a connection URL sealed to the runtime domain (ADR-20261204214006 §4); NULL before it is issued and after the login is turned off.';
COMMENT ON COLUMN postgres_database_tasks.login_issued_at IS
    'When apid issued the task''s console login with a new password (ADR-20261204214006 §4); schedd runs only tasks with a login.';
COMMENT ON COLUMN postgres_database_tasks.login_disabled_at IS
    'When apid''s sweep turned the ended task''s console login off, or found a later task had replaced its password (ADR-20261204214006 §4).';
-- +goose StatementBegin
DO $tasks$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'postgres_database_tasks'::regclass
                 AND conname = 'postgres_database_tasks_login_chk') THEN
    -- A ciphertext belongs to an issued login, at most 16 KiB like any
    -- sealed connection URL; a login is turned off only once its task ended.
    ALTER TABLE postgres_database_tasks ADD CONSTRAINT postgres_database_tasks_login_chk CHECK (
        (credential_ciphertext IS NULL OR (login_issued_at IS NOT NULL AND octet_length(credential_ciphertext) BETWEEN 1 AND 16384))
        AND (login_disabled_at IS NULL OR status IN ('succeeded', 'failed', 'timed_out', 'cancelled'))
        AND (login_disabled_at IS NULL OR credential_ciphertext IS NULL)
    ) NOT VALID;
  END IF;
END $tasks$;
-- +goose StatementEnd
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'postgres_database_tasks_login_sweep_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX postgres_database_tasks_login_sweep_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS postgres_database_tasks_login_sweep_idx
    ON postgres_database_tasks (finished_at, id)
    WHERE login_disabled_at IS NULL AND status IN ('succeeded', 'failed', 'timed_out', 'cancelled');

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS postgres_database_tasks_login_sweep_idx;
ALTER TABLE postgres_database_tasks DROP CONSTRAINT IF EXISTS postgres_database_tasks_login_chk;
ALTER TABLE postgres_database_tasks DROP COLUMN IF EXISTS login_disabled_at;
ALTER TABLE postgres_database_tasks DROP COLUMN IF EXISTS login_issued_at;
ALTER TABLE postgres_database_tasks DROP COLUMN IF EXISTS credential_ciphertext;
