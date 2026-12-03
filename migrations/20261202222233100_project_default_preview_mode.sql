-- filename: 20261202222233100_project_default_preview_mode.sql
-- migration-compat: expand

-- ADR-20261113121342 amendment 2026-12-03: a project made from now on
-- previews pull requests as environment branches until it saves a GitHub
-- deployment policy. The mode a project with no policy row reads lives on
-- the project: existing rows read 'app' (the constant default is
-- metadata-only), and apid makes new projects with 'branch'. A policy row is
-- not written instead because its insert fires capture_service_binding_revision,
-- which bumps the binding revision of every service-binding app in the
-- account. The previous apid ignores the column, and projects it makes read
-- 'app'.

-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE projects ADD COLUMN IF NOT EXISTS default_preview_mode text NOT NULL DEFAULT 'app';

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_catalog.pg_constraint
        WHERE conname = 'projects_default_preview_mode_chk'
          AND conrelid = 'projects'::regclass
    ) THEN
        ALTER TABLE projects
            ADD CONSTRAINT projects_default_preview_mode_chk
            CHECK (default_preview_mode IN ('app', 'branch')) NOT VALID;
    END IF;
END$$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_default_preview_mode_chk;
ALTER TABLE projects DROP COLUMN IF EXISTS default_preview_mode;
