-- filename: 20261209122923100_apps_managed_kind.sql
-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';
-- ADR-20261206194000: an app created for Gregale Auth (`gregale auth create`,
-- `auth init`) records managed_kind = 'auth'. One such app per quota owner
-- counts against api.ExemptAuthAppsPerAccount instead of the plan's
-- deployed apps, so Auth fits beside the one app a Free account deploys.
-- Set only at creation (apid); NULL for every other app.
ALTER TABLE apps ADD COLUMN IF NOT EXISTS managed_kind text;
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'apps_managed_kind_check' AND conrelid = 'apps'::regclass) THEN
        ALTER TABLE apps ADD CONSTRAINT apps_managed_kind_check CHECK (managed_kind IN ('auth')) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE apps DROP CONSTRAINT IF EXISTS apps_managed_kind_check;
ALTER TABLE apps DROP COLUMN IF EXISTS managed_kind;
-- +goose StatementEnd
