-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE pr_preview_sets
  ADD COLUMN IF NOT EXISTS first_preview_repository_id bigint,
  ADD COLUMN IF NOT EXISTS first_preview_check_path text;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE pr_preview_sets
  DROP COLUMN IF EXISTS first_preview_check_path,
  DROP COLUMN IF EXISTS first_preview_repository_id;
