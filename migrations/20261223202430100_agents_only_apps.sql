-- filename: 20261223202430100_agents_only_apps.sql
-- migration-compat: expand
-- ADR-20261223120000 §9: apps.type 'agents' is an app that only releases
-- hosted agents. Every existing row satisfies the wider CHECK. The new one
-- has its own name, so no moment is without a CHECK.
-- +goose NO TRANSACTION

-- +goose Up
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'apps'::regclass
                   AND conname = 'apps_type_v2_check') THEN
        ALTER TABLE apps ADD CONSTRAINT apps_type_v2_check
            CHECK (type IN ('app', 'function', 'agents')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE apps VALIDATE CONSTRAINT apps_type_v2_check;
ALTER TABLE apps DROP CONSTRAINT IF EXISTS apps_type_check;
RESET lock_timeout;

-- +goose Down
SET lock_timeout = '5s';
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = 'apps'::regclass
                   AND conname = 'apps_type_check') THEN
        ALTER TABLE apps ADD CONSTRAINT apps_type_check
            CHECK (type IN ('app', 'function')) NOT VALID;
    END IF;
END
$$;
-- +goose StatementEnd
ALTER TABLE apps DROP CONSTRAINT IF EXISTS apps_type_v2_check;
RESET lock_timeout;
