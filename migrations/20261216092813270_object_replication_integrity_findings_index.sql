-- filename: 20261216092813270_object_replication_integrity_findings_index.sql
-- migration-compat: expand

-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = 0;

-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid=to_regclass('object_replication_scrub_mismatch_findings_idx') AND NOT indisvalid
    ) THEN
        DROP INDEX object_replication_scrub_mismatch_findings_idx;
    END IF;
END $$;
-- +goose StatementEnd

CREATE INDEX CONCURRENTLY IF NOT EXISTS object_replication_scrub_mismatch_findings_idx
    ON object_replication_scrub_findings (scrub_id,object_key,target_version_id) INCLUDE (observed_at)
    WHERE code='checksum_mismatch';

-- +goose Down
SET lock_timeout = '5s';
DROP INDEX CONCURRENTLY IF EXISTS object_replication_scrub_mismatch_findings_idx;
RESET lock_timeout;
