-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261209153953 §2: a revoked or over-budget key's open sessions.
-- A cancelled build can leave an invalid index before Goose records the version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_created_by_key_open_idx;
CREATE INDEX CONCURRENTLY sandbox_sessions_created_by_key_open_idx
    ON sandbox_sessions (created_by_key_id)
    WHERE created_by_key_id IS NOT NULL AND closed_at IS NULL;

-- §3: the budget pass charges key-created sessions open or closed within a
-- day, without reading every session's usage row.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_created_by_key_closed_idx;
CREATE INDEX CONCURRENTLY sandbox_sessions_created_by_key_closed_idx
    ON sandbox_sessions (closed_at)
    WHERE created_by_key_id IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_created_by_key_closed_idx;
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_created_by_key_open_idx;

RESET lock_timeout;
