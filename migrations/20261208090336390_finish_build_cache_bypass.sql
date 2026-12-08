-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE builds DROP CONSTRAINT IF EXISTS builds_cache_status_check;

-- +goose Down
-- Older workers can still write existing values. Preserve newer cache evidence.
SELECT 1;
