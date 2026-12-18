-- filename: 20261218143908001_secret_syncs_group_target.sql

-- ADR-20261218082208: a secret sync can target a secret group, and every sync
-- targets exactly one app scope, project environment or secret group. Split
-- from the previous migration so each transaction locks at most three
-- existing tables (migration-lint lock-fanout). The table is new and empty,
-- so the CHECK validates instantly.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE secret_syncs ADD COLUMN IF NOT EXISTS secret_group_id uuid REFERENCES secret_groups(id) ON DELETE CASCADE;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'secret_syncs'::regclass AND conname = 'secret_syncs_one_target') THEN
        ALTER TABLE secret_syncs ADD CONSTRAINT secret_syncs_one_target CHECK (
            (target_kind = 'app' AND app_id IS NOT NULL AND scope IS NOT NULL AND project_environment_id IS NULL AND secret_group_id IS NULL)
            OR (target_kind = 'project_environment' AND project_environment_id IS NOT NULL AND app_id IS NULL AND scope IS NULL AND secret_group_id IS NULL)
            OR (target_kind = 'secret_group' AND secret_group_id IS NOT NULL AND app_id IS NULL AND scope IS NULL AND project_environment_id IS NULL)
        );
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';
ALTER TABLE secret_syncs DROP CONSTRAINT IF EXISTS secret_syncs_one_target;
ALTER TABLE secret_syncs DROP COLUMN IF EXISTS secret_group_id;
