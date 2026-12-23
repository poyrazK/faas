-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE apps ADD COLUMN IF NOT EXISTS preview_close_revision bigint NOT NULL DEFAULT 0;

-- Older webhook workers must also record a close during a rolling release.
-- The close update can deliberately leave an already-closed lease unchanged.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION bump_preview_close_revision() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.preview_close_revision := OLD.preview_close_revision + 1;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS apps_preview_close_revision ON apps;
CREATE TRIGGER apps_preview_close_revision
    BEFORE UPDATE OF preview_pr_state ON apps
    FOR EACH ROW
    WHEN (NEW.preview_pr_state = 'closed' AND NEW.preview_of_slug IS NOT NULL AND NEW.preview_pr_number > 0)
    EXECUTE FUNCTION bump_preview_close_revision();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TRIGGER IF EXISTS apps_preview_close_revision ON apps;
DROP FUNCTION IF EXISTS bump_preview_close_revision();
ALTER TABLE apps DROP COLUMN IF EXISTS preview_close_revision;
