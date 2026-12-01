-- filename: 20261201122859300_secret_group_links_follow_environment.sql

-- ADR-20261130214124: a project environment's secret group links leave with
-- it on every deletion path, so a later environment of the same slug never
-- inherits them, as its own secrets do (ADR-1139). Separate from the table's
-- migration to keep each transaction's locks on existing tables within
-- migration-lint's bound.
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION delete_project_environment_secret_group_links()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM secret_group_links
     WHERE target_kind = 'environment' AND project_id = OLD.project_id AND environment_slug = OLD.slug;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_group_links_follow_environment
    AFTER DELETE ON project_environments
    FOR EACH ROW EXECUTE FUNCTION delete_project_environment_secret_group_links();

-- +goose Down
DROP TRIGGER IF EXISTS secret_group_links_follow_environment ON project_environments;
DROP FUNCTION IF EXISTS delete_project_environment_secret_group_links();
