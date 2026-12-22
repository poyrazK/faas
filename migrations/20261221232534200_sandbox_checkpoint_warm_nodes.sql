-- migration-compat: expand
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

-- ADR-20261218142233 §8: a checkpoint start looks up the nodes that most
-- recently started sessions from the same checkpoint. A cancelled
-- concurrent build can leave an invalid index before Goose records the
-- version.
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_checkpoint_recent;
CREATE INDEX CONCURRENTLY sandbox_sessions_checkpoint_recent
    ON sandbox_sessions (checkpoint_id, created_at DESC)
    WHERE checkpoint_id IS NOT NULL AND node_id IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS sandbox_sessions_checkpoint_recent;
RESET lock_timeout;
