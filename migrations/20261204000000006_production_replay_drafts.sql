-- migration-compat: expand

-- +goose Up
ALTER TABLE api_sandbox_comparisons ADD COLUMN repair_draft jsonb;

-- +goose Down
ALTER TABLE api_sandbox_comparisons DROP COLUMN repair_draft;
