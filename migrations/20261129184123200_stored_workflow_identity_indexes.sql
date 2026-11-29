-- filename: 20261129184123200_stored_workflow_identity_indexes.sql
-- migration-compat: expand
-- ADR-20261104120000 amendment 2026-11-29: the unique keys a stored
-- workflow and its revisions take next, (app_id, name, environment_key) and
-- (app_id, name, environment_key, version). Built concurrently so workflow
-- writes never wait; 20261129184123400 makes them the primary keys.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
 -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
 -- would keep; drop it so a rerun builds it again.
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'stored_workflows_identity_key' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX stored_workflows_identity_key';
 END IF;
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'stored_workflow_revisions_identity_key' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX stored_workflow_revisions_identity_key';
 END IF;
END $$;
-- +goose StatementEnd

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stored_workflows_identity_key
  ON stored_workflows (app_id, name, environment_key);
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS stored_workflow_revisions_identity_key
  ON stored_workflow_revisions (app_id, name, environment_key, version);

-- +goose Down
SET lock_timeout = '5s';
SET statement_timeout = 0;
DROP INDEX CONCURRENTLY IF EXISTS stored_workflow_revisions_identity_key;
DROP INDEX CONCURRENTLY IF EXISTS stored_workflows_identity_key;
