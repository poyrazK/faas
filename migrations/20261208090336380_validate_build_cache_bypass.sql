-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE builds VALIDATE CONSTRAINT builds_cache_status_rebuild_check;

-- +goose Down
SELECT 1;
