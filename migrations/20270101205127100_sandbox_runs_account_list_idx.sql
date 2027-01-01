-- filename: 20270101205127100_sandbox_runs_account_list_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261215080439 amendment 13: an account's runs are listed newest first.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_desktop_runs_account_list_idx;
CREATE INDEX CONCURRENTLY sandbox_desktop_runs_account_list_idx ON sandbox_desktop_runs (account_id, created_at DESC, id DESC);

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS sandbox_desktop_runs_account_list_idx;

RESET lock_timeout;
