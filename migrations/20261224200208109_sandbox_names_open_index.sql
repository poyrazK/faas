-- filename: 20261224200208109_sandbox_names_open_index.sql
-- migration-compat: expand
-- A name is unique among the account's sessions that have not ended and were
-- not asked to close (ADR-20261224200000 §1), so it is free again as soon as
-- its session is closed. No earlier release writes a name.
-- +goose NO TRANSACTION

-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_account_name_open_idx;
CREATE UNIQUE INDEX CONCURRENTLY sandbox_sessions_account_name_open_idx ON sandbox_sessions (account_id, name)
    WHERE name IS NOT NULL AND close_requested_at IS NULL AND state NOT IN ('closed', 'expired', 'failed');
RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_account_name_open_idx;
RESET lock_timeout;
