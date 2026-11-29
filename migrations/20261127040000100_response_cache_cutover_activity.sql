-- +goose Up
ALTER TABLE response_cache_publications ADD COLUMN cutover_at timestamptz;
ALTER TABLE response_cache_preparations ADD COLUMN promotion_only boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE response_cache_preparations DROP COLUMN promotion_only;
ALTER TABLE response_cache_publications DROP COLUMN cutover_at;
