-- filename: 20261209212442882_github_native_preview_required.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE apps ADD COLUMN github_native_preview_required boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE apps DROP COLUMN github_native_preview_required;
