-- migration-compat: expand
-- filename: 20261208091728300_analytics_events_export_index.sql

-- ADR 20261205221000 §5: exports page an environment's events by id.

-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$ BEGIN
 IF EXISTS (SELECT 1 FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
            WHERE c.relname = 'analytics_events_env_id_idx' AND NOT i.indisvalid) THEN
  -- A failed concurrent build leaves an invalid index that IF NOT EXISTS
  -- would keep; drop it so a rerun builds it again.
  EXECUTE 'DROP INDEX analytics_events_env_id_idx';
 END IF;
END $$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS analytics_events_env_id_idx
    ON analytics_events(environment_id, id);
RESET lock_timeout;

RESET statement_timeout;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS analytics_events_env_id_idx;
RESET lock_timeout;
