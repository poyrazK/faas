-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_sandbox_comparisons ADD COLUMN repair_draft jsonb;

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE api_sandbox_comparisons DROP COLUMN repair_draft;
