-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE apps ADD COLUMN IF NOT EXISTS preview_private boolean NOT NULL DEFAULT false;

-- Production access settings still propagate to previews, but first Git
-- previews must stay internal even after the production route is published.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION keep_private_preview_internal() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.visibility := 'internal';
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS apps_keep_private_preview_internal ON apps;
CREATE TRIGGER apps_keep_private_preview_internal
    BEFORE INSERT OR UPDATE OF visibility, preview_private ON apps
    FOR EACH ROW
    WHEN (NEW.preview_private AND NEW.visibility IS DISTINCT FROM 'internal')
    EXECUTE FUNCTION keep_private_preview_internal();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS apps_keep_private_preview_internal ON apps;
DROP FUNCTION IF EXISTS keep_private_preview_internal();
ALTER TABLE apps DROP COLUMN IF EXISTS preview_private;
