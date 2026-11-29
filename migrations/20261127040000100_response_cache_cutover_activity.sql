-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE response_cache_publications ADD COLUMN IF NOT EXISTS cutover_at timestamptz;
ALTER TABLE response_cache_preparations ADD COLUMN IF NOT EXISTS promotion_only boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE response_cache_preparations DROP COLUMN promotion_only;
ALTER TABLE response_cache_publications DROP COLUMN cutover_at;
