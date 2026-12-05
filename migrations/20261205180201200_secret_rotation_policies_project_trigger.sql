-- filename: 20261205180201200_secret_rotation_policies_project_trigger.sql
-- migration-compat: expand

-- +goose Up
SET LOCAL lock_timeout = '5s';

-- ADR-20261205144951 §2: a deleted project takes its environment keys'
-- rotation policies with it (apps and secret groups: previous migration).
CREATE OR REPLACE TRIGGER secret_rotation_policies_project_deleted
    AFTER DELETE ON projects FOR EACH ROW EXECUTE FUNCTION delete_secret_rotation_policies_of_target('project_environment');

-- +goose Down
SET lock_timeout = '5s';
DROP TRIGGER IF EXISTS secret_rotation_policies_project_deleted ON projects;
