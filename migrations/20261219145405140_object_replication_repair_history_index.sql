-- filename: 20261219145405140_object_replication_repair_history_index.sql
-- migration-compat: expand
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid=to_regclass('object_replication_repair_finished_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX object_replication_repair_finished_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS object_replication_repair_finished_idx
    ON object_replication_repairs (policy_id,state,finished_at DESC)
    WHERE state IN ('completed','superseded') AND finished_at IS NOT NULL;

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS object_replication_repair_finished_idx;
