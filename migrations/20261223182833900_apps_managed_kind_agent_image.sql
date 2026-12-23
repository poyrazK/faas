-- filename: 20261223182833900_apps_managed_kind_agent_image.sql
-- migration-compat: expand
-- ADR-20261223120000 §6: managed_kind 'agent_image' is the app that builds one
-- agent image. Every existing row satisfies the wider CHECK, and no moment is
-- without one.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'apps'::regclass AND conname = 'apps_managed_kind_v2_check') THEN
        ALTER TABLE apps ADD CONSTRAINT apps_managed_kind_v2_check CHECK (managed_kind IN ('auth', 'agent_image')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE apps VALIDATE CONSTRAINT apps_managed_kind_v2_check;
ALTER TABLE apps DROP CONSTRAINT IF EXISTS apps_managed_kind_check;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'apps'::regclass AND conname = 'apps_managed_kind_check') THEN
        ALTER TABLE apps ADD CONSTRAINT apps_managed_kind_check CHECK (managed_kind IN ('auth')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE apps DROP CONSTRAINT IF EXISTS apps_managed_kind_v2_check;
RESET lock_timeout;
