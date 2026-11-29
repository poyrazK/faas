-- filename: 20261129111239800_object_lifecycle_cleanup_history_indexes.sql
-- migration-compat: expand
-- Build history indexes without blocking lifecycle or multipart writers.
-- +goose NO TRANSACTION
-- +goose Up
SET statement_timeout = 0;
SET lock_timeout = '5s';

DROP INDEX CONCURRENTLY IF EXISTS object_lifecycle_scan_history;
CREATE INDEX CONCURRENTLY object_lifecycle_scan_history ON object_lifecycle_scans(bucket_id, created_at DESC, id DESC);
DROP INDEX CONCURRENTLY IF EXISTS object_lifecycle_multipart_scan;
CREATE INDEX CONCURRENTLY object_lifecycle_multipart_scan ON object_storage_multipart_uploads(lifecycle_scan_id)
    WHERE lifecycle_scan_id IS NOT NULL;

RESET lock_timeout;
RESET statement_timeout;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS object_lifecycle_multipart_scan;
DROP INDEX CONCURRENTLY IF EXISTS object_lifecycle_scan_history;
