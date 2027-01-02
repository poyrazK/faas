-- filename: 20270102091334300_sandbox_sessions_closed_idx.sql
-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20270101112000: agentd reads the sandboxes that ended lately, of every account.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_closed_idx;
CREATE INDEX CONCURRENTLY sandbox_sessions_closed_idx ON sandbox_sessions (closed_at) WHERE closed_at IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_closed_idx;

RESET lock_timeout;
