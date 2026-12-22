-- filename: 20261222220139160_agent_artifact_copies_validate.sql
-- migration-compat: expand
-- ADR-20261218143724 slice 3d: validates agent_artifacts_copy_check and
-- builds the index that counts a sharing account's copies against its
-- file quota, without blocking writes.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

ALTER TABLE agent_artifacts VALIDATE CONSTRAINT agent_artifacts_copy_check;

-- A failed concurrent build leaves an invalid index that IF NOT EXISTS
-- would keep; drop it so a rerun builds it again.
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_artifact_copied_by_idx' AND NOT i.indisvalid) THEN
  EXECUTE 'DROP INDEX agent_artifact_copied_by_idx';
 END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_artifact_copied_by_idx ON agent_artifacts (copied_by_account)
    WHERE copied_by_account IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_artifact_copied_by_idx;
