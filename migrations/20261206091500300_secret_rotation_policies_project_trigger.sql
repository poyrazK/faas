-- filename: 20261206091500300_secret_rotation_policies_project_trigger.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §2: a deleted project takes its environment keys'
-- rotation policies with it (apps and secret groups: previous migration).
CREATE OR REPLACE TRIGGER secret_rotation_policies_project_deleted
    AFTER DELETE ON projects FOR EACH ROW EXECUTE FUNCTION delete_secret_rotation_policies_of_target('project_environment');

-- A deleted environment takes the policies of its shared keys and of its
-- project's app keys in its scope, so a later environment of the same slug
-- starts without them.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION delete_secret_rotation_policies_of_environment() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM secret_rotation_policies
    WHERE target_kind = 'project_environment' AND target_id = OLD.project_id AND scope = OLD.slug;
    DELETE FROM secret_rotation_policies p USING apps a
    WHERE p.target_kind = 'app' AND p.target_id = a.id AND a.project_id = OLD.project_id AND p.scope = OLD.slug;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE OR REPLACE TRIGGER secret_rotation_policies_environment_deleted
    AFTER DELETE ON project_environments FOR EACH ROW EXECUTE FUNCTION delete_secret_rotation_policies_of_environment();

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS secret_rotation_policies_environment_deleted ON project_environments;
DROP FUNCTION IF EXISTS delete_secret_rotation_policies_of_environment();
DROP TRIGGER IF EXISTS secret_rotation_policies_project_deleted ON projects;
