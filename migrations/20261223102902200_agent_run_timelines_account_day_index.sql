-- filename: 20261223102902200_agent_run_timelines_account_day_index.sql
-- migration-compat: expand
-- ADR-20261222121500 amendment 1: an account's recorded content of the last
-- day is summed when a run records its first.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'agent_run_timelines_account_created_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX agent_run_timelines_account_created_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_run_timelines_account_created_idx ON agent_run_timelines (account_id, created_at);
RESET statement_timeout;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS agent_run_timelines_account_created_idx;
RESET lock_timeout;
