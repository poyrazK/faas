-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261218142233 amendment 4: admitting a grantee's call adds up what
-- the tool's unsettled calls may still use, and the settle pass finds them.
-- A cancelled concurrent build can leave an invalid index before Goose
-- records the version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_tool_calls_unsettled;
CREATE INDEX CONCURRENTLY sandbox_tool_calls_unsettled
    ON sandbox_tool_calls (tool_id, created_at)
    WHERE grant_id IS NOT NULL AND settled_at IS NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_tool_calls_unsettled;
RESET lock_timeout;
