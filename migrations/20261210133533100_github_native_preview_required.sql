-- filename: 20261210133533100_github_native_preview_required.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE apps ADD COLUMN IF NOT EXISTS github_native_preview_required boolean NOT NULL DEFAULT false;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE apps DROP COLUMN IF EXISTS github_native_preview_required;
