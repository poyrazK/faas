-- filename: 20270101073226100_visual_checks.sql
-- migration-compat: expand

-- ADR-20261229210000: compare pictures of an app's pages before and after a
-- release, and hold the release on a difference when the app asks for it.

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- An app whose releases are checked. enabled_at and hold_since: releases
-- created before them are not checked, or not held.
CREATE TABLE IF NOT EXISTS app_visual_checks (
    app_id uuid PRIMARY KEY REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    paths text[] NOT NULL,
    width integer NOT NULL,
    -- Hundredths of a percent of the page.
    max_difference integer NOT NULL,
    hold_since timestamp with time zone,
    updated_by text NOT NULL,
    enabled_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone NOT NULL,
    CONSTRAINT app_visual_checks_paths_check CHECK (cardinality(paths) BETWEEN 1 AND 5),
    CONSTRAINT app_visual_checks_width_check CHECK (width BETWEEN 320 AND 1920),
    CONSTRAINT app_visual_checks_max_difference_check CHECK (max_difference BETWEEN 0 AND 10000),
    CONSTRAINT app_visual_checks_updated_by_check CHECK (length(updated_by) BETWEEN 1 AND 320)
);
CREATE INDEX IF NOT EXISTS app_visual_checks_account_idx ON app_visual_checks (account_id);

-- One row per checked release, with the settings it was checked with.
CREATE TABLE IF NOT EXISTS release_visual_checks (
    deployment_id uuid PRIMARY KEY REFERENCES deployments(id) ON DELETE CASCADE,
    app_id uuid NOT NULL REFERENCES apps(id) ON DELETE CASCADE,
    account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    base_deployment_id uuid REFERENCES deployments(id) ON DELETE SET NULL,
    paths text[] NOT NULL,
    width integer NOT NULL,
    max_difference integer NOT NULL,
    state text NOT NULL DEFAULT 'pending',
    detail text NOT NULL DEFAULT '',
    pages jsonb NOT NULL DEFAULT '[]',
    attempts integer NOT NULL DEFAULT 0,
    next_attempt_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone NOT NULL,
    finished_at timestamp with time zone,
    accepted_at timestamp with time zone,
    accepted_by text NOT NULL DEFAULT '',
    accept_comment text NOT NULL DEFAULT '',
    pictures_deleted_at timestamp with time zone,
    CONSTRAINT release_visual_checks_state_check CHECK (state IN ('pending', 'first', 'unchanged', 'changed', 'failed')),
    CONSTRAINT release_visual_checks_attempts_check CHECK (attempts >= 0),
    CONSTRAINT release_visual_checks_finished_check CHECK ((state = 'pending') = (finished_at IS NULL)),
    CONSTRAINT release_visual_checks_accepted_check CHECK ((accepted_at IS NULL) = (accepted_by = '')),
    CONSTRAINT release_visual_checks_text_check CHECK (length(detail) <= 2000 AND length(accept_comment) <= 1000 AND length(accepted_by) <= 320)
);
CREATE INDEX IF NOT EXISTS release_visual_checks_due_idx ON release_visual_checks (next_attempt_at) WHERE state = 'pending';
CREATE INDEX IF NOT EXISTS release_visual_checks_app_idx ON release_visual_checks (app_id, created_at DESC);
CREATE INDEX IF NOT EXISTS release_visual_checks_account_idx ON release_visual_checks (account_id);
CREATE INDEX IF NOT EXISTS release_visual_checks_base_idx ON release_visual_checks (base_deployment_id) WHERE base_deployment_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS release_visual_checks_pictures_idx ON release_visual_checks (finished_at) WHERE finished_at IS NOT NULL AND pictures_deleted_at IS NULL;

-- Pictures whose check is gone, because its release, app or account was
-- deleted. The files are still to be deleted from storage. No foreign keys:
-- the rows outlive what they name.
CREATE TABLE IF NOT EXISTS visual_check_orphaned_pictures (
    deployment_id uuid PRIMARY KEY,
    account_id uuid NOT NULL,
    pages jsonb NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now()
);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION keep_orphaned_visual_check_pictures() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO visual_check_orphaned_pictures (deployment_id, account_id, pages)
    VALUES (OLD.deployment_id, OLD.account_id, OLD.pages)
    ON CONFLICT (deployment_id) DO NOTHING;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER release_visual_checks_orphaned_pictures AFTER DELETE ON release_visual_checks
    FOR EACH ROW WHEN (OLD.pictures_deleted_at IS NULL AND OLD.pages <> '[]'::jsonb)
    EXECUTE FUNCTION keep_orphaned_visual_check_pictures();

-- +goose Down
SET LOCAL lock_timeout = '5s';
DROP TABLE IF EXISTS release_visual_checks;
DROP FUNCTION IF EXISTS keep_orphaned_visual_check_pictures();
DROP TABLE IF EXISTS visual_check_orphaned_pictures;
DROP TABLE IF EXISTS app_visual_checks;
