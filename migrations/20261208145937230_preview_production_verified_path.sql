-- migration-compat: expand

-- +goose Up
ALTER TABLE pr_preview_production_reviews
    ADD COLUMN IF NOT EXISTS preview_verified_path text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE pr_preview_production_reviews
    DROP COLUMN preview_verified_path;
